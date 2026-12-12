package replicas

import (
	"context"
	"sort"
	"strings"
	"sync"

	"conman-backend/internal/events"
	"conman-backend/internal/models"
)

// EventStream is where the controller hears about container events. The
// returned function ends the subscription and closes the channel.
type EventStream interface {
	Subscribe(filter func(models.RuntimeEvent) bool) (<-chan models.RuntimeEvent, func())
}

// StreamSource adapts *events.Stream, which every backend instance feeds from
// the shared runtime_events table, so an event stored by another instance
// still reaches the instance that holds the lease.
type StreamSource struct{ Stream *events.Stream }

// Subscribe implements EventStream.
func (s StreamSource) Subscribe(filter func(models.RuntimeEvent) bool) (<-chan models.RuntimeEvent, func()) {
	sub := s.Stream.Subscribe(filter)
	return sub.C, sub.Close
}

// triggerActions are the runtime event actions that can mean a replica needs
// attention. die covers a crash or a stop (containerd's task exit is mapped to
// it), kill and stop come before the die, oom is a kill by the kernel, and
// destroy is a removal the controller did not make itself.
var triggerActions = map[string]bool{
	"die":     true,
	"destroy": true,
	"oom":     true,
	"kill":    true,
	"stop":    true,
}

type groupKey struct{ Namespace, Name string }

// replicaEvent reports whether ev is a runtime event for a replica container
// that should wake the controller. Events are tagged with scope and workload at
// ingest from the container's labels, so a replica of group web in namespace
// shop is scope conman/shop and workload web. The controller's own events are
// skipped: they are the result of a pass, not a reason for another one.
func replicaEvent(ev models.RuntimeEvent) (groupKey, string, bool) {
	if !triggerActions[ev.Action] || ev.Source == EventSource || ev.AgentID == "" {
		return groupKey{}, "", false
	}
	ns, ok := strings.CutPrefix(ev.ScopeKey, "conman/")
	if !ok || ns == "" || ev.Workload == "" {
		return groupKey{}, "", false
	}
	return groupKey{Namespace: ns, Name: ev.Workload}, ev.AgentID, true
}

// isReplicaEvent is the subscription filter. It runs under the stream's lock,
// so it must stay cheap and never block.
func isReplicaEvent(ev models.RuntimeEvent) bool {
	_, _, ok := replicaEvent(ev)
	return ok
}

// hints collects what the events of one debounce window pointed at: the groups
// to reconcile and the hosts whose state must be fresh first.
type hints struct {
	mu     sync.Mutex
	groups map[groupKey]struct{}
	hosts  map[string]struct{}
}

func (h *hints) add(g groupKey, host string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.groups == nil {
		h.groups = make(map[groupKey]struct{})
		h.hosts = make(map[string]struct{})
	}
	h.groups[g] = struct{}{}
	h.hosts[host] = struct{}{}
}

// passScope narrows an event pass to the groups and hosts the events named.
type passScope struct {
	groups map[groupKey]bool
	hosts  []string
}

// take returns what has accumulated and empties the set.
func (h *hints) take() passScope {
	h.mu.Lock()
	defer h.mu.Unlock()
	sc := passScope{groups: make(map[groupKey]bool, len(h.groups))}
	for g := range h.groups {
		sc.groups[g] = true
	}
	for host := range h.hosts {
		sc.hosts = append(sc.hosts, host)
	}
	sort.Strings(sc.hosts)
	h.groups, h.hosts = nil, nil
	return sc
}

// collect moves events from the subscription into the hint set and nudges the
// run loop. It never blocks on the run loop, so a pass that is busy pulling an
// image does not make the stream drop events, and it ends with ctx.
func (c *Controller) collect(ctx context.Context, ch <-chan models.RuntimeEvent, h *hints, kick chan<- struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			g, host, ok := replicaEvent(ev)
			if !ok {
				continue
			}
			h.add(g, host)
			select {
			case kick <- struct{}{}:
			default:
			}
		}
	}
}
