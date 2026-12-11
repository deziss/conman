package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/docker/docker/errdefs"
	"github.com/gorilla/websocket"
)

// maxSwarmReplicas bounds a scale request. Swarm itself allows more; the
// dashboard does not, so one click cannot schedule thousands of tasks.
const maxSwarmReplicas = 1000

// swarmRuntime returns the runtime's Swarm support, or writes 501 with the
// reason and returns false. Only Docker manager nodes support services.
func (a *Agent) swarmRuntime(w http.ResponseWriter, r *http.Request) (conmanruntime.SwarmRuntime, bool) {
	c := a.capability(r.Context(), protocol.CapSwarmServices)
	sr, ok := a.runtime.(conmanruntime.SwarmRuntime)
	if !c.Supported || !ok {
		reason := c.Reason
		if reason == "" {
			reason = "Swarm services are not available on this runtime"
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotImplemented)
		_ = json.NewEncoder(w).Encode(notSupportedBody{
			Error:      conmanruntime.ErrNotSupported.Error(),
			Capability: protocol.CapSwarmServices,
			Reason:     reason,
		})
		return nil, false
	}
	return sr, true
}

// swarmServiceID reads and validates the id (or name) query parameter. Swarm
// IDs and names are restricted to a small character set, so nothing else is
// passed to the daemon.
func swarmServiceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.URL.Query().Get("id")
	if id == "" || len(id) > 128 {
		http.Error(w, "missing or invalid service id", http.StatusBadRequest)
		return "", false
	}
	for i, c := range id {
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !alnum && !(i > 0 && (c == '-' || c == '_' || c == '.')) {
			http.Error(w, "missing or invalid service id", http.StatusBadRequest)
			return "", false
		}
	}
	return id, true
}

// writeSwarmError maps a Swarm runtime failure to a status code. Validation
// failures are 400, lost version races 409, unknown services 404.
func (a *Agent) writeSwarmError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, conmanruntime.ErrNotSupported):
		a.writeRuntimeError(w, r, protocol.CapSwarmServices, err, http.StatusNotImplemented)
	case errors.Is(err, conmanruntime.ErrScaleInvalid), errors.Is(err, conmanruntime.ErrSwarmNotReplicated):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, conmanruntime.ErrSwarmVersionConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errdefs.IsNotFound(err):
		http.Error(w, "service not found", http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleSwarmServices lists the services of this manager's swarm.
func (a *Agent) handleSwarmServices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sr, ok := a.swarmRuntime(w, r)
	if !ok {
		return
	}
	services, err := sr.SwarmServices(r.Context())
	if err != nil {
		a.writeSwarmError(w, r, err)
		return
	}
	if services == nil {
		services = []protocol.SwarmService{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(services)
}

// handleSwarmServiceTasks lists the tasks of one service.
func (a *Agent) handleSwarmServiceTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sr, ok := a.swarmRuntime(w, r)
	if !ok {
		return
	}
	id, ok := swarmServiceID(w, r)
	if !ok {
		return
	}
	tasks, err := sr.SwarmServiceTasks(r.Context(), id)
	if err != nil {
		a.writeSwarmError(w, r, err)
		return
	}
	if tasks == nil {
		tasks = []protocol.SwarmTask{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tasks)
}

// handleSwarmScale sets the replica count of a replicated service. Body:
// {"replicas": N}, 0..1000.
func (a *Agent) handleSwarmScale(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sr, ok := a.swarmRuntime(w, r)
	if !ok {
		return
	}
	id, ok := swarmServiceID(w, r)
	if !ok {
		return
	}
	var req struct {
		Replicas *int `json:"replicas"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if req.Replicas == nil || *req.Replicas < 0 || *req.Replicas > maxSwarmReplicas {
		http.Error(w, fmt.Sprintf("replicas must be between 0 and %d", maxSwarmReplicas), http.StatusBadRequest)
		return
	}
	if err := sr.ScaleSwarmService(r.Context(), id, *req.Replicas); err != nil {
		a.writeSwarmError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "replicas": *req.Replicas})
}

// handleSwarmRestart replaces the tasks of a service by bumping ForceUpdate.
func (a *Agent) handleSwarmRestart(w http.ResponseWriter, r *http.Request) {
	a.handleSwarmAction(w, r, func(ctx context.Context, sr conmanruntime.SwarmRuntime, id string) error {
		return sr.RestartSwarmService(ctx, id)
	})
}

// handleSwarmRollback asks the daemon to roll the service back to its previous spec.
func (a *Agent) handleSwarmRollback(w http.ResponseWriter, r *http.Request) {
	a.handleSwarmAction(w, r, func(ctx context.Context, sr conmanruntime.SwarmRuntime, id string) error {
		return sr.RollbackSwarmService(ctx, id)
	})
}

func (a *Agent) handleSwarmAction(w http.ResponseWriter, r *http.Request, act func(context.Context, conmanruntime.SwarmRuntime, string) error) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sr, ok := a.swarmRuntime(w, r)
	if !ok {
		return
	}
	id, ok := swarmServiceID(w, r)
	if !ok {
		return
	}
	if err := act(r.Context(), sr, id); err != nil {
		a.writeSwarmError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
}

// handleSwarmServiceLogs streams a service's logs over a WebSocket, one line per
// text frame in the same "<rfc3339> <line>" shape as container logs.
func (a *Agent) handleSwarmServiceLogs(w http.ResponseWriter, r *http.Request) {
	sr, ok := a.swarmRuntime(w, r)
	if !ok {
		return
	}
	id, ok := swarmServiceID(w, r)
	if !ok {
		return
	}
	tail := r.URL.Query().Get("tail")
	if tail == "" {
		tail = "100"
	}
	since := r.URL.Query().Get("since")

	ws, err := a.websocketUpgrader().Upgrade(w, r, nil)
	if err != nil {
		log.Printf("Upgrade error: %v", err)
		return
	}
	defer ws.Close()
	ws.SetReadLimit(1 << 20)

	ctx := context.Background()
	stream, err := sr.SwarmServiceLogs(ctx, id, conmanruntime.LogsOptions{
		Follow:     true,
		Tail:       tail,
		Since:      since,
		Timestamps: true,
	})
	if err != nil {
		a.wsRuntimeError(ctx, ws, protocol.CapSwarmServices, "Error getting service logs: ", err)
		return
	}
	defer stream.Close()

	for {
		line, err := stream.Next()
		if err != nil {
			if err != io.EOF && !isExpectedDisconnect(err) {
				log.Printf("Service stream error: %v", err)
			}
			return
		}
		frame := line.TS.Format(time.RFC3339Nano) + " " + line.Msg + "\n"
		if err := ws.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
			return
		}
	}
}
