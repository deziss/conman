import type { SwarmCluster, SwarmTask } from '../../src/types/swarm';
import { NODE_A } from './hosts';
import { SWARM_KEY, ago } from './scopes';

export const SWARM_CLUSTER_ID = 'swarm-demo-cluster';

export const SWARM_CLUSTERS: SwarmCluster[] = [
  {
    cluster_id: SWARM_CLUSTER_ID,
    managers: [{ host_id: NODE_A.id, host_name: NODE_A.name, reachable: true }],
    services: [
      {
        id: 'svc-web-frontend',
        name: 'web_frontend',
        stack: 'web',
        mode: 'replicated',
        desired: 3,
        running: 3,
        image: 'example.registry/web:2.1',
        update_state: 'updating',
        update_message: 'update in progress (2 of 3 tasks updated)',
        created_at: ago(86400 * 4),
        updated_at: ago(180),
        labels: { 'com.docker.stack.namespace': 'web' },
        scope_key: SWARM_KEY,
      },
      {
        id: 'svc-web-worker',
        name: 'web_worker',
        stack: 'web',
        mode: 'global',
        desired: 2,
        running: 2,
        image: 'example.registry/worker:2.1',
        update_state: '',
        update_message: '',
        created_at: ago(86400 * 4),
        updated_at: ago(86400),
        labels: { 'com.docker.stack.namespace': 'web' },
        scope_key: SWARM_KEY,
      },
      {
        id: 'svc-web-batch',
        name: 'web_batch',
        stack: 'web',
        mode: 'replicated-job',
        desired: 1,
        running: 1,
        image: 'example.registry/batch:2.1',
        update_state: '',
        update_message: '',
        created_at: ago(86400 * 2),
        updated_at: ago(86400 * 2),
        scope_key: SWARM_KEY,
      },
    ],
  },
];

export const SWARM_TASKS: Record<string, SwarmTask[]> = {
  'svc-web-frontend': [
    { id: 'tsk-1', slot: 1, node_id: 'node-a-manager', state: 'running', desired_state: 'running', container_id: 'swfe00000001', message: 'started', error: '', updated_at: ago(180) },
    { id: 'tsk-2', slot: 2, node_id: 'node-c-worker', state: 'running', desired_state: 'running', container_id: 'swfe00000002', message: 'started', error: '', updated_at: ago(170) },
    { id: 'tsk-3', slot: 3, node_id: 'node-a-manager', state: 'shutdown', desired_state: 'shutdown', container_id: '', message: 'shutdown', error: '', updated_at: ago(190) },
  ],
};

export const SWARM_LOG_LINES = [
  'web_frontend.1.t0a1  | INFO  listening on :8080',
  'web_frontend.2.t0a2  | INFO  GET / 200 4ms',
  'web_frontend.1.t0a1  | INFO  GET /static/app.js 200 1ms',
  'web_frontend.2.t0a2  | WARN  upstream web_worker slow (812ms)',
];

