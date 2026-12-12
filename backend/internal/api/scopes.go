package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"conman-backend/internal/events"
	"conman-backend/internal/logfanout"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"gorm.io/gorm"
)

// ScopesHandler serves the Namespaces (workloads) API: the scope list and
// detail, per-scope and per-container runtime events, the live event stream,
// and kubectl hints. Every route is gated by the `workloads` feature and the
// `workloads:read` Casbin object.
type ScopesHandler struct {
	DB     *gorm.DB
	Model  *workloads.ReadModel
	Stream *events.Stream
	// Logs serves the consolidated log stream (log_aggregation). Nil disables it.
	Logs *logfanout.Manager
}

// NewScopesHandler wires the read model and the live stream. Stream may be nil
// in tests, in which case the WebSocket answers with an error frame.
func NewScopesHandler(db *gorm.DB, model *workloads.ReadModel, stream *events.Stream) *ScopesHandler {
	return &ScopesHandler{DB: db, Model: model, Stream: stream}
}

// RegisterRoutes mounts the workloads routes. requireFeature is
// middleware.RequireFeature from the caller, because the api package cannot
// import middleware.
func (h *ScopesHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, requireFeature func(string) func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(requireFeature("workloads"))
		r.Use(requirePermission("workloads", "read"))
		r.Get("/scopes", h.ListScopes)
		r.Get("/scopes/detail", h.GetScope)
		r.Get("/scopes/events", h.ListScopeEvents)
		r.Get("/scopes/events/stream", h.StreamScopeEvents)
		r.Get("/scopes/kubectl-hints", h.KubectlHints)
		r.Get("/agents/{id}/containers/{containerId}/runtime-events", h.ContainerRuntimeEvents)
	})
	h.registerLogRoutes(r, requirePermission, requireFeature)
}

// runtimeEventDTO is the wire shape for one event (contract: /scopes/events).
type runtimeEventDTO struct {
	ID            uint      `json:"id"`
	TS            time.Time `json:"ts"`
	HostID        string    `json:"host_id"`
	HostName      string    `json:"host_name"`
	ScopeKey      string    `json:"scope_key"`
	Workload      string    `json:"workload"`
	Pod           string    `json:"pod"`
	ContainerID   string    `json:"container_id"`
	ContainerName string    `json:"container_name"`
	RuntimeNS     string    `json:"runtime_ns"`
	Action        string    `json:"action"`
	ExitCode      *int      `json:"exit_code"`
	Reason        string    `json:"reason"`
	Source        string    `json:"source"`
}

func toRuntimeEventDTO(e models.RuntimeEvent) runtimeEventDTO {
	return runtimeEventDTO{
		ID:            e.ID,
		TS:            e.TS,
		HostID:        e.AgentID,
		HostName:      e.HostName,
		ScopeKey:      e.ScopeKey,
		Workload:      e.Workload,
		Pod:           e.Pod,
		ContainerID:   e.ContainerID,
		ContainerName: e.ContainerName,
		RuntimeNS:     e.RuntimeNS,
		Action:        e.Action,
		ExitCode:      e.ExitCode,
		Reason:        e.Reason,
		Source:        e.Source,
	}
}

// ListScopes handles GET /scopes?kind=&host=.
func (h *ScopesHandler) ListScopes(w http.ResponseWriter, r *http.Request) {
	view, err := h.Model.View(r.Context())
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to build scopes")
		return
	}
	kind := r.URL.Query().Get("kind")
	host := r.URL.Query().Get("host")

	out := make([]workloads.ScopeSummary, 0, len(view.Scopes))
	for _, sd := range view.Scopes {
		s := sd.Scope
		if kind != "" && s.Kind != kind {
			continue
		}
		if host != "" && !hasHost(s.Hosts, host) {
			continue
		}
		out = append(out, s)
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{"scopes": out})
}

func hasHost(hosts []workloads.HostRef, id string) bool {
	for _, h := range hosts {
		if h.ID == id {
			return true
		}
	}
	return false
}

// findScope returns the detail for one key, or nil.
func (h *ScopesHandler) findScope(r *http.Request, key string) (*workloads.ScopeDetail, error) {
	view, err := h.Model.View(r.Context())
	if err != nil {
		return nil, err
	}
	for i := range view.Scopes {
		if view.Scopes[i].Scope.Key == key {
			return &view.Scopes[i], nil
		}
	}
	return nil, nil
}

// GetScope handles GET /scopes/detail?key=.
func (h *ScopesHandler) GetScope(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if key == "" {
		ErrorJSON(w, http.StatusBadRequest, "key is required")
		return
	}
	sd, err := h.findScope(r, key)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to build scopes")
		return
	}
	if sd == nil {
		ErrorJSON(w, http.StatusNotFound, "Scope not found")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{
		"scope":     sd.Scope,
		"workloads": sd.Workloads,
	})
}

// ListScopeEvents handles GET /scopes/events.
func (h *ScopesHandler) ListScopeEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := q.Get("key")
	if key == "" {
		ErrorJSON(w, http.StatusBadRequest, "key is required")
		return
	}
	f := events.Filter{
		ScopeKey:  key,
		Pod:       q.Get("pod"),
		Container: q.Get("container"),
		Action:    q.Get("action"),
	}
	if since := q.Get("since"); since != "" {
		t, err := time.Parse(time.RFC3339, since)
		if err != nil {
			ErrorJSON(w, http.StatusBadRequest, "since must be RFC3339")
			return
		}
		f.Since = t
	}
	limit, ok := parseLimit(q.Get("limit"))
	if !ok {
		ErrorJSON(w, http.StatusBadRequest, "limit must be a positive integer, at most 1000")
		return
	}
	f.Limit = limit

	rows, err := events.Query(h.DB, f)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to read runtime events")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{"events": toDTOs(rows)})
}

// ContainerRuntimeEvents handles GET /agents/{id}/containers/{containerId}/runtime-events.
func (h *ScopesHandler) ContainerRuntimeEvents(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseLimit(r.URL.Query().Get("limit"))
	if !ok {
		ErrorJSON(w, http.StatusBadRequest, "limit must be a positive integer, at most 1000")
		return
	}
	rows, err := events.Query(h.DB, events.Filter{
		AgentID:     chi.URLParam(r, "id"),
		ContainerID: chi.URLParam(r, "containerId"),
		Limit:       limit,
	})
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to read runtime events")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{"events": toDTOs(rows)})
}

// KubectlHints handles GET /scopes/kubectl-hints?key=&pod=&workload=. The
// workload kind is looked up from the current view, because the contract does
// not pass it: rollout and scale hints depend on whether the workload is a
// Deployment, StatefulSet or DaemonSet.
func (h *ScopesHandler) KubectlHints(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	key := q.Get("key")
	if key == "" {
		ErrorJSON(w, http.StatusBadRequest, "key is required")
		return
	}
	pod := q.Get("pod")
	workload := q.Get("workload")
	kind := ""
	if workload != "" {
		sd, err := h.findScope(r, key)
		if err != nil {
			ErrorJSON(w, http.StatusInternalServerError, "Failed to build scopes")
			return
		}
		if sd != nil {
			for _, wl := range sd.Workloads {
				if wl.Name == workload {
					kind = wl.Kind
					break
				}
			}
		}
	}
	WriteJSON(w, http.StatusOK, map[string]interface{}{
		"hints": workloads.KubectlHints(key, pod, workload, kind),
	})
}

var scopeStreamUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// StreamScopeEvents handles WS /scopes/events/stream?key=&token=. Text frames:
// {"type":"event","event":{...}}, or {"type":"error","message":"..."} followed
// by a close. Authentication is the normal ?token= path for upgrade requests.
func (h *ScopesHandler) StreamScopeEvents(w http.ResponseWriter, r *http.Request) {
	conn, err := scopeStreamUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	wsConfigure(conn, wsReadLimitExecInput)

	key := r.URL.Query().Get("key")
	if key == "" {
		wsError(conn, "key is required")
		return
	}
	if h.Stream == nil {
		wsError(conn, "live event stream is not available on this instance")
		return
	}

	sub := h.Stream.Subscribe(func(e models.RuntimeEvent) bool { return e.ScopeKey == key })
	defer sub.Close()

	stopPing := wsPingCloser(conn, 25*time.Second)
	defer stopPing()

	// Nothing is expected from the client; reading is what notices a close.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-done:
			return
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			frame := map[string]interface{}{"type": "event", "event": toRuntimeEventDTO(ev)}
			if err := conn.WriteJSON(frame); err != nil {
				return
			}
		}
	}
}

func wsError(conn *websocket.Conn, message string) {
	b, _ := json.Marshal(map[string]string{"type": "error", "message": message})
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = conn.WriteMessage(websocket.TextMessage, b)
}

func toDTOs(rows []models.RuntimeEvent) []runtimeEventDTO {
	out := make([]runtimeEventDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toRuntimeEventDTO(r))
	}
	return out
}

// parseLimit reads an optional limit: empty means the default (200); anything
// else must be a positive integer no larger than events.MaxQueryLimit.
func parseLimit(s string) (int, bool) {
	if s == "" {
		return 200, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > events.MaxQueryLimit {
		return 0, false
	}
	return n, true
}

// Fleet implements workloads.FleetSource from this instance's in-memory agent
// state. It is only correct when this is the sole backend instance, which is
// the SQLite deployment; with several instances main uses the shared snapshot
// table instead (workloads.DBFleet).
func (h *AgentHandler) Fleet(_ context.Context) (workloads.Fleet, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	fleet := workloads.Fleet{AsOf: time.Now(), Hosts: make([]workloads.Host, 0, len(h.agents))}
	for _, a := range h.agents {
		// Containers, pods and host info are replaced wholesale on report, so
		// sharing the slices outside the lock is safe (see cloneForSnapshotLocked).
		runtime := a.RuntimeType
		if runtime == "" && a.HostInfo != nil {
			runtime = a.HostInfo.RuntimeType
		}
		fleet.Hosts = append(fleet.Hosts, workloads.Host{
			ID:          a.ID,
			Name:        a.Name,
			RuntimeType: runtime,
			LastReport:  a.LastReport,
			HostInfo:    a.HostInfo,
			Containers:  a.Containers,
			Pods:        a.Pods,
			Services:    a.Services,
			SwarmNodes:  a.SwarmNodes,
		})
	}
	return fleet, nil
}
