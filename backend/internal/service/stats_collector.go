package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"conman-backend/internal/models"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/mem"
)

type ContainerStats struct {
	CPUUsage    string
	MemoryUsage string
	DiskIO      string
	LastUpdated time.Time
}

type StatsCollector struct {
	mu           sync.RWMutex
	stats        map[string]*ContainerStats
	systemStats  *models.SystemStats
	prevRawStats map[string]*types.StatsJSON // Keep previous raw stats for delta calculation
	client       FuncDockerClient

	// dockerState is "", "up" or "down", and lastProbe is when ContainerList was
	// last attempted. Both are touched only from the single collector goroutine,
	// so they need no lock.
	//
	// A server with no local Docker daemon is a supported install (containerd-only
	// hosts, and any host managed purely through agents), so a failing
	// ContainerList is expected, not an incident. Without this state the collector
	// logged "Cannot connect to the Docker daemon" every 3 seconds, which buried
	// real errors in the very log operators use to find them.
	dockerState string
	lastProbe   time.Time
}

// dockerRetryAfter is how long the collector waits before re-dialing a Docker
// daemon that failed. Each attempt costs a dial with a 5 s timeout, so a host
// that will never have Docker should not pay it three times every 3 seconds; a
// daemon that comes back is still noticed within this interval.
const dockerRetryAfter = 30 * time.Second

type FuncDockerClient interface {
	ContainerList(ctx context.Context, options container.ListOptions) ([]types.Container, error)
	ContainerStats(ctx context.Context, containerID string, stream bool) (types.ContainerStats, error)
}

var GlobalStatsCollector *StatsCollector

// collectorCancel stops the background stats collection goroutine; safe to
// call multiple times; invoked during graceful shutdown.
var collectorCancel context.CancelFunc

func InitStatsCollector() {
	GlobalStatsCollector = &StatsCollector{
		stats:        make(map[string]*ContainerStats),
		prevRawStats: make(map[string]*types.StatsJSON),
		client:       GetDockerClient(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	collectorCancel = cancel
	go GlobalStatsCollector.Start(ctx)
}

// StopStatsCollector halts the background stats goroutine.
func StopStatsCollector() {
	if collectorCancel != nil {
		collectorCancel()
	}
}

func GetStatsCollector() *StatsCollector {
	return GlobalStatsCollector
}

// Start polls container/system stats until ctx is cancelled.
func (sc *StatsCollector) Start(ctx context.Context) {
	log.Println("Starting background stats collector...")
	ticker := time.NewTicker(3 * time.Second) // Poll every 3 seconds
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Println("Background stats collector stopped")
			return
		case <-ticker.C:
			sc.collect()
			sc.collectSystemStats()
		}
	}
}

func (sc *StatsCollector) collectSystemStats() {
	v, err := mem.VirtualMemory()
	if err != nil {
		log.Printf("Error collecting memory stats: %v", err)
		return
	}

	// CPU percent since last call (maintained by gopsutil internal state if interval 0? No, we need interval for accuracy usually,
	// but in a loop 0 should give diff since last call if it works that way.
	// Safest is to rely on the ticker interval effectively providing the gap.)
	// Actually cpu.Percent(0, false) returns 0 on first call. Subsequent calls work.
	c, err := cpu.Percent(0, false)
	if err != nil {
		log.Printf("Error collecting cpu stats: %v", err)
		return
	}

	d, err := disk.Usage("/")
	if err != nil {
		log.Printf("Error collecting disk stats: %v", err)
		return
	}

	cpuVal := 0.0
	if len(c) > 0 {
		cpuVal = c[0]
	}

	sc.mu.Lock()
	sc.systemStats = &models.SystemStats{
		CPUPercent:    cpuVal,
		MemoryTotal:   v.Total,
		MemoryUsed:    v.Used,
		MemoryPercent: v.UsedPercent,
		DiskTotal:     d.Total,
		DiskUsed:      d.Used,
		DiskPercent:   d.UsedPercent,
	}
	sc.mu.Unlock()
}

func (sc *StatsCollector) collect() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Back off after a failure, and only announce a change of state. See the
	// dockerState field for why a missing daemon must not be a log line per tick.
	if sc.dockerState == "down" && time.Since(sc.lastProbe) < dockerRetryAfter {
		return
	}
	sc.lastProbe = time.Now()

	// 1. List running containers
	containers, err := sc.client.ContainerList(ctx, container.ListOptions{}) // Default lists only running
	if err != nil {
		if sc.dockerState != "down" {
			log.Printf("Local Docker daemon unavailable, container stats from the local stack disabled: %v", err)
		}
		sc.dockerState = "down"
		return
	}
	if sc.dockerState != "up" {
		log.Println("Local Docker daemon available, collecting local container stats")
	}
	sc.dockerState = "up"

	// 2. Fetch stats for each
	var wg sync.WaitGroup
	// Map to store new raw stats temporarily to update prevRawStats safely at the end
	newRawStats := make(map[string]*types.StatsJSON)
	var rawMu sync.Mutex

	// Semaphore to limit concurrency
	sem := make(chan struct{}, 10)

	for _, c := range containers {
		wg.Add(1)
		go func(cid string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			stats, err := sc.client.ContainerStats(ctx, cid, false) // stream=false
			if err != nil {
				return
			}
			defer stats.Body.Close()

			var v types.StatsJSON
			if err := json.NewDecoder(stats.Body).Decode(&v); err != nil {
				return
			}

			rawMu.Lock()
			newRawStats[cid] = &v
			rawMu.Unlock()

		}(c.ID)
	}
	wg.Wait()

	// 3. Update Cache with calculated metrics
	sc.mu.Lock()
	defer sc.mu.Unlock()

	// Prune old stats for containers that are no longer running
	validIDs := make(map[string]bool)
	for _, c := range containers {
		validIDs[c.ID] = true
	}
	for id := range sc.stats {
		if !validIDs[id] {
			delete(sc.stats, id)
			delete(sc.prevRawStats, id)
		}
	}

	for id, current := range newRawStats {
		previous, exists := sc.prevRawStats[id]

		// Improve CPU calculation:
		// Use current vs previous fetch if available
		// If not, try to use PreCPUStats from the current fetch (though often 0 for one-shot)

		// Actually, for one-shot, current.PreCPUStats is usually empty/zero.
		// So we MUST use our cached 'previous' raw stats to calculate delta.

		cpuUsage := "0.00%"
		if exists {
			cpuUsage = calculateCPUPercentFromDelta(previous, current)
		} else if current.PreCPUStats.CPUUsage.TotalUsage > 0 {
			// Fallback if PreCPUStats happens to be populated (rare for stream=false)
			cpuUsage = calculateCPUPercent(current)
		}

		sc.stats[id] = &ContainerStats{
			CPUUsage:    cpuUsage,
			MemoryUsage: calculateMemUsage(current),
			DiskIO:      calculateDiskIO(current),
			LastUpdated: time.Now(),
		}

		// Update previous raw stats for next iteration
		sc.prevRawStats[id] = current
	}
}

func (sc *StatsCollector) GetStats(containerID string) *ContainerStats {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if s, ok := sc.stats[containerID]; ok {
		return s
	}
	return nil
}

func (sc *StatsCollector) GetSystemStats() *models.SystemStats {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sc.systemStats
}

// --- Logic Duplication but needed for independent calculation ---

func calculateCPUPercentFromDelta(vMainPre *types.StatsJSON, vMain *types.StatsJSON) string {
	var (
		cpuPercent = 0.0
		// Calculate delta between our manual snapshots
		cpuDelta    = float64(vMain.CPUStats.CPUUsage.TotalUsage) - float64(vMainPre.CPUStats.CPUUsage.TotalUsage)
		systemDelta = float64(vMain.CPUStats.SystemUsage) - float64(vMainPre.CPUStats.SystemUsage)
		onlineCPUs  = float64(vMain.CPUStats.OnlineCPUs)
	)

	if onlineCPUs == 0.0 {
		onlineCPUs = float64(len(vMain.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0.0 && cpuDelta > 0.0 {
		cpuPercent = (cpuDelta / systemDelta) * onlineCPUs * 100.0
	}
	return fmt.Sprintf("%.2f%%", cpuPercent)
}

func calculateCPUPercent(v *types.StatsJSON) string {
	// Standard calculation using internal PreCPUStats
	var (
		cpuPercent  = 0.0
		cpuDelta    = float64(v.CPUStats.CPUUsage.TotalUsage) - float64(v.PreCPUStats.CPUUsage.TotalUsage)
		systemDelta = float64(v.CPUStats.SystemUsage) - float64(v.PreCPUStats.SystemUsage)
		onlineCPUs  = float64(v.CPUStats.OnlineCPUs)
	)

	if onlineCPUs == 0.0 {
		onlineCPUs = float64(len(v.CPUStats.CPUUsage.PercpuUsage))
	}
	if systemDelta > 0.0 && cpuDelta > 0.0 {
		cpuPercent = (cpuDelta / systemDelta) * onlineCPUs * 100.0
	}
	return fmt.Sprintf("%.2f%%", cpuPercent)
}

func calculateMemUsage(v *types.StatsJSON) string {
	mem := float64(v.MemoryStats.Usage)
	return formatBytes(mem)
}

func calculateDiskIO(v *types.StatsJSON) string {
	var read, write uint64
	for _, bio := range v.BlkioStats.IoServiceBytesRecursive {
		if strings.EqualFold(bio.Op, "Read") {
			read += bio.Value
		}
		if strings.EqualFold(bio.Op, "Write") {
			write += bio.Value
		}
	}
	return fmt.Sprintf("%s / %s", formatBytes(float64(read)), formatBytes(float64(write)))
}

func formatBytes(bytes float64) string {
	if bytes == 0 {
		return "0 B"
	}
	const k = 1024
	sizes := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for bytes >= k && i < len(sizes)-1 {
		bytes /= k
		i++
	}
	return fmt.Sprintf("%.2f %s", bytes, sizes[i])
}
