package models

import "time"

// RuntimeEvent is one container lifecycle fact, stored for the Namespaces
// (workloads) views: timeline, restart and OOM counts, and CrashLoop detection.
//
// Scope and workload are computed by the server at ingest time from the
// container's labels, so queries by scope never have to join against live
// agent state. Retention is controlled by EVENTS_RETENTION (see events.Retain).
//
// The audit trail (Activity) is a separate table and is not changed by this.
type RuntimeEvent struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// AgentID is the host the event came from (the agent id). Together with
	// ContainerID it indexes per-container history.
	AgentID  string `gorm:"size:64;index:idx_runtime_events_agent_container_ts,priority:1;index:idx_runtime_events_agent_seq,priority:1"`
	Seq      uint64 `gorm:"index:idx_runtime_events_agent_seq,priority:2"`
	HostName string `gorm:"size:255"`
	// TS is the event time as reported by the agent (not the insert time).
	TS            time.Time `gorm:"index;index:idx_runtime_events_scope_ts,priority:2;index:idx_runtime_events_agent_container_ts,priority:3"`
	ScopeKey      string    `gorm:"size:255;index:idx_runtime_events_scope_ts,priority:1"`
	Workload      string    `gorm:"size:255"`
	Pod           string    `gorm:"size:255"`
	ContainerID   string    `gorm:"size:128;index:idx_runtime_events_agent_container_ts,priority:2"`
	ContainerName string    `gorm:"size:255"`
	RuntimeNS     string    `gorm:"size:128"`
	Action        string    `gorm:"size:32;index"`
	ExitCode      *int
	Reason        string `gorm:"size:512"`
	// Source is runtime (engine/containerd event), report (derived from a
	// RestartCount increase in a snapshot), swarm, replica_controller or user.
	Source    string `gorm:"size:24"`
	AttrsJSON string `gorm:"type:text"`
}

// ControllerLease is a row in controller_leases: one named, expiring lock with
// a fencing token. The token increases on every takeover so a stale holder's
// writes can be rejected. See internal/lease.
type ControllerLease struct {
	Name         string    `gorm:"primaryKey;size:64"`
	Holder       string    `gorm:"size:128"`
	FencingToken int64     `gorm:"not null;default:0"`
	ExpiresAt    time.Time `gorm:"not null"`
}
