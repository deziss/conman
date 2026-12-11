// Wire types for the Phase 3 scopes API (docs/plans/2026-12-11-phase3-scopes-api-contract.md).
// Ownership reuses types/host.ts: the server derives it, the agent never sends it.

import type { ContainerOwnership } from './host';

export type ScopeKind = 'k8s' | 'swarm' | 'conman' | 'podman' | 'compose' | 'containerd' | 'standalone';

export interface ScopeHostRef {
  id: string;
  name: string;
}

export interface ScopeSummary {
  /** `<kind>/...`, e.g. `k8s/default/payments`. Passed URL-encoded as the `key` query param. */
  key: string;
  kind: ScopeKind;
  cluster: string;
  name: string;
  hosts: ScopeHostRef[];
  containers: { running: number; total: number };
  pods: number;
  workloads: number;
  restarts_1h: number;
  ooms_1h: number;
  crashloop: boolean;
  last_event_at: string | null;
  /** False when the scope's snapshot is older than the freshness window. */
  fresh: boolean;
}

export interface ScopeContainer {
  id: string;
  name: string;
  host_id: string;
  host_name: string;
  state: string;
  status: string;
  image: string;
  restart_count: number;
  namespace: string;
  ownership: ContainerOwnership | null;
  crashloop: boolean;
}

export interface ScopePod {
  name: string;
  uid: string;
  namespace: string;
  host_id: string;
  host_name: string;
  state: string;
  restarts: number;
  containers: ScopeContainer[];
  /** Sandbox labels, an accepted addition to the contract. The server always sends an object. */
  labels?: Record<string, string>;
}

export interface ScopeWorkload {
  name: string;
  kind: string;
  inferred: boolean;
  owner_kind: string;
  desired: number | null;
  running: number;
  pods: ScopePod[];
  /** Containers that belong to the workload but have no pod. */
  containers: ScopeContainer[];
}

export interface ScopeDetail {
  scope: ScopeSummary;
  workloads: ScopeWorkload[];
}

export interface ScopeEvent {
  /** Numeric row id (the backend sends a JSON number). */
  id: number;
  ts: string;
  host_id: string;
  host_name: string;
  scope_key: string;
  workload: string;
  pod: string;
  container_id: string;
  container_name: string;
  runtime_ns: string;
  action: string;
  exit_code: number | null;
  reason: string;
  source: string;
}

export interface KubectlHint {
  label: string;
  command: string;
}

export interface ScopeStreamFrame {
  type: 'event' | 'error';
  event?: ScopeEvent;
  message?: string;
}

/** Browser-facing consolidated log stream (WS /api/v1/scopes/logs), per docs/plans/2026-12-11-phase4-logs-contract.md. */
export interface ScopeLogSource {
  id: string;
  name: string;
  pod: string;
  workload: string;
  host_id: string;
  host_name: string;
  /** Server-assigned palette index, 0..11. */
  color: number;
}

export interface ScopeLogLine {
  /** Container id, matching ScopeLogSource.id. */
  c: string;
  /** RFC3339Nano timestamp. */
  t: string;
  s: string;
  m: string;
  late?: boolean;
}

export type ScopeLogFrame =
  | { type: 'sources'; containers: ScopeLogSource[] }
  | { type: 'lines'; lines: ScopeLogLine[] }
  | { type: 'dropped'; c: string; n: number }
  | { type: 'status'; agent: string; state: 'connected' | 'unreachable' | 'closed' | 'error'; message?: string }
  | { type: 'skew'; agent: string; ms: number }
  | { type: 'error'; message?: string };
