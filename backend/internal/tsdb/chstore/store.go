// Package chstore implements tsdb.Store on ClickHouse (clickhouse-go v2, native
// protocol). Raw tables are MergeTree or ReplacingMergeTree with TTL per
// retention tier. Rollups are AggregatingMergeTree tables fed by materialized
// views on insert, so they need no Go maintenance job. RunMaintenance deletes
// rows past retention so that results are exact before background merges run.
//
// Layout and semantics match sqlstore: averages are sum/non-null-count, min and
// max skip nulls, and rollup rows carry sample counts. Queries are planned by
// tsdb.PlanFor, as on every backend.
package chstore

import (
	"context"
	"fmt"
	"strings"
	"time"

	"conman-backend/internal/tsdb"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Store is a tsdb.Store on a ClickHouse connection.
type Store struct {
	conn driver.Conn
	ret  tsdb.Retention
}

// Open parses a clickhouse:// or clickhouses:// DSN and connects. The returned
// store is not initialised; call Init.
func Open(dsn string, ret tsdb.Retention) (*Store, error) {
	opts, err := clickhouse.ParseDSN(strings.TrimSpace(dsn))
	if err != nil {
		return nil, fmt.Errorf("metrics database: parse DSN: %w", err)
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, fmt.Errorf("metrics database: %w", err)
	}
	return New(conn, ret), nil
}

// New wraps an existing connection. The store owns it and closes it in Close.
func New(conn driver.Conn, ret tsdb.Retention) *Store {
	return &Store{conn: conn, ret: ret}
}

// Name returns a short backend label for logs.
func (s *Store) Name() string { return "clickhouse" }

// Capabilities reports retention; ClickHouse has no hypertables.
func (s *Store) Capabilities() tsdb.Capabilities {
	return tsdb.Capabilities{
		Backend:    s.Name(),
		Raw:        s.ret.Raw,
		FiveMinute: s.ret.FiveMinute,
		Hourly:     s.ret.Hourly,
	}
}

// Init creates the raw tables, the rollup tables and their materialized views.
// Every statement is IF NOT EXISTS, so it is safe to repeat. TTL changes made
// in configuration apply only to newly created tables.
func (s *Store) Init(ctx context.Context) error {
	for _, t := range rawTables() {
		if err := s.conn.Exec(ctx, createTableDDL(t, s.ret)); err != nil {
			return fmt.Errorf("tsdb: create %s: %w", t.name, err)
		}
	}
	for _, fam := range families {
		for _, rs := range rollupSteps {
			if err := s.conn.Exec(ctx, createRollupDDL(fam, rs.src, s.ret)); err != nil {
				return fmt.Errorf("tsdb: create %s: %w", rollupTable(fam.table, rs.src), err)
			}
		}
	}
	for _, fam := range families {
		for _, rs := range rollupSteps {
			if err := s.conn.Exec(ctx, createViewDDL(fam, rs.src)); err != nil {
				return fmt.Errorf("tsdb: create view %s: %w", rollupView(fam.table, rs.src), err)
			}
		}
	}
	return nil
}

// Write inserts a batch, one native batch per table. Replacing tables drop
// duplicate keys on merge and reads use FINAL.
func (s *Store) Write(ctx context.Context, b *tsdb.Batch) error {
	if b.Empty() {
		return nil
	}
	steps := []struct {
		table string
		rows  []map[string]any
	}{
		{"container_metrics", containerRows(b.ContainerSamples)},
		{"container_state_samples", stateRows(b.StateSamples)},
		{"host_samples", hostRows(b.HostSamples)},
		{"gpu_samples", gpuRows(b.GPUSamples)},
		{"inventory_samples", inventoryRows(b.Inventory)},
		{"volume_samples", volumeRows(b.Volumes)},
		{"image_events", imageEventRows(b.ImageEvents)},
		{"build_cache_samples", buildCacheRows(b.BuildCache)},
		{"container_events", containerEventRows(b.ContainerEvents)},
	}
	for _, st := range steps {
		if err := s.insert(ctx, st.table, st.rows); err != nil {
			return fmt.Errorf("tsdb: write %s: %w", st.table, err)
		}
	}
	return nil
}

// insert sends rows as one batch. The column list comes from the table spec,
// so the row maps are matched by name and their order does not matter.
func (s *Store) insert(ctx context.Context, table string, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	names := columnNames(table)
	if names == nil {
		return fmt.Errorf("unknown table %s", table)
	}
	batch, err := s.conn.PrepareBatch(ctx, "INSERT INTO "+table+" ("+strings.Join(names, ", ")+")")
	if err != nil {
		return err
	}
	for _, r := range rows {
		vals := make([]any, len(names))
		for i, n := range names {
			vals[i] = r[n]
		}
		if err := batch.Append(vals...); err != nil {
			return err
		}
	}
	return batch.Send()
}

// columnNames returns the column names of a raw table in spec order.
func columnNames(table string) []string {
	for _, t := range rawTables() {
		if t.name != table {
			continue
		}
		out := make([]string, len(t.cols))
		for i, c := range t.cols {
			out[i] = c.name
		}
		return out
	}
	return nil
}

// Close closes the connection the store owns.
func (s *Store) Close() error {
	return s.conn.Close()
}

// RunMaintenance deletes rows older than each tier's retention. TTL removes
// them too, but only during background merges, so this makes the deletion
// visible at once (the contract depends on it). It is idempotent, so several
// replicas can run it together. Rollups are maintained by materialized views
// and need no job.
func (s *Store) RunMaintenance(ctx context.Context) error {
	now := time.Now().UTC()
	var firstErr error
	for _, r := range retentionRules() {
		cutoff, ok := retentionCutoff(r.tier, s.ret, now)
		if !ok {
			continue
		}
		if err := s.conn.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s < ?", r.table, r.timeCol), cutoff); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("tsdb: retain %s: %w", r.table, err)
		}
	}
	return firstErr
}

// DeleteAgent removes every row for an agent, rollups included. It waits for
// the mutations (mutations_sync) so the rows are gone when it returns.
func (s *Store) DeleteAgent(ctx context.Context, agentID string) error {
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"mutations_sync": 2}))
	for _, t := range allTableNames() {
		if err := s.conn.Exec(ctx, "ALTER TABLE "+t+" DELETE WHERE agent_id = ?", agentID); err != nil {
			return fmt.Errorf("tsdb: delete %s: %w", t, err)
		}
	}
	return nil
}
