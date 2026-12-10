// Package tsdb holds the time-series model for agent history: row types written
// from agent reports, the deriver that turns successive reports into samples
// and events, and the Store interface both the SQL and (later) ClickHouse
// backends implement.
//
// All times are stored and returned in UTC.
package tsdb

import (
	"time"
)

// ---------------------------------------------------------------------------
// Row types. Each maps to one table. Tables with a unique key carry a
// uniqueIndex tag so inserts can use ON CONFLICT DO NOTHING.
// ---------------------------------------------------------------------------

// MetricPoint is the legacy row shape returned by GET /agents/{id}/metrics and
// /metrics/containers/{id}. Its JSON (no tags, Go field names) must not change.
// It maps to the same table as ContainerSample.
type MetricPoint struct {
	Time          time.Time `gorm:"index:idx_metrics_time;index:idx_metrics_lookup,priority:3;not null"`
	AgentID       string    `gorm:"index:idx_metrics_lookup,priority:1;not null"`
	ContainerID   string    `gorm:"index:idx_metrics_lookup,priority:2;not null"`
	ContainerName string
	CPUPercent    float64
	MemoryUsage   uint64
	MemoryLimit   uint64
	MemoryPercent float64
	NetworkRx     uint64
	NetworkTx     uint64
	BlockRead     uint64
	BlockWrite    uint64
	PIDs          uint64
}

// TableName keeps the historical table name.
func (MetricPoint) TableName() string { return "container_metrics" }

// ContainerSample is one container's sample at report time. Rate columns are
// derived from cumulative counters and are nil when there is no usable
// previous sample. GPU columns are nil when the host has no GPU telemetry.
type ContainerSample struct {
	Time          time.Time `gorm:"index:idx_metrics_time;index:idx_metrics_lookup,priority:3;not null"`
	AgentID       string    `gorm:"index:idx_metrics_lookup,priority:1;not null"`
	ContainerID   string    `gorm:"index:idx_metrics_lookup,priority:2;not null"`
	ContainerName string
	CPUPercent    float64
	MemoryUsage   uint64
	MemoryLimit   uint64
	MemoryPercent float64
	NetworkRx     uint64
	NetworkTx     uint64
	BlockRead     uint64
	BlockWrite    uint64
	PIDs          uint64
	NetRxRate     *float64
	NetTxRate     *float64
	BlkReadRate   *float64
	BlkWriteRate  *float64
	GPUPercent    *float64
	GPUMemoryUsed *float64
}

// TableName is the same table as MetricPoint.
func (ContainerSample) TableName() string { return "container_metrics" }

// ContainerStateSample is a container's lifecycle state, written once a minute.
type ContainerStateSample struct {
	Time          time.Time `gorm:"uniqueIndex:ux_container_state,priority:3;not null"`
	AgentID       string    `gorm:"uniqueIndex:ux_container_state,priority:1;not null"`
	ContainerID   string    `gorm:"uniqueIndex:ux_container_state,priority:2;not null"`
	ContainerName string
	Image         string
	State         string `gorm:"size:32"`
	Health        string `gorm:"size:32"`
	RestartCount  int
	StartedAt     *time.Time
	ExitCode      int
	OOMKilled     bool
}

func (ContainerStateSample) TableName() string { return "container_state_samples" }

// HostSample is the host's CPU/memory/disk/network state at report time.
type HostSample struct {
	Time          time.Time `gorm:"index:idx_host_samples_time;index:idx_host_samples_lookup,priority:2;not null"`
	AgentID       string    `gorm:"index:idx_host_samples_lookup,priority:1;not null"`
	CPUPercent    float64
	MemoryPercent float64
	MemoryUsed    float64
	MemoryTotal   float64
	DiskUsed      float64
	DiskTotal     float64
	DiskPercent   float64
	NetRxRate     *float64
	NetTxRate     *float64
	DiskReadRate  *float64
	DiskWriteRate *float64
	GPUUtil       *float64
	GPUMemoryUsed *float64
}

func (HostSample) TableName() string { return "host_samples" }

// GPUSample is one NVIDIA device at report time.
type GPUSample struct {
	Time         time.Time `gorm:"index:idx_gpu_samples_lookup,priority:2;not null"`
	AgentID      string    `gorm:"index:idx_gpu_samples_lookup,priority:1;not null"`
	GPUIndex     int
	GPUUUID      string `gorm:"size:128"`
	GPUName      string `gorm:"size:256"`
	UtilPercent  float64
	MemoryUsed   float64
	MemoryTotal  float64
	TemperatureC float64
	PowerW       float64
}

func (GPUSample) TableName() string { return "gpu_samples" }

// InventorySample is the host inventory, written once a minute per agent.
type InventorySample struct {
	Time                 time.Time `gorm:"uniqueIndex:ux_inventory_samples,priority:2;not null"`
	AgentID              string    `gorm:"uniqueIndex:ux_inventory_samples,priority:1;not null"`
	ContainersTotal      int
	ContainersRunning    int
	ContainersStopped    int
	ContainersPaused     int
	ContainersRestarting int
	ContainersUnhealthy  int
	ImagesCount          int
	ImagesSize           int64
	ImagesUniqueSize     int64
	ImagesUnusedCount    int
	ImagesUnusedSize     int64
	ImagesDanglingCount  int
	ImagesDanglingSize   int64
	VolumesCount         int
	VolumesSize          int64
	VolumesUnusedCount   int
	NetworksCount        int
	DiskImages           int64
	DiskContainers       int64
	DiskVolumes          int64
	DiskBuildCache       int64
	DiskLayers           int64
}

func (InventorySample) TableName() string { return "inventory_samples" }

// VolumeSample is a volume's size and usage, written per disk-usage poll.
type VolumeSample struct {
	Time       time.Time `gorm:"index:idx_volume_samples_lookup,priority:2;not null"`
	AgentID    string    `gorm:"index:idx_volume_samples_lookup,priority:1;not null"`
	Name       string    `gorm:"index:idx_volume_samples_lookup,priority:3;size:256;not null"`
	Driver     string    `gorm:"size:64"`
	Mountpoint string    `gorm:"size:1024"`
	Size       int64     // bytes; -1 when unknown
	RefCount   int64
	Unused     bool
	UsedBy     string `gorm:"type:text"` // JSON array of {"id","name","state"}
}

func (VolumeSample) TableName() string { return "volume_samples" }

// ImageEvent actions. build_cache_pruned carries the reclaimed bytes of a
// builder prune; the reports API folds it into build-cache totals.
const (
	ImageActionBuilt            = "built"
	ImageActionPulled           = "pulled"
	ImageActionLoaded           = "loaded"
	ImageActionRemoved          = "removed"
	ImageActionPruned           = "pruned"
	ImageActionBuildCachePruned = "build_cache_pruned"
)

// ImageEvent is an image lifecycle fact: built, pulled, loaded, removed, or a
// prune run with the bytes it reclaimed.
type ImageEvent struct {
	Time      time.Time `gorm:"uniqueIndex:ux_image_events,priority:4;index;not null"`
	AgentID   string    `gorm:"uniqueIndex:ux_image_events,priority:1;not null"`
	ImageID   string    `gorm:"uniqueIndex:ux_image_events,priority:2;size:128;not null"`
	Action    string    `gorm:"uniqueIndex:ux_image_events,priority:3;size:32;not null"`
	Ref       string    `gorm:"size:512"`
	Size      int64
	Reclaimed int64
}

func (ImageEvent) TableName() string { return "image_events" }

// BuildCacheSample holds the build-cache totals at a disk-usage poll and the
// deltas since the previous poll. The first poll for an agent is a baseline:
// its deltas are zero.
type BuildCacheSample struct {
	Time            time.Time `gorm:"index:idx_build_cache_samples_lookup,priority:2;not null"`
	AgentID         string    `gorm:"index:idx_build_cache_samples_lookup,priority:1;not null"`
	TotalSize       int64
	InUseSize       int64
	ReclaimableSize int64
	Records         int
	CreatedBytes    int64
	CreatedRecords  int
	ReusedBytes     int64
	ReusedRecords   int
	RemovedBytes    int64
	RemovedRecords  int
}

func (BuildCacheSample) TableName() string { return "build_cache_samples" }

// ContainerEventRow is a container lifecycle event: die (with exit code), oom,
// health_status, restart, kill or start.
type ContainerEventRow struct {
	Time          time.Time `gorm:"uniqueIndex:ux_container_events,priority:4;index;not null"`
	AgentID       string    `gorm:"uniqueIndex:ux_container_events,priority:1;not null"`
	ContainerID   string    `gorm:"uniqueIndex:ux_container_events,priority:2;size:128;not null"`
	Action        string    `gorm:"uniqueIndex:ux_container_events,priority:3;size:32;not null"`
	ContainerName string    `gorm:"size:256"`
	ExitCode      int
	Health        string `gorm:"size:32"`
}

func (ContainerEventRow) TableName() string { return "container_events" }

// Batch is everything derived from one report or one event. Store.Write
// inserts each non-empty slice.
type Batch struct {
	AgentID          string
	ContainerSamples []ContainerSample
	StateSamples     []ContainerStateSample
	HostSamples      []HostSample
	GPUSamples       []GPUSample
	Inventory        []InventorySample
	Volumes          []VolumeSample
	ImageEvents      []ImageEvent
	BuildCache       []BuildCacheSample
	ContainerEvents  []ContainerEventRow
}

// Empty reports whether the batch carries no rows.
func (b *Batch) Empty() bool {
	return b == nil || (len(b.ContainerSamples) == 0 && len(b.StateSamples) == 0 &&
		len(b.HostSamples) == 0 && len(b.GPUSamples) == 0 && len(b.Inventory) == 0 &&
		len(b.Volumes) == 0 && len(b.ImageEvents) == 0 && len(b.BuildCache) == 0 &&
		len(b.ContainerEvents) == 0)
}

// ---------------------------------------------------------------------------
// Metric keys. These are the column names used by series and rollups. They are
// the single source of truth for which numeric columns get avg/min/max rollups.
// ---------------------------------------------------------------------------

// ContainerMetricKeys are the numeric container_metrics columns that are
// rolled up and queried.
var ContainerMetricKeys = []string{
	"cpu_percent", "memory_usage", "memory_percent",
	"net_rx_rate", "net_tx_rate", "blk_read_rate", "blk_write_rate",
	"gpu_percent", "gpu_memory_used",
}

// HostMetricKeys are the numeric host_samples columns that are rolled up.
var HostMetricKeys = []string{
	"cpu_percent", "memory_percent", "memory_used", "memory_total",
	"disk_used", "disk_total", "disk_percent",
	"net_rx_rate", "net_tx_rate", "disk_read_rate", "disk_write_rate",
	"gpu_util", "gpu_memory_used",
}

// InventoryMetricKeys are the numeric inventory_samples columns that are rolled up.
var InventoryMetricKeys = []string{
	"containers_total", "containers_running", "containers_stopped", "containers_paused",
	"containers_restarting", "containers_unhealthy",
	"images_count", "images_size", "images_unique_size", "images_unused_count",
	"images_unused_size", "images_dangling_count", "images_dangling_size",
	"volumes_count", "volumes_size", "volumes_unused_count", "networks_count",
	"disk_images", "disk_containers", "disk_volumes", "disk_build_cache", "disk_layers",
}

// ---------------------------------------------------------------------------
// Query types.
// ---------------------------------------------------------------------------

// Range is a half-open query window [From, To).
type Range struct {
	From time.Time
	To   time.Time
}

// Source names the table family a query reads from.
type Source string

const (
	SourceRaw Source = "raw"
	Source5m  Source = "5m"
	Source1h  Source = "1h"
)

// Plan is the source and bucket width chosen for a series query.
type Plan struct {
	Source Source
	Step   time.Duration
}

// Capabilities describes a backend. Retention values are what the backend
// keeps; PlanFor uses them to pick a source.
type Capabilities struct {
	Backend     string        // e.g. "sql/sqlite", "sql/postgres", "sql/timescale", "clickhouse"
	Hypertables bool          // time tables are partitioned by time (Timescale)
	Raw         time.Duration // raw sample retention
	FiveMinute  time.Duration // 5-minute rollup retention
	Hourly      time.Duration // 1-hour rollup and event retention
}

// Retention is the configured retention for the three tiers.
type Retention struct {
	Raw        time.Duration
	FiveMinute time.Duration
	Hourly     time.Duration
}

// Resolution returns the bucket width of a source.
func (s Source) Resolution() time.Duration {
	switch s {
	case Source5m:
		return 5 * time.Minute
	case Source1h:
		return time.Hour
	default:
		return 10 * time.Second
	}
}

// PlanFor chooses the source for a window. Raw is used for windows up to six
// hours that are still inside raw retention, 5-minute rollups up to seven days,
// and 1-hour rollups beyond that. Step aims for about 240 points and is a
// multiple of the source resolution.
func PlanFor(r Range, now time.Time, c Capabilities) Plan {
	span := r.To.Sub(r.From)
	var src Source
	switch {
	case span <= 6*time.Hour && !r.From.Before(now.Add(-c.Raw)):
		src = SourceRaw
	case span <= 7*24*time.Hour && !r.From.Before(now.Add(-c.FiveMinute)):
		src = Source5m
	default:
		src = Source1h
	}
	res := src.Resolution()
	step := span / 240
	if step < res {
		step = res
	}
	if rem := step % res; rem != 0 {
		step += res - rem
	}
	return Plan{Source: src, Step: step}
}

// Point is one bucket of a series. V holds the bucket average per column;
// a missing key means no data in that bucket (report null).
type Point struct {
	T time.Time
	V map[string]float64
}

// Agg is avg/min/max for one column over a window. Valid is false when the
// column had no data.
type Agg struct {
	Avg, Min, Max float64
	Valid         bool
}

// ContainerSummaryRow aggregates one container over a window.
type ContainerSummaryRow struct {
	ContainerID   string
	ContainerName string
	Samples       int64
	Metrics       map[string]Agg // keyed by ContainerMetricKeys
}

// ContainerStateWindow counts state samples for one container over a window.
type ContainerStateWindow struct {
	ContainerID    string
	Samples        int64
	RunningSamples int64
	RestartMin     int
	RestartMax     int
}

// RawQuery is the legacy filter used by the raw metrics endpoints.
type RawQuery struct {
	AgentID     string
	ContainerID string
	From        time.Time
	To          time.Time
	Limit       int // default 1000
}
