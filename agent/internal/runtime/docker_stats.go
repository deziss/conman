package runtime

import (
	"strings"
	"sync"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
)

// cpuSampleTTL bounds how long a previous CPU sample is kept. A container that
// has not been sampled for this long starts over without a baseline.
const cpuSampleTTL = 10 * time.Minute

// cpuSample is one cumulative CPU reading for a container.
type cpuSample struct {
	containerUsage uint64
	systemUsage    uint64
	seen           time.Time
}

// cpuSampleCache remembers the previous CPU sample per container so CPU% can be
// computed as a delta. A one-shot stats call carries no pre-CPU reading, so
// without this every sample would be the lifetime average. The zero value is
// ready to use.
type cpuSampleCache struct {
	mu      sync.Mutex
	samples map[string]cpuSample
}

// swap stores the new reading for id and returns the reading it replaced, if
// any. Entries older than cpuSampleTTL are evicted on the way.
func (c *cpuSampleCache) swap(id string, now time.Time, usage, system uint64) (cpuSample, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.samples == nil {
		c.samples = make(map[string]cpuSample)
	}
	for k, s := range c.samples {
		if now.Sub(s.seen) > cpuSampleTTL {
			delete(c.samples, k)
		}
	}
	prev, ok := c.samples[id]
	c.samples[id] = cpuSample{containerUsage: usage, systemUsage: system, seen: now}
	return prev, ok
}

// cpuPercent returns the CPU share between two cumulative readings, in
// `docker stats` units: 100 means one full CPU. It returns 0 when there is no
// baseline, the system counter did not advance, or the container counter went
// backwards (a restart).
func dockerCPUPercent(prevUsage, prevSystem, usage, system uint64, onlineCPUs uint32) float64 {
	if prevSystem == 0 || system <= prevSystem || usage < prevUsage {
		return 0
	}
	cpus := float64(onlineCPUs)
	if cpus == 0 {
		cpus = 1
	}
	return float64(usage-prevUsage) / float64(system-prevSystem) * cpus * 100.0
}

// memoryUsage mirrors `docker stats`: the working set is usage minus reclaimable
// page cache. cgroup v1 reports total_inactive_file and cgroup v2 reports
// inactive_file. The second return value is the page cache itself, which is
// "cache" on v1 and "file" on v2.
func memoryUsage(m types.MemoryStats) (used, cache uint64) {
	usage := m.Usage
	used = usage
	if v, ok := m.Stats["total_inactive_file"]; ok && v < usage {
		used = usage - v
	} else if v := m.Stats["inactive_file"]; v < usage {
		used = usage - v
	}

	if v, ok := m.Stats["cache"]; ok {
		cache = v
	} else {
		cache = m.Stats["file"]
	}
	return used, cache
}

// sumNetworks adds up the per-interface counters of a container.
func sumNetworks(nets map[string]types.NetworkStats) (rx, tx, rxPackets, txPackets uint64) {
	for _, n := range nets {
		rx += n.RxBytes
		tx += n.TxBytes
		rxPackets += n.RxPackets
		txPackets += n.TxPackets
	}
	return rx, tx, rxPackets, txPackets
}

// sumBlockIO totals the read and write bytes. The runtime spells the operation
// either "read"/"write" or "Read"/"Write" depending on the cgroup driver, so the
// comparison ignores case.
func sumBlockIO(entries []types.BlkioStatEntry) (read, write uint64) {
	for _, e := range entries {
		switch strings.ToLower(e.Op) {
		case "read":
			read += e.Value
		case "write":
			write += e.Value
		}
	}
	return read, write
}

// onlineCPUs returns the CPU count a stats sample is scaled by.
func onlineCPUs(s types.StatsJSON) uint32 {
	if s.CPUStats.OnlineCPUs > 0 {
		return s.CPUStats.OnlineCPUs
	}
	return uint32(len(s.CPUStats.CPUUsage.PercpuUsage))
}

// metricsFromStats converts one stats sample into ContainerMetrics. prev is the
// earlier CPU reading for the same container, or nil when there is none.
func metricsFromStats(id string, s types.StatsJSON, now time.Time, prev *cpuSample) protocol.ContainerMetrics {
	cpus := onlineCPUs(s)

	var prevUsage, prevSystem uint64
	switch {
	case prev != nil:
		prevUsage, prevSystem = prev.containerUsage, prev.systemUsage
	case s.PreCPUStats.SystemUsage > 0:
		prevUsage, prevSystem = s.PreCPUStats.CPUUsage.TotalUsage, s.PreCPUStats.SystemUsage
	}
	cpu := dockerCPUPercent(prevUsage, prevSystem, s.CPUStats.CPUUsage.TotalUsage, s.CPUStats.SystemUsage, cpus)

	used, cache := memoryUsage(s.MemoryStats)
	memPercent := 0.0
	if s.MemoryStats.Limit > 0 {
		memPercent = float64(used) / float64(s.MemoryStats.Limit) * 100
	}

	rx, tx, rxPk, txPk := sumNetworks(s.Networks)
	blkRead, blkWrite := sumBlockIO(s.BlkioStats.IoServiceBytesRecursive)

	name := strings.TrimPrefix(s.Name, "/")

	return protocol.ContainerMetrics{
		ContainerID:      id,
		ContainerName:    name,
		Timestamp:        now,
		CPUPercent:       cpu,
		CPUUsage:         s.CPUStats.CPUUsage.TotalUsage,
		SystemCPU:        s.CPUStats.SystemUsage,
		OnlineCPUs:       cpus,
		MemoryUsage:      used,
		MemoryLimit:      s.MemoryStats.Limit,
		MemoryPercent:    memPercent,
		MemoryCache:      cache,
		NetworkRx:        rx,
		NetworkTx:        tx,
		NetworkRxPackets: rxPk,
		NetworkTxPackets: txPk,
		BlockRead:        blkRead,
		BlockWrite:       blkWrite,
		PIDs:             s.PidsStats.Current,
	}
}
