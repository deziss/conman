import { useEffect, useMemo, useState } from 'react';
import clsx from 'clsx';
import api, { getApiErrorMessage } from '../../services/api';
import type { ScopeEvent, ScopeStreamFrame } from '../../types/workloads';
import { eventTone, filterEvents, prependEvent, scopeStreamUrl } from '../../lib/scopes';
import { controlBase } from '../../lib/ui';

/** Rows rendered at once. The list keeps up to 1000 events; the rest stay one filter away. */
export const RENDER_LIMIT = 500;
const RECONNECT_MS = 3000;

type StreamState = 'connecting' | 'live' | 'offline';

interface ScopeEventTimelineProps {
  scopeKey: string;
  /** Pins a filter (e.g. the pod drawer). Pinned filters are not editable. */
  fixed?: { pod?: string; container?: string };
}

export const ScopeEventTimeline = ({ scopeKey, fixed }: ScopeEventTimelineProps) => {
  const [events, setEvents] = useState<ScopeEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [stream, setStream] = useState<StreamState>('connecting');
  const [streamError, setStreamError] = useState<string | null>(null);
  const [pod, setPod] = useState('');
  const [container, setContainer] = useState('');
  const [action, setAction] = useState('');
  const fixedPod = fixed?.pod ?? '';
  const fixedContainer = fixed?.container ?? '';

  // Initial history. Live frames are merged in by the socket effect below.
  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setLoadError(null);
    api
      .get('/scopes/events', {
        params: { key: scopeKey, limit: 200, pod: fixedPod || undefined, container: fixedContainer || undefined },
      })
      .then(({ data }) => {
        if (cancelled) return;
        setEvents((prev) => {
          // Live frames that arrived before the history request finished stay on top.
          const seen = new Set(prev.map((e) => e.id));
          const history = (data?.events ?? []).filter((e: ScopeEvent) => !seen.has(e.id));
          return [...prev, ...history].slice(0, 1000);
        });
      })
      .catch((err) => {
        if (!cancelled) setLoadError(getApiErrorMessage(err, 'Could not load events'));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [scopeKey, fixedPod, fixedContainer]);

  // Live stream with reconnect. The token travels in the query because browsers cannot set WS headers.
  useEffect(() => {
    let socket: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let closed = false;

    const connect = () => {
      const token = localStorage.getItem('token') ?? '';
      socket = new WebSocket(
        scopeStreamUrl({ key: scopeKey, token, protocol: window.location.protocol, host: window.location.host }),
      );
      setStream('connecting');
      socket.onopen = () => {
        setStream('live');
        setStreamError(null);
      };
      socket.onmessage = (msg: MessageEvent) => {
        let frame: ScopeStreamFrame;
        try {
          frame = JSON.parse(String(msg.data));
        } catch {
          return;
        }
        if (frame.type === 'event' && frame.event) {
          const ev = frame.event;
          setEvents((prev) => prependEvent(prev, ev));
        } else if (frame.type === 'error') {
          setStreamError(frame.message ?? 'Event stream reported an error');
        }
      };
      socket.onclose = () => {
        setStream('offline');
        if (!closed) timer = setTimeout(connect, RECONNECT_MS);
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
  }, [scopeKey]);

  const visible = useMemo(
    () =>
      filterEvents(events, {
        pod: fixedPod || pod,
        container: fixedContainer || container,
        action,
      }),
    [events, pod, container, action, fixedPod, fixedContainer],
  );

  const actions = useMemo(() => [...new Set(events.map((e) => e.action))].sort(), [events]);
  const shown = visible.slice(0, RENDER_LIMIT);

  return (
    <section aria-label="Runtime events" className="space-y-3">
      <div className="flex flex-wrap items-end gap-2">
        {!fixedPod && (
          <label className="flex w-40 flex-col gap-1 text-xs text-ink-muted">
            Pod
            <input
              className={clsx(controlBase, 'py-1.5 text-xs')}
              value={pod}
              onChange={(e) => setPod(e.target.value)}
              placeholder="any pod"
            />
          </label>
        )}
        {!fixedContainer && (
          <label className="flex w-40 flex-col gap-1 text-xs text-ink-muted">
            Container
            <input
              className={clsx(controlBase, 'py-1.5 text-xs')}
              value={container}
              onChange={(e) => setContainer(e.target.value)}
              placeholder="any container"
            />
          </label>
        )}
        <label className="flex w-36 flex-col gap-1 text-xs text-ink-muted">
          Action
          <select
            className={clsx(controlBase, 'py-1.5 text-xs')}
            value={action}
            onChange={(e) => setAction(e.target.value)}
          >
            <option value="">all actions</option>
            {actions.map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </select>
        </label>
        <span
          className={clsx(
            'ml-auto inline-flex items-center gap-1.5 text-xs',
            stream === 'live' ? 'text-ice' : 'text-ink-muted',
          )}
          role="status"
        >
          <span
            aria-hidden="true"
            className={clsx('h-1.5 w-1.5 rounded-full', stream === 'live' ? 'bg-ice' : 'bg-border-strong')}
          />
          {stream === 'live' ? 'Live' : stream === 'connecting' ? 'Connecting…' : 'Reconnecting…'}
        </span>
      </div>

      {streamError && <p className="text-xs text-critical">{streamError}</p>}
      {loadError && <p className="text-xs text-critical">{loadError}</p>}

      {loading && events.length === 0 ? (
        <p className="text-sm text-ink-muted">Loading events…</p>
      ) : shown.length === 0 ? (
        <p className="text-sm text-ink-muted">
          {events.length === 0
            ? 'No runtime events recorded for this scope yet.'
            : 'No events match these filters.'}
        </p>
      ) : (
        <>
          <ol role="log" className="divide-y divide-border rounded-ui border border-border">
            {shown.map((e) => (
              <EventRow key={e.id} event={e} />
            ))}
          </ol>
          {visible.length > RENDER_LIMIT && (
            <p className="text-xs text-ink-muted">
              Showing {RENDER_LIMIT} of {visible.length} events. Narrow the filters to see the rest.
            </p>
          )}
        </>
      )}
    </section>
  );
};

/** One runtime event. Shared by the scope timeline and the container Events tab. */
export const EventRow = ({ event }: { event: ScopeEvent }) => {
  const critical = eventTone(event) === 'critical';
  const time = new Date(event.ts);
  const timeLabel = Number.isNaN(time.getTime()) ? event.ts : time.toLocaleString();
  return (
    <li
      className={clsx('grid grid-cols-[9.5rem_minmax(0,1fr)] gap-x-3 gap-y-1 px-3 py-2 text-xs', critical && 'bg-critical/10')}
      data-tone={critical ? 'critical' : 'neutral'}
    >
      <time dateTime={event.ts} className="font-mono text-ink-muted">
        {timeLabel}
      </time>
      <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <span
          className={clsx(
            'rounded-ui border px-1.5 py-0.5 font-mono text-[11px] font-medium',
            critical ? 'border-critical/30 bg-critical/10 text-critical' : 'border-border-strong bg-elevated text-ink',
          )}
        >
          {event.action}
        </span>
        {event.exit_code !== null && (
          <span className={clsx('font-mono', critical ? 'text-critical' : 'text-ink-muted')}>exit {event.exit_code}</span>
        )}
        <span className="min-w-0 truncate text-ink" title={event.container_name}>
          {event.container_name || event.container_id.slice(0, 12)}
        </span>
        {event.pod && <span className="min-w-0 truncate text-ink-muted">pod {event.pod}</span>}
        <span className="text-ink-muted">{event.host_name}</span>
        {event.reason && <span className="text-ink-muted">{event.reason}</span>}
      </div>
    </li>
  );
};

