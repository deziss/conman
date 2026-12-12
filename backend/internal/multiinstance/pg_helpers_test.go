// Package multiinstance holds test-only checks of the multi-backend-instance
// path on a real PostgreSQL server. Each instance is a separate *gorm.DB (its
// own connection pool) over the same database, which is how two backend
// processes share state. Every test runs in its own schema, so it does not
// collide with the other PostgreSQL contract suites run against the same server.
//
// The tests skip unless CONMAN_TEST_PG_DSN is set. CI's replica-pg job sets it.
package multiinstance

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"conman-backend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const pgDSNEnv = "CONMAN_TEST_PG_DSN"

// pgBaseDSN returns the server DSN or skips the test.
func pgBaseDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv(pgDSNEnv)
	if dsn == "" {
		t.Skip(pgDSNEnv + " not set")
	}
	return dsn
}

// newPGSchema creates a uniquely named schema and drops it at cleanup.
func newPGSchema(t *testing.T) string {
	t.Helper()
	base := pgBaseDSN(t)
	admin, err := gorm.Open(postgres.Open(base), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open admin connection: %v", err)
	}
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	schema := "mi_" + hex.EncodeToString(b[:])
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		if err := admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error; err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return schema
}

// pgSchemaDSN points the DSN at schema through search_path. Every connection
// the instance opens, including LISTEN sessions, then sees that schema's tables.
func pgSchemaDSN(t *testing.T, schema string) string {
	t.Helper()
	u, err := url.Parse(pgBaseDSN(t))
	if err != nil {
		t.Fatalf("parse %s: %v", pgDSNEnv, err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// openPGInstance opens one backend instance's connection pool on schema and
// migrates the tables this package uses. The model list mirrors the subset of
// cmd/server/main.go's AutoMigrate that the replica, lease, read model and
// runtime event paths touch.
func openPGInstance(t *testing.T, schema string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(pgSchemaDSN(t, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open instance: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(
		&models.AgentSnapshot{},
		&models.RuntimeEvent{},
		&models.ControllerLease{},
		&models.ReplicaGroup{},
	); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	return db
}
