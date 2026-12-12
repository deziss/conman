package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
)

// fakeSwarmDaemon serves the handful of Docker API endpoints the swarm provider
// calls. Updates are recorded; the first conflicts updates fail with the
// daemon's out-of-sequence error to exercise the retry loop.
type fakeSwarmDaemon struct {
	mu        sync.Mutex
	info      map[string]any
	service   swarm.Service
	conflicts int // remaining updates to reject as out of sequence
	updates   []fakeUpdate
	tasks     []swarm.Task
	nodes     []swarm.Node
}

type fakeUpdate struct {
	version  string
	rollback string
	spec     swarm.ServiceSpec
}

func (f *fakeSwarmDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// Paths carry the negotiated API version prefix; strip it.
	p := r.URL.Path
	if strings.HasPrefix(p, "/v") {
		if i := strings.Index(p[1:], "/"); i > 0 {
			p = p[1+i:]
		}
	}
	switch {
	case r.Method == http.MethodGet && p == "/info":
		_ = json.NewEncoder(w).Encode(f.info)
	case r.Method == http.MethodGet && p == "/services":
		_ = json.NewEncoder(w).Encode([]swarm.Service{f.service})
	case r.Method == http.MethodGet && p == "/services/"+f.service.ID:
		_ = json.NewEncoder(w).Encode(f.service)
	case r.Method == http.MethodPost && p == "/services/"+f.service.ID+"/update":
		body, _ := io.ReadAll(r.Body)
		var spec swarm.ServiceSpec
		_ = json.Unmarshal(body, &spec)
		f.updates = append(f.updates, fakeUpdate{version: r.URL.Query().Get("version"), rollback: r.URL.Query().Get("rollback"), spec: spec})
		if f.conflicts > 0 {
			f.conflicts--
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"rpc error: code = Unknown desc = update out of sequence"}`))
			return
		}
		// A successful update bumps the version the way the daemon does.
		idx, _ := strconv.ParseUint(r.URL.Query().Get("version"), 10, 64)
		f.service.Version.Index = idx + 1
		f.service.Spec = spec
		_ = json.NewEncoder(w).Encode(swarm.ServiceUpdateResponse{})
	case r.Method == http.MethodGet && p == "/tasks":
		_ = json.NewEncoder(w).Encode(f.tasks)
	case r.Method == http.MethodGet && p == "/nodes":
		_ = json.NewEncoder(w).Encode(f.nodes)
	default:
		http.NotFound(w, r)
	}
}

func newFakeSwarm(t *testing.T, f *fakeSwarmDaemon) *DockerProvider {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cli, err := client.NewClientWithOpts(
		client.WithHost(strings.Replace(srv.URL, "http://", "tcp://", 1)),
		client.WithVersion("1.45"),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return &DockerProvider{cli: cli}
}

func managerInfo() map[string]any {
	return map[string]any{
		"Swarm": map[string]any{
			"LocalNodeState":   "active",
			"ControlAvailable": true,
			"NodeID":           "node-m1",
			"Cluster":          map[string]any{"ID": "cluster-abc"},
		},
	}
}

func replicatedService(id, name string, replicas uint64) swarm.Service {
	r := replicas
	return swarm.Service{
		ID:   id,
		Meta: swarm.Meta{Version: swarm.Version{Index: 7}},
		Spec: swarm.ServiceSpec{
			Annotations: swarm.Annotations{
				Name:   name,
				Labels: map[string]string{"com.docker.stack.namespace": "shop"},
			},
			Mode: swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &r}},
			TaskTemplate: swarm.TaskSpec{
				ContainerSpec: &swarm.ContainerSpec{Image: "nginx:1.27"},
			},
		},
	}
}

func TestMapSwarmServiceReplicated(t *testing.T) {
	svc := replicatedService("svc1", "shop_web", 3)
	svc.ServiceStatus = &swarm.ServiceStatus{RunningTasks: 2, DesiredTasks: 3}
	svc.UpdateStatus = &swarm.UpdateStatus{State: swarm.UpdateStateUpdating, Message: "rolling"}
	svc.CreatedAt = mustTime(t, "2026-12-01T10:00:00Z")
	svc.UpdatedAt = mustTime(t, "2026-12-02T11:30:00Z")

	got := mapSwarmService(svc)
	want := protocol.SwarmService{
		ID: "svc1", Name: "shop_web", Stack: "shop", Mode: "replicated",
		Desired: 3, Running: 2, Image: "nginx:1.27",
		UpdateState: "updating", UpdateMessage: "rolling",
		CreatedAt: "2026-12-01T10:00:00Z", UpdatedAt: "2026-12-02T11:30:00Z",
		Labels: map[string]string{"com.docker.stack.namespace": "shop"},
	}
	if got.ID != want.ID || got.Name != want.Name || got.Stack != want.Stack || got.Mode != want.Mode ||
		got.Desired != want.Desired || got.Running != want.Running || got.Image != want.Image ||
		got.UpdateState != want.UpdateState || got.UpdateMessage != want.UpdateMessage ||
		got.CreatedAt != want.CreatedAt || got.UpdatedAt != want.UpdatedAt {
		t.Fatalf("mapped = %+v\nwant    %+v", got, want)
	}
}

func TestMapSwarmServiceModes(t *testing.T) {
	cases := map[string]swarm.ServiceMode{
		"global":         {Global: &swarm.GlobalService{}},
		"replicated-job": {ReplicatedJob: &swarm.ReplicatedJob{}},
		"global-job":     {GlobalJob: &swarm.GlobalJob{}},
	}
	for want, mode := range cases {
		if got := swarmMode(mode); got != want {
			t.Errorf("swarmMode = %q, want %q", got, want)
		}
	}
	// A global service has no replica count; desired comes from the task counts.
	svc := swarm.Service{ID: "g", Spec: swarm.ServiceSpec{Mode: swarm.ServiceMode{Global: &swarm.GlobalService{}}}}
	svc.ServiceStatus = &swarm.ServiceStatus{RunningTasks: 4, DesiredTasks: 5}
	got := mapSwarmService(svc)
	if got.Mode != "global" || got.Desired != 5 || got.Running != 4 || got.UpdateState != "" {
		t.Fatalf("global mapping = %+v", got)
	}
}

func TestScaleRetriesVersionConflict(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo(), service: replicatedService("svc1", "shop_web", 1), conflicts: 1}
	p := newFakeSwarm(t, f)

	if err := p.ScaleSwarmService(context.Background(), "svc1", 4); err != nil {
		t.Fatalf("scale with one conflict: %v", err)
	}
	if len(f.updates) != 2 {
		t.Fatalf("updates = %d, want 2 (conflict then success)", len(f.updates))
	}
	// The retry re-inspects, so the second attempt carries the bumped version.
	if f.updates[0].version != "7" || f.updates[1].version != "7" {
		t.Fatalf("versions = %q, %q", f.updates[0].version, f.updates[1].version)
	}
	if n := f.updates[1].spec.Mode.Replicated.Replicas; n == nil || *n != 4 {
		t.Fatalf("replicas in final update = %v, want 4", n)
	}
}

func TestScaleGivesUpAfterThreeConflicts(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo(), service: replicatedService("svc1", "shop_web", 1), conflicts: 10}
	p := newFakeSwarm(t, f)

	err := p.ScaleSwarmService(context.Background(), "svc1", 2)
	if !errors.Is(err, ErrSwarmVersionConflict) {
		t.Fatalf("err = %v, want ErrSwarmVersionConflict", err)
	}
	if len(f.updates) != swarmUpdateAttempts {
		t.Fatalf("updates = %d, want %d", len(f.updates), swarmUpdateAttempts)
	}
}

func TestScaleRejectsGlobalService(t *testing.T) {
	svc := swarm.Service{ID: "svc1", Meta: swarm.Meta{Version: swarm.Version{Index: 1}}, Spec: swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: "agent"},
		Mode:        swarm.ServiceMode{Global: &swarm.GlobalService{}},
	}}
	f := &fakeSwarmDaemon{info: managerInfo(), service: svc}
	p := newFakeSwarm(t, f)

	err := p.ScaleSwarmService(context.Background(), "svc1", 3)
	if !errors.Is(err, ErrSwarmNotReplicated) {
		t.Fatalf("err = %v, want ErrSwarmNotReplicated", err)
	}
	if len(f.updates) != 0 {
		t.Fatalf("global service was updated %d times", len(f.updates))
	}
}

func TestScaleRejectsNegativeReplicas(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo(), service: replicatedService("svc1", "shop_web", 1)}
	p := newFakeSwarm(t, f)
	if err := p.ScaleSwarmService(context.Background(), "svc1", -1); !errors.Is(err, ErrScaleInvalid) {
		t.Fatalf("err = %v, want ErrScaleInvalid", err)
	}
	if len(f.updates) != 0 {
		t.Fatalf("negative scale reached the daemon")
	}
}

func TestRestartBumpsForceUpdate(t *testing.T) {
	svc := replicatedService("svc1", "shop_web", 2)
	svc.Spec.TaskTemplate.ForceUpdate = 4
	f := &fakeSwarmDaemon{info: managerInfo(), service: svc}
	p := newFakeSwarm(t, f)

	if err := p.RestartSwarmService(context.Background(), "svc1"); err != nil {
		t.Fatal(err)
	}
	if len(f.updates) != 1 || f.updates[0].spec.TaskTemplate.ForceUpdate != 5 {
		t.Fatalf("updates = %+v, want one update with ForceUpdate 5", f.updates)
	}
}

func TestRollbackSendsPreviousFlag(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo(), service: replicatedService("svc1", "shop_web", 2)}
	p := newFakeSwarm(t, f)

	if err := p.RollbackSwarmService(context.Background(), "svc1"); err != nil {
		t.Fatal(err)
	}
	if len(f.updates) != 1 || f.updates[0].rollback != "previous" {
		t.Fatalf("updates = %+v, want rollback=previous", f.updates)
	}
}

func TestSwarmCapabilityPerRole(t *testing.T) {
	cases := []struct {
		name      string
		swarm     map[string]any
		supported bool
		reason    string
	}{
		{"manager", map[string]any{"LocalNodeState": "active", "ControlAvailable": true, "NodeID": "n", "Cluster": map[string]any{"ID": "c"}}, true, ""},
		{"worker", map[string]any{"LocalNodeState": "active", "ControlAvailable": false, "NodeID": "n"}, false, reasonSwarmWorker},
		{"no swarm", map[string]any{"LocalNodeState": "inactive"}, false, reasonSwarmNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSwarmDaemon{info: map[string]any{"Swarm": tc.swarm}}
			p := newFakeSwarm(t, f)
			caps := p.Capabilities(context.Background())
			c := caps[protocol.CapSwarmServices]
			if c.Supported != tc.supported {
				t.Fatalf("supported = %v, want %v (%+v)", c.Supported, tc.supported, c)
			}
			if c.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", c.Reason, tc.reason)
			}
		})
	}
}

func TestSwarmServicesUnsupportedOnPodmanAndContainerd(t *testing.T) {
	// Podman API mode and containerd build their capability maps without the
	// Docker swarm probe, so the key is always unsupported there.
	caps := dockerAPICapabilities("native", false)
	if caps[protocol.CapSwarmServices].Supported {
		t.Fatal("dockerAPICapabilities must not claim swarm services")
	}
	if caps[protocol.CapSwarmServices].Reason != reasonSwarmRuntime {
		t.Fatalf("reason = %q", caps[protocol.CapSwarmServices].Reason)
	}
}

func TestSwarmTasksMapAndSort(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo(), service: replicatedService("svc1", "shop_web", 2)}
	f.tasks = []swarm.Task{
		{ID: "t2", Slot: 2, NodeID: "n2", DesiredState: swarm.TaskStateRunning,
			Status: swarm.TaskStatus{State: swarm.TaskStateFailed, Err: "exit 1",
				ContainerStatus: &swarm.ContainerStatus{ContainerID: "c2"}}},
		{ID: "t1", Slot: 1, NodeID: "n1", DesiredState: swarm.TaskStateRunning,
			Status: swarm.TaskStatus{State: swarm.TaskStateRunning, Message: "started"}},
	}
	p := newFakeSwarm(t, f)
	tasks, err := p.SwarmServiceTasks(context.Background(), "svc1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || tasks[0].ID != "t1" || tasks[1].ContainerID != "c2" || tasks[1].Error != "exit 1" {
		t.Fatalf("tasks = %+v", tasks)
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func swarmNode(id, hostname string, role swarm.NodeRole, state swarm.NodeState) swarm.Node {
	return swarm.Node{
		ID:          id,
		Spec:        swarm.NodeSpec{Role: role},
		Description: swarm.NodeDescription{Hostname: hostname},
		Status:      swarm.NodeStatus{State: state},
	}
}

func TestSwarmNodesMapAndSort(t *testing.T) {
	f := &fakeSwarmDaemon{info: managerInfo()}
	f.nodes = []swarm.Node{
		swarmNode("node-w2", "worker-b", swarm.NodeRoleWorker, swarm.NodeStateDown),
		swarmNode("node-m1", "manager-a", swarm.NodeRoleManager, swarm.NodeStateReady),
		swarmNode("node-w1", "worker-a", swarm.NodeRoleWorker, swarm.NodeStateReady),
	}
	p := newFakeSwarm(t, f)
	got, err := p.SwarmNodes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []protocol.SwarmNode{
		{ID: "node-m1", Hostname: "manager-a", Role: "manager", State: "ready"},
		{ID: "node-w1", Hostname: "worker-a", Role: "worker", State: "ready"},
		{ID: "node-w2", Hostname: "worker-b", Role: "worker", State: "down"},
	}
	if len(got) != len(want) {
		t.Fatalf("nodes = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("node %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A worker cannot read the cluster ID from its daemon but does know its own
// node ID; the backend relies on exactly that pairing to place it in a cluster.
func TestSwarmInfoWorkerHasNodeIDButNoClusterID(t *testing.T) {
	worker := swarmInfo(swarm.Info{LocalNodeState: swarm.LocalNodeStateActive, NodeID: "node-w1"})
	if worker == nil {
		t.Fatal("worker in a swarm reported no swarm info")
	}
	if worker.NodeID != "node-w1" || worker.ClusterID != "" || worker.IsManager || worker.Role != "worker" {
		t.Fatalf("worker info = %+v", worker)
	}

	manager := swarmInfo(swarm.Info{
		LocalNodeState: swarm.LocalNodeStateActive, ControlAvailable: true, NodeID: "node-m1",
		Cluster: &swarm.ClusterInfo{ID: "cluster-abc"},
	})
	if manager == nil || manager.NodeID != "node-m1" || manager.ClusterID != "cluster-abc" || !manager.IsManager {
		t.Fatalf("manager info = %+v", manager)
	}

	if got := swarmInfo(swarm.Info{LocalNodeState: swarm.LocalNodeStateInactive, NodeID: "stale"}); got != nil {
		t.Fatalf("inactive node reported swarm info: %+v", got)
	}
}
