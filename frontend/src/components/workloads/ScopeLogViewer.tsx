import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Virtuoso, type VirtuosoHandle } from 'react-virtuoso';
import clsx from 'clsx';
import { ArrowDownTrayIcon, PauseIcon, PlayIcon } from '@heroicons/react/24/outline';
import { useLicense } from '../../contexts/LicenseContext';
import { FEATURE_LABELS } from '../../types/license';
import type { ScopeLogFrame } from '../../types/workloads';
import { UpgradePrompt } from '../ui/UpgradePrompt';
import { controlBase, focusRing } from '../../lib/ui';
import {
  applyScopeLogFrame,
  compileSearch,
  emptyScopeLogFilters,
  emptyScopeLogState,
  formatLogTime,
  highlightParts,
  reconnectDelayMs,
  scopeLogsUrl,
  sourceColorIndex,
  sourceColorVar,
  sourceLabel,
  visibleBufferAsText,
  visibleScopeLogEntries,
  type ScopeLogEntry,
  type ScopeLogFilter,
  type ScopeLogFilters,
  type ScopeLogState,
} from '../../lib/scopeLogs';
import type { LogLevel } from '../../utils/logParser';

/** Rows painted before measurement. Virtuoso reads this at mount only, so it stays a constant. */
const INITIAL_ROWS = 40;

const LEVELS: LogLevel[] = ['error', 'warn', 'info', 'debug'];
const STREAMS = ['stdout', 'stderr'];

type ConnState = 'connecting' | 'live' | 'offline';

interface ScopeLogViewerProps {
  scopeKey: string;
  /** Server-side filter applied when the stream connects (pod drawer, workload row). */
  filter?: ScopeLogFilter;
  tail?: number;
  since?: string;
  grep?: string;
  streams?: string[];
}

/**
 * Consolidated log view for a namespace. The licence gate sits outside the
 * stream so an unlicensed page never opens a WebSocket.
 */
export const ScopeLogViewer = (props: ScopeLogViewerProps) => {
  const { hasFeature } = useLicense();
  const { scopeKey } = props;
  if (!hasFeature('log_aggregation')) {
    return (
      <section aria-labelledby="scope-logs-title" data-scope-key={scopeKey}>
        <h2 id="scope-logs-title" className="sr-only">Consolidated logs</h2>
        <UpgradePrompt feature={FEATURE_LABELS.log_aggregation} requiredTier="pro" />
      </section>
    );
  }
  return <ScopeLogStream {...props} />;
};

const ScopeLogStream = ({ scopeKey, filter, tail, since, grep, streams }: ScopeLogViewerProps) => {
  const [state, setState] = useState<ScopeLogState>(emptyScopeLogState);
  const [conn, setConn] = useState<ConnState>('connecting');
  const [follow, setFollow] = useState(true);
  /** Buffer size (last entry id) when the user paused; new lines past it are counted in the pill. */
  const [pausedAt, setPausedAt] = useState<number | null>(null);
  const [showTime, setShowTime] = useState(false);
  const [query, setQuery] = useState('');
  const [filters, setFilters] = useState<ScopeLogFilters>(emptyScopeLogFilters);
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  const nextIdRef = useRef(1);
  nextIdRef.current = state.nextId;

  const filterKey = JSON.stringify(filter ?? {});
  const streamsKey = (streams ?? []).join(',');

  // WebSocket with reconnect and backoff. The token travels in the query because browsers cannot set WS headers.
  useEffect(() => {
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let closed = false;
    let attempt = 0;

    const connect = () => {
      const token = localStorage.getItem('token') ?? '';
      socket = new WebSocket(
        scopeLogsUrl({
          key: scopeKey,
          token,
          protocol: window.location.protocol,
          host: window.location.host,
          filter: JSON.parse(filterKey) as ScopeLogFilter,
          tail,
          since,
          grep,
          streams: streamsKey ? streamsKey.split(',') : undefined,
        }),
      );
      setConn('connecting');
      socket.onopen = () => {
        attempt = 0;
        // The hub replays its ring buffer on subscribe, so start from empty to avoid duplicates.
        setState(emptyScopeLogState());
        setPausedAt(null);
        setConn('live');
      };
      socket.onmessage = (msg: MessageEvent) => {
        let frame: ScopeLogFrame;
        try {
          frame = JSON.parse(String(msg.data));
        } catch {
          return;
        }
        setState((prev) => applyScopeLogFrame(prev, frame));
      };
      socket.onclose = () => {
        if (closed) return;
        setConn('offline');
        timer = setTimeout(connect, reconnectDelayMs(attempt));
        attempt += 1;
      };
    };

    connect();
    return () => {
      closed = true;
      if (timer) clearTimeout(timer);
      if (socket) {
        socket.onclose = null;
        socket.close();
      }
    };
  }, [scopeKey, filterKey, tail, since, grep, streamsKey]);

  const { re: searchRe, error: searchError } = useMemo(() => compileSearch(query), [query]);
  const activeFilters = useMemo<ScopeLogFilters>(() => ({ ...filters, search: searchRe }), [filters, searchRe]);
  const visible = useMemo(
    () => visibleScopeLogEntries(state.entries, state.sources, activeFilters),
    [state.entries, state.sources, activeFilters],
  );

  const podOptions = useMemo(() => uniqueBy(Object.values(state.sources), (s) => s.pod).filter((s) => s.pod), [state.sources]);
  const containerOptions = useMemo(() => Object.values(state.sources), [state.sources]);

  const newSincePause = useMemo(() => {
    if (pausedAt === null) return 0;
    let n = 0;
    for (let i = state.entries.length - 1; i >= 0 && state.entries[i].id >= pausedAt; i -= 1) {
      if (state.entries[i].kind === 'line') n += 1;
    }
    return n;
  }, [state.entries, pausedAt]);

  const pause = useCallback(() => {
    setFollow(false);
    setPausedAt((p) => p ?? nextIdRef.current);
  }, []);

  const resume = useCallback(() => {
    setFollow(true);
    setPausedAt(null);
    virtuosoRef.current?.scrollToIndex({ index: 'LAST', align: 'end', behavior: 'smooth' });
  }, []);

  const toggleIn = <T,>(list: T[], value: T): T[] =>
    list.includes(value) ? list.filter((v) => v !== value) : [...list, value];

  const download = () => {
    if (typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') return;
    const blob = new Blob([visibleBufferAsText(visible, state.sources)], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `${scopeKey.replace(/[^\w.-]+/g, '_')}-${new Date().toISOString().replace(/[:.]/g, '-')}.log`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  const hostBanners = Object.entries(state.hosts);
  const skewBanners = Object.entries(state.skew);
  const hostName = (id: string) => Object.values(state.sources).find((s) => s.host_id === id)?.host_name || id;

  return (
    <section aria-labelledby="scope-logs-title" data-scope-key={scopeKey} className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <h2 id="scope-logs-title" className="sr-only">Consolidated logs</h2>
        <input
          type="text"
          aria-label="Search logs (regular expression)"
          placeholder="Search (regex)"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          className={clsx(controlBase, 'w-64 py-1.5 font-mono text-xs')}
        />
        <button
          type="button"
          onClick={follow ? pause : resume}
          aria-pressed={!follow}
          className={clsx(
            'inline-flex items-center gap-1.5 rounded-ui border border-border px-2.5 py-1.5 text-xs text-ink transition-colors hover:bg-elevated',
            focusRing,
          )}
        >
          {follow ? <PauseIcon className="h-3.5 w-3.5" /> : <PlayIcon className="h-3.5 w-3.5" />}
          {follow ? 'Pause' : 'Follow'}
        </button>
        <button
          type="button"
          onClick={() => setShowTime((v) => !v)}
          aria-pressed={showTime}
          className={clsx(
            'rounded-ui border border-border px-2.5 py-1.5 text-xs transition-colors hover:bg-elevated',
            showTime ? 'text-ice' : 'text-ink-muted',
            focusRing,
          )}
        >
          Timestamps
        </button>
        <button
          type="button"
          onClick={download}
          disabled={visible.length === 0}
          className={clsx(
            'inline-flex items-center gap-1.5 rounded-ui border border-border px-2.5 py-1.5 text-xs text-ink transition-colors hover:bg-elevated disabled:opacity-50',
            focusRing,
          )}
        >
          <ArrowDownTrayIcon className="h-3.5 w-3.5" />
          Download .log
        </button>
        <span className="ml-auto text-xs text-ink-muted" aria-live="polite">
          {conn === 'live' ? 'Live' : conn === 'connecting' ? 'Connecting' : 'Reconnecting'} · {visible.length} of {state.entries.length} lines
        </span>
      </div>
      {searchError && <p className="text-xs text-critical">Invalid pattern: {searchError}</p>}

      <div className="flex flex-wrap items-center gap-1.5 text-xs">
        <ChipGroup label="Pod" options={podOptions.map((s) => ({ value: s.pod, label: s.pod }))}
          selected={filters.pods} onToggle={(v) => setFilters((f) => ({ ...f, pods: toggleIn(f.pods, v) }))} />
        <ChipGroup label="Container" options={containerOptions.map((s) => ({ value: s.id, label: sourceLabel(s, s.id) }))}
          selected={filters.containers} onToggle={(v) => setFilters((f) => ({ ...f, containers: toggleIn(f.containers, v) }))} />
        <ChipGroup label="Stream" options={STREAMS.map((s) => ({ value: s, label: s }))}
          selected={filters.streams} onToggle={(v) => setFilters((f) => ({ ...f, streams: toggleIn(f.streams, v) }))} />
        <ChipGroup label="Level" options={LEVELS.map((l) => ({ value: l, label: l }))}
          selected={filters.levels} onToggle={(v) => setFilters((f) => ({ ...f, levels: toggleIn(f.levels, v) as LogLevel[] }))} />
      </div>

      <div className="space-y-1">
        {state.error && (
          <p role="alert" className="rounded-ui border border-critical/30 bg-critical/10 px-3 py-1.5 text-xs text-critical">
            {state.error}
          </p>
        )}
        {hostBanners.map(([id, note]) => (
          <p key={`host-${id}`} role="status" data-host={id} className="border-l-2 border-warning pl-2 text-xs text-ink-muted">
            {hostName(id)}: {note.state}{note.message ? ` (${note.message})` : ''}
          </p>
        ))}
        {skewBanners.map(([id, ms]) => (
          <p key={`skew-${id}`} data-host={id} className="border-l-2 border-border-strong pl-2 text-xs text-ink-muted">
            {hostName(id)}: clock skew {Math.round(ms)} ms, timestamps may be out of order
          </p>
        ))}
      </div>

      <div className="relative rounded-ui border border-border bg-surface">
        {pausedAt !== null && newSincePause > 0 && (
          <button
            type="button"
            onClick={resume}
            className={clsx(
              'absolute left-1/2 top-2 z-10 -translate-x-1/2 rounded-full border border-border bg-elevated px-3 py-1 text-xs text-ink shadow',
              focusRing,
            )}
          >
            Paused · {newSincePause} new {newSincePause === 1 ? 'line' : 'lines'}
          </button>
        )}
        {visible.length === 0 ? (
          <p className="px-4 py-10 text-center text-sm text-ink-muted">
            {conn === 'live' ? 'No log lines match the current filters.' : 'Waiting for log lines…'}
          </p>
        ) : (
          <Virtuoso
            ref={virtuosoRef}
            data={visible}
            style={{ height: '60vh' }}
            // Rows to paint before Virtuoso has measured the viewport (and in environments that never do).
            initialItemCount={INITIAL_ROWS}
            computeItemKey={(i, e: ScopeLogEntry | undefined) => e?.id ?? `pending-${i}`}
            followOutput={(atBottom) => (follow && atBottom ? 'auto' : false)}
            atBottomStateChange={(atBottom) => {
              if (!atBottom && follow) pause();
            }}
            itemContent={(_, e: ScopeLogEntry | undefined) =>
              e ? <LogRow entry={e} sources={state.sources} re={searchRe} showTime={showTime} /> : null
            }
          />
        )}
      </div>
    </section>
  );
};

const LogRow = ({
  entry,
  sources,
  re,
  showTime,
}: {
  entry: ScopeLogEntry;
  sources: ScopeLogState['sources'];
  re: RegExp | null;
  showTime: boolean;
}) => {
  const src = sources[entry.c];
  const label = sourceLabel(src, entry.c);
  if (entry.kind === 'dropped') {
    return (
      <div role="note" className="my-0.5 border-y border-dashed border-border px-3 py-0.5 text-xs italic text-ink-muted">
        {entry.n} {entry.n === 1 ? 'line' : 'lines'} dropped ({label})
      </div>
    );
  }
  const color = sourceColorVar(sourceColorIndex(entry.c, src));
  const msgClass = entry.level === 'error' ? 'text-critical' : entry.level === 'warn' ? 'text-warning' : 'text-ink';
  return (
    <div className={clsx('flex min-w-0 items-start gap-2 pr-3 font-mono text-xs leading-5', entry.late && 'opacity-70')}>
      <span aria-hidden="true" data-source-color={sourceColorIndex(entry.c, src)} className="w-1 shrink-0 self-stretch" style={{ backgroundColor: color }} />
      <span className="w-48 shrink-0 truncate text-ink-muted" title={label}>{label}</span>
      {showTime && <span className="shrink-0 text-ink-muted">{formatLogTime(entry.t)}</span>}
      {entry.s === 'stderr' && <span className="shrink-0 text-warning">stderr</span>}
      {entry.late && <span className="shrink-0 italic text-ink-muted" title="Arrived after newer lines">late</span>}
      <span className={clsx('min-w-0 whitespace-pre-wrap break-all', msgClass)}>
        {highlightParts(entry.m, re).map((p, i) =>
          p.hit ? (
            <mark key={i} className="rounded-sm bg-ice-muted text-ink">{p.text}</mark>
          ) : (
            <span key={i}>{p.text}</span>
          ),
        )}
      </span>
    </div>
  );
};

const ChipGroup = <T extends string>({
  label,
  options,
  selected,
  onToggle,
}: {
  label: string;
  options: { value: T; label: string }[];
  selected: T[];
  onToggle: (value: T) => void;
}) => {
  if (options.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1" role="group" aria-label={`${label} filter`}>
      <span className="mr-1 text-ink-muted">{label}</span>
      {options.map((o) => {
        const on = selected.includes(o.value);
        return (
          <button
            key={o.value}
            type="button"
            aria-pressed={on}
            onClick={() => onToggle(o.value)}
            className={clsx(
              'max-w-[16rem] truncate rounded-full border px-2 py-0.5 transition-colors',
              on ? 'border-ice bg-ice-muted text-ink' : 'border-border text-ink-muted hover:text-ink',
              focusRing,
            )}
            title={o.label}
          >
            {o.label}
          </button>
        );
      })}
    </div>
  );
};

function uniqueBy<T>(items: T[], key: (item: T) => string): T[] {
  const seen = new Set<string>();
  const out: T[] = [];
  for (const item of items) {
    const k = key(item);
    if (seen.has(k)) continue;
    seen.add(k);
    out.push(item);
  }
  return out;
}
