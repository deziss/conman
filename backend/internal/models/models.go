package models

import (
	"time"

	"gorm.io/gorm"
)

type ContextKey string

const (
	UserContextKey    ContextKey = "user"
	RoleContextKey    ContextKey = "role"
	LicenseContextKey ContextKey = "license"
)

type User struct {
	gorm.Model
	Email    string `gorm:"uniqueIndex"`
	Password string `json:"-"` // bcrypt hash — never serialized
	FullName string
	Role     string // "admin", "operator", "viewer"
}

type APIKey struct {
	gorm.Model
	Key        string `gorm:"uniqueIndex" json:"-"` // full secret — never serialized (see api.apiKeyResponse)
	Name       string
	UserID     uint
	User       User
	Role       string // Effective role for this key
	LastUsedAt int64
	ExpiresAt  int64 // 0 for no expiry
}

type Environment struct {
	gorm.Model
	Name      string `gorm:"uniqueIndex"`
	APIURL    string
	AuthToken string // Encrypted ideally, plain for now
	IsLocal   bool
}

type Container struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Status      string   `json:"status"`
	State       string   `json:"state"`
	Image       string   `json:"image"`
	Created     int64    `json:"created"`
	Ports       []string `json:"ports"`
	IPAddress   string   `json:"ip_address"`
	CPUUsage    string   `json:"cpu_usage"`
	MemoryUsage string   `json:"memory_usage"`
	DiskIO      string   `json:"disk_io"` // New field for Disk I/O
}

type ContainerAction struct {
	Message string `json:"message"`
}

type Image struct {
	ID              string   `json:"id"`
	Repo            string   `json:"repo"`
	Tags            []string `json:"tags"`
	Size            int64    `json:"size"`
	Created         int64    `json:"created"`
	Status          string   `json:"status"`           // "used" or "unused"
	UpdateAvailable bool     `json:"update_available"` // Default false for now
}

type SystemInfo struct {
	Containers      int    `json:"Containers"`
	Images          int    `json:"Images"`
	DockerVersion   string `json:"ServerVersion"`
	MemoryTotal     int64  `json:"MemTotal"`
	CPUCount        int    `json:"NCPU"`
	Name            string `json:"Name"`
	KernelVersion   string `json:"KernelVersion"`
	OperatingSystem string `json:"OperatingSystem"`
	Architecture    string `json:"Architecture"`
}

type SystemStats struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryTotal   uint64  `json:"memory_total"`
	MemoryUsed    uint64  `json:"memory_used"`
	MemoryPercent float64 `json:"memory_percent"`
	DiskTotal     uint64  `json:"disk_total"`
	DiskUsed      uint64  `json:"disk_used"`
	DiskPercent   float64 `json:"disk_percent"`
}

type Agent struct {
	gorm.Model
	AgentID       string `gorm:"uniqueIndex"`
	Name          string
	Status        string // "healthy", "offline"
	LastHeartbeat time.Time
	LastReport    time.Time
	Mode          string
	Approved      bool   // For potential approval workflow
	HostInfo      []byte // JSON encoded host info
	ScrapeURL     string
	RuntimeType   string // "docker", "podman", "containerd"
	Tags          []byte // JSON array of string tags for fleet filtering (e.g. ["prod","us-east"])
}

type Stack struct {
	gorm.Model
	Name           string `gorm:"uniqueIndex"`
	ComposeContent string // content of docker-compose.yml
	EnvContent     string // content of .env
	Status         string // "active", "stopped", "error"
	Message        string // Last error or status message
	// WebhookSecret authenticates POST /webhooks/stacks/{id} (unauthenticated
	// route, used by CI/CD). Callers must send an
	// X-Webhook-Signature: sha256=<hex HMAC-SHA256 of the raw request body>
	// header computed with this secret. Never serialized except once, right
	// after CreateStack generates it.
	WebhookSecret string `json:"-"`
}

// AlertRule defines an alert condition that is periodically evaluated.
type AlertRule struct {
	gorm.Model
	Name    string `gorm:"uniqueIndex"`
	Type    string // "agent_offline", "container_stopped", "resource_threshold"
	Config  []byte // JSON config for the rule (thresholds, filters, etc.)
	Enabled bool   `gorm:"default:true"`
}

// AlertChannel defines a notification destination for fired alerts.
type AlertChannel struct {
	gorm.Model
	Name   string `gorm:"uniqueIndex"`
	Type   string // "webhook", "slack", "email"
	Config []byte // JSON config (url, headers, etc.)
}

// AlertEvent records a fired alert instance.
type AlertEvent struct {
	gorm.Model
	RuleID   uint
	Rule     AlertRule
	AgentID  string
	Message  string
	FiredAt  time.Time
	Resolved bool
}

// AgentSnapshot stores the latest full report from an agent, persisted to DB
// so agent state survives backend restarts and can be shared across instances.
type AgentSnapshot struct {
	gorm.Model
	AgentID    string    `gorm:"uniqueIndex"`
	ReportJSON []byte    `gorm:"type:bytes"` // Compressed JSON of full AgentState
	Timestamp  time.Time // When this snapshot was last updated
}

// Activity records any full-system event or user-initiated action across the cluster.
// Tracks container crashes, OOM killer kills, external CLI changes, user actions, etc.
type Activity struct {
	gorm.Model
	AgentID      string    `gorm:"index" json:"agent_id"`
	AgentName    string    `json:"agent_name"`
	Type         string    `gorm:"index" json:"type"`                    // "container", "image", "volume", "network", "stack", "host", "user", "system"
	Action       string    `gorm:"index" json:"action"`                  // "oom_killed", "crashed", "stopped", "started", "restarted", "created", "deleted", "unhealthy", "killed", "login", etc.
	Severity     string    `gorm:"index;default:'info'" json:"severity"` // "info", "warning", "error", "critical"
	TargetID     string    `json:"target_id"`                            // Container ID, Image ID, Volume Name, etc.
	TargetName   string    `gorm:"index" json:"target_name"`             // Container Name, Image Tag, Volume Name, etc.
	Actor        string    `json:"actor"`                                // "user:admin@example.com", "system:oom-killer", "docker-engine", "external-cli", "host-system"
	ActorType    string    `json:"actor_type"`                           // "user", "system", "engine", "external"
	Details      string    `json:"details"`                              // Detailed description (e.g. "Container killed due to Out of Memory (OOM, Exit Code 137)")
	ExitCode     string    `json:"exit_code,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	MetadataJSON []byte    `gorm:"type:bytes" json:"metadata,omitempty"`
	Timestamp    time.Time `gorm:"index" json:"timestamp"`
}

// VulnerabilityItem represents a single detected CVE/vulnerability
type VulnerabilityItem struct {
	ID               string  `json:"id"`
	VulnerabilityID  string  `json:"vulnerability_id"`
	PkgName          string  `json:"package"`
	PackageName      string  `json:"pkg_name"`
	InstalledVersion string  `json:"installed_version"`
	FixedVersion     string  `json:"fixed_version"`
	Severity         string  `json:"severity"` // "CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"
	Title            string  `json:"title"`
	Description      string  `json:"description"`
	PrimaryURL       string  `json:"primary_url"`
	Score            float64 `json:"score,omitempty"`
}

// VulnerabilityReport stores the full security scan results for an image
type VulnerabilityReport struct {
	gorm.Model
	ImageID       string    `gorm:"index" json:"image_id"`
	ImageTag      string    `gorm:"index" json:"image_tag"`
	Status        string    `json:"status"`  // "scanning", "completed", "failed"
	Scanner       string    `json:"scanner"` // "trivy"
	CriticalCount int       `json:"critical_count"`
	HighCount     int       `json:"high_count"`
	MediumCount   int       `json:"medium_count"`
	LowCount      int       `json:"low_count"`
	UnknownCount  int       `json:"unknown_count"`
	TotalCount    int       `json:"total_count"`
	ResultsJSON   string    `gorm:"type:text" json:"results_json,omitempty"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	ScannedAt     time.Time `json:"scanned_at"`
}
