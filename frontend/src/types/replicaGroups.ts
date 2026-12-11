// Wire types for the Phase 6 replica groups API (docs/plans/2026-12-11-phase6-replica-groups-contract.md).
// Field names are snake_case exactly as the server sends them.

export type ReplicaRestartPolicy = 'no' | 'on-failure' | 'always' | 'unless-stopped';
export type ReplicaPlacementStrategy = 'spread' | 'pack';
export type ReplicaProtocol = 'tcp' | 'udp';

export interface ReplicaPort {
  container_port: number;
  /** 0 asks the runtime for an ephemeral host port. */
  host_port: number;
  protocol: ReplicaProtocol;
}

export interface ReplicaResources {
  cpus: number;
  memory_mb: number;
}

export interface ReplicaTemplate {
  image: string;
  cmd: string[];
  /** `KEY=value` entries. */
  env: string[];
  ports: ReplicaPort[];
  /** Docker `-v` syntax: `src:dst[:ro]`. */
  volumes: string[];
  /** Keys starting with `io.conman.` are reserved and rejected by the server. */
  labels: Record<string, string>;
  resources: ReplicaResources;
  restart_policy: ReplicaRestartPolicy | string;
  network?: string;
}

export interface ReplicaPlacement {
  /** Agent ids. At least one. */
  host_ids: string[];
  strategy: ReplicaPlacementStrategy | string;
}

export interface ReplicaUpdatePolicy {
  /** Replicas that may be not-running at once during a rolling update (>= 1). */
  max_unavailable: number;
  /** Pause between rolling batches, in seconds (>= 0). */
  pause_seconds: number;
}

export interface ReplicaGroup {
  id: number;
  name: string;
  namespace: string;
  template: ReplicaTemplate;
  placement: ReplicaPlacement;
  /** 0..100. */
  desired: number;
  update: ReplicaUpdatePolicy;
  paused: boolean;
  /** Bumped on every template or placement change, not on scale. */
  generation: number;
  created_by?: string;
  created_at: string;
  updated_at: string;
}

export interface ReplicaInstance {
  index: number;
  agent_id: string;
  host_name: string;
  container_id: string;
  state: string;
  generation: number;
  restart_count: number;
}

/**
 * Who holds the replica-controller lease. `holder` is empty when nobody has taken it, `live` says whether the
 * lease has not expired, and `last_reconcile_at` is known only on the backend instance that holds it (else null).
 */
export interface ReplicaGroupController {
  holder: string;
  live: boolean;
  last_reconcile_at: string | null;
}

export interface ReplicaGroupStatus {
  running: number;
  /** Running and on the current generation. */
  ready: number;
  /** On the current generation. */
  updated: number;
  replicas: ReplicaInstance[];
  scope_key: string;
  controller?: ReplicaGroupController;
}

/** GroupView: the group plus its observed status. */
export interface ReplicaGroupView extends ReplicaGroup {
  status: ReplicaGroupStatus;
}

export interface ReplicaGroupsResponse {
  groups: ReplicaGroupView[];
}

/** Body of POST create and POST validate. Id, generation, paused and timestamps are server-owned. */
export interface ReplicaGroupDraft {
  name: string;
  namespace: string;
  template: ReplicaTemplate;
  placement: ReplicaPlacement;
  desired: number;
  update: ReplicaUpdatePolicy;
}

/**
 * Body of POST validate: the draft, plus the id of the group being edited. The server leaves that group out of
 * its duplicate-name check, so an edit does not report its own name as taken.
 */
export interface ReplicaGroupValidateBody extends ReplicaGroupDraft {
  id?: number;
}

/** Body of PUT: template, placement, update and desired. Name and namespace are the group's identity. */
export interface ReplicaGroupUpdateBody {
  template: ReplicaTemplate;
  placement: ReplicaPlacement;
  update: ReplicaUpdatePolicy;
  desired: number;
}

export interface ReplicaScaleRequest {
  replicas: number;
}

/** `keep` leaves the containers running; `remove` (the server default) deletes them. */
export type ReplicaDeleteMode = 'keep' | 'remove';

/** Reply to DELETE. `left` lists container ids that were not removed (all of them for `keep`, or those on unreachable hosts). */
export interface ReplicaDeleteResponse {
  deleted: boolean;
  containers: ReplicaDeleteMode;
  left: string[];
}

export interface ReplicaFieldError {
  field: string;
  message: string;
}

export interface ReplicaValidateResponse {
  ok: boolean;
  errors: ReplicaFieldError[];
}

/** Error body for 400 and 409 responses. */
export interface ReplicaErrorBody {
  error?: string;
  errors?: ReplicaFieldError[];
}
