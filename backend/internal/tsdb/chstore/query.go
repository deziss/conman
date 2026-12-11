package chstore

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"conman-backend/internal/tsdb"
)

// aggSpec describes one grouped aggregation over a raw or rollup table.
//
// The query returns one row per (bucket, container) group with, per metric,
// the sum of values, the number of non-null values, and the min and max. Averages
// are computed in Go as sum/n, so raw and rollup sources share one result shape
// and rollup rows are combined exactly.
type aggSpec struct {
	table       string   // raw family table or rollup table
	rollup      bool     // true when table is a rollup table
	final       bool     // ReplacingMergeTree: read with FINAL to dedupe
	metrics     []string // metric keys
	step        int64    // bucket width in seconds; 0 means no bucketing
	byContainer bool     // group by container_id
	withCID     bool     // filter on a single container_id
}

// timeCol is the column the window filters on.
func (a aggSpec) timeCol() string {
	if a.rollup {
		return "bucket"
	}
	return "time"
}

// buildAggSQL renders the grouped aggregation. Placeholders are, in order:
// agent_id, from, to, and container_id when withCID is set.
func buildAggSQL(a aggSpec) string {
	tc := a.timeCol()
	sel := []string{}
	if a.step > 0 {
		sel = append(sel, fmt.Sprintf("toInt64(intDiv(toUnixTimestamp(%s), %d) * %d) AS b", tc, a.step, a.step))
	} else {
		sel = append(sel, "toInt64(0) AS b")
	}
	if a.byContainer {
		sel = append(sel, "container_id AS cid")
	} else {
		sel = append(sel, "'' AS cid")
	}
	if a.rollup {
		sel = append(sel, "sum(samples) AS smp")
	} else {
		sel = append(sel, "count() AS smp")
	}
	for _, m := range a.metrics {
		if a.rollup {
			sel = append(sel,
				fmt.Sprintf("sum(%s_sum) AS s_%s", m, m),
				fmt.Sprintf("sum(%s_n) AS n_%s", m, m),
				fmt.Sprintf("minIf(%s_min, %s_n > 0) AS lo_%s", m, m, m),
				fmt.Sprintf("maxIf(%s_max, %s_n > 0) AS hi_%s", m, m, m),
			)
		} else {
			e := rawMetricExpr(m)
			sel = append(sel,
				fmt.Sprintf("sum(ifNull(%s, 0)) AS s_%s", e, m),
				fmt.Sprintf("sum(toUInt64(isNotNull(%s))) AS n_%s", e, m),
				fmt.Sprintf("minIf(assumeNotNull(%s), isNotNull(%s)) AS lo_%s", e, e, m),
				fmt.Sprintf("maxIf(assumeNotNull(%s), isNotNull(%s)) AS hi_%s", e, e, m),
			)
		}
	}

	from := a.table
	if a.final {
		from += " FINAL"
	}
	where := fmt.Sprintf("agent_id = ? AND %s >= ? AND %s < ?", tc, tc)
	if a.withCID {
		where += " AND container_id = ?"
	}

	var groups []string
	if a.step > 0 {
		groups = append(groups, "b")
	}
	if a.byContainer {
		groups = append(groups, "cid")
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s", strings.Join(sel, ", "), from, where)
	if len(groups) > 0 {
		q += " GROUP BY " + strings.Join(groups, ", ")
		q += " ORDER BY " + strings.Join(groups, ", ")
	}
	return q
}

// metricAgg is the scanned aggregate of one metric in one group.
type metricAgg struct {
	sum float64
	n   uint64
	lo  float64
	hi  float64
}

// aggRow is one scanned group.
type aggRow struct {
	bucket  int64
	cid     string
	samples uint64
	m       []metricAgg
}

// scanDests returns Scan destinations for a row with n metrics, in the column
// order produced by buildAggSQL.
func scanDests(r *aggRow) []any {
	dest := []any{&r.bucket, &r.cid, &r.samples}
	for i := range r.m {
		dest = append(dest, &r.m[i].sum, &r.m[i].n, &r.m[i].lo, &r.m[i].hi)
	}
	return dest
}

// foldSeries turns bucket rows into points. A bucket appears when it has rows;
// a metric is set only when it had non-null values.
func foldSeries(rows []aggRow, metrics []string) []tsdb.Point {
	out := make([]tsdb.Point, 0, len(rows))
	for _, r := range rows {
		if r.samples == 0 {
			continue
		}
		p := tsdb.Point{T: time.Unix(r.bucket, 0).UTC(), V: make(map[string]float64)}
		for i, m := range metrics {
			if r.m[i].n > 0 {
				p.V[m] = r.m[i].sum / float64(r.m[i].n)
			}
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T.Before(out[j].T) })
	return out
}

// foldSummary turns per-container rows into summaries, sorted by container id.
// names supplies display names from raw samples.
func foldSummary(rows []aggRow, metrics []string, names map[string]string) []tsdb.ContainerSummaryRow {
	out := make([]tsdb.ContainerSummaryRow, 0, len(rows))
	for _, r := range rows {
		if r.samples == 0 {
			continue
		}
		row := tsdb.ContainerSummaryRow{
			ContainerID:   r.cid,
			ContainerName: names[r.cid],
			Samples:       int64(r.samples),
			Metrics:       make(map[string]tsdb.Agg, len(metrics)),
		}
		for i, m := range metrics {
			ma := r.m[i]
			if ma.n == 0 {
				row.Metrics[m] = tsdb.Agg{}
				continue
			}
			row.Metrics[m] = tsdb.Agg{Avg: ma.sum / float64(ma.n), Min: ma.lo, Max: ma.hi, Valid: true}
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ContainerID < out[j].ContainerID })
	return out
}

// sourceTable returns the table and rollup flag for a family read at a source.
func sourceTable(fam family, src tsdb.Source) (string, bool) {
	if src == tsdb.SourceRaw {
		return fam.table, false
	}
	return rollupTable(fam.table, src), true
}
