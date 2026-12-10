package sqlstore

import (
	"context"
	"fmt"
	"log"
)

// rawTimeTables are the append-mostly tables turned into hypertables when
// TimescaleDB is present. Tables with a unique key include time, which
// Timescale requires.
var rawTimeTables = []string{
	"container_metrics", "container_state_samples", "host_samples", "gpu_samples",
	"inventory_samples", "volume_samples", "image_events", "build_cache_samples",
	"container_events",
}

// initTimescale detects the TimescaleDB extension and, when present, converts
// the raw time tables into hypertables. It is best effort: on plain PostgreSQL
// (or when the extension cannot be created) the store runs on the Go rollup
// job alone.
//
// Not done here, deliberately: continuous aggregates, compression and the
// Timescale retention policies. Rollups and retention are computed by the Go
// maintenance job on every backend so that behaviour matches SQLite and
// PostgreSQL. Compression of tables with unique keys can reject ON CONFLICT
// inserts on some Timescale versions, so it is left out until it is tested.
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
	log.Printf("tsdb: TimescaleDB detected (license=%q); time tables are hypertables", lic)
}
