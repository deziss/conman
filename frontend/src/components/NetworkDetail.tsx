import { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { Dialog, Transition } from '@headlessui/react';
import { Fragment } from 'react';
import { clsx } from 'clsx';
import { ChevronRightIcon, XMarkIcon } from '@heroicons/react/24/solid';
import api from '../services/api';
import { getContainerSeries } from '../services/reports';
import { useNetThroughput, formatRate, type NetPoint } from '../hooks/useNetThroughput';
import {
  isOnNetwork,
  sumLivePoints,
  toRows,
  HISTORY_RANGES,
  type HistoryRange,
  type NetMemberContainer,
  type NetworkLike,
} from '../utils/netMembership';
import { ThroughputChart, RowSpark } from './NetCharts';

const healthDot = (state?: string) =>
  state === 'running'
    ? 'bg-healthy'
    : state === 'exited' || state === 'dead'
      ? 'bg-critical'
      : 'bg-warning';

const stateLabel = (state?: string) => state || 'unknown';

/**
 * Slide-over with everything about one network: the connections it has
 * (attached containers with per-container traffic), combined throughput with
 * live and historical graphs, and a topology map of the network and its
 * containers.
 */
export const NetworkDetailPanel = ({
  open,
  onClose,
  agentId,
  network,
}: {
  open: boolean;
  onClose: () => void;
  agentId: string | undefined;
  network: NetworkLike | null;
}) => {
  const [containers, setContainers] = useState<NetMemberContainer[]>([]);
  const [loading, setLoading] = useState(false);
  const [range, setRange] = useState<HistoryRange>('1h');
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [history, setHistory] = useState<{ t: number; rx: number; tx: number }[] | null>(null);
  const [historyLoading, setHistoryLoading] = useState(false);
  const series = useNetThroughput(open && agentId ? agentId : undefined);

  useEffect(() => {
    if (!open || !agentId) return;
    let cancelled = false;
    setLoading(true);
    api
      .get<NetMemberContainer[]>(`/agents/${agentId}/containers`)
      .then(({ data }) => !cancelled && setContainers(data || []))
      .catch(() => !cancelled && setContainers([]))
      .finally(() => !cancelled && setLoading(false));
    return () => {
      cancelled = true;
    };
  }, [open, agentId, network?.id]);

  const members = useMemo(
    () => (network ? containers.filter((c) => isOnNetwork(c, network.name)) : []),
    [containers, network],
  );

  // Live per-member series. Metric history outlives container recreation, so
  // only currently attached members are charted.
  const rows = useMemo(() => {
    const list = members
      .map((c) => {
        const s = series[c.id];
        const points = s?.points || [];
        const last = points[points.length - 1];
        return { id: c.id, name: c.name, state: c.state, points, last };
      })
      .filter((r) => r.points.length > 0);
    return list.sort((a, b) => (b.last?.rx + b.last?.tx || 0) - (a.last?.rx + a.last?.tx || 0));
  }, [members, series]);

  const totals = useMemo(() => sumLivePoints(rows), [rows]);

  const live = useMemo(
    () => (selectedId ? toRows(series[selectedId]?.points || []) : toRows(totals)),
    [selectedId, series, totals],
  );

  // Longer history: per container when one is selected, summed across members
  // otherwise. The reports series endpoint may be unavailable; degrade to the
  // live tail.
  useEffect(() => {
    if (!open || !agentId || range === '1h') {
      setHistory(null);
      return;
    }
    let cancelled = false;
    setHistoryLoading(true);
    const fetchOne = (id: string) =>
      getContainerSeries(agentId, id, { range }).then((res) => res.points || []);
    const work: Promise<{ t: number; rx: number; tx: number }[]> = selectedId
      ? fetchOne(selectedId).then((pts) =>
          pts.map((p) => ({ t: p.t * 1000, rx: p.net_rx_rate || 0, tx: p.net_tx_rate || 0 })),
        )
      : Promise.all(members.map((m) => fetchOne(m.id).catch(() => []))).then((perContainer) => {
          const byT = new Map<number, { rx: number; tx: number }>();
          for (const pts of perContainer) {
            for (const p of pts) {
              const k = p.t * 1000;
              const b = byT.get(k) || { rx: 0, tx: 0 };
              b.rx += p.net_rx_rate || 0;
              b.tx += p.net_tx_rate || 0;
              byT.set(k, b);
            }
          }
          return [...byT.entries()]
            .map(([t, v]) => ({ t, ...v }))
            .sort((a, b) => a.t - b.t);
        });
    work
      .then((pts) => !cancelled && setHistory(pts))
      .catch(() => !cancelled && setHistory(null))
      .finally(() => !cancelled && setHistoryLoading(false));
    return () => {
      cancelled = true;
    };
  }, [open, agentId, members, selectedId, range]);

  const chartData = useMemo(() => {
    if (!history) return live;
    const newest = history[history.length - 1]?.t ?? 0;
    return [...history, ...live.filter((p) => p.t > newest)];
  }, [history, live]);

  const liveAggregate = totals[totals.length - 1];
  const subnet = network?.ipam?.config?.[0]?.subnet;
  const gateway = network?.ipam?.config?.[0]?.gateway;
  const connections = members.length || network?.containers || 0;
  const chartTitle = selectedId
    ? rows.find((r) => r.id === selectedId)?.name || selectedId.slice(0, 12)
    : 'All connected containers';

  const mapList = members.slice(0, 12);

  return (
    <Transition.Root show={open} as={Fragment}>
      <Dialog as="div" className="relative z-50" onClose={onClose}>
        <Transition.Child
          as={Fragment}
          enter="ease-out duration-200"
          enterFrom="opacity-0"
          enterTo="opacity-100"
          leave="ease-in duration-150"
          leaveFrom="opacity-100"
          leaveTo="opacity-0"
        >
          <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
        </Transition.Child>
        <div className="fixed inset-0 overflow-hidden">
          <div className="absolute inset-0 flex justify-end">
            <Transition.Child
              as={Fragment}
              enter="transform transition ease-out duration-200"
              enterFrom="translate-x-full"
              enterTo="translate-x-0"
              leave="transform transition ease-in duration-150"
              leaveFrom="translate-x-0"
              leaveTo="translate-x-full"
            >
              <Dialog.Panel className="flex h-full w-full max-w-3xl flex-col border-l border-border bg-surface shadow-2xl">
                {/* Header */}
                <div className="flex items-start justify-between gap-4 border-b border-border px-5 py-4">
                  <div className="min-w-0">
                    <Dialog.Title className="truncate text-lg font-bold text-ink">
                      {network?.name || 'Network'}
                    </Dialog.Title>
                    <p className="mt-0.5 text-xs text-ink-muted">
                      {[network?.driver, network?.scope, subnet && `subnet ${subnet}`, gateway && `gw ${gateway}`]
                        .filter(Boolean)
                        .join(' · ')}
                    </p>
                    <div className="mt-2 flex flex-wrap items-center gap-2 text-[11px] font-semibold">
                      <span className="rounded-md border border-border bg-elevated px-2 py-0.5 text-ink">
                        {connections} connection{connections === 1 ? '' : 's'}
                      </span>
                      {network?.internal && (
                        <span className="rounded-md border border-info/30 bg-info/10 px-2 py-0.5 text-info">internal</span>
                      )}
                      {liveAggregate && (
                        <span className="rounded-md border border-healthy/30 bg-healthy/10 px-2 py-0.5 font-mono text-healthy">
                          ↓{formatRate(liveAggregate.rx)} ↑{formatRate(liveAggregate.tx)}
                        </span>
                      )}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={onClose}
                    className="rounded-lg p-1.5 text-ink-muted hover:bg-elevated hover:text-ink transition-colors"
                    aria-label="Close network details"
                  >
                    <XMarkIcon className="h-5 w-5" />
                  </button>
                </div>

                <div className="flex-1 overflow-y-auto p-5 space-y-5">
                  {/* Topology map */}
                  <section aria-label="Network map" className="rounded-ui border border-border bg-elevated/40 p-4">
                    <h3 className="text-xs font-bold uppercase tracking-wider text-ink-muted">Topology</h3>
                    <NetworkMap networkName={network?.name || ''} members={members} series={series} />
                    {members.length > mapList.length && (
                      <p className="mt-1 text-[10px] text-ink-muted text-center">
                        + {members.length - mapList.length} more connected container
                        {members.length - mapList.length === 1 ? '' : 's'}
                      </p>
                    )}
                  </section>

                  {/* Throughput graph */}
                  <section aria-label="Network throughput history" className="rounded-ui border border-border bg-elevated/40 p-4">
                    <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
                      <div className="flex items-center gap-2 min-w-0">
                        <h3 className="text-xs font-bold uppercase tracking-wider text-ink-muted">Throughput</h3>
                        <span className="text-xs font-semibold text-ink truncate">{chartTitle}</span>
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
                        {HISTORY_RANGES.map((r) => (
                          <button
                            key={r}
                            type="button"
                            onClick={() => setRange(r)}
                            className={clsx(
                              'px-2 py-0.5 rounded text-[11px] font-semibold transition-colors',
                              range === r
                                ? 'bg-ice/15 text-ice border border-ice/30'
                                : 'text-ink-muted hover:text-ink border border-transparent',
                            )}
                          >
                            {r}
                          </button>
                        ))}
                      </div>
                    </div>
                    <ThroughputChart data={chartData} height={200} />
                    <div className="flex items-center gap-4 mt-1 text-[11px] font-mono text-ink-muted">
                      <span className="flex items-center gap-1.5">
                        <span className="w-2.5 h-0.5 rounded bg-[var(--status-healthy)]" /> Receive
                      </span>
                      <span className="flex items-center gap-1.5">
                        <span className="w-2.5 h-0.5 rounded bg-[var(--brand-accent)]" /> Transmit
                      </span>
                    </div>
                  </section>

                  {/* Connections */}
                  <section aria-label="Connected containers">
                    <div className="flex items-center justify-between mb-2">
                      <h3 className="text-xs font-bold uppercase tracking-wider text-ink-muted">
                        Connections ({members.length})
                      </h3>
                      <span className="text-[10px] text-ink-muted">↓ / ↑ · 30s avg</span>
                    </div>
                    {loading && <p className="text-xs text-ink-muted italic">Loading containers…</p>}
                    {!loading && members.length === 0 && (
                      <p className="rounded-ui border border-dashed border-border-strong p-4 text-center text-xs text-ink-muted">
                        No containers are connected to this network.
                      </p>
                    )}
                    <div className="rounded-ui border border-border divide-y divide-border/50 overflow-hidden">
                      {members.map((c) => {
                        const row = rows.find((r) => r.id === c.id);
                        const isSelected = selectedId === c.id;
                        return (
                          <div
                            key={c.id}
                            className={clsx('flex items-center gap-3 px-3 py-2', isSelected && 'bg-ice/10')}
                          >
                            <span className={clsx('h-2 w-2 shrink-0 rounded-full', healthDot(c.state))} title={stateLabel(c.state)} />
                            <Link
                              to={`/containers/${c.id}`}
                              className="min-w-0 flex-1 truncate text-xs font-semibold text-ink hover:text-ice hover:underline"
                              title={`${c.name} (${stateLabel(c.state)})`}
                            >
                              {c.name}
                            </Link>
                            {c.ip_address && (
                              <span className="hidden sm:inline font-mono text-[10px] text-ink-muted">{c.ip_address}</span>
                            )}
                            {row ? (
                              <>
                                <button
                                  type="button"
                                  onClick={() => setSelectedId((cur) => (cur === c.id ? null : c.id))}
                                  className="flex items-center gap-2 rounded px-1 py-0.5 hover:bg-elevated transition-colors"
                                  title={isSelected ? 'Show all containers again' : `Show traffic graph for ${c.name}`}
                                >
                                  <RowSpark points={row.points} />
                                  <span className="font-mono text-[10px] text-ink-muted whitespace-nowrap w-[118px] text-right">
                                    {row.last ? `↓${formatRate(row.last.rx)} ↑${formatRate(row.last.tx)}` : '—'}
                                  </span>
                                  <ChevronRightIcon className="h-3 w-3 text-ink-muted" />
                                </button>
                              </>
                            ) : (
                              <span className="font-mono text-[10px] text-ink-muted w-[118px] text-right">no metrics</span>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </section>
                </div>
              </Dialog.Panel>
            </Transition.Child>
          </div>
        </div>
      </Dialog>
    </Transition.Root>
  );
};

/** Radial topology map: the network in the middle, containers around it. */
export const NetworkMap = ({
  networkName,
  members,
  series,
}: {
  networkName: string;
  members: NetMemberContainer[];
  series: Record<string, { points: NetPoint[] }>;
}) => {
  const shown = members.slice(0, 12);
  const width = 640;
  const height = 240;
  const cx = width / 2;
  const cy = height / 2;
  const rx = 250;
  const ry = 88;
  const pos = shown.map((m, i) => {
    const angle = (Math.PI * 2 * i) / Math.max(shown.length, 1) - Math.PI / 2;
    return { ...m, x: cx + rx * Math.cos(angle), y: cy + ry * Math.sin(angle) };
  });
  const traffic = (id: string) => {
    const p = series[id]?.points;
    const last = p?.[p.length - 1];
    return last ? last.rx + last.tx : 0;
  };

  return (
    <div className="overflow-x-auto">
      <svg viewBox={`0 0 ${width} ${height}`} className="w-full min-w-[480px]" role="img" aria-label={`Map of network ${networkName}`}>
        {pos.map((m) => {
          const hot = traffic(m.id) > 0;
          return (
            <g key={m.id}>
              <line
                x1={cx}
                y1={cy}
                x2={m.x}
                y2={m.y}
                stroke={hot ? 'var(--status-healthy)' : 'var(--border-strong, #555)'}
                strokeWidth={hot ? 1.6 : 1}
                strokeOpacity={hot ? 0.8 : 0.4}
                strokeDasharray={hot ? undefined : '4 3'}
              />
            </g>
          );
        })}
        {/* Network node */}
        <rect x={cx - 90} y={cy - 18} width={180} height={36} rx={10} fill="var(--brand-accent)" fillOpacity={0.14} stroke="var(--brand-accent)" strokeWidth={1.4} />
        <text x={cx} y={cy + 4} textAnchor="middle" fontSize={12} fontWeight={700} fill="var(--text-primary)">
          {networkName.length > 24 ? `${networkName.slice(0, 23)}…` : networkName}
        </text>
        {/* Container nodes */}
        {pos.map((m) => {
          const hot = traffic(m.id) > 0;
          const running = m.state !== 'exited' && m.state !== 'dead';
          const color = !running ? 'var(--status-critical)' : hot ? 'var(--status-healthy)' : 'var(--text-secondary)';
          const label = m.name.length > 18 ? `${m.name.slice(0, 17)}…` : m.name;
          const labelY = m.y < cy ? m.y - 14 : m.y + 22;
          return (
            <g key={`n-${m.id}`}>
              <circle cx={m.x} cy={m.y} r={7} fill={color} fillOpacity={hot ? 0.9 : 0.5} />
              <text x={m.x} y={labelY} textAnchor="middle" fontSize={10} fill="var(--text-primary)" fontWeight={hot ? 700 : 400}>
                {label}
              </text>
            </g>
          );
        })}
        {shown.length === 0 && (
          <text x={cx} y={cy + 48} textAnchor="middle" fontSize={11} fill="var(--text-secondary)" fontStyle="italic">
            No connected containers
          </text>
        )}
      </svg>
    </div>
  );
};
