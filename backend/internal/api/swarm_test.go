package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/config"
	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"

	"github.com/go-chi/chi/v5"
)

const swarmTestClusterID = "cl-1"

// swarmFakeAgents answers manager requests by host name. calls records the
// host of every request that reached an agent.
type swarmFakeAgents struct {
	calls    []string
	paths    []string
	bodies   []string
	handlers map[string]func(r *http.Request) (*http.Response, error)
}

func (f *swarmFakeAgents) client() *http.Client {
	return &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		f.calls = append(f.calls, r.URL.Host)
		f.paths = append(f.paths, r.URL.RequestURI())
		body := ""
		if r.Body != nil {
			raw, _ := io.ReadAll(r.Body)
			body = string(raw)
		}
		f.bodies = append(f.bodies, body)
		if h, ok := f.handlers[r.URL.Host]; ok {
			return h(r)
		}
		return nil, io.ErrUnexpectedEOF
	})}
}

func swarmReply(status int, contentType, body string) func(r *http.Request) (*http.Response, error) {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	}
}

func swarmManagerState(id, host string, last time.Time, services ...protocol.SwarmService) *AgentState {
	return &AgentState{
		ID:         id,
		Name:       host,
		ScrapeURL:  "https://" + host + ":5073",
		LastReport: last,
		HostInfo: &protocol.HostInfo{Swarm: &protocol.SwarmInfo{
			NodeID: "node-" + id, ClusterID: swarmTestClusterID, Role: "manager", IsManager: true,
		}},
		Services: services,
	}
}

func swarmService(id, name, stack string, running, desired int) protocol.SwarmService {
	return protocol.SwarmService{ID: id, Name: name, Stack: stack, Mode: "replicated", Running: running, Desired: desired}
}

func withSwarmConfig(t *testing.T) {
	t.Helper()
	old := config.AppConfig
	config.AppConfig = &config.Config{
		AgentToken:           "strong-agent-psk-0123456789abcdef",
		AgentScrapeAllowlist: "m1.example.test,m2.example.test",
	}
	t.Cleanup(func() { config.AppConfig = old })
}

func swarmHandlerFor(agents map[string]*AgentState, client *http.Client) *SwarmHandler {
	return NewSwarmHandler(&AgentHandler{agents: agents, proxyHTTPClient: client})
}

func TestSwarmClustersDedupeTwoManagers(t *testing.T) {
	now := time.Now()
	svc := swarmService("s1", "shop_web", "shop", 2, 2)
	agents := map[string]*AgentState{
		"m1": swarmManagerState("m1", "m1.example.test", now, svc),
		"m2": swarmManagerState("m2", "m2.example.test", now.Add(-10*time.Second), svc),
		// A worker in the same cluster reports containers only and must not count as a manager.
		"w1": {ID: "w1", Name: "worker", HostInfo: &protocol.HostInfo{Swarm: &protocol.SwarmInfo{ClusterID: swarmTestClusterID}}, LastReport: now},
	}
	rec := httptest.NewRecorder()
	swarmHandlerFor(agents, nil).ListClusters(rec, httptest.NewRequest(http.MethodGet, "/swarm/clusters", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Clusters []struct {
			ClusterID string `json:"cluster_id"`
			Managers  []struct {
				HostID    string `json:"host_id"`
				Reachable bool   `json:"reachable"`
			} `json:"managers"`
			Services []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Stack    string `json:"stack"`
				Desired  int    `json:"desired"`
				ScopeKey string `json:"scope_key"`
			} `json:"services"`
		} `json:"clusters"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Clusters) != 1 || got.Clusters[0].ClusterID != swarmTestClusterID {
		t.Fatalf("clusters = %+v, want one cluster %q", got.Clusters, swarmTestClusterID)
	}
	c := got.Clusters[0]
	if len(c.Managers) != 2 || !c.Managers[0].Reachable || !c.Managers[1].Reachable {
		t.Fatalf("managers = %+v, want two reachable", c.Managers)
	}
	if len(c.Services) != 1 || c.Services[0].ScopeKey != "swarm/"+swarmTestClusterID+"/shop" || c.Services[0].Name != "shop_web" {
		t.Fatalf("services = %+v", c.Services)
	}
}

func TestSwarmRoutesToReachableManager(t *testing.T) {
	withSwarmConfig(t)
	now := time.Now()
	agents := map[string]*AgentState{
		// m1 has not reported for ten minutes: present, but not reachable.
		"m1": swarmManagerState("m1", "m1.example.test", now.Add(-10*time.Minute)),
		"m2": swarmManagerState("m2", "m2.example.test", now),
	}
	fake := &swarmFakeAgents{handlers: map[string]func(*http.Request) (*http.Response, error){
		"m2.example.test:5073": swarmReply(http.StatusOK, "application/json", `{"id":"s1","replicas":3}`),
	}}
	s := swarmHandlerFor(agents, fake.client())

	req := httptest.NewRequest(http.MethodPost, "/swarm/clusters/cl-1/services/s1/scale", strings.NewReader(`{"replicas":3}`))
	req = withChiParams(req, map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
	rec := httptest.NewRecorder()
	s.ScaleService(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"s1","replicas":3}` {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}
	// The mutation goes to m2 first; the post-mutation agent refresh that
	// follows a 2xx may also reach m2, but m1 must never be contacted.
	if len(fake.calls) == 0 || fake.calls[0] != "m2.example.test:5073" {
		t.Fatalf("calls = %v, want m2 first", fake.calls)
	}
	for _, c := range fake.calls {
		if c != "m2.example.test:5073" {
			t.Fatalf("calls = %v, unreachable m1 was contacted", fake.calls)
		}
	}
	if fake.paths[0] != "/api/swarm/services/scale?id=s1" || fake.bodies[0] != `{"replicas":3}` {
		t.Fatalf("agent request = %s %s", fake.paths[0], fake.bodies[0])
	}
}

func TestSwarmFailsOverOnTransportError(t *testing.T) {
	withSwarmConfig(t)
	now := time.Now()
	agents := map[string]*AgentState{
		"m1": swarmManagerState("m1", "m1.example.test", now),
		"m2": swarmManagerState("m2", "m2.example.test", now),
	}
	fake := &swarmFakeAgents{handlers: map[string]func(*http.Request) (*http.Response, error){
		// m1 has no handler, so its round trip fails at the transport.
		"m2.example.test:5073": swarmReply(http.StatusOK, "application/json", `[]`),
	}}
	s := swarmHandlerFor(agents, fake.client())

	req := withChiParams(httptest.NewRequest(http.MethodGet, "/swarm/clusters/cl-1/services/s1/tasks", nil),
		map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
	rec := httptest.NewRecorder()
	s.ServiceTasks(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(fake.calls) != 2 {
		t.Fatalf("calls = %v, want m1 then m2", fake.calls)
	}
}

func TestSwarmTasksAreWrapped(t *testing.T) {
	withSwarmConfig(t)
	agents := map[string]*AgentState{"m1": swarmManagerState("m1", "m1.example.test", time.Now())}
	fake := &swarmFakeAgents{handlers: map[string]func(*http.Request) (*http.Response, error){
		"m1.example.test:5073": swarmReply(http.StatusOK, "application/json",
			`[{"id":"t1","slot":1,"node_id":"n1","state":"running","desired_state":"running","container_id":"c1","message":"started","error":"","updated_at":"2026-12-11T10:00:00Z"}]`),
	}}
	s := swarmHandlerFor(agents, fake.client())
	req := withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
	rec := httptest.NewRecorder()
	s.ServiceTasks(rec, req)

	var got struct {
		Tasks []protocol.SwarmTask `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].ID != "t1" || got.Tasks[0].Slot != 1 || got.Tasks[0].ContainerID != "c1" {
		t.Fatalf("tasks = %+v", got.Tasks)
	}
}

func TestSwarmAgentErrorsPassThrough(t *testing.T) {
	withSwarmConfig(t)
	agents := map[string]*AgentState{"m1": swarmManagerState("m1", "m1.example.test", time.Now())}
	cases := []struct {
		name, ct, body string
		status         int
	}{
		{"json conflict", "application/json", `{"error":"service was changed concurrently; retry the request"}`, http.StatusConflict},
		{"plain global reject", "text/plain; charset=utf-8", "service is not in replicated mode\n", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &swarmFakeAgents{handlers: map[string]func(*http.Request) (*http.Response, error){
				"m1.example.test:5073": swarmReply(tc.status, tc.ct, tc.body),
			}}
			s := swarmHandlerFor(agents, fake.client())
			req := withChiParams(httptest.NewRequest(http.MethodPost, "/x", nil), map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
			rec := httptest.NewRecorder()
			s.RestartService(rec, req)
			if rec.Code != tc.status || rec.Body.String() != tc.body {
				t.Fatalf("status = %d body = %q, want %d %q", rec.Code, rec.Body.String(), tc.status, tc.body)
			}
		})
	}
}

func TestSwarmScaleValidatesBeforeRouting(t *testing.T) {
	withSwarmConfig(t)
	agents := map[string]*AgentState{"m1": swarmManagerState("m1", "m1.example.test", time.Now())}
	fake := &swarmFakeAgents{}
	s := swarmHandlerFor(agents, fake.client())
	for _, body := range []string{`{"replicas":-1}`, `{"replicas":1001}`, `{}`, `nope`} {
		req := withChiParams(httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body)), map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
		rec := httptest.NewRecorder()
		s.ScaleService(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("body %q: error is not JSON: %s", body, rec.Body.String())
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("invalid scale reached a manager: %v", fake.calls)
	}
}

func TestSwarmNoReachableManager(t *testing.T) {
	withSwarmConfig(t)
	now := time.Now()
	agents := map[string]*AgentState{"m1": swarmManagerState("m1", "m1.example.test", now.Add(-time.Hour))}
	s := swarmHandlerFor(agents, nil)

	req := withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"clusterId": swarmTestClusterID, "serviceId": "s1"})
	rec := httptest.NewRecorder()
	s.ServiceTasks(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("stale cluster: status = %d body = %q", rec.Code, rec.Body.String())
	}

	req = withChiParams(httptest.NewRequest(http.MethodGet, "/x", nil), map[string]string{"clusterId": "unknown", "serviceId": "s1"})
	rec = httptest.NewRecorder()
	s.ServiceTasks(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown cluster: status = %d", rec.Code)
	}
}

func TestSwarmDeltaEventsElectOneReporter(t *testing.T) {
	now := time.Now()
	before := []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 2, 3)}
	m1 := swarmManagerState("m1", "m1.example.test", now, before...)
	m2 := swarmManagerState("m2", "m2.example.test", now, before...)
	h := &AgentHandler{agents: map[string]*AgentState{"m1": m1, "m2": m2}}

	// m2 is not the lowest fresh manager id, so it writes nothing.
	if got := h.swarmDeltaEvents(m2, []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 3, 3)}, "m2", now); len(got) != 0 {
		t.Fatalf("non-reporter wrote %d events", len(got))
	}

	cases := []struct {
		name       string
		next       protocol.SwarmService
		wantAction string
	}{
		{"replica started", swarmService("s1", "shop_web", "shop", 3, 3), "task_running"},
		{"replica died", swarmService("s1", "shop_web", "shop", 1, 3), "task_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := h.swarmDeltaEvents(m1, []protocol.SwarmService{tc.next}, "m1", now)
			if len(got) != 1 {
				t.Fatalf("events = %d, want 1", len(got))
			}
			ev := got[0]
			if ev.Action != tc.wantAction || ev.Source != "swarm" || ev.ScopeKey != "swarm/"+swarmTestClusterID+"/shop" || ev.Workload != "shop_web" {
				t.Fatalf("event = %+v", ev)
			}
		})
	}

	// A scale-down: running falls and desired falls with it.
	m1.Services = []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 3, 3)}
	got := h.swarmDeltaEvents(m1, []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 2, 2)}, "m1", now)
	if len(got) != 1 || got[0].Action != "task_shutdown" {
		t.Fatalf("scale-down events = %+v", got)
	}

	// An unchanged running count writes nothing.
	m1.Services = []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 2, 2)}
	if got := h.swarmDeltaEvents(m1, []protocol.SwarmService{swarmService("s1", "shop_web", "shop", 2, 2)}, "m1", now); len(got) != 0 {
		t.Fatalf("no change wrote %d events", len(got))
	}
}

func TestSwarmFeatureCodesAndTiers(t *testing.T) {
	has := func(list []string, code string) bool {
		for _, c := range list {
			if c == code {
				return true
			}
		}
		return false
	}
	if !has(models.AllFeatureCodes, "swarm") {
		t.Fatal("swarm missing from AllFeatureCodes")
	}
	if has(models.DefaultFeatures(models.TierCommunity), "swarm") {
		t.Fatal("swarm must not be in the community defaults")
	}
	for _, tier := range []models.LicenseTier{models.TierPro, models.TierEnterprise} {
		if !has(models.DefaultFeatures(tier), "swarm") {
			t.Fatalf("swarm missing from %s defaults", tier)
		}
	}
}

// withChiParams attaches URL parameters the way the router would.
func withChiParams(r *http.Request, params map[string]string) *http.Request {
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}
