package sqlstore_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/sqlstore"
	"conman-backend/pkg/protocol"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A container started without --memory reports cgroup v2's "unlimited" limit,
// which is math.MaxUint64. SQLite's driver rejects uint64 values with the high
// bit set, and because a report's samples go in as one INSERT, one such
// container discarded the entire agent's history — the dashboard's charts simply
// never filled in, on the most common kind of host.
//
// Fed through the Deriver (the real write path, which clamps the limit) so this
// covers agent report -> deriver -> store -> SQLite, not just the store.
func TestWriteAcceptsUnlimitedMemoryLimit(t *testing.T) {
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	s := sqlstore.New(db, "sqlite", defaultRetention, true)
	ctx := context.Background()
	if err := s.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer s.Close()

	now := time.Now().UTC().Truncate(time.Second)
	report := &protocol.AgentReport{
		Timestamp: now,
		Metrics: []protocol.ContainerMetrics{
			{ContainerID: "unlimited", ContainerName: "unlimited", Timestamp: now, MemoryUsage: 46 << 20, MemoryLimit: ^uint64(0), MemoryPercent: 0.0000000003},
			{ContainerID: "capped", ContainerName: "capped", Timestamp: now, MemoryUsage: 8 << 20, MemoryLimit: 512 << 20, MemoryPercent: 1.5},
		},
	}
	batch := tsdb.NewDeriver().Report("agent-x", report, now)

	if err := s.Write(ctx, batch); err != nil {
		t.Fatalf("Write rejected an unlimited memory limit: %v", err)
	}

	points, err := s.RawMetrics(ctx, tsdb.RawQuery{AgentID: "agent-x", From: now.Add(-time.Minute), To: now.Add(time.Minute)})
	if err != nil {
		t.Fatalf("RawMetrics: %v", err)
	}
	if len(points) != 2 {
		t.Fatalf("stored %d points, want 2", len(points))
	}
	for _, p := range points {
		if p.ContainerID == "unlimited" && p.MemoryLimit != 0 {
			t.Errorf("unlimited limit stored as %d, want 0", p.MemoryLimit)
		}
		if p.ContainerID == "capped" && p.MemoryLimit != 512<<20 {
			t.Errorf("capped limit stored as %d, want %d", p.MemoryLimit, 512<<20)
		}
	}
}
