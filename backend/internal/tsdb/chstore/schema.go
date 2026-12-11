package chstore

import (
	"fmt"
	"strings"
	"time"

	"conman-backend/internal/tsdb"
)

// Engine names used in table definitions.
const (
	engineMerge     = "MergeTree"
	engineReplacing = "ReplacingMergeTree"
	engineAggregate = "AggregatingMergeTree"
)

// rollupSteps are the bucket widths of the rollup tables, in seconds.
var rollupSteps = []struct {
	src  tsdb.Source
	secs int64
}{
	{tsdb.Source5m, 300},
	{tsdb.Source1h, 3600},
}

// colDef is one column of a table: name and ClickHouse type.
type colDef struct {
	name string
	typ  string
}

// tableSpec describes one raw table. Replacing tables dedupe on their ORDER BY
// key on merge; reads of them use FINAL.
type tableSpec struct {
	name    string
	engine  string
	cols    []colDef
	orderBy []string
	// ttl selects the retention tier: "raw", "5m" or "1h". Empty means no TTL.
	ttl string
}

// Family describes a numeric table and its rollup shape. Keys are the grouping
// columns in addition to agent_id-first ordering; metrics are the numeric
// columns that get sum/count/min/max rollups. Every metric name is also the
// raw column name.
type family struct {
	table   string
	keys    []string // includes agent_id; container family adds container_id
	metrics []string
}

var families = []family{
	{table: "container_metrics", keys: []string{"agent_id", "container_id"}, metrics: tsdb.ContainerMetricKeys},
	{table: "host_samples", keys: []string{"agent_id"}, metrics: tsdb.HostMetricKeys},
	{table: "inventory_samples", keys: []string{"agent_id"}, metrics: tsdb.InventoryMetricKeys},
}

// Table names. The family tables are the raw tables; rollup tables are
// <family>_5m and <family>_1h; materialized views feeding them are <family>_<tier>_mv.
func rollupTable(table string, src tsdb.Source) string { return table + "_" + string(src) }

func rollupView(table string, src tsdb.Source) string { return table + "_" + string(src) + "_mv" }

// ttlSeconds returns the TTL clause for a tier, or "" when the tier is unset.
func ttlClause(timeCol, tier string, ret tsdb.Retention) string {
	var d time.Duration
	switch tier {
	case "raw":
		d = ret.Raw
	case "5m":
		d = ret.FiveMinute
	case "1h":
		d = ret.Hourly
	}
	if d <= 0 {
		return ""
	}
	return fmt.Sprintf("TTL %s + toIntervalSecond(%d)", timeCol, int64(d/time.Second))
}

// rawTables lists every raw table with its columns, ordering and retention tier.
// Metric columns used by the rollups keep their metric key as the name.
func rawTables() []tableSpec {
	ts := func(name string) []colDef { return []colDef{{"time", "DateTime64(6, 'UTC')"}, {"agent_id", "String"}} }
	nullF := "Nullable(Float64)"
	var hostCols []colDef
	hostCols = append(hostCols, ts("host_samples")...)
	for _, m := range tsdb.HostMetricKeys {
		hostCols = append(hostCols, colDef{m, nullF})
	}
	var invCols []colDef
	invCols = append(invCols, ts("inventory_samples")...)
	for _, m := range tsdb.InventoryMetricKeys {
		invCols = append(invCols, colDef{m, "Int64"})
	}
	return []tableSpec{
		{name: "container_metrics", engine: engineMerge, orderBy: []string{"agent_id", "container_id", "time"}, ttl: "raw",
			cols: append(ts("container_metrics"),
				colDef{"container_id", "String"}, colDef{"container_name", "String"},
				colDef{"cpu_percent", "Float64"}, colDef{"memory_usage", "UInt64"}, colDef{"memory_limit", "UInt64"},
				colDef{"memory_percent", "Float64"}, colDef{"network_rx", "UInt64"}, colDef{"network_tx", "UInt64"},
				colDef{"block_read", "UInt64"}, colDef{"block_write", "UInt64"}, colDef{"pids", "UInt64"},
				colDef{"net_rx_rate", nullF}, colDef{"net_tx_rate", nullF},
				colDef{"blk_read_rate", nullF}, colDef{"blk_write_rate", nullF},
				colDef{"gpu_percent", nullF}, colDef{"gpu_memory_used", nullF})},
		{name: "container_state_samples", engine: engineReplacing, orderBy: []string{"agent_id", "container_id", "time"}, ttl: "raw",
			cols: append(ts("container_state_samples"),
				colDef{"container_id", "String"}, colDef{"container_name", "String"}, colDef{"image", "String"},
				colDef{"state", "String"}, colDef{"health", "String"}, colDef{"restart_count", "Int64"},
				colDef{"started_at", "Nullable(DateTime64(6, 'UTC'))"}, colDef{"exit_code", "Int64"},
				colDef{"oom_killed", "Bool"})},
		{name: "host_samples", engine: engineMerge, orderBy: []string{"agent_id", "time"}, ttl: "raw", cols: hostCols},
		{name: "gpu_samples", engine: engineMerge, orderBy: []string{"agent_id", "time", "gpu_index"}, ttl: "raw",
			cols: append(ts("gpu_samples"),
				colDef{"gpu_index", "Int64"}, colDef{"gpu_uuid", "String"}, colDef{"gpu_name", "String"},
				colDef{"util_percent", "Float64"}, colDef{"memory_used", "Float64"}, colDef{"memory_total", "Float64"},
				colDef{"temperature_c", "Float64"}, colDef{"power_w", "Float64"})},
		{name: "inventory_samples", engine: engineReplacing, orderBy: []string{"agent_id", "time"}, ttl: "raw", cols: invCols},
		{name: "volume_samples", engine: engineMerge, orderBy: []string{"agent_id", "time", "name"}, ttl: "5m",
			cols: append(ts("volume_samples"),
				colDef{"name", "String"}, colDef{"driver", "String"}, colDef{"mountpoint", "String"},
				colDef{"size", "Int64"}, colDef{"ref_count", "Int64"}, colDef{"unused", "Bool"}, colDef{"used_by", "String"})},
		{name: "image_events", engine: engineReplacing, orderBy: []string{"agent_id", "image_id", "action", "time"}, ttl: "1h",
			cols: append(ts("image_events"),
				colDef{"image_id", "String"}, colDef{"action", "String"}, colDef{"ref", "String"},
				colDef{"size", "Int64"}, colDef{"reclaimed", "Int64"})},
		{name: "build_cache_samples", engine: engineMerge, orderBy: []string{"agent_id", "time"}, ttl: "1h",
			cols: append(ts("build_cache_samples"),
				colDef{"total_size", "Int64"}, colDef{"in_use_size", "Int64"}, colDef{"reclaimable_size", "Int64"},
				colDef{"records", "Int64"}, colDef{"created_bytes", "Int64"}, colDef{"created_records", "Int64"},
				colDef{"reused_bytes", "Int64"}, colDef{"reused_records", "Int64"},
				colDef{"removed_bytes", "Int64"}, colDef{"removed_records", "Int64"})},
		{name: "container_events", engine: engineReplacing, orderBy: []string{"agent_id", "container_id", "action", "time"}, ttl: "1h",
			cols: append(ts("container_events"),
				colDef{"container_id", "String"}, colDef{"action", "String"}, colDef{"container_name", "String"},
				colDef{"exit_code", "Int64"}, colDef{"health", "String"})},
	}
}

// createTableDDL renders CREATE TABLE for a raw table.
func createTableDDL(t tableSpec, ret tsdb.Retention) string {
	cols := make([]string, len(t.cols))
	for i, c := range t.cols {
		cols[i] = c.name + " " + c.typ
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE IF NOT EXISTS %s (%s) ENGINE = %s ORDER BY (%s) PARTITION BY toYYYYMM(time)",
		t.name, strings.Join(cols, ", "), t.engine, strings.Join(t.orderBy, ", "))
	if ttl := ttlClause("time", t.ttl, ret); ttl != "" {
		b.WriteString(" " + ttl)
	}
	return b.String()
}

// rollupCols returns the columns of a rollup table for a family: keys, bucket,
// sample count and per-metric sum, non-null count, min and max.
func rollupCols(fam family) []colDef {
	cols := make([]colDef, 0, len(fam.keys)+1+1+4*len(fam.metrics))
	for _, k := range fam.keys {
		cols = append(cols, colDef{k, "String"})
	}
	cols = append(cols, colDef{"bucket", "DateTime('UTC')"}, colDef{"samples", "SimpleAggregateFunction(sum, UInt64)"})
	for _, m := range fam.metrics {
		cols = append(cols,
			colDef{m + "_sum", "SimpleAggregateFunction(sum, Float64)"},
			colDef{m + "_n", "SimpleAggregateFunction(sum, UInt64)"},
			colDef{m + "_min", "SimpleAggregateFunction(min, Float64)"},
			colDef{m + "_max", "SimpleAggregateFunction(max, Float64)"},
		)
	}
	return cols
}

// createRollupDDL renders CREATE TABLE for a rollup table.
func createRollupDDL(fam family, src tsdb.Source, ret tsdb.Retention) string {
	cols := rollupCols(fam)
	defs := make([]string, len(cols))
	for i, c := range cols {
		defs[i] = c.name + " " + c.typ
	}
	order := append(append([]string{}, fam.keys...), "bucket")
	tier := string(src)
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE IF NOT EXISTS %s (%s) ENGINE = %s ORDER BY (%s) PARTITION BY toYYYYMM(bucket)",
		rollupTable(fam.table, src), strings.Join(defs, ", "), engineAggregate, strings.Join(order, ", "))
	if ttl := ttlClause("bucket", tier, ret); ttl != "" {
		b.WriteString(" " + ttl)
	}
	return b.String()
}

// rawMetricExpr is the metric value as a nullable float. Every metric key is
// also a raw column name, so this works for Float64, UInt64, Int64 and nullable
// columns alike.
func rawMetricExpr(m string) string {
	return "CAST(" + m + " AS Nullable(Float64))"
}

// rawAggExprs are the rollup aggregates over raw rows, one set per metric,
// aliased <m>_sum, <m>_n, <m>_min, <m>_max. Null values are skipped.
func rawAggExprs(metrics []string) []string {
	out := make([]string, 0, 4*len(metrics))
	for _, m := range metrics {
		e := rawMetricExpr(m)
		out = append(out,
			fmt.Sprintf("sum(ifNull(%s, 0)) AS %s_sum", e, m),
			fmt.Sprintf("sum(toUInt64(isNotNull(%s))) AS %s_n", e, m),
			fmt.Sprintf("minIf(assumeNotNull(%s), isNotNull(%s)) AS %s_min", e, e, m),
			fmt.Sprintf("maxIf(assumeNotNull(%s), isNotNull(%s)) AS %s_max", e, e, m),
		)
	}
	return out
}

// createViewDDL renders the materialized view that feeds a rollup table from
// the raw family table on insert.
func createViewDDL(fam family, src tsdb.Source) string {
	var secs int64
	for _, rs := range rollupSteps {
		if rs.src == src {
			secs = rs.secs
		}
	}
	bucket := fmt.Sprintf("toDateTime(intDiv(toUnixTimestamp(time), %d) * %d, 'UTC')", secs, secs)
	sel := append([]string{}, fam.keys...)
	sel = append(sel, bucket+" AS bucket", "count() AS samples")
	sel = append(sel, rawAggExprs(fam.metrics)...)
	groupBy := append(append([]string{}, fam.keys...), "bucket")
	return fmt.Sprintf("CREATE MATERIALIZED VIEW IF NOT EXISTS %s TO %s AS SELECT %s FROM %s GROUP BY %s",
		rollupView(fam.table, src), rollupTable(fam.table, src),
		strings.Join(sel, ", "), fam.table, strings.Join(groupBy, ", "))
}

// allTableNames lists every table that carries agent_id, for DeleteAgent and
// retention.
func allTableNames() []string {
	var out []string
	for _, t := range rawTables() {
		out = append(out, t.name)
	}
	for _, fam := range families {
		for _, rs := range rollupSteps {
			out = append(out, rollupTable(fam.table, rs.src))
		}
	}
	return out
}

// retentionRule maps a table to the retention tier that bounds it and to the
// column holding its timestamp (time for raw tables, bucket for rollups).
type retentionRule struct {
	table   string
	tier    string
	timeCol string
}

func retentionRules() []retentionRule {
	var out []retentionRule
	for _, t := range rawTables() {
		out = append(out, retentionRule{t.name, t.ttl, "time"})
	}
	for _, fam := range families {
		for _, rs := range rollupSteps {
			out = append(out, retentionRule{rollupTable(fam.table, rs.src), string(rs.src), "bucket"})
		}
	}
	return out
}

// retentionCutoff returns the timestamp below which rows of a tier are deleted,
// or false when the tier has no retention.
func retentionCutoff(tier string, ret tsdb.Retention, now time.Time) (time.Time, bool) {
	var d time.Duration
	switch tier {
	case "raw":
		d = ret.Raw
	case "5m":
		d = ret.FiveMinute
	case "1h":
		d = ret.Hourly
	}
	if d <= 0 {
		return time.Time{}, false
	}
	return now.Add(-d).UTC(), true
}
