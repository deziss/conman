package chstore

import (
	"strings"
	"testing"
	"time"

	"conman-backend/internal/tsdb"

	"github.com/ClickHouse/clickhouse-go/v2"
)

var testRet = tsdb.Retention{Raw: 7 * 24 * time.Hour, FiveMinute: 90 * 24 * time.Hour, Hourly: 400 * 24 * time.Hour}

func TestRowKeysMatchColumns(t *testing.T) {
	now := time.Now().UTC()
	cases := map[string][]map[string]any{
		"container_metrics":       containerRows([]tsdb.ContainerSample{{Time: now}}),
		"container_state_samples": stateRows([]tsdb.ContainerStateSample{{Time: now}}),
		"host_samples":            hostRows([]tsdb.HostSample{{Time: now}}),
		"gpu_samples":             gpuRows([]tsdb.GPUSample{{Time: now}}),
		"inventory_samples":       inventoryRows([]tsdb.InventorySample{{Time: now}}),
		"volume_samples":          volumeRows([]tsdb.VolumeSample{{Time: now}}),
		"image_events":            imageEventRows([]tsdb.ImageEvent{{Time: now}}),
		"build_cache_samples":     buildCacheRows([]tsdb.BuildCacheSample{{Time: now}}),
		"container_events":        containerEventRows([]tsdb.ContainerEventRow{{Time: now}}),
	}
	for table, rows := range cases {
		if len(rows) != 1 {
			t.Fatalf("%s: got %d rows", table, len(rows))
		}
		cols := columnNames(table)
		if cols == nil {
			t.Fatalf("%s: no table spec", table)
		}
		if len(cols) != len(rows[0]) {
			t.Errorf("%s: %d columns but row map has %d keys", table, len(cols), len(rows[0]))
		}
		for _, c := range cols {
			if _, ok := rows[0][c]; !ok {
				t.Errorf("%s: column %s missing from row map", table, c)
			}
		}
	}
}

func TestCreateTableDDLTTLPerTier(t *testing.T) {
	for _, spec := range rawTables() {
		ddl := createTableDDL(spec, testRet)
		if !strings.Contains(ddl, "ENGINE = "+spec.engine) {
			t.Errorf("%s: engine missing in %q", spec.name, ddl)
		}
		if spec.engine == engineReplacing && !strings.Contains(ddl, "ReplacingMergeTree") {
			t.Errorf("%s: want ReplacingMergeTree", spec.name)
		}
		if !strings.Contains(ddl, "TTL time + toIntervalSecond(") {
			t.Errorf("%s: TTL missing", spec.name)
		}
	}
	// Volume samples follow the 5-minute tier (90d), like sqlstore.
	var vol tableSpec
	for _, s := range rawTables() {
		if s.name == "volume_samples" {
			vol = s
		}
	}
	if !strings.Contains(createTableDDL(vol, testRet), "toIntervalSecond(7776000)") {
		t.Errorf("volume_samples TTL should be the 5m retention (90d)")
	}
	// No retention configured means no TTL clause.
	if strings.Contains(createTableDDL(rawTables()[0], tsdb.Retention{}), "TTL") {
		t.Errorf("zero retention must not add TTL")
	}
}

func TestRollupDDLAndView(t *testing.T) {
	fam := families[0]
	ddl := createRollupDDL(fam, tsdb.Source5m, testRet)
	for _, want := range []string{
		"container_metrics_5m", "ENGINE = AggregatingMergeTree",
		"ORDER BY (agent_id, container_id, bucket)", "cpu_percent_sum SimpleAggregateFunction(sum, Float64)",
		"cpu_percent_n SimpleAggregateFunction(sum, UInt64)", "cpu_percent_min SimpleAggregateFunction(min, Float64)",
		"cpu_percent_max SimpleAggregateFunction(max, Float64)", "TTL bucket + toIntervalSecond(7776000)",
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("rollup DDL missing %q:\n%s", want, ddl)
		}
	}
	view := createViewDDL(fam, tsdb.Source1h)
	for _, want := range []string{
		"CREATE MATERIALIZED VIEW IF NOT EXISTS container_metrics_1h_mv TO container_metrics_1h",
		"intDiv(toUnixTimestamp(time), 3600) * 3600",
		"count() AS samples", "minIf(assumeNotNull(CAST(cpu_percent AS Nullable(Float64))), isNotNull(CAST(cpu_percent AS Nullable(Float64)))) AS cpu_percent_min",
		"GROUP BY agent_id, container_id, bucket",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("view DDL missing %q:\n%s", want, view)
		}
	}
}

func TestBuildAggSQLPlaceholdersAndShape(t *testing.T) {
	raw := buildAggSQL(aggSpec{table: "host_samples", metrics: tsdb.HostMetricKeys, step: 60})
	if strings.Count(raw, "?") != 3 {
		t.Errorf("raw series placeholders = %d, want 3", strings.Count(raw, "?"))
	}
	if !strings.Contains(raw, "GROUP BY b ORDER BY b") || strings.Contains(raw, "FINAL") {
		t.Errorf("raw series shape wrong: %s", raw)
	}
	if !strings.Contains(raw, "intDiv(toUnixTimestamp(time), 60) * 60") {
		t.Errorf("raw bucket expression wrong: %s", raw)
	}

	roll := buildAggSQL(aggSpec{table: "container_metrics_5m", rollup: true, metrics: tsdb.ContainerMetricKeys,
		step: 300, byContainer: true, withCID: true})
	if strings.Count(roll, "?") != 4 {
		t.Errorf("container rollup placeholders = %d, want 4", strings.Count(roll, "?"))
	}
	for _, want := range []string{"sum(cpu_percent_n) AS n_cpu_percent", "minIf(cpu_percent_min, cpu_percent_n > 0) AS lo_cpu_percent",
		"toUnixTimestamp(bucket)", "bucket >= ?", "container_id = ?", "GROUP BY b, cid"} {
		if !strings.Contains(roll, want) {
			t.Errorf("rollup query missing %q: %s", want, roll)
		}
	}

	inv := buildAggSQL(aggSpec{table: "inventory_samples", final: true, metrics: tsdb.InventoryMetricKeys, step: 10})
	if !strings.Contains(inv, "FROM inventory_samples FINAL") {
		t.Errorf("replacing table must read FINAL: %s", inv)
	}

	sum := buildAggSQL(aggSpec{table: "container_metrics", metrics: tsdb.ContainerMetricKeys, byContainer: true})
	if !strings.Contains(sum, "GROUP BY cid") || strings.Contains(sum, "GROUP BY b") {
		t.Errorf("summary must group by container only: %s", sum)
	}
}

func TestScanDestsMatchSelectWidth(t *testing.T) {
	r := aggRow{m: make([]metricAgg, len(tsdb.ContainerMetricKeys))}
	want := 3 + 4*len(tsdb.ContainerMetricKeys)
	if got := len(scanDests(&r)); got != want {
		t.Fatalf("scan destinations = %d, want %d", got, want)
	}
	sql := buildAggSQL(aggSpec{table: "container_metrics", metrics: tsdb.ContainerMetricKeys, step: 10})
	selectList := sql[len("SELECT "):strings.Index(sql, " FROM ")]
	for _, p := range []string{"AS s_", "AS n_", "AS lo_", "AS hi_"} {
		if n := strings.Count(selectList, p); n != len(tsdb.ContainerMetricKeys) {
			t.Fatalf("%s aliases = %d, want %d", p, n, len(tsdb.ContainerMetricKeys))
		}
	}
}

func TestFoldSeriesWeightsAndSkipsNulls(t *testing.T) {
	metrics := []string{"cpu_percent", "gpu_util"}
	rows := []aggRow{
		{bucket: 600, samples: 3, m: []metricAgg{{sum: 30, n: 3, lo: 5, hi: 15}, {}}},
		{bucket: 0, samples: 2, m: []metricAgg{{sum: 10, n: 2, lo: 4, hi: 6}, {sum: 0, n: 0}}},
		{bucket: 300, samples: 0},
	}
	pts := foldSeries(rows, metrics)
	if len(pts) != 2 {
		t.Fatalf("points = %d, want 2 (empty bucket dropped)", len(pts))
	}
	if pts[0].T.Unix() != 0 || pts[0].V["cpu_percent"] != 5 {
		t.Errorf("first point = %+v, want t=0 cpu 5", pts[0])
	}
	if _, ok := pts[0].V["gpu_util"]; ok {
		t.Errorf("gpu_util must be absent without non-null values")
	}
	if pts[1].V["cpu_percent"] != 10 {
		t.Errorf("second point cpu = %v, want 10", pts[1].V["cpu_percent"])
	}
}

func TestFoldSummaryAggregates(t *testing.T) {
	metrics := []string{"cpu_percent", "gpu_percent"}
	rows := []aggRow{
		{cid: "b", samples: 4, m: []metricAgg{{sum: 10, n: 4, lo: 1, hi: 4}, {}}},
		{cid: "a", samples: 2, m: []metricAgg{{sum: 6, n: 2, lo: 2, hi: 4}, {sum: 0, n: 0}}},
	}
	out := foldSummary(rows, metrics, map[string]string{"a": "web"})
	if len(out) != 2 || out[0].ContainerID != "a" || out[0].ContainerName != "web" {
		t.Fatalf("summary order/name wrong: %+v", out)
	}
	cpu := out[0].Metrics["cpu_percent"]
	if !cpu.Valid || cpu.Avg != 3 || cpu.Min != 2 || cpu.Max != 4 || out[0].Samples != 2 {
		t.Errorf("cpu agg = %+v samples=%d", cpu, out[0].Samples)
	}
	if out[0].Metrics["gpu_percent"].Valid {
		t.Errorf("gpu must be invalid without values")
	}
}

func TestRetentionCutoff(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c, ok := retentionCutoff("raw", testRet, now)
	if !ok || !c.Equal(now.Add(-7*24*time.Hour)) {
		t.Errorf("raw cutoff = %v %v", c, ok)
	}
	if _, ok := retentionCutoff("raw", tsdb.Retention{}, now); ok {
		t.Errorf("zero retention must not produce a cutoff")
	}
}

func TestRetentionRulesUseBucketForRollups(t *testing.T) {
	for _, r := range retentionRules() {
		isRollup := strings.HasSuffix(r.table, "_5m") || strings.HasSuffix(r.table, "_1h")
		if isRollup && r.timeCol != "bucket" {
			t.Errorf("%s: rollup should filter on bucket", r.table)
		}
		if !isRollup && r.timeCol != "time" {
			t.Errorf("%s: raw table should filter on time", r.table)
		}
	}
}

func TestAllTableNamesCoverRollups(t *testing.T) {
	names := allTableNames()
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	for _, want := range []string{"container_metrics", "container_metrics_5m", "host_samples_1h", "inventory_samples_5m", "container_events"} {
		if !seen[want] {
			t.Errorf("allTableNames missing %s", want)
		}
	}
}

func TestDSNParses(t *testing.T) {
	opts, err := clickhouse.ParseDSN("clickhouse://conman:secret@clickhouse:9000/conman")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Auth.Database != "conman" || opts.Auth.Username != "conman" {
		t.Fatalf("parsed auth = %+v", opts.Auth)
	}
}
