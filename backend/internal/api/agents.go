package api

import (
	"conman-backend/internal/service"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"net/http"
	"net/url"

	"strconv"
	"sync"
	"time"

	"conman-backend/internal/alerts"
	"conman-backend/internal/buildinfo"
	"conman-backend/internal/config"
	"conman-backend/internal/events"
	"conman-backend/internal/license"
	"conman-backend/internal/models"
	"conman-backend/internal/observability"
	"conman-backend/internal/tsdb"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

// AgentHandler handles agent-related API endpoints

// persistJob represents an async DB write operation queued by report ingestion.
// snapshot carries the ALREADY-marshaled agent state: marshaling must happen
// under h.mu in the request path, since the worker goroutine would otherwise
// json.Marshal a live *AgentState while HTTP handlers mutate it under h.mu
// (data race / "concurrent map iteration and map write" panic on Metrics).
type persistJob struct {
	agentID  string
	snapshot []byte // marshaled AgentState to persist (nil = skip)
	// report and event feed the history store. The worker derives samples and
	// events from them, so per-agent order matters: a shard always handles one
	// agent's jobs in order.
	report     *protocol.AgentReport
	event      *protocol.ContainerEvent
	receivedAt time.Time
	// Timestamp writes are explicit so each caller updates exactly the columns
	// it means to: stamping last_report from a registration, for instance,
	// would claim a report that never arrived.
	reportedAt      *time.Time // sets last_report when non-nil
	heartbeatAt     *time.Time // sets last_heartbeat and status when non-nil
	heartbeatStatus string
}

type AgentHandler struct {
	mu     sync.RWMutex
	agents map[string]*AgentState
	DB     *gorm.DB
	// Store holds agent history (samples, events, rollups). Nil disables history.
	Store           tsdb.Store
	deriver         *tsdb.Deriver
	deriverOnce     sync.Once
	License         *license.LicenseService
	Activity        *service.ActivityService
	proxyHTTPClient *http.Client
	// proxyClientProbe, when set (tests only), receives the client the proxy
	// is about to use, so tests can assert which timeout budget a handler
	// actually selected. Production never sets it.
	proxyClientProbe func(client *http.Client)
	// wsDialOverride, when set (tests only), replaces the SSRF-checked agent
	// WebSocket dial so tests can reach an httptest agent on loopback.
	wsDialOverride func(ctx context.Context, scrapeURL, targetPath string, query url.Values) (*websocket.Conn, *http.Response, error)
	// writeQueues are sharded by agent ID (see shardFor), one worker per shard.
	writeQueues []chan persistJob
	workerWG    sync.WaitGroup
	stopCh      chan struct{}
	closeOnce   sync.Once
	// pollFailing tracks which agents the event poller last failed to reach,
	// so failures are logged on transitions only. Touched by the poller loop.
	pollFailing map[string]bool
	// runtimeEvents receives scope-tagged copies of every ingested runtime
	// event for the Namespaces views. Nil until SetRuntimeEvents is called
	// (tests and deployments that do not use workloads skip it).
	runtimeEvents *events.Store
	// swarmIdx caches workloads.SwarmNodeClusters for event tagging; see
	// swarmNodeClustersLocked. It has its own mutex so it can be read under
	// either mode of h.mu.
	swarmIdxMu sync.Mutex
	swarmIdx   map[string]string
	swarmIdxAt time.Time
}

// SetRuntimeEvents attaches the buffered runtime-event writer. Ingest keeps
// working without it; only the Namespaces history is missing.
func (h *AgentHandler) SetRuntimeEvents(store *events.Store) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runtimeEvents = store
}

// AgentState holds the current state of a registered agent
type AgentState struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	HostInfo      *protocol.HostInfo    `json:"host_info"`
	Stats         *protocol.SystemStats `json:"stats,omitempty"`
	LastHeartbeat time.Time             `json:"last_heartbeat"`
	LastReport    time.Time             `json:"last_report"`
	Status        string                `json:"status"`
	Mode          string                `json:"mode"`
	ScrapeURL     string                `json:"scrape_url,omitempty"`
	RuntimeType   string                `json:"runtime_type,omitempty"`
	// AgentVersion is the build the agent reported when it registered.
	AgentVersion string                               `json:"agent_version,omitempty"`
	Tags         []string                             `json:"tags,omitempty"`
	Containers   []protocol.Container                 `json:"containers,omitempty"`
	Metrics      map[string]protocol.ContainerMetrics `json:"metrics,omitempty"` // Added field
	Images       []protocol.Image                     `json:"images,omitempty"`
	Networks     []protocol.Network                   `json:"networks,omitempty"`
	Volumes      []protocol.Volume                    `json:"volumes,omitempty"`
	Events       []protocol.ContainerEvent            `json:"events,omitempty"`
	// Pods are the sandboxes (Kubernetes pods, Podman pods) from the latest
	// report; containers join them by PodID or io.kubernetes.pod.uid.
	Pods []protocol.Pod `json:"pods,omitempty"`
	// Services are the Swarm services from the latest report of a manager node
	// (empty on workers and on hosts outside a swarm).
	Services []protocol.SwarmService `json:"services,omitempty"`
	// SwarmNodes is the swarm's member list from the latest report of a manager
	// node (empty elsewhere). It joins worker hosts to their cluster.
	SwarmNodes []protocol.SwarmNode `json:"swarm_nodes,omitempty"`
	// LastSeq is the highest agent event sequence number ingested so far. It
	// dedupes events that arrive both by push and by the event poller, and it
	// is reset when the agent re-registers (a restarted agent restarts its seq).
	LastSeq uint64 `json:"last_seq,omitempty"`
	// BootID identifies the agent process that produced LastSeq. A change
	// means the agent restarted and its sequence numbers started over, so
	// LastSeq is reset to 0 before anything from the new boot is ingested.
	BootID string `json:"boot_id,omitempty"`
	// GPUs and DiskUsage come from the latest report. DiskUsage is kept until
	// the next disk-usage poll, so it may be older than the rest of the state.
	GPUs      []protocol.GPUStats       `json:"gpus,omitempty"`
	DiskUsage *protocol.DiskUsageReport `json:"disk_usage,omitempty"`
}

// AgentImageResponse is the API response for images with computed usage status.
type AgentImageResponse struct {
	ID              string            `json:"id"`
	RepoTags        []string          `json:"repo_tags"`
	RepoDigests     []string          `json:"repo_digests,omitempty"`
	Created         int64             `json:"created"`
	Size            int64             `json:"size"`
	VirtualSize     int64             `json:"virtual_size"`
	Labels          map[string]string `json:"labels,omitempty"`
	Containers      int               `json:"containers"`
	Status          string            `json:"status"`
	UpdateAvailable bool              `json:"update_available"`
}

// AgentContainerResponse is the API response for containers with merged metrics.
type AgentContainerResponse struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Image        string            `json:"image"`
	ImageID      string            `json:"image_id"`
	Command      string            `json:"command"`
	Created      int64             `json:"created"`
	State        string            `json:"state"`
	Status       string            `json:"status"`
	Ports        []protocol.Port   `json:"ports,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	NetworkMode  string            `json:"network_mode"`
	Networks     []string          `json:"networks,omitempty"`
	Mounts       []protocol.Mount  `json:"mounts,omitempty"`
	IPAddress    string            `json:"ip_address,omitempty"`
	CPUUsage     string            `json:"cpu_usage"`
	MemoryUsage  string            `json:"memory_usage"`
	DiskIO       string            `json:"disk_io"`
	NetworkRx    uint64            `json:"network_rx"`
	NetworkTx    uint64            `json:"network_tx"`
	Namespace    string            `json:"namespace,omitempty"`
	RestartCount int               `json:"restart_count,omitempty"`
	PodID        string            `json:"pod_id,omitempty"`
	PodName      string            `json:"pod_name,omitempty"`
	// Ownership is derived by the server from labels and sandbox facts; it is
	// always present (kind "none" for standalone containers).
	Ownership *workloads.Ownership `json:"ownership,omitempty"`
}

// formatMetricBytes formats a byte count into a human-readable string.
func formatMetricBytes(bytes uint64) string {
	if bytes == 0 {
		return "0 B"
	}
	b := float64(bytes)
	const k = 1024
	sizes := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for b >= k && i < len(sizes)-1 {
		b /= k
		i++
	}
	return fmt.Sprintf("%.2f %s", b, sizes[i])
}

// computeUsedImageIDs builds a set of image IDs and names that are in use by containers.
func computeUsedImageIDs(containers []protocol.Container) map[string]bool {
	used := make(map[string]bool)
	for _, c := range containers {
		if c.ImageID != "" {
			used[c.ImageID] = true
		}
		if c.Image != "" {
			used[c.Image] = true
		}
	}
	return used
}

const writeQueueSize = 256
const writeWorkers = 4

// sandboxLabelsFor returns the labels of the pod sandbox a container runs in,
// matched by PodID or by the io.kubernetes.pod.uid label. It returns nil when
// the container has no sandbox in the latest report. The sandbox is matched
// even when it carries no labels, so the caller can tell "sandbox seen" from
// "no sandbox".
func sandboxLabelsFor(pods []protocol.Pod, c protocol.Container) map[string]string {
	uid := c.Labels["io.kubernetes.pod.uid"]
	for _, p := range pods {
		if (c.PodID != "" && p.ID == c.PodID) || (uid != "" && p.UID == uid) {
			if p.Labels == nil {
				return map[string]string{}
			}
			return p.Labels
		}
	}
	return nil
}

// NewAgentHandler creates a new agent handler with a background write queue.
func NewAgentHandler(db *gorm.DB, store tsdb.Store, lic *license.LicenseService, activity *service.ActivityService) *AgentHandler {
	h := &AgentHandler{
		agents:      make(map[string]*AgentState),
		DB:          db,
		Store:       store,
		License:     lic,
		Activity:    activity,
		writeQueues: make([]chan persistJob, writeWorkers),
		stopCh:      make(chan struct{}),
		deriver:     tsdb.NewDeriver(),
	}
	for i := range h.writeQueues {
		h.writeQueues[i] = make(chan persistJob, writeQueueSize)
	}
	h.loadAgents()

	// Start write workers, one per shard.
	for i := range h.writeQueues {
		h.workerWG.Add(1)
		go h.writeWorker(i)
	}

	return h
}

// deriverFor returns the history deriver, creating it for handlers built
// without NewAgentHandler (tests).
func (h *AgentHandler) deriverFor() *tsdb.Deriver {
	h.deriverOnce.Do(func() {
		if h.deriver == nil {
			h.deriver = tsdb.NewDeriver()
		}
	})
	return h.deriver
}

// Close stops the write workers and gives queued persist jobs a chance to
// finish before the process exits, so heartbeats/reports accepted just before
// shutdown are not silently dropped.
//
// ctx is a budget for that drain. Callers must give it its own deadline rather
// than reusing the one that server shutdown already consumed, otherwise the
// drain starts expired and every queued write is lost anyway.
//
// Close is safe to call more than once. A second call waits on the same workers
// rather than panicking by closing stopCh again, and the workers' drain loop is
// already done, so it returns once they have exited.
func (h *AgentHandler) Close(ctx context.Context) error {
	h.closeOnce.Do(func() { close(h.stopCh) })
	done := make(chan struct{})
	go func() {
		h.workerWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// writeWorker processes persist jobs from one shard's queue until Close is
// signalled, draining anything already queued first.
func (h *AgentHandler) writeWorker(shard int) {
	defer h.workerWG.Done()
	q := h.writeQueues[shard]
	for {
		select {
		case job := <-q:
			h.processJob(job)
		case <-h.stopCh:
			// Drain already-accepted jobs, then exit.
			for {
				select {
				case job := <-q:
					h.processJob(job)
				default:
					return
				}
			}
		}
	}
}

// shardFor maps an agent to a write shard. Every job for one agent lands on the
// same shard, so its reports and events are derived in arrival order.
func (h *AgentHandler) shardFor(agentID string) int {
	if len(h.writeQueues) <= 1 {
		return 0
	}
	f := fnv.New32a()
	_, _ = f.Write([]byte(agentID))
	return int(f.Sum32() % uint32(len(h.writeQueues)))
}

// enqueueWrite hands a persist job to the write workers. It never blocks a
// request handler: when the queue is saturated the job is dropped with a log
// line rather than stalling the caller. Jobs go through the queue rather than a
// bare goroutine so that Close() can wait for them before the process exits.
// The bool reports whether the job was accepted, so paths whose write must not
// be lost can react to a full queue.
func (h *AgentHandler) enqueueWrite(job persistJob) bool {
	if len(h.writeQueues) == 0 {
		// Handlers built without NewAgentHandler have no workers; drop rather than
		// index an empty slice.
		return false
	}
	select {
	case h.writeQueues[h.shardFor(job.agentID)] <- job:
		return true
	default:
		log.Printf("Write queue full, dropping persist job for agent %s", job.agentID)
		return false
	}
}

func (h *AgentHandler) processJob(job persistJob) {
	if job.reportedAt != nil {
		h.DB.Model(&models.Agent{}).Where("agent_id = ?", job.agentID).Update("last_report", *job.reportedAt)
	}
	if job.heartbeatAt != nil {
		h.DB.Model(&models.Agent{}).Where("agent_id = ?", job.agentID).Updates(map[string]interface{}{
			"last_heartbeat": *job.heartbeatAt,
			"status":         job.heartbeatStatus,
		})
	}

	// Persist snapshot
	if job.snapshot != nil {
		h.persistSnapshot(job.agentID, job.snapshot)
	}

	// History: derive samples and events from the report or event, then write.
	if h.Store != nil {
		switch {
		case job.report != nil:
			h.writeHistory(h.deriverFor().Report(job.agentID, job.report, job.receivedAt))
		case job.event != nil:
			h.writeHistory(h.deriverFor().Event(job.agentID, *job.event, job.receivedAt))
		}
	}
}

// writeHistory writes a derived batch. Failures are logged, not retried: the
// next report re-derives current state anyway.
func (h *AgentHandler) writeHistory(b *tsdb.Batch) {
	if b.Empty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.Store.Write(ctx, b); err != nil {
		log.Printf("Write worker: failed to write history for agent %s: %v", b.AgentID, err)
	}
}

func (h *AgentHandler) loadAgents() {
	var dbAgents []models.Agent
	if err := h.DB.Find(&dbAgents).Error; err != nil {
		log.Printf("Error loading agents from DB: %v", err)
		return
	}

	// Load snapshots indexed by agent ID for fast lookup
	var snapshots []models.AgentSnapshot
	h.DB.Find(&snapshots)
	snapshotMap := make(map[string]*models.AgentSnapshot, len(snapshots))
	for i := range snapshots {
		snapshotMap[snapshots[i].AgentID] = &snapshots[i]
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for _, a := range dbAgents {
		// Try to restore full state from snapshot first
		if snap, ok := snapshotMap[a.AgentID]; ok && len(snap.ReportJSON) > 0 {
			var state AgentState
			if err := json.Unmarshal(snap.ReportJSON, &state); err == nil {
				state.Status = "offline" // Assume offline until heartbeat arrives
				h.agents[a.AgentID] = &state
				log.Printf("Restored agent from snapshot: %s (%s)", state.Name, a.AgentID)
				continue
			}
		}

		// Fallback: minimal state from Agent table
		var hostInfo *protocol.HostInfo
		if len(a.HostInfo) > 0 {
			json.Unmarshal(a.HostInfo, &hostInfo)
		}
		var tags []string
		if len(a.Tags) > 0 {
			json.Unmarshal(a.Tags, &tags)
		}

		h.agents[a.AgentID] = &AgentState{
			ID:            a.AgentID,
			Name:          a.Name,
			HostInfo:      hostInfo,
			LastHeartbeat: a.LastHeartbeat,
			LastReport:    a.LastReport,
			Status:        "offline",
			Mode:          a.Mode,
			ScrapeURL:     a.ScrapeURL,
			Tags:          tags,
			Events:        make([]protocol.ContainerEvent, 0),
		}
		log.Printf("Loaded agent from DB (no snapshot): %s (%s)", a.Name, a.AgentID)
	}
}

// cloneForSnapshotLocked returns a snapshot-safe copy of an agent state. The
// caller must hold h.mu (read or write).
//
// Only the Metrics map is ever mutated in place (ReceiveReport adds keys to
// it); every other field is replaced wholesale with freshly decoded report
// payloads that nobody writes to afterwards. So a shallow copy plus a cloned
// metrics map can be marshaled after the lock is released, which keeps JSON
// encoding — pure CPU work that would otherwise serialize report ingestion
// across all agents — out of the critical section.
func cloneForSnapshotLocked(state *AgentState) *AgentState {
	out := *state
	if state.Metrics != nil {
		out.Metrics = make(map[string]protocol.ContainerMetrics, len(state.Metrics))
		for id, m := range state.Metrics {
			out.Metrics[id] = m
		}
	}
	// Events grows by append (ReceiveEvent), which can write into the backing
	// array a previously taken shallow copy still points at.
	if state.Events != nil {
		out.Events = make([]protocol.ContainerEvent, len(state.Events))
		copy(out.Events, state.Events)
	}
	return &out
}

// persistSnapshot saves an already-marshaled AgentState snapshot to the
// database. Callers marshal a copy taken under h.mu (see
// cloneForSnapshotLocked), so this worker-side function never touches live
// shared state.
func (h *AgentHandler) persistSnapshot(agentID string, data []byte) {
	snapshot := models.AgentSnapshot{
		AgentID:    agentID,
		ReportJSON: data,
		Timestamp:  time.Now(),
	}

	// Upsert: update if exists, create if not
	var existing models.AgentSnapshot
	if err := h.DB.Where("agent_id = ?", agentID).First(&existing).Error; err == nil {
		existing.ReportJSON = data
		existing.Timestamp = time.Now()
		h.DB.Save(&existing)
	} else {
		h.DB.Create(&snapshot)
	}
}

// updateGauges refreshes Prometheus gauge values for agents and containers.
func (h *AgentHandler) updateGauges() {
	h.mu.RLock()
	defer h.mu.RUnlock()

	healthy, offline := 0, 0
	containers := 0
	for _, a := range h.agents {
		if time.Since(a.LastHeartbeat) > 2*time.Minute {
			offline++
		} else {
			healthy++
		}
		containers += len(a.Containers)
	}
	observability.AgentsTotal.WithLabelValues("healthy").Set(float64(healthy))
	observability.AgentsTotal.WithLabelValues("offline").Set(float64(offline))
	observability.ContainersTotal.Set(float64(containers))
}

// RegisterRoutes registers agent API routes (protected - requires auth).
// requirePermission is injected from main.go (mw.RequirePermission) — the api
// package cannot import the middleware package directly (import cycle: the
// middleware package imports api for api.ErrorJSON).
//
// requireFeature is optional and mirrors the signature used by the stack and
// scanner handlers. It closes a real gap: the DB-backed /api/v1/stacks routes are
// licence-gated on "stacks", but the agent-proxied /api/v1/agents/{id}/stacks
// routes reach the same capability by another path, so without this a Community
// licence could drive stacks through the proxy while the UI hid the page.
func (h *AgentHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, requireFeature ...func(string) func(http.Handler) http.Handler) {
	stackFeature := func(string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler { return next }
	}
	if len(requireFeature) > 0 && requireFeature[0] != nil {
		stackFeature = requireFeature[0]
	}
	// featureGate is the same middleware as stackFeature, named for uses
	// outside stacks (volume_sizes, file_download, live_tuning).
	featureGate := stackFeature

	// Agent lifecycle
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("agents", "read"))
		r.Get("/agents", h.ListAgents)
		r.Get("/agents/{id}", h.GetAgent)
		r.Get("/hosts", h.ListHosts)
	})
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("agents", "write"))
		r.Put("/agents/{id}/tags", h.UpdateAgentTags)
		r.Delete("/agents/{id}", h.DeleteAgent)
	})

	// Containers (read): list/inspect/logs/stats/files/top/metrics
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("containers", "read"))
		r.Get("/agents/{id}/containers", h.GetAgentContainers)
		r.Get("/agents/{id}/containers/{containerId}", h.ProxyInspectContainer)
		r.Get("/agents/{id}/containers/{containerId}/files", h.ProxyListContainerFiles)
		// File downloads are a paid capability (file_download); the UI hides
		// the button on Community, and the route refuses here so the
		// proxy is not a bypass.
		r.Get("/agents/{id}/containers/{containerId}/files/download", featureGate("file_download")(http.HandlerFunc(h.ProxyDownloadFile)).ServeHTTP)
		r.Get("/agents/{id}/containers/{containerId}/logs", h.ProxyStreamLogs)
		r.Get("/agents/{id}/containers/{containerId}/stats", h.ProxyStreamStats)
		r.Get("/agents/{id}/containers/{containerId}/top", h.ProxyContainerTop)
		r.Get("/agents/{id}/containers/{containerId}/processes", h.ProxyContainerTop)
		r.Get("/hosts/{id}/containers", h.GetHostContainers)
		r.Get("/metrics/containers/{containerId}", h.QueryContainerMetrics)
		r.Get("/agents/{id}/metrics", h.QueryAgentMetrics)
	})

	// Containers (write): exec shell, uploads, lifecycle actions, prune
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("containers", "write"))
		r.Get("/agents/{id}/containers/{containerId}/exec", h.ProxyStreamExec)
		r.Post("/agents/{id}/containers/{containerId}/files/upload", h.ProxyUploadFile)
		r.Post("/agents/{id}/containers/{containerId}/update", featureGate("live_tuning")(http.HandlerFunc(h.ProxyUpdateContainer)).ServeHTTP)
		r.Post("/agents/{id}/containers/{containerId}/start", h.ProxyStartContainer)
		r.Post("/agents/{id}/containers/{containerId}/stop", h.ProxyStopContainer)
		r.Post("/agents/{id}/containers/{containerId}/kill", h.ProxyKillContainer)
		r.Post("/agents/{id}/containers/{containerId}/pause", h.ProxyPauseContainer)
		r.Post("/agents/{id}/containers/{containerId}/unpause", h.ProxyUnpauseContainer)
		r.Post("/agents/{id}/containers/{containerId}/restart", h.ProxyRestartContainer)
		r.Post("/agents/{id}/containers/create", h.ProxyCreateContainer)
		r.Delete("/agents/{id}/containers/{containerId}", h.ProxyRemoveContainer)
		r.Post("/agents/{id}/containers/{containerId}/adopt-stack", h.ProxyAdoptContainerToStack)
		r.Post("/agents/{id}/containers/prune", h.ProxyPruneContainers)
	})

	// Images (read)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("images", "read"))
		r.Get("/agents/{id}/images", h.GetAgentImages)
		r.Get("/agents/{id}/images/check-update", h.ProxyCheckImageUpdate)
		r.Get("/agents/{id}/images/{imageId}/check-update", h.ProxyCheckImageUpdate)
		r.Get("/agents/{id}/images/{imageId}", h.ProxyInspectImage)
		r.Get("/agents/{id}/images/{imageId}/vulnerabilities", h.ProxyGetImageVulnerabilities)
		r.Get("/hosts/{id}/images", h.GetHostImages)
		// Volume sizes are a paid capability (volume_sizes); gating the route
		// means Community licences never trigger the expensive du/inspect
		// scan on the agent at all.
		r.Get("/agents/{id}/system/df", featureGate("volume_sizes")(http.HandlerFunc(h.ProxySystemDF)).ServeHTTP)
	})
	// Images (write)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("images", "write"))
		r.Post("/agents/{id}/images/{imageId}/scan", h.ProxyScanImage)
		r.Post("/agents/{id}/images/pull", h.ProxyPullImage)
		r.Delete("/agents/{id}/images", h.ProxyRemoveImage)
		r.Delete("/agents/{id}/images/{imageId}", h.ProxyRemoveImage)
		r.Post("/agents/{id}/images/prune", h.ProxyPruneImages)
	})

	// Volumes (read)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("volumes", "read"))
		r.Get("/agents/{id}/volumes", h.GetAgentVolumes)
		r.Get("/agents/{id}/volumes/{name}", h.ProxyInspectVolume)
		r.Post("/agents/{id}/volumes/{name}/browse", h.ProxyBrowseVolume)
	})
	// Volumes (write)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("volumes", "write"))
		r.Post("/agents/{id}/volumes", h.ProxyCreateVolume)
		r.Delete("/agents/{id}/volumes/{name}", h.ProxyRemoveVolume)
		r.Post("/agents/{id}/volumes/prune", h.ProxyPruneVolumes)
	})

	// Networks (read)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("networks", "read"))
		r.Get("/agents/{id}/networks", h.GetAgentNetworks)
		r.Get("/agents/{id}/networks/{networkId}", h.ProxyInspectNetwork)
	})
	// Networks (write)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("networks", "write"))
		r.Post("/agents/{id}/networks", h.ProxyCreateNetwork)
		r.Delete("/agents/{id}/networks/{networkId}", h.ProxyRemoveNetwork)
		r.Post("/agents/{id}/networks/{networkId}/connect", h.ProxyConnectNetwork)
		r.Post("/agents/{id}/networks/{networkId}/duplicate", h.ProxyDuplicateNetwork)
		r.Post("/agents/{id}/networks/prune", h.ProxyPruneNetworks)
	})

	// Stacks (per-host, proxied via agent) — read
	r.Group(func(r chi.Router) {
		r.Use(stackFeature("stacks"))
		r.Use(requirePermission("stacks", "read"))
		r.Get("/agents/{id}/stacks", h.ProxyListStacks)
	})
	r.Group(func(r chi.Router) {
		r.Use(stackFeature("stacks"))
		r.Use(requirePermission("stacks_secrets", "read"))
		r.Get("/agents/{id}/stacks/{stackName}/config", h.ProxyGetStackConfig)
		r.Get("/agents/{id}/stacks/{stackName}/config/file", h.ProxyGetStackConfigFile)
	})
	// Stacks (write)
	r.Group(func(r chi.Router) {
		r.Use(stackFeature("stacks"))
		r.Use(requirePermission("stacks", "write"))
		r.Post("/agents/{id}/stacks", h.ProxyCreateStack)
		r.Post("/agents/{id}/stacks/{stackName}/up", h.ProxyUpStack)
		r.Post("/agents/{id}/stacks/{stackName}/restart", h.ProxyRestartStack)
		r.Post("/agents/{id}/stacks/{stackName}/scale", h.ProxyScaleStack)
		r.Delete("/agents/{id}/stacks/{stackName}", h.ProxyRemoveStack)
		r.Post("/agents/{id}/stacks/{stackName}/config", h.ProxyUpdateStackConfig)
		r.Put("/agents/{id}/stacks/{stackName}/config", h.ProxyUpdateStackConfig)

		// Import. Previewing writes nothing, but it reads arbitrary caller-supplied
		// sources (an archive, a directory, a remote repository) and an archive
		// download can carry secrets, so both sides sit on stacks:write rather than
		// stacks:read.
		r.Post("/agents/{id}/stacks/import/archive", h.ProxyImportStackArchive)
		r.Post("/agents/{id}/stacks/import/directory", h.ProxyImportStackDirectory)
		r.Post("/agents/{id}/stacks/import/git", h.ProxyImportStackGit)
		r.Post("/agents/{id}/stacks/import/commit", h.ProxyCommitStackImport)
		r.Get("/agents/{id}/stacks/{stackName}/export/summary", h.ProxyExportStackSummary)
		r.Get("/agents/{id}/stacks/{stackName}/export/archive", h.ProxyExportStackArchive)
		r.Post("/agents/{id}/stacks/{stackName}/export/git", h.ProxyExportStackGit)
	})

	// System-wide destructive prune — gate on containers:write (coarsest bucket available)
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("containers", "write"))
		r.Post("/agents/{id}/system/prune", h.ProxySystemPrune)
		// Build cache only. Same destructive-write gate as the full prune, even
		// though it touches no images or volumes: it still deletes host state.
		r.Post("/agents/{id}/system/build-cache/prune", h.ProxyPruneBuildCache)
	})

	// containerd bootstrap. Reading the verdict is harmless, so it sits on
	// containers:read; installing rewrites the host, so it uses exactly the same
	// gate as the system-wide destructive prune (containers:write) rather than a
	// new bucket. No licence gate: this is a host-management action, not a paid
	// capability.
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("containers", "read"))
		r.Get("/agents/{id}/system/containerd/status", h.ProxyContainerdStatus)
		r.Get("/hosts/{id}/system/containerd/status", h.ProxyContainerdStatus)
	})
	r.Group(func(r chi.Router) {
		r.Use(requirePermission("containers", "write"))
		r.Post("/agents/{id}/system/containerd/setup", h.ProxyContainerdSetup)
		// /hosts/{id} alias: the UI addresses machines as hosts, and both URL
		// shapes resolve to the same registered agent.
		r.Post("/hosts/{id}/system/containerd/setup", h.ProxyContainerdSetup)
	})

	// History and reports (reports.go). Gating is per route there.
	h.registerReportRoutes(r, requirePermission, featureGate)
}

// RegisterPublicRoutes registers agent API routes that don't require auth (for agent self-registration)
func (h *AgentHandler) RegisterPublicRoutes(r chi.Router) {
	r.Post("/agents/register", h.Register)
	r.Post("/agents/{id}/heartbeat", h.Heartbeat)
	r.Post("/agents/{id}/report", h.ReceiveReport)
	r.Post("/agents/{id}/events", h.ReceiveEvent)
}

// Register handles agent registration
func (h *AgentHandler) Register(w http.ResponseWriter, r *http.Request) {
	var reg protocol.AgentRegistration
	if err := ReadJSONLimit(w, r, &reg, 1<<20); err != nil { // 1 MiB
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		ErrorJSON(w, http.StatusForbidden, "Agent authentication is not configured")
		return
	}
	if reg.ScrapeURL != "" {
		if _, err := validateAgentScrapeURL(reg.ScrapeURL, allowlist, allowInsecureHTTP); err != nil {
			ErrorJSON(w, http.StatusBadRequest, "Scrape URL is not allowed by server configuration")
			return
		}
	}

	// Persist to DB
	hostInfoJSON, _ := json.Marshal(reg.HostInfo)
	dbAgent := models.Agent{
		AgentID:       reg.AgentID,
		Name:          reg.AgentName,
		Status:        "healthy",
		LastHeartbeat: time.Now(),
		Mode:          reg.Mode,
		RuntimeType:   reg.RuntimeType,
		AgentVersion:  reg.Version,
		HostInfo:      hostInfoJSON,
		ScrapeURL:     reg.ScrapeURL,
		Approved:      true, // Auto-approve for now
	}

	var existing models.Agent
	if err := h.DB.Where("agent_id = ?", reg.AgentID).First(&existing).Error; err == nil {
		// Update existing
		existing.Name = dbAgent.Name
		existing.LastHeartbeat = dbAgent.LastHeartbeat
		existing.HostInfo = dbAgent.HostInfo
		existing.Status = "healthy"
		existing.ScrapeURL = dbAgent.ScrapeURL
		existing.Mode = dbAgent.Mode
		existing.RuntimeType = dbAgent.RuntimeType
		existing.AgentVersion = dbAgent.AgentVersion
		h.DB.Save(&existing)
	} else if reg.Mode == "local" || reg.AgentID == "local-agent" {
		// If this is a local agent, check if an auto-detected placeholder agent exists and adopt it
		var placeholder models.Agent
		if err := h.DB.Where("agent_id LIKE ? OR mode = ?", "local-%", "local").First(&placeholder).Error; err == nil {
			placeholder.AgentID = reg.AgentID
			placeholder.Name = dbAgent.Name
			placeholder.LastHeartbeat = dbAgent.LastHeartbeat
			placeholder.HostInfo = dbAgent.HostInfo
			placeholder.Status = "healthy"
			placeholder.ScrapeURL = dbAgent.ScrapeURL
			placeholder.Mode = dbAgent.Mode
			placeholder.RuntimeType = dbAgent.RuntimeType
			placeholder.AgentVersion = dbAgent.AgentVersion
			h.DB.Save(&placeholder)
		} else {
			if h.License != nil && !h.License.CanAddHost() {
				state := h.License.GetState()
				ErrorJSON(w, http.StatusForbidden, fmt.Sprintf(
					"Host limit reached. Your %s plan allows %d host(s). Upgrade to add more.",
					state.Tier, state.MaxHosts))
				return
			}
			h.DB.Create(&dbAgent)
		}
	} else {
		// Check if an un-reported local placeholder can be reclaimed
		var placeholder models.Agent
		if h.License != nil && !h.License.CanAddHost() {
			if err := h.DB.Where("agent_id LIKE ? AND (last_report IS NULL OR last_report = ?)", "local-%", time.Time{}).First(&placeholder).Error; err == nil {
				placeholder.AgentID = reg.AgentID
				placeholder.Name = dbAgent.Name
				placeholder.LastHeartbeat = dbAgent.LastHeartbeat
				placeholder.HostInfo = dbAgent.HostInfo
				placeholder.Status = "healthy"
				placeholder.ScrapeURL = dbAgent.ScrapeURL
				placeholder.Mode = dbAgent.Mode
				placeholder.RuntimeType = dbAgent.RuntimeType
				placeholder.AgentVersion = dbAgent.AgentVersion
				h.DB.Save(&placeholder)
			} else {
				state := h.License.GetState()
				ErrorJSON(w, http.StatusForbidden, fmt.Sprintf(
					"Host limit reached. Your %s plan allows %d host(s). Upgrade to add more.",
					state.Tier, state.MaxHosts))
				return
			}
		} else {
			h.DB.Create(&dbAgent)
		}
	}

	state := &AgentState{
		ID:            reg.AgentID,
		Name:          reg.AgentName,
		HostInfo:      reg.HostInfo,
		LastHeartbeat: time.Now(),
		Status:        "healthy",
		Mode:          reg.Mode,
		RuntimeType:   reg.RuntimeType,
		AgentVersion:  reg.Version,
		ScrapeURL:     reg.ScrapeURL,
		Events:        make([]protocol.ContainerEvent, 0),
	}

	h.mu.Lock()
	h.agents[reg.AgentID] = state
	snapshotData, snapErr := json.Marshal(cloneForSnapshotLocked(state))
	h.mu.Unlock()

	// Persist snapshot to DB on the write workers, so Close() can drain it.
	if snapErr != nil {
		log.Printf("Failed to marshal agent snapshot for %s: %v", reg.AgentID, snapErr)
	} else if !h.enqueueWrite(persistJob{agentID: reg.AgentID, snapshot: snapshotData}) {
		// Registration is one-shot and the row matters: if the queue is
		// saturated, write inline rather than leave the agent with no snapshot
		// to be restored from on the next boot.
		h.persistSnapshot(reg.AgentID, snapshotData)
	}

	log.Printf("Agent registered and persisted: %s (%s)", reg.AgentName, reg.AgentID)

	WriteJSON(w, http.StatusOK, protocol.AgentRegistrationResponse{
		Success:       true,
		Message:       "Registration successful",
		ServerVersion: buildinfo.Version,
	})
}

// RegisterLocalAgent registers an agent programmatically (no HTTP request). Used for auto-detecting
// the local host when the server starts on a machine with a container runtime.
func (h *AgentHandler) RegisterLocalAgent(reg protocol.AgentRegistration) {
	hostInfoJSON, _ := json.Marshal(reg.HostInfo)
	dbAgent := models.Agent{
		AgentID:       reg.AgentID,
		Name:          reg.AgentName,
		Status:        "healthy",
		LastHeartbeat: time.Now(),
		Mode:          reg.Mode,
		RuntimeType:   reg.RuntimeType,
		AgentVersion:  reg.Version,
		HostInfo:      hostInfoJSON,
		Approved:      true,
	}

	var existing models.Agent
	if err := h.DB.Where("agent_id = ?", reg.AgentID).First(&existing).Error; err == nil {
		existing.Name = dbAgent.Name
		existing.LastHeartbeat = dbAgent.LastHeartbeat
		existing.HostInfo = dbAgent.HostInfo
		existing.Status = "healthy"
		h.DB.Save(&existing)
	} else {
		h.DB.Create(&dbAgent)
	}

	state := &AgentState{
		ID:            reg.AgentID,
		Name:          reg.AgentName,
		HostInfo:      reg.HostInfo,
		LastHeartbeat: time.Now(),
		Status:        "healthy",
		Mode:          reg.Mode,
		RuntimeType:   reg.RuntimeType,
		Events:        make([]protocol.ContainerEvent, 0),
	}

	h.mu.Lock()
	h.agents[reg.AgentID] = state
	snapshotData, snapErr := json.Marshal(cloneForSnapshotLocked(state))
	h.mu.Unlock()

	if snapErr != nil {
		log.Printf("Failed to marshal agent snapshot for %s: %v", reg.AgentID, snapErr)
	} else if !h.enqueueWrite(persistJob{agentID: reg.AgentID, snapshot: snapshotData}) {
		h.persistSnapshot(reg.AgentID, snapshotData)
	}
}

// ListAgents returns all registered agents. Supports ?tag= and ?runtime= query params for filtering.
func (h *AgentHandler) ListAgents(w http.ResponseWriter, r *http.Request) {
	filterTag := r.URL.Query().Get("tag")
	filterRuntime := r.URL.Query().Get("runtime")

	h.mu.RLock()

	agents := make([]*AgentState, 0, len(h.agents))
	for _, agent := range h.agents {
		// Compute display status without mutating (avoid write under RLock)
		displayStatus := agent.Status
		if time.Since(agent.LastHeartbeat) > 2*time.Minute {
			displayStatus = "offline"
		} else if time.Since(agent.LastHeartbeat) > time.Minute {
			displayStatus = "degraded"
		}

		// Filter by runtime if specified
		if filterRuntime != "" && agent.RuntimeType != filterRuntime {
			continue
		}

		// Filter by tag if specified
		if filterTag != "" {
			found := false
			for _, t := range agent.Tags {
				if t == filterTag {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		// Clone with the computed status so encoding after RUnlock cannot race
		// with the in-place Metrics mutations ReceiveReport performs.
		agentCopy := cloneForSnapshotLocked(agent)
		agentCopy.Status = displayStatus
		agents = append(agents, agentCopy)
	}
	h.mu.RUnlock()

	WriteJSON(w, http.StatusOK, agents)
}

// GetAgent returns a specific agent
func (h *AgentHandler) GetAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	h.mu.RLock()
	agent, exists := h.agents[id]
	if !exists {
		h.mu.RUnlock()
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}
	// Clone under the read lock, then encode after releasing it: a slow client
	// must not hold the lock (and thereby block report ingestion for every
	// agent) for the duration of the response write.
	agentCopy := cloneForSnapshotLocked(agent)
	h.mu.RUnlock()
	WriteJSON(w, http.StatusOK, agentCopy)
}

// DeleteAgent removes an agent and all associated data.
func (h *AgentHandler) DeleteAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	h.mu.Lock()
	delete(h.agents, id)
	h.mu.Unlock()

	// Clean up all associated data
	h.DB.Where("agent_id = ?", id).Delete(&models.Agent{})
	h.DB.Where("agent_id = ?", id).Delete(&models.AgentSnapshot{})
	h.DB.Where("agent_id = ?", id).Delete(&models.AlertEvent{})
	if h.Store != nil {
		if err := h.Store.DeleteAgent(r.Context(), id); err != nil {
			log.Printf("Failed to delete history for agent %s: %v", id, err)
		}
	}
	h.deriverFor().Forget(id)

	WriteJSON(w, http.StatusOK, map[string]string{"message": "Agent removed"})
}

// UpdateAgentTags updates the tags for an agent.
// PUT /api/v1/agents/{id}/tags with body {"tags": ["prod", "us-east"]}
func (h *AgentHandler) UpdateAgentTags(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var body struct {
		Tags []string `json:"tags"`
	}
	if err := ReadJSON(w, r, &body); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	// Update in-memory state
	h.mu.Lock()
	agent, exists := h.agents[id]
	if exists {
		agent.Tags = body.Tags
	}
	h.mu.Unlock()

	if !exists {
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}

	// Persist to DB
	tagsJSON, _ := json.Marshal(body.Tags)
	h.DB.Model(&models.Agent{}).Where("agent_id = ?", id).Update("tags", tagsJSON)

	WriteJSON(w, http.StatusOK, map[string]interface{}{"message": "Tags updated", "tags": body.Tags})
}

// Heartbeat handles agent heartbeat
func (h *AgentHandler) Heartbeat(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var heartbeat protocol.AgentHeartbeat
	if err := ReadJSONLimit(w, r, &heartbeat, 1<<20); err != nil { // 1 MiB
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	// Sanitize status: an agent sending arbitrary strings would otherwise
	// propagate invalid states through the UI and DB.
	switch heartbeat.Status {
	case "healthy", "degraded", "unhealthy":
	default:
		log.Printf("Heartbeat from %s: invalid status %q, defaulting to healthy", id, heartbeat.Status)
		heartbeat.Status = "healthy"
	}

	h.mu.Lock()
	agent, exists := h.agents[id]
	if !exists {
		// Try to load from DB (lazy load/recovery)
		var dbAgent models.Agent
		if err := h.DB.Where("agent_id = ?", id).First(&dbAgent).Error; err == nil {
			var hostInfo *protocol.HostInfo
			if len(dbAgent.HostInfo) > 0 {
				json.Unmarshal(dbAgent.HostInfo, &hostInfo)
			}
			agent = &AgentState{
				ID:            dbAgent.AgentID,
				Name:          dbAgent.Name,
				HostInfo:      hostInfo,
				LastHeartbeat: dbAgent.LastHeartbeat,
				LastReport:    dbAgent.LastReport,
				Status:        dbAgent.Status,
				Mode:          dbAgent.Mode,
				ScrapeURL:     dbAgent.ScrapeURL,
				Events:        make([]protocol.ContainerEvent, 0),
			}
			h.agents[id] = agent
			exists = true
		}
	}

	if exists {
		agent.LastHeartbeat = time.Now()
		agent.Status = heartbeat.Status
	}
	h.mu.Unlock()

	if !exists {
		ErrorJSON(w, http.StatusNotFound, "Agent not registered")
		return
	}

	// Persist on the write workers rather than an untracked goroutine, so a
	// heartbeat accepted moments before shutdown is drained by Close() instead
	// of being killed mid-write.
	persistedAt := time.Now()
	h.enqueueWrite(persistJob{
		agentID:         id,
		heartbeatAt:     &persistedAt,
		heartbeatStatus: heartbeat.Status,
	})

	h.updateGauges()
	WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ReceiveReport handles agent data report
func (h *AgentHandler) ReceiveReport(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	observability.ReportIngestTotal.Inc()

	var report protocol.AgentReport
	if err := ReadJSONLimit(w, r, &report, 25<<20); err != nil { // 25 MiB — full container/image/volume/network inventory
		observability.ReportIngestErrors.Inc()
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	if !h.applyReport(id, &report, time.Now()) {
		ErrorJSON(w, http.StatusNotFound, "Agent not registered")
		return
	}
	WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// applyReport replaces an agent's live state with report, then queues the
// snapshot, last_report stamp and history write. It reports false when the
// agent is not registered (and not recoverable from the database). It is the
// single state-apply path for pushed reports and for refreshes after a
// mutation (see proxyMutation).
func (h *AgentHandler) applyReport(agentID string, report *protocol.AgentReport, receivedAt time.Time) bool {
	var snapshot *AgentState

	h.mu.Lock()
	agent, exists := h.agents[agentID]
	if !exists {
		// Try to load from DB (lazy load/recovery)
		var dbAgent models.Agent
		if err := h.DB.Where("agent_id = ?", agentID).First(&dbAgent).Error; err == nil {
			var hostInfo *protocol.HostInfo
			if len(dbAgent.HostInfo) > 0 {
				json.Unmarshal(dbAgent.HostInfo, &hostInfo)
			}
			agent = &AgentState{
				ID:            dbAgent.AgentID,
				Name:          dbAgent.Name,
				HostInfo:      hostInfo,
				LastHeartbeat: dbAgent.LastHeartbeat,
				LastReport:    dbAgent.LastReport,
				Status:        dbAgent.Status,
				Mode:          dbAgent.Mode,
				ScrapeURL:     dbAgent.ScrapeURL,
				Events:        make([]protocol.ContainerEvent, 0),
			}
			h.agents[agentID] = agent
			exists = true
		}
	}

	var restartEvents, swarmEvents []models.RuntimeEvent
	if exists {
		prevHost, prevNodes := agent.HostInfo, agent.SwarmNodes
		agent.LastReport = time.Now()
		if h.runtimeEvents != nil {
			restartEvents = restartDeltaEvents(agent, report.Containers, time.Now(), h.swarmNodeClustersLocked(time.Now()))
		}
		agent.Containers = report.Containers
		agent.Images = report.Images
		agent.Networks = report.Networks
		agent.Volumes = report.Volumes
		agent.Pods = report.Pods
		if h.runtimeEvents != nil {
			swarmEvents = h.swarmDeltaEvents(agent, report.Services, agentID, time.Now())
		}
		agent.Services = report.Services
		agent.SwarmNodes = report.SwarmNodes
		agent.GPUs = report.GPUs
		if report.DiskUsage != nil {
			agent.DiskUsage = report.DiskUsage
		}
		if report.HostInfo != nil {
			agent.HostInfo = report.HostInfo
		}
		if swarmMembershipChanged(prevHost, agent.HostInfo, prevNodes, agent.SwarmNodes) {
			h.invalidateSwarmNodeClusters()
		}
		if report.Stats != nil {
			agent.Stats = report.Stats
		}

		// Map metrics by container ID
		if len(report.Metrics) > 0 {
			if agent.Metrics == nil {
				agent.Metrics = make(map[string]protocol.ContainerMetrics)
			}
			for _, m := range report.Metrics {
				agent.Metrics[m.ContainerID] = m
			}
		}

		// Clone while holding the write lock; marshal after releasing it (see
		// cloneForSnapshotLocked) so encoding cost does not serialize report
		// ingestion for every other agent.
		snapshot = cloneForSnapshotLocked(agent)
	}
	h.mu.Unlock()

	if !exists {
		return false
	}
	for _, ev := range restartEvents {
		h.runtimeEvents.Enqueue(ev)
	}
	for _, ev := range swarmEvents {
		h.runtimeEvents.Enqueue(ev)
	}

	var snapshotData []byte
	if snapshot != nil {
		data, err := json.Marshal(snapshot)
		if err != nil {
			log.Printf("Failed to marshal agent snapshot for %s: %v", agentID, err)
		} else {
			snapshotData = data
		}
	}

	// Enqueue DB writes via worker pool (non-blocking)
	now := time.Now()
	h.enqueueWrite(persistJob{
		agentID:    agentID,
		snapshot:   snapshotData,
		reportedAt: &now,
		report:     report,
		receivedAt: receivedAt,
	})

	h.updateGauges()
	return true
}

// ReceiveEvent handles container events pushed by an agent.
func (h *AgentHandler) ReceiveEvent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	var event protocol.ContainerEvent
	if err := ReadJSONLimit(w, r, &event, 1<<20); err != nil { // 1 MiB
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	h.ingestEvent(id, event)

	WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// ingestEvent records one runtime event for an agent. It is the single path
// for both push (ReceiveEvent) and pull (the event poller).
//
// Events carrying a sequence number are deduplicated per agent: anything at or
// below AgentState.LastSeq was already ingested, so an agent in hybrid mode
// that both pushes and is polled does not double-count. Seq 0 comes from agents
// that predate sequence numbers and is never deduplicated.
//
// It returns false when the event was a duplicate or the agent is unknown.
func (h *AgentHandler) ingestEvent(agentID string, event protocol.ContainerEvent) bool {
	agentName := ""
	h.mu.Lock()
	agent, exists := h.agents[agentID]
	if !exists {
		h.mu.Unlock()
		return false
	}
	if bootID := event.Attributes["boot_id"]; bootID != "" && bootID != agent.BootID {
		agent.BootID = bootID
		agent.LastSeq = 0
	}
	if event.Seq != 0 {
		if event.Seq <= agent.LastSeq {
			h.mu.Unlock()
			return false
		}
		agent.LastSeq = event.Seq
	}
	agentName = agent.Name
	// Keep only last 100 events
	agent.Events = append(agent.Events, event)
	if len(agent.Events) > 100 {
		agent.Events = agent.Events[len(agent.Events)-100:]
	}
	// The scope is computed here, from the container as it was last reported,
	// so the stored row never needs a live join. Activity ingest is unchanged.
	var stored *models.RuntimeEvent
	if h.runtimeEvents != nil {
		now := time.Now()
		if row, ok := buildRuntimeEvent(agent, agentID, event, now, h.swarmNodeClustersLocked(now)); ok {
			stored = &row
		}
	}
	h.mu.Unlock()

	if stored != nil {
		h.runtimeEvents.Enqueue(*stored)
	}

	log.Printf("Event from %s: %s %s (attrs: %+v)", agentID[:min(len(agentID), 8)], event.Action, event.ContainerName, event.Attributes)

	// History (image, builder and container events) goes through the same
	// shard as the agent's reports, so it stays ordered with them.
	if h.Store != nil {
		ev := event
		h.enqueueWrite(persistJob{agentID: agentID, event: &ev, receivedAt: time.Now()})
	}

	if h.Activity != nil {
		go h.Activity.IngestSystemEvent(agentID, agentName, event)
	}
	return true
}

// buildRuntimeEvent turns one runtime event into its stored form, tagged with
// the scope and workload of its container. It returns false for sandbox and
// infra containers and for events that name no container. The caller holds
// h.mu. swarmClusters is the node-to-cluster index the read model also uses
// (workloads.SwarmNodeClusters), so an event lands in the same swarm scope as
// its container.
func buildRuntimeEvent(agent *AgentState, agentID string, event protocol.ContainerEvent, now time.Time, swarmClusters map[string]string) (models.RuntimeEvent, bool) {
	if event.ContainerID == "" {
		return models.RuntimeEvent{}, false
	}
	c, found := findContainer(agent.Containers, event.ContainerID)
	if !found {
		c = protocol.Container{ID: event.ContainerID, Name: event.ContainerName, Namespace: event.Namespace}
	}
	pl := workloads.Classify(workloads.Input{
		HostID:        agentID,
		HostName:      agent.Name,
		RuntimeType:   agent.RuntimeType,
		HostInfo:      agent.HostInfo,
		Container:     c,
		Sandbox:       workloads.SandboxLabels(agent.Pods, c),
		Attrs:         event.Attributes,
		SwarmClusters: swarmClusters,
	})
	if pl.Hidden {
		return models.RuntimeEvent{}, false
	}

	ts := event.Timestamp
	if ts.IsZero() {
		ts = now
	}
	name := event.ContainerName
	if name == "" {
		name = c.Name
	}
	runtimeNS := event.Namespace
	if runtimeNS == "" {
		runtimeNS = c.Namespace
	}
	row := models.RuntimeEvent{
		AgentID:       agentID,
		Seq:           event.Seq,
		HostName:      agent.Name,
		TS:            ts.UTC(),
		ScopeKey:      pl.Key,
		Workload:      pl.Owner.Workload,
		Pod:           pl.Owner.Pod,
		ContainerID:   event.ContainerID,
		ContainerName: name,
		RuntimeNS:     runtimeNS,
		Action:        event.Action,
		Reason:        event.Attributes["reason"],
		Source:        "runtime",
		AttrsJSON:     eventAttrsJSON(event.Attributes),
	}
	if code, err := strconv.Atoi(event.Attributes["exitCode"]); err == nil {
		row.ExitCode = &code
	}
	return row, true
}

// eventAttrsJSON keeps the few attributes worth a column-free record. Docker
// events carry every label on the container, which would bloat each row.
func eventAttrsJSON(attrs map[string]string) string {
	keep := map[string]string{}
	for _, k := range []string{"exitCode", "signal", "image", "name"} {
		if v, ok := attrs[k]; ok {
			keep[k] = v
		}
	}
	if len(keep) == 0 {
		return ""
	}
	b, err := json.Marshal(keep)
	if err != nil {
		return ""
	}
	return string(b)
}

// restartDeltaEvents reports containers whose RestartCount grew since the last
// report. The runtime's own restart events can be lost (buffer overflow, agent
// restart), and RestartCount is the durable record, so the increase is stored
// as a report-sourced restart. The caller holds h.mu and passes the containers
// the agent is about to replace.
func restartDeltaEvents(agent *AgentState, next []protocol.Container, now time.Time, swarmClusters map[string]string) []models.RuntimeEvent {
	prev := make(map[string]int, len(agent.Containers))
	for _, c := range agent.Containers {
		prev[c.ID] = c.RestartCount
	}
	var out []models.RuntimeEvent
	for _, c := range next {
		before, seen := prev[c.ID]
		if !seen || c.RestartCount <= before {
			continue
		}
		row, ok := buildRuntimeEvent(agent, agent.ID, protocol.ContainerEvent{
			ContainerID:   c.ID,
			ContainerName: c.Name,
			Namespace:     c.Namespace,
			Action:        "restart",
			Timestamp:     now,
			Attributes:    map[string]string{"reason": fmt.Sprintf("restart_count +%d", c.RestartCount-before)},
		}, now, swarmClusters)
		if !ok {
			continue
		}
		row.Source = "report"
		out = append(out, row)
	}
	return out
}

func findContainer(containers []protocol.Container, id string) (protocol.Container, bool) {
	for _, c := range containers {
		if c.ID == id {
			return c, true
		}
	}
	return protocol.Container{}, false
}

// GetAgentContainers returns containers from a specific agent with merged metrics.
func (h *AgentHandler) GetAgentContainers(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Build the response under the read lock (it only reads fields that
	// ReceiveReport replaces wholesale under the write lock), then release
	// before writing so a slow client cannot block report ingestion.
	h.mu.RLock()
	agent, exists := h.agents[id]
	if !exists {
		h.mu.RUnlock()
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}

	result := make([]AgentContainerResponse, 0, len(agent.Containers))
	for _, c := range agent.Containers {
		cpuUsage := "0.00%"
		memUsage := "0 B"
		diskIO := "0 B / 0 B"
		var networkRx, networkTx uint64

		if m, ok := agent.Metrics[c.ID]; ok {
			cpuUsage = fmt.Sprintf("%.2f%%", m.CPUPercent)
			memUsage = formatMetricBytes(m.MemoryUsage)
			diskIO = fmt.Sprintf("%s / %s", formatMetricBytes(m.BlockRead), formatMetricBytes(m.BlockWrite))
			networkRx = m.NetworkRx
			networkTx = m.NetworkTx
		}

		owner := workloads.DeriveOwnership(c.Labels, sandboxLabelsFor(agent.Pods, c), c.PodName)
		result = append(result, AgentContainerResponse{
			Namespace:    c.Namespace,
			RestartCount: c.RestartCount,
			PodID:        c.PodID,
			PodName:      c.PodName,
			Ownership:    &owner,
			ID:           c.ID,
			Name:         c.Name,
			Image:        c.Image,
			ImageID:      c.ImageID,
			Command:      c.Command,
			Created:      c.Created,
			State:        c.State,
			Status:       c.Status,
			Ports:        c.Ports,
			Labels:       c.Labels,
			NetworkMode:  c.NetworkMode,
			Networks:     c.Networks,
			Mounts:       c.Mounts,
			IPAddress:    c.IPAddress,
			CPUUsage:     cpuUsage,
			MemoryUsage:  memUsage,
			DiskIO:       diskIO,
			NetworkRx:    networkRx,
			NetworkTx:    networkTx,
		})
	}
	h.mu.RUnlock()

	WriteJSON(w, http.StatusOK, result)
}

// GetAgentImages returns images from a specific agent with computed usage status.
func (h *AgentHandler) GetAgentImages(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// ReceiveReport replaces these slices wholesale under the write lock, so
	// the references read here stay immutable once the lock is released.
	h.mu.RLock()
	agent, exists := h.agents[id]
	if !exists {
		h.mu.RUnlock()
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}

	usedImages := computeUsedImageIDs(agent.Containers)

	result := make([]AgentImageResponse, 0, len(agent.Images))
	for _, img := range agent.Images {
		status := "unused"
		if usedImages[img.ID] {
			status = "used"
		} else {
			for _, tag := range img.RepoTags {
				if usedImages[tag] {
					status = "used"
					break
				}
			}
		}

		result = append(result, AgentImageResponse{
			ID:              img.ID,
			RepoTags:        img.RepoTags,
			RepoDigests:     img.RepoDigests,
			Created:         img.Created,
			Size:            img.Size,
			VirtualSize:     img.VirtualSize,
			Labels:          img.Labels,
			Containers:      img.Containers,
			Status:          status,
			UpdateAvailable: false,
		})
	}
	h.mu.RUnlock()

	WriteJSON(w, http.StatusOK, result)
}

// GetAgentNetworks returns networks from a specific agent
func (h *AgentHandler) GetAgentNetworks(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Copy the reference under the lock; ReceiveReport replaces the slice
	// wholesale under the write lock, so encoding it after unlock is safe.
	h.mu.RLock()
	agent, exists := h.agents[id]
	if !exists {
		h.mu.RUnlock()
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}
	networks := agent.Networks
	h.mu.RUnlock()

	WriteJSON(w, http.StatusOK, networks)
}

// GetAgentVolumes returns volumes from a specific agent
func (h *AgentHandler) GetAgentVolumes(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Copy the reference under the lock; ReceiveReport replaces the slice
	// wholesale under the write lock, so encoding it after unlock is safe.
	h.mu.RLock()
	agent, exists := h.agents[id]
	if !exists {
		h.mu.RUnlock()
		ErrorJSON(w, http.StatusNotFound, "Agent not found")
		return
	}
	volumes := agent.Volumes
	h.mu.RUnlock()

	WriteJSON(w, http.StatusOK, volumes)
}

// GetAgentStates implements alerts.AgentStateProvider for the alert evaluator.
func (h *AgentHandler) GetAgentStates() map[string]alerts.AgentInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()

	result := make(map[string]alerts.AgentInfo, len(h.agents))
	for id, agent := range h.agents {
		result[id] = alerts.AgentInfo{
			ID:            agent.ID,
			Name:          agent.Name,
			Status:        agent.Status,
			LastHeartbeat: agent.LastHeartbeat,
			Containers:    len(agent.Containers),
		}
	}
	return result
}

// ListHosts returns all hosts (same as agents for now)
func (h *AgentHandler) ListHosts(w http.ResponseWriter, r *http.Request) {
	h.ListAgents(w, r)
}

// GetHostContainers returns containers from a specific host
func (h *AgentHandler) GetHostContainers(w http.ResponseWriter, r *http.Request) {
	h.GetAgentContainers(w, r)
}

// GetHostImages returns images from a specific host
func (h *AgentHandler) GetHostImages(w http.ResponseWriter, r *http.Request) {
	h.GetAgentImages(w, r)
}

// QueryContainerMetrics returns historical metrics for a specific container.
// GET /api/v1/metrics/containers/{containerId}?from=&to=&limit=&agent_id=
func (h *AgentHandler) QueryContainerMetrics(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	if h.Store == nil {
		ErrorJSON(w, http.StatusServiceUnavailable, "Metrics store not available")
		return
	}

	params := h.parseMetricsQuery(r)
	params.ContainerID = containerID

	results, err := h.Store.RawMetrics(r.Context(), params)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query metrics: "+err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, results)
}

// QueryAgentMetrics returns historical metrics for all containers on an agent.
// GET /api/v1/agents/{id}/metrics?from=&to=&limit=&container_id=
func (h *AgentHandler) QueryAgentMetrics(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")

	if h.Store == nil {
		ErrorJSON(w, http.StatusServiceUnavailable, "Metrics store not available")
		return
	}

	params := h.parseMetricsQuery(r)
	params.AgentID = agentID

	results, err := h.Store.RawMetrics(r.Context(), params)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to query metrics: "+err.Error())
		return
	}

	WriteJSON(w, http.StatusOK, results)
}

// parseMetricsQuery extracts common query parameters for metrics endpoints.
func (h *AgentHandler) parseMetricsQuery(r *http.Request) tsdb.RawQuery {
	params := tsdb.RawQuery{}

	if v := r.URL.Query().Get("agent_id"); v != "" {
		params.AgentID = v
	}
	if v := r.URL.Query().Get("container_id"); v != "" {
		params.ContainerID = v
	}
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			params.From = t
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			params.To = t
		}
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			params.Limit = n
		}
	}

	return params
}

// wsDialer is a shared dialer with a sensible handshake timeout.
var wsDialer = &websocket.Dialer{HandshakeTimeout: 10 * time.Second}

// ProxyStreamExec proxies usage of the exec-stream to an agent
func (h *AgentHandler) ProxyStreamExec(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")

	h.mu.RLock()
	agent, exists := h.agents[agentID]
	h.mu.RUnlock()

	if !exists {
		http.Error(w, "Agent not found", http.StatusNotFound)
		return
	}

	// Local mode: serve directly from local Docker client (no remote agent)
	if agent.Mode == "local" {
		localHandler := &ContainerHandler{}
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", containerID)
		req := r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		localHandler.StreamExec(w, req)
		return
	}

	if agent.ScrapeURL == "" {
		http.Error(w, "Agent scrape URL not configured", http.StatusBadGateway)
		return
	}

	query := url.Values{}
	query.Set("id", containerID)
	if shell := r.URL.Query().Get("shell"); shell != "" {
		query.Set("shell", shell)
	}

	agentConn, _, err := h.dialAgentWebSocket(r, agent.ScrapeURL, "/api/exec", query)
	if err != nil {
		log.Printf("ProxyStreamExec: agent %s dial failed: %v", agentID, err)
		http.Error(w, "Failed to connect to agent", http.StatusBadGateway)
		return
	}
	defer agentConn.Close()

	// Upgrade Client Connection
	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()
	// security: cap inbound frames and detect dead peers with ping/pong.
	wsConfigure(clientConn, wsReadLimitExecInput)
	defer wsKeepalive(clientConn, 30*time.Second, 90*time.Second)()
	_ = clientConn.SetReadDeadline(time.Now().Add(90 * time.Second))

	// Pipe
	errCh := make(chan error, 2)

	go func() {
		for {
			mt, message, err := agentConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := clientConn.WriteMessage(mt, message); err != nil {
				errCh <- err
				return
			}
		}
	}()

	go func() {
		for {
			mt, message, err := clientConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := agentConn.WriteMessage(mt, message); err != nil {
				errCh <- err
				return
			}
		}
	}()

	<-errCh
}

// ProxyListContainerFiles proxies file listing to an agent
func (h *AgentHandler) ProxyListContainerFiles(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	path := r.URL.Query().Get("path")

	q := url.Values{}
	q.Set("id", containerID)
	q.Set("path", path)
	h.proxyRequest(w, r, http.MethodGet, "/api/files?"+q.Encode())
}

// ProxyStreamLogs proxies log streaming to an agent
func (h *AgentHandler) ProxyStreamLogs(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")

	// Pass through non-sensitive log filters only; credentials in query
	// parameters are stripped by dialAgentWebSocket.
	query := r.URL.Query()

	h.mu.RLock()
	agent, exists := h.agents[agentID]
	h.mu.RUnlock()

	if !exists {
		http.Error(w, "Agent not found", http.StatusNotFound)
		return
	}

	// Local mode: serve directly from local Docker client (no remote agent)
	if agent.Mode == "local" {
		localHandler := &ContainerHandler{}
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", containerID)
		req := r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		localHandler.StreamLogs(w, req)
		return
	}

	if agent.ScrapeURL == "" {
		http.Error(w, "Agent scrape URL not configured", http.StatusBadGateway)
		return
	}

	// Build target WebSocket URL — scrapeURL is http/https, convert to ws/wss
	query.Set("id", containerID)
	agentConn, _, err := h.dialAgentWebSocket(r, agent.ScrapeURL, "/api/logs", query)
	if err != nil {
		log.Printf("ProxyStreamLogs: agent %s dial failed: %v", agentID, err)
		http.Error(w, "Failed to connect to agent", http.StatusBadGateway)
		return
	}
	defer agentConn.Close()

	// Upgrade client connection to WebSocket
	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("ProxyStreamLogs: client upgrade failed: %v", err)
		return
	}
	defer clientConn.Close()
	wsConfigure(clientConn, wsReadLimitRelay)
	defer wsPingCloser(clientConn, 30*time.Second)()

	// Bidirectional pipe — stop on first error in either direction
	errCh := make(chan error, 2)

	go func() {
		for {
			mt, msg, err := agentConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := clientConn.WriteMessage(mt, msg); err != nil {
				errCh <- err
				return
			}
		}
	}()

	go func() {
		for {
			_, _, err := clientConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
		}
	}()

	<-errCh
}

// ProxyStreamStats proxies stats streaming to an agent
func (h *AgentHandler) ProxyStreamStats(w http.ResponseWriter, r *http.Request) {
	agentID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")

	h.mu.RLock()
	agent, exists := h.agents[agentID]
	h.mu.RUnlock()

	if !exists {
		http.Error(w, "Agent not found", http.StatusNotFound)
		return
	}

	// Local mode: serve directly from local Docker client (no remote agent)
	if agent.Mode == "local" {
		localHandler := &ContainerHandler{}
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", containerID)
		req := r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		localHandler.StreamStats(w, req)
		return
	}

	if agent.ScrapeURL == "" {
		http.Error(w, "Agent scrape URL not configured", http.StatusBadGateway)
		return
	}

	query := url.Values{}
	query.Set("id", containerID)
	agentConn, _, err := h.dialAgentWebSocket(r, agent.ScrapeURL, "/api/stats", query)
	if err != nil {
		log.Printf("ProxyStreamStats: agent %s dial failed: %v", agentID, err)
		http.Error(w, "Failed to connect to agent", http.StatusBadGateway)
		return
	}
	defer agentConn.Close()

	// Upgrade Client Connection
	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientConn.Close()
	// security: cap inbound frames; a failed keepalive ping closes the
	// socket so a zombie browser tab can't pin the agent connection open.
	wsConfigure(clientConn, wsReadLimitRelay)
	defer wsPingCloser(clientConn, 30*time.Second)()

	// Pipe
	errCh := make(chan error, 2)

	go func() {
		for {
			mt, message, err := agentConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
			if err := clientConn.WriteMessage(mt, message); err != nil {
				errCh <- err
				return
			}
		}
	}()

	go func() {
		for {
			// We don't expect input from client for stats, but keep pipe open
			_, _, err := clientConn.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}
		}
	}()

	<-errCh
}
