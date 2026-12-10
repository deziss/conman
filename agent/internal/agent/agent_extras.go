package agent

import (
	"sync"
	"time"

	"conman-agent/internal/gpu"
	"conman-agent/pkg/protocol"
)

// gpuScanInterval bounds the full container scan used for GPU attribution when
// the inspect cache cannot account for a GPU process.
const gpuScanInterval = 60 * time.Second

// agentExtras holds the state for the reports/history collection: the inspect
// cache, host GPUs, and the most recent disk-usage poll. The zero value is
// usable; configure sets the interval and GPU mode from the config.
type agentExtras struct {
	inspect inspectCache

	// gpuCollector is nil when GPU collection is disabled.
	gpuCollector *gpu.Collector

	mu          sync.Mutex
	gpuDevices  []protocol.GPUStats
	gpuLastScan time.Time
	gpuErrShown bool
	// diskUsage is the latest poll. diskPending is true until a report that
	// carried it has been pushed, so the next report includes it exactly once.
	diskUsage   *protocol.DiskUsageReport
	diskPending bool
}

// configure applies the runtime settings. It is called once from New.
func (e *agentExtras) configure(interval time.Duration, collectGPU string) {
	e.inspect.interval = interval
	if gpu.Enabled(collectGPU, nil) {
		e.gpuCollector = gpu.NewCollector("", nil)
	}
}

// attachReportExtras copies the reports-only fields onto r. GPUs are always
// attached when known; DiskUsage only while a poll is pending delivery.
func (e *agentExtras) attachReportExtras(r *protocol.AgentReport) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.gpuDevices) > 0 {
		r.GPUs = append([]protocol.GPUStats(nil), e.gpuDevices...)
	}
	if e.diskPending {
		r.DiskUsage = e.diskUsage
	}
}

// setDiskUsage stores a fresh poll and marks it as awaiting delivery.
func (e *agentExtras) setDiskUsage(rep *protocol.DiskUsageReport) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.diskUsage = rep
	e.diskPending = true
}

// markDiskUsageDelivered clears the pending flag if sent is still the latest
// poll. A poll that landed while the report was in flight stays pending.
func (e *agentExtras) markDiskUsageDelivered(sent *protocol.DiskUsageReport) {
	if sent == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.diskUsage == sent {
		e.diskPending = false
	}
}

func (e *agentExtras) setGPUDevices(devs []protocol.GPUStats) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gpuDevices = devs
}

// allowFullGPUScan reports whether a full container scan may run now, at most
// once per gpuScanInterval.
func (e *agentExtras) allowFullGPUScan(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.gpuLastScan.IsZero() && now.Sub(e.gpuLastScan) < gpuScanInterval {
		return false
	}
	e.gpuLastScan = now
	return true
}

// gpuErrorShown records the first GPU error so the log is not flooded every
// collection tick. It returns true only the first time.
func (e *agentExtras) gpuErrorShown() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gpuErrShown {
		return true
	}
	e.gpuErrShown = true
	return false
}

// clearGPUError re-arms the error log after a successful GPU read.
func (e *agentExtras) clearGPUError() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.gpuErrShown = false
}
