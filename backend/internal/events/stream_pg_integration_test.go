package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"conman-backend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests need a real PostgreSQL server (CONMAN_TEST_PG_DSN). Each test
// runs in its own schema. The store and the stream each get their own pool, so
// they stand in for two backend instances sharing one database.

func pgiBaseDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("CONMAN_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("CONMAN_TEST_PG_DSN not set")
	}
	return dsn
}

func pgiSchema(t *testing.T) string {
	t.Helper()
	admin, err := gorm.Open(postgres.Open(pgiBaseDSN(t)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	schema := "ev_" + hex.EncodeToString(b[:])
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return schema
}

// pgiDSN returns the DSN with search_path set, for both GORM and the LISTEN
// connection that the stream opens with pgx.
func pgiDSN(t *testing.T, schema string) string {
	t.Helper()
	u, err := url.Parse(pgiBaseDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func pgiInstance(t *testing.T, schema string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(pgiDSN(t, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&models.RuntimeEvent{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// awaitEvents reads n events of the given action from sub or fails at timeout.
func awaitEvents(t *testing.T, sub *Subscription, action string, n int, timeout time.Duration) []models.RuntimeEvent {
	t.Helper()
	var got []models.RuntimeEvent
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for len(got) < n {
		select {
		case ev := <-sub.C:
			if ev.Action == action {
				got = append(got, ev)
			}
		case <-timer.C:
			t.Fatalf("received %d of %d %q events within %s", len(got), n, action, timeout)
		}
	}
	return got
}

// Instance A ingests events. Instance B's live stream must deliver them. The
// poll interval is set to an hour, so only the PostgreSQL LISTEN/NOTIFY wake-up
// can make this pass within the deadline.
func TestPGStreamDeliversAcrossInstancesViaNotify(t *testing.T) {
	schema := pgiSchema(t)
	storeDB := pgiInstance(t, schema)
	streamDB := pgiInstance(t, schema)

	store := NewStore(storeDB, "postgres", Options{})
	stream := NewStream(streamDB, "postgres", pgiDSN(t, schema))
	stream.pollEvery = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	sub := stream.Subscribe(nil)
	defer sub.Close()

	// Run sets its cursor and starts LISTEN asynchronously. Probe until one
	// notification gets through, so the real batch is not written before the
	// listener exists.
	ready := false
	for i := 0; i < 40 && !ready; i++ {
		if err := store.Flush([]models.RuntimeEvent{{AgentID: "agent-a", TS: time.Now().UTC(), Action: "probe", Source: "runtime"}}); err != nil {
			t.Fatal(err)
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-sub.C:
			ready = true
		case <-timer.C:
		}
		timer.Stop()
	}
	if !ready {
		t.Fatal("stream never delivered a probe: LISTEN is not working")
	}

	batch := make([]models.RuntimeEvent, 0, 5)
	for i := 0; i < 5; i++ {
		batch = append(batch, models.RuntimeEvent{
			AgentID:     "agent-a",
			ContainerID: "c" + string(rune('0'+i)),
			TS:          time.Now().UTC(),
			ScopeKey:    "conman/shop",
			Action:      "start",
			Source:      "runtime",
		})
	}
	start := time.Now()
	if err := store.Flush(batch); err != nil {
		t.Fatal(err)
	}
	got := awaitEvents(t, sub, "start", 5, 5*time.Second)
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("delivery took %s, want well under the 2s poll fallback", elapsed)
	}
	for i, ev := range got {
		if ev.AgentID != "agent-a" || ev.ID == 0 {
			t.Errorf("event %d = %+v, want agent-a with a stored id", i, ev)
		}
		if i > 0 && ev.ID <= got[i-1].ID {
			t.Errorf("events out of id order: %d after %d", ev.ID, got[i-1].ID)
		}
	}
}

// With no notification (the store reports a non-PostgreSQL driver, so it does
// not pg_notify), the stream still delivers within its 2s poll fallback.
func TestPGStreamPollFallbackDeliversWithoutNotify(t *testing.T) {
	schema := pgiSchema(t)
	storeDB := pgiInstance(t, schema)
	streamDB := pgiInstance(t, schema)

	store := NewStore(storeDB, "sqlite", Options{})
	stream := NewStream(streamDB, "sqlite", "") // no LISTEN: poll only
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go stream.Run(ctx)
	sub := stream.Subscribe(nil)
	defer sub.Close()
	time.Sleep(100 * time.Millisecond) // let Run record its cursor

	if err := store.Flush([]models.RuntimeEvent{{AgentID: "agent-a", TS: time.Now().UTC(), Action: "poll", Source: "runtime"}}); err != nil {
		t.Fatal(err)
	}
	awaitEvents(t, sub, "poll", 1, 4*time.Second)
}
