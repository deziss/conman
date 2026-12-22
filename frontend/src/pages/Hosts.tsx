import { useState, useEffect } from 'react';
import { useNavigate } from 'react-router-dom';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { AddHostModal } from '../components/AddHostModal';
import { HostStatCard } from '../components/HostStatCard';
import { HealthDot } from '../components/RingGauge';
import { useHost } from '../contexts/HostContext';
import { PlusIcon } from '@heroicons/react/24/outline';
import {
    ArrowPathIcon,
    TrashIcon,
    Bars3Icon,
    Squares2X2Icon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import toast from 'react-hot-toast';
import {
    formatTimeAgo,
    hostCounts,
    hostGauges,
    hostRuntime,
    loadColor,
    runtimeBadge,
    type Gauge,
} from '../lib/hostStats';

/** loadColor returns palette names; the arc needs the CSS variable behind them. */
const arcColor: Record<string, string> = {
    indigo: 'var(--status-info)',
    amber: 'var(--status-warning)',
    rose: 'var(--status-critical)',
};

const R = 8.5;
const CIRC = 2 * Math.PI * R;

/**
 * Specimen's radial gauge shrunk to fit one table row. The arc is decoration,
 * so it is aria-hidden and the numeric readout beside it carries the value -
 * colour is never the only signal, and no text has to shrink below 11px.
 */
const MiniGauge = ({ percent }: { percent: number | null }) => (
    <svg width="22" height="22" viewBox="0 0 22 22" aria-hidden="true" focusable="false" className="shrink-0">
        <circle cx="11" cy="11" r={R} fill="none" stroke="var(--border-subtle)" strokeWidth="2.5" />
        <circle
            cx="11"
            cy="11"
            r={R}
            fill="none"
            stroke={arcColor[loadColor(percent)] || 'var(--status-info)'}
            strokeWidth="2.5"
            strokeLinecap="round"
            strokeDasharray={`${((percent ?? 0) / 100) * CIRC} ${CIRC}`}
            transform="rotate(-90 11 11)"
        />
    </svg>
);

const MetricCell = ({ gauge }: { gauge: Gauge }) => (
    <div className="flex items-center gap-2 min-w-0">
        <MiniGauge percent={gauge.percent} />
        <div className="min-w-0 flex-1 text-right leading-tight">
            <div className="num text-xs text-ink">{gauge.percent === null ? '—' : `${gauge.percent}%`}</div>
            <div className="num text-[11px] text-ink-muted truncate">{gauge.value}</div>
        </div>
    </div>
);

/**
 * One grid template drives the header and every row, so the columns line up
 * without a real table. The list scrolls horizontally instead of wrapping,
 * because a wrapped row loses the alignment that makes it scannable.
 */
const COLS =
    'grid items-center gap-x-3 grid-cols-[minmax(180px,1.3fr)_repeat(3,minmax(104px,1fr))_minmax(66px,0.6fr)_minmax(52px,0.5fr)_minmax(52px,0.5fr)_74px_26px]';

export const Hosts = () => {
    // Single source of truth: HostContext owns the host list; this page just renders it
    // and keeps it fresh via the context's refreshHosts.
    const { hosts, currentHost, loading, refreshHosts } = useHost();
    const navigate = useNavigate();

    // Grid shows the card with CPU/Memory/Disk; list is the compact row with the
    // same three numbers as rings. Both open the host's detail page. Remembered
    // across visits.
    const [view, setView] = useState<'list' | 'grid'>(
        () => (localStorage.getItem('conman_hosts_view') === 'grid' ? 'grid' : 'list')
    );
    const changeView = (next: 'list' | 'grid') => {
        setView(next);
        localStorage.setItem('conman_hosts_view', next);
    };

    useEffect(() => {
        const interval = setInterval(refreshHosts, 15000);
        return () => clearInterval(interval);
    }, [refreshHosts]);

    const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean; id: string }>({ isOpen: false, id: '' });
    const [isDeleting, setIsDeleting] = useState(false);
    const [showAddHost, setShowAddHost] = useState(false);

    const handleDelete = (id: string) => {
        setConfirmDelete({ isOpen: true, id });
    };

    const executeDelete = async () => {
        setIsDeleting(true);
        try {
            await api.delete(`/agents/${confirmDelete.id}`);
            toast.success("Host removed");
            await refreshHosts();
            setConfirmDelete({ isOpen: false, id: '' });
        } catch (error: any) {
            // Re-throw so ConfirmModal stays open with the error surfaced inline
            const msg = error.response?.data?.error || "Failed to remove host";
            toast.error(msg);
            throw new Error(msg);
        } finally {
            setIsDeleting(false);
        }
    };

    return (
        <div className="space-y-3">
             <div className="flex items-center justify-between">
                <h1 className="page-title text-ink">
                    Hosts
                </h1>
                <div className="flex items-center gap-2">
                    <button
                        onClick={() => setShowAddHost(true)}
                        className="inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors"
                    >
                        <PlusIcon className="w-4 h-4" />
                        Add Host
                    </button>
                    {/* List / grid view switch */}
                    <div className="inline-flex items-center rounded-lg border border-border p-0.5" role="group" aria-label="Hosts view">
                        <button
                            onClick={() => changeView('list')}
                            aria-pressed={view === 'list'}
                            title="List view"
                            className={`inline-flex h-7 items-center gap-1.5 px-2.5 rounded-md text-xs font-medium transition-colors ${
                                view === 'list' ? 'bg-elevated text-ink' : 'text-ink-muted hover:text-ink'
                            }`}
                        >
                            <Bars3Icon className="w-4 h-4" />
                            List
                        </button>
                        <button
                            onClick={() => changeView('grid')}
                            aria-pressed={view === 'grid'}
                            title="Grid view"
                            className={`inline-flex h-7 items-center gap-1.5 px-2.5 rounded-md text-xs font-medium transition-colors ${
                                view === 'grid' ? 'bg-elevated text-ink' : 'text-ink-muted hover:text-ink'
                            }`}
                        >
                            <Squares2X2Icon className="w-4 h-4" />
                            Grid
                        </button>
                    </div>
                    <button
                        onClick={refreshHosts}
                        className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-border text-ink-muted hover:bg-elevated dark:hover:bg-surface/5 transition-colors"
                    >
                        <ArrowPathIcon className="w-4 h-4" />
                        Refresh
                    </button>
                </div>
            </div>

            {/* Hosts. Grid = the card with three CPU/Memory/Disk gauges; list =
                one hairline-divided table whose rows carry the same three
                numbers as mini gauges. Both open the host detail page. */}
            {view === 'grid' && !loading && hosts.length > 0 ? (
                <div className="grid grid-cols-1 lg:grid-cols-2 2xl:grid-cols-3 gap-3">
                    {hosts.map((host) => (
                        <HostStatCard
                            key={host.id}
                            host={host}
                            // The ring marks the host the rest of the UI is
                            // scoped to, which is what the Dashboard card meant
                            // by `isActive`.
                            isActive={currentHost?.id === host.id}
                            onClick={() => navigate(`/hosts/${host.id}`)}
                            onDelete={() => handleDelete(host.id)}
                        />
                    ))}
                </div>
            ) : (
            <div className="glass rounded-ui overflow-x-auto">
                {loading ? (
                    <div className="p-6 text-center animate-pulse text-ink-muted">Loading...</div>
                ) : hosts.length === 0 ? (
                    <div className="p-6 text-center text-ink-muted">
                        No hosts connected. Deploy the agent to register hosts.
                    </div>
                ) : (
                    <>
                        {/* Labels live in the header instead of repeating in every row. */}
                        <div className={`${COLS} border-b border-border px-3 py-1.5 text-[11px] uppercase tracking-wide text-ink-muted`}>
                            <span>Host</span>
                            <span className="text-right">CPU</span>
                            <span className="text-right">Memory</span>
                            <span className="text-right">Disk</span>
                            <span className="text-right" title="Running / total containers">Containers</span>
                            <span className="text-right" title="Images">Images</span>
                            <span className="text-right" title="Volumes">Volumes</span>
                            <span className="text-right">Last seen</span>
                            <span className="sr-only">Actions</span>
                        </div>
                        <div className="divide-y divide-border">
                            {hosts.map((host) => {
                                const gauges = hostGauges(host.stats, host.host_info?.cpus || 0);
                                const counts = hostCounts(host);
                                const runtime = hostRuntime(host);
                                return (
                                <div
                                    key={host.id}
                                    onClick={() => navigate(`/hosts/${host.id}`)}
                                    role="link"
                                    tabIndex={0}
                                    onKeyDown={(e) => {
                                        if (e.key === 'Enter' || e.key === ' ') {
                                            e.preventDefault();
                                            navigate(`/hosts/${host.id}`);
                                        }
                                    }}
                                    className={`${COLS} px-3 py-1.5 cursor-pointer transition-colors hover:bg-surface/5 ${currentHost?.id === host.id ? 'bg-elevated' : ''}`}
                                >
                                    <div className="flex items-center gap-2 min-w-0">
                                        <HealthDot status={host.status} />
                                        <div className="min-w-0">
                                            <p className="text-sm font-medium text-ink truncate">{host.name}</p>
                                            <p className="text-[11px] text-ink-muted font-mono truncate">
                                                {host.host_info?.hostname || host.id.substring(0, 12)}
                                            </p>
                                        </div>
                                        <span className={`shrink-0 inline-flex items-center px-1.5 py-0.5 rounded-full text-[11px] font-medium border ${runtimeBadge(runtime)}`}>
                                            {runtime}
                                        </span>
                                    </div>

                                    <MetricCell gauge={gauges.cpu} />
                                    <MetricCell gauge={gauges.memory} />
                                    <MetricCell gauge={gauges.disk} />

                                    <div className="num text-xs text-right whitespace-nowrap" title="Running / total containers">
                                        <span className="text-healthy font-semibold">{counts.running}</span>
                                        <span className="text-ink-muted">/{counts.total}</span>
                                    </div>
                                    <div className="num text-xs text-right text-ink-muted" title="Images">{counts.images}</div>
                                    <div className="num text-xs text-right text-ink-muted" title="Volumes">{host.volumes?.length || 0}</div>
                                    <div className="num text-[11px] text-ink-muted text-right whitespace-nowrap">
                                        {formatTimeAgo(host.last_report || host.last_heartbeat || '')}
                                    </div>
                                    <button
                                        onClick={(e) => { e.stopPropagation(); handleDelete(host.id); }}
                                        className="text-ink-muted hover:text-critical/85 transition-colors p-1"
                                        aria-label="Remove host"
                                        title="Remove host"
                                    >
                                        <TrashIcon className="w-4 h-4" />
                                    </button>
                                </div>
                                );
                            })}
                        </div>
                    </>
                )}
            </div>
            )}


            {/* Footer */}
            <div className="text-xs text-ink-muted text-center">
                Showing {hosts.length} host(s) • Auto-refresh every 15s
            </div>

            <ConfirmModal
                isOpen={confirmDelete.isOpen}
                onClose={() => { if (!isDeleting) setConfirmDelete({ isOpen: false, id: '' }); }}
                onConfirm={executeDelete}
                title="Remove Host"
                message="Are you sure you want to remove this host? All associated data (snapshots, metrics, alerts) will be deleted."
                confirmText="Remove"
                isDestructive={true}
                isLoading={isDeleting}
                loadingText="Removing..."
            />

            <AddHostModal
                isOpen={showAddHost}
                onClose={() => setShowAddHost(false)}
                onHostAdded={() => { setShowAddHost(false); refreshHosts(); }}
            />
        </div>
    );
};
