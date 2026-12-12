import type {
  KubectlHint,
  ScopeContainer,
  ScopeDetail,
  ScopeEvent,
  ScopeLogFrame,
  ScopeLogSource,
  ScopeSummary,
  ScopeWorkload,
  ScopePod,
} from '../../src/types/workloads';
import type { ContainerOwnership } from '../../src/types/host';
import { NODE_A, NODE_B, NODE_C } from './hosts';

/** Timestamp `seconds` in the past, so "last event" reads naturally in every run. */
export const ago = (seconds: number): string => new Date(Date.now() - seconds * 1000).toISOString();

const hostRef = (h: { id: string; name: string }) => ({ id: h.id, name: h.name });

export const K8S_KEY = 'k8s/demo-cluster/payments';
export const SWARM_KEY = 'swarm/swarm-demo-cluster/web';
export const CONMAN_KEY = 'conman/demo';
export const COMPOSE_KEY = 'compose/node-a/shop-demo';

export const SCOPES: ScopeSummary[] = [
  {
    key: K8S_KEY,
    kind: 'k8s',
    cluster: 'demo-cluster',
    name: 'payments',
    hosts: [hostRef(NODE_A)],
    containers: { running: 6, total: 7 },
    pods: 3,
    workloads: 2,
    restarts_1h: 4,
    ooms_1h: 1,
    crashloop: true,
    last_event_at: ago(90),
    fresh: true,
  },
  {
    key: 'k8s/demo-cluster/kube-system',
    kind: 'k8s',
    cluster: 'demo-cluster',
    name: 'kube-system',
    hosts: [hostRef(NODE_A)],
    containers: { running: 9, total: 9 },
    pods: 6,
    workloads: 4,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(3600),
    fresh: true,
  },
  {
    key: SWARM_KEY,
    kind: 'swarm',
    cluster: 'swarm-demo-cluster',
    name: 'web',
    hosts: [hostRef(NODE_A), hostRef(NODE_C)],
    containers: { running: 4, total: 4 },
    pods: 0,
    workloads: 2,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(300),
    fresh: true,
  },
  {
    key: CONMAN_KEY,
    kind: 'conman',
    cluster: '',
    name: 'demo',
    hosts: [hostRef(NODE_A), hostRef(NODE_B)],
    containers: { running: 2, total: 3 },
    pods: 0,
    workloads: 1,
    restarts_1h: 2,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(600),
    fresh: true,
  },
  {
    key: 'podman/node-c/ingest-pod',
    kind: 'podman',
    cluster: '',
    name: 'ingest-pod',
    hosts: [hostRef(NODE_C)],
    containers: { running: 1, total: 1 },
    pods: 1,
    workloads: 1,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(1800),
    fresh: true,
  },
  {
    key: COMPOSE_KEY,
    kind: 'compose',
    cluster: '',
    name: 'shop-demo',
    hosts: [hostRef(NODE_A)],
    containers: { running: 5, total: 5 },
    pods: 0,
    workloads: 3,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(7200),
    fresh: false,
  },
  {
    key: 'containerd/node-b/k8s.io',
    kind: 'containerd',
    cluster: '',
    name: 'k8s.io',
    hosts: [hostRef(NODE_B)],
    containers: { running: 2, total: 3 },
    pods: 0,
    workloads: 2,
    restarts_1h: 1,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(240),
    fresh: true,
  },
  {
    key: 'standalone/node-c',
    kind: 'standalone',
    cluster: '',
    name: 'node-c',
    hosts: [hostRef(NODE_C)],
    containers: { running: 1, total: 1 },
    pods: 0,
    workloads: 1,
    restarts_1h: 0,
    ooms_1h: 0,
    crashloop: false,
    last_event_at: ago(900),
    fresh: true,
  },
];

// ---------- containers ----------

const k8sOwn = (workload: string, pod: string): ContainerOwnership => ({
  kind: 'kubelet',
  scope: 'payments',
  workload,
  workload_kind: 'Deployment',
  pod,
});

const container = (
  id: string,
  name: string,
  host: typeof NODE_A,
  image: string,
  restart_count: number,
  ownership: ContainerOwnership | null,
  namespace = '',
  crashloop = false,
): ScopeContainer => ({
  id,
  name,
  host_id: host.id,
  host_name: host.name,
  state: 'running',
  status: 'Up 3 hours',
  image,
  restart_count,
  namespace,
  ownership,
  crashloop,
});

const apiPod = (suffix: string, uid: string): ScopePod => ({
  name: `api-7d9f8c6b5-${suffix}`,
  uid,
  namespace: 'payments',
  host_id: NODE_A.id,
  host_name: NODE_A.name,
  state: 'Running',
  restarts: 0,
  labels: { app: 'api' },
  containers: [
    container(`k8sapi-${suffix}-0001`, 'api', NODE_A, 'example.registry/payments-api:1.4.2', 0, k8sOwn('api', `api-7d9f8c6b5-${suffix}`), 'payments'),
    container(`k8sapi-${suffix}-0002`, 'envoy', NODE_A, 'example.registry/envoy:1.30', 0, k8sOwn('api', `api-7d9f8c6b5-${suffix}`), 'payments'),
  ],
});

const workerPod: ScopePod = {
  name: 'worker-5c8d9f7b44-q8l2m',
  uid: 'uid-worker-2',
  namespace: 'payments',
  host_id: NODE_A.id,
  host_name: NODE_A.name,
  state: 'CrashLoopBackOff',
  restarts: 4,
  labels: { app: 'worker' },
  containers: [
    container(
      'k8swrk0000001',
      'worker',
      NODE_A,
      'example.registry/payments-worker:1.4.2',
      4,
      k8sOwn('worker', 'worker-5c8d9f7b44-q8l2m'),
      'payments',
      true,
    ),
  ],
};

const k8sWorkloads: ScopeWorkload[] = [
  {
    name: 'api',
    kind: 'Deployment',
    inferred: false,
    owner_kind: 'Deployment',
    desired: 2,
    running: 2,
    pods: [apiPod('x2k4q', 'uid-api-1'), apiPod('p9w7z', 'uid-api-2')],
    containers: [],
  },
  {
    name: 'worker',
    kind: 'Deployment',
    inferred: false,
    owner_kind: 'Deployment',
    desired: 1,
    running: 0,
    pods: [workerPod],
    containers: [],
  },
];

export const SCOPE_DETAILS: Record<string, ScopeDetail> = {
  [K8S_KEY]: { scope: SCOPES[0], workloads: k8sWorkloads },
  [SWARM_KEY]: {
    scope: SCOPES[2],
    workloads: [
      {
        name: 'web_frontend',
        kind: 'service',
        inferred: false,
        owner_kind: 'swarm',
        desired: 3,
        running: 3,
        pods: [],
        containers: [
          container('swfe00000001', 'web_frontend.1.t0a1', NODE_A, 'example.registry/web:2.1', 0, { kind: 'swarm', scope: SWARM_KEY, workload: 'web_frontend', workload_kind: 'service' }),
          container('swfe00000002', 'web_frontend.2.t0a2', NODE_C, 'example.registry/web:2.1', 0, { kind: 'swarm', scope: SWARM_KEY, workload: 'web_frontend', workload_kind: 'service' }),
          container('swfe00000003', 'web_frontend.3.t0a3', NODE_A, 'example.registry/web:2.1', 0, { kind: 'swarm', scope: SWARM_KEY, workload: 'web_frontend', workload_kind: 'service' }),
        ],
      },
      {
        name: 'web_worker',
        kind: 'service',
        inferred: false,
        owner_kind: 'swarm',
        desired: 2,
        running: 2,
        pods: [],
        containers: [
          container('swwk00000001', 'web_worker.a1', NODE_A, 'example.registry/worker:2.1', 0, { kind: 'swarm', scope: SWARM_KEY, workload: 'web_worker', workload_kind: 'service' }),
          container('swwk00000002', 'web_worker.c1', NODE_C, 'example.registry/worker:2.1', 0, { kind: 'swarm', scope: SWARM_KEY, workload: 'web_worker', workload_kind: 'service' }),
        ],
      },
    ],
  },
  [CONMAN_KEY]: {
    scope: SCOPES[3],
    workloads: [
      {
        name: 'demo-api',
        kind: 'replica_group',
        inferred: false,
        owner_kind: 'replica_group',
        desired: 3,
        running: 2,
        pods: [],
        containers: [
          container('rgdemo000001', 'demo-api-1', NODE_A, 'example.registry/demo-api:1.0.0', 0, { kind: 'replica_group', scope: CONMAN_KEY, workload: 'demo-api', workload_kind: 'replica_group' }, 'demo'),
          container('rgdemo000002', 'demo-api-2', NODE_B, 'example.registry/demo-api:1.0.0', 2, { kind: 'replica_group', scope: CONMAN_KEY, workload: 'demo-api', workload_kind: 'replica_group' }, 'demo'),
        ],
      },
    ],
  },
  [COMPOSE_KEY]: { scope: SCOPES[5], workloads: [] },
};

// Containers whose detail page the spec opens directly.
export const KUBELET_CONTAINER_ID = 'k8sapi-x2k4q-0001';
export const CONTAINERD_CONTAINER_ID = 'cdbilling00001';

// ---------- events ----------

const ev = (id: number, minutesAgo: number, action: string, extra: Partial<ScopeEvent> = {}): ScopeEvent => ({
  id,
  ts: ago(minutesAgo * 60),
  host_id: NODE_A.id,
  host_name: NODE_A.name,
  scope_key: K8S_KEY,
  workload: 'worker',
  pod: 'worker-5c8d9f7b44-q8l2m',
  container_id: 'k8swrk0000001',
  container_name: 'worker',
  runtime_ns: 'k8s.io',
  action,
  exit_code: null,
  reason: '',
  source: 'docker',
  ...extra,
});

export const SCOPE_EVENTS: ScopeEvent[] = [
  ev(1001, 2, 'die', { exit_code: 1, reason: 'exit code 1' }),
  ev(1002, 3, 'start'),
  ev(1003, 9, 'oom', { reason: 'memory limit 256 MiB reached' }),
  ev(1004, 14, 'die', { exit_code: 137, reason: 'killed by OOM' }),
  ev(1005, 20, 'health_status', { reason: 'unhealthy' }),
  ev(1006, 35, 'start', { workload: 'api', pod: 'api-7d9f8c6b5-x2k4q', container_id: 'k8sapi-x2k4q-0001', container_name: 'api' }),
  ev(1007, 50, 'die', { exit_code: 0, workload: 'api', pod: 'api-7d9f8c6b5-p9w7z', container_id: 'k8sapi-p9w7z-0001', container_name: 'api' }),
  ev(1008, 61, 'start', { workload: 'api', pod: 'api-7d9f8c6b5-p9w7z', container_id: 'k8sapi-p9w7z-0001', container_name: 'api' }),
];

export const KUBECTL_HINTS: KubectlHint[] = [
  { label: 'Pods in this namespace', command: 'kubectl get pods -n payments -o wide' },
  { label: 'Describe the worker deployment', command: 'kubectl describe deployment worker -n payments' },
  { label: 'Previous logs of the crashing container', command: 'kubectl logs worker-5c8d9f7b44-q8l2m -n payments --previous' },
];

// ---------- logs ----------

export const LOG_SOURCES: ScopeLogSource[] = [
  { id: 'k8sapi-x2k4q-0001', name: 'api', pod: 'api-7d9f8c6b5-x2k4q', workload: 'api', host_id: NODE_A.id, host_name: NODE_A.name, color: 0 },
  { id: 'k8sapi-p9w7z-0001', name: 'api', pod: 'api-7d9f8c6b5-p9w7z', workload: 'api', host_id: NODE_A.id, host_name: NODE_A.name, color: 1 },
  { id: 'k8swrk0000001', name: 'worker', pod: 'worker-5c8d9f7b44-q8l2m', workload: 'worker', host_id: NODE_A.id, host_name: NODE_A.name, color: 2 },
];

const LOG_LINES: Array<{ c: string; m: string; s: string }> = [
  { c: 'k8sapi-x2k4q-0001', s: 'stdout', m: 'INFO  server listening on :8080' },
  { c: 'k8sapi-p9w7z-0001', s: 'stdout', m: 'INFO  GET /healthz 200 2ms' },
  { c: 'k8sapi-x2k4q-0001', s: 'stdout', m: 'INFO  POST /v1/payments 201 41ms' },
  { c: 'k8swrk0000001', s: 'stderr', m: 'ERROR queue consumer: connection refused (redis:6379)' },
  { c: 'k8sapi-p9w7z-0001', s: 'stdout', m: 'INFO  POST /v1/payments 201 38ms' },
  { c: 'k8swrk0000001', s: 'stdout', m: 'WARN  retrying in 5s (attempt 2 of 5)' },
  { c: 'k8sapi-x2k4q-0001', s: 'stdout', m: 'INFO  GET /v1/payments/pm_example_01 200 9ms' },
  { c: 'k8swrk0000001', s: 'stderr', m: 'FATAL out of memory while decoding batch 118' },
];

/** The frames the consolidated log socket sends after a subscribe: sources, status, then a few lines. */
export function logFrames(): ScopeLogFrame[] {
  const now = Date.now();
  return [
    { type: 'sources', containers: LOG_SOURCES },
    { type: 'status', agent: NODE_A.name, state: 'connected' },
    {
      type: 'lines',
      lines: LOG_LINES.map((l, i) => ({ ...l, t: new Date(now - (LOG_LINES.length - i) * 4000).toISOString() })),
    },
  ];
}

/** Live scope event frames for the events socket. */
export function liveEventFrame(): { type: 'event'; event: ScopeEvent } {
  return { type: 'event', event: ev(1009, 0, 'start', { workload: 'api', pod: 'api-7d9f8c6b5-x2k4q', container_name: 'api' }) };
}

