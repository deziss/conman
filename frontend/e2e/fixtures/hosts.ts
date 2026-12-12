import type { Host, HostCapabilities } from '../../src/types/host';

/** containerd host: the runtime refuses in-place updates and file writes, with reasons the UI must show. */
const CONTAINERD_CAPS: HostCapabilities = {
  'container.update': {
    supported: false,
    via: 'nerdctl',
    reason: 'containerd does not update resource limits in place; re-create the container with nerdctl run',
  },
  'container.files.write': {
    supported: false,
    reason: 'Writing into containers is not supported on containerd hosts yet',
  },
};

export const NODE_A: Host = {
  id: 'hst-node-a',
  name: 'node-a',
  status: 'online',
  mode: 'push',
  runtime_type: 'docker',
  agent_version: '2.3.0',
  last_heartbeat: new Date().toISOString(),
  host_info: {
    hostname: 'node-a.example.internal',
    os: 'linux',
    runtime_type: 'docker',
    runtime_version: '27.0.0',
    cpu_count: 8,
    mem_total: 17179869184,
    swarm: { node_id: 'node-a-manager', cluster_id: 'swarm-demo-cluster', role: 'manager', is_manager: true },
  },
  // ContainerDetails reads ownership from this list (host.containers), so the kubelet row must be here too.
  // The id matches KUBELET_CONTAINER_ID in scopes.ts; it is inlined to avoid a circular import.
  containers: [
    {
      id: 'k8sapi-x2k4q-0001',
      name: 'api',
      state: 'running',
      image: 'example.registry/payments-api:1.4.2',
      ownership: { kind: 'kubelet', scope: 'payments', workload: 'api', workload_kind: 'Deployment', pod: 'api-7d9f8c6b5-x2k4q' },
    },
  ],
};

export const NODE_B: Host = {
  id: 'hst-node-b',
  name: 'node-b',
  status: 'online',
  mode: 'push',
  runtime_type: 'containerd',
  agent_version: '2.3.0',
  last_heartbeat: new Date().toISOString(),
  host_info: {
    hostname: 'node-b.example.internal',
    os: 'linux',
    runtime_type: 'containerd',
    runtime_version: '2.0.1',
    cpu_count: 4,
    mem_total: 8589934592,
    namespaces: ['k8s.io', 'default'],
    capabilities: CONTAINERD_CAPS,
  },
};

export const NODE_C: Host = {
  id: 'hst-node-c',
  name: 'node-c',
  status: 'online',
  mode: 'push',
  runtime_type: 'docker',
  agent_version: '2.3.0',
  last_heartbeat: new Date().toISOString(),
  host_info: {
    hostname: 'node-c.example.internal',
    os: 'linux',
    runtime_type: 'docker',
    runtime_version: '27.0.0',
    cpu_count: 2,
    mem_total: 4294967296,
    swarm: { node_id: 'node-c-worker', cluster_id: 'swarm-demo-cluster', role: 'worker', is_manager: false },
  },
};

export const HOSTS: Host[] = [NODE_A, NODE_B, NODE_C];
