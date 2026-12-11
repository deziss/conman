package chstore

import "conman-backend/internal/tsdb"

// Row builders turn tsdb rows into column maps keyed by the table's column
// names. Nullable columns take pointers (nil is NULL). TestRowKeysMatchColumns
// checks that every map has exactly the columns of its table.

func f64p(v float64) *float64 { return &v }

func containerRows(in []tsdb.ContainerSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, s := range in {
		out = append(out, map[string]any{
			"time": s.Time, "agent_id": s.AgentID, "container_id": s.ContainerID, "container_name": s.ContainerName,
			"cpu_percent": s.CPUPercent, "memory_usage": s.MemoryUsage, "memory_limit": s.MemoryLimit,
			"memory_percent": s.MemoryPercent, "network_rx": s.NetworkRx, "network_tx": s.NetworkTx,
			"block_read": s.BlockRead, "block_write": s.BlockWrite, "pids": s.PIDs,
			"net_rx_rate": s.NetRxRate, "net_tx_rate": s.NetTxRate,
			"blk_read_rate": s.BlkReadRate, "blk_write_rate": s.BlkWriteRate,
			"gpu_percent": s.GPUPercent, "gpu_memory_used": s.GPUMemoryUsed,
		})
	}
	return out
}

func stateRows(in []tsdb.ContainerStateSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, s := range in {
		out = append(out, map[string]any{
			"time": s.Time, "agent_id": s.AgentID, "container_id": s.ContainerID, "container_name": s.ContainerName,
			"image": s.Image, "state": s.State, "health": s.Health, "restart_count": int64(s.RestartCount),
			"started_at": s.StartedAt, "exit_code": int64(s.ExitCode), "oom_killed": s.OOMKilled,
		})
	}
	return out
}

func hostRows(in []tsdb.HostSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, s := range in {
		out = append(out, map[string]any{
			"time": s.Time, "agent_id": s.AgentID,
			"cpu_percent": f64p(s.CPUPercent), "memory_percent": f64p(s.MemoryPercent),
			"memory_used": f64p(s.MemoryUsed), "memory_total": f64p(s.MemoryTotal),
			"disk_used": f64p(s.DiskUsed), "disk_total": f64p(s.DiskTotal), "disk_percent": f64p(s.DiskPercent),
			"net_rx_rate": s.NetRxRate, "net_tx_rate": s.NetTxRate,
			"disk_read_rate": s.DiskReadRate, "disk_write_rate": s.DiskWriteRate,
			"gpu_util": s.GPUUtil, "gpu_memory_used": s.GPUMemoryUsed,
		})
	}
	return out
}

func gpuRows(in []tsdb.GPUSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, g := range in {
		out = append(out, map[string]any{
			"time": g.Time, "agent_id": g.AgentID, "gpu_index": int64(g.GPUIndex),
			"gpu_uuid": g.GPUUUID, "gpu_name": g.GPUName, "util_percent": g.UtilPercent,
			"memory_used": g.MemoryUsed, "memory_total": g.MemoryTotal,
			"temperature_c": g.TemperatureC, "power_w": g.PowerW,
		})
	}
	return out
}

func inventoryRows(in []tsdb.InventorySample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, v := range in {
		out = append(out, map[string]any{
			"time": v.Time, "agent_id": v.AgentID,
			"containers_total": int64(v.ContainersTotal), "containers_running": int64(v.ContainersRunning),
			"containers_stopped": int64(v.ContainersStopped), "containers_paused": int64(v.ContainersPaused),
			"containers_restarting": int64(v.ContainersRestarting), "containers_unhealthy": int64(v.ContainersUnhealthy),
			"images_count": int64(v.ImagesCount), "images_size": v.ImagesSize,
			"images_unique_size": v.ImagesUniqueSize, "images_unused_count": int64(v.ImagesUnusedCount),
			"images_unused_size": v.ImagesUnusedSize, "images_dangling_count": int64(v.ImagesDanglingCount),
			"images_dangling_size": v.ImagesDanglingSize, "volumes_count": int64(v.VolumesCount),
			"volumes_size": v.VolumesSize, "volumes_unused_count": int64(v.VolumesUnusedCount),
			"networks_count": int64(v.NetworksCount), "disk_images": v.DiskImages,
			"disk_containers": v.DiskContainers, "disk_volumes": v.DiskVolumes,
			"disk_build_cache": v.DiskBuildCache, "disk_layers": v.DiskLayers,
		})
	}
	return out
}

func volumeRows(in []tsdb.VolumeSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, v := range in {
		out = append(out, map[string]any{
			"time": v.Time, "agent_id": v.AgentID, "name": v.Name, "driver": v.Driver,
			"mountpoint": v.Mountpoint, "size": v.Size, "ref_count": v.RefCount,
			"unused": v.Unused, "used_by": v.UsedBy,
		})
	}
	return out
}

func imageEventRows(in []tsdb.ImageEvent) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, e := range in {
		out = append(out, map[string]any{
			"time": e.Time, "agent_id": e.AgentID, "image_id": e.ImageID, "action": e.Action,
			"ref": e.Ref, "size": e.Size, "reclaimed": e.Reclaimed,
		})
	}
	return out
}

func buildCacheRows(in []tsdb.BuildCacheSample) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, b := range in {
		out = append(out, map[string]any{
			"time": b.Time, "agent_id": b.AgentID,
			"total_size": b.TotalSize, "in_use_size": b.InUseSize, "reclaimable_size": b.ReclaimableSize,
			"records": int64(b.Records), "created_bytes": b.CreatedBytes, "created_records": int64(b.CreatedRecords),
			"reused_bytes": b.ReusedBytes, "reused_records": int64(b.ReusedRecords),
			"removed_bytes": b.RemovedBytes, "removed_records": int64(b.RemovedRecords),
		})
	}
	return out
}

func containerEventRows(in []tsdb.ContainerEventRow) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, e := range in {
		out = append(out, map[string]any{
			"time": e.Time, "agent_id": e.AgentID, "container_id": e.ContainerID, "action": e.Action,
			"container_name": e.ContainerName, "exit_code": int64(e.ExitCode), "health": e.Health,
		})
	}
	return out
}
