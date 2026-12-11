import type { Host } from '../types/host';
import type { SwarmCluster, SwarmClusterService, SwarmServiceMode } from '../types/swarm';
import { getHostCapability } from './containerActions';

/** Largest replica count the agent accepts (contract: N > 1000 is a 400). */
export const SWARM_MAX_REPLICAS = 1000;

export const SWARM_SCALE_GLOBAL_REASON = 'global service runs one task per node';
export const SWARM_SCALE_JOB_REASON = 'job services run to completion and cannot be scaled';

/** Validate a replica draft: an integer from 0 to SWARM_MAX_REPLICAS. */
export const parseSwarmReplicas = (raw: string): { value: number } | { error: string } => {
  const trimmed = raw.trim();
  if (trimmed === '') return { error: 'Enter a number of replicas.' };
  if (!/^\d+$/.test(trimmed)) return { error: 'Replicas must be a whole number, 0 or more.' };
  const value = Number(trimmed);
  if (value > SWARM_MAX_REPLICAS) return { error: `At most ${SWARM_MAX_REPLICAS} replicas.` };
  return { value };
};

export const isSwarmGlobalMode = (mode: string): boolean => mode === 'global' || mode === 'global-job';
export const isSwarmJobMode = (mode: string): boolean => mode === 'replicated-job' || mode === 'global-job';

/** Why Scale is unavailable for a service mode, or null when it can be scaled. */
export const swarmScaleBlockReason = (mode: SwarmServiceMode | string): string | null => {
  if (isSwarmGlobalMode(mode)) return SWARM_SCALE_GLOBAL_REASON;
  if (isSwarmJobMode(mode)) return SWARM_SCALE_JOB_REASON;
  return null;
};

/**
 * Cluster id from a swarm scope key (`swarm/<clusterID>/<stack>`).
 * Returns '' for keys that are not swarm scopes.
 */
export const swarmClusterIdFromKey = (scopeKey: string): string => {
  const parts = scopeKey.split('/');
  return parts[0] === 'swarm' && parts[1] ? parts[1] : '';
};

/** Service whose name matches a workload in this scope. Service names are unique within a cluster. */
export const findSwarmService = (
  clusters: SwarmCluster[],
  clusterId: string,
  serviceName: string,
): SwarmClusterService | undefined => {
  const cluster = clusters.find((c) => c.cluster_id === clusterId);
  return cluster?.services.find((s) => s.name === serviceName);
};

/**
 * Reason every operator action on swarm services is blocked, or null when they may be attempted.
 * Checked in order: licence, then whether any reachable manager reports swarm.services, then whether
 * the service has been resolved to an id yet.
 */
export const swarmActionBlockReason = (opts: {
  entitled: boolean;
  managers: SwarmCluster['managers'];
  hosts: Host[];
  service: SwarmClusterService | undefined;
}): string | null => {
  if (!opts.entitled) return 'Swarm services are not included in this licence';
  const reachable = opts.managers.filter((m) => m.reachable);
  if (reachable.length === 0) return 'No reachable swarm manager for this cluster';
  const capable = reachable.some((m) => {
    const host = opts.hosts.find((h) => h.id === m.host_id) ?? null;
    return getHostCapability(host, 'swarm.services').supported;
  });
  if (!capable) {
    const host = opts.hosts.find((h) => h.id === reachable[0].host_id) ?? null;
    return getHostCapability(host, 'swarm.services').reason ?? "This host's runtime does not support swarm services";
  }
  if (!opts.service) return 'Service details are still loading';
  return null;
};

const enc = encodeURIComponent;

/** Relative API path (under /api/v1) for a service operation. */
export const swarmServicePath = (clusterId: string, serviceId: string, op: 'scale' | 'restart' | 'rollback' | 'tasks'): string =>
  `/swarm/clusters/${enc(clusterId)}/services/${enc(serviceId)}/${op}`;

/** Browser WebSocket URL for a service's log stream. The token travels in the query. */
export function swarmServiceLogsUrl(opts: {
  clusterId: string;
  serviceId: string;
  token: string;
  protocol: string;
  host: string;
  tail?: number;
}): string {
  const proto = opts.protocol === 'https:' ? 'wss:' : 'ws:';
  const qs = new URLSearchParams({ token: opts.token, tail: String(opts.tail ?? 200) }).toString();
  return `${proto}//${opts.host}/api/v1/swarm/clusters/${enc(opts.clusterId)}/services/${enc(opts.serviceId)}/logs?${qs}`;
}
