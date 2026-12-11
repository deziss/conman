package sqlstore

import (
	"context"
	"fmt"
	"log"
	"time"
)

// rawTimeTables are the append-mostly tables turned into hypertables when
// TimescaleDB is present. Tables with a unique key include time, which
// Timescale requires.
var rawTimeTables = []string{
	"container_metrics", "container_state_samples", "host_samples", "gpu_samples",
	"inventory_samples", "volume_samples", "image_events", "build_cache_samples",
	"container_events",
}

// rawKeep is the retention tier of a raw table, in the same mapping that the Go
// retention job uses on every backend.
func (s *Store) rawKeep(table string) time.Duration {
	switch table {
	case "volume_samples":
		return s.ret.FiveMinute
	case "image_events", "build_cache_samples", "container_events":
		return s.ret.Hourly
	default:
		return s.ret.Raw
	}
}

// initTimescale detects the TimescaleDB extension and, when present, converts
// the raw time tables into hypertables. It is best effort: on plain PostgreSQL
// (or when the extension cannot be created) the store runs on the Go rollup
// job alone.
//
// On the Timescale Community license (timescaledb.license = 'timescale') it
// also adds a compression policy and a retention policy to each hypertable
// (see addTimescalePolicies). Continuous aggregates are not used: the rollup
// tables are written by the Go job and must stay plain tables with the same
// names and columns on every backend, and a continuous aggregate would replace
// the table the job writes to. Rollups therefore stay in Go on every backend.
func (s *Store) initTimescale(ctx context.Context) {
	db := s.db.WithContext(ctx)
	// The extension may be missing from the image or the role may lack rights;
	// either way the store works without it.
	_ = db.Exec("CREATE EXTENSION IF NOT EXISTS timescaledb CASCADE").Error

	var present int64
	if err := db.Raw("SELECT COUNT(*) FROM pg_extension WHERE extname = 'timescaledb'").Scan(&present).Error; err != nil || present == 0 {
		return
	}
	var lic string
	if err := db.Raw("SHOW timescaledb.license").Scan(&lic).Error; err != nil {
		log.Printf("tsdb: could not read timescaledb.license: %v", err)
	}
	s.license = lic
	s.timescale = true

	for _, t := range rawTimeTables {
		stmt := fmt.Sprintf("SELECT create_hypertable('%s', 'time', if_not_exists => TRUE, migrate_data => TRUE)", t)
		if err := db.Exec(stmt).Error; err != nil {
			log.Printf("tsdb: hypertable %s not created: %v", t, err)
		}
	}
	s.addTimescalePolicies(ctx)
	log.Printf("tsdb: TimescaleDB detected (license=%q); time tables are hypertables", lic)
}

// addTimescalePolicies adds compression (after one day, segmented by agent) and
// retention to each raw hypertable. Only the Timescale license has these
// policies; the Apache build ("-oss") keeps the Go retention job. Every call is
// best effort: a failure is logged and that table keeps the DELETE path.
//
// Compression and ON CONFLICT: unique keys on compressed chunks are not tested
// against every Timescale version. The contract suite on Timescale is the
// check for this.
func (s *Store) addTimescalePolicies(ctx context.Context) {
	if s.license != "timescale" {
		return
	}
	db := s.db.WithContext(ctx)
	s.policyTables = make(map[string]bool)
	for _, t := range rawTimeTables {
		if err := db.Exec(fmt.Sprintf(
			"ALTER TABLE %s SET (timescaledb.compress, timescaledb.compress_segmentby = 'agent_id', timescaledb.compress_orderby = 'time DESC')", t)).Error; err != nil {
			log.Printf("tsdb: compression settings for %s not set: %v", t, err)
			continue
		}
		if err := db.Exec("SELECT add_compression_policy(CAST(? AS regclass), INTERVAL '1 day', if_not_exists => TRUE)", t).Error; err != nil {
			log.Printf("tsdb: compression policy for %s not added: %v", t, err)
		}
		keep := s.rawKeep(t)
		if keep <= 0 {
			continue
		}
		if err := db.Exec("SELECT add_retention_policy(CAST(? AS regclass), make_interval(secs => ?), if_not_exists => TRUE)",
			t, int64(keep/time.Second)).Error; err != nil {
			log.Printf("tsdb: retention policy for %s not added: %v", t, err)
			continue
		}
		s.policyTables[t] = true
	}
}

// dropChunks removes the chunks of a hypertable that end before cutoff. It is
// how retention runs on policy tables: it drops whole chunks instead of deleting
// rows, which is the point of the hypertable.
func (s *Store) dropChunks(ctx context.Context, table string, cutoff time.Time) error {
	return s.db.WithContext(ctx).Exec("SELECT drop_chunks(CAST(? AS regclass), older_than => ?)", table, cutoff.UTC()).Error
}
