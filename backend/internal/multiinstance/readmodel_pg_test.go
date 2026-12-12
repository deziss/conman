package multiinstance

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"conman-backend/internal/models"
	"conman-backend/internal/workloads"
	"conman-backend/pkg/protocol"

	"gorm.io/gorm"
)

// writeAgentSnapshot stores one host's state the way the report writer does:
// a JSON document of the api.AgentState fields the read model decodes, upserted
// by agent_id on the instance that received the report.
func writeAgentSnapshot(t *testing.T, db *gorm.DB, agentID, name string, containers []protocol.Container) {
	t.Helper()
	doc := map[string]any{
		"id":           agentID,
		"name":         name,
		"runtime_type": "docker",
		"last_report":  time.Now().UTC(),
		"containers":   containers,
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var existing models.AgentSnapshot
	err = db.Where("agent_id = ?", agentID).First(&existing).Error
	switch {
	case err == nil:
		existing.ReportJSON = data
		existing.Timestamp = time.Now()
		if err := db.Save(&existing).Error; err != nil {
			t.Fatal(err)
		}
	case err == gorm.ErrRecordNotFound:
		if err := db.Create(&models.AgentSnapshot{AgentID: agentID, ReportJSON: data, Timestamp: time.Now()}).Error; err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal(err)
	}
}

func shopContainer(id string) protocol.Container {
	return protocol.Container{
		ID:     id,
		Name:   "shop-web-" + id,
		Image:  "nginx",
		State:  "running",
		Labels: map[string]string{"io.conman.replicagroup": "web", "io.conman.namespace": "shop"},
	}
}

// scopeContainers returns the number of containers the view places in key.
func scopeContainers(v workloads.View, key string) (int, bool) {
	for _, s := range v.Scopes {
		if s.Scope.Key != key {
			continue
		}
		n := 0
		for _, w := range s.Workloads {
			n += len(w.Containers)
			for _, p := range w.Pods {
				for range p.Containers {
					n++
				}
			}
		}
		return n, true
	}
	return 0, false
}

// Instance A writes an agent snapshot. Instance B's read model, on its own
// pool, must see it, and must serve its 3s cache until the TTL passes.
func TestPGSharedSnapshotReadModelAcrossInstances(t *testing.T) {
	schema := newPGSchema(t)
	dbA := openPGInstance(t, schema)
	dbB := openPGInstance(t, schema)

	writeAgentSnapshot(t, dbA, "agent-1", "host-a", []protocol.Container{shopContainer("c1"), shopContainer("c2")})

	rmB := workloads.NewReadModel(workloads.DBFleet{DB: dbB}, workloads.DBEvents{DB: dbB}, 3*time.Second)
	v, err := rmB.View(context.Background())
	if err != nil {
		t.Fatalf("instance B View: %v", err)
	}
	if n, ok := scopeContainers(v, "conman/shop"); !ok || n != 2 {
		t.Fatalf("instance B sees conman/shop = (%d, %v), want (2, true); scopes=%d", n, ok, len(v.Scopes))
	}

	// A removes one container. B's cached view is still served inside the TTL.
	writeAgentSnapshot(t, dbA, "agent-1", "host-a", []protocol.Container{shopContainer("c1")})
	v, err = rmB.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := scopeContainers(v, "conman/shop"); n != 2 {
		t.Fatalf("inside the 3s TTL B sees %d containers, want the cached 2", n)
	}

	time.Sleep(3200 * time.Millisecond)
	v, err = rmB.View(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := scopeContainers(v, "conman/shop"); n != 1 {
		t.Fatalf("after the TTL B sees %d containers, want 1 from A's newer snapshot", n)
	}
}

// Runtime events written by instance A are read by instance B through DBEvents.
// The scope's last-event time is scanned as text and parsed on PostgreSQL too.
func TestPGRuntimeEventsReadByOtherInstance(t *testing.T) {
	schema := newPGSchema(t)
	dbA := openPGInstance(t, schema)
	dbB := openPGInstance(t, schema)

	ts := time.Now().UTC().Truncate(time.Microsecond)
	for i := 0; i < 3; i++ {
		ev := models.RuntimeEvent{
			AgentID:     "agent-1",
			TS:          ts.Add(time.Duration(i) * time.Second),
			ScopeKey:    "conman/shop",
			ContainerID: fmt.Sprintf("c%d", i),
			Action:      "die",
			Source:      "runtime",
		}
		if err := dbA.Create(&ev).Error; err != nil {
			t.Fatal(err)
		}
	}

	ctx := context.Background()
	facts, err := workloads.DBEvents{DB: dbB}.Facts(ctx, ts.Add(-time.Minute))
	if err != nil {
		t.Fatalf("Facts on instance B: %v", err)
	}
	if len(facts) != 3 {
		t.Fatalf("Facts = %d, want 3 written by instance A", len(facts))
	}

	last, err := workloads.DBEvents{DB: dbB}.LastEventByScope(ctx)
	if err != nil {
		t.Fatalf("LastEventByScope on instance B: %v", err)
	}
	got, ok := last["conman/shop"]
	if !ok {
		t.Fatalf("LastEventByScope has no conman/shop entry: %v", last)
	}
	want := ts.Add(2 * time.Second)
	if d := got.Sub(want); d < -time.Millisecond || d > time.Millisecond {
		t.Fatalf("last event for conman/shop = %v, want %v", got, want)
	}
}
