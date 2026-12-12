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

	mu            sync.Mutex
	token         int64
	leading       bool
	restarts      map[string]RestartState
	rollPause     map[string]time.Time
	lastReconcile time.Time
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
	}
}

// Run ticks until ctx is cancelled, then releases the lease if it holds it, so
// another instance can take over without waiting for the TTL.
func (c *Controller) Run(ctx context.Context) {
	interval := c.Interval
	if interval <= 0 {
		interval = TickInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	c.tickLogged(ctx)
	for {
		select {
		case <-ctx.Done():
			c.release()
			return
		case <-t.C:
			c.tickLogged(ctx)
		}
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

// Tick runs one reconciliation pass. It returns an error only for failures that
// stop the pass: the lease, the group list, or the fleet read.
func (c *Controller) Tick(ctx context.Context) error {
	err := c.tick(ctx)
	if errors.Is(err, errLeaseLost) {
		return nil
	}
	return err
}

func (c *Controller) tick(ctx context.Context) error {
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
	fleet, err := c.Fleet.Fleet(ctx)
	if err != nil {
		return fmt.Errorf("read fleet: %w", err)
	}
	hosts := HostsFromFleet(fleet, now)

	// Restart history is pruned against the containers the fleet reports, and
	// only once it is old. Pruning against this pass's observations would also
	// drop the entry of a replica this pass creates, since it is not observed yet.
	c.pruneRestarts(fleetContainerIDs(fleet), now)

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
			Hosts:           hosts,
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
		if err := c.execute(ctx, current, acts, hosts, now, token); err != nil {
			return err
		}
	}

	c.mu.Lock()
	c.lastReconcile = now
	c.mu.Unlock()
	return nil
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
func (c *Controller) execute(ctx context.Context, g models.ReplicaGroup, acts []Action, hosts map[string]Host, now time.Time, token int64) error {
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
			c.emit(g, a.AgentID, hostName, id, name, EventCreate, a.Reason, now)
			if err := c.Agents.StartContainer(ctx, a.AgentID, id); err != nil {
				c.bumpRestart(id, c.Now())
				c.emit(g, a.AgentID, hostName, id, name, EventFailed, "start after create failed: "+err.Error(), now)
				continue
			}
			c.bumpRestart(id, c.Now())
			c.emit(g, a.AgentID, hostName, id, name, EventStart, "started after create", now)
		case ActionStart:
			if err := c.Agents.StartContainer(ctx, a.AgentID, a.ContainerID); err != nil {
				c.bumpRestart(a.ContainerID, c.Now())
				c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventFailed, "start failed: "+err.Error(), now)
				continue
			}
			c.bumpRestart(a.ContainerID, c.Now())
			c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventStart, a.Reason, now)
		case ActionRemove:
			if err := c.Agents.RemoveContainer(ctx, a.AgentID, a.ContainerID); err != nil {
				c.emit(g, a.AgentID, hostName, a.ContainerID, name, EventFailed, "remove failed: "+err.Error(), now)
				continue
			}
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
