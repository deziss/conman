package workloads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"conman-backend/internal/models"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.AgentSnapshot{}, &models.RuntimeEvent{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// countingFleet counts how many times the read model had to rebuild.
type countingFleet struct {
	calls int
	fleet Fleet
}

func (c *countingFleet) Fleet(context.Context) (Fleet, error) {
	c.calls++
	return c.fleet, nil
}

type fakeEvents struct{ facts []Fact }

func (f fakeEvents) Facts(context.Context, time.Time) ([]Fact, error) { return f.facts, nil }
func (f fakeEvents) LastEventByScope(context.Context) (map[string]time.Time, error) {
	return map[string]time.Time{}, nil
}

func TestReadModelCachesWithinTTLAndStampsAsOf(t *testing.T) {
	src := &countingFleet{fleet: fixtureFleet()}
	m := NewReadModel(src, fakeEvents{}, 3*time.Second)
	clock := now
	m.now = func() time.Time { return clock }

	v1, err := m.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(2 * time.Second)
	v2, _ := m.View(context.Background())
	if src.calls != 1 {
		t.Fatalf("fleet read %d times within TTL, want 1", src.calls)
	}
	if !v2.AsOf.Equal(v1.AsOf) {
		t.Errorf("cached view AsOf changed: %v -> %v", v1.AsOf, v2.AsOf)
	}

	clock = clock.Add(2 * time.Second) // now 4s after the first build
	v3, _ := m.View(context.Background())
	if src.calls != 2 {
		t.Fatalf("fleet read %d times after TTL, want 2", src.calls)
	}
	if !v3.AsOf.Equal(clock) {
		t.Errorf("AsOf = %v, want rebuild time %v", v3.AsOf, clock)
	}
}

func TestDBFleetAndEventsReadSharedState(t *testing.T) {
	db := testDB(t)
	state := map[string]interface{}{
		"id": "h1", "name": "node-a", "runtime_type": "containerd",
		"last_report": now.Add(-10 * time.Second),
		"host_info":   protocol.HostInfo{RuntimeType: "containerd", ClusterName: "prod"},
		"containers": []protocol.Container{
			{ID: "app1", Name: "app", State: "running", Labels: map[string]string{
				"io.kubernetes.pod.namespace": "payments", "io.kubernetes.pod.uid": "u1", "io.kubernetes.pod.name": "api-7f9c6d8b5-x2k4q"}},
		},
		"pods": []protocol.Pod{{ID: "sb1", UID: "u1", State: "SANDBOX_READY", Labels: map[string]string{"pod-template-hash": "7f9c6d8b5"}}},
		// Fields the read model does not know about must be ignored, not fail decode.
		"metrics": map[string]interface{}{"app1": map[string]int{"cpu": 1}},
	}
	raw, _ := json.Marshal(state)
	if err := db.Create(&models.AgentSnapshot{AgentID: "h1", ReportJSON: raw, Timestamp: now}).Error; err != nil {
		t.Fatal(err)
	}
	// A corrupt snapshot is skipped, not fatal.
	if err := db.Create(&models.AgentSnapshot{AgentID: "bad", ReportJSON: []byte("{nope"), Timestamp: now}).Error; err != nil {
		t.Fatal(err)
	}

	rows := []models.RuntimeEvent{
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "die", Source: "runtime", TS: now.Add(-2 * time.Minute), ContainerName: "app", AttrsJSON: ""},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "restart", Source: "report", TS: now.Add(-30 * time.Minute), ContainerName: "app"},
		{AgentID: "h1", ContainerID: "app1", ScopeKey: "k8s/prod/payments", Action: "oom", Source: "runtime", TS: now.Add(-10 * time.Minute), ContainerName: "app"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	fleet, err := DBFleet{DB: db}.Fleet(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(fleet.Hosts) != 1 {
		t.Fatalf("hosts = %d, want 1 (corrupt snapshot skipped)", len(fleet.Hosts))
	}
	var h1 Host
	for _, h := range fleet.Hosts {
		if h.ID == "h1" {
			h1 = h
		}
	}
	if h1.Name != "node-a" || h1.RuntimeType != "containerd" || len(h1.Containers) != 1 || len(h1.Pods) != 1 {
		t.Errorf("decoded host = %+v", h1)
	}

	m := NewReadModel(DBFleet{DB: db}, DBEvents{DB: db}, time.Nanosecond)
	// The fixture is dated around the fixed `now`; pin the clock so the
	// last-hour windows and freshness do not depend on the day the test runs.
	m.now = func() time.Time { return now }
	view, err := m.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got *ScopeDetail
	for i := range view.Scopes {
		if view.Scopes[i].Scope.Key == "k8s/prod/payments" {
			got = &view.Scopes[i]
		}
	}
	if got == nil {
		t.Fatalf("scope missing from view: %+v", view.Scopes)
	}
	if got.Scope.OOMsLastHour != 1 || got.Scope.RestartsLastHour != 1 {
		t.Errorf("oom=%d restarts=%d, want 1 and 1", got.Scope.OOMsLastHour, got.Scope.RestartsLastHour)
	}
	if got.Scope.LastEventAt == nil {
		t.Fatal("last_event_at should be set from the events table")
	}
	if !got.Scope.LastEventAt.Equal(now.Add(-2 * time.Minute)) {
		t.Errorf("last_event_at = %v, want %v", got.Scope.LastEventAt, now.Add(-2*time.Minute))
	}
	if !got.Scope.Fresh {
		t.Error("host reported 10s ago should be fresh")
	}
	if got.Workloads[0].Kind != WorkloadDeployment || got.Workloads[0].Name != "api" {
		t.Errorf("workload = %+v", got.Workloads[0])
	}
}

func TestDBEventsLastByScopeHandlesEmptyTable(t *testing.T) {
	db := testDB(t)
	last, err := DBEvents{DB: db}.LastEventByScope(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(last) != 0 {
		t.Errorf("expected empty map, got %v", last)
	}
}

func TestParseDBTimeLayouts(t *testing.T) {
	for _, s := range []string{
		"2026-12-11 12:00:00.123456789+00:00",
		"2026-12-11T12:00:00.123Z",
		"2026-12-11 12:00:00",
	} {
		if _, ok := parseDBTime(s); !ok {
			t.Errorf("parseDBTime(%q) failed", s)
		}
	}
	if _, ok := parseDBTime("yesterday"); ok {
		t.Error("garbage should not parse")
	}
}
