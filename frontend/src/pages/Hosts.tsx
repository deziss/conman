import { useState, useEffect } from 'react';
import { useNavigate } from 'react-router-dom';
import { GlassCard } from '../components/ui/GlassCard';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { AddHostModal } from '../components/AddHostModal';
import { HostStatCard } from '../components/HostStatCard';
import { HealthDot, HostRings } from '../components/RingGauge';
import { useHost } from '../contexts/HostContext';
import { PlusIcon } from '@heroicons/react/24/outline';
import {
    ServerStackIcon,
    ArrowPathIcon,
    TrashIcon,
    Square3Stack3DIcon,
    CircleStackIcon,
    CubeIcon,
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
    runtimeBadge,
} from '../lib/hostStats';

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
        <div className="space-y-6">
             <div className="flex items-center justify-between">
                <h2 className="text-3xl font-bold tracking-tight text-ink">
                    Hosts
                </h2>
                <div className="flex items-center gap-3">
                    <button
                        onClick={() => setShowAddHost(true)}
                        className="inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors shadow-lg shadow-copper/20"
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

            {/* Info Card */}
            <GlassCard className="p-4 bg-info/5 border-info/20">
                <div className="flex items-start space-x-3">
                    <ServerStackIcon className="w-5 h-5 text-info mt-0.5" />
                    <div>
                        <p className="text-sm text-ink-muted">
                            Hosts are machines running the Conman agent. They automatically register and push container data to this server.
                        </p>
                        <p className="text-xs text-ink-muted mt-1">
                            Click a host to open its details: system information, containers and resource history.
                        </p>
                    </div>
                </div>
            </GlassCard>

            {/* Hosts. Grid = the card with three CPU/Memory/Disk gauges; list =
                the compact row carrying the same three numbers as rings in the
                free space in the middle. Both open the host detail page. */}
            {view === 'grid' && !loading && hosts.length > 0 ? (
                <div className="grid grid-cols-1 lg:grid-cols-2 2xl:grid-cols-3 gap-5">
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
            <div className="space-y-4">
                {loading ? (
                    <GlassCard className="p-8 text-center animate-pulse text-ink-muted">Loading...</GlassCard>
                ) : hosts.length === 0 ? (
                    <GlassCard className="p-8 text-center text-ink-muted">
                        No hosts connected. Deploy the agent to register hosts.
                    </GlassCard>
                ) : (
                    hosts.map((host) => {
                        const gauges = hostGauges(host.stats, host.host_info?.cpus || 0);
                        const counts = hostCounts(host);
                        const runtime = hostRuntime(host);
                        return (
                        <GlassCard key={host.id} className="p-0 overflow-hidden">
                            {/* Row: identity on the left, usage rings in the
                                middle, counts and actions on the right. No
                                expander - the whole row opens the detail page. */}
                            <div
                                className="p-4 hover:bg-surface/5 cursor-pointer transition-colors"
                                onClick={() => navigate(`/hosts/${host.id}`)}
                                role="link"
                                tabIndex={0}
                                onKeyDown={(e) => {
                                    if (e.key === 'Enter' || e.key === ' ') {
                                        e.preventDefault();
                                        navigate(`/hosts/${host.id}`);
                                    }
                                }}
                            >
                                <div className="flex items-center justify-between gap-6 flex-wrap">
                                    <div className="flex items-center gap-2.5 min-w-[190px]">
                                        <HealthDot status={host.status} />
                                        <div className="min-w-0">
                                            <p className="font-semibold text-ink truncate">{host.name}</p>
                                            <p className="text-xs text-ink-muted font-mono truncate">
                                                {host.host_info?.hostname || host.id.substring(0, 12)}
                                            </p>
                                        </div>
                                        <span className={`shrink-0 inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium border ${runtimeBadge(runtime)}`}>
                                            {runtime}
                                        </span>
                                    </div>

                                    <HostRings gauges={gauges} className="flex-1 justify-center min-w-fit" />

                                    <div className="flex items-center gap-5 shrink-0">
                                        <div className="flex items-center gap-2 text-sm" title="Running / total containers">
                                            <Square3Stack3DIcon className="w-4 h-4 text-healthy" />
                                            <span className="text-healthy font-semibold">{counts.running}</span>
                                            <span className="text-ink-muted">/ {counts.total}</span>
                                        </div>
                                        <div className="flex items-center gap-2 text-sm" title="Images">
                                            <CircleStackIcon className="w-4 h-4 text-info" />
                                            <span className="text-ink-muted">{counts.images}</span>
                                        </div>
                                        <div className="flex items-center gap-2 text-sm" title="Volumes">
                                            <CubeIcon className="w-4 h-4 text-copper" />
                                            <span className="text-ink-muted">{host.volumes?.length || 0}</span>
                                        </div>
                                        <div className="text-xs text-ink-muted w-20 text-right">
                                            {formatTimeAgo(host.last_report || host.last_heartbeat || '')}
                                        </div>
                                        <button
                                            onClick={(e) => { e.stopPropagation(); handleDelete(host.id); }}
                                            className="text-ink-muted hover:text-critical/85 transition-colors p-1"
                                            aria-label="Remove host"
                                        >
                                            <TrashIcon className="w-5 h-5" />
                                        </button>
                                    </div>
                                </div>
                            </div>
                        </GlassCard>
                        );
                    })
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
