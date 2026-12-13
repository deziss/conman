package agent

import (
	"context"
	"log"

	"conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
)

// collectHostInfo gathers host and runtime information
func (a *Agent) collectHostInfo(ctx context.Context) error {
	info, err := a.runtime.Info(ctx)
	if err != nil {
		return err
	}

	version, err := a.runtime.ServerVersion(ctx)
	if err != nil {
		return err
	}

	// Raw facts only: the provider's capability report, and the operator-chosen
	// cluster name. Ownership and scope are computed on the server.
	info.Capabilities = a.runtime.Capabilities(ctx)
	info.ClusterName = a.cfg.ClusterName
	// Whether containerd could be installed here. Pure probe: it never installs
	// anything, and it is reported even when containerd is already the runtime
	// (as "already serving") so the UI has one consistent source.
	info.RuntimeInstall = runtimeInstallStatus()

	a.mu.Lock()
	a.hostInfo = info
	// Update version field
	a.hostInfo.DockerVersion = version
	a.mu.Unlock()

	return nil
}

// collectContainers collects all container information
func (a *Agent) collectContainers(ctx context.Context) error {
	containers, err := a.runtime.ListContainers(ctx, true)
	if err != nil {
		return err
	}

	// Runtimes that group containers into pods (containerd CRI sandboxes)
	// report them alongside; others report none.
	var pods []protocol.Pod
	if lister, ok := a.runtime.(runtime.PodLister); ok {
		if p, err := lister.ListPods(ctx); err == nil {
			pods = p
		}
	}

	a.mu.Lock()
	a.containers = containers
	a.pods = pods
	a.mu.Unlock()

	return nil
}

// collectImages collects all image information
func (a *Agent) collectImages(ctx context.Context) error {
	images, err := a.runtime.ListImages(ctx, true)
	if err != nil {
		return err
	}

	a.mu.Lock()
	a.images = images
	a.mu.Unlock()

	log.Printf("Collected %d images", len(images))

	return nil
}

// collectNetworks collects all network information
func (a *Agent) collectNetworks(ctx context.Context) error {
	networks, err := a.runtime.ListNetworks(ctx)
	if err != nil {
		return err
	}

	a.mu.Lock()
	a.networks = networks
	a.mu.Unlock()

	log.Printf("Collected %d networks", len(networks))

	return nil
}

// collectVolumes collects all volume information
func (a *Agent) collectVolumes(ctx context.Context) error {
	volumes, err := a.runtime.ListVolumes(ctx)
	if err != nil {
		return err
	}

	a.mu.Lock()
	a.volumes = volumes
	a.mu.Unlock()

	log.Printf("Collected %d volumes", len(volumes))

	return nil
}

// collectMetrics collects real-time metrics for all running containers
func (a *Agent) collectMetrics(ctx context.Context) error {
	// Get only running containers
	containers, err := a.runtime.ListContainers(ctx, false)
	if err != nil {
		return err
	}

	var metrics []protocol.ContainerMetrics
	for _, c := range containers {
		m, err := a.runtime.ContainerStats(ctx, c.ID)
		if err != nil {
			continue
		}
		metrics = append(metrics, *m)
	}

	a.mu.Lock()
	a.metrics = metrics
	a.mu.Unlock()

	return nil
}

// collectSystemStats collects host system metrics using gopsutil
func (a *Agent) collectSystemStats(ctx context.Context) error {
	v, err := mem.VirtualMemory()
	if err != nil {
		return err
	}

	c, err := cpu.Percent(0, false)
	if err != nil {
		return err
	}
	cpuPercent := 0.0
	if len(c) > 0 {
		cpuPercent = c[0]
	}

	d, err := disk.Usage("/")
	if err != nil {
		return err
	}

	stats := &protocol.SystemStats{
		CPUPercent:    cpuPercent,
		MemoryTotal:   v.Total,
		MemoryUsed:    v.Used,
		MemoryPercent: v.UsedPercent,
		DiskTotal:     d.Total,
		DiskUsed:      d.Used,
		DiskPercent:   d.UsedPercent,
	}

	a.mu.Lock()
	a.stats = stats
	a.mu.Unlock()

	return nil
}

// collectSwarmServices lists Swarm services on a manager node. Workers and
// hosts outside a swarm report none; the list is cleared when the host stops
// being a manager so stale services are not reported.
func (a *Agent) collectSwarmServices(ctx context.Context) error {
	a.mu.RLock()
	isManager := a.hostInfo != nil && a.hostInfo.Swarm != nil && a.hostInfo.Swarm.IsManager
	a.mu.RUnlock()

	var services []protocol.SwarmService
	if sr, ok := a.runtime.(runtime.SwarmRuntime); ok && isManager {
		list, err := sr.SwarmServices(ctx)
		if err != nil {
			return err
		}
		services = list
	}

	a.mu.Lock()
	a.services = services
	a.mu.Unlock()
	return nil
}

// collectSwarmNodes lists the swarm's members on a manager node. The backend
// uses the list to place worker hosts in their cluster, because a worker cannot
// read the cluster ID itself. Workers and hosts outside a swarm report none, and
// the list is cleared when the host stops being a manager. A failed listing
// (for example a manager that lost quorum) keeps the previous list rather than
// reporting a swarm with no members.
func (a *Agent) collectSwarmNodes(ctx context.Context) error {
	a.mu.RLock()
	isManager := a.hostInfo != nil && a.hostInfo.Swarm != nil && a.hostInfo.Swarm.IsManager
	a.mu.RUnlock()

	var nodes []protocol.SwarmNode
	if sr, ok := a.runtime.(runtime.SwarmRuntime); ok && isManager {
		list, err := sr.SwarmNodes(ctx)
		if err != nil {
			return err
		}
		nodes = list
	}

	a.mu.Lock()
	a.swarmNodes = nodes
	a.mu.Unlock()
	return nil
}
