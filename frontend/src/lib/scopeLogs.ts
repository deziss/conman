import type { ScopeLogFrame, ScopeLogSource } from '../types/workloads';
import { detectLogLevel, parseLogLine, type LogLevel } from '../utils/logParser';

/** Client buffer cap. Older lines are dropped from the head once this is exceeded. */
export const LOG_BUFFER_CAP = 20_000;
/** Size of the source colour palette (tokens --log-src-1..12). */
export const LOG_SOURCE_COLORS = 12;
export const LOG_TAIL_DEFAULT = 100;

export interface ScopeLogFilter {
  workload?: string;
  pod?: string;
  container?: string;
  hosts?: string[];
}

export interface ScopeLogLineEntry {
  kind: 'line';
  id: number;
  c: string;
  t: string;
  s: string;
  m: string;
  late: boolean;
  level: LogLevel;
}

export interface ScopeLogDroppedEntry {
  kind: 'dropped';
  id: number;
  c: string;
  n: number;
}

export type ScopeLogEntry = ScopeLogLineEntry | ScopeLogDroppedEntry;

export interface HostNote {
  state: string;
  message: string;
}

export interface ScopeLogState {
  /** Container id -> source, replaced wholesale on every `sources` frame. */
  sources: Record<string, ScopeLogSource>;
  entries: ScopeLogEntry[];
  nextId: number;
  /** Per-host status other than `connected`. */
  hosts: Record<string, HostNote>;
  /** Per-host clock skew in milliseconds, as last reported. */
  skew: Record<string, number>;
  error: string | null;
}

export const emptyScopeLogState = (): ScopeLogState => ({
  sources: {},
  entries: [],
  nextId: 1,
  hosts: {},
  skew: {},
  error: null,
});

const normalizeLevel = (raw: string): LogLevel | null => {
  const l = raw.toLowerCase();
  if (!l) return null;
  if (['error', 'err', 'fatal', 'crit', 'critical', 'panic'].includes(l)) return 'error';
  if (['warn', 'warning'].includes(l)) return 'warn';
  if (l === 'info') return 'info';
  if (['debug', 'trace'].includes(l)) return 'debug';
  return null;
};

/** Level from a structured line when one is present (JSON or logfmt), otherwise substring detection. */
export const levelOfMessage = (message: string): LogLevel =>
  normalizeLevel(parseLogLine(message, 0).level) ?? detectLogLevel(message);

function appendCapped(entries: ScopeLogEntry[], added: ScopeLogEntry[]): ScopeLogEntry[] {
  const merged = entries.concat(added);
  return merged.length > LOG_BUFFER_CAP ? merged.slice(merged.length - LOG_BUFFER_CAP) : merged;
}

/**
 * Applies one server frame to the viewer state. Pure, so the WebSocket hook
 * is just a thin `setState(prev => applyScopeLogFrame(prev, frame))`.
 */
export function applyScopeLogFrame(state: ScopeLogState, frame: ScopeLogFrame): ScopeLogState {
  switch (frame.type) {
    case 'sources': {
      const sources: Record<string, ScopeLogSource> = {};
      for (const s of frame.containers ?? []) sources[s.id] = s;
      return { ...state, sources };
    }
    case 'lines': {
      if (!frame.lines?.length) return state;
      let id = state.nextId;
      const added: ScopeLogEntry[] = frame.lines.map((ln) => ({
        kind: 'line',
        id: id++,
        c: ln.c,
        t: ln.t,
        s: ln.s,
        m: ln.m,
        late: Boolean(ln.late),
        level: levelOfMessage(ln.m),
      }));
      return { ...state, nextId: id, entries: appendCapped(state.entries, added) };
    }
    case 'dropped': {
      const entry: ScopeLogDroppedEntry = { kind: 'dropped', id: state.nextId, c: frame.c, n: frame.n };
      return { ...state, nextId: state.nextId + 1, entries: appendCapped(state.entries, [entry]) };
    }
    case 'status': {
      const hosts = { ...state.hosts };
      if (frame.state === 'connected') delete hosts[frame.agent];
      else hosts[frame.agent] = { state: frame.state, message: frame.message ?? '' };
      return { ...state, hosts };
    }
    case 'skew':
      return { ...state, skew: { ...state.skew, [frame.agent]: frame.ms } };
    case 'error':
      return { ...state, error: frame.message || 'The log stream reported an error' };
    default:
      return state;
  }
}

/** Source colour index 0..11: the server's value when valid, otherwise a stable hash of the id. */
export function sourceColorIndex(id: string, source?: ScopeLogSource): number {
  if (source && Number.isInteger(source.color) && source.color >= 0 && source.color < LOG_SOURCE_COLORS) {
    return source.color;
  }
  let h = 0;
  for (let i = 0; i < id.length; i += 1) h = (h * 31 + id.charCodeAt(i)) >>> 0;
  return h % LOG_SOURCE_COLORS;
}

/** CSS colour for a source, read from the theme tokens (never a status colour). */
export const sourceColorVar = (index: number): string => `var(--log-src-${index + 1})`;

/** `pod/container@host`, or `container@host` when the runtime has no pod. */
export function sourceLabel(source?: ScopeLogSource, fallbackId = ''): string {
  if (!source) return fallbackId;
  const base = source.pod ? `${source.pod}/${source.name}` : source.name;
  return source.host_name ? `${base}@${source.host_name}` : base;
}

export interface ScopeLogFilters {
  pods: string[];
  containers: string[];
  streams: string[];
  levels: LogLevel[];
  search: RegExp | null;
}

export const emptyScopeLogFilters = (): ScopeLogFilters => ({
  pods: [],
  containers: [],
  streams: [],
  levels: [],
  search: null,
});

/** Empty selection in a group means "no restriction" for that group. Dropped markers follow pod and container filters only. */
export function visibleScopeLogEntries(
  entries: ScopeLogEntry[],
  sources: Record<string, ScopeLogSource>,
  filters: ScopeLogFilters,
): ScopeLogEntry[] {
  const { pods, containers, streams, levels, search } = filters;
  return entries.filter((e) => {
    const src = sources[e.c];
    if (pods.length && !(src && pods.includes(src.pod))) return false;
    if (containers.length && !containers.includes(e.c)) return false;
    if (e.kind === 'dropped') return true;
    if (streams.length && !streams.includes(e.s)) return false;
    if (levels.length && !levels.includes(e.level)) return false;
    if (search && !search.test(e.m)) return false;
    return true;
  });
}

/** Compiles the user's regex case-insensitively. An empty query means no search; a bad pattern reports its error. */
export function compileSearch(query: string): { re: RegExp | null; error: string | null } {
  const q = query.trim();
  if (!q) return { re: null, error: null };
  try {
    return { re: new RegExp(q, 'i'), error: null };
  } catch (err) {
    return { re: null, error: err instanceof Error ? err.message : 'Invalid regular expression' };
  }
}

export interface TextPart {
  text: string;
  hit: boolean;
}

/** Splits text into matched and unmatched runs for highlighting. Zero-length matches are skipped. */
export function highlightParts(text: string, re: RegExp | null): TextPart[] {
  if (!re) return [{ text, hit: false }];
  const global = new RegExp(re.source, re.flags.includes('g') ? re.flags : `${re.flags}g`);
  const parts: TextPart[] = [];
  let last = 0;
  for (const match of text.matchAll(global)) {
    if (!match[0]) continue;
    const start = match.index ?? 0;
    if (start > last) parts.push({ text: text.slice(last, start), hit: false });
    parts.push({ text: match[0], hit: true });
    last = start + match[0].length;
  }
  if (last < text.length) parts.push({ text: text.slice(last), hit: false });
  return parts.length ? parts : [{ text, hit: false }];
}

/** Wire URL for the browser-facing stream, built like the existing log and scope WebSockets. */
export function scopeLogsUrl(opts: {
  key: string;
  token: string;
  protocol: string;
  host: string;
  filter?: ScopeLogFilter;
  tail?: number;
  since?: string;
  grep?: string;
  streams?: string[];
}): string {
  const proto = opts.protocol === 'https:' ? 'wss:' : 'ws:';
  const params = new URLSearchParams({ key: opts.key });
  const f = opts.filter ?? {};
  if (f.workload) params.set('workload', f.workload);
  if (f.pod) params.set('pod', f.pod);
  if (f.container) params.set('container', f.container);
  if (f.hosts?.length) params.set('hosts', f.hosts.join(','));
  params.set('tail', String(opts.tail ?? LOG_TAIL_DEFAULT));
  if (opts.since) params.set('since', opts.since);
  if (opts.grep) params.set('grep', opts.grep);
  params.set('streams', (opts.streams?.length ? opts.streams : ['stdout', 'stderr']).join(','));
  params.set('token', opts.token);
  return `${proto}//${opts.host}/api/v1/scopes/logs?${params.toString()}`;
}

/** Reconnect delay: 1s, 2s, 4s ... capped at 15s. */
export const reconnectDelayMs = (attempt: number): number => Math.min(1000 * 2 ** attempt, 15_000);

/** HH:MM:SS.mmm in local time; falls back to the raw string when it does not parse. */
export function formatLogTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number, w = 2) => String(n).padStart(w, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${pad(d.getMilliseconds(), 3)}`;
}

/** Plain-text export of the visible buffer, one line per log line. */
export function visibleBufferAsText(entries: ScopeLogEntry[], sources: Record<string, ScopeLogSource>): string {
  return entries
    .map((e) => {
      if (e.kind === 'dropped') return `# ${e.n} lines dropped (${sourceLabel(sources[e.c], e.c)})`;
      return `${e.t} ${sourceLabel(sources[e.c], e.c)} ${e.s} ${e.m}`;
    })
    .join('\n');
}
