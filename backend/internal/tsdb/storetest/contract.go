// Package storetest is the contract suite every tsdb.Store implementation must
// pass. Backends call Run from their own tests with a factory that returns a
// fresh, initialised store. The store must be configured with the default
// retention (raw 7d, 5m 90d, 1h 400d).
package storetest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"conman-backend/internal/tsdb"
)

// Run executes the contract against stores produced by open.
func Run(t *testing.T, open func(t *testing.T) tsdb.Store) {
	t.Helper()
	cases := []struct {
		name string
		fn   func(t *testing.T, s tsdb.Store)
	}{
		{"HostSeriesAverages", testHostSeries},
		{"ContainerSummaryAndStates", testContainerSummaryAndStates},
		{"ContainerNetSeriesSumsPerBucket", testContainerNetSeries},
		{"UniqueTablesIgnoreDuplicates", testUniqueDuplicates},
		{"EventsRoundTripOrdered", testEventsRoundTrip},
		{"RollupMatchesRaw", testRollupMatchesRaw},
		{"RetentionDeletesRaw", testRetention},
		{"RawMetricsNewestFirst", testRawMetrics},
		{"DeleteAgentRemovesRows", testDeleteAgent},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			t.Cleanup(func() { _ = s.Close() })
			c.fn(t, s)
		})
	}
}

// base is the start of the test data: a whole hour, two hours in the past, so
// the rollup job (which only covers complete buckets) sees it.
func base() time.Time {
	return time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Hour)
}

func newAgent(t *testing.T) string {
	return fmt.Sprintf("agent-%s-%d", t.Name(), time.Now().UnixNano())
}

func ctx() context.Context { return context.Background() }

func hostRow(agent string, at time.Time, cpu float64) tsdb.HostSample {
	return tsdb.HostSample{Time: at, AgentID: agent, CPUPercent: cpu, MemoryPercent: 50, MemoryUsed: 1, MemoryTotal: 2, DiskUsed: 1, DiskTotal: 2, DiskPercent: 50}
}

func mustWrite(t *testing.T, s tsdb.Store, b *tsdb.Batch) {
	t.Helper()
	if err := s.Write(ctx(), b); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

func testHostSeries(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	start := base()
	var rows []tsdb.HostSample
	for i := 0; i < 6; i++ {
		rows = append(rows, hostRow(agent, start.Add(time.Duration(i)*time.Minute), float64(10+i)))
	}
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, HostSamples: rows})

	r := tsdb.Range{From: start, To: start.Add(time.Hour)}
	plan := tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Hour}
	pts, err := s.HostSeries(ctx(), agent, r, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 {
		t.Fatalf("points = %d, want 1 bucket", len(pts))
	}
	if got := pts[0].V["cpu_percent"]; got != 12.5 {
		t.Fatalf("cpu average = %v, want 12.5", got)
	}
	if _, ok := pts[0].V["gpu_util"]; ok {
		t.Fatalf("gpu_util should be absent when no GPU data was written")
	}
}

func testContainerNetSeries(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	start := base()
	// Two containers in one bucket: c1 reports rx 10 and 20 (avg 15), c2 rx 5.
	// Combined rx for the bucket must be 20, not the 11.67 average.
	var samples []tsdb.ContainerSample
	rx, tx := 10.0, 1.0
	samples = append(samples, tsdb.ContainerSample{Time: start, AgentID: agent, ContainerID: "c1", ContainerName: "a", NetRxRate: &rx, NetTxRate: &tx})
	rx2, tx2 := 20.0, 3.0
	samples = append(samples, tsdb.ContainerSample{Time: start.Add(30 * time.Second), AgentID: agent, ContainerID: "c1", ContainerName: "a", NetRxRate: &rx2, NetTxRate: &tx2})
	rx3, tx3 := 5.0, 2.0
	samples = append(samples, tsdb.ContainerSample{Time: start.Add(20 * time.Second), AgentID: agent, ContainerID: "c2", ContainerName: "b", NetRxRate: &rx3, NetTxRate: &tx3})
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ContainerSamples: samples})

	r := tsdb.Range{From: start, To: start.Add(time.Hour)}
	pts, err := s.ContainerNetSeries(ctx(), agent, r, tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 {
		t.Fatalf("points = %d, want 1 bucket", len(pts))
	}
	if got := pts[0].V["net_rx_rate"]; got != 20 {
		t.Fatalf("combined net_rx_rate = %v, want 20", got)
	}
	if got := pts[0].V["net_tx_rate"]; got != 4 {
		t.Fatalf("combined net_tx_rate = %v, want 4", got)
	}
}

func testContainerSummaryAndStates(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	start := base()
	cid := "c1"
	var samples []tsdb.ContainerSample
	var states []tsdb.ContainerStateSample
	for i := 0; i < 4; i++ {
		at := start.Add(time.Duration(i) * time.Minute)
		samples = append(samples, tsdb.ContainerSample{Time: at, AgentID: agent, ContainerID: cid, ContainerName: "web", CPUPercent: float64(i + 1), MemoryUsage: 100})
		state := "running"
		if i == 2 {
			state = "restarting"
		}
		states = append(states, tsdb.ContainerStateSample{Time: at, AgentID: agent, ContainerID: cid, ContainerName: "web", State: state, RestartCount: i / 2})
	}
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ContainerSamples: samples, StateSamples: states})

	r := tsdb.Range{From: start, To: start.Add(time.Hour)}
	sum, err := s.ContainerSummary(ctx(), agent, r, tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(sum) != 1 {
		t.Fatalf("summary rows = %d, want 1", len(sum))
	}
	cpu := sum[0].Metrics["cpu_percent"]
	if !cpu.Valid || cpu.Min != 1 || cpu.Max != 4 || cpu.Avg != 2.5 {
		t.Fatalf("cpu agg = %+v, want min 1 max 4 avg 2.5", cpu)
	}
	if sum[0].Samples != 4 {
		t.Fatalf("samples = %d, want 4", sum[0].Samples)
	}
	if sum[0].Metrics["gpu_percent"].Valid {
		t.Fatalf("gpu_percent should be invalid without GPU data")
	}

	st, err := s.ContainerStates(ctx(), agent, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 1 || st[0].Samples != 4 || st[0].RunningSamples != 3 || st[0].RestartMin != 0 || st[0].RestartMax != 1 {
		t.Fatalf("states = %+v", st)
	}
}

func testUniqueDuplicates(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	at := base()
	inv := tsdb.InventorySample{Time: at, AgentID: agent, ContainersTotal: 3}
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, Inventory: []tsdb.InventorySample{inv}})
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, Inventory: []tsdb.InventorySample{inv}})

	pts, err := s.InventorySeries(ctx(), agent, tsdb.Range{From: at, To: at.Add(time.Hour)}, tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 || pts[0].V["containers_total"] != 3 {
		t.Fatalf("inventory points = %+v, want one point with containers_total 3", pts)
	}

	ev := tsdb.ImageEvent{Time: at, AgentID: agent, ImageID: "sha256:a", Action: tsdb.ImageActionPulled, Ref: "app:1"}
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ImageEvents: []tsdb.ImageEvent{ev, ev}})
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ImageEvents: []tsdb.ImageEvent{ev}})
	got, err := s.ImageEvents(ctx(), agent, tsdb.Range{From: at, To: at.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("image events = %d, want 1 after duplicate writes", len(got))
	}
}

func testEventsRoundTrip(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	at := base()
	mustWrite(t, s, &tsdb.Batch{AgentID: agent,
		ContainerEvents: []tsdb.ContainerEventRow{
			{Time: at.Add(2 * time.Second), AgentID: agent, ContainerID: "c1", Action: "die", ExitCode: 137},
			{Time: at, AgentID: agent, ContainerID: "c1", Action: "restart"},
		},
		ImageEvents: []tsdb.ImageEvent{
			{Time: at.Add(time.Minute), AgentID: agent, ImageID: "sha256:b", Action: tsdb.ImageActionBuilt},
			{Time: at, AgentID: agent, ImageID: "builder", Action: tsdb.ImageActionBuildCachePruned, Reclaimed: 42},
		},
		BuildCache: []tsdb.BuildCacheSample{{Time: at, AgentID: agent, TotalSize: 9, Records: 2, CreatedBytes: 5}},
		Volumes:    []tsdb.VolumeSample{{Time: at, AgentID: agent, Name: "data", Size: 7, UsedBy: "[]", Unused: true}},
	})
	r := tsdb.Range{From: at, To: at.Add(time.Hour)}

	ce, err := s.ContainerEvents(ctx(), agent, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(ce) != 2 || ce[0].Action != "restart" || ce[1].Action != "die" || ce[1].ExitCode != 137 {
		t.Fatalf("container events = %+v", ce)
	}
	ie, err := s.ImageEvents(ctx(), agent, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(ie) != 2 || ie[0].Action != tsdb.ImageActionBuildCachePruned || ie[0].Reclaimed != 42 {
		t.Fatalf("image events = %+v", ie)
	}
	bc, err := s.BuildCacheSamples(ctx(), agent, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(bc) != 1 || bc[0].CreatedBytes != 5 || bc[0].Records != 2 {
		t.Fatalf("build cache = %+v", bc)
	}
	vs, err := s.VolumeSamples(ctx(), agent, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 1 || vs[0].Size != 7 || !vs[0].Unused {
		t.Fatalf("volumes = %+v", vs)
	}
}

// testRollupMatchesRaw writes an hour of 10-second samples, runs maintenance,
// and checks that the 5-minute rollup accounts for the same samples as raw.
func testRollupMatchesRaw(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	start := base()
	var samples []tsdb.ContainerSample
	for i := 0; i < 360; i++ {
		samples = append(samples, tsdb.ContainerSample{
			Time: start.Add(time.Duration(i) * 10 * time.Second), AgentID: agent,
			ContainerID: "c9", ContainerName: "job", CPUPercent: 10,
		})
	}
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ContainerSamples: samples})
	if err := s.RunMaintenance(ctx()); err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}

	r := tsdb.Range{From: start, To: start.Add(time.Hour)}
	raw, err := s.ContainerSummary(ctx(), agent, r, tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	roll, err := s.ContainerSummary(ctx(), agent, r, tsdb.Plan{Source: tsdb.Source5m, Step: 5 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1 || len(roll) != 1 {
		t.Fatalf("rows raw=%d rollup=%d, want 1 each", len(raw), len(roll))
	}
	if raw[0].Samples != 360 || roll[0].Samples != 360 {
		t.Fatalf("samples raw=%d rollup=%d, want 360 each", raw[0].Samples, roll[0].Samples)
	}
	if got := roll[0].Metrics["cpu_percent"].Avg; got != 10 {
		t.Fatalf("rollup cpu avg = %v, want 10", got)
	}

	series, err := s.ContainerSeries(ctx(), agent, "c9", r, tsdb.Plan{Source: tsdb.Source5m, Step: 5 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 12 {
		t.Fatalf("5m series buckets = %d, want 12", len(series))
	}
}

func testRetention(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	old := time.Now().UTC().Add(-30 * 24 * time.Hour).Truncate(time.Minute)
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ContainerSamples: []tsdb.ContainerSample{
		{Time: old, AgentID: agent, ContainerID: "old", CPUPercent: 1},
	}})
	if err := s.RunMaintenance(ctx()); err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	got, err := s.RawMetrics(ctx(), tsdb.RawQuery{AgentID: agent})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("raw rows older than 7d survived maintenance: %d", len(got))
	}
}

func testRawMetrics(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	at := base()
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, ContainerSamples: []tsdb.ContainerSample{
		{Time: at, AgentID: agent, ContainerID: "c", CPUPercent: 1},
		{Time: at.Add(time.Minute), AgentID: agent, ContainerID: "c", CPUPercent: 2},
	}})
	got, err := s.RawMetrics(ctx(), tsdb.RawQuery{AgentID: agent, ContainerID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].CPUPercent != 2 {
		t.Fatalf("raw metrics not newest first: %+v", got)
	}
}

func testDeleteAgent(t *testing.T, s tsdb.Store) {
	agent := newAgent(t)
	at := base()
	mustWrite(t, s, &tsdb.Batch{AgentID: agent, HostSamples: []tsdb.HostSample{hostRow(agent, at, 1)}})
	if err := s.DeleteAgent(ctx(), agent); err != nil {
		t.Fatal(err)
	}
	pts, err := s.HostSeries(ctx(), agent, tsdb.Range{From: at, To: at.Add(time.Hour)}, tsdb.Plan{Source: tsdb.SourceRaw, Step: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 0 {
		t.Fatalf("rows survived DeleteAgent: %d", len(pts))
	}
}
