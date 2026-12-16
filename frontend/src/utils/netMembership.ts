import type { NetPoint } from '../hooks/useNetThroughput';

/** Membership helpers shared by the Networks page, its detail panel and tests. */

/** The container fields the detail view needs from /agents/{id}/containers. */
export interface NetMemberContainer {
  id: string;
  name: string;
  state?: string;
  network_mode?: string;
  networks?: string[];
  ip_address?: string;
  labels?: Record<string, string>;
}

export interface NetworkLike {
  id: string;
  name: string;
  driver?: string;
  scope?: string;
  internal?: boolean;
  ipam?: { driver?: string; config?: { subnet?: string; gateway?: string }[] };
  containers?: number;
}

/**
 * Networks a container is attached to, newest sources first:
 * the explicit `networks` list (all engines), then the nerdctl label
 * (containerd hosts without the field), then the primary `network_mode`.
 */
export function containerNetworks(c: NetMemberContainer): string[] {
  if (c.networks?.length) return c.networks;
  if (c.labels?.['nerdctl/networks']) {
    try {
      const parsed = JSON.parse(c.labels['nerdctl/networks']);
      if (Array.isArray(parsed)) return parsed.filter((n) => typeof n === 'string');
    } catch {
      /* malformed label: fall through */
    }
  }
  return c.network_mode ? [c.network_mode] : [];
}

/** True when the container is attached to the network. */
export function isOnNetwork(c: NetMemberContainer, networkName: string): boolean {
  if (!networkName) return false;
  return containerNetworks(c).includes(networkName);
}

/** Buckets per-container live points into one summed series (30s buckets). */
export function sumLivePoints(seriesList: { points: NetPoint[] }[], bucketMs = 30_000): NetPoint[] {
  const buckets = new Map<number, NetPoint>();
  for (const s of seriesList) {
    for (const p of s.points) {
      const k = Math.round(p.t / bucketMs) * bucketMs;
      const b = buckets.get(k) || { t: k, rx: 0, tx: 0 };
      b.rx += p.rx;
      b.tx += p.tx;
      buckets.set(k, b);
    }
  }
  return [...buckets.values()].sort((a, b) => a.t - b.t);
}

/** One chart sample; the shape recharts plots. */
export interface ChartRow {
  t: number;
  rx: number;
  tx: number;
}

export const toRows = (points: NetPoint[]): ChartRow[] =>
  points.map((p) => ({ t: p.t, rx: p.rx, tx: p.tx }));

export type HistoryRange = '1h' | '6h' | '24h';
export const HISTORY_RANGES: HistoryRange[] = ['1h', '6h', '24h'];
