package runtime

import (
	"math"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestCPUPercentDelta(t *testing.T) {
	// 2 CPUs; container used 1e9 of 1e10 system ns => 10% of total => 20% of... :
	got := dockerCPUPercent(1_000_000_000, 10_000_000_000, 2_000_000_000, 20_000_000_000, 2)
	if !approx(got, 20) {
		t.Fatalf("cpuPercent = %v, want 20", got)
	}
}

func TestCPUPercentNoBaselineOrReset(t *testing.T) {
	cases := map[string]float64{
		"no baseline":    dockerCPUPercent(0, 0, 5e9, 1e10, 2),
		"system stalled": dockerCPUPercent(1, 100, 5, 100, 2),
		"counter reset":  dockerCPUPercent(9e9, 1e10, 1e9, 2e10, 2),
	}
	for name, v := range cases {
		if v != 0 {
			t.Errorf("%s: got %v, want 0", name, v)
		}
	}
}

func TestCPUPercentZeroOnlineCPUsDefaultsToOne(t *testing.T) {
	got := dockerCPUPercent(0, 1, 5, 11, 0) // delta 5/10 *1*100 = 50
	if !approx(got, 50) {
		t.Fatalf("got %v, want 50", got)
	}
}

func TestMemoryUsageCgroupV2SubtractsInactiveFile(t *testing.T) {
	m := types.MemoryStats{Usage: 1000, Stats: map[string]uint64{"inactive_file": 300, "file": 400}}
	used, cache := memoryUsage(m)
	if used != 700 || cache != 400 {
		t.Fatalf("used=%d cache=%d, want 700/400", used, cache)
	}
}

func TestMemoryUsageCgroupV1SubtractsTotalInactiveFile(t *testing.T) {
	m := types.MemoryStats{Usage: 1000, Stats: map[string]uint64{"total_inactive_file": 250, "cache": 350}}
	used, cache := memoryUsage(m)
	if used != 750 || cache != 350 {
		t.Fatalf("used=%d cache=%d, want 750/350", used, cache)
	}
}

func TestMemoryUsageInactiveLargerThanUsageIsNotNegative(t *testing.T) {
	m := types.MemoryStats{Usage: 100, Stats: map[string]uint64{"inactive_file": 500}}
	used, _ := memoryUsage(m)
	if used != 100 {
		t.Fatalf("used=%d, want 100", used)
	}
}

func TestSumNetworks(t *testing.T) {
	nets := map[string]types.NetworkStats{
		"eth0": {RxBytes: 10, TxBytes: 20, RxPackets: 1, TxPackets: 2},
		"eth1": {RxBytes: 5, TxBytes: 7, RxPackets: 3, TxPackets: 4},
	}
	rx, tx, rxp, txp := sumNetworks(nets)
	if rx != 15 || tx != 27 || rxp != 4 || txp != 6 {
		t.Fatalf("got %d %d %d %d", rx, tx, rxp, txp)
	}
}

func TestSumBlockIOAcceptsBothSpellings(t *testing.T) {
	entries := []types.BlkioStatEntry{
		{Op: "read", Value: 100},
		{Op: "Read", Value: 50},
		{Op: "write", Value: 30},
		{Op: "Write", Value: 20},
		{Op: "total", Value: 999},
	}
	r, w := sumBlockIO(entries)
	if r != 150 || w != 50 {
		t.Fatalf("read=%d write=%d, want 150/50", r, w)
	}
}

func TestMetricsFromStatsMapsAllFields(t *testing.T) {
	s := types.StatsJSON{}
	s.Name = "/web"
	s.CPUStats.CPUUsage.TotalUsage = 2_000_000_000
	s.CPUStats.SystemUsage = 20_000_000_000
	s.CPUStats.OnlineCPUs = 2
	s.MemoryStats.Usage = 1000
	s.MemoryStats.Limit = 4000
	s.MemoryStats.Stats = map[string]uint64{"inactive_file": 200, "file": 150}
	s.Networks = map[string]types.NetworkStats{"eth0": {RxBytes: 8, TxBytes: 9, RxPackets: 1, TxPackets: 1}}
	s.BlkioStats.IoServiceBytesRecursive = []types.BlkioStatEntry{{Op: "Read", Value: 11}, {Op: "write", Value: 22}}
	s.PidsStats.Current = 7

	prev := &cpuSample{containerUsage: 1_000_000_000, systemUsage: 10_000_000_000}
	m := metricsFromStats("abc", s, time.Unix(1, 0), prev)

	if m.ContainerID != "abc" || m.ContainerName != "web" {
		t.Errorf("identity: %+v", m)
	}
	if !approx(m.CPUPercent, 20) {
		t.Errorf("cpu = %v, want 20", m.CPUPercent)
	}
	if m.MemoryUsage != 800 || !approx(m.MemoryPercent, 20) || m.MemoryCache != 150 {
		t.Errorf("memory: usage=%d pct=%v cache=%d", m.MemoryUsage, m.MemoryPercent, m.MemoryCache)
	}
	if m.NetworkRx != 8 || m.NetworkTx != 9 || m.NetworkRxPackets != 1 || m.NetworkTxPackets != 1 {
		t.Errorf("network: %+v", m)
	}
	if m.BlockRead != 11 || m.BlockWrite != 22 || m.PIDs != 7 {
		t.Errorf("block/pids: %+v", m)
	}
}

func TestMetricsFromStatsUsesPreCPUWhenNoCachedSample(t *testing.T) {
	s := types.StatsJSON{}
	s.CPUStats.CPUUsage.TotalUsage = 2e9
	s.CPUStats.SystemUsage = 20e9
	s.CPUStats.OnlineCPUs = 1
	s.PreCPUStats.CPUUsage.TotalUsage = 1e9
	s.PreCPUStats.SystemUsage = 10e9
	m := metricsFromStats("x", s, time.Now(), nil)
	if !approx(m.CPUPercent, 10) {
		t.Fatalf("cpu = %v, want 10", m.CPUPercent)
	}
}

func TestCPUSampleCacheSwapAndEviction(t *testing.T) {
	var c cpuSampleCache
	now := time.Unix(1000, 0)
	if _, ok := c.swap("a", now, 1, 2); ok {
		t.Fatal("first sample should have no previous")
	}
	prev, ok := c.swap("a", now.Add(time.Second), 3, 4)
	if !ok || prev.containerUsage != 1 || prev.systemUsage != 2 {
		t.Fatalf("prev = %+v ok=%v", prev, ok)
	}
	// Stale entries are evicted when another container is sampled much later.
	c.swap("b", now.Add(cpuSampleTTL+time.Minute), 1, 1)
	if _, ok := c.samples["a"]; ok {
		t.Fatal("stale sample for a should be evicted")
	}
}
