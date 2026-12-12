package workloads

import (
	"time"

	"conman-backend/pkg/protocol"
)

// Health rollup constants. FreshWindow is how recent an agent report must be
// for its scopes to count as fresh; CrashLoop is CrashLoopThreshold die events
// for one container inside CrashLoopWindow.
const (
	FreshWindow         = 2 * time.Minute
	RestartWindow       = time.Hour
	CrashLoopWindow     = 10 * time.Minute
	CrashLoopThreshold  = 3
	defaultCluster      = "default"
	defaultNamespace    = "default"
	containerdNamespace = "default"
)

// Host is one agent as the read model sees it: the facts from its latest
// report. Everything here is raw; scope and ownership are derived by Build.
type Host struct {
	ID          string
	Name        string
	RuntimeType string
	LastReport  time.Time
	HostInfo    *protocol.HostInfo
	Containers  []protocol.Container
	Pods        []protocol.Pod
	// Services are the Swarm services this host reports. Only manager nodes
	// report them; the same service can arrive from several managers.
	Services []protocol.SwarmService
	// SwarmNodes is the swarm's member list as this host sees it. Only manager
	// nodes report it; it is how a worker's node id is joined to a cluster id.
	SwarmNodes []protocol.SwarmNode
}

// Fleet is the set of hosts at one instant.
type Fleet struct {
	Hosts []Host
	AsOf  time.Time
	// ReplicaGroups are the conman replica groups. A group appears in its
	// namespace even with no running container, so a scaled-to-zero group is
	// visible.
	ReplicaGroups []ReplicaGroupRef
}

// ReplicaGroupRef is the part of a replica group the read model needs.
type ReplicaGroupRef struct {
	Namespace string
	Name      string
	Desired   int
}

// Fact is one stored runtime event as the health rollup needs it.
type Fact struct {
	AgentID     string
	ContainerID string
	ScopeKey    string
	Action      string
	Source      string
	TS          time.Time
}

// Placement is where one container belongs. Key is the primary scope; Owner is
// the Kubernetes/Swarm/compose/Podman ownership used for workload grouping.
type Placement struct {
	Key     string
	Kind    string
	Cluster string
	Name    string
	Owner   Ownership
	Hidden  bool
}

// HostRef identifies a host in a scope summary.
type HostRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Counts is running/total container counts.
type Counts struct {
	Running int `json:"running"`
	Total   int `json:"total"`
}

// ScopeSummary is one row of GET /scopes. Field names are the Phase 3 API
// contract; do not rename them without updating docs/plans/2026-12-11.
type ScopeSummary struct {
	Key              string     `json:"key"`
	Kind             string     `json:"kind"`
	Cluster          string     `json:"cluster"`
	Name             string     `json:"name"`
	Hosts            []HostRef  `json:"hosts"`
	Containers       Counts     `json:"containers"`
	Pods             int        `json:"pods"`
	Workloads        int        `json:"workloads"`
	RestartsLastHour int        `json:"restarts_1h"`
	OOMsLastHour     int        `json:"ooms_1h"`
	CrashLoop        bool       `json:"crashloop"`
	LastEventAt      *time.Time `json:"last_event_at"`
	Fresh            bool       `json:"fresh"`
}

// ScopeDetail is GET /scopes/detail: the summary plus the workload tree.
type ScopeDetail struct {
	Scope     ScopeSummary   `json:"scope"`
	Workloads []WorkloadView `json:"workloads"`
}

// WorkloadView is one workload in a scope. Pod containers appear under
// Pods[].Containers; non-pod containers under Containers.
type WorkloadView struct {
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Inferred   bool            `json:"inferred"`
	OwnerKind  string          `json:"owner_kind"`
	Desired    *int            `json:"desired"`
	Running    int             `json:"running"`
	Pods       []PodView       `json:"pods"`
	Containers []ContainerView `json:"containers"`
}

// PodView is a sandbox (Kubernetes pod or Podman pod) on one host.
type PodView struct {
	Name      string `json:"name"`
	UID       string `json:"uid"`
	Namespace string `json:"namespace"`
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	State     string `json:"state"`
	Restarts  int    `json:"restarts"`
	// Labels are the sandbox labels the agent reported (the pod's own labels).
	// Added beyond the Phase 3 contract at the frontend's request; always an
	// object, never null.
	Labels     map[string]string `json:"labels"`
	Containers []ContainerView   `json:"containers"`
}

// ContainerView is one container with its server-derived ownership.
type ContainerView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	HostID       string    `json:"host_id"`
	HostName     string    `json:"host_name"`
	State        string    `json:"state"`
	Status       string    `json:"status"`
	Image        string    `json:"image"`
	RestartCount int       `json:"restart_count"`
	Namespace    string    `json:"namespace"`
	Ownership    Ownership `json:"ownership"`
	CrashLoop    bool      `json:"crashloop"`
	// RuntimeNamespace is the runtime's own namespace (containerd ns), empty
	// for Docker and Podman. Unlike Namespace it never falls back to the
	// Kubernetes label, so log targets can use it as id@ns. Not on the wire.
	RuntimeNamespace string `json:"-"`
}
