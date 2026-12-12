// Package replicas keeps N copies of one container on hosts the operator
// chooses. It is a controller, not a scheduler: no service discovery, no load
// balancing, and no cross-host failover. A replica on an unreachable host is
// reported and left alone.
//
// The package is split so the decisions can be tested without a database or an
// agent: model.go holds the facts the planner reads (hosts, observed replicas),
// planner.go is a pure function from those facts to actions, validate.go checks
// a group before it is stored, spec.go builds the container each replica runs,
// and controller.go is the loop that holds the lease and carries the actions out.
package replicas

import (
	"fmt"
	"strconv"
	"time"

	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"
)

// Lease, cadence and event source. The lease name is part of the controller
// contract: any backend instance that takes it may act, all others stay idle.
const (
	LeaseName    = "replica-controller"
	LeaseTTL     = 30 * time.Second
	TickInterval = 15 * time.Second
	EventSource  = "replica_controller"
)

// Event-driven reconciliation and image pulls. The tick stays as the fallback
// for everything an event can miss, so none of these is load bearing for
// correctness; they only make the controller quicker.
const (
	// EventDebounce is how long the controller waits after the first replica
	// event of a burst before reconciling, so a crash loop or a mass removal
	// costs one pass, not one per event. It also caps the rate of event passes.
	EventDebounce = 1500 * time.Millisecond
	// RefreshTimeout bounds one POST /api/refresh made before an event pass.
	RefreshTimeout = 5 * time.Second
	// FreshWait is how long an event pass waits for a refreshed host's report
	// to appear in the fleet, which on PostgreSQL is written asynchronously.
	FreshWait = 2 * time.Second
	// FreshPoll is the interval between those fleet re-reads.
	FreshPoll = 100 * time.Millisecond
	// MutationSettle is how long after the controller changes a host its
	// older snapshots are distrusted. Agents report every 10s by default, so a
	// report newer than the change normally exists within this window.
	MutationSettle = 12 * time.Second
	// PullTimeout bounds one image pull, which also bounds the HTTP call.
	PullTimeout = 10 * time.Minute
)

// Labels written on every replica. The read model and the controller both find
// replicas through them, so they are part of the wire contract with the agent.
const (
	LabelNamespace  = "io.conman.namespace"
	LabelGroup      = "io.conman.replicagroup"
	LabelReplica    = "io.conman.replica"
	LabelGeneration = "io.conman.generation"
	// LabelPrefix is reserved. Templates may not set labels under it.
	LabelPrefix = "io.conman."
)

// Action kinds the planner emits. The controller maps each to an agent call.
const (
	ActionCreate = "create"
	ActionStart  = "start"
	ActionRemove = "remove"
)

// Runtime event actions written to runtime_events for every controller action.
const (
	EventCreate = "replica_create"
	EventStart  = "replica_start"
	EventRemove = "replica_remove"
	EventFailed = "replica_failed"
	// EventPull is written when the controller starts pulling a template image
	// onto a host. A failed pull is a replica_failed.
	EventPull = "replica_pull"
)

// Container states the planner acts on. Anything else (paused, restarting,
// removing, dead) is left alone until it settles.
const (
	StateRunning = "running"
	StateExited  = "exited"
	StateCreated = "created"
)

// ScopeKey is the Namespaces scope of a group: conman/<namespace>.
func ScopeKey(namespace string) string { return "conman/" + namespace }

// ContainerName is the name of replica idx of a group. The namespace prefix
// keeps two groups with the same name in different namespaces apart.
func ContainerName(namespace, group string, idx int) string {
	return fmt.Sprintf("%s-%s-%d", namespace, group, idx)
}

// Host is one agent as the planner sees it. Known is false for a host that has
// never reported, so a placement entry for it is an error rather than a wait.
type Host struct {
	ID   string
	Name string
	// Known reports whether the host is in the fleet at all.
	Known bool
	// Reachable reports a report inside the freshness window. Only reachable
	// hosts receive actions.
	Reachable bool
	// CanCreate reports the container.create capability. Reason explains an
	// unsupported result for the validation message.
	CanCreate bool
	Reason    string
	// HostNetworkOnly is set for a containerd host without nerdctl, which can
	// only create containers on the host network and with no published ports.
	HostNetworkOnly bool
	// CanPull reports the image.pull capability. A host without it is never
	// asked to pull; the create is attempted with whatever image it has.
	CanPull bool
	// PullBlocked is set per group while a pull of the group's image on this
	// host is backing off after a failure, so no create is planned there.
	PullBlocked bool
}

// HostsFromFleet indexes the fleet by agent id. A host is reachable when its
// last report is inside workloads.FreshWindow.
func HostsFromFleet(fleet workloads.Fleet, now time.Time) map[string]Host {
	out := make(map[string]Host, len(fleet.Hosts))
	for _, h := range fleet.Hosts {
		hs := Host{
			ID:        h.ID,
			Name:      h.Name,
			Known:     true,
			Reachable: !h.LastReport.IsZero() && now.Sub(h.LastReport) <= workloads.FreshWindow,
		}
		if h.HostInfo != nil {
			if c, ok := h.HostInfo.Capabilities[protocol.CapContainerCreate]; ok {
				hs.CanCreate = c.Supported
				hs.Reason = c.Reason
				hs.HostNetworkOnly = c.Supported && h.RuntimeType == "containerd" && c.Via != "nerdctl"
			} else {
				hs.Reason = "this host does not report the container.create capability"
			}
			if c, ok := h.HostInfo.Capabilities[protocol.CapImagePull]; ok {
				hs.CanPull = c.Supported
			}
		}
		out[h.ID] = hs
	}
	return out
}

// Replica is one container of a group as observed in the fleet.
type Replica struct {
	AgentID       string
	HostName      string
	ContainerID   string
	ContainerName string
	Index         int
	Generation    int64
	State         string
	RestartCount  int
}

// Observe returns the containers of one group across the fleet. Containers
// whose index label does not parse are skipped: they cannot be placed.
func Observe(fleet workloads.Fleet, namespace, group string) []Replica {
	var out []Replica
	for _, h := range fleet.Hosts {
		for _, c := range h.Containers {
			if c.Labels[LabelGroup] != group || c.Labels[LabelNamespace] != namespace {
				continue
			}
			idx, err := strconv.Atoi(c.Labels[LabelReplica])
			if err != nil {
				continue
			}
			gen, _ := strconv.ParseInt(c.Labels[LabelGeneration], 10, 64)
			out = append(out, Replica{
				AgentID:       h.ID,
				HostName:      h.Name,
				ContainerID:   c.ID,
				ContainerName: c.Name,
				Index:         idx,
				Generation:    gen,
				State:         c.State,
				RestartCount:  c.RestartCount,
			})
		}
	}
	return out
}
