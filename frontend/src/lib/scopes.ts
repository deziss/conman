import type { ScopeEvent, ScopeKind, ScopeSummary } from '../types/workloads';

/** Display order and labels for scope kinds. Groups with no scopes are not rendered. */
export const SCOPE_KIND_ORDER: ScopeKind[] = [
  'k8s',
  'swarm',
  'conman',
  'podman',
  'compose',
  'containerd',
  'standalone',
];

export const SCOPE_KIND_LABEL: Record<ScopeKind, string> = {
  k8s: 'Kubernetes',
  swarm: 'Swarm',
  conman: 'Conman groups',
  podman: 'Podman pods',
  compose: 'Compose',
  containerd: 'containerd',
  standalone: 'Standalone',
};

export interface ScopeGroup {
  kind: ScopeKind;
  label: string;
  scopes: ScopeSummary[];
}

export interface ScopeFilters {
  kind?: ScopeKind | '';
  /** Host id; matches any scope that runs on that host. */
  host?: string;
  query?: string;
}

export function filterScopes(scopes: ScopeSummary[], filters: ScopeFilters = {}): ScopeSummary[] {
  const q = (filters.query ?? '').trim().toLowerCase();
  return scopes.filter((s) => {
    if (filters.kind && s.kind !== filters.kind) return false;
    if (filters.host && !s.hosts.some((h) => h.id === filters.host)) return false;
    if (q) {
      const hay = `${s.name} ${s.cluster} ${s.key}`.toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

/** Groups scopes by kind in SCOPE_KIND_ORDER; scopes inside a group keep the server's order. */
export function groupScopes(scopes: ScopeSummary[]): ScopeGroup[] {
  const byKind = new Map<ScopeKind, ScopeSummary[]>();
  for (const s of scopes) {
    const bucket = byKind.get(s.kind);
    if (bucket) bucket.push(s);
    else byKind.set(s.kind, [s]);
  }
  return SCOPE_KIND_ORDER.filter((k) => byKind.has(k)).map((kind) => ({
    kind,
    label: SCOPE_KIND_LABEL[kind],
    scopes: byKind.get(kind) ?? [],
  }));
}

/** Distinct hosts across a set of scopes, for the host filter. */
export function distinctScopeHosts(scopes: ScopeSummary[]): { id: string; name: string }[] {
  const seen = new Map<string, string>();
  for (const s of scopes) for (const h of s.hosts) if (!seen.has(h.id)) seen.set(h.id, h.name);
  return [...seen.entries()].map(([id, name]) => ({ id, name })).sort((a, b) => a.name.localeCompare(b.name));
}

export type EventTone = 'critical' | 'neutral';

/**
 * Only failures stand out: an OOM, a kill, or a die with a non-zero exit code.
 * A clean die (exit 0) and ordinary lifecycle actions stay neutral.
 */
export function eventTone(event: Pick<ScopeEvent, 'action' | 'exit_code'>): EventTone {
  const action = event.action.toLowerCase();
  if (action === 'oom' || action === 'kill') return 'critical';
  if (action === 'die' && event.exit_code !== null && event.exit_code !== 0) return 'critical';
  return 'neutral';
}

export interface EventFilters {
  pod?: string;
  container?: string;
  action?: string;
}

export function filterEvents(events: ScopeEvent[], filters: EventFilters = {}): ScopeEvent[] {
  const pod = (filters.pod ?? '').trim().toLowerCase();
  const container = (filters.container ?? '').trim().toLowerCase();
  const action = (filters.action ?? '').trim().toLowerCase();
  return events.filter((e) => {
    if (pod && !e.pod.toLowerCase().includes(pod)) return false;
    if (container && !e.container_name.toLowerCase().includes(container)) return false;
    if (action && e.action.toLowerCase() !== action) return false;
    return true;
  });
}

/** Adds a live event to the head of the list, dropping duplicates by id and capping the length. */
export function prependEvent(events: ScopeEvent[], event: ScopeEvent, cap = 1000): ScopeEvent[] {
  if (events.some((e) => e.id === event.id)) return events;
  const next = [event, ...events];
  return next.length > cap ? next.slice(0, cap) : next;
}

/** Builds the WebSocket URL for the live scope event stream. */
export function scopeStreamUrl(opts: { key: string; token: string; protocol: string; host: string }): string {
  const proto = opts.protocol === 'https:' ? 'wss:' : 'ws:';
  const qs = new URLSearchParams({ key: opts.key, token: opts.token }).toString();
  return `${proto}//${opts.host}/api/v1/scopes/events/stream?${qs}`;
}

/** Compact relative time for "last event" and "updated" labels. */
export function formatAgo(iso: string | null | undefined, now: number = Date.now()): string {
  if (!iso) return '—';
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return '—';
  const sec = Math.max(0, Math.round((now - t) / 1000));
  if (sec < 60) return `${sec}s ago`;
  const min = Math.round(sec / 60);
  if (min < 60) return `${min}m ago`;
  const hr = Math.round(min / 60);
  if (hr < 48) return `${hr}h ago`;
  return `${Math.round(hr / 24)}d ago`;
}

/** Stable URL for a scope's detail page. */
export function namespaceDetailPath(key: string): string {
  return `/namespaces/view?key=${encodeURIComponent(key)}`;
}

/** Cross-host container route, with the containerd namespace pinned when known. */
export function crossHostContainerPath(hostId: string, containerId: string, ns?: string): string {
  const base = `/hosts/${encodeURIComponent(hostId)}/containers/${encodeURIComponent(containerId)}`;
  return ns ? `${base}?ns=${encodeURIComponent(ns)}` : base;
}

/** Scope snapshots move on the agents' report cadence; 10 s keeps pages current without hammering the server. */
export const SCOPE_POLL_MS = 10_000;
