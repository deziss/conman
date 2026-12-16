/**
 * Response shapes for the history and reports API (see
 * scratchpad reports-contract.md). Times are RFC3339 strings; `t` fields are
 * unix seconds. Sizes are bytes, rates are bytes/sec. A size of -1 means the
 * runtime could not report it.
 */

export type HistorySource = 'raw' | '5m' | '1h';

export interface HistoryContainerPoint {
  t: number;
  total: number;
  running: number;
  stopped: number;
  paused: number;
  restarting: number;
  unhealthy: number;
}

export interface HistoryImagePoint {
  t: number;
  count: number;
  size: number;
  unused_count: number;
  unused_size: number;
  dangling_count: number;
  dangling_size: number;
}

export interface HistoryVolumePoint {
  t: number;
  count: number;
  size: number;
  unused_count: number;
}

export interface HistoryNetworkPoint {
  t: number;
  count: number;
}

export interface HistoryDiskPoint {
  t: number;
  /** null for a bucket that has inventory samples but no host sample */
  host_used: number | null;
  host_total: number | null;
  host_percent: number | null;
  images: number;
  containers: number;
  volumes: number;
  build_cache: number;
}

export interface HistoryHostPoint {
  t: number;
  /** every field is null when the bucket has no value for it (no GPU, no sample) */
  cpu_percent: number | null;
  memory_percent: number | null;
  memory_used: number | null;
  net_rx_rate: number | null;
  net_tx_rate: number | null;
  disk_read_rate: number | null;
  disk_write_rate: number | null;
  gpu_util: number | null;
  gpu_memory_used: number | null;
}

/** Combined network throughput of every container on the host (summed per bucket). */
export interface HistoryContainerNetPoint {
  t: number;
  net_rx_rate: number | null;
  net_tx_rate: number | null;
}

export interface HistoryResponse {
  from: string;
  to: string;
  step: number;
  source: HistorySource;
  series: {
    containers: HistoryContainerPoint[];
    images: HistoryImagePoint[];
    volumes: HistoryVolumePoint[];
    networks: HistoryNetworkPoint[];
    disk: HistoryDiskPoint[];
    host: HistoryHostPoint[];
    container_net: HistoryContainerNetPoint[];
  };
}

/* ---------- Images report ---------- */

export type ImageEventAction = 'built' | 'pulled' | 'loaded' | 'removed' | 'pruned';

export interface ImageReportSummary {
  built_count: number;
  built_size: number;
  pulled_count: number;
  loaded_count: number;
  removed_count: number;
  removed_size: number;
  prune_runs: number;
  prune_reclaimed: number;
  images_count: number;
  images_size: number;
  images_unique_size: number;
  layers_size: number;
  unused_count: number;
  unused_size: number;
  dangling_count: number;
  dangling_size: number;
}

export interface BuildCacheSummary {
  total_size: number;
  in_use_size: number;
  reclaimable_size: number;
  records: number;
  created_bytes: number;
  created_records: number;
  reused_bytes: number;
  reused_records: number;
  removed_bytes: number;
  removed_records: number;
  pruned_reclaimed: number;
}

export interface ImageEvent {
  time: string;
  image_id: string;
  ref: string;
  action: ImageEventAction;
  size: number;
  reclaimed: number;
}

export interface UnusedImage {
  id: string;
  ref: string;
  size: number;
  /** unix seconds */
  created: number;
  dangling: boolean;
}

export interface ImagesReportResponse {
  from: string;
  to: string;
  step: number;
  supported: { build_cache: boolean; disk_usage: boolean };
  summary: ImageReportSummary;
  build_cache: BuildCacheSummary;
  events: ImageEvent[];
  unused: UnusedImage[];
}

/* ---------- Containers report ---------- */

export type WarningLevel = 'error' | 'warning';

export type WarningCode =
  | 'unhealthy'
  | 'restarting'
  | 'exited_nonzero'
  | 'oom_killed'
  | 'restart_loop'
  | 'high_memory'
  | 'high_cpu';

export interface ContainerWarning {
  level: WarningLevel;
  code: WarningCode;
  message: string;
}

export interface StatSummary {
  avg: number;
  min: number;
  max: number;
}

export interface ContainerEventCounts {
  oom: number;
  crashes: number;
  unhealthy: number;
  restarts: number;
  kills: number;
}

export interface ContainerReport {
  id: string;
  name: string;
  image: string;
  state: string;
  health: string;
  /** unix seconds, null when the runtime did not report a start time */
  started_at: number | null;
  uptime_seconds: number;
  /** null when the window has no state samples for the container */
  uptime_percent: number | null;
  restarts: number;
  restart_count_total: number;
  warnings: ContainerWarning[];
  events: ContainerEventCounts;
  cpu_percent: StatSummary | null;
  memory_bytes: StatSummary | null;
  memory_percent: StatSummary | null;
  disk_read_rate: StatSummary | null;
  disk_write_rate: StatSummary | null;
  net_rx_rate: StatSummary | null;
  net_tx_rate: StatSummary | null;
  gpu_percent: StatSummary | null;
  gpu_memory_bytes: StatSummary | null;
  size_rw: number;
  samples: number;
}

export interface ContainersReportResponse {
  from: string;
  to: string;
  step: number;
  containers: ContainerReport[];
}

export interface ContainerSeriesPoint {
  t: number;
  cpu_percent: number | null;
  memory_bytes: number | null;
  memory_percent: number | null;
  net_rx_rate: number | null;
  net_tx_rate: number | null;
  disk_read_rate: number | null;
  disk_write_rate: number | null;
  gpu_percent: number | null;
  gpu_memory_bytes: number | null;
}

export interface ContainerSeriesResponse {
  from: string;
  to: string;
  step: number;
  source: HistorySource;
  points: ContainerSeriesPoint[];
}

/* ---------- Volumes report ---------- */

export interface VolumeUsedBy {
  id: string;
  name: string;
  state: string;
}

export interface VolumeReport {
  name: string;
  driver: string;
  mountpoint: string;
  /** bytes, or -1 when unknown */
  size: number;
  size_start: number;
  growth: number;
  ref_count: number;
  used_by: VolumeUsedBy[];
  unused: boolean;
}

export interface VolumesReportResponse {
  from: string;
  to: string;
  step: number;
  supported: { sizes: boolean };
  summary: {
    count: number;
    total_size: number;
    unused_count: number;
    unused_size: number;
  };
  volumes: VolumeReport[];
}
