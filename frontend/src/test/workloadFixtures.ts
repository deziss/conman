// Fixtures shaped exactly like docs/plans/2026-12-11-phase3-scopes-api-contract.md.
import type { ScopeContainer, ScopeDetail, ScopeEvent, ScopeSummary } from '../types/workloads';
import type { Host } from '../types/host';

export const HOST_A: Host = { id: 'agent-a', name: 'node-a', status: 'online' };
export const HOST_B: Host = { id: 'agent-b', name: 'node-b', status: 'online' };

export const scopeSummaries: ScopeSummary[] = [
  {
    key: 'k8s/prod/payments',
    kind: 'k8s',
    cluster: 'prod',
    name: 'payments',
    hosts: [{ id: 'agent-a', name: 'node-a' }],
    containers: { running: 2, total: 3 },
    pods: 2,
    workloads: 1,
    restarts_1h: 4,
    ooms_1h: 1,
    crashloop: true,
    last_event_at: new Date(Date.now() - 5 * 60_000).toISOString(),
    fresh: true,
  },
  {
    key: 'compose/agent-b/shop',
    kind: 'compose',
    cluster: '',
    name: 'shop',
    hosts: [{ id: 'agent-b', name: 'node-b' }],
    containers: { running: 3, total: 3 },
    pods: 0,
    workloads: 1,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: null,
    fresh: false,
  },
  {
    key: 'standalone/agent-b',
    kind: 'standalone',
    cluster: '',
    name: 'node-b standalone',
    hosts: [{ id: 'agent-b', name: 'node-b' }],
    containers: { running: 1, total: 1 },
    pods: 0,
    workloads: 0,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: null,
    fresh: true,
  },
];

export const containerRunning: ScopeContainer = {
  id: 'c1',
  name: 'payments-api-7f9',
  host_id: 'agent-a',
  host_name: 'node-a',
  state: 'running',
  status: 'Up 2 hours',
  image: 'payments:1.4',
  restart_count: 4,
  namespace: 'prod',
  ownership: { kind: 'kubelet', scope: 'prod', workload: 'payments', workload_kind: 'Deployment', inferred: true, pod: 'payments-7f9' },
  crashloop: true,
};

export const containerStandalone: ScopeContainer = {
  id: 'c2',
  name: 'payments-sidecar',
  host_id: 'agent-b',
  host_name: 'node-b',
  state: 'exited',
  status: 'Exited (1)',
  image: 'sidecar:2',
  restart_count: 0,
  namespace: 'prod',
  ownership: { kind: 'kubelet', scope: 'prod', workload: 'payments', workload_kind: 'Deployment', inferred: true, pod: 'payments-7f9' },
  crashloop: false,
};

export const scopeDetail: ScopeDetail = {
  scope: scopeSummaries[0],
  workloads: [
    {
      name: 'payments',
      kind: 'Deployment',
      inferred: true,
      owner_kind: 'kubelet',
      desired: 3,
      running: 2,
      pods: [
        {
          name: 'payments-7f9',
          uid: 'uid-1',
          namespace: 'prod',
          host_id: 'agent-a',
          host_name: 'node-a',
          state: 'running',
          restarts: 4,
          containers: [containerRunning],
          labels: { app: 'payments' },
        },
      ],
      containers: [],
    },
  ],
};

export const scopeEvents: ScopeEvent[] = [
  {
    id: 1,
    ts: '2026-12-11T10:00:00Z',
    host_id: 'agent-a',
    host_name: 'node-a',
    scope_key: 'k8s/prod/payments',
    workload: 'payments',
    pod: 'payments-7f9',
    container_id: 'c1',
    container_name: 'payments-api-7f9',
    runtime_ns: 'k8s.io',
    action: 'die',
    exit_code: 137,
    reason: '',
    source: 'runtime',
  },
  {
    id: 2,
    ts: '2026-12-11T09:59:00Z',
    host_id: 'agent-a',
    host_name: 'node-a',
    scope_key: 'k8s/prod/payments',
    workload: 'payments',
    pod: 'payments-7f9',
    container_id: 'c1',
    container_name: 'payments-api-7f9',
    runtime_ns: 'k8s.io',
    action: 'start',
    exit_code: null,
    reason: '',
    source: 'runtime',
  },
];

export const liveEvent: ScopeEvent = {
  id: 3,
  ts: '2026-12-11T10:05:00Z',
  host_id: 'agent-a',
  host_name: 'node-a',
  scope_key: 'k8s/prod/payments',
  workload: 'payments',
  pod: 'payments-7f9',
  container_id: 'c1',
  container_name: 'payments-api-7f9',
  runtime_ns: 'k8s.io',
  action: 'oom',
  exit_code: null,
  reason: 'memory limit',
  source: 'runtime',
};
