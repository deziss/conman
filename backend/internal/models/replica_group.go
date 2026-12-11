package models

import "time"

// ReplicaGroup keeps Desired copies of one container template on the hosts in
// Placement. It is a controller target, not a scheduler: the replicas controller
// (internal/replicas) creates, starts, replaces and removes the containers, and
// every replica carries the io.conman.* labels that tie it back to the group.
//
// Generation is bumped on every template or placement change, so the controller
// can tell a stale replica from a current one and roll the group. Scaling does
// not bump it.
type ReplicaGroup struct {
	ID         uint             `gorm:"primaryKey" json:"id"`
	Name       string           `gorm:"size:64;not null;uniqueIndex:idx_replica_group_ns_name,priority:2" json:"name"`
	Namespace  string           `gorm:"size:64;not null;default:default;uniqueIndex:idx_replica_group_ns_name,priority:1" json:"namespace"`
	Template   ReplicaTemplate  `gorm:"type:text;serializer:json" json:"template"`
	Placement  ReplicaPlacement `gorm:"type:text;serializer:json" json:"placement"`
	Desired    int              `gorm:"not null;default:0" json:"desired"`
	Update     ReplicaUpdate    `gorm:"type:text;serializer:json" json:"update"`
	Paused     bool             `gorm:"not null;default:false" json:"paused"`
	Generation int64            `gorm:"not null;default:1" json:"generation"`
	CreatedBy  string           `gorm:"size:255" json:"created_by"`
	CreatedAt  time.Time        `json:"created_at"`
	UpdatedAt  time.Time        `json:"updated_at"`
}

// ReplicaTemplate is the container every replica of a group is created from.
type ReplicaTemplate struct {
	Image         string            `json:"image"`
	Cmd           []string          `json:"cmd"`
	Env           []string          `json:"env"`
	Ports         []ReplicaPort     `json:"ports"`
	Volumes       []string          `json:"volumes"`
	Labels        map[string]string `json:"labels"`
	Resources     ReplicaResources  `json:"resources"`
	RestartPolicy string            `json:"restart_policy"`
	Network       string            `json:"network"`
}

// ReplicaPort publishes one container port. HostPort 0 lets the runtime pick.
type ReplicaPort struct {
	ContainerPort int    `json:"container_port"`
	HostPort      int    `json:"host_port"`
	Protocol      string `json:"protocol"`
}

// ReplicaResources bounds each replica. Zero means unlimited.
type ReplicaResources struct {
	CPUs     float64 `json:"cpus"`
	MemoryMB int64   `json:"memory_mb"`
}

// ReplicaPlacement lists the agent ids replicas may run on and how they spread.
type ReplicaPlacement struct {
	HostIDs  []string `json:"host_ids"`
	Strategy string   `json:"strategy"`
}

// ReplicaUpdate controls rolling replacement: at most MaxUnavailable replicas
// not running at once, with PauseSeconds between batches.
type ReplicaUpdate struct {
	MaxUnavailable int `json:"max_unavailable"`
	PauseSeconds   int `json:"pause_seconds"`
}
