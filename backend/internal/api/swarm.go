package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

// Swarm routes (feature `swarm`, Pro and Enterprise). Reads need swarm:read,
// writes need swarm:write. Each call goes to one manager node of the cluster:
// the first reachable manager, in host-id order, that answers. The agent makes
// the Docker change; this layer routes, validates the body, and audits.

// maxSwarmReplicasBackend mirrors the agent's bound so a bad body fails here,
// before it reaches any manager.
const maxSwarmReplicasBackend = 1000

// swarmReplyLimit bounds a buffered manager reply. Task lists and action
// results are small; anything larger is a fault.
const swarmReplyLimit = 4 << 20

var (
	errSwarmNoManager    = errors.New("swarm cluster not found")
	errSwarmUnreachable  = errors.New("no reachable manager node for this swarm cluster")
	errSwarmNoAgentToken = errors.New("agent authentication is not configured")
)

// SwarmHandler serves /api/v1/swarm/*. It reads the agent registry of the
// AgentHandler it is given; it owns no state of its own.
type SwarmHandler struct {
	h *AgentHandler
}

// NewSwarmHandler wires the swarm routes to the agent registry.
func NewSwarmHandler(h *AgentHandler) *SwarmHandler { return &SwarmHandler{h: h} }

// RegisterRoutes mounts the swarm routes. The caller passes the same
// requirePermission and requireFeature injectors as the other handlers.
func (s *SwarmHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler, requireFeature func(string) func(http.Handler) http.Handler) {
	r.Route("/swarm", func(r chi.Router) {
		r.Use(requireFeature("swarm"))
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("swarm", "read"))
			r.Get("/clusters", s.ListClusters)
			r.Get("/clusters/{clusterId}/services/{serviceId}/tasks", s.ServiceTasks)
			r.Get("/clusters/{clusterId}/services/{serviceId}/logs", s.StreamServiceLogs)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("swarm", "write"))
			r.Post("/clusters/{clusterId}/services/{serviceId}/scale", s.ScaleService)
			r.Post("/clusters/{clusterId}/services/{serviceId}/restart", s.RestartService)
			r.Post("/clusters/{clusterId}/services/{serviceId}/rollback", s.RollbackService)
		})
	})
}

// swarmManager is one manager node as the router sees it.
type swarmManager struct {
	HostID    string
	HostName  string
	ScrapeURL string
	Reachable bool
	LastSeen  time.Time
}

// swarmClusterView is one cluster: its managers and the services from the
// freshest manager report.
type swarmClusterView struct {
	ID       string
	Managers []swarmManager
	Services []protocol.SwarmService
	Newest   time.Time
}

// isSwarmManagerLocked reports whether an agent is a manager of a known cluster.
func isSwarmManagerLocked(a *AgentState) bool {
	return a.HostInfo != nil && a.HostInfo.Swarm != nil && a.HostInfo.Swarm.IsManager && a.HostInfo.Swarm.ClusterID != ""
}

// swarmClustersSnapshot groups the managers of the in-memory registry by the
// exact cluster id they report. Reachable means a scrape URL and a report
// inside the freshness window.
func (s *SwarmHandler) swarmClustersSnapshot(now time.Time) map[string]*swarmClusterView {
	s.h.mu.RLock()
	defer s.h.mu.RUnlock()
	out := make(map[string]*swarmClusterView)
	for _, a := range s.h.agents {
		if !isSwarmManagerLocked(a) {
			continue
		}
		cid := a.HostInfo.Swarm.ClusterID
		cv := out[cid]
		if cv == nil {
			cv = &swarmClusterView{ID: cid}
			out[cid] = cv
		}
		reachable := a.ScrapeURL != "" && !a.LastReport.IsZero() && now.Sub(a.LastReport) <= workloads.FreshWindow
		cv.Managers = append(cv.Managers, swarmManager{
			HostID: a.ID, HostName: a.Name, ScrapeURL: a.ScrapeURL, Reachable: reachable, LastSeen: a.LastReport,
		})
		if a.LastReport.After(cv.Newest) || cv.Services == nil {
			cv.Newest = a.LastReport
			cv.Services = a.Services
		}
	}
	for _, cv := range out {
		sort.Slice(cv.Managers, func(i, j int) bool { return cv.Managers[i].HostID < cv.Managers[j].HostID })
	}
	return out
}

// swarmServiceDTO is a service with the scope key the dashboard uses to find it.
type swarmServiceDTO struct {
	protocol.SwarmService
	ScopeKey string `json:"scope_key"`
}

// ListClusters handles GET /api/v1/swarm/clusters.
func (s *SwarmHandler) ListClusters(w http.ResponseWriter, r *http.Request) {
	snap := s.swarmClustersSnapshot(time.Now())
	ids := make([]string, 0, len(snap))
	for id := range snap {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	type managerDTO struct {
		HostID    string `json:"host_id"`
		HostName  string `json:"host_name"`
		Reachable bool   `json:"reachable"`
	}
	type clusterDTO struct {
		ClusterID string            `json:"cluster_id"`
		Managers  []managerDTO      `json:"managers"`
		Services  []swarmServiceDTO `json:"services"`
	}
	clusters := make([]clusterDTO, 0, len(ids))
	for _, id := range ids {
		cv := snap[id]
		c := clusterDTO{ClusterID: id, Managers: []managerDTO{}, Services: []swarmServiceDTO{}}
		for _, m := range cv.Managers {
			c.Managers = append(c.Managers, managerDTO{HostID: m.HostID, HostName: m.HostName, Reachable: m.Reachable})
		}
		for _, svc := range cv.Services {
			c.Services = append(c.Services, swarmServiceDTO{
				SwarmService: svc,
				ScopeKey:     workloads.SwarmScopeKey(id, svc.Stack),
			})
		}
		sort.Slice(c.Services, func(i, j int) bool {
			if c.Services[i].Stack != c.Services[j].Stack {
				return c.Services[i].Stack < c.Services[j].Stack
			}
			return c.Services[i].Name < c.Services[j].Name
		})
		clusters = append(clusters, c)
	}
	WriteJSON(w, http.StatusOK, map[string]any{"clusters": clusters})
}

// reachableManagers returns the cluster's reachable managers in host-id order.
// It reports errSwarmNoManager when the cluster is unknown, and
// errSwarmUnreachable when it is known but no manager is reachable right now.
func (s *SwarmHandler) reachableManagers(clusterID string, now time.Time) ([]swarmManager, error) {
	cv := s.swarmClustersSnapshot(now)[clusterID]
	if cv == nil {
		return nil, errSwarmNoManager
	}
	var out []swarmManager
	for _, m := range cv.Managers {
		if m.Reachable {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, errSwarmUnreachable
	}
	return out, nil
}

// agentRequest issues one request to an agent with the agent token, through the
// same SSRF-checked client the other proxies use. The error is a transport
// failure only; an agent's own 4xx/5xx is a reply, not an error here.
func (s *SwarmHandler) agentRequest(ctx context.Context, scrapeURL, method, targetPath string, body []byte) (*http.Response, error) {
	token, allowlist, allowInsecureHTTP := currentAgentSecurityConfig()
	if !config.IsStrongAgentToken(token) {
		return nil, errSwarmNoAgentToken
	}
	target, err := buildAgentTargetURL(scrapeURL, targetPath, nil, allowlist, allowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Agent-Token", token)
	client := s.h.proxyHTTPClient
	if client == nil {
		client = newAgentProxyClient(target, allowlist, allowInsecureHTTP, false)
	}
	return client.Do(req)
}

// managerReply is a buffered reply from a manager, passed through to the client.
type managerReply struct {
	Status      int
	ContentType string
	Body        []byte
	HostID      string
}

// callManager sends the request to the first reachable manager that answers.
// A transport failure moves on to the next manager; any HTTP reply is final.
func (s *SwarmHandler) callManager(ctx context.Context, clusterID, method, targetPath string, body []byte) (managerReply, error) {
	managers, err := s.reachableManagers(clusterID, time.Now())
	if err != nil {
		return managerReply{}, err
	}
	var lastErr error
	for _, m := range managers {
		resp, err := s.agentRequest(ctx, m.ScrapeURL, method, targetPath, body)
		if err != nil {
			if errors.Is(err, errSwarmNoAgentToken) {
				return managerReply{}, err
			}
			log.Printf("swarm: manager %s unreachable: %v", m.HostID, err)
			lastErr = err
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, swarmReplyLimit))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		reply := managerReply{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"), Body: data, HostID: m.HostID}
		if method != http.MethodGet && isSuccessStatus(reply.Status) {
			// Same contract as proxyMutation: the dashboard sees the change
			// before the client gets the response. Refresh failures only log.
			rctx, cancel := context.WithTimeout(context.Background(), agentRefreshTimeout)
			if err := s.h.refreshAgent(rctx, m.HostID); err != nil {
				log.Printf("Agent refresh after swarm mutation failed for agent %s: %v", m.HostID, err)
			}
			cancel()
		}
		return reply, nil
	}
	if lastErr == nil {
		lastErr = errSwarmUnreachable
	}
	return managerReply{}, lastErr
}

// writeManagerError maps a routing failure to a JSON error.
func writeManagerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSwarmNoManager):
		ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errSwarmUnreachable), errors.Is(err, errSwarmNoAgentToken):
		ErrorJSON(w, http.StatusServiceUnavailable, err.Error())
	default:
		ErrorJSON(w, http.StatusBadGateway, "failed to contact any reachable manager node")
	}
}

// writeManagerReply passes the manager's status and body through unchanged.
// Errors keep whatever shape the agent sent (JSON or plain text).
func writeManagerReply(w http.ResponseWriter, reply managerReply) {
	if reply.ContentType != "" {
		w.Header().Set("Content-Type", reply.ContentType)
	}
	w.WriteHeader(reply.Status)
	_, _ = w.Write(reply.Body)
}

// ServiceTasks handles GET .../services/{serviceId}/tasks. The agent answers a
// bare array; the contract wraps it as {"tasks": [...]}.
func (s *SwarmHandler) ServiceTasks(w http.ResponseWriter, r *http.Request) {
	clusterID := chi.URLParam(r, "clusterId")
	serviceID := chi.URLParam(r, "serviceId")
	reply, err := s.callManager(r.Context(), clusterID, http.MethodGet, agentPath("/api/swarm/services/tasks", serviceID), nil)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	if reply.Status != http.StatusOK {
		writeManagerReply(w, reply)
		return
	}
	var tasks []protocol.SwarmTask
	if err := json.Unmarshal(reply.Body, &tasks); err != nil {
		ErrorJSON(w, http.StatusBadGateway, "manager returned an unreadable task list")
		return
	}
	if tasks == nil {
		tasks = []protocol.SwarmTask{}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// agentPath builds an agent path with the service id as a query parameter.
func agentPath(base, serviceID string) string {
	return base + "?id=" + url.QueryEscape(serviceID)
}

// ScaleService handles POST .../services/{serviceId}/scale with {"replicas": N}.
func (s *SwarmHandler) ScaleService(w http.ResponseWriter, r *http.Request) {
	clusterID := chi.URLParam(r, "clusterId")
	serviceID := chi.URLParam(r, "serviceId")
	var req struct {
		Replicas *int `json:"replicas"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Replicas == nil || *req.Replicas < 0 || *req.Replicas > maxSwarmReplicasBackend {
		ErrorJSON(w, http.StatusBadRequest, fmt.Sprintf("replicas must be between 0 and %d", maxSwarmReplicasBackend))
		return
	}
	body, _ := json.Marshal(map[string]int{"replicas": *req.Replicas})
	reply, err := s.callManager(r.Context(), clusterID, http.MethodPost, agentPath("/api/swarm/services/scale", serviceID), body)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	s.audit(r, reply, clusterID, serviceID, "scale", fmt.Sprintf("scaled to %d replicas", *req.Replicas))
	writeManagerReply(w, reply)
}

// RestartService handles POST .../services/{serviceId}/restart.
func (s *SwarmHandler) RestartService(w http.ResponseWriter, r *http.Request) {
	s.serviceAction(w, r, "restart", "/api/swarm/services/restart", "restarted")
}

// RollbackService handles POST .../services/{serviceId}/rollback.
func (s *SwarmHandler) RollbackService(w http.ResponseWriter, r *http.Request) {
	s.serviceAction(w, r, "rollback", "/api/swarm/services/rollback", "rolled back")
}

func (s *SwarmHandler) serviceAction(w http.ResponseWriter, r *http.Request, action, base, past string) {
	clusterID := chi.URLParam(r, "clusterId")
	serviceID := chi.URLParam(r, "serviceId")
	reply, err := s.callManager(r.Context(), clusterID, http.MethodPost, agentPath(base, serviceID), nil)
	if err != nil {
		writeManagerError(w, err)
		return
	}
	s.audit(r, reply, clusterID, serviceID, action, past)
	writeManagerReply(w, reply)
}

// audit records a successful change. Failed attempts are not recorded as
// changes; the client sees the manager's error instead.
func (s *SwarmHandler) audit(r *http.Request, reply managerReply, clusterID, serviceID, action, detail string) {
	if reply.Status < 200 || reply.Status > 299 || s.h.Activity == nil {
		return
	}
	user := getUserEmail(r)
	s.h.Activity.RecordUserAction(user, reply.HostID, serviceID, "", "swarm."+action)
	go s.h.Activity.RecordActivity(reply.HostID, "", "swarm_service", action, "info", serviceID, clusterID,
		"user:"+user, "user", fmt.Sprintf("User %s %s swarm service %s", user, detail, serviceID), "", "", nil, time.Now())
}

// StreamServiceLogs handles the logs WebSocket. The first reachable manager that
// accepts the dial is used; its text frames are relayed to the client unchanged.
func (s *SwarmHandler) StreamServiceLogs(w http.ResponseWriter, r *http.Request) {
	clusterID := chi.URLParam(r, "clusterId")
	serviceID := chi.URLParam(r, "serviceId")

	managers, err := s.reachableManagers(clusterID, time.Now())
	if err != nil {
		writeManagerError(w, err)
		return
	}

	query := url.Values{}
	query.Set("id", serviceID)
	query.Set("tail", "100")
	if t := r.URL.Query().Get("tail"); t != "" {
		if _, err := strconv.Atoi(t); err != nil {
			ErrorJSON(w, http.StatusBadRequest, "tail must be an integer")
			return
		}
		query.Set("tail", t)
	}
	if since := r.URL.Query().Get("since"); since != "" {
		query.Set("since", since)
	}

	var agentConn *websocket.Conn
	for _, m := range managers {
		conn, _, err := s.h.dialAgentWebSocket(r, m.ScrapeURL, "/api/swarm/services/logs", query)
		if err == nil {
			agentConn = conn
			break
		}
		log.Printf("swarm logs: manager %s dial failed: %v", m.HostID, err)
	}
	if agentConn == nil {
		ErrorJSON(w, http.StatusBadGateway, "failed to connect to a manager node")
		return
	}
	defer agentConn.Close()

	clientConn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("swarm logs: client upgrade failed: %v", err)
		return
	}
	defer clientConn.Close()
	wsConfigure(clientConn, wsReadLimitRelay)
	defer wsPingCloser(clientConn, 30*time.Second)()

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
			if _, _, err := clientConn.ReadMessage(); err != nil {
				errCh <- err
				return
			}
		}
	}()
	<-errCh
}

// swarmDeltaEvents turns a change in a service's running count into runtime
// events with source "swarm". The manager reports whole-service counts, not
// per-task states, so the actions are derived from consecutive reports:
//
//	task_running   running count rose
//	task_shutdown  running count fell and desired fell (an intentional scale-down)
//	task_failed    running count fell while desired stayed (a replica died)
//
// Several managers report the same services, so only the elected reporter of
// the cluster writes them: the fresh manager with the smallest host id. The
// caller holds h.mu.
func (h *AgentHandler) swarmDeltaEvents(agent *AgentState, next []protocol.SwarmService, agentID string, now time.Time) []models.RuntimeEvent {
	if !isSwarmManagerLocked(agent) || len(next) == 0 {
		return nil
	}
	cluster := agent.HostInfo.Swarm.ClusterID
	if !h.isSwarmEventReporterLocked(agentID, cluster, now) {
		return nil
	}
	prev := make(map[string]protocol.SwarmService, len(agent.Services))
	for _, s := range agent.Services {
		prev[s.ID] = s
	}
	var out []models.RuntimeEvent
	for _, n := range next {
		p, seen := prev[n.ID]
		if !seen || p.Running == n.Running {
			continue
		}
		var action string
		switch {
		case n.Running > p.Running:
			action = "task_running"
		case n.Desired < p.Desired:
			action = "task_shutdown"
		default:
			action = "task_failed"
		}
		out = append(out, models.RuntimeEvent{
			AgentID:       agentID,
			HostName:      agent.Name,
			TS:            now.UTC(),
			ScopeKey:      workloads.SwarmScopeKey(cluster, n.Stack),
			Workload:      n.Name,
			ContainerName: n.Name,
			RuntimeNS:     n.Stack,
			Action:        action,
			Reason:        fmt.Sprintf("running %d->%d desired %d", p.Running, n.Running, n.Desired),
			Source:        "swarm",
		})
	}
	return out
}

// swarmIdxTTL bounds how stale the node-to-cluster index used for event tagging
// may be. Cluster membership changes slowly, and an event is tagged once at
// ingest, so a few seconds of lag is harmless and spares a rebuild per event.
const swarmIdxTTL = 5 * time.Second

// swarmNodeClustersLocked returns the Swarm node-to-cluster index for tagging
// events, built from the in-memory registry by the same function the read model
// uses, so both agree on which scope a worker's container belongs to. The caller
// holds h.mu (either mode). On a multi-instance deployment this is the view of
// the agents this instance holds, the same view its container lookup uses.
func (h *AgentHandler) swarmNodeClustersLocked(now time.Time) map[string]string {
	h.swarmIdxMu.Lock()
	defer h.swarmIdxMu.Unlock()
	if h.swarmIdx != nil && !now.Before(h.swarmIdxAt) && now.Sub(h.swarmIdxAt) < swarmIdxTTL {
		return h.swarmIdx
	}
	hosts := make([]workloads.Host, 0, len(h.agents))
	for _, a := range h.agents {
		if a.HostInfo == nil || a.HostInfo.Swarm == nil {
			continue
		}
		hosts = append(hosts, workloads.Host{ID: a.ID, LastReport: a.LastReport, HostInfo: a.HostInfo, SwarmNodes: a.SwarmNodes})
	}
	h.swarmIdx = workloads.SwarmNodeClusters(hosts)
	h.swarmIdxAt = now
	return h.swarmIdx
}

// invalidateSwarmNodeClusters drops the cached index so the next event is tagged
// from current membership. applyReport calls it when a report changes who is in
// a swarm; the TTL covers everything else (agent registration, removal, restore).
func (h *AgentHandler) invalidateSwarmNodeClusters() {
	h.swarmIdxMu.Lock()
	h.swarmIdx = nil
	h.swarmIdxMu.Unlock()
}

// swarmMembershipChanged reports whether a report changed what the node-to-
// cluster index is built from: the host's own swarm identity or its node list.
func swarmMembershipChanged(prev, next *protocol.HostInfo, prevNodes, nextNodes []protocol.SwarmNode) bool {
	var a, b protocol.SwarmInfo
	if prev != nil && prev.Swarm != nil {
		a = *prev.Swarm
	}
	if next != nil && next.Swarm != nil {
		b = *next.Swarm
	}
	return a != b || !slices.Equal(prevNodes, nextNodes)
}

// isSwarmEventReporterLocked elects one manager per cluster to write service
// events: the fresh manager with the smallest agent id. The caller holds h.mu.
func (h *AgentHandler) isSwarmEventReporterLocked(agentID, cluster string, now time.Time) bool {
	lowest := agentID
	for id, a := range h.agents {
		if id == agentID || !isSwarmManagerLocked(a) || a.HostInfo.Swarm.ClusterID != cluster {
			continue
		}
		if a.LastReport.IsZero() || now.Sub(a.LastReport) > workloads.FreshWindow {
			continue
		}
		if id < lowest {
			lowest = id
		}
	}
	return lowest == agentID
}
