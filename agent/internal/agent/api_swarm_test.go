package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	conmanruntime "conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"
)

// swarmWorkerRuntime reports swarm.services unsupported with the worker reason,
// as a Docker worker node does.
type swarmWorkerRuntime struct {
	unsupportedRuntime
}

func (swarmWorkerRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{protocol.CapSwarmServices: {
		Supported: false,
		Reason:    "this host is a Swarm worker; services are managed through a manager node",
	}}
}

// swarmManagerRuntime is a manager: it reports the capability and serves a fixed
// service list through the SwarmRuntime interface.
type swarmManagerRuntime struct {
	unsupportedRuntime
	services []protocol.SwarmService
	nodes    []protocol.SwarmNode
	nodesErr error
	scaled   []int
}

func (*swarmManagerRuntime) Capabilities(context.Context) map[string]protocol.Capability {
	return map[string]protocol.Capability{protocol.CapSwarmServices: {Supported: true, Via: "native"}}
}

func (m *swarmManagerRuntime) SwarmServices(context.Context) ([]protocol.SwarmService, error) {
	return m.services, nil
}
func (m *swarmManagerRuntime) SwarmNodes(context.Context) ([]protocol.SwarmNode, error) {
	return m.nodes, m.nodesErr
}
func (m *swarmManagerRuntime) SwarmServiceTasks(context.Context, string) ([]protocol.SwarmTask, error) {
	return nil, nil
}
func (m *swarmManagerRuntime) ScaleSwarmService(_ context.Context, _ string, n int) error {
	m.scaled = append(m.scaled, n)
	return nil
}
func (m *swarmManagerRuntime) RestartSwarmService(context.Context, string) error  { return nil }
func (m *swarmManagerRuntime) RollbackSwarmService(context.Context, string) error { return nil }
func (m *swarmManagerRuntime) SwarmServiceLogs(context.Context, string, conmanruntime.LogsOptions) (conmanruntime.LogStream, error) {
	return nil, conmanruntime.ErrNotSupported
}

func TestSwarmRoutesReturn501OnWorker(t *testing.T) {
	a := newRouteTestAgent(t)
	a.runtime = swarmWorkerRuntime{}

	rec := httptest.NewRecorder()
	a.handleSwarmServices(rec, httptest.NewRequest(http.MethodGet, "/api/swarm/services", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", rec.Code)
	}
	var body notSupportedBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%q)", err, rec.Body.String())
	}
	if body.Capability != protocol.CapSwarmServices || !strings.Contains(body.Reason, "worker") {
		t.Fatalf("body = %+v", body)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/swarm/services/scale?id=svc1", strings.NewReader(`{"replicas":2}`))
	a.handleSwarmScale(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("scale status = %d, want 501", rec.Code)
	}
}

func TestSwarmScaleValidatesBeforeRuntime(t *testing.T) {
	m := &swarmManagerRuntime{}
	a := newRouteTestAgent(t)
	a.runtime = m

	for _, body := range []string{`{"replicas":-1}`, `{"replicas":1001}`, `{}`, `not json`} {
		rec := httptest.NewRecorder()
		a.handleSwarmScale(rec, httptest.NewRequest(http.MethodPost, "/api/swarm/services/scale?id=svc1", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
	}
	if len(m.scaled) != 0 {
		t.Fatalf("invalid requests reached the runtime: %v", m.scaled)
	}

	rec := httptest.NewRecorder()
	a.handleSwarmScale(rec, httptest.NewRequest(http.MethodPost, "/api/swarm/services/scale?id=svc1", strings.NewReader(`{"replicas":3}`)))
	if rec.Code != http.StatusOK || len(m.scaled) != 1 || m.scaled[0] != 3 {
		t.Fatalf("status = %d scaled = %v body=%q", rec.Code, m.scaled, rec.Body.String())
	}
}

func TestSwarmServiceIDRejectsUnsafeValues(t *testing.T) {
	for _, id := range []string{"", "-lead", "a/b", "a b", "a;rm", strings.Repeat("x", 129)} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		q := req.URL.Query()
		q.Set("id", id)
		req.URL.RawQuery = q.Encode()
		if _, ok := swarmServiceID(rec, req); ok {
			t.Errorf("id %q accepted", id)
		}
	}
}

func TestCollectSwarmServicesManagerOnly(t *testing.T) {
	list := []protocol.SwarmService{{ID: "s1", Name: "shop_web", Stack: "shop", Mode: "replicated"}}

	manager := &swarmManagerRuntime{services: list}
	a := &Agent{runtime: manager, hostInfo: &protocol.HostInfo{Swarm: &protocol.SwarmInfo{IsManager: true}}}
	if err := a.collectSwarmServices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.services) != 1 || a.services[0].ID != "s1" {
		t.Fatalf("manager services = %+v", a.services)
	}

	// The same runtime on a worker must not report services, even if it could list them.
	a.hostInfo = &protocol.HostInfo{Swarm: &protocol.SwarmInfo{IsManager: false}}
	if err := a.collectSwarmServices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.services) != 0 {
		t.Fatalf("worker reported services: %+v", a.services)
	}
}

func TestCollectSwarmNodesManagerOnly(t *testing.T) {
	list := []protocol.SwarmNode{
		{ID: "node-m1", Hostname: "manager-a", Role: "manager", State: "ready"},
		{ID: "node-w1", Hostname: "worker-a", Role: "worker", State: "ready"},
	}

	manager := &swarmManagerRuntime{nodes: list}
	a := newRouteTestAgent(t)
	a.runtime = manager
	a.hostInfo = &protocol.HostInfo{Swarm: &protocol.SwarmInfo{IsManager: true}}
	if err := a.collectSwarmNodes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.swarmNodes) != 2 || a.swarmNodes[1].ID != "node-w1" {
		t.Fatalf("manager nodes = %+v", a.swarmNodes)
	}
	report := a.buildReport()
	if len(report.SwarmNodes) != 2 {
		t.Fatalf("report carries %d swarm nodes, want 2", len(report.SwarmNodes))
	}

	// A failed listing (lost quorum) keeps the last list instead of reporting an empty swarm.
	manager.nodesErr = errors.New("rpc error: no quorum")
	if err := a.collectSwarmNodes(context.Background()); err == nil {
		t.Fatal("a failed node listing must be reported")
	}
	if len(a.swarmNodes) != 2 {
		t.Fatalf("failed listing dropped the previous nodes: %+v", a.swarmNodes)
	}
	manager.nodesErr = nil

	// The same runtime on a worker must not report nodes, even if it could list them.
	a.hostInfo = &protocol.HostInfo{Swarm: &protocol.SwarmInfo{NodeID: "node-w1", IsManager: false}}
	if err := a.collectSwarmNodes(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(a.swarmNodes) != 0 || len(a.buildReport().SwarmNodes) != 0 {
		t.Fatalf("worker reported nodes: %+v", a.swarmNodes)
	}
}
