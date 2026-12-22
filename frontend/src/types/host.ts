// Host and container facts reported by the agent (protocol HostInfo / Container).
// Everything beyond the original fields is optional: agents older than the
// capability rollout omit it, and the UI must treat that as "everything allowed".

export type CapabilityVia = 'native' | 'nerdctl' | 'cli' | 'file';

export interface HostCapability {
  supported: boolean;
  via?: CapabilityVia;
  reason?: string;
}

/** Keyed by capability name, e.g. `container.stop`, `image.prune`, `files.read`. */
export type HostCapabilities = Record<string, HostCapability>;

export interface SwarmInfo {
  node_id: string;
  cluster_id?: string;
  role?: string;
  is_manager: boolean;
}

/**
 * The agent's own verdict on whether containerd could be installed on its host.
 * Absent from agents older than the containerd bootstrap; the UI must then offer
 * nothing.
 */
export interface RuntimeInstallStatus {
  base_metal?: boolean;
  containerd_found?: boolean;
  can_install?: boolean;
  reason?: string;
}

export interface HostInfo {
  hostname?: string;
  os?: string;
  architecture?: string;
  runtime_type?: string;
  runtime_version?: string;
  docker_version?: string;
  runtime_root_dir?: string;
  storage_driver?: string;
  /** containerd namespace; absent for docker/podman agents. */
  namespace?: string;
  kernel?: string;
  kernel_version?: string;
  cpu_count?: number;
  cpus?: number;
  mem_total?: number;
  memory_total?: number;
  capabilities?: HostCapabilities;
  namespaces?: string[];
  swarm?: SwarmInfo;
  cluster_name?: string;
  runtime_install?: RuntimeInstallStatus;
}

/**
 * Host resource usage the agent pushes with each report.
 *
 * Absent entirely until the agent's first successful report, so every field is
 * optional and the UI must render "unknown" rather than 0 — a host that has not
 * reported yet is not an idle host.
 */
export interface SystemStats {
  cpu_percent?: number;
  memory_total?: number;
  memory_used?: number;
  memory_percent?: number;
  disk_total?: number;
  disk_used?: number;
  disk_percent?: number;
  network_rx?: number;
  network_tx?: number;
  disk_read?: number;
  disk_write?: number;
}

/**
 * The runtime's `system df` view as the agent reports it. Declared with only the
 * fields the UI reads; sizes are -1 when the runtime could not measure them,
 * which must render as "unknown" rather than 0.
 */
export interface DiskUsageReport {
  collected_at?: string;
  layers_size?: number;
  images_size?: number;
  containers_size?: number;
  volumes_size?: number;
  build_cache_size?: number;
  build_cache?: { id: string }[];
}

export interface Host {
  id: string;
  name: string;
  stats?: SystemStats;
  /**
   * The runtime's `system df` snapshot, refreshed on the agent's slower
   * disk-usage cadence (5 min by default). Absent until the first report, or
   * when the runtime cannot measure it.
   */
  disk_usage?: DiskUsageReport;
  host_info?: HostInfo;
  status: string;
  mode?: string;
  runtime_type?: string;
  /** ConMan build the agent reported at registration; absent for agents
   *  registered before the server recorded it. */
  agent_version?: string;
  last_heartbeat?: string;
  last_report?: string;
  /** Server-computed counts, present alongside `containers` on list responses. */
  running_containers?: number;
  total_containers?: number;
  image_count?: number;
  containers?: any[];
  images?: any[];
  volumes?: HostVolume[];
  networks?: HostNetwork[];
  /**
   * Per-container stats, keyed by container id. Only the single-host detail
   * response carries them; the list response omits them to stay small.
   */
  metrics?: Record<string, ContainerMetric>;
}

/**
 * A volume as the agent reports it. `usage_data.size` is the runtime's own
 * measurement and is -1 when the runtime could not size the volume, which is
 * not the same as an empty one.
 */
export interface HostVolume {
  name: string;
  driver?: string;
  mountpoint?: string;
  created_at?: string;
  labels?: Record<string, string>;
  usage_data?: { size: number; ref_count: number };
}

/** A network as the agent reports it. `containers` is how many are attached. */
export interface HostNetwork {
  id?: string;
  name: string;
  driver?: string;
  scope?: string;
  internal?: boolean;
  containers?: number;
  ipam?: { driver?: string; config?: { subnet?: string; gateway?: string }[] };
}

/**
 * Per-container stats on a host detail response, keyed by container id.
 * `memory_limit` is the raw cgroup value, so an unlimited container reports
 * MaxUint64 — treat anything above 2^63 as "no limit".
 */
export interface ContainerMetric {
  container_id?: string;
  container_name?: string;
  timestamp?: string;
  cpu_percent?: number;
  memory_usage?: number;
  memory_limit?: number;
  memory_percent?: number;
  network_rx?: number;
  network_tx?: number;
  block_read?: number;
  block_write?: number;
  pids?: number;
}

export type OwnershipKind = 'kubelet' | 'swarm' | 'compose' | 'replica_group' | 'podman_pod' | 'none';

/** Server-derived owner of a container (see backend workloads.DeriveOwnership). */
export interface ContainerOwnership {
  kind: OwnershipKind;
  scope?: string;
  workload?: string;
  workload_kind?: string;
  inferred?: boolean;
  pod?: string;
}
