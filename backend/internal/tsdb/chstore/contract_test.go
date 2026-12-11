package chstore_test

import (
	"context"
	"os"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/chstore"
	"conman-backend/internal/tsdb/storetest"
)

var defaultRetention = tsdb.Retention{Raw: 7 * 24 * time.Hour, FiveMinute: 90 * 24 * time.Hour, Hourly: 400 * 24 * time.Hour}

// TestClickHouseContract runs only when CONMAN_TEST_CLICKHOUSE_DSN is set
// (clickhouse://user:pass@host:9000/db). Each subtest gets a fresh store, but
// the tables are shared, so the suite relies on per-test agent IDs.
func TestClickHouseContract(t *testing.T) {
	dsn := os.Getenv("CONMAN_TEST_CLICKHOUSE_DSN")
	if dsn == "" {
		t.Skip("CONMAN_TEST_CLICKHOUSE_DSN not set")
	}
	storetest.Run(t, func(t *testing.T) tsdb.Store {
		s, err := chstore.Open(dsn, defaultRetention)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Init(context.Background()); err != nil {
			t.Fatalf("Init: %v", err)
		}
		return s
	})
}
