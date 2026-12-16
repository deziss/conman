package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"conman-backend/internal/tsdb"
)

// family describes a numeric time table and its rollup shape. Raw tables store
// one value per column; rollup tables store samples plus avg/min/max per metric.
type family struct {
	table   string
	keys    []string // agent_id, plus container_id for the container family
	metrics []string
}

var families = []family{
	{table: "container_metrics", keys: []string{"agent_id", "container_id"}, metrics: tsdb.ContainerMetricKeys},
	{table: "host_samples", keys: []string{"agent_id"}, metrics: tsdb.HostMetricKeys},
	{table: "inventory_samples", keys: []string{"agent_id"}, metrics: tsdb.InventoryMetricKeys},
}

var rollupSources = []tsdb.Source{tsdb.Source5m, tsdb.Source1h}

func rollupTable(table string, src tsdb.Source) string {
	return table + "_" + string(src)
}

// createRollupTable creates a rollup table and its unique key.
func (s *Store) createRollupTable(ctx context.Context, fam family, src tsdb.Source) error {
	name := rollupTable(fam.table, src)
	cols := []string{"time " + s.timeType() + " NOT NULL"}
	for _, k := range fam.keys {
		cols = append(cols, k+" TEXT NOT NULL")
	}
	cols = append(cols, "samples "+s.intType()+" NOT NULL")
	for _, m := range fam.metrics {
		cols = append(cols, m+"_avg "+s.floatType(), m+"_min "+s.floatType(), m+"_max "+s.floatType())
	}
	ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", name, strings.Join(cols, ", "))
	if err := s.db.WithContext(ctx).Exec(ddl).Error; err != nil {
		return fmt.Errorf("tsdb: create %s: %w", name, err)
	}
	uniq := append(append([]string{}, fam.keys...), "time")
	ux := fmt.Sprintf("CREATE UNIQUE INDEX IF NOT EXISTS ux_%s ON %s (%s)", name, name, strings.Join(uniq, ", "))
	if err := s.db.WithContext(ctx).Exec(ux).Error; err != nil {
		return fmt.Errorf("tsdb: index %s: %w", name, err)
	}
	ix := fmt.Sprintf("CREATE INDEX IF NOT EXISTS ix_%s_agent_time ON %s (agent_id, time)", name, name)
	if err := s.db.WithContext(ctx).Exec(ix).Error; err != nil {
		return fmt.Errorf("tsdb: index %s: %w", name, err)
	}
	return nil
}

// srow is one source row, raw or rolled up, with weight = number of samples.
type srow struct {
	t    time.Time
	keys []string
	w    float64
	avg  []*float64
	min  []*float64
	max  []*float64
}

// fetch reads the rows of a family for an agent (and container, when given)
// in [r.From, r.To) from the table family named by src.
// fetchWindow reads rows in [r.From, r.To). An empty agentID reads every agent.
func (s *Store) fetchWindow(ctx context.Context, fam family, src tsdb.Source, agentID, containerID string, r tsdb.Range) ([]srow, error) {
	rollup := src != tsdb.SourceRaw
	table := fam.table
	if rollup {
		table = rollupTable(fam.table, src)
	}
	cols := []string{"time"}
	cols = append(cols, fam.keys...)
	n := len(fam.metrics)
	if rollup {
		cols = append(cols, "samples")
		for _, m := range fam.metrics {
			cols = append(cols, m+"_avg")
		}
		for _, m := range fam.metrics {
			cols = append(cols, m+"_min")
		}
		for _, m := range fam.metrics {
			cols = append(cols, m+"_max")
		}
	} else {
		cols = append(cols, fam.metrics...)
	}

	q := s.db.WithContext(ctx).Table(table).Select(strings.Join(cols, ", ")).
		Where("time >= ? AND time < ?", r.From.UTC(), r.To.UTC())
	if agentID != "" {
		q = q.Where("agent_id = ?", agentID)
	}
	if containerID != "" && len(fam.keys) > 1 {
		q = q.Where("container_id = ?", containerID)
	}
	q = q.Order("time ASC")

	rows, err := q.Rows()
	if err != nil {
		return nil, fmt.Errorf("tsdb: query %s: %w", table, err)
	}
	defer rows.Close()

	nvals := n
	if rollup {
		nvals = 3 * n
	}
	var out []srow
	for rows.Next() {
		var t time.Time
		keys := make([]sql.NullString, len(fam.keys))
		var samples sql.NullInt64
		vals := make([]sql.NullFloat64, nvals)
		dest := []any{&t}
		for i := range keys {
			dest = append(dest, &keys[i])
		}
		if rollup {
			dest = append(dest, &samples)
		}
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("tsdb: scan %s: %w", table, err)
		}
		row := srow{t: t, keys: make([]string, len(keys)), avg: make([]*float64, n), min: make([]*float64, n), max: make([]*float64, n)}
		for i := range keys {
			row.keys[i] = keys[i].String
		}
		if rollup {
			row.w = float64(samples.Int64)
		} else {
			row.w = 1
		}
		for i := 0; i < n; i++ {
			if rollup {
				row.avg[i] = nullable(vals[i])
				row.min[i] = nullable(vals[n+i])
				row.max[i] = nullable(vals[2*n+i])
			} else {
				row.avg[i] = nullable(vals[i])
				row.min[i] = row.avg[i]
				row.max[i] = row.avg[i]
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func nullable(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}

// bucketize averages rows into step-wide buckets aligned to the Unix epoch.
// Each metric is weighted by row sample count and skips null values.
func bucketize(rows []srow, metrics []string, step time.Duration) []tsdb.Point {
	secs := int64(step / time.Second)
	if secs < 1 {
		secs = 1
	}
	type bucket struct {
		sum []float64
		w   []float64
	}
	buckets := make(map[int64]*bucket)
	for _, r := range rows {
		key := (r.t.Unix() / secs) * secs
		b := buckets[key]
		if b == nil {
			b = &bucket{sum: make([]float64, len(metrics)), w: make([]float64, len(metrics))}
			buckets[key] = b
		}
		for i := range metrics {
			if r.avg[i] == nil {
				continue
			}
			b.sum[i] += *r.avg[i] * r.w
			b.w[i] += r.w
		}
	}
	keys := make([]int64, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]tsdb.Point, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		p := tsdb.Point{T: time.Unix(k, 0).UTC(), V: make(map[string]float64)}
		for i, m := range metrics {
			if b.w[i] > 0 {
				p.V[m] = b.sum[i] / b.w[i]
			}
		}
		out = append(out, p)
	}
	return out
}

// HostSeries returns host columns per bucket.
func (s *Store) HostSeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	fam := families[1]
	rows, err := s.fetchWindow(ctx, fam, p.Source, agentID, "", r)
	if err != nil {
		return nil, err
	}
	return bucketize(rows, fam.metrics, p.Step), nil
}

// InventorySeries returns inventory columns per bucket.
func (s *Store) InventorySeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	fam := families[2]
	rows, err := s.fetchWindow(ctx, fam, p.Source, agentID, "", r)
	if err != nil {
		return nil, err
	}
	return bucketize(rows, fam.metrics, p.Step), nil
}

// ContainerSeries returns container columns per bucket for one container.
func (s *Store) ContainerSeries(ctx context.Context, agentID, containerID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	fam := families[0]
	rows, err := s.fetchWindow(ctx, fam, p.Source, agentID, containerID, r)
	if err != nil {
		return nil, err
	}
	return bucketize(rows, fam.metrics, p.Step), nil
}

// ContainerNetSeries returns combined container network throughput per bucket:
// each container's rate is averaged within the bucket, then the per-container
// values are summed, so the result is the host's total container traffic
// rather than an average per container.
func (s *Store) ContainerNetSeries(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.Point, error) {
	fam := families[0]
	rows, err := s.fetchWindow(ctx, fam, p.Source, agentID, "", r)
	if err != nil {
		return nil, err
	}
	rxIdx, txIdx := -1, -1
	for i, m := range fam.metrics {
		switch m {
		case "net_rx_rate":
			rxIdx = i
		case "net_tx_rate":
			txIdx = i
		}
	}
	if rxIdx < 0 || txIdx < 0 {
		return nil, fmt.Errorf("tsdb: container net metrics missing")
	}

	secs := int64(p.Step / time.Second)
	if secs < 1 {
		secs = 1
	}
	type cacc struct {
		sum, w []float64
	}
	type bacc struct {
		byCID map[string]*cacc
		order []string
	}
	buckets := make(map[int64]*bacc)
	var keys []int64
	for _, row := range rows {
		key := (row.t.Unix() / secs) * secs
		b := buckets[key]
		if b == nil {
			b = &bacc{byCID: map[string]*cacc{}}
			buckets[key] = b
			keys = append(keys, key)
		}
		cid := ""
		if len(row.keys) > 1 {
			cid = row.keys[1]
		}
		c := b.byCID[cid]
		if c == nil {
			c = &cacc{sum: make([]float64, len(fam.metrics)), w: make([]float64, len(fam.metrics))}
			b.byCID[cid] = c
			b.order = append(b.order, cid)
		}
		for i := range fam.metrics {
			if row.avg[i] == nil {
				continue
			}
			c.sum[i] += *row.avg[i] * row.w
			c.w[i] += row.w
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	out := make([]tsdb.Point, 0, len(keys))
	for _, k := range keys {
		b := buckets[k]
		v := make(map[string]float64, 2)
		var sumRx, sumTx float64
		var hasRx, hasTx bool
		for _, cid := range b.order {
			c := b.byCID[cid]
			if c.w[rxIdx] > 0 {
				sumRx += c.sum[rxIdx] / c.w[rxIdx]
				hasRx = true
			}
			if c.w[txIdx] > 0 {
				sumTx += c.sum[txIdx] / c.w[txIdx]
				hasTx = true
			}
		}
		if hasRx {
			v["net_rx_rate"] = sumRx
		}
		if hasTx {
			v["net_tx_rate"] = sumTx
		}
		if len(v) == 0 {
			continue
		}
		out = append(out, tsdb.Point{T: time.Unix(k, 0).UTC(), V: v})
	}
	return out, nil
}

// ContainerSummary aggregates each container over the window: sample-weighted
// average, plus min and max across the window.
func (s *Store) ContainerSummary(ctx context.Context, agentID string, r tsdb.Range, p tsdb.Plan) ([]tsdb.ContainerSummaryRow, error) {
	fam := families[0]
	rows, err := s.fetchWindow(ctx, fam, p.Source, agentID, "", r)
	if err != nil {
		return nil, err
	}

	names, err := s.containerNames(ctx, agentID, r)
	if err != nil {
		return nil, err
	}

	type acc struct {
		samples float64
		sum, w  []float64
		min     []float64
		max     []float64
		has     []bool
	}
	n := len(fam.metrics)
	byID := make(map[string]*acc)
	var order []string
	for _, row := range rows {
		id := row.keys[1]
		a := byID[id]
		if a == nil {
			a = &acc{sum: make([]float64, n), w: make([]float64, n), min: make([]float64, n), max: make([]float64, n), has: make([]bool, n)}
			byID[id] = a
			order = append(order, id)
		}
		a.samples += row.w
		for i := 0; i < n; i++ {
			if row.avg[i] == nil {
				continue
			}
			a.sum[i] += *row.avg[i] * row.w
			a.w[i] += row.w
			lo, hi := *row.min[i], *row.max[i]
			if !a.has[i] || lo < a.min[i] {
				a.min[i] = lo
			}
			if !a.has[i] || hi > a.max[i] {
				a.max[i] = hi
			}
			a.has[i] = true
		}
	}
	sort.Strings(order)
	out := make([]tsdb.ContainerSummaryRow, 0, len(order))
	for _, id := range order {
		a := byID[id]
		row := tsdb.ContainerSummaryRow{
			ContainerID: id, ContainerName: names[id], Samples: int64(a.samples),
			Metrics: make(map[string]tsdb.Agg, n),
		}
		for i, m := range fam.metrics {
			if !a.has[i] {
				row.Metrics[m] = tsdb.Agg{}
				continue
			}
			row.Metrics[m] = tsdb.Agg{Avg: a.sum[i] / a.w[i], Min: a.min[i], Max: a.max[i], Valid: true}
		}
		out = append(out, row)
	}
	return out, nil
}

// containerNames returns the latest known name per container from raw samples.
// Names are only available inside raw retention; callers fall back to the live
// state for anything missing.
func (s *Store) containerNames(ctx context.Context, agentID string, r tsdb.Range) (map[string]string, error) {
	type row struct {
		ContainerID   string
		ContainerName string
	}
	var rows []row
	err := s.db.WithContext(ctx).Table("container_metrics").
		Select("container_id, MAX(container_name) AS container_name").
		Where("agent_id = ? AND time >= ? AND time < ?", agentID, r.From.UTC(), r.To.UTC()).
		Group("container_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, x := range rows {
		out[x.ContainerID] = x.ContainerName
	}
	return out, nil
}
