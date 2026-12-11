// Package sqlstore implements tsdb.Store on GORM. It runs on SQLite, PostgreSQL
// and TimescaleDB. Bucketing and rollup aggregation are done in Go, so the same
// code runs on every dialect; SQL is used only for filtering, inserts and
// deletes.
package sqlstore

import (
	"context"
	"fmt"

	"conman-backend/internal/tsdb"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Store is a tsdb.Store on a GORM connection.
type Store struct {
	db        *gorm.DB
	dialect   string // "sqlite" or "postgres"
	ret       tsdb.Retention
	ownsDB    bool
	timescale bool   // extension present
	license   string // timescaledb.license: "timescale", "apache", or "" (not timescale)
	// policyTables are hypertables with a Timescale retention policy. Their
	// retention runs as drop_chunks; the Go job is only a fallback.
	policyTables map[string]bool
}

// New wraps db. dialect is "sqlite" or "postgres". ownsDB makes Close close the
// underlying connection; pass false when the caller shares the handle.
func New(db *gorm.DB, dialect string, ret tsdb.Retention, ownsDB bool) *Store {
	return &Store{db: db, dialect: dialect, ret: ret, ownsDB: ownsDB}
}

// Name returns a short backend label for logs.
func (s *Store) Name() string {
	if s.timescale {
		return "sql/timescale"
	}
	return "sql/" + s.dialect
}

// Capabilities reports retention and whether time tables are hypertables.
func (s *Store) Capabilities() tsdb.Capabilities {
	return tsdb.Capabilities{
		Backend:     s.Name(),
		Hypertables: s.timescale,
		Raw:         s.ret.Raw,
		FiveMinute:  s.ret.FiveMinute,
		Hourly:      s.ret.Hourly,
	}
}

// Init creates the raw tables, the rollup tables and the watermark table, and
// on PostgreSQL detects TimescaleDB.
func (s *Store) Init(ctx context.Context) error {
	db := s.db.WithContext(ctx)
	if err := db.AutoMigrate(
		&tsdb.ContainerSample{},
		&tsdb.ContainerStateSample{},
		&tsdb.HostSample{},
		&tsdb.GPUSample{},
		&tsdb.InventorySample{},
		&tsdb.VolumeSample{},
		&tsdb.ImageEvent{},
		&tsdb.BuildCacheSample{},
		&tsdb.ContainerEventRow{},
	); err != nil {
		return fmt.Errorf("tsdb: migrate: %w", err)
	}
	for _, fam := range families {
		for _, src := range rollupSources {
			if err := s.createRollupTable(ctx, fam, src); err != nil {
				return err
			}
		}
	}
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS tsdb_rollup_watermarks (name TEXT PRIMARY KEY, watermark ` + s.timeType() + ` NOT NULL)`).Error; err != nil {
		return fmt.Errorf("tsdb: watermarks: %w", err)
	}
	if s.dialect == "postgres" {
		s.initTimescale(ctx)
	}
	return nil
}

// Write inserts a batch. Unique tables skip duplicate keys.
func (s *Store) Write(ctx context.Context, b *tsdb.Batch) error {
	if b.Empty() {
		return nil
	}
	db := s.db.WithContext(ctx)
	dedupe := clause.OnConflict{DoNothing: true}
	steps := []struct {
		rows  any
		empty bool
		dup   bool
	}{
		{b.ContainerSamples, len(b.ContainerSamples) == 0, false},
		{b.StateSamples, len(b.StateSamples) == 0, true},
		{b.HostSamples, len(b.HostSamples) == 0, false},
		{b.GPUSamples, len(b.GPUSamples) == 0, false},
		{b.Inventory, len(b.Inventory) == 0, true},
		{b.Volumes, len(b.Volumes) == 0, false},
		{b.ImageEvents, len(b.ImageEvents) == 0, true},
		{b.BuildCache, len(b.BuildCache) == 0, false},
		{b.ContainerEvents, len(b.ContainerEvents) == 0, true},
	}
	for _, st := range steps {
		if st.empty {
			continue
		}
		tx := db
		if st.dup {
			tx = db.Clauses(dedupe)
		}
		if err := tx.CreateInBatches(st.rows, 500).Error; err != nil {
			return fmt.Errorf("tsdb: write: %w", err)
		}
	}
	return nil
}

// Close closes the connection when the store owns it.
func (s *Store) Close() error {
	if !s.ownsDB {
		return nil
	}
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// DeleteAgent removes every row for an agent, including rollups.
func (s *Store) DeleteAgent(ctx context.Context, agentID string) error {
	db := s.db.WithContext(ctx)
	for _, t := range allTables() {
		if err := db.Exec("DELETE FROM "+t+" WHERE agent_id = ?", agentID).Error; err != nil {
			return fmt.Errorf("tsdb: delete %s: %w", t, err)
		}
	}
	return nil
}

// RawMetrics serves the legacy metrics endpoints, newest first.
func (s *Store) RawMetrics(ctx context.Context, q tsdb.RawQuery) ([]tsdb.MetricPoint, error) {
	if q.Limit <= 0 {
		q.Limit = 1000
	}
	query := s.db.WithContext(ctx).Model(&tsdb.MetricPoint{}).Order("time DESC").Limit(q.Limit)
	if q.AgentID != "" {
		query = query.Where("agent_id = ?", q.AgentID)
	}
	if q.ContainerID != "" {
		query = query.Where("container_id = ?", q.ContainerID)
	}
	if !q.From.IsZero() {
		query = query.Where("time >= ?", q.From.UTC())
	}
	if !q.To.IsZero() {
		query = query.Where("time <= ?", q.To.UTC())
	}
	var out []tsdb.MetricPoint
	if err := query.Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// ContainerStates counts state samples per container in the window.
func (s *Store) ContainerStates(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ContainerStateWindow, error) {
	type row struct {
		ContainerID string
		Samples     int64
		Running     int64
		RestartMin  int
		RestartMax  int
	}
	var rows []row
	err := s.db.WithContext(ctx).Table("container_state_samples").
		Select(`container_id, COUNT(*) AS samples,
			SUM(CASE WHEN state = 'running' THEN 1 ELSE 0 END) AS running,
			MIN(restart_count) AS restart_min, MAX(restart_count) AS restart_max`).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Group("container_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]tsdb.ContainerStateWindow, 0, len(rows))
	for _, x := range rows {
		out = append(out, tsdb.ContainerStateWindow{
			ContainerID: x.ContainerID, Samples: x.Samples, RunningSamples: x.Running,
			RestartMin: x.RestartMin, RestartMax: x.RestartMax,
		})
	}
	return out, nil
}

// ContainerEvents returns container lifecycle events, oldest first.
func (s *Store) ContainerEvents(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ContainerEventRow, error) {
	var out []tsdb.ContainerEventRow
	err := s.db.WithContext(ctx).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Order("time ASC").Find(&out).Error
	return out, err
}

// ImageEvents returns image events, oldest first.
func (s *Store) ImageEvents(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ImageEvent, error) {
	var out []tsdb.ImageEvent
	err := s.db.WithContext(ctx).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Order("time ASC").Find(&out).Error
	return out, err
}

// BuildCacheSamples returns build-cache samples, oldest first.
func (s *Store) BuildCacheSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.BuildCacheSample, error) {
	var out []tsdb.BuildCacheSample
	err := s.db.WithContext(ctx).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Order("time ASC").Find(&out).Error
	return out, err
}

// VolumeSamples returns volume samples in the window, oldest first.
func (s *Store) VolumeSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.VolumeSample, error) {
	var out []tsdb.VolumeSample
	err := s.db.WithContext(ctx).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Order("time ASC").Find(&out).Error
	return out, err
}

// GPUSamples returns per-GPU samples in the window, oldest first.
func (s *Store) GPUSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.GPUSample, error) {
	var out []tsdb.GPUSample
	err := s.db.WithContext(ctx).
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Order("time ASC").Find(&out).Error
	return out, err
}

// allTables lists every table that carries agent_id, for DeleteAgent.
func allTables() []string {
	out := []string{
		"container_metrics", "container_state_samples", "host_samples", "gpu_samples",
		"inventory_samples", "volume_samples", "image_events", "build_cache_samples",
		"container_events",
	}
	for _, fam := range families {
		for _, src := range rollupSources {
			out = append(out, rollupTable(fam.table, src))
		}
	}
	return out
}

func (s *Store) timeType() string {
	if s.dialect == "postgres" {
		return "TIMESTAMPTZ"
	}
	return "DATETIME"
}

func (s *Store) floatType() string {
	if s.dialect == "postgres" {
		return "DOUBLE PRECISION"
	}
	return "REAL"
}

func (s *Store) intType() string {
	if s.dialect == "postgres" {
		return "BIGINT"
	}
	return "INTEGER"
}
