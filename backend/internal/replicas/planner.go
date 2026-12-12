package replicas

import (
	"fmt"
	"sort"
	"time"

	"conman-backend/internal/models"
)

// Backoff restart limits: an exited replica is started again after 10s, then
// 20s, 40s and so on, capped at 5m. A replica that stays running for
// RestartResetAfter forgets its history.
const (
	BackoffBase       = 10 * time.Second
	BackoffMax        = 5 * time.Minute
	RestartResetAfter = 5 * time.Minute
)

// Backoff is the wait before the nth controller restart of one container (n of
// 1 is the first restart).
func Backoff(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	d := BackoffBase
	for i := 1; i < n; i++ {
		d *= 2
		if d >= BackoffMax {
			return BackoffMax
		}
	}
	return d
}

// RestartState is the controller's memory of restarts for one container. It is
// keyed by container id and lives in memory on the leader.
type RestartState struct {
	Count     int
	LastStart time.Time
	NotBefore time.Time
}

// GroupState is the part of a replica group the planner reads.
type GroupState struct {
	Name           string
	Namespace      string
	Desired        int
	Generation     int64
	Paused         bool
	HostIDs        []string
	Strategy       string // "spread" or "pack"
	MaxUnavailable int
	PauseSeconds   int
	// Network and Ports decide whether a containerd host without nerdctl can
	// take the template at all.
	Network string
	Ports   int
	// FixedHostPorts is set when a template publishes a fixed host port, which
	// allows at most one replica per host.
	FixedHostPorts bool
}

// GroupStateFrom converts a stored group into planner input.
func GroupStateFrom(g models.ReplicaGroup) GroupState {
	fixed := false
	for _, p := range g.Template.Ports {
		if p.HostPort != 0 {
			fixed = true
		}
	}
	return GroupState{
		Name:           g.Name,
		Namespace:      g.Namespace,
		Desired:        g.Desired,
		Generation:     g.Generation,
		Paused:         g.Paused,
		HostIDs:        g.Placement.HostIDs,
		Strategy:       g.Placement.Strategy,
		MaxUnavailable: g.Update.MaxUnavailable,
		PauseSeconds:   g.Update.PauseSeconds,
		Network:        g.Template.Network,
		Ports:          len(g.Template.Ports),
		FixedHostPorts: fixed,
	}
}

// Input is everything one planning pass needs. Plan is pure: it reads these
// values and returns actions, and never touches a clock or a database.
type Input struct {
	Group    GroupState
	Replicas []Replica
	Hosts    map[string]Host
	Restarts map[string]RestartState
	Now      time.Time
	// RollPausedUntil holds back new rolling replacements until the group's
	// pause_seconds have passed since the last rolling batch.
	RollPausedUntil time.Time
}

// Action is one step the controller carries out. For create, AgentID is the
// chosen host and ContainerID is empty. For start and remove, ContainerID names
// the replica.
type Action struct {
	Kind        string
	AgentID     string
	Index       int
	ContainerID string
	// Rolling marks a remove or create that belongs to a rolling replacement,
	// so the controller starts the group's pause_seconds timer.
	Rolling bool
	Reason  string
}

// Plan returns the actions that move the observed replicas towards the group.
//
//   - Paused groups get no actions at all.
//   - Indices at or above Desired are removed, highest first. Scale-down is
//     never budgeted.
//   - A missing index is created on a host chosen by the placement strategy.
//   - Duplicates at one index keep the best replica (current generation, then
//     running) and remove the rest, but never remove a serving replica while
//     the kept one is still starting.
//   - A stale replica (older generation, or on a host no longer in placement)
//     is replaced once a current one is running. Replacing one in place is a
//     remove and a create in the same batch, and it counts against
//     MaxUnavailable. A replica on an unreachable host is never moved.
//   - An exited or created current replica is started after its backoff.
func Plan(in Input) []Action {
	g := in.Group
	if g.Paused {
		return nil
	}
	p := newPlanner(in)
	p.scaleDown()
	for i := 0; i < g.Desired; i++ {
		p.reconcileIndex(i)
	}
	return p.out
}

type planner struct {
	in       Input
	placed   map[string]bool
	load     map[string]int
	byIndex  map[int][]Replica
	budget   int
	rollOK   bool
	out      []Action
	extraIdx []int
}

func newPlanner(in Input) *planner {
	p := &planner{
		in:      in,
		placed:  make(map[string]bool, len(in.Group.HostIDs)),
		load:    make(map[string]int),
		byIndex: make(map[int][]Replica),
		rollOK:  !in.Now.Before(in.RollPausedUntil),
	}
	for _, id := range in.Group.HostIDs {
		p.placed[id] = true
	}
	unavailable := 0
	for _, r := range in.Replicas {
		p.byIndex[r.Index] = append(p.byIndex[r.Index], r)
		if p.placed[r.AgentID] {
			p.load[r.AgentID]++
		}
		if r.State != StateRunning {
			unavailable++
		}
	}
	maxU := in.Group.MaxUnavailable
	if maxU < 1 {
		maxU = 1
	}
	p.budget = maxU - unavailable
	for idx := range p.byIndex {
		if idx >= in.Group.Desired {
			p.extraIdx = append(p.extraIdx, idx)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(p.extraIdx)))
	return p
}

func (p *planner) reachable(agentID string) bool {
	h, ok := p.in.Hosts[agentID]
	return ok && h.Reachable
}

// current reports whether a replica is at the group's generation on a host that
// is still in placement.
func (p *planner) current(r Replica) bool {
	return r.Generation == p.in.Group.Generation && p.placed[r.AgentID]
}

func (p *planner) scaleDown() {
	for _, idx := range p.extraIdx {
		reps := append([]Replica(nil), p.byIndex[idx]...)
		sort.Slice(reps, func(i, j int) bool { return reps[i].ContainerID < reps[j].ContainerID })
		for _, r := range reps {
			if !p.reachable(r.AgentID) {
				continue
			}
			p.remove(r, fmt.Sprintf("scale down: index %d is at or above desired %d", idx, p.in.Group.Desired), false)
		}
	}
}

// keepLess orders replicas of one index: current first, then running, then the
// newer generation, then container id for a stable choice.
func (p *planner) keepLess(reps []Replica) func(i, j int) bool {
	return func(i, j int) bool {
		a, b := reps[i], reps[j]
		ca, cb := p.current(a), p.current(b)
		if ca != cb {
			return ca
		}
		ra, rb := a.State == StateRunning, b.State == StateRunning
		if ra != rb {
			return ra
		}
		if a.Generation != b.Generation {
			return a.Generation > b.Generation
		}
		return a.ContainerID < b.ContainerID
	}
}

func (p *planner) reconcileIndex(i int) {
	reps := append([]Replica(nil), p.byIndex[i]...)
	if len(reps) == 0 {
		if h, ok := p.pickHost(); ok {
			p.create(i, h, fmt.Sprintf("missing index %d: scale to %d", i, p.in.Group.Desired), false)
		}
		return
	}
	sort.Slice(reps, p.keepLess(reps))
	keep, extras := reps[0], reps[1:]

	// Duplicates are only pruned while the kept replica's state is known. An
	// unreachable keep is held, along with its extras.
	if !p.reachable(keep.AgentID) {
		return
	}
	for _, extra := range extras {
		if !p.reachable(extra.AgentID) {
			continue
		}
		// A serving extra stays until the kept replica is running, so an index
		// never goes dark while its replacement is still starting.
		if keep.State == StateRunning || extra.State != StateRunning {
			p.remove(extra, fmt.Sprintf("duplicate index %d: keeping %s", i, keep.ContainerID), false)
		}
	}

	if p.current(keep) {
		if !p.reachable(keep.AgentID) || keep.State == StateRunning {
			return
		}
		p.startIfDue(keep, i)
		return
	}

	if !p.placed[keep.AgentID] {
		// The host left the placement. Start a replacement elsewhere now; the
		// old replica is removed once the replacement is running.
		if !p.reachable(keep.AgentID) {
			return
		}
		if h, ok := p.pickHost(); ok {
			p.create(i, h, fmt.Sprintf("host %s removed from placement: replacing index %d", keep.AgentID, i), false)
		}
		return
	}

	// Stale replica on a placed host: remove and recreate in place, within the
	// rolling budget. Creating needs the same name, so the remove comes first.
	if !p.reachable(keep.AgentID) {
		return
	}
	cost := 0
	if keep.State == StateRunning {
		cost = 1
	}
	if !p.rollOK || p.budget < cost {
		return
	}
	p.load[keep.AgentID]--
	h, ok := p.pickHost()
	if !ok {
		p.load[keep.AgentID]++
		return
	}
	p.budget -= cost
	reason := fmt.Sprintf("rolling: generation %d -> %d", keep.Generation, p.in.Group.Generation)
	p.out = append(p.out, Action{Kind: ActionRemove, AgentID: keep.AgentID, Index: i, ContainerID: keep.ContainerID, Rolling: true, Reason: reason})
	p.create(i, h, reason, true)
}

func (p *planner) startIfDue(r Replica, idx int) {
	if r.State != StateExited && r.State != StateCreated {
		return
	}
	rs := p.in.Restarts[r.ContainerID]
	if p.in.Now.Before(rs.NotBefore) {
		return
	}
	reason := "start: container is " + r.State
	if r.State == StateExited {
		reason = fmt.Sprintf("crash backoff elapsed after %d restarts: start", rs.Count)
	}
	p.out = append(p.out, Action{Kind: ActionStart, AgentID: r.AgentID, Index: idx, ContainerID: r.ContainerID, Reason: reason})
}

// pickHost chooses a host for a new replica among reachable, capable hosts in
// placement order. Spread takes the host with the fewest replicas of the group,
// ties going to the earlier host. Pack takes the first. A fixed host port only
// allows one replica per host, and a containerd host without nerdctl only takes
// host networking with no published ports. A host whose pull of the group's
// image is backing off after a failure (PullBlocked) is skipped.
func (p *planner) pickHost() (string, bool) {
	g := p.in.Group
	var cands []string
	for _, id := range g.HostIDs {
		h, ok := p.in.Hosts[id]
		if !ok || !h.Reachable || !h.CanCreate || h.PullBlocked {
			continue
		}
		if h.HostNetworkOnly && (g.Ports > 0 || (g.Network != "" && g.Network != "host")) {
			continue
		}
		if g.FixedHostPorts && p.load[id] > 0 {
			continue
		}
		cands = append(cands, id)
	}
	if len(cands) == 0 {
		return "", false
	}
	if g.Strategy == "pack" {
		return cands[0], true
	}
	best := cands[0]
	for _, id := range cands[1:] {
		if p.load[id] < p.load[best] {
			best = id
		}
	}
	return best, true
}

func (p *planner) create(idx int, host, reason string, rolling bool) {
	p.out = append(p.out, Action{Kind: ActionCreate, AgentID: host, Index: idx, Rolling: rolling, Reason: reason})
	p.load[host]++
}

func (p *planner) remove(r Replica, reason string, rolling bool) {
	p.out = append(p.out, Action{Kind: ActionRemove, AgentID: r.AgentID, Index: r.Index, ContainerID: r.ContainerID, Rolling: rolling, Reason: reason})
	if p.placed[r.AgentID] {
		p.load[r.AgentID]--
	}
}
