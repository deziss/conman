import type { Container } from '../../src/types/models';
import type { ContainerOwnership } from '../../src/types/host';
import { CONTAINERD_CONTAINER_ID, KUBELET_CONTAINER_ID, ago } from './scopes';

/** Agent container list rows for node-a (kubelet pods) and node-b (containerd). */
export const NODE_A_CONTAINERS = [
  {
    id: KUBELET_CONTAINER_ID,
    name: 'api',
    status: 'Up 3 hours',
    image: 'example.registry/payments-api:1.4.2',
    created: ago(86400 * 2),
    ports: ['8080/tcp'],
    state: 'running',
    ownership: { kind: 'kubelet', scope: 'payments', workload: 'api', workload_kind: 'Deployment', pod: 'api-7d9f8c6b5-x2k4q' } as ContainerOwnership,
  },
] as Array<Container & { ownership: ContainerOwnership }>;

export const NODE_B_CONTAINERS = [
  {
    id: CONTAINERD_CONTAINER_ID,
    name: 'billing-worker',
    status: 'Up 2 days',
    image: 'example.registry/billing-worker:0.9.0',
    created: ago(86400 * 5),
    ports: [],
    state: 'running',
    ownership: null,
  },
] as Array<Container & { ownership: ContainerOwnership | null }>;

/** Inspect output for the kubelet-owned container (the Docker-shaped document ContainerDetails reads). */
export const KUBELET_INSPECT = {
  Id: KUBELET_CONTAINER_ID,
  Name: '/api',
  Created: ago(86400 * 2),
  Image: 'example.registry/payments-api:1.4.2',
  Platform: 'linux',
  Driver: 'overlayfs',
  GraphDriver: { Name: 'overlayfs', Data: {} },
  State: { Status: 'running', Running: true, Paused: false, Restarting: false, OOMKilled: false, Dead: false, Pid: 4242, ExitCode: 0, StartedAt: ago(86400 * 2), FinishedAt: '0001-01-01T00:00:00Z', Health: null },
  Config: { Image: 'example.registry/payments-api:1.4.2', Env: ['LOG_LEVEL=info'], Cmd: ['serve'], Labels: { 'io.kubernetes.pod.name': 'api-7d9f8c6b5-x2k4q', 'io.kubernetes.pod.namespace': 'payments' } },
  HostConfig: { RestartPolicy: { Name: 'always', MaximumRetryCount: 0 }, Memory: 268435456, NanoCpus: 500000000, PortBindings: {}, Binds: [], NetworkMode: 'default' },
  NetworkSettings: { Networks: {}, Ports: {} },
  Mounts: [],
};

/** Inspect output for the containerd container whose update and file-write actions are capability-gated. */
export const CONTAINERD_INSPECT = {
  Id: CONTAINERD_CONTAINER_ID,
  Name: '/billing-worker',
  Created: ago(86400 * 5),
  Image: 'example.registry/billing-worker:0.9.0',
  Platform: 'linux',
  Driver: 'overlayfs',
  GraphDriver: { Name: 'overlayfs', Data: {} },
  State: { Status: 'running', Running: true, Paused: false, Restarting: false, OOMKilled: false, Dead: false, Pid: 9911, ExitCode: 0, StartedAt: ago(86400 * 2), FinishedAt: '0001-01-01T00:00:00Z', Health: null },
  Config: { Image: 'example.registry/billing-worker:0.9.0', Env: ['QUEUE=billing'], Cmd: ['run'], Labels: { 'nerdctl/namespace': 'default' } },
  HostConfig: { RestartPolicy: { Name: 'unless-stopped', MaximumRetryCount: 0 }, Memory: 0, NanoCpus: 0, PortBindings: {}, Binds: [], NetworkMode: 'default' },
  NetworkSettings: { Networks: {}, Ports: {} },
  Mounts: [],
};

