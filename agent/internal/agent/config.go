package agent

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"conman-agent/internal/paths"
	"github.com/google/uuid"
)

// agentIDDir comes from the OS path table; it is a var because the root differs
// per operating system.
var agentIDDir = paths.AgentIDDir()

const agentIDFile = "agent-id"

// AgentMode defines how the agent communicates
type AgentMode string

const (
	ModePush   AgentMode = "push"   // Agent pushes data to server
	ModeScrape AgentMode = "scrape" // Server scrapes data from agent
	ModeHybrid AgentMode = "hybrid" // Both push and scrape
)

// Config holds agent configuration
type Config struct {
	// Identity
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`

	// Server connection
	ServerURL   string `json:"server_url"`
	ServerToken string `json:"server_token"`
	// AllowInsecureTransport permits outbound HTTP only to private/local destinations.
	// Loopback HTTP is allowed without this opt-in for local development.
	AllowInsecureTransport bool `json:"allow_insecure_transport"`

	// Communication mode
	Mode AgentMode `json:"mode"`

	// Collection intervals
	CollectInterval   time.Duration `json:"collect_interval"`
	MetricsInterval   time.Duration `json:"metrics_interval"`
	InspectInterval   time.Duration `json:"inspect_interval"`    // INSPECT_INTERVAL: max age of cached container inspect facts
	DiskUsageInterval time.Duration `json:"disk_usage_interval"` // DISK_USAGE_INTERVAL: how often system df is polled
	CollectGPU        string        `json:"collect_gpu"`         // COLLECT_GPU: auto|true|false (nvidia-smi)
	HeartbeatInterval time.Duration `json:"heartbeat_interval"`

	// Scrape server settings (when mode is scrape or hybrid)
	ScrapeEnabled                bool   `json:"scrape_enabled"`
	ScrapePort                   int    `json:"scrape_port"`
	ScrapeBindAddress            string `json:"scrape_bind_address"` // Empty binds all interfaces and requires TLS.
	TLSCert                      string `json:"tls_cert"`            // TLS certificate for the scrape/API listener.
	TLSKey                       string `json:"tls_key"`             // TLS private key for the scrape/API listener.
	ScrapeAllowInsecurePlaintext bool   `json:"scrape_allow_insecure_plaintext"`
	// TrustedOrigins are additional browser origins allowed to connect to WebSocket APIs.
	TrustedOrigins []string `json:"trusted_origins"`

	// Push settings (when mode is push or hybrid)
	PushEnabled   bool `json:"push_enabled"`
	PushBatchSize int  `json:"push_batch_size"`

	// Container runtime settings
	RuntimeType       string `json:"runtime_type"`        // "docker", "podman", "kiri" or "containerd"
	RuntimeSocketPath string `json:"runtime_socket_path"` // e.g., "/var/run/docker.sock" or "/run/user/1000/podman/podman.sock"
	RuntimeUseCLI     bool   `json:"runtime_use_cli"`     // Fallback to CLI if socket unavailable

	// Features
	CollectContainers bool `json:"collect_containers"`
	CollectImages     bool `json:"collect_images"`
	CollectNetworks   bool `json:"collect_networks"`
	CollectVolumes    bool `json:"collect_volumes"`
	CollectMetrics    bool `json:"collect_metrics"`
	CollectEvents     bool `json:"collect_events"`

	// TrivyImage must be pinned by digest and is required only when image scanning is invoked.
	TrivyImage string `json:"trivy_image"`

	// TrivyOffline makes scans run from the pre-seeded vulnerability database
	// instead of fetching one. Without it a scan on a disconnected host fails
	// after a long timeout, because Trivy tries to download its DB first.
	TrivyOffline bool `json:"trivy_offline"`

	// containerd-specific. ContainerdNamespaces is the CONTAINERD_NAMESPACES
	// list ("*" or empty means discover); ContainerdNamespace is the legacy
	// CONTAINERD_NAMESPACE, used when the list is unset.
	ContainerdNamespaces []string `json:"containerd_namespaces,omitempty"`
	ContainerdNamespace  string   `json:"containerd_namespace,omitempty"`
	ContainerdFIFODir    string   `json:"containerd_fifo_dir,omitempty"`
	ConmanLogDir         string   `json:"conman_agent_log_dir,omitempty"`
	HostBinDir           string   `json:"conman_agent_host_bin_dir,omitempty"`
	K8sContainerOps      string   `json:"k8s_container_ops"`
	K8sProtectedNS       []string `json:"k8s_protected_namespaces,omitempty"`

	// ClusterName labels this host's workloads for the server (CLUSTER_NAME). It
	// scopes Kubernetes namespaces, which are only unique within one cluster.
	ClusterName string `json:"cluster_name,omitempty"`

	// Networking
	AdvertisedAddress string `json:"advertised_address"`
}

// LoadConfig loads configuration from environment variables
func LoadConfig() (*Config, error) {
	cfg := &Config{
		// Defaults
		AgentID:                      getEnv("AGENT_ID", ""),
		AgentName:                    getEnv("AGENT_NAME", ""),
		ServerURL:                    getEnv("CONMAN_SERVER_URL", "http://localhost:8080"),
		ServerToken:                  getEnv("CONMAN_SERVER_TOKEN", ""),
		AllowInsecureTransport:       parseBool(getEnv("CONMAN_ALLOW_INSECURE_TRANSPORT", "false")),
		Mode:                         AgentMode(getEnv("AGENT_MODE", "hybrid")),
		CollectInterval:              parseDuration(getEnv("COLLECT_INTERVAL", "10s")),
		MetricsInterval:              parseDuration(getEnv("METRICS_INTERVAL", "5s")),
		InspectInterval:              parseDuration(getEnv("INSPECT_INTERVAL", "60s")),
		DiskUsageInterval:            parseDuration(getEnv("DISK_USAGE_INTERVAL", "5m")),
		CollectGPU:                   getEnv("COLLECT_GPU", "auto"),
		HeartbeatInterval:            parseDuration(getEnv("HEARTBEAT_INTERVAL", "30s")),
		ScrapeEnabled:                parseBool(getEnv("SCRAPE_ENABLED", "true")),
		ScrapePort:                   parseInt(getEnv("SCRAPE_PORT", "5073")),
		ScrapeBindAddress:            getEnv("SCRAPE_BIND_ADDRESS", ""),
		TLSCert:                      getEnv("AGENT_TLS_CERT", ""),
		TLSKey:                       getEnv("AGENT_TLS_KEY", ""),
		ScrapeAllowInsecurePlaintext: parseBool(getEnv("SCRAPE_ALLOW_INSECURE_PLAINTEXT", "false")),
		PushEnabled:                  parseBool(getEnv("PUSH_ENABLED", "true")),
		PushBatchSize:                parseInt(getEnv("PUSH_BATCH_SIZE", "100")),
		RuntimeType:                  getEnv("RUNTIME_TYPE", "auto"),
		RuntimeSocketPath:            getEnv("RUNTIME_SOCKET_PATH", ""),
		RuntimeUseCLI:                parseBool(getEnv("RUNTIME_USE_CLI", "false")),
		ContainerdNamespaces:         parseCSV(getEnv("CONTAINERD_NAMESPACES", "")),
		ContainerdNamespace:          getEnv("CONTAINERD_NAMESPACE", ""),
		ContainerdFIFODir:            getEnv("CONTAINERD_FIFO_DIR", paths.FIFODir()),
		ConmanLogDir:                 getEnv("CONMAN_AGENT_LOG_DIR", paths.LogDir()),
		HostBinDir:                   os.Getenv("CONMAN_AGENT_HOST_BIN_DIR"),
		K8sContainerOps:              getEnv("K8S_CONTAINER_OPS", "ops"),
		K8sProtectedNS:               parseCSV(getEnv("K8S_PROTECTED_NAMESPACES", "kube-system")),
		ClusterName:                  getEnv("CLUSTER_NAME", ""),
		CollectContainers:            parseBool(getEnv("COLLECT_CONTAINERS", "true")),
		CollectImages:                parseBool(getEnv("COLLECT_IMAGES", "true")),
		CollectNetworks:              parseBool(getEnv("COLLECT_NETWORKS", "true")),
		CollectVolumes:               parseBool(getEnv("COLLECT_VOLUMES", "true")),
		CollectMetrics:               parseBool(getEnv("COLLECT_METRICS", "true")),
		CollectEvents:                parseBool(getEnv("COLLECT_EVENTS", "true")),
		AdvertisedAddress:            getEnv("ADVERTISED_ADDRESS", ""),
		TrustedOrigins:               parseCSV(getEnv("AGENT_TRUSTED_ORIGINS", "")),
		TrivyImage:                   getEnv("CONMAN_TRIVY_IMAGE", ""),
		TrivyOffline:                 parseBool(getEnv("CONMAN_TRIVY_OFFLINE", "false")),
	}

	// Auto-detect the runtime when RUNTIME_TYPE=auto. An explicit type with no
	// socket gets that runtime's own default: RUNTIME_TYPE=containerd must never
	// dial another runtime's socket.
	if cfg.RuntimeType == "auto" {
		detectedType, detectedSocket := detectRuntime()
		cfg.RuntimeType = detectedType
		log.Printf("Auto-detected container runtime: %s at %s", detectedType, detectedSocket)
		if cfg.RuntimeSocketPath == "" {
			cfg.RuntimeSocketPath = detectedSocket
		}
	} else if cfg.RuntimeSocketPath == "" {
		cfg.RuntimeSocketPath = defaultSocketFor(cfg.RuntimeType)
	}

	// Auto-generate agent ID if not provided, persisting to disk for restart stability
	if cfg.AgentID == "" {
		cfg.AgentID = loadOrGenerateAgentID()
	}

	// Use hostname if agent name not provided
	if cfg.AgentName == "" {
		hostname, err := os.Hostname()
		if err != nil {
			cfg.AgentName = cfg.AgentID[:min(len(cfg.AgentID), 8)]
		} else {
			cfg.AgentName = hostname
		}
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// detectRuntime probes well-known socket paths to find an available container runtime.
func detectRuntime() (runtimeType string, socketPath string) {
	// 1. Docker socket. On Windows the endpoint is a named pipe and the unix
	// path below can never exist, so probing it would leave the detection
	// failing open to a socket that cannot be dialled.
	if runtime.GOOS == "windows" {
		if socketExists(dockerWindowsPipeName) {
			return "docker", dockerWindowsNamedPipe
		}
	} else if socketExists(dockerLinuxSocket) {
		return "docker", "unix://" + dockerLinuxSocket
	}

	// 2. Podman socket (rootful)
	if _, err := os.Stat("/run/podman/podman.sock"); err == nil {
		return "podman", "/run/podman/podman.sock"
	}

	// 3. Podman socket (rootless)
	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		sock := xdg + "/podman/podman.sock"
		if _, err := os.Stat(sock); err == nil {
			return "podman", sock
		}
	}

	// 4. Kiri socket. Kiri speaks the Docker Engine API, so it is discovered as
	// its own runtime type rather than being mistaken for Docker: the label (and
	// therefore the UI badge and capabilities) has to say kiri. Deliberately not
	// detected via \\.\pipe\docker_engine — Kiri releases that pipe to Docker
	// Desktop, so probing it would mislabel a Docker Desktop host as Kiri.
	if runtime.GOOS == "windows" {
		if socketExists(kiriWindowsPipeName) {
			return "kiri", kiriWindowsPipeName
		}
	} else {
		if socketExists(kiriSystemSocket) {
			return "kiri", kiriSystemSocket
		}
		if home, err := os.UserHomeDir(); err == nil && socketExists(home+"/.kiri/run/docker.sock") {
			return "kiri", home + "/.kiri/run/docker.sock"
		}
	}

	// 5. containerd socket, then the k3s-embedded containerd (k3s nodes run it
	// under its own socket; its Kubernetes workloads live in the k8s.io namespace).
	// The probe path and the dialled endpoint differ on Windows: os.Stat only
	// reads the raw pipe name, while containerd's client wants the npipe:// URL.
	if socketExists(paths.ContainerdSocketProbePath()) {
		return "containerd", defaultContainerdSocket
	}
	if socketExists(k3sContainerdSocket) {
		return "containerd", k3sContainerdSocket
	}

	// Fallback to Docker default
	return "docker", defaultSocketFor("docker")
}

// loadOrGenerateAgentID reads a persisted agent ID from disk, or generates a new one and saves it.
func loadOrGenerateAgentID() string {
	idPath := filepath.Join(agentIDDir, agentIDFile)

	// Try to read existing ID
	data, err := os.ReadFile(idPath)
	if err == nil {
		id := strings.TrimSpace(string(data))
		if id != "" {
			log.Printf("Loaded persisted agent ID: %s", id)
			return id
		}
	}

	// Generate new ID
	id := uuid.New().String()

	// Attempt to persist (best-effort — may fail if dir is not writable)
	if err := os.MkdirAll(agentIDDir, 0755); err != nil {
		log.Printf("Warning: could not create agent ID directory %s: %v", agentIDDir, err)
		return id
	}
	if err := os.WriteFile(idPath, []byte(id), 0644); err != nil {
		log.Printf("Warning: could not persist agent ID to %s: %v", idPath, err)
	} else {
		log.Printf("Generated and persisted new agent ID: %s", id)
	}

	return id
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func parseDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 10 * time.Second
	}
	return d
}

func parseBool(s string) bool {
	b, _ := strconv.ParseBool(s)
	return b
}

func parseInt(s string) int {
	i, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return i
}

func parseCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}

	var values []string
	for _, value := range strings.Split(s, ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

// defaultContainerdSocket is the endpoint for RUNTIME_TYPE=containerd with no
// explicit socket: a unix socket on Linux, containerd's named pipe on Windows.
var defaultContainerdSocket = paths.ContainerdSocket()

// Docker endpoints. Docker Engine / Docker Desktop on Windows serve the API on
// the \\.\pipe\docker_engine named pipe; /var/run/docker.sock only ever exists on
// Linux (and macOS). Reading the pipe name is not the same as identifying Kiri
// through it — see the comment on the Kiri branch of detectRuntime: Kiri hands
// this pipe back to Docker Desktop, so a host that serves it is serving Docker.
const (
	dockerLinuxSocket     = "/var/run/docker.sock"
	dockerWindowsPipeName = `\\.\pipe\docker_engine`
	// dockerWindowsNamedPipe is dockerWindowsPipeName in the host form the
	// Docker client requires.
	dockerWindowsNamedPipe = "npipe:////./pipe/docker_engine"
)

const (
	k3sContainerdSocket = "/run/k3s/containerd/containerd.sock"

	// Kiri endpoints. kiriSystemSocket/kiriUserSocket are the Linux daemon
	// sockets; kiriWindowsPipeName is the Windows named pipe \\.\pipe\kiri,
	// which Kiri owns (it hands \\.\pipe\docker_engine back to Docker Desktop).
	kiriSystemSocket     = "/run/kiri/docker.sock"
	kiriUserSocket       = ".kiri/run/docker.sock"
	kiriWindowsPipeName  = `\\.\pipe\kiri`
	kiriWindowsNamedPipe = "npipe:////./pipe/kiri"
)

// defaultSocketFor returns the socket an explicitly chosen runtime type uses
// when RUNTIME_SOCKET_PATH is empty.
func defaultSocketFor(runtimeType string) string {
	switch runtimeType {
	case "docker":
		// Windows has no unix socket to dial: go-connections answers a unix://
		// host there with "A socket operation encountered a dead network", so
		// the named pipe is the only endpoint that can work.
		if runtime.GOOS == "windows" {
			return dockerWindowsNamedPipe
		}
		return "unix://" + dockerLinuxSocket
	case "podman":
		if socketExists("/run/podman/podman.sock") {
			return "/run/podman/podman.sock"
		}
		if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
			if sock := xdg + "/podman/podman.sock"; socketExists(sock) {
				return sock
			}
		}
		return "/run/podman/podman.sock"
	case "kiri":
		// On Windows there is no socket to stat: Kiri's named pipe is the only
		// endpoint, and probing Docker Desktop's pipe would be a lie.
		if runtime.GOOS == "windows" {
			return kiriWindowsNamedPipe
		}
		if socketExists(kiriSystemSocket) {
			return kiriSystemSocket
		}
		if home, err := os.UserHomeDir(); err == nil && socketExists(home+"/"+kiriUserSocket) {
			return home + "/" + kiriUserSocket
		}
		return kiriSystemSocket
	case "containerd":
		return defaultContainerdSocket
	default:
		return ""
	}
}

// socketExists reports whether a socket path exists (any file type).
func socketExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// dockerEndpointPresent reports whether a Docker engine is served on this host.
// The endpoint is platform-specific: a unix socket on Linux, a named pipe on
// Windows. Checking only the unix path made this always false on Windows, which
// meant an agent watching every containerd namespace also managed Docker's own
// "moby" namespace containers there.
func dockerEndpointPresent() bool {
	if runtime.GOOS == "windows" {
		return socketExists(dockerWindowsPipeName)
	}
	return socketExists(dockerLinuxSocket)
}
