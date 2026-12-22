package agent

import (
	"context"
	"errors"
	"log"
	"time"

	"conman-agent/internal/runtime"
	"conman-agent/pkg/protocol"

	"github.com/docker/docker/api/types"
)

// mapDiskUsage converts the runtime's system df into the wire report. It keeps
// the raw breakdown; the backend derives reuse and growth from successive polls.
// Nil entries from the SDK are skipped.
func mapDiskUsage(du types.DiskUsage, now time.Time) *protocol.DiskUsageReport {
	rep := &protocol.DiskUsageReport{
		CollectedAt: now,
		LayersSize:  du.LayersSize,
		ImagesSize:  du.LayersSize,
	}

	for _, v := range du.Volumes {
		if v == nil {
			continue
		}
		vu := protocol.VolumeDiskUsage{Name: v.Name, Size: -1, RefCount: -1}
		if v.UsageData != nil {
			vu.Size = v.UsageData.Size
			vu.RefCount = v.UsageData.RefCount
		}
		if vu.Size > 0 {
			rep.VolumesSize += vu.Size
		}
		rep.Volumes = append(rep.Volumes, vu)
	}

	for _, img := range du.Images {
		if img == nil {
			continue
		}
		rep.Images = append(rep.Images, protocol.ImageDiskUsage{
			ID:         img.ID,
			Size:       img.Size,
			SharedSize: img.SharedSize,
			Containers: img.Containers,
		})
	}

	for _, c := range du.Containers {
		if c == nil {
			continue
		}
		rep.Containers = append(rep.Containers, protocol.ContainerDiskUsage{ID: c.ID, SizeRw: c.SizeRw})
		rep.ContainersSize += c.SizeRw
	}

	for _, r := range du.BuildCache {
		if r == nil {
			continue
		}
		rec := protocol.BuildCacheRecord{
			ID:          r.ID,
			Type:        r.Type,
			Description: r.Description,
			Size:        r.Size,
			InUse:       r.InUse,
			Shared:      r.Shared,
			UsageCount:  r.UsageCount,
			CreatedAt:   r.CreatedAt,
		}
		if r.LastUsedAt != nil {
			rec.LastUsedAt = *r.LastUsedAt
		}
		rep.BuildCache = append(rep.BuildCache, rec)
		rep.BuildCacheSize += r.Size
	}

	return rep
}

// pollDiskUsage runs one system df and stores the result for the next report.
// Runtimes without disk usage (Podman CLI) return ErrNotSupported, which is not
// an error here; containerd reports what it can and leaves the build cache empty
// when buildctl or its socket is absent.
func (a *Agent) pollDiskUsage(ctx context.Context) error {
	du, err := a.runtime.SystemDiskUsage(ctx)
	if err != nil {
		if errors.Is(err, runtime.ErrNotSupported) {
			return nil
		}
		return err
	}
	a.ext.setDiskUsage(mapDiskUsage(du, time.Now()))
	return nil
}

// runDiskUsagePoller polls system df every DISK_USAGE_INTERVAL. It polls once at
// startup so the first report after boot can carry the breakdown.
func (a *Agent) runDiskUsagePoller(ctx context.Context) {
	interval := a.cfg.DiskUsageInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := a.pollDiskUsage(ctx); err != nil {
			log.Printf("Error polling disk usage: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-ticker.C:
		}
	}
}
