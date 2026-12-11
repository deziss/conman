// Wire types for the Phase 5 swarm services API (docs/plans/2026-12-11-phase5-swarm-contract.md).
// Services are raw agent facts; the server adds scope_key when it lists clusters.

export type SwarmServiceMode = 'replicated' | 'global' | 'replicated-job' | 'global-job';

export type SwarmUpdateState =
  | ''
  | 'updating'
  | 'paused'
  | 'completed'
  | 'rollback_started'
  | 'rollback_paused'
  | 'rollback_completed';

export interface SwarmService {
  id: string;
  name: string;
  /** com.docker.stack.namespace, or "" for services not created by a stack. */
  stack: string;
  mode: SwarmServiceMode | string;
  desired: number;
  running: number;
  image: string;
  update_state: SwarmUpdateState | string;
  update_message: string;
  /** RFC3339. */
  created_at: string;
  /** RFC3339. */
  updated_at: string;
  /** Omitted by the server when the service has no labels (protocol field is omitempty). */
  labels?: Record<string, string>;
}

/** A service as listed by GET /api/v1/swarm/clusters, with its scope key added by the server. */
export interface SwarmClusterService extends SwarmService {
  scope_key: string;
}

export interface SwarmManagerRef {
  host_id: string;
  host_name: string;
  reachable: boolean;
}

export interface SwarmCluster {
  cluster_id: string;
  managers: SwarmManagerRef[];
  services: SwarmClusterService[];
}

export interface SwarmClustersResponse {
  clusters: SwarmCluster[];
}

export interface SwarmTask {
  id: string;
  slot: number;
  node_id: string;
  state: string;
  desired_state: string;
  container_id: string;
  message: string;
  error: string;
  /** RFC3339. */
  updated_at: string;
}

export interface SwarmTasksResponse {
  tasks: SwarmTask[];
}

/** Body and response of POST .../scale. */
export interface SwarmScaleRequest {
  replicas: number;
}

export interface SwarmScaleResponse {
  id: string;
  replicas: number;
}
