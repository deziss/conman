package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

// defaultInspectInterval is the longest a cached inspect result is trusted when
// INSPECT_INTERVAL is unset.
const defaultInspectInterval = 60 * time.Second

// inspectEntry is one container's cached inspect result.
type inspectEntry struct {
	facts  runtime.ContainerFacts
	status string // Status string the entry was taken under
	at     time.Time
	dirty  bool // an event arrived for the container since the inspect
}

// inspectCache holds per-container inspect facts. Inspect is the expensive call,
// so it runs only when a container is first seen, its Status string changes, an
// event arrives for it, or the entry is older than the interval. The zero value
// is usable and uses defaultInspectInterval.
type inspectCache struct {
	mu       sync.Mutex
	interval time.Duration
	entries  map[string]*inspectEntry
}

func newInspectCache(interval time.Duration) *inspectCache {
	if interval <= 0 {
		interval = defaultInspectInterval
	}
	return &inspectCache{interval: interval, entries: make(map[string]*inspectEntry)}
}

// due reports whether id needs a fresh inspect given its current Status string.
func (c *inspectCache) due(id, status string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok || e.dirty || e.status != status {
		return true
	}
	interval := c.interval
	if interval <= 0 {
		interval = defaultInspectInterval
	}
	return now.Sub(e.at) >= interval
}

// store records a fresh inspect result for id.
func (c *inspectCache) store(id, status string, facts runtime.ContainerFacts, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*inspectEntry)
	}
	c.entries[id] = &inspectEntry{facts: facts, status: status, at: now}
}

// invalidate marks id for re-inspection on the next pass. Unknown ids need no
// marking because they are already due.
func (c *inspectCache) invalidate(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[id]; ok {
		e.dirty = true
	}
}

// get returns the cached facts for id.
func (c *inspectCache) get(id string) (runtime.ContainerFacts, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok {
		return runtime.ContainerFacts{}, false
	}
	return e.facts, true
}

// retainOnly drops entries for containers that no longer exist.
func (c *inspectCache) retainOnly(live map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.entries {
		if !live[id] {
			delete(c.entries, id)
		}
	}
}

// applyFacts copies cached facts onto a container list entry. Fields the list
// call already filled (RestartCount) are kept.
func applyFacts(c *protocol.Container, f runtime.ContainerFacts) {
	if c.RestartCount == 0 {
		c.RestartCount = f.RestartCount
	}
	c.StartedAt = f.StartedAt
	c.FinishedAt = f.FinishedAt
	c.ExitCode = f.ExitCode
	c.OOMKilled = f.OOMKilled
	c.Health = f.Health
}

// inspectFacts performs the inspect call. The detail call is preferred because
// it also carries the device requests used for GPU attribution. Providers that
// do not support it fall back to the protocol-level inspect.
func (a *Agent) inspectFacts(ctx context.Context, id string) (runtime.ContainerFacts, error) {
	detail, err := a.runtime.InspectContainerDetail(ctx, id)
	if err == nil {
		return runtime.FactsFromInspect(detail), nil
	}
	if !errors.Is(err, runtime.ErrNotSupported) {
		return runtime.ContainerFacts{}, err
	}
	pc, err := a.runtime.InspectContainer(ctx, id)
	if err != nil {
		return runtime.ContainerFacts{}, err
	}
	return runtime.ContainerFacts{
		RestartCount: pc.RestartCount,
		StartedAt:    pc.StartedAt,
		FinishedAt:   pc.FinishedAt,
		ExitCode:     pc.ExitCode,
		OOMKilled:    pc.OOMKilled,
		Health:       pc.Health,
	}, nil
}

// refreshContainerFacts inspects the containers that are due and copies the
// cached facts onto the current container list. It replaces the slice rather
// than editing elements in place, because buildReport may be marshalling the
// old one on another goroutine.
func (a *Agent) refreshContainerFacts(ctx context.Context) {
	a.mu.RLock()
	list := append([]protocol.Container(nil), a.containers...)
	a.mu.RUnlock()

	now := time.Now()
	live := make(map[string]bool, len(list))
	for _, c := range list {
		live[c.ID] = true
		if !a.ext.inspect.due(c.ID, c.Status, now) {
			continue
		}
		facts, err := a.inspectFacts(ctx, c.ID)
		if err != nil {
			// Keep the previous facts; the container may have just been removed.
			continue
		}
		a.ext.inspect.store(c.ID, c.Status, facts, now)
	}
	a.ext.inspect.retainOnly(live)

	for i := range list {
		if f, ok := a.ext.inspect.get(list[i].ID); ok {
			applyFacts(&list[i], f)
		}
	}

	a.mu.Lock()
	a.containers = list
	a.mu.Unlock()
}

// invalidateContainerFacts is called for every container event so the next
// collection re-inspects that container.
func (a *Agent) invalidateContainerFacts(id string) {
	if id != "" {
		a.ext.inspect.invalidate(id)
	}
}
