package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"conman-backend/internal/logfanout"
	"conman-backend/internal/models"
	"conman-backend/internal/service"
	"conman-backend/internal/workloads"

	"github.com/docker/docker/api/types/container"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// AgentLookup finds an agent's dial details by id.
type AgentLookup func(id string) (logfanout.AgentInfo, bool)

// LookupLogAgent resolves an agent from memory first (the instance that holds
// its connection) and then from the shared agents table, so a hub on any
// PostgreSQL instance can reach it.
func (h *AgentHandler) LookupLogAgent(id string) (logfanout.AgentInfo, bool) {
	h.mu.RLock()
	a, ok := h.agents[id]
	if ok {
		info := logfanout.AgentInfo{ID: a.ID, Name: a.Name, Mode: a.Mode, ScrapeURL: a.ScrapeURL}
		h.mu.RUnlock()
		return info, true
	}
	h.mu.RUnlock()
	if h.DB == nil {
		return logfanout.AgentInfo{}, false
	}
	var row models.Agent
	if err := h.DB.Where("agent_id = ?", id).First(&row).Error; err != nil {
		return logfanout.AgentInfo{}, false
	}
	return logfanout.AgentInfo{ID: row.AgentID, Name: row.Name, Mode: row.Mode, ScrapeURL: row.ScrapeURL}, true
}

// DialLogStream is the logfanout dialer: an agent WebSocket with the agent
// token, bounded by the hub's context.
func (h *AgentHandler) DialLogStream(ctx context.Context, scrapeURL, path string, query url.Values) (*websocket.Conn, error) {
	conn, _, err := h.dialAgentWebSocketCtx(ctx, scrapeURL, path, query)
	return conn, err
}

// DockerLocalLogs is the logfanout local adapter over the backend's Docker
// client, the same source ContainerHandler.StreamLogs reads.
func DockerLocalLogs(ctx context.Context, id string, o logfanout.LocalLogOptions) (io.ReadCloser, error) {
	cli := service.GetDockerClient()
	return cli.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     o.Follow,
		Tail:       o.Tail,
		Timestamps: true,
		Since:      o.Since,
	})
}

// logResolver answers "which containers does this filter match" from the
// workloads read model, so the membership is the one the Namespaces view shows.
type logResolver struct {
	model  *workloads.ReadModel
	agents AgentLookup
}

// NewLogResolver returns the logfanout.Resolver used by the hub manager.
func NewLogResolver(model *workloads.ReadModel, agents AgentLookup) logfanout.Resolver {
	return logResolver{model: model, agents: agents}
}

func (r logResolver) Resolve(ctx context.Context, spec logfanout.Spec) (logfanout.Resolution, error) {
	view, err := r.model.View(ctx)
	if err != nil {
		return logfanout.Resolution{}, err
	}
	var scope *workloads.ScopeDetail
	for i := range view.Scopes {
		if view.Scopes[i].Scope.Key == spec.Key {
			scope = &view.Scopes[i]
			break
		}
	}
	if scope == nil {
		return logfanout.Resolution{}, logfanout.ErrScopeNotFound
	}

	hostSet := make(map[string]bool, len(spec.Hosts))
	for _, h := range spec.Hosts {
		hostSet[h] = true
	}
	seen := make(map[string]bool)
	res := logfanout.Resolution{Agents: make(map[string]logfanout.AgentInfo)}

	collect := func(cs []workloads.ContainerView, workload, pod string) {
		for _, cv := range cs {
			if spec.Container != "" && cv.Name != spec.Container {
				continue
			}
			if len(hostSet) > 0 && !hostSet[cv.HostID] {
				continue
			}
			k := cv.HostID + "\x00" + cv.ID
			if seen[k] {
				continue
			}
			seen[k] = true
			res.Members = append(res.Members, logfanout.Member{
				ID: cv.ID, Name: cv.Name, Pod: pod, Workload: workload,
				Namespace: cv.RuntimeNamespace, HostID: cv.HostID, HostName: cv.HostName,
			})
			if _, ok := res.Agents[cv.HostID]; !ok {
				info, found := r.agents(cv.HostID)
				if !found {
					info = logfanout.AgentInfo{ID: cv.HostID, Name: cv.HostName}
				}
				res.Agents[cv.HostID] = info
			}
		}
	}
	for _, wl := range scope.Workloads {
		if spec.Workload != "" && wl.Name != spec.Workload {
			continue
		}
		if spec.Pod == "" {
			collect(wl.Containers, wl.Name, "")
		}
		for _, pod := range wl.Pods {
			if spec.Pod != "" && pod.Name != spec.Pod {
				continue
			}
			collect(pod.Containers, wl.Name, pod.Name)
		}
	}
	return res, nil
}

// RegisterLogRoutes mounts the consolidated log stream. It is separate from the
// workloads group because it needs its own feature and permission.
func (h *ScopesHandler) registerLogRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, requireFeature func(string) func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(requireFeature("log_aggregation"))
		r.Use(requirePermission("containers", "read"))
		r.Get("/scopes/logs", h.StreamScopeLogs)
	})
}

// SetLogFanout enables the consolidated log stream on this handler.
func (h *ScopesHandler) SetLogFanout(m *logfanout.Manager) { h.Logs = m }

// parseLogSpec reads the query of GET /scopes/logs. Every error is a 400.
func parseLogSpec(q url.Values) (logfanout.Spec, error) {
	spec := logfanout.Spec{
		Key:       q.Get("key"),
		Workload:  q.Get("workload"),
		Pod:       q.Get("pod"),
		Container: q.Get("container"),
		Grep:      q.Get("grep"),
	}
	if raw := q.Get("hosts"); raw != "" {
		spec.Hosts = strings.Split(raw, ",")
	}
	if raw := q.Get("streams"); raw != "" {
		spec.Streams = strings.Split(raw, ",")
	}
	if raw := q.Get("tail"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > logfanout.MaxTail {
			return spec, errors.New("tail must be between 1 and 5000")
		}
		spec.Tail = n
	}
	if raw := q.Get("since"); raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			spec.Since = t
		} else if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
			spec.Since = time.Unix(secs, 0)
		} else {
			return spec, errors.New("since must be RFC3339 or unix seconds")
		}
	}
	return logfanout.NormalizeSpec(spec)
}

var logStreamUpgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true },
}

// StreamScopeLogs handles WS /scopes/logs?key=&workload=&pod=&container=&hosts=&tail=&since=&grep=&streams=.
// Frames: sources, lines, dropped, status, skew, error. Validation failures
// answer 400 before the upgrade; hub-level failures arrive as an error frame.
func (h *ScopesHandler) StreamScopeLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("key") == "" {
		ErrorJSON(w, http.StatusBadRequest, "key is required")
		return
	}
	spec, err := parseLogSpec(q)
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.Logs == nil {
		ErrorJSON(w, http.StatusServiceUnavailable, "consolidated logs are not available on this instance")
		return
	}
	sd, err := h.findScope(r, spec.Key)
	if err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to build scopes")
		return
	}
	if sd == nil {
		ErrorJSON(w, http.StatusNotFound, "Scope not found")
		return
	}

	conn, err := logStreamUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	wsConfigure(conn, wsReadLimitExecInput)

	sub, err := h.Logs.Subscribe(r.Context(), spec)
	if err != nil {
		wsError(conn, err.Error())
		return
	}
	defer sub.Close()

	stopPing := wsPingCloser(conn, 25*time.Second)
	defer stopPing()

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
		case f, ok := <-sub.C:
			if !ok {
				if sub.Dropped() {
					wsError(conn, "this log view fell behind and was disconnected; reconnect to resume")
				}
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, f.Data); err != nil {
				return
			}
		}
	}
}
