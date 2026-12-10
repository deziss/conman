package api

import (
	"context"
	"testing"
	"time"

	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func persistTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Agent{}, &models.AgentSnapshot{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func newPersistTestHandler(t *testing.T) (*AgentHandler, *gorm.DB) {
	t.Helper()
	db := persistTestDB(t)
	h := NewAgentHandler(db, nil, nil, nil)
	t.Cleanup(func() {
		_ = h.Close(context.Background())
	})
	return h, db
}

func seedAgent(t *testing.T, db *gorm.DB, agentID string) {
	t.Helper()
	err := db.Create(&models.Agent{
		AgentID:       agentID,
		Name:          "agent",
		Status:        "unknown",
		LastHeartbeat: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		LastReport:    time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	}).Error
	if err != nil {
		t.Fatal(err)
	}
}

func loadAgent(t *testing.T, db *gorm.DB, agentID string) models.Agent {
	t.Helper()
	var got models.Agent
	if err := db.Where("agent_id = ?", agentID).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	return got
}

// A report job must stamp last_report only. Stamping last_heartbeat from a
// report would claim a liveness signal the agent never sent.
func TestProcessJobReportWritesLastReportOnly(t *testing.T) {
	h, db := newPersistTestHandler(t)
	seedAgent(t, db, "agent-report")
	before := loadAgent(t, db, "agent-report")

	stamp := time.Now().UTC().Truncate(time.Second)
	h.processJob(persistJob{agentID: "agent-report", reportedAt: &stamp})

	got := loadAgent(t, db, "agent-report")
	if !got.LastReport.After(before.LastReport) {
		t.Fatalf("last_report = %v, want newer than %v", got.LastReport, before.LastReport)
	}
	if !got.LastHeartbeat.Equal(before.LastHeartbeat) {
		t.Fatalf("last_heartbeat changed to %v, want untouched %v", got.LastHeartbeat, before.LastHeartbeat)
	}
	if got.Status != "unknown" {
		t.Fatalf("status = %q, want untouched", got.Status)
	}
}

// A heartbeat job must stamp last_heartbeat/status only, so a heartbeat cannot
// masquerade as a data report.
func TestProcessJobHeartbeatWritesHeartbeatOnly(t *testing.T) {
	h, db := newPersistTestHandler(t)
	seedAgent(t, db, "agent-hb")
	before := loadAgent(t, db, "agent-hb")

	stamp := time.Now().UTC().Truncate(time.Second)
	h.processJob(persistJob{agentID: "agent-hb", heartbeatAt: &stamp, heartbeatStatus: "healthy"})

	got := loadAgent(t, db, "agent-hb")
	if !got.LastHeartbeat.After(before.LastHeartbeat) {
		t.Fatalf("last_heartbeat = %v, want newer than %v", got.LastHeartbeat, before.LastHeartbeat)
	}
	if got.Status != "healthy" {
		t.Fatalf("status = %q, want healthy", got.Status)
	}
	if !got.LastReport.Equal(before.LastReport) {
		t.Fatalf("last_report changed to %v, want untouched %v", got.LastReport, before.LastReport)
	}
}

// A snapshot-only job (the registration path) must not touch either timestamp.
func TestProcessJobSnapshotOnlyLeavesTimestampsAlone(t *testing.T) {
	h, db := newPersistTestHandler(t)
	seedAgent(t, db, "agent-snap")
	before := loadAgent(t, db, "agent-snap")

	h.processJob(persistJob{agentID: "agent-snap", snapshot: []byte(`{"id":"agent-snap"}`)})

	got := loadAgent(t, db, "agent-snap")
	if !got.LastReport.Equal(before.LastReport) || !got.LastHeartbeat.Equal(before.LastHeartbeat) {
		t.Fatalf("timestamps changed: report %v->%v heartbeat %v->%v",
			before.LastReport, got.LastReport, before.LastHeartbeat, got.LastHeartbeat)
	}
	var snap models.AgentSnapshot
	if err := db.Where("agent_id = ?", "agent-snap").First(&snap).Error; err != nil {
		t.Fatalf("snapshot not persisted: %v", err)
	}
	if string(snap.ReportJSON) != `{"id":"agent-snap"}` {
		t.Fatalf("snapshot payload = %s", snap.ReportJSON)
	}
}

// enqueueWrite must report a saturated queue, because the registration path
// falls back to an inline write when the job is refused.
func TestEnqueueWriteReportsSaturation(t *testing.T) {
	db := persistTestDB(t)

	// Deliberately no write workers: nothing consumes the buffer, so the queue
	// is deterministically full instead of racing a worker that might drain it.
	h := &AgentHandler{
		agents:      make(map[string]*AgentState),
		DB:          db,
		writeQueues: []chan persistJob{make(chan persistJob, writeQueueSize)},
		stopCh:      make(chan struct{}),
	}
	for i := 0; i < writeQueueSize; i++ {
		h.writeQueues[0] <- persistJob{}
	}
	if h.enqueueWrite(persistJob{agentID: "agent-full"}) {
		t.Fatal("enqueueWrite accepted a job into a full queue")
	}
}

// Close must drain jobs that were already accepted; that guarantee is the whole
// reason the persist paths go through the queue instead of bare goroutines.
func TestCloseDrainsQueuedWrites(t *testing.T) {
	h, db := newPersistTestHandler(t)
	seedAgent(t, db, "agent-drain")
	before := loadAgent(t, db, "agent-drain")

	stamp := time.Now().UTC().Truncate(time.Second)
	if !h.enqueueWrite(persistJob{agentID: "agent-drain", heartbeatAt: &stamp, heartbeatStatus: "healthy"}) {
		t.Fatal("enqueueWrite refused a job into an empty queue")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := loadAgent(t, db, "agent-drain")
	if !got.LastHeartbeat.After(before.LastHeartbeat) || got.Status != "healthy" {
		t.Fatalf("queued heartbeat was not drained: heartbeat=%v status=%q", got.LastHeartbeat, got.Status)
	}
}

// The second Close comes from t.Cleanup after the test called it directly.
// Closing stopCh twice would panic, so Close must be idempotent.
func TestCloseIsIdempotent(t *testing.T) {
	h, _ := newPersistTestHandler(t)
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := h.Close(ctx); err != nil {
			t.Fatalf("Close #%d: %v", i+1, err)
		}
		cancel()
	}
}
