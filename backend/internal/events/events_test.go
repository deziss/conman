package events

import (
	"context"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func eventsDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.RuntimeEvent{}); err != nil {
		t.Fatal(err)
	}
	return db
}

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func ev(container, action string, ts time.Time) models.RuntimeEvent {
	return models.RuntimeEvent{AgentID: "h1", ContainerID: container, ContainerName: container, ScopeKey: "compose/h1/shop", Action: action, Source: "runtime", TS: ts}
}

func count(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	var err error
	// The tests share an in-memory database across connections. A read that
	// lands while the flusher goroutine is mid-write fails with SQLITE_LOCKED,
	// which busy_timeout does not cover, so a poll on a loaded machine could
	// fail the test for a lock that clears within milliseconds. Retry only that.
	for i := 0; i < 200; i++ {
		err = db.Model(&models.RuntimeEvent{}).Count(&n).Error
		if err == nil || !strings.Contains(err.Error(), "locked") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStoreFlushesOnBatchSize(t *testing.T) {
	db := eventsDB(t)
	// The interval is long, so only the batch-size trigger can flush here.
	s := NewStore(db, "sqlite", Options{FlushInterval: time.Hour, BatchSize: 3})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	for i := 0; i < 3; i++ {
		s.Enqueue(ev("c1", "start", t0))
	}
	waitFor(t, func() bool { return count(t, db) == 3 })
	cancel()
	<-done
}

func TestStoreFlushesOnInterval(t *testing.T) {
	db := eventsDB(t)
	s := NewStore(db, "sqlite", Options{FlushInterval: 20 * time.Millisecond, BatchSize: 200})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	s.Enqueue(ev("c1", "die", t0))
	waitFor(t, func() bool { return count(t, db) == 1 })
}

func TestStoreDrainsOnShutdown(t *testing.T) {
	db := eventsDB(t)
	s := NewStore(db, "sqlite", Options{FlushInterval: time.Hour, BatchSize: 200})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	s.Enqueue(ev("c1", "start", t0))
	s.Enqueue(ev("c2", "start", t0))
	cancel()
	<-done
	if n := count(t, db); n != 2 {
		t.Fatalf("rows after shutdown = %d, want 2 (buffer must be flushed)", n)
	}
}

func TestStoreDropsWhenQueueFullAndCounts(t *testing.T) {
	s := NewStore(eventsDB(t), "sqlite", Options{QueueSize: 2})
	// Run is never started, so nothing drains the queue.
	if !s.Enqueue(ev("c", "a", t0)) || !s.Enqueue(ev("c", "b", t0)) {
		t.Fatal("first two events should fit the queue")
	}
	if s.Enqueue(ev("c", "c", t0)) {
		t.Error("third event should be dropped on a full queue")
	}
	if s.Dropped() != 1 {
		t.Errorf("Dropped() = %d, want 1", s.Dropped())
	}
}

func TestStoreNotifiesAfterFlush(t *testing.T) {
	db := eventsDB(t)
	s := NewStore(db, "sqlite", Options{FlushInterval: time.Hour, BatchSize: 1})
	woke := make(chan struct{}, 4)
	s.SetNotifier(func() { woke <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	s.Enqueue(ev("c1", "start", t0))
	select {
	case <-woke:
	case <-time.After(2 * time.Second):
		t.Fatal("notifier not called after flush")
	}
}

func TestParseRetention(t *testing.T) {
	tests := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"", 7 * 24 * time.Hour, false},
		{"7d", 7 * 24 * time.Hour, false},
		{"30d", 30 * 24 * time.Hour, false},
		{"36h", 36 * time.Hour, false},
		{" 48h ", 48 * time.Hour, false},
		{"0d", 0, true},
		{"-1d", 0, true},
		{"soon", 0, true},
		{"0s", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseRetention(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseRetention(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseRetention(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestPruneKeepsRecentEvents(t *testing.T) {
	db := eventsDB(t)
	now := t0
	rows := []models.RuntimeEvent{
		ev("old", "die", now.Add(-8*24*time.Hour)),
		ev("edge", "die", now.Add(-6*24*time.Hour)),
		ev("new", "start", now.Add(-time.Hour)),
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	n, err := Prune(db, 7*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("pruned %d rows, want 1", n)
	}
	var left []models.RuntimeEvent
	db.Order("container_id").Find(&left)
	if len(left) != 2 || left[0].ContainerID != "edge" || left[1].ContainerID != "new" {
		t.Errorf("remaining = %+v", left)
	}
}

func TestQueryFiltersAndCapsLimit(t *testing.T) {
	db := eventsDB(t)
	rows := []models.RuntimeEvent{
		ev("c1", "start", t0.Add(-3*time.Minute)),
		ev("c1", "die", t0.Add(-2*time.Minute)),
		ev("c2", "start", t0.Add(-time.Minute)),
	}
	rows[2].ScopeKey = "compose/h1/other"
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	got, err := Query(db, Filter{ScopeKey: "compose/h1/shop"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Action != "die" {
		t.Errorf("scope query newest-first = %+v", got)
	}
	got, _ = Query(db, Filter{ContainerID: "c1", Action: "die"})
	if len(got) != 1 {
		t.Errorf("container+action query = %+v", got)
	}
	got, _ = Query(db, Filter{Container: "c2"})
	if len(got) != 1 {
		t.Errorf("container-name query = %+v", got)
	}
	got, _ = Query(db, Filter{Since: t0.Add(-90 * time.Second)})
	if len(got) != 1 || got[0].ContainerID != "c2" {
		t.Errorf("since query = %+v", got)
	}
	got, _ = Query(db, Filter{Limit: 5000})
	if len(got) != 3 {
		t.Errorf("limit above max should still return all 3 rows, got %d", len(got))
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
