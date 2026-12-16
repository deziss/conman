package tsdb

import "context"

// Store is the storage contract for agent history. Implementations: sqlstore
// (SQLite, PostgreSQL, TimescaleDB) and, later, chstore (ClickHouse). The
// contract suite in tsdb/storetest must pass for every implementation.
//
// Conventions:
//   - Write is idempotent for unique tables (ON CONFLICT DO NOTHING).
//   - Series methods return one Point per bucket that has data, ordered by T.
//     Plan comes from PlanFor; the store reads the table family named by
//     Plan.Source and buckets to Plan.Step.
//   - Aggregates over raw/rollup tables are averages of averages weighted by
//     sample counts for rollup sources, and plain avg/min/max for raw.
//   - RunMaintenance is called periodically by one process at a time. It
//     computes rollups and enforces retention. It must be safe to call from
//     several replicas at once.
type Store interface {
	// Name is a short backend label for logs.
	Name() string
	// Capabilities reports the backend's retention and layout.
	Capabilities() Capabilities
	// Init creates or migrates the schema. Safe to call more than once.
	Init(ctx context.Context) error
	// Write inserts a derived batch.
	Write(ctx context.Context, b *Batch) error

	// HostSeries returns host_samples columns (HostMetricKeys) per bucket.
	HostSeries(ctx context.Context, agentID string, r Range, p Plan) ([]Point, error)
	// InventorySeries returns inventory_samples columns (InventoryMetricKeys) per bucket.
	InventorySeries(ctx context.Context, agentID string, r Range, p Plan) ([]Point, error)
	// ContainerSeries returns container_metrics columns (ContainerMetricKeys)
	// per bucket for one container.
	ContainerSeries(ctx context.Context, agentID, containerID string, r Range, p Plan) ([]Point, error)
	// ContainerNetSeries returns the combined network throughput of every
	// container per bucket: net_rx_rate and net_tx_rate summed across the
	// containers that reported in that bucket.
	ContainerNetSeries(ctx context.Context, agentID string, r Range, p Plan) ([]Point, error)
	// ContainerSummary aggregates every container with samples in the window.
	ContainerSummary(ctx context.Context, agentID string, r Range, p Plan) ([]ContainerSummaryRow, error)
	// ContainerStates counts state samples per container in the window.
	ContainerStates(ctx context.Context, agentID string, r Range) ([]ContainerStateWindow, error)
	// ContainerEvents returns container lifecycle events in the window, oldest first.
	ContainerEvents(ctx context.Context, agentID string, r Range) ([]ContainerEventRow, error)
	// ImageEvents returns image lifecycle events (including build_cache_pruned) in the window.
	ImageEvents(ctx context.Context, agentID string, r Range) ([]ImageEvent, error)
	// BuildCacheSamples returns build-cache samples in the window, oldest first.
	BuildCacheSamples(ctx context.Context, agentID string, r Range) ([]BuildCacheSample, error)
	// VolumeSamples returns every volume sample in the window, oldest first.
	VolumeSamples(ctx context.Context, agentID string, r Range) ([]VolumeSample, error)
	// GPUSeries returns the per-GPU samples in the window, oldest first.
	GPUSamples(ctx context.Context, agentID string, r Range) ([]GPUSample, error)

	// RawMetrics serves the legacy /metrics endpoints, newest first.
	RawMetrics(ctx context.Context, q RawQuery) ([]MetricPoint, error)

	// RunMaintenance computes rollups and enforces retention.
	RunMaintenance(ctx context.Context) error
	// DeleteAgent removes every row for an agent.
	DeleteAgent(ctx context.Context, agentID string) error
	// Close releases resources the store owns (not the caller's DB handle).
	Close() error
}
