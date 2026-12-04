package agent

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const agentIDDir = "/var/lib/conman-agent"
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
	RuntimeType       string `json:"runtime_type"`        // "docker" or "podman"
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

	// containerd-specific
	ContainerdNamespace string `json:"containerd_namespace"` // default "default"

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
		ContainerdNamespace:          getEnv("CONTAINERD_NAMESPACE", "default"),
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

	// Auto-detect runtime if set to "auto" or socket path is empty
	if cfg.RuntimeType == "auto" || cfg.RuntimeSocketPath == "" {
		detectedType, detectedSocket := detectRuntime()
		if cfg.RuntimeType == "auto" {
			cfg.RuntimeType = detectedType
			log.Printf("Auto-detected container runtime: %s at %s", detectedType, detectedSocket)
		}
		if cfg.RuntimeSocketPath == "" {
			cfg.RuntimeSocketPath = detectedSocket
		}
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
	// 1. Docker socket
	if _, err := os.Stat("/var/run/docker.sock"); err == nil {
		return "docker", "unix:///var/run/docker.sock"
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

	// 4. containerd socket
	if _, err := os.Stat("/run/containerd/containerd.sock"); err == nil {
		return "containerd", "/run/containerd/containerd.sock"
	}

	// Fallback to Docker default
	return "docker", "unix:///var/run/docker.sock"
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
