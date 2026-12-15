import { useEffect, useMemo, useState } from 'react';
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { ChevronDownIcon, ChevronUpIcon, ArrowsRightLeftIcon } from '@heroicons/react/24/outline';
import { clsx } from 'clsx';
import { getContainerSeries } from '../services/reports';
import { useNetThroughput, formatRate, type NetPoint } from '../hooks/useNetThroughput';
import { GlassCard } from './ui/GlassCard';

/** Containers the section can list, even before their first metric sample. */
export interface NetSectionContainer {
  id: string;
  name: string;
}

type HistoryRange = '1h' | '6h' | '24h';
const RANGES: HistoryRange[] = ['1h', '6h', '24h'];

interface ChartRow {
  t: number;
  rx: number;
  tx: number;
}

const toRows = (points: NetPoint[]): ChartRow[] =>
  points.map((p) => ({ t: p.t, rx: p.rx, tx: p.tx }));

const timeLabel = (ms: number) =>
  new Date(ms).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

interface TooltipEntry {
  dataKey?: string | number;
  value?: number;
}

const NetTooltip = ({ active, payload, label }: { active?: boolean; payload?: TooltipEntry[]; label?: number }) => {
  if (!active || !payload?.length) return null;
  const pick = (key: string) => payload.find((p) => p.dataKey === key)?.value || 0;
  return (
    <div className="rounded-lg border border-border bg-surface px-2.5 py-1.5 text-[11px] font-mono shadow-xl">
      <div className="text-ink-muted mb-0.5">{new Date(label || 0).toLocaleTimeString()}</div>
      <div className="text-healthy">↓ {formatRate(pick('rx'))}</div>
      <div className="text-copper">↑ {formatRate(pick('tx'))}</div>
    </div>
  );
};

const ThroughputChart = ({ data, height = 220 }: { data: ChartRow[]; height?: number }) => {
  if (data.length < 2) {
    return (
      <div className="flex items-center justify-center text-xs text-ink-muted italic" style={{ height }}>
        Collecting samples… throughput appears once the agent has reported twice.
      </div>
    );
  }
  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart data={data} margin={{ top: 8, right: 8, left: 0, bottom: 0 }}>
        <defs>
          <linearGradient id="netRxFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--status-healthy)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="var(--status-healthy)" stopOpacity={0.02} />
          </linearGradient>
          <linearGradient id="netTxFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--brand-accent)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="var(--brand-accent)" stopOpacity={0.02} />
          </linearGradient>
        </defs>
        <CartesianGrid stroke="var(--border-subtle)" strokeDasharray="3 3" vertical={false} />
        <XAxis dataKey="t" tickFormatter={timeLabel} tick={{ fontSize: 10, fill: 'var(--text-secondary)' }} minTickGap={40} />
        <YAxis
          width={62}
          tickFormatter={(v: number) => formatRate(v)}
          tick={{ fontSize: 10, fill: 'var(--text-secondary)' }}
        />
        <Tooltip content={<NetTooltip />} />
        <Area type="monotone" dataKey="rx" stroke="var(--status-healthy)" fill="url(#netRxFill)" strokeWidth={1.5} isAnimationActive={false} />
        <Area type="monotone" dataKey="tx" stroke="var(--brand-accent)" fill="url(#netTxFill)" strokeWidth={1.5} isAnimationActive={false} />
      </AreaChart>
    </ResponsiveContainer>
  );
};

// Small inline sparkline for a container row (combined rx+tx).
const RowSpark = ({ points }: { points: NetPoint[] }) => {
  const data = toRows(points).slice(-30);
  if (data.length < 2) return <div className="w-[90px] h-[24px]" />;
  return (
    <AreaChart width={90} height={24} data={data} margin={{ top: 2, right: 0, left: 0, bottom: 0 }}>
      <Area type="monotone" dataKey="rx" stroke="var(--status-healthy)" fill="var(--status-healthy)" fillOpacity={0.12} strokeWidth={1.2} isAnimationActive={false} />
      <Area type="monotone" dataKey="tx" stroke="var(--brand-accent)" fill="var(--brand-accent)" fillOpacity={0.1} strokeWidth={1.2} isAnimationActive={false} />
    </AreaChart>
  );
};

// Buckets for the all-containers aggregate are 30s wide to absorb the small
// per-container timestamp skew within one report.
const BUCKET_MS = 30_000;

const lastRate = (points: NetPoint[]) => points[points.length - 1];

/**
 * Network throughput section for the Containers page.
 *
 * Shows a live + recent-history graph of aggregate traffic across all
 * containers, plus one row per container (current rate, sparkline). Clicking
 * a row switches the graph to that container; selecting a longer range pulls
 * bucketed history from the reports series endpoint when it is available.
 */
export const NetworkThroughputSection = ({
  agentId,
  containers,
}: {
  agentId: string | undefined;
  containers: NetSectionContainer[];
}) => {
  const [open, setOpen] = useState(() => localStorage.getItem('conman_net_section') !== 'closed');
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [range, setRange] = useState<HistoryRange>('1h');
  // Historical points for the selected container when range > 1h.
  const [history, setHistory] = useState<ChartRow[] | null>(null);
  const [historyLoading, setHistoryLoading] = useState(false);
  const series = useNetThroughput(open ? agentId : undefined);

  const toggleOpen = () => {
    setOpen((prev) => {
      localStorage.setItem('conman_net_section', prev ? 'closed' : 'open');
      return !prev;
    });
  };

  // Rows for the active containers that have reported metrics. Stored metrics
  // outlive container recreation, so ids in the metrics window that are not in
  // the current list are stale predecessors and must not be charted again.
  const rows = useMemo(() => {
    const known = new Map(Object.values(series).map((s) => [s.id, s]));
    const list = containers
      .filter((c) => known.has(c.id))
      .map((c) => {
        const points = known.get(c.id)?.points || [];
        return { id: c.id, name: c.name, points, last: lastRate(points) };
      });
    return list.sort((a, b) => (b.last?.rx + b.last?.tx || 0) - (a.last?.rx + a.last?.tx || 0));
  }, [containers, series]);

  // Aggregate over the same active containers, bucketed by time.
  const totals = useMemo(() => {
    const buckets = new Map<number, NetPoint>();
    for (const row of rows) {
      for (const p of row.points) {
        const k = Math.round(p.t / BUCKET_MS) * BUCKET_MS;
        const b = buckets.get(k) || { t: k, rx: 0, tx: 0 };
        b.rx += p.rx;
        b.tx += p.tx;
        buckets.set(k, b);
      }
    }
    return [...buckets.values()].sort((a, b) => a.t - b.t);
  }, [rows]);

  // Live tail for whatever is selected (aggregate or one container).
  const live: ChartRow[] = useMemo(() => {
    if (!selectedId) return toRows(totals);
    return toRows(series[selectedId]?.points || []);
  }, [selectedId, totals, series]);

  // Longer history only exists in the bucketed series endpoint; the 1h view
  // uses the raw live tail so it stays licence-independent.
  useEffect(() => {
    if (!agentId || !selectedId || range === '1h') {
      setHistory(null);
      return;
    }
    let cancelled = false;
    setHistoryLoading(true);
    getContainerSeries(agentId, selectedId, { range })
      .then((res) => {
        if (cancelled) return;
        setHistory(
          (res.points || [])
            .map((p) => ({ t: p.t * 1000, rx: p.net_rx_rate || 0, tx: p.net_tx_rate || 0 }))
        );
      })
      .catch(() => {
        // Reports feature unavailable (e.g. Community licence): fall back to
        // the live tail instead of failing the section.
        if (!cancelled) setHistory(null);
      })
      .finally(() => !cancelled && setHistoryLoading(false));
    return () => {
      cancelled = true;
    };
  }, [agentId, selectedId, range]);

  // When older history arrives, show it followed by the fresher live points.
  const chartData = useMemo(() => {
    if (!history) return live;
    const newestHistory = history[history.length - 1]?.t ?? 0;
    return [...history, ...live.filter((p) => p.t > newestHistory)];
  }, [history, live]);

  const selected = selectedId ? series[selectedId] : undefined;
  const liveAggregate = lastRate(totals);

  const selectedName = selectedId
    ? rows.find((r) => r.id === selectedId)?.name || selected?.name || selectedId.slice(0, 12)
    : null;

  return (
    <GlassCard className="p-0 overflow-hidden shadow-xl border border-border">
      <button
        type="button"
        onClick={toggleOpen}
        className="w-full flex items-center justify-between px-4 py-3 hover:bg-elevated/60 transition-colors"
      >
        <div className="flex items-center gap-2">
          <ArrowsRightLeftIcon className="w-4 h-4 text-healthy" />
          <h2 className="text-sm font-bold text-ink">Network Throughput</h2>
          <span className="inline-flex items-center gap-1 text-[10px] font-semibold text-healthy">
            <span className="relative flex h-1.5 w-1.5">
              <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-healthy opacity-60" />
              <span className="relative inline-flex rounded-full h-1.5 w-1.5 bg-healthy" />
            </span>
            LIVE
          </span>
          {!open && liveAggregate && (
            <span className="text-[11px] font-mono text-ink-muted">
              ↓{formatRate(liveAggregate.rx)} ↑{formatRate(liveAggregate.tx)}
            </span>
          )}
        </div>
        {open ? <ChevronUpIcon className="w-4 h-4 text-ink-muted" /> : <ChevronDownIcon className="w-4 h-4 text-ink-muted" />}
      </button>

      {open && (
        <div className="border-t border-border grid grid-cols-1 xl:grid-cols-[minmax(0,1fr)_340px]">
          {/* Graph */}
          <div className="p-4 min-w-0">
            <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
              <div className="flex items-center gap-2 min-w-0">
                <h3 className="text-xs font-bold text-ink truncate">
                  {selectedId ? selectedName : 'All containers'}
                </h3>
                {selectedId && (
                  <button
                    type="button"
                    onClick={() => setSelectedId(null)}
                    className="text-[11px] font-semibold text-ice hover:underline"
                  >
                    ← all
                  </button>
                )}
                {historyLoading && <span className="text-[10px] text-ink-muted italic">loading history…</span>}
              </div>
              <div className="flex items-center gap-1">
                {RANGES.map((r) => (
                  <button
                    key={r}
                    type="button"
                    onClick={() => setRange(r)}
                    className={clsx(
                      'px-2 py-0.5 rounded text-[11px] font-semibold transition-colors',
                      range === r
                        ? 'bg-ice/15 text-ice border border-ice/30 dark:border-ice/20'
                        : 'text-ink-muted hover:text-ink border border-transparent'
                    )}
                  >
                    {r}
                  </button>
                ))}
              </div>
            </div>
            <ThroughputChart data={chartData} />
            <div className="flex items-center gap-4 mt-1 text-[11px] font-mono text-ink-muted">
              <span className="flex items-center gap-1.5"><span className="w-2.5 h-0.5 rounded bg-[var(--status-healthy)]" /> Receive</span>
              <span className="flex items-center gap-1.5"><span className="w-2.5 h-0.5 rounded bg-[var(--brand-accent)]" /> Transmit</span>
              {chartData.length > 0 && (
                <span className="ml-auto">
                  now ↓{formatRate(chartData[chartData.length - 1].rx)} ↑{formatRate(chartData[chartData.length - 1].tx)}
                </span>
              )}
            </div>
          </div>

          {/* Per-container rows */}
          <div className="border-t xl:border-t-0 xl:border-l border-border max-h-[300px] overflow-y-auto">
            <div className="px-3 py-2 sticky top-0 bg-elevated/90 backdrop-blur-sm border-b border-border text-[10px] uppercase tracking-wider font-semibold text-ink-muted flex items-center justify-between">
              <span>Container</span>
              <span>↓ / ↑ · 30s avg</span>
            </div>
            {rows.map((row) => {
              const last = row.last;
              return (
                <button
                  key={row.id}
                  type="button"
                  onClick={() => setSelectedId((cur) => (cur === row.id ? null : row.id))}
                  className={clsx(
                    'w-full flex items-center gap-2 px-3 py-1.5 text-left border-b border-border/50 transition-colors',
                    selectedId === row.id ? 'bg-ice/10' : 'hover:bg-elevated/60'
                  )}
                  title={selectedId === row.id ? 'Show all containers again' : `Show network graph for ${row.name}`}
                >
                  <span className="text-xs font-semibold text-ink truncate flex-1 min-w-0">{row.name}</span>
                  <RowSpark points={row.points} />
                  <span className="font-mono text-[10px] text-ink-muted whitespace-nowrap w-[118px] text-right">
                    {last ? `↓${formatRate(last.rx)} ↑${formatRate(last.tx)}` : '—'}
                  </span>
                </button>
              );
            })}
            {rows.length === 0 && (
              <div className="px-3 py-6 text-xs text-ink-muted italic">No containers on this host yet.</div>
            )}
          </div>
        </div>
      )}
    </GlassCard>
  );
};
