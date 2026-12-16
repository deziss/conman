package chstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"conman-backend/internal/tsdb"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// bucketSecs is the plan step in whole seconds, at least one.
func bucketSecs(p tsdb.Plan) int64 {
	s := int64(p.Step / time.Second)
	if s < 1 {
		s = 1
	}
	return s
}

// finalFor reports whether a read must dedupe with FINAL: only raw replacing
// tables, which are the ones with unique keys.
func finalFor(fam family, rollup bool) bool {
	return !rollup && fam.table == "inventory_samples"
}

// aggregate runs a grouped query and returns its rows.
func (s *Store) aggregate(ctx context.Context, a aggSpec, args ...any) ([]aggRow, error) {
	var out []aggRow
	err := s.each(ctx, buildAggSQL(a), args, func(rows driver.Rows) error {
		r := aggRow{m: make([]metricAgg, len(a.metrics))}
		if err := rows.Scan(scanDests(&r)...); err != nil {
			return err
		}
		out = append(out, r)
		return nil
	})
	return out, err
}

// each runs a query and calls scan for every row.
func (s *Store) each(ctx context.Context, sql string, args []any, scan func(driver.Rows) error) error {
	rows, err := s.conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) series(ctx context.Context, fam family, agentID, containerID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	table, rollup := sourceTable(fam, p.Source)
	a := aggSpec{
		table: table, rollup: rollup, final: finalFor(fam, rollup), metrics: fam.metrics,
		step: bucketSecs(p), withCID: containerID != "",
	}
	args := []any{agentID, r.From.UTC(), r.To.UTC()}
	if containerID != "" {
		args = append(args, containerID)
	}
	rows, err := s.aggregate(ctx, a, args...)
	if err != nil {
		return nil, fmt.Errorf("tsdb: series %s: %w", table, err)
	}
	return foldSeries(rows, fam.metrics), nil
}

// HostSeries returns host columns per bucket.
func (s *Store) HostSeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	return s.series(ctx, families[1], agentID, "", r, p)
}

// InventorySeries returns inventory columns per bucket.
func (s *Store) InventorySeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	return s.series(ctx, families[2], agentID, "", r, p)
}

// ContainerSeries returns container columns per bucket for one container.
func (s *Store) ContainerSeries(ctx context.Context, agentID, containerID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	return s.series(ctx, families[0], agentID, containerID, r, p)
}

// ContainerNetSeries returns combined container network throughput per bucket:
// each container's rate is averaged within the bucket, then the per-container
// values are summed, so the result is the host's total container traffic
// rather than an average per container.
func (s *Store) ContainerNetSeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	fam := families[0]
	metrics := []string{"net_rx_rate", "net_tx_rate"}
	table, rollup := sourceTable(fam, p.Source)
	a := aggSpec{
		table: table, rollup: rollup, metrics: metrics,
		step: bucketSecs(p), byContainer: true,
	}
	rows, err := s.aggregate(ctx, a, agentID, r.From.UTC(), r.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("tsdb: series %s net: %w", table, err)
	}
	// rows are per (bucket, container); fold to per-bucket sums.
	type bucket struct {
		rx, tx float64
		hasRx  bool
		hasTx  bool
	}
	byBucket := make(map[int64]*bucket)
	var keys []int64
	for _, row := range rows {
		if row.samples == 0 {
			continue
		}
		b := byBucket[row.bucket]
		if b == nil {
			b = &bucket{}
			byBucket[row.bucket] = b
			keys = append(keys, row.bucket)
		}
		if row.m[0].n > 0 {
			b.rx += row.m[0].sum / float64(row.m[0].n)
			b.hasRx = true
		}
		if row.m[1].n > 0 {
			b.tx += row.m[1].sum / float64(row.m[1].n)
			b.hasTx = true
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]tsdb.Point, 0, len(keys))
	for _, k := range keys {
		b := byBucket[k]
		v := make(map[string]float64, 2)
		if b.hasRx {
			v["net_rx_rate"] = b.rx
		}
		if b.hasTx {
			v["net_tx_rate"] = b.tx
		}
		out = append(out, tsdb.Point{T: time.Unix(k, 0).UTC(), V: v})
	}
	return out, nil
}

// ContainerSummary aggregates every container over the window. Names come from
// raw samples, as in sqlstore.
func (s *Store) ContainerSummary(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.ContainerSummaryRow, error) {
	fam := families[0]
	table, rollup := sourceTable(fam, p.Source)
	a := aggSpec{table: table, rollup: rollup, metrics: fam.metrics, byContainer: true}
	rows, err := s.aggregate(ctx, a, agentID, r.From.UTC(), r.To.UTC())
	if err != nil {
		return nil, fmt.Errorf("tsdb: summary %s: %w", table, err)
	}
	names := make(map[string]string)
	err = s.each(ctx,
		"SELECT container_id, max(container_name) FROM container_metrics WHERE agent_id = ? AND time >= ? AND time < ? GROUP BY container_id",
		[]any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			names[id] = name
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("tsdb: container names: %w", err)
	}
	return foldSummary(rows, fam.metrics, names), nil
}

// ContainerStates counts state samples per container in the window.
func (s *Store) ContainerStates(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ContainerStateWindow, error) {
	var out []tsdb.ContainerStateWindow
	err := s.each(ctx, `SELECT container_id, count(), countIf(state = 'running'), min(restart_count), max(restart_count)
		FROM container_state_samples FINAL
		WHERE agent_id = ? AND time >= ? AND time < ?
		GROUP BY container_id ORDER BY container_id`,
		[]any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var w tsdb.ContainerStateWindow
			var samples, running uint64
			var lo, hi int64
			if err := rows.Scan(&w.ContainerID, &samples, &running, &lo, &hi); err != nil {
				return err
			}
			w.Samples = int64(samples)
			w.RunningSamples = int64(running)
			w.RestartMin = int(lo)
			w.RestartMax = int(hi)
			out = append(out, w)
			return nil
		})
	return out, err
}

// windowQuery builds "SELECT cols FROM table [FINAL] WHERE agent in window ORDER BY time".
func windowQuery(cols, table string, final bool) string {
	from := table
	if final {
		from += " FINAL"
	}
	return fmt.Sprintf("SELECT %s FROM %s WHERE agent_id = ? AND time >= ? AND time < ? ORDER BY time ASC", cols, from)
}

// ContainerEvents returns container lifecycle events, oldest first.
func (s *Store) ContainerEvents(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ContainerEventRow, error) {
	var out []tsdb.ContainerEventRow
	err := s.each(ctx, windowQuery("time, agent_id, container_id, action, container_name, exit_code, health", "container_events", true),
		[]any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var e tsdb.ContainerEventRow
			var exit int64
			if err := rows.Scan(&e.Time, &e.AgentID, &e.ContainerID, &e.Action, &e.ContainerName, &exit, &e.Health); err != nil {
				return err
			}
			e.ExitCode = int(exit)
			out = append(out, e)
			return nil
		})
	return out, err
}

// ImageEvents returns image events, oldest first.
func (s *Store) ImageEvents(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.ImageEvent, error) {
	var out []tsdb.ImageEvent
	err := s.each(ctx, windowQuery("time, agent_id, image_id, action, ref, size, reclaimed", "image_events", true),
		[]any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var e tsdb.ImageEvent
			if err := rows.Scan(&e.Time, &e.AgentID, &e.ImageID, &e.Action, &e.Ref, &e.Size, &e.Reclaimed); err != nil {
				return err
			}
			out = append(out, e)
			return nil
		})
	return out, err
}

// BuildCacheSamples returns build-cache samples, oldest first.
func (s *Store) BuildCacheSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.BuildCacheSample, error) {
	var out []tsdb.BuildCacheSample
	cols := "time, agent_id, total_size, in_use_size, reclaimable_size, records, created_bytes, created_records, reused_bytes, reused_records, removed_bytes, removed_records"
	err := s.each(ctx, windowQuery(cols, "build_cache_samples", false), []any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var b tsdb.BuildCacheSample
			var records, createdRecords, reusedRecords, removedRecords int64
			if err := rows.Scan(&b.Time, &b.AgentID, &b.TotalSize, &b.InUseSize, &b.ReclaimableSize, &records,
				&b.CreatedBytes, &createdRecords, &b.ReusedBytes, &reusedRecords, &b.RemovedBytes, &removedRecords); err != nil {
				return err
			}
			b.Records = int(records)
			b.CreatedRecords = int(createdRecords)
			b.ReusedRecords = int(reusedRecords)
			b.RemovedRecords = int(removedRecords)
			out = append(out, b)
			return nil
		})
	return out, err
}

// VolumeSamples returns volume samples in the window, oldest first.
func (s *Store) VolumeSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.VolumeSample, error) {
	var out []tsdb.VolumeSample
	err := s.each(ctx, windowQuery("time, agent_id, name, driver, mountpoint, size, ref_count, unused, used_by", "volume_samples", false),
		[]any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var v tsdb.VolumeSample
			if err := rows.Scan(&v.Time, &v.AgentID, &v.Name, &v.Driver, &v.Mountpoint, &v.Size, &v.RefCount, &v.Unused, &v.UsedBy); err != nil {
				return err
			}
			out = append(out, v)
			return nil
		})
	return out, err
}

// GPUSamples returns per-GPU samples in the window, oldest first.
func (s *Store) GPUSamples(ctx context.Context, agentID string, r tsdb.Range) ([]tsdb.GPUSample, error) {
	var out []tsdb.GPUSample
	cols := "time, agent_id, gpu_index, gpu_uuid, gpu_name, util_percent, memory_used, memory_total, temperature_c, power_w"
	err := s.each(ctx, windowQuery(cols, "gpu_samples", false), []any{agentID, r.From.UTC(), r.To.UTC()},
		func(rows driver.Rows) error {
			var g tsdb.GPUSample
			var idx int64
			if err := rows.Scan(&g.Time, &g.AgentID, &idx, &g.GPUUUID, &g.GPUName, &g.UtilPercent,
				&g.MemoryUsed, &g.MemoryTotal, &g.TemperatureC, &g.PowerW); err != nil {
				return err
			}
			g.GPUIndex = int(idx)
			out = append(out, g)
			return nil
		})
	return out, err
}

// RawMetrics serves the legacy metrics endpoints, newest first.
func (s *Store) RawMetrics(ctx context.Context, q tsdb.RawQuery) ([]tsdb.MetricPoint, error) {
	if q.Limit <= 0 {
		q.Limit = 1000
	}
	var where []string
	var args []any
	if q.AgentID != "" {
		where = append(where, "agent_id = ?")
		args = append(args, q.AgentID)
	}
	if q.ContainerID != "" {
		where = append(where, "container_id = ?")
		args = append(args, q.ContainerID)
	}
	if !q.From.IsZero() {
		where = append(where, "time >= ?")
		args = append(args, q.From.UTC())
	}
	if !q.To.IsZero() {
		where = append(where, "time <= ?")
		args = append(args, q.To.UTC())
	}
	sql := "SELECT time, agent_id, container_id, container_name, cpu_percent, memory_usage, memory_limit, memory_percent, network_rx, network_tx, block_read, block_write, pids FROM container_metrics"
	if len(where) > 0 {
		sql += " WHERE " + strings.Join(where, " AND ")
	}
	sql += " ORDER BY time DESC LIMIT ?"
	args = append(args, q.Limit)

	var out []tsdb.MetricPoint
	err := s.each(ctx, sql, args, func(rows driver.Rows) error {
		var m tsdb.MetricPoint
		if err := rows.Scan(&m.Time, &m.AgentID, &m.ContainerID, &m.ContainerName, &m.CPUPercent,
			&m.MemoryUsage, &m.MemoryLimit, &m.MemoryPercent, &m.NetworkRx, &m.NetworkTx,
			&m.BlockRead, &m.BlockWrite, &m.PIDs); err != nil {
			return err
		}
		out = append(out, m)
		return nil
	})
	return out, err
}
