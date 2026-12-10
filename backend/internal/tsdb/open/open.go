// Package open builds the tsdb.Store selected by configuration. It is the only
// place that knows about every backend, so the API and server packages depend
// on the tsdb interface alone.
package open

import (
	"context"
	"fmt"
	"strings"

	"conman-backend/internal/tsdb"
	"conman-backend/internal/tsdb/sqlstore"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Settings is the subset of configuration the factory needs.
type Settings struct {
	Backend   string // "sql" (default) or "clickhouse"
	DSN       string // optional separate metrics database (PostgreSQL/Timescale)
	Retention tsdb.Retention
}

// Open returns a store. mainDB and mainDriver ("sqlite" or "postgres") describe
// the application database, which the SQL backend uses when no DSN is given.
// The returned store is not initialised; call Init.
func Open(s Settings, mainDB *gorm.DB, mainDriver string) (tsdb.Store, error) {
	switch strings.ToLower(strings.TrimSpace(s.Backend)) {
	case "", "sql":
	case "clickhouse":
		return nil, fmt.Errorf("METRICS_BACKEND=clickhouse is not available in this build")
	default:
		return nil, fmt.Errorf("unknown METRICS_BACKEND %q (want sql or clickhouse)", s.Backend)
	}

	dsn := strings.TrimSpace(s.DSN)
	if dsn == "" {
		dialect := "sqlite"
		if mainDriver == "postgres" {
			dialect = "postgres"
		}
		return sqlstore.New(mainDB, dialect, s.Retention, false), nil
	}
	if !isPostgresDSN(dsn) {
		return nil, fmt.Errorf("METRICS_DATABASE_DSN must be a PostgreSQL or TimescaleDB DSN (postgres:// or key=value form)")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, fmt.Errorf("metrics database: %w", err)
	}
	return sqlstore.New(db, "postgres", s.Retention, true), nil
}

// Init runs Init on the store with the given context.
func Init(ctx context.Context, s tsdb.Store) error {
	return s.Init(ctx)
}

func isPostgresDSN(dsn string) bool {
	return strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") || strings.Contains(dsn, "host=")
}
