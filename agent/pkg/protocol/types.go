package protocol

import "time"

// AgentReport is the complete data report sent by an agent
type AgentReport struct {
	AgentID    string             `json:"agent_id"`
	AgentName  string             `json:"agent_name"`
	Timestamp  time.Time          `json:"timestamp"`
	HostInfo   *HostInfo          `json:"host_info,omitempty"`
	Stats      *SystemStats       `json:"stats,omitempty"`
	Containers []Container        `json:"containers,omitempty"`
	Metrics    []ContainerMetrics `json:"metrics,omitempty"` // Added field
	Images     []Image            `json:"images,omitempty"`
	Networks   []Network          `json:"networks,omitempty"`
	Volumes    []Volume           `json:"volumes,omitempty"`
	Pods       []Pod              `json:"pods,omitempty"`
	// Services are reported by Swarm manager nodes only (raw facts).
	Services []SwarmService `json:"services,omitempty"`
	// SwarmNodes is the member list of the swarm, from a manager node only
	// (raw facts). The backend uses it to learn which cluster a worker belongs
	// to, because a worker cannot read the cluster ID from its own daemon.
	SwarmNodes []SwarmNode `json:"swarm_nodes,omitempty"`
	// GPUs is per-device NVIDIA telemetry; empty when the host has no GPU or
	// the agent has no nvidia-smi.
	GPUs []GPUStats `json:"gpus,omitempty"`
	// DiskUsage is the runtime's disk-usage breakdown. It is expensive to
	// compute, so agents attach it only to the report after each
	// DISK_USAGE_INTERVAL poll; nil means "not refreshed this time", not zero.
	DiskUsage *DiskUsageReport `json:"disk_usage,omitempty"`
}

// HostInfo contains information about the container runtime host
type HostInfo struct {
	Hostname       string `json:"hostname"`
	OS             string `json:"os"`
	Architecture   string `json:"architecture"`
	KernelVersion  string `json:"kernel_version"`
	CPUs           int    `json:"cpus"`
	MemoryTotal    int64  `json:"memory_total"`
	RuntimeType    string `json:"runtime_type"`              // "docker", "podman", "kiri", "containerd"
	RuntimeVersion string `json:"runtime_version"`           // Version of the container runtime
	RuntimeRootDir string `json:"runtime_root_dir"`          // Root directory of the runtime
	Namespace      string `json:"namespace,omitempty"`       // containerd namespace (empty for docker/podman)
	DockerVersion  string `json:"docker_version,omitempty"`  // Deprecated: use RuntimeVersion
	DockerRootDir  string `json:"docker_root_dir,omitempty"` // Deprecated: use RuntimeRootDir
	StorageDriver  string `json:"storage_driver"`
	ContainerCount int    `json:"container_count"`
	ImageCount     int    `json:"image_count"`
	// Raw facts only: capabilities, namespaces and swarm membership are what the
	// agent observed; ownership and scope are derived on the server.
	Capabilities map[string]Capability `json:"capabilities,omitempty"`
	Namespaces   []string              `json:"namespaces,omitempty"`
	Swarm        *SwarmInfo            `json:"swarm,omitempty"`
	ClusterName  string                `json:"cluster_name,omitempty"`
	// RuntimeInstall is the agent's own verdict on whether containerd could be
	// installed here. Additive: an agent older than this field sends no
	// runtime_install, which decodes to the zero value — BaseMetal/CanInstall
	// both false, so nothing is offered. A value type rather than a pointer is
	// deliberate: the fail-closed reading of "absent" and of "unknown" is the
	// same answer, and note that omitempty has no effect on a struct, so the
	// field is simply always present on the wire from new agents.
	RuntimeInstall RuntimeStatus `json:"runtime_install,omitempty"`
}

// RuntimeStatus is the base-metal / containerd install surface reported with a
// host. It carries the raw verdict, not a decision: the server and the operator
// decide what to do with it.
type RuntimeStatus struct {
	// BaseMetal is only meaningful when Known would be true; an unknown verdict
	// reports BaseMetal false so nothing is offered.
	BaseMetal bool `json:"base_metal"`
	// ContainerdFound reports a live containerd endpoint on the host.
	ContainerdFound bool `json:"containerd_found"`
	// CanInstall is the fail-closed answer: true only when the host is known to
	// be bare metal, containerd is absent, the platform is supported and the
	// operator enabled the bootstrap.
	CanInstall bool `json:"can_install"`
	// Reason explains any of the above, in particular a refusal.
	Reason string `json:"reason,omitempty"`
	// OciEngine names the OCI runtime engine the agent would exec containers
	// with ("crun", "runc"), empty when none is recorded. Reported because the
	// engine, not containerd, is what starts a container: a host can serve a
	// containerd socket and still be unable to run anything.
	OciEngine string `json:"oci_engine,omitempty"`
}

// Container represents a Docker container
type Container struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Image       string            `json:"image"`
	ImageID     string            `json:"image_id"`
	Command     string            `json:"command"`
	Created     int64             `json:"created"`
	State       string            `json:"state"`
	Status      string            `json:"status"`
	Ports       []Port            `json:"ports,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	NetworkMode string            `json:"network_mode"`
	// Networks lists every network the container is attached to. Docker
	// reports all of them; containerd records them in the nerdctl/networks
	// label. NetworkMode stays the primary (first) one for compatibility.
	Networks     []string `json:"networks,omitempty"`
	Mounts       []Mount  `json:"mounts,omitempty"`
	IPAddress    string   `json:"ip_address,omitempty"`
	Namespace    string   `json:"namespace,omitempty"`
	RestartCount int      `json:"restart_count,omitempty"`
	// Runtime facts from inspect (cached on the agent, so they may lag the
	// list by up to INSPECT_INTERVAL). Zero values mean "unknown".
	StartedAt  int64  `json:"started_at,omitempty"`  // unix seconds
	FinishedAt int64  `json:"finished_at,omitempty"` // unix seconds
	ExitCode   int    `json:"exit_code,omitempty"`
	OOMKilled  bool   `json:"oom_killed,omitempty"`
	Health     string `json:"health,omitempty"` // healthy, unhealthy, starting, or empty when no healthcheck
	PodID      string `json:"pod_id,omitempty"`
	PodName    string `json:"pod_name,omitempty"`
}

// Port represents a container port mapping
type Port struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort uint16 `json:"private_port"`
	PublicPort  uint16 `json:"public_port,omitempty"`
	Type        string `json:"type"`
}

// Mount represents a container mount
type Mount struct {
	Type        string `json:"type"`
	Name        string `json:"name,omitempty"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Driver      string `json:"driver,omitempty"`
	Mode        string `json:"mode"`
	RW          bool   `json:"rw"`
}

// Image represents a Docker image
type Image struct {
	ID          string            `json:"id"`
	RepoTags    []string          `json:"repo_tags"`
	RepoDigests []string          `json:"repo_digests,omitempty"`
	Created     int64             `json:"created"`
	Size        int64             `json:"size"`
	VirtualSize int64             `json:"virtual_size"`
	Labels      map[string]string `json:"labels,omitempty"`
	Containers  int               `json:"containers"` // Number of containers using this image
}

// Network represents a Docker network
type Network struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	Scope      string            `json:"scope"`
	Internal   bool              `json:"internal"`
	Attachable bool              `json:"attachable"`
	IPAM       IPAM              `json:"ipam"`
	Labels     map[string]string `json:"labels,omitempty"`
	Containers int               `json:"containers"` // Number of connected containers
	Created    time.Time         `json:"created"`
}

// IPAM represents IP Address Management configuration
type IPAM struct {
	Driver string       `json:"driver"`
	Config []IPAMConfig `json:"config,omitempty"`
}

// IPAMConfig represents IPAM subnet configuration
type IPAMConfig struct {
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway,omitempty"`
}

// Volume represents a Docker volume
type Volume struct {
	Name       string                 `json:"name"`
	Driver     string                 `json:"driver"`
	Mountpoint string                 `json:"mountpoint"`
	CreatedAt  string                 `json:"created_at"`
	Labels     map[string]string      `json:"labels,omitempty"`
	Scope      string                 `json:"scope"`
	Status     map[string]interface{} `json:"status,omitempty"`
	UsageData  *VolumeUsage           `json:"usage_data,omitempty"`
}

// VolumeUsage represents volume disk usage
type VolumeUsage struct {
	Size     int64 `json:"size"`
	RefCount int64 `json:"ref_count"`
}

// ImageUpdate represents the result of checking for image updates
type ImageUpdate struct {
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	HasUpdate  bool   `json:"has_update"`
	NewDigest  string `json:"new_digest,omitempty"`
}

// ContainerMetrics represents real-time container metrics
type ContainerMetrics struct {
	ContainerID   string    `json:"container_id"`
	ContainerName string    `json:"container_name"`
	Timestamp     time.Time `json:"timestamp"`

	// CPU
	CPUPercent float64 `json:"cpu_percent"`
	CPUUsage   uint64  `json:"cpu_usage"`
	SystemCPU  uint64  `json:"system_cpu"`
	OnlineCPUs uint32  `json:"online_cpus"`

	// Memory
	MemoryUsage   uint64  `json:"memory_usage"`
	MemoryLimit   uint64  `json:"memory_limit"`
	MemoryPercent float64 `json:"memory_percent"`
	MemoryCache   uint64  `json:"memory_cache"`

	// Network
	NetworkRx        uint64 `json:"network_rx"`
	NetworkTx        uint64 `json:"network_tx"`
	NetworkRxPackets uint64 `json:"network_rx_packets"`
	NetworkTxPackets uint64 `json:"network_tx_packets"`

	// Block I/O
	BlockRead  uint64 `json:"block_read"`
	BlockWrite uint64 `json:"block_write"`

	// PIDs
	PIDs uint64 `json:"pids"`

	// GPU (NVIDIA only; zero when no GPU process belongs to the container)
	GPUPercent    float64 `json:"gpu_percent,omitempty"`
	GPUMemoryUsed uint64  `json:"gpu_memory_used,omitempty"`
}

// GPUStats is one NVIDIA device's utilisation sample.
type GPUStats struct {
	Index        int     `json:"index"`
	UUID         string  `json:"uuid"`
	Name         string  `json:"name"`
	UtilPercent  float64 `json:"util_percent"`
	MemoryUsed   uint64  `json:"memory_used"`
	MemoryTotal  uint64  `json:"memory_total"`
	TemperatureC float64 `json:"temperature_c,omitempty"`
	PowerW       float64 `json:"power_w,omitempty"`
}

// DiskUsageReport is the runtime's `system df` view, kept raw: the backend
// derives build-cache reuse, reclaimed bytes and volume growth from successive
// reports.
type DiskUsageReport struct {
	CollectedAt    time.Time            `json:"collected_at"`
	LayersSize     int64                `json:"layers_size"`
	ImagesSize     int64                `json:"images_size"`
	ContainersSize int64                `json:"containers_size"`
	VolumesSize    int64                `json:"volumes_size"`
	BuildCacheSize int64                `json:"build_cache_size"`
	Volumes        []VolumeDiskUsage    `json:"volumes,omitempty"`
	Images         []ImageDiskUsage     `json:"images,omitempty"`
	Containers     []ContainerDiskUsage `json:"containers,omitempty"`
	BuildCache     []BuildCacheRecord   `json:"build_cache,omitempty"`
}

// VolumeDiskUsage is one volume's size as reported by the runtime.
type VolumeDiskUsage struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`      // -1 when the runtime could not size it
	RefCount int64  `json:"ref_count"` // containers referencing the volume
}

// ImageDiskUsage separates an image's own bytes from layers it shares.
type ImageDiskUsage struct {
	ID         string `json:"id"`
	Size       int64  `json:"size"`
	SharedSize int64  `json:"shared_size"`
	Containers int64  `json:"containers"`
}

// ContainerDiskUsage is a container's writable-layer size.
type ContainerDiskUsage struct {
	ID     string `json:"id"`
	SizeRw int64  `json:"size_rw"`
}

// BuildCacheRecord is one BuildKit cache entry.
type BuildCacheRecord struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	Description string    `json:"description,omitempty"`
	Size        int64     `json:"size"`
	InUse       bool      `json:"in_use"`
	Shared      bool      `json:"shared"`
	UsageCount  int       `json:"usage_count"`
	CreatedAt   time.Time `json:"created_at"`
	LastUsedAt  time.Time `json:"last_used_at,omitempty"`
}

// ContainerEvent represents a container lifecycle event
type ContainerEvent struct {
	AgentID       string            `json:"agent_id"`
	Type          string            `json:"type,omitempty"`
	ContainerID   string            `json:"container_id"`
	ContainerName string            `json:"container_name"`
	Action        string            `json:"action"` // start, stop, die, create, destroy, etc.
	Timestamp     time.Time         `json:"timestamp"`
	Attributes    map[string]string `json:"attributes,omitempty"`
	// Seq is the agent-local monotonic sequence number (see GET /api/events).
	Seq       uint64 `json:"seq,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// AgentHeartbeat is sent periodically to indicate agent is alive
type AgentHeartbeat struct {
	AgentID        string    `json:"agent_id"`
	AgentName      string    `json:"agent_name"`
	Timestamp      time.Time `json:"timestamp"`
	Uptime         int64     `json:"uptime_seconds"`
	ContainerCount int       `json:"container_count"`
	RunningCount   int       `json:"running_count"`
	Status         string    `json:"status"` // healthy, degraded, unhealthy
}

// AgentRegistration is sent when agent first connects to server
type AgentRegistration struct {
	AgentID     string    `json:"agent_id"`
	AgentName   string    `json:"agent_name"`
	HostInfo    *HostInfo `json:"host_info"`
	Version     string    `json:"version"`
	Mode        string    `json:"mode"`                   // push, scrape, hybrid
	RuntimeType string    `json:"runtime_type,omitempty"` // "docker", "podman", "kiri", "containerd"
	ScrapeURL   string    `json:"scrape_url,omitempty"`   // URL for server to scrape (if scrape mode)
	Timestamp   time.Time `json:"timestamp"`
}

// AgentRegistrationResponse is returned by server after registration
type AgentRegistrationResponse struct {
	Success       bool   `json:"success"`
	Message       string `json:"message,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
}

// SystemStats represents real-time system resource usage
type SystemStats struct {
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryTotal   uint64  `json:"memory_total"`
	MemoryUsed    uint64  `json:"memory_used"`
	MemoryPercent float64 `json:"memory_percent"`
	DiskTotal     uint64  `json:"disk_total"`
	DiskUsed      uint64  `json:"disk_used"`
	DiskPercent   float64 `json:"disk_percent"`
	// Cumulative host counters since boot; the backend turns them into rates.
	NetworkRx uint64 `json:"network_rx,omitempty"`
	NetworkTx uint64 `json:"network_tx,omitempty"`
	DiskRead  uint64 `json:"disk_read,omitempty"`
	DiskWrite uint64 `json:"disk_write,omitempty"`
}

// Capability keys reported in HostInfo.Capabilities. The agent reports what the
// runtime provider can actually do; the server and UI gate actions on these.
const (
	CapContainerCreate     = "container.create"
	CapContainerStart      = "container.start"
	CapContainerStop       = "container.stop"
	CapContainerKill       = "container.kill"
	CapContainerRestart    = "container.restart"
	CapContainerPause      = "container.pause"
	CapContainerRemove     = "container.remove"
	CapContainerUpdate     = "container.update"
	CapContainerLogs       = "container.logs"
	CapContainerExec       = "container.exec"
	CapContainerStats      = "container.stats"
	CapContainerTop        = "container.top"
	CapContainerFilesRead  = "container.files.read"
	CapContainerFilesWrite = "container.files.write"
	CapContainerPrune      = "container.prune"
	CapImagePull           = "image.pull"
	CapImageRemove         = "image.remove"
	CapImageUpdateCheck    = "image.update_check"
	CapImagePrune          = "image.prune"
	CapImageScan           = "image.scan"
	CapNetworkList         = "network.list"
	CapNetworkCreate       = "network.create"
	CapNetworkRemove       = "network.remove"
	CapNetworkConnect      = "network.connect"
	CapNetworkPrune        = "network.prune"
	CapVolumeList          = "volume.list"
	CapVolumeCreate        = "volume.create"
	CapVolumeRemove        = "volume.remove"
	CapVolumeBrowse        = "volume.browse"
	CapVolumePrune         = "volume.prune"
	CapSystemDF            = "system.df"
	CapBuildCachePrune     = "buildcache.prune"
	CapComposeApply        = "compose.apply"
	CapComposeScale        = "compose.scale"
	CapStackAdopt          = "stack.adopt"
	CapSwarmServices       = "swarm.services"
	CapEvents              = "events"
)

// Capability describes whether a runtime provider supports an operation.
// Via names the mechanism (native, nerdctl, cli, file) and Reason explains an
// unsupported result in words the UI can show.
type Capability struct {
	Supported bool   `json:"supported"`
	Via       string `json:"via,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// SwarmInfo is the Docker Swarm membership of a host, as observed by the agent.
// ClusterID is empty on a worker: only a manager can read the cluster ID. NodeID
// is set on every node, so the backend joins a worker to its cluster through the
// managers' SwarmNode lists.
type SwarmInfo struct {
	NodeID    string `json:"node_id"`
	ClusterID string `json:"cluster_id"`
	Role      string `json:"role"`
	IsManager bool   `json:"is_manager"`
}

// SwarmNode is one member of a swarm as a manager's node list shows it. Raw
// facts only. Role is "manager" or "worker"; State is the node state the
// manager sees (ready, down, unknown, disconnected).
type SwarmNode struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	Role     string `json:"role"`
	State    string `json:"state"`
}

// SwarmService is a Docker Swarm service as a manager node observes it. Raw
// facts only: the mode, desired and running counts and the last update state.
// Stack is the com.docker.stack.namespace label, empty for services created
// outside a stack. Timestamps are RFC3339.
type SwarmService struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Stack         string            `json:"stack"`
	Mode          string            `json:"mode"` // replicated, global, replicated-job, global-job
	Desired       int               `json:"desired"`
	Running       int               `json:"running"`
	Image         string            `json:"image"`
	UpdateState   string            `json:"update_state"` // "" or the Swarm update state
	UpdateMessage string            `json:"update_message"`
	CreatedAt     string            `json:"created_at"`
	UpdatedAt     string            `json:"updated_at"`
	Labels        map[string]string `json:"labels,omitempty"`
}

// SwarmTask is one task (a replica slot on a node) of a Swarm service.
type SwarmTask struct {
	ID           string `json:"id"`
	Slot         int    `json:"slot"`
	NodeID       string `json:"node_id"`
	State        string `json:"state"`
	DesiredState string `json:"desired_state"`
	ContainerID  string `json:"container_id"`
	Message      string `json:"message"`
	Error        string `json:"error"`
	UpdatedAt    string `json:"updated_at"`
}

// Pod is a Kubernetes-style sandbox (CRI pod, cri-dockerd sandbox or Podman pod)
// as observed on the host. Kind is one of cri, cri-dockerd, podman.
type Pod struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Namespace    string            `json:"namespace"`
	UID          string            `json:"uid,omitempty"`
	State        string            `json:"state"`
	Kind         string            `json:"kind"`
	Labels       map[string]string `json:"labels,omitempty"`
	ContainerIDs []string          `json:"container_ids,omitempty"`
}
