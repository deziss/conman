package api

import (
	"context"
	"net/url"
	"testing"
	"time"

	"conman-backend/internal/events"
	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func runtimeEventsHandler(t *testing.T) (*AgentHandler, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Agent{}, &models.AgentSnapshot{}, &models.RuntimeEvent{}); err != nil {
		t.Fatal(err)
	}
	h := NewAgentHandler(db, nil, nil, nil)
	store := events.NewStore(db, "sqlite", events.Options{FlushInterval: 10 * time.Millisecond, BatchSize: 1})
	h.SetRuntimeEvents(store)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go store.Run(ctx)
	return h, db
}

func seedRuntimeAgent(h *AgentHandler) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.agents["h1"] = &AgentState{
		ID: "h1", Name: "node-a", RuntimeType: "containerd",
		HostInfo: &protocol.HostInfo{RuntimeType: "containerd", ClusterName: "prod"},
		Containers: []protocol.Container{
			{ID: "app1", Name: "app", State: "running", RestartCount: 1,
				Labels: map[string]string{"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1", "io.kubernetes.pod.name": "api-7f9c6d8b5-x2k4q"}},
		},
		Pods: []protocol.Pod{{ID: "sb1", UID: "u1", State: "SANDBOX_READY", Labels: map[string]string{"pod-template-hash": "7f9c6d8b5"}}},
	}
}

func waitRows(t *testing.T, db *gorm.DB, want int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var n int64
	for time.Now().Before(deadline) {
		db.Model(&models.RuntimeEvent{}).Count(&n)
		if n >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("rows = %d, want %d", n, want)
}

func TestIngestEventIsTaggedWithScopeAndWorkload(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	seedRuntimeAgent(h)

	ok := h.ingestEvent("h1", protocol.ContainerEvent{
		AgentID: "h1", ContainerID: "app1", ContainerName: "app", Action: "die", Seq: 7,
		Timestamp:  time.Now().UTC(),
		Attributes: map[string]string{"exitCode": "137", "reason": "oom-kill", "com.docker.compose.project": "ignored"},
	})
	if !ok {
		t.Fatal("ingest rejected a valid event")
	}
	waitRows(t, db, 1)

	var row models.RuntimeEvent
	db.First(&row)
	if row.ScopeKey != "k8s/prod/payments" || row.Workload != "api" || row.Pod != "api-7f9c6d8b5-x2k4q" {
		t.Errorf("scope/workload = %q / %q / %q", row.ScopeKey, row.Workload, row.Pod)
	}
	if row.AgentID != "h1" || row.Seq != 7 || row.Action != "die" || row.Source != "runtime" || row.HostName != "node-a" {
		t.Errorf("row = %+v", row)
	}
	if row.ExitCode == nil || *row.ExitCode != 137 || row.Reason != "oom-kill" {
		t.Errorf("exit/reason = %v / %q", row.ExitCode, row.Reason)
	}
	// Only the whitelisted attributes are stored, not every container label.
	if row.AttrsJSON != `{"exitCode":"137"}` {
		t.Errorf("attrs = %s", row.AttrsJSON)
	}
}

func TestIngestEventForGoneContainerUsesEventLabels(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	seedRuntimeAgent(h)

	h.ingestEvent("h1", protocol.ContainerEvent{
		AgentID: "h1", ContainerID: "gone", ContainerName: "web_1", Action: "destroy",
		Timestamp:  time.Now().UTC(),
		Attributes: map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web"},
	})
	waitRows(t, db, 1)
	var row models.RuntimeEvent
	db.First(&row)
	if row.ScopeKey != "compose/h1/shop" || row.Workload != "web" {
		t.Errorf("scope = %q workload = %q, want compose/h1/shop and service web from event attributes", row.ScopeKey, row.Workload)
	}
}

func TestIngestSkipsSandboxesAndContainerlessEvents(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	seedRuntimeAgent(h)

	h.ingestEvent("h1", protocol.ContainerEvent{AgentID: "h1", ContainerID: "pause", Action: "start",
		Attributes: map[string]string{"io.kubernetes.container.name": "POD"}})
	h.ingestEvent("h1", protocol.ContainerEvent{AgentID: "h1", Action: "daemon-reload"})
	h.ingestEvent("h1", protocol.ContainerEvent{AgentID: "h1", ContainerID: "app1", Action: "start", Timestamp: time.Now().UTC()})

	waitRows(t, db, 1)
	time.Sleep(50 * time.Millisecond)
	var n int64
	db.Model(&models.RuntimeEvent{}).Count(&n)
	if n != 1 {
		t.Errorf("stored %d rows, want 1 (sandbox and containerless events skipped)", n)
	}
}

func TestDuplicateSeqIsNotStoredTwice(t *testing.T) {
	h, db := runtimeEventsHandler(t)
	seedRuntimeAgent(h)
	ev := protocol.ContainerEvent{AgentID: "h1", ContainerID: "app1", Action: "start", Seq: 3, Timestamp: time.Now().UTC()}
	if !h.ingestEvent("h1", ev) {
		t.Fatal("first ingest should succeed")
	}
	if h.ingestEvent("h1", ev) {
		t.Fatal("duplicate seq should be rejected by ingest dedupe")
	}
	waitRows(t, db, 1)
}

func TestRestartDeltaBecomesReportSourcedEvent(t *testing.T) {
	h, _ := runtimeEventsHandler(t)
	seedRuntimeAgent(h)
	h.mu.Lock()
	defer h.mu.Unlock()
	agent := h.agents["h1"]

	next := []protocol.Container{
		{ID: "app1", Name: "app", State: "running", RestartCount: 3,
			Labels: map[string]string{"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1", "io.kubernetes.pod.name": "api-7f9c6d8b5-x2k4q"}},
		// A container not seen before is a baseline, not a restart.
		{ID: "new1", Name: "new", State: "running", RestartCount: 5, Labels: map[string]string{}},
	}
	out := restartDeltaEvents(agent, next, time.Now(), nil)
	if len(out) != 1 {
		t.Fatalf("delta events = %d, want 1: %+v", len(out), out)
	}
	ev := out[0]
	if ev.Action != "restart" || ev.Source != "report" || ev.Reason != "restart_count +2" {
		t.Errorf("event = %+v", ev)
	}
	if ev.ScopeKey != "k8s/prod/payments" {
		t.Errorf("scope = %q", ev.ScopeKey)
	}

	// No change, no event.
	if out := restartDeltaEvents(agent, []protocol.Container{{ID: "app1", RestartCount: 1}}, time.Now(), nil); len(out) != 0 {
		t.Errorf("unchanged count produced %d events", len(out))
	}
}

func TestFleetSnapshotCopiesAgentState(t *testing.T) {
	h, _ := runtimeEventsHandler(t)
	seedRuntimeAgent(h)
	fleet, err := h.Fleet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fleet.Hosts) != 1 || fleet.Hosts[0].ID != "h1" || len(fleet.Hosts[0].Containers) != 1 || len(fleet.Hosts[0].Pods) != 1 {
		t.Errorf("fleet = %+v", fleet)
	}
}

// The proxy must pass ?ns= through to the agent (containerd namespace pin).
func TestProxyForwardsNamespaceQueryToAgent(t *testing.T) {
	got, err := buildAgentTargetURL("https://agent.example.test:8443", "/api/containers/inspect?id=abc", url.Values{"ns": {"k8s.io"}}, "agent.example.test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Query().Get("ns") != "k8s.io" || got.Query().Get("id") != "abc" {
		t.Errorf("upstream query = %q, want ns and id both present", got.RawQuery)
	}
	// Credential-like keys are still stripped.
	got, _ = buildAgentTargetURL("https://agent.example.test:8443", "/api/x", url.Values{"token": {"secret"}}, "agent.example.test", false)
	if got.Query().Has("token") {
		t.Errorf("token leaked upstream: %q", got.RawQuery)
	}
}
