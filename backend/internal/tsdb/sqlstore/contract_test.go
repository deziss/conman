package sqlstore_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/sqlstore"
	"conman-backend/internal/tsdb/storetest"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var defaultRetention = tsdb.Retention{Raw: 7 * 24 * time.Hour, FiveMinute: 90 * 24 * time.Hour, Hourly: 400 * 24 * time.Hour}

// TestSQLiteContract always runs: it is the reference backend.
func TestSQLiteContract(t *testing.T) {
	storetest.Run(t, func(t *testing.T) tsdb.Store {
		name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
		db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatal(err)
		}
		s := sqlstore.New(db, "sqlite", defaultRetention, true)
		if err := s.Init(context.Background()); err != nil {
			t.Fatalf("Init: %v", err)
		}
		return s
	})
}

// TestPostgresContract runs only when CONMAN_TEST_PG_DSN is set.
func TestPostgresContract(t *testing.T) {
	dsn := os.Getenv("CONMAN_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("CONMAN_TEST_PG_DSN not set")
	}
	runPostgres(t, dsn)
}

// TestTimescaleContract runs only when CONMAN_TEST_TIMESCALE_DSN is set. It
// exercises the hypertable path against a TimescaleDB server.
func TestTimescaleContract(t *testing.T) {
	dsn := os.Getenv("CONMAN_TEST_TIMESCALE_DSN")
	if dsn == "" {
		t.Skip("CONMAN_TEST_TIMESCALE_DSN not set")
	}
	runPostgres(t, dsn)
}

func runPostgres(t *testing.T, dsn string) {
	storetest.Run(t, func(t *testing.T) tsdb.Store {
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatal(err)
		}
		s := sqlstore.New(db, "postgres", defaultRetention, true)
		if err := s.Init(context.Background()); err != nil {
			t.Fatalf("Init: %v", err)
		}
		return s
	})
}
