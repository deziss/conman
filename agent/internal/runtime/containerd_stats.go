package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"conman-agent/pkg/protocol"

	"github.com/containerd/cgroups/v3/cgroup1/stats"
	cgroup2stats "github.com/containerd/cgroups/v3/cgroup2/stats"
	containerd "github.com/containerd/containerd/v2/client"
	"github.com/docker/docker/api/types"
	"google.golang.org/protobuf/types/known/anypb"
)

// statsInterval is the cadence of ContainerStatsStream. Docker's CLI uses 1s.
const statsInterval = time.Second

// rawSample is the cgroup-derived part of a stats reading, independent of the
// cgroup version it came from.
type rawSample struct {
	Read        time.Time
	CPUUsageNs  uint64
	MemUsage    uint64
	MemLimit    uint64
	MemCache    uint64
	PidsCurrent uint64
	BlkRead     uint64
	BlkWrite    uint64
}

// netCounters are the per-interface counters from /proc/<pid>/net/dev.
type netCounters struct {
	RxBytes, RxPackets, TxBytes, TxPackets uint64
}

// sampleFromMetric decodes a containerd task metric (cgroup v1 or v2) into a rawSample.
func sampleFromMetric(data *anypb.Any, now time.Time) (rawSample, error) {
	if data == nil {
		return rawSample{}, fmt.Errorf("task metric has no data")
	}
	msg, err := data.UnmarshalNew()
	if err != nil {
		return rawSample{}, fmt.Errorf("decode cgroup metrics: %w", err)
	}
	switch m := msg.(type) {
	case *stats.Metrics:
		return sampleFromCgroupV1(m, now), nil
	case *cgroup2stats.Metrics:
		return sampleFromCgroupV2(m, now), nil
	default:
		return rawSample{}, fmt.Errorf("unsupported metric type %T", msg)
	}
}

// sampleFromCgroupV1 maps cgroup v1 metrics. Nil sections read as zero.
func sampleFromCgroupV1(m *stats.Metrics, now time.Time) rawSample {
	s := rawSample{Read: now}
	if m.CPU != nil && m.CPU.Usage != nil {
		s.CPUUsageNs = m.CPU.Usage.Total
	}
	if m.Memory != nil {
		if m.Memory.Usage != nil {
			s.MemUsage = m.Memory.Usage.Usage
			s.MemLimit = m.Memory.Usage.Limit
		}
		s.MemCache = m.Memory.Cache
	}
	if m.Pids != nil {
		s.PidsCurrent = m.Pids.Current
	}
	if m.Blkio != nil {
		for _, e := range m.Blkio.IoServiceBytesRecursive {
			switch strings.ToLower(e.Op) {
			case "read":
				s.BlkRead += e.Value
			case "write":
				s.BlkWrite += e.Value
			}
		}
	}
	return s
}

// sampleFromCgroupV2 maps cgroup v2 metrics. v2 reports CPU in microseconds.
func sampleFromCgroupV2(m *cgroup2stats.Metrics, now time.Time) rawSample {
	s := rawSample{Read: now}
	if m.CPU != nil {
		s.CPUUsageNs = m.CPU.UsageUsec * 1000
	}
	if m.Memory != nil {
		s.MemUsage = m.Memory.Usage
		s.MemLimit = m.Memory.UsageLimit
		s.MemCache = m.Memory.File
	}
	if m.Pids != nil {
		s.PidsCurrent = m.Pids.Current
	}
	if m.Io != nil {
		for _, e := range m.Io.Usage {
			s.BlkRead += e.Rbytes
			s.BlkWrite += e.Wbytes
		}
	}
	return s
}

// parseProcStatTotal returns the host's total CPU time in nanoseconds from the
// first line of /proc/stat (USER_HZ is 100 on every Linux target we run on).
func parseProcStatTotal(data string) (uint64, error) {
	line, _, _ := strings.Cut(data, "\n")
	fields := strings.Fields(line)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, fmt.Errorf("unexpected /proc/stat header %q", line)
	}
	var total uint64
	for _, f := range fields[1:] {
		v, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return 0, err
		}
		total += v
	}
	return total * 10_000_000, nil
}

// parseProcNetDev reads the interface counters in /proc/<pid>/net/dev, skipping
// the loopback interface as Docker does.
func parseProcNetDev(data string) map[string]netCounters {
	out := map[string]netCounters{}
	sc := bufio.NewScanner(strings.NewReader(data))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "lo" {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 10 {
			continue
		}
		v := make([]uint64, 10)
		for i := 0; i < 10; i++ {
			v[i], _ = strconv.ParseUint(f[i], 10, 64)
		}
		out[name] = netCounters{RxBytes: v[0], RxPackets: v[1], TxBytes: v[8], TxPackets: v[9]}
	}
	return out
}

// statsJSON synthesises the Docker StatsJSON shape from one sample, the
// previous sample (for the CPU delta), host CPU time and network counters.
func statsJSON(id, name string, cur, prev rawSample, hostCPU uint64, onlineCPUs uint32, nets map[string]netCounters) types.StatsJSON {
	cpu := types.CPUStats{
		CPUUsage:    types.CPUUsage{TotalUsage: cur.CPUUsageNs},
		SystemUsage: hostCPU,
		OnlineCPUs:  onlineCPUs,
	}
	pre := types.CPUStats{
		CPUUsage: types.CPUUsage{TotalUsage: prev.CPUUsageNs},
	}
	out := types.StatsJSON{
		Name: name,
		ID:   id,
		Stats: types.Stats{
			Read:        cur.Read,
			PreRead:     prev.Read,
			CPUStats:    cpu,
			PreCPUStats: pre,
			MemoryStats: types.MemoryStats{
				Usage: cur.MemUsage,
				Limit: cur.MemLimit,
				Stats: map[string]uint64{"cache": cur.MemCache},
			},
			PidsStats: types.PidsStats{Current: cur.PidsCurrent},
			BlkioStats: types.BlkioStats{
				IoServiceBytesRecursive: []types.BlkioStatEntry{
					{Major: 0, Minor: 0, Op: "read", Value: cur.BlkRead},
					{Major: 0, Minor: 0, Op: "write", Value: cur.BlkWrite},
				},
			},
		},
		Networks: map[string]types.NetworkStats{},
	}
	for iface, n := range nets {
		out.Networks[iface] = types.NetworkStats{
			RxBytes: n.RxBytes, RxPackets: n.RxPackets,
			TxBytes: n.TxBytes, TxPackets: n.TxPackets,
		}
	}
	return out
}

// cpuPercent is the Docker formula: CPU delta over system delta, times online CPUs.
func cpuPercent(cur, prev rawSample, sysCur, sysPrev uint64, online uint32) float64 {
	if sysCur <= sysPrev || cur.CPUUsageNs < prev.CPUUsageNs {
		return 0
	}
	cpuDelta := float64(cur.CPUUsageNs - prev.CPUUsageNs)
	sysDelta := float64(sysCur - sysPrev)
	if online == 0 {
		online = 1
	}
	return cpuDelta / sysDelta * float64(online) * 100
}

// hostCPUSample reads the host CPU total and online CPU count.
func hostCPUSample() (uint64, uint32) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0
	}
	total, _ := parseProcStatTotal(string(raw))
	return total, uint32(numOnlineCPUs())
}

func numOnlineCPUs() int {
	raw, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		return 1
	}
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(string(raw)), ",") {
		lo, hi, found := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(lo)
		if err1 != nil {
			continue
		}
		b := a
		if found {
			b, _ = strconv.Atoi(hi)
		}
		n += b - a + 1
	}
	if n == 0 {
		return 1
	}
	return n
}

// netSample reads the network counters of the task's network namespace.
func netSample(pid uint32) map[string]netCounters {
	if pid == 0 {
		return nil
	}
	raw, err := os.ReadFile("/proc/" + strconv.FormatUint(uint64(pid), 10) + "/net/dev")
	if err != nil {
		return nil
	}
	return parseProcNetDev(string(raw))
}

// statsState keeps the previous sample per container so CPU percentages and
// the Docker preCPUStats fields are computed from a real delta.
type statsState struct {
	mu   sync.Mutex
	prev map[string]rawSample
	sys  map[string]uint64
}

func newStatsState() *statsState {
	return &statsState{prev: map[string]rawSample{}, sys: map[string]uint64{}}
}

// ContainerStats returns one metrics point. The first call for a container has
// no previous sample, so its CPU percentage is zero.
func (c *ContainerdProvider) ContainerStats(ctx context.Context, id string) (*protocol.ContainerMetrics, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return nil, err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("no running task for container %s", shortID(id))
	}
	s, err := sampleTask(nctx, task)
	if err != nil {
		return nil, err
	}
	return metricsFromSample(info.ID, containerName(info.Labels, info.ID), s, task.Pid(), c.stats), nil
}

// sampleTask reads the task's cgroup metrics.
func sampleTask(ctx context.Context, task containerd.Task) (rawSample, error) {
	m, err := task.Metrics(ctx)
	if err != nil {
		return rawSample{}, err
	}
	return sampleFromMetric(m.Data, time.Now())
}

// metricsFromSample builds the protocol metrics, computing CPU percent against
// the previous sample kept in state.
func metricsFromSample(id, name string, cur rawSample, pid uint32, state *statsState) *protocol.ContainerMetrics {
	hostCPU, online := hostCPUSample()
	nets := netSample(pid)
	state.mu.Lock()
	prev, hadPrev := state.prev[id]
	prevSys := state.sys[id]
	state.prev[id] = cur
	state.sys[id] = hostCPU
	state.mu.Unlock()

	pct := 0.0
	if hadPrev {
		pct = cpuPercent(cur, prev, hostCPU, prevSys, online)
	}
	var rx, tx, rxp, txp uint64
	for _, n := range nets {
		rx += n.RxBytes
		tx += n.TxBytes
		rxp += n.RxPackets
		txp += n.TxPackets
	}
	memPct := 0.0
	if cur.MemLimit > 0 {
		memPct = float64(cur.MemUsage) / float64(cur.MemLimit) * 100
	}
	return &protocol.ContainerMetrics{
		ContainerID:      id,
		ContainerName:    name,
		Timestamp:        cur.Read,
		CPUPercent:       pct,
		CPUUsage:         cur.CPUUsageNs,
		SystemCPU:        hostCPU,
		OnlineCPUs:       online,
		MemoryUsage:      cur.MemUsage,
		MemoryLimit:      cur.MemLimit,
		MemoryPercent:    memPct,
		MemoryCache:      cur.MemCache,
		NetworkRx:        rx,
		NetworkTx:        tx,
		NetworkRxPackets: rxp,
		NetworkTxPackets: txp,
		BlockRead:        cur.BlkRead,
		BlockWrite:       cur.BlkWrite,
		PIDs:             cur.PidsCurrent,
	}
}

// ContainerStatsStream writes Docker StatsJSON objects, one per line, every
// second until the caller closes the stream or the container stops.
func (c *ContainerdProvider) ContainerStatsStream(ctx context.Context, id string) (io.ReadCloser, error) {
	ctr, nctx, _, err := c.resolveCtx(ctx, id)
	if err != nil {
		return nil, err
	}
	info, err := ctr.Info(nctx)
	if err != nil {
		return nil, err
	}
	task, err := taskOf(nctx, ctr)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("no running task for container %s", shortID(id))
	}
	pr, pw := io.Pipe()
	name := "/" + containerName(info.Labels, info.ID)
	go func() {
		enc := json.NewEncoder(pw)
		var prev rawSample
		hadPrev := false
		ticker := time.NewTicker(statsInterval)
		defer ticker.Stop()
		for {
			s, err := sampleTask(nctx, task)
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			hostCPU, online := hostCPUSample()
			if !hadPrev {
				prev = s
			}
			body := statsJSON(info.ID, name, s, prev, hostCPU, online, netSample(task.Pid()))
			if err := enc.Encode(body); err != nil {
				pw.CloseWithError(err)
				return
			}
			prev, hadPrev = s, true
			select {
			case <-ctx.Done():
				pw.Close()
				return
			case <-ticker.C:
			}
		}
	}()
	return pr, nil
}
