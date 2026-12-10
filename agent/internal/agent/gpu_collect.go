package agent

import (
	"context"
	"log"
	"strconv"
	"strings"
	"time"

	"conman-agent/internal/gpu"
	"conman-agent/pkg/protocol"
)

// collectHostGPUs reads per-device telemetry from nvidia-smi.
func (a *Agent) collectHostGPUs(ctx context.Context) {
	c := a.ext.gpuCollector
	if c == nil {
		return
	}
	devs, err := c.Devices(ctx)
	if err != nil {
		if !a.ext.gpuErrorShown() {
			log.Printf("GPU telemetry unavailable (nvidia-smi): %v", err)
		}
		a.ext.setGPUDevices(nil)
		return
	}
	a.ext.clearGPUError()
	a.ext.setGPUDevices(devs)
}

// applyGPUMetrics fills GPUPercent and GPUMemoryUsed on the container metrics
// by attributing each compute process to a container. A process is mapped by
// matching its host PID against `top` for containers that request GPUs. If a
// process is still unmatched, every running container is scanned, but at most
// once per gpuScanInterval.
func (a *Agent) applyGPUMetrics(ctx context.Context) {
	c := a.ext.gpuCollector
	if c == nil {
		return
	}

	procs, err := c.Processes(ctx)
	if err != nil {
		return
	}
	if len(procs) == 0 {
		return
	}

	a.mu.RLock()
	metrics := append([]protocol.ContainerMetrics(nil), a.metrics...)
	containers := append([]protocol.Container(nil), a.containers...)
	a.mu.RUnlock()

	var candidates, others []string
	for _, ct := range containers {
		if ct.State != "running" {
			continue
		}
		if f, ok := a.ext.inspect.get(ct.ID); ok && f.GPURequested {
			candidates = append(candidates, ct.ID)
		} else {
			others = append(others, ct.ID)
		}
	}

	owner := make(map[int]string)
	for _, id := range candidates {
		a.addPIDOwners(ctx, id, owner)
	}
	usage, unowned := gpu.AttributeToContainers(procs, owner)

	if len(unowned) > 0 && a.ext.allowFullGPUScan(time.Now()) {
		for _, id := range others {
			a.addPIDOwners(ctx, id, owner)
		}
		usage, _ = gpu.AttributeToContainers(procs, owner)
	}

	for i := range metrics {
		if u, ok := usage[metrics[i].ContainerID]; ok {
			metrics[i].GPUPercent = u.SMPercent
			metrics[i].GPUMemoryUsed = u.MemoryBytes
		}
	}

	a.mu.Lock()
	a.metrics = metrics
	a.mu.Unlock()
}

// addPIDOwners records the host PID of every process in container id. Docker's
// top reports host PIDs, so no pid: host setting is needed. Containers whose
// top fails (not running, no ps in the image, unsupported runtime) are skipped.
func (a *Agent) addPIDOwners(ctx context.Context, id string, owner map[int]string) {
	top, err := a.runtime.ContainerTop(ctx, id, nil)
	if err != nil {
		return
	}
	idx := -1
	for i, t := range top.Titles {
		if strings.EqualFold(strings.TrimSpace(t), "PID") {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	for _, row := range top.Processes {
		if idx >= len(row) {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(row[idx]))
		if err != nil {
			continue
		}
		owner[pid] = id
	}
}
