package replicas

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"conman-backend/internal/lease"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"

	"gorm.io/gorm"
)

// AgentClient carries out controller actions through the agent HTTP API. The
// api package implements it on top of the same proxy path the browser uses.
type AgentClient interface {
	// CreateContainer creates a replica and returns its container id. It does
	// not start the container.
	CreateContainer(ctx context.Context, agentID string, spec ContainerSpec) (string, error)
	StartContainer(ctx context.Context, agentID, containerID string) error
	RemoveContainer(ctx context.Context, agentID, containerID string) error
	// HasImage reports whether the host already has the image, without
	// contacting a registry. An error means "unknown", and the controller then
	// pulls.
	HasImage(ctx context.Context, agentID, image string) (bool, error)
	// Pull makes the exact image reference (tag or digest) available on the
	// host and returns once the pull has finished.
	Pull(ctx context.Context, agentID, image string) error
	// Refresh asks the agent for a fresh report and applies it, so the next
	// fleet read reflects what the host is running now. It is the same call the
	// backend makes after every mutation.
	Refresh(ctx context.Context, agentID string) error
}

// EventSink receives runtime events. *events.Store satisfies it.
type EventSink interface {
	Enqueue(ev models.RuntimeEvent) bool
}

// GroupLister loads the replica groups the controller reconciles.
type GroupLister func(ctx context.Context) ([]models.ReplicaGroup, error)

// Controller reconciles replica groups. Only the holder of the replica-controller
// lease acts; every other instance renews nothing and does nothing. The fencing
// token from Acquire is re-checked before each group's actions.
type Controller struct {
	Groups   GroupLister
	Fleet    workloads.FleetSource
	Agents   AgentClient
	Events   EventSink
	Lease    *lease.Lease
	Holder   string
	Interval time.Duration
	Now      func() time.Time
	// Entitled reports whether the licence allows replica groups to run. When
	// it returns false the controller does nothing, so a downgraded install
	// does not keep running a feature it no longer has. Nil means entitled.
	Entitled func() bool
	// Stream delivers runtime events. When set, Run also reconciles shortly
	// after a replica container dies, is killed, runs out of memory or is
	// destroyed. Nil leaves the controller on the tick alone.
	Stream EventStream
	// Debounce, KeepAlive, FreshWait and FreshPoll default to EventDebounce,
	// LeaseTTL/3, FreshWait and FreshPoll when zero. Tests shorten them.
	Debounce  time.Duration
	KeepAlive time.Duration
	FreshWait time.Duration
	FreshPoll time.Duration

	// passMu serialises passes: the tick, event passes and direct Tick calls
	// never overlap, so a pass always plans against what the last one did.
	passMu        sync.Mutex
	mu            sync.Mutex
	token         int64
	leading       bool
	restarts      map[string]RestartState
	rollPause     map[string]time.Time
	lastReconcile time.Time
	// mutated is when the controller last changed each host. A snapshot older
	// than that does not show the change, so it is not planned from.
	mutated map[string]time.Time
	// pullFail is the pull backoff per (host, image).
	pullFail map[pullKey]RestartState
}

// Status is what this process knows about the controller. Leading and the
// reconcile time are local: on another instance they are not visible here.
type Status struct {
	Leading         bool
	LastReconcileAt *time.Time
}

// NewHolderID returns an id unique to this process, for the lease holder field.
func NewHolderID() string {
	host, _ := os.Hostname()
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), hex.EncodeToString(b[:]))
}

// NewController wires a controller with the default cadence.
func NewController(groups GroupLister, fleet workloads.FleetSource, agents AgentClient, events EventSink, l *lease.Lease, holder string) *Controller {
	return &Controller{
		Groups:    groups,
		Fleet:     fleet,
		Agents:    agents,
		Events:    events,
		Lease:     l,
		Holder:    holder,
		Interval:  TickInterval,
		Now:       time.Now,
		restarts:  make(map[string]RestartState),
		rollPause: make(map[string]time.Time),
		mutated:   make(map[string]time.Time),
		pullFail:  make(map[pullKey]RestartState),
	}
}

// Run reconciles on the tick and, when Stream is set, shortly after a replica
// container dies or is removed, until ctx is cancelled. It then releases the
// lease if it holds it, so another instance can take over without waiting for
// the TTL.
//
// The tick is the fallback that never goes away: events can be dropped (a slow
// subscriber, a restart), arrive for a container whose labels were not known,
// or be older than a crash-backoff that has since elapsed, and the tick repairs
// all of that. Events only make the common case quick.
func (c *Controller) Run(ctx context.Context) {
	interval := c.Interval
	if interval <= 0 {
		interval = TickInterval
	}
	debounce := c.Debounce
	if debounce <= 0 {
		debounce = EventDebounce
	}
	t := time.NewTicker(interval)
	defer t.Stop()

	pending := &hints{}
	kick := make(chan struct{}, 1)
	var (
		timer  *time.Timer
		timerC <-chan time.Time
	)
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	if c.Stream != nil {
		ch, closeSub := c.Stream.Subscribe(isReplicaEvent)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.collect(ctx, ch, pending, kick)
		}()
		// Run returns only after ctx is done, which is what ends collect, so
		// the wait cannot hang and no goroutine outlives the controller.
		defer func() {
			wg.Wait()
			closeSub()
		}()
	}

	c.tickLogged(ctx)
	for {
		select {
		case <-ctx.Done():
			c.release()
			return
		case <-t.C:
			c.tickLogged(ctx)
		case <-kick:
			// The first event of a burst opens the window; the rest of the
			// burst only adds to the hints. One pass answers all of them, and
			// the next can start no sooner than one window later.
			if timerC == nil {
				timer = time.NewTimer(debounce)
				timerC = timer.C
			}
		case <-timerC:
			timerC = nil
			c.eventPass(ctx, pending.take())
		}
	}
}

// eventPass reconciles the groups the events named. A standby does nothing: it
// has no lease to act under, and the tick takes over if the leader is gone.
func (c *Controller) eventPass(ctx context.Context, sc passScope) {
	if len(sc.groups) == 0 || !c.Status().Leading {
		return
	}
	err := c.reconcile(ctx, &sc)
	if errors.Is(err, errLeaseLost) {
		return
	}
	if err != nil && ctx.Err() == nil {
		log.Printf("replica controller: event pass: %v", err)
	}
}

func (c *Controller) tickLogged(ctx context.Context) {
	if err := c.Tick(ctx); err != nil && ctx.Err() == nil {
		log.Printf("replica controller: %v", err)
	}
}

func (c *Controller) release() {
	c.mu.Lock()
	token, leading := c.token, c.leading
	c.leading = false
	c.mu.Unlock()
	if leading {
		if err := c.Lease.Release(LeaseName, c.Holder, token); err != nil && !errors.Is(err, lease.ErrNotHeld) {
			log.Printf("replica controller: release lease: %v", err)
		}
	}
}

// Status reports this process's view of the controller.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Leading: c.leading}
	if !c.lastReconcile.IsZero() {
		t := c.lastReconcile
		s.LastReconcileAt = &t
	}
	return s
}

// Tick runs one full reconciliation pass. It returns an error only for failures
// that stop the pass: the lease, the group list, or the fleet read.
func (c *Controller) Tick(ctx context.Context) error {
	err := c.reconcile(ctx, nil)
	if errors.Is(err, errLeaseLost) {
		return nil
	}
	return err
}

// reconcile is one pass. A nil scope is the full tick: every group, on whatever
// the fleet currently says. A scope is an event pass: only the groups the
// events named, after the hosts they came from were asked for a fresh report.
func (c *Controller) reconcile(ctx context.Context, sc *passScope) error {
	c.passMu.Lock()
	defer c.passMu.Unlock()

	now := c.Now()
	if c.Entitled != nil && !c.Entitled() {
		c.setLeading(false, 0)
		return nil
	}
	token, ok, err := c.Lease.Acquire(LeaseName, c.Holder, LeaseTTL)
	if err != nil {
		c.setLeading(false, 0)
		return fmt.Errorf("acquire lease: %w", err)
	}
	c.setLeading(ok, token)
	if !ok {
		return nil
	}

	groups, err := c.Groups(ctx)
	if err != nil {
		return fmt.Errorf("list replica groups: %w", err)
	}
	if sc != nil {
		groups = scopeGroups(groups, sc)
		if len(groups) == 0 {
			return nil
		}
	}
	fleet, unverified, err := c.readFleet(ctx, sc)
	if err != nil {
		return fmt.Errorf("read fleet: %w", err)
	}
	hosts := HostsFromFleet(fleet, now)
	c.holdStale(hosts, fleet, unverified, now)

	// Restart history is pruned against the containers the fleet reports, and
	// only once it is old. Pruning against this pass's observations would also
	// drop the entry of a replica this pass creates, since it is not observed yet.
	c.pruneRestarts(fleetContainerIDs(fleet), now)
	c.pruneBackoffs(now)

	pulls := newPullSet()
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := g.Namespace + "/" + g.Name
		observed := Observe(fleet, g.Namespace, g.Name)
		c.noteHealthy(observed, now)

		acts := Plan(Input{
			Group:           GroupStateFrom(g),
			Replicas:        observed,
			Hosts:           c.hostsFor(g.Template.Image, hosts, now),
			Restarts:        c.restartSnapshot(),
			Now:             now,
			RollPausedUntil: c.rollPauseUntil(key),
		})
		if len(acts) == 0 {
			continue
		}
		// Fencing: a holder that lost the lease while planning must not act.
		if err := c.renew(token); err != nil {
			return err
		}
		// The group list was read at the start of the pass. A group deleted or
		// paused since then must not get one more round of actions.
		current, live, err := c.currentGroup(ctx, g)
		if err != nil {
			return fmt.Errorf("re-read replica group: %w", err)
		}
		if !live {
			continue
		}
		if err := c.execute(ctx, current, acts, hosts, now, token, pulls); err != nil {
			return err
		}
	}

	if sc == nil {
		c.mu.Lock()
		c.lastReconcile = now
		c.mu.Unlock()
	}
	return nil
}

// scopeGroups keeps the groups an event pass was asked about.
func scopeGroups(groups []models.ReplicaGroup, sc *passScope) []models.ReplicaGroup {
	var out []models.ReplicaGroup
	for _, g := range groups {
		if sc.groups[groupKey{Namespace: g.Namespace, Name: g.Name}] {
			out = append(out, g)
		}
	}
	return out
}

// readFleet reads the fleet the pass plans from. For an event pass the hosts
// the events came from are first asked for a fresh report: the stored snapshot
// is up to a collect interval old (10s by default), so it can still show a
// replica that just died as running, or one that was just removed as present,
// and a pass that trusts it would do nothing and wait for the tick.
//
// A refreshed report is applied in memory at once, but on PostgreSQL the fleet
// is read back from the snapshot table, which a worker writes asynchronously.
// So the fleet is re-read, for at most FreshWait, until every refreshed host
// shows a report from after the refresh began. A host that never does, or whose
// refresh failed, is returned in unverified and held by the caller: the pass
// neither creates nor removes anything on a host whose state it cannot see.
func (c *Controller) readFleet(ctx context.Context, sc *passScope) (workloads.Fleet, map[string]bool, error) {
	if sc == nil || len(sc.hosts) == 0 {
		fleet, err := c.Fleet.Fleet(ctx)
		return fleet, nil, err
	}
	began := c.Now()
	unverified := c.refreshHosts(ctx, sc.hosts)

	wait, poll := c.FreshWait, c.FreshPoll
	if wait <= 0 {
		wait = FreshWait
	}
	if poll <= 0 {
		poll = FreshPoll
	}
	deadline := time.Now().Add(wait)
	for {
		fleet, err := c.Fleet.Fleet(ctx)
		if err != nil {
			return fleet, nil, err
		}
		behind := behindHosts(fleet, sc.hosts, unverified, began)
		if len(behind) == 0 || !time.Now().Before(deadline) {
			for _, id := range behind {
				unverified[id] = true
			}
			return fleet, unverified, nil
		}
		select {
		case <-ctx.Done():
			return fleet, nil, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// refreshHosts asks each host for a fresh report, in parallel, and returns the
// hosts that could not be refreshed.
func (c *Controller) refreshHosts(ctx context.Context, hostIDs []string) map[string]bool {
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed = make(map[string]bool)
	)
	for _, id := range hostIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			rctx, cancel := context.WithTimeout(ctx, RefreshTimeout)
			defer cancel()
			if err := c.Agents.Refresh(rctx, id); err != nil {
				if ctx.Err() == nil {
					log.Printf("replica controller: refresh %s: %v", id, err)
				}
				mu.Lock()
				failed[id] = true
				mu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return failed
}

// behindHosts lists the refreshed hosts whose latest report is older than the
// start of the refresh, or that the fleet does not know at all.
func behindHosts(fleet workloads.Fleet, hostIDs []string, skip map[string]bool, began time.Time) []string {
	last := make(map[string]time.Time, len(fleet.Hosts))
	for _, h := range fleet.Hosts {
		last[h.ID] = h.LastReport
	}
	var behind []string
	for _, id := range hostIDs {
		if skip[id] {
			continue
		}
		if t, ok := last[id]; !ok || t.Before(began) {
			behind = append(behind, id)
		}
	}
	return behind
}

// holdStale marks as unreachable, for this pass only, every host whose state
// the pass cannot trust: a refresh that failed or never showed up, and a host
// the controller changed within MutationSettle whose newest report is older
// than that change. The planner holds replicas on an unreachable host and never
// places a new one there, so a stale view cannot cause a duplicate create.
func (c *Controller) holdStale(hosts map[string]Host, fleet workloads.Fleet, unverified map[string]bool, now time.Time) {
	last := make(map[string]time.Time, len(fleet.Hosts))
	for _, h := range fleet.Hosts {
		last[h.ID] = h.LastReport
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, h := range hosts {
		hold := unverified[id]
		if mut, ok := c.mutated[id]; ok && now.Sub(mut) < MutationSettle && last[id].Before(mut) {
			hold = true
		}
		if hold && h.Reachable {
			h.Reachable = false
			hosts[id] = h
		}
	}
}

// noteMutation records that the controller changed a host.
func (c *Controller) noteMutation(agentID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mutated[agentID] = c.Now()
}

// pruneBackoffs forgets mutation times past their window and pull backoffs
// that ended long ago, so neither map grows with churn.
func (c *Controller) pruneBackoffs(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, t := range c.mutated {
		if now.Sub(t) >= MutationSettle {
			delete(c.mutated, id)
		}
	}
	for k, st := range c.pullFail {
		if now.Sub(st.NotBefore) >= BackoffMax {
			delete(c.pullFail, k)
		}
	}
}

func (c *Controller) setLeading(leading bool, token int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.leading = leading
	if leading {
		c.token = token
	}
}

func (c *Controller) restartSnapshot() map[string]RestartState {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]RestartState, len(c.restarts))
	for k, v := range c.restarts {
		out[k] = v
	}
	return out
}

func (c *Controller) rollPauseUntil(key string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rollPause[key]
}

// noteHealthy forgets a container's restart history once it has run for
// RestartResetAfter, so a long-lived replica that crashes much later starts
// from the first backoff again.
func (c *Controller) noteHealthy(observed []Replica, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range observed {
		rs, ok := c.restarts[r.ContainerID]
		if ok && r.State == StateRunning && !rs.LastStart.IsZero() && now.Sub(rs.LastStart) >= RestartResetAfter {
			delete(c.restarts, r.ContainerID)
		}
	}
}

// pruneRestarts drops restart history for containers that are gone from the
// fleet and whose last start is at least RestartResetAfter old. That keeps the
// map bounded, and a backoff still in force is never dropped early.
func (c *Controller) pruneRestarts(live map[string]bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, rs := range c.restarts {
		if !live[id] && now.Sub(rs.LastStart) >= RestartResetAfter {
			delete(c.restarts, id)
		}
	}
}

// fleetContainerIDs returns the id of every container the fleet reports.
func fleetContainerIDs(fleet workloads.Fleet) map[string]bool {
	live := make(map[string]bool)
	for _, h := range fleet.Hosts {
		for _, ct := range h.Containers {
			live[ct.ID] = true
		}
	}
	return live
}

// bumpRestart records a start at now and sets the next allowed start.
func (c *Controller) bumpRestart(containerID string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rs := c.restarts[containerID]
	rs.Count++
	rs.LastStart = now
	rs.NotBefore = now.Add(Backoff(rs.Count))
	c.restarts[containerID] = rs
}

func (c *Controller) setRollPause(key string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rollPause[key] = until
}

// execute carries out one group's actions in order. A failed action is logged
// as replica_failed and the pass goes on, so one bad host cannot stall the rest.
//
// Images are made available first, for the whole batch, before anything is
// removed: a rolling replacement is a remove followed by a create, and pulling
// between the two would leave the index dark for as long as the pull takes. A
// create whose pull failed is dropped, and so is the remove it was paired with.
func (c *Controller) execute(ctx context.Context, g models.ReplicaGroup, acts []Action, hosts map[string]Host, now time.Time, token int64, pulls *pullSet) error {
	acts, err := c.preparePulls(ctx, g, acts, hosts, token, pulls)
	if err != nil {
		return err
	}
	rolling := false
	for i, a := range acts {
		// Re-fence before every action after the first: a slow agent call can
		// outlast the lease, and a standby may have taken over meanwhile.
		if i > 0 {
			if err := c.renew(token); err != nil {
				return err
			}
		}
		if a.Rolling {
			rolling = true
		}
		name := ContainerName(g.Namespace, g.Name, a.Index)
		hostName := hosts[a.AgentID].Name
		switch a.Kind {
		case ActionCreate:
			id, err := c.Agents.CreateContainer(ctx, a.AgentID, BuildSpec(g, a.Index))
			if err != nil {
				c.emit(g, a.AgentID, hostName, "", name, EventFailed, "create failed: "+err.Error(), now)
				continue
			}
			c.noteMutation(a.AgentID)
			c.emit(g, a.AgentID, hostName, id, name, EventCreate, a.Reason, now)
			if err := c.Agents.StartContainer(ctx, a.AgentID, id); err != nil {
				c.bumpRestart(id, c.Now())
				c.emit(g, a.AgentID, hostName, id, name, EventFailed, "start after create failed: "+err.Error(), now)
				continue
			}
			c.bumpRestart(id, c.Now())
			c.noteMutation(a.AgentID)
			c.emit(g, a.AgentID, hostName, id, name, EventStart, "started after create", now)
		case ActionStart:
			if err := c.Agents.StartContainer(ctx, a.AgentID, a.ContainerID); err != nil {
				c.bumpRestart(a.ContainerID, c.Now())
				c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventFailed, "start failed: "+err.Error(), now)
				continue
			}
			c.bumpRestart(a.ContainerID, c.Now())
			c.noteMutation(a.AgentID)
			c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventStart, a.Reason, now)
		case ActionRemove:
			if err := c.Agents.RemoveContainer(ctx, a.AgentID, a.ContainerID); err != nil {
				c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventFailed, "remove failed: "+err.Error(), now)
				continue
			}
			c.noteMutation(a.AgentID)
			c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventRemove, a.Reason, now)
		}
	}
	if rolling && g.Update.PauseSeconds > 0 {
		c.setRollPause(g.Namespace+"/"+g.Name, now.Add(time.Duration(g.Update.PauseSeconds)*time.Second))
	}
	return nil
}

// errLeaseLost ends a pass quietly: another instance now leads.
var errLeaseLost = errors.New("replica controller lost the lease")

// renew extends the lease under token. Losing it marks this instance as not
// leading and returns errLeaseLost, which Tick treats as a clean stop.
func (c *Controller) renew(token int64) error {
	if err := c.Lease.Renew(LeaseName, c.Holder, token, LeaseTTL); err != nil {
		if errors.Is(err, lease.ErrNotHeld) {
			c.setLeading(false, 0)
			return errLeaseLost
		}
		return fmt.Errorf("renew lease: %w", err)
	}
	return nil
}

// currentGroup re-reads g from the group list. live is false when the group
// was deleted or paused after the pass started.
func (c *Controller) currentGroup(ctx context.Context, g models.ReplicaGroup) (models.ReplicaGroup, bool, error) {
	groups, err := c.Groups(ctx)
	if err != nil {
		return g, false, err
	}
	for _, cur := range groups {
		if cur.ID == g.ID {
			return cur, !cur.Paused, nil
		}
	}
	return g, false, nil
}

// maxReasonLen matches the runtime_events.reason column.
const maxReasonLen = 512

func (c *Controller) emit(g models.ReplicaGroup, agentID, hostName, containerID, containerName, action, reason string, now time.Time) {
	if c.Events == nil {
		return
	}
	if len(reason) > maxReasonLen {
		reason = reason[:maxReasonLen]
	}
	c.Events.Enqueue(models.RuntimeEvent{
		AgentID:       agentID,
		HostName:      hostName,
		TS:            now.UTC(),
		ScopeKey:      ScopeKey(g.Namespace),
		Workload:      g.Name,
		ContainerID:   containerID,
		ContainerName: containerName,
		Action:        action,
		Reason:        reason,
		Source:        EventSource,
	})
}

// ListGroups returns a GroupLister that reads replica_groups.
func ListGroups(db *gorm.DB) GroupLister {
	return func(ctx context.Context) ([]models.ReplicaGroup, error) {
		var rows []models.ReplicaGroup
		err := db.WithContext(ctx).Find(&rows).Error
		return rows, err
	}
}
