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

export interface HostInfo {
  hostname?: string;
  os?: string;
  runtime_type?: string;
  runtime_version?: string;
  docker_version?: string;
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
}

export interface Host {
  id: string;
  name: string;
  host_info?: HostInfo;
  status: string;
  mode?: string;
  runtime_type?: string;
  /** ConMan build the agent reported at registration; absent for agents
   *  registered before the server recorded it. */
  agent_version?: string;
  last_heartbeat?: string;
  last_report?: string;
  containers?: any[];
  images?: any[];
  volumes?: any[];
  networks?: any[];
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
