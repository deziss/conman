import type { ReplicaGroupView } from '../../src/types/replicaGroups';
import { NODE_A, NODE_B } from './hosts';
import { CONMAN_KEY, ago } from './scopes';

export const REPLICA_GROUPS: ReplicaGroupView[] = [
  {
    id: 1,
    name: 'demo-api',
    namespace: 'demo',
    template: {
      image: 'example.registry/demo-api:1.0.0',
      cmd: [],
      env: ['LOG_LEVEL=info'],
      ports: [{ container_port: 8080, host_port: 0, protocol: 'tcp' }],
      volumes: [],
      labels: { team: 'demo' },
      resources: { cpus: 0.5, memory_mb: 256 },
      restart_policy: 'unless-stopped',
    },
    placement: { host_ids: [NODE_A.id, NODE_B.id], strategy: 'spread' },
    desired: 3,
    update: { max_unavailable: 1, pause_seconds: 5 },
    paused: false,
    generation: 3,
    created_by: 'visual-admin',
    created_at: ago(86400 * 6),
    updated_at: ago(3600),
    status: {
      running: 2,
      ready: 2,
      updated: 2,
      scope_key: CONMAN_KEY,
      controller: { holder: 'node-a-controller', live: true, last_reconcile_at: ago(9) },
      replicas: [
        { index: 1, agent_id: NODE_A.id, host_name: NODE_A.name, container_id: 'rgdemo000001', state: 'running', generation: 3, restart_count: 0 },
        { index: 2, agent_id: NODE_B.id, host_name: NODE_B.name, container_id: 'rgdemo000002', state: 'running', generation: 3, restart_count: 2 },
        { index: 3, agent_id: NODE_A.id, host_name: NODE_A.name, container_id: 'rgdemo000003', state: 'restarting', generation: 2, restart_count: 5 },
      ],
    },
  },
];
