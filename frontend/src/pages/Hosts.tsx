import { useState, useEffect } from 'react';
import { useNavigate } from 'react-router-dom';
import { GlassCard } from '../components/ui/GlassCard';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { AddHostModal } from '../components/AddHostModal';
import { HostStatCard } from '../components/HostStatCard';
import { useHost } from '../contexts/HostContext';
import { PlusIcon } from '@heroicons/react/24/outline';
import { 
    ServerStackIcon, 
    ArrowPathIcon, 
    TrashIcon, 
    ComputerDesktopIcon,
    SignalIcon,
    SignalSlashIcon,
    Square3Stack3DIcon,
    CircleStackIcon,
    CubeIcon,
    ChevronDownIcon,
    ChevronUpIcon,
    Bars3Icon,
    Squares2X2Icon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import toast from 'react-hot-toast';
import {
    canOfferContainerdInstall,
    streamContainerdSetup,
    type InstallProgress,
} from '../lib/containerdInstall';

interface InstallState {
    hostId: string;
    lines: InstallProgress[];
    running: boolean;
}

export const Hosts = () => {
    // Single source of truth: HostContext owns the host list; this page just renders it
    // and keeps it fresh via the context's refreshHosts.
    const { hosts, currentHost, loading, refreshHosts } = useHost();
    const navigate = useNavigate();
    const [expandedHost, setExpandedHost] = useState<string | null>(null);

    // Grid shows the dashboard's CPU/Memory/Disk card; list keeps the expandable
    // rows with per-host system info and containers. Remembered across visits.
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

    // containerd bootstrap: one confirm target and one live progress stream at a
    // time. Only hosts whose agent reports can_install render the action.
    const [confirmInstall, setConfirmInstall] = useState<{ isOpen: boolean; id: string; name: string }>({ isOpen: false, id: '', name: '' });
    const [isInstalling, setIsInstalling] = useState(false);
    const [install, setInstall] = useState<InstallState | null>(null);

    const appendInstallLine = (line: InstallProgress) => {
        setInstall((prev) => (prev ? { ...prev, lines: [...prev.lines, line] } : prev));
    };

    const executeInstall = async () => {
        const { id, name } = confirmInstall;
        setIsInstalling(true);
        setInstall({ hostId: id, running: true, lines: [] });
        // Keep the dialog open for the whole run: the stream is the feedback.
        let failure: string | null = null;
        try {
            await streamContainerdSetup(id, appendInstallLine);
            toast.success(`containerd installed on ${name}`);
            await refreshHosts();
        } catch (error: any) {
            const msg: string = error?.message || 'containerd install failed';
            failure = msg;
            appendInstallLine({ stage: 'setup', status: 'error', message: msg });
            toast.error(msg);
        } finally {
            setInstall((prev) => (prev ? { ...prev, running: false } : prev));
            setIsInstalling(false);
        }
        if (failure) throw new Error(failure);
    };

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

    const getStatusColor = (status: string) => {
        switch (status) {
            case 'healthy':
                return 'bg-healthy/10 text-healthy border-healthy/20';
            case 'degraded':
                return 'bg-warning/10 text-warning border-warning/20';
            default:
                return 'bg-critical/10 text-critical border-critical/20';
        }
    };

    const formatTimeAgo = (timestamp: string) => {
        if (!timestamp) return 'Never';
        const date = new Date(timestamp);
        if (date.getFullYear() < 2000) return 'Never';
        const now = new Date();
        const seconds = Math.floor((now.getTime() - date.getTime()) / 1000);
        if (seconds < 60) return 'Just now';
        if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
        if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
        return `${Math.floor(seconds / 86400)}d ago`;
    };

    const formatBytes = (bytes: number) => {
        if (!bytes) return '0 B';
        const k = 1024;
        const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.floor(Math.log(bytes) / Math.log(k));
        return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
    };

    const toggleExpand = (id: string) => {
        setExpandedHost(expandedHost === id ? null : id);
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
                            Click a host to open its details. In list view you can also expand a row to see its containers and system information.
                        </p>
                    </div>
                </div>
            </GlassCard>

            {/* Hosts. Grid = the CPU/Memory/Disk card (same one the Dashboard used
                to render inline); list = the expandable rows with system info and
                containers. Grid columns only increase once each card still has
                room for its three gauges to read. */}
            {view === 'grid' && !loading && hosts.length > 0 ? (
                <div className="grid grid-cols-1 lg:grid-cols-2 2xl:grid-cols-3 gap-5">
                    {hosts.map((host) => (
                        <HostStatCard
                            key={host.id}
                            host={host}
                            // The ring marks the host the rest of the UI is
                            // scoped to, which is what the Dashboard card meant
                            // by `isActive` — not the list's expand state.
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
                    hosts.map((host) => (
                        <GlassCard key={host.id} className="p-0 overflow-hidden">
                            {/* Main Row */}
                            <div 
                                className="p-4 hover:bg-surface/5 cursor-pointer transition-colors"
                                onClick={() => toggleExpand(host.id)}
                            >
                                <div className="flex items-center justify-between">
                                    <div className="flex items-center space-x-4">
                                        <div className="p-2 bg-elevated rounded-lg">
                                            <ComputerDesktopIcon className="w-6 h-6 text-ice" />
                                        </div>
                                        <div>
                                            <p className="font-semibold text-ink">{host.name}</p>
                                            <p className="text-xs text-ink-muted">
                                                {host.host_info?.hostname || host.id.substring(0, 12)}...
                                            </p>
                                        </div>
                                        <span className={`inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium border ${getStatusColor(host.status)}`}>
                                            {host.status === 'healthy' ? (
                                                <SignalIcon className="w-3 h-3 mr-1" />
                                            ) : (
                                                <SignalSlashIcon className="w-3 h-3 mr-1" />
                                            )}
                                            {host.status}
                                        </span>
                                        <span className={`inline-flex items-center px-2 py-0.5 rounded-full text-xs font-medium border ${
                                            (host.runtime_type || host.host_info?.runtime_type || 'docker') === 'containerd'
                                                ? 'bg-warning/10 text-warning border-warning/30'
                                                : (host.runtime_type || host.host_info?.runtime_type || 'docker') === 'podman'
                                                    ? 'bg-copper/10 text-copper border-copper/30'
                                                    : (host.runtime_type || host.host_info?.runtime_type || 'docker') === 'kiri'
                                                        ? 'bg-runtime-kiri/10 text-runtime-kiri border-runtime-kiri/30'
                                                        : 'bg-info/10 text-info border-info/30'
                                        }`}>
                                            {host.runtime_type || host.host_info?.runtime_type || 'docker'}
                                        </span>
                                    </div>

                                    {/* Stats Summary */}
                                    <div className="flex items-center space-x-6">
                                        <div className="flex items-center space-x-2 text-sm">
                                            <Square3Stack3DIcon className="w-4 h-4 text-healthy" />
                                            <span className="text-healthy font-semibold">
                                                {host.containers?.filter(c => c.state === 'running').length || 0}
                                            </span>
                                            <span className="text-ink-muted">/ {host.containers?.length || 0}</span>
                                        </div>
                                        <div className="flex items-center space-x-2 text-sm">
                                            <CircleStackIcon className="w-4 h-4 text-info" />
                                            <span className="text-ink-muted">{host.images?.length || 0}</span>
                                        </div>
                                        <div className="flex items-center space-x-2 text-sm">
                                            <CubeIcon className="w-4 h-4 text-copper" />
                                            <span className="text-ink-muted">{host.volumes?.length || 0}</span>
                                        </div>
                                        <div className="text-xs text-ink-muted w-24">
                                            {formatTimeAgo(host.last_report || host.last_heartbeat || '')}
                                        </div>
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleDelete(host.id); }}
                                            className="text-ink-muted hover:text-critical/85 transition-colors p-1"
                                        >
                                            <TrashIcon className="w-5 h-5" />
                                        </button>
                                        {expandedHost === host.id ? (
                                            <ChevronUpIcon className="w-5 h-5 text-ink-muted" />
                                        ) : (
                                            <ChevronDownIcon className="w-5 h-5 text-ink-muted" />
                                        )}
                                    </div>
                                </div>
                            </div>

                            {/* Expanded Details */}
                            {expandedHost === host.id && (
                                <div className="border-t border-border dark:border-white/5 bg-elevated/70">
                                    {/* System Info */}
                                    <div className="p-4 border-b border-border dark:border-white/5">
                                        <h4 className="text-sm font-semibold text-ink mb-3">System Information</h4>
                                        <div className="grid grid-cols-2 md:grid-cols-4 gap-4 text-sm">
                                            <div>
                                                <p className="text-ink-muted">OS</p>
                                                <p className="text-ink-muted font-medium">{host.host_info?.os || 'Unknown'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Runtime</p>
                                                <p className="text-ink-muted font-medium">{host.host_info?.runtime_version || host.host_info?.docker_version || 'Unknown'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Kernel</p>
                                                <p className="text-ink-muted font-medium">{host.host_info?.kernel_version || 'Unknown'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Memory</p>
                                                <p className="text-ink-muted font-medium">{host.host_info?.memory_total ? formatBytes(host.host_info.memory_total) : 'Unknown'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">CPUs</p>
                                                <p className="text-ink-muted font-medium">{host.host_info?.cpus || 'Unknown'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Mode</p>
                                                <p className="text-ink-muted font-medium">{host.mode || 'hybrid'}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Agent version</p>
                                                <p className="text-ink-muted font-medium font-mono">
                                                    {host.agent_version || 'unknown'}
                                                </p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Last Report</p>
                                                <p className="text-ink-muted font-medium">{formatTimeAgo(host.last_report || '')}</p>
                                            </div>
                                            <div>
                                                <p className="text-ink-muted">Last Heartbeat</p>
                                                <p className="text-ink-muted font-medium">{formatTimeAgo(host.last_heartbeat || '')}</p>
                                            </div>
                                        </div>
                                    </div>

                                    {/* containerd bootstrap. Rendered only when the
                                        agent itself reports can_install, which is
                                        fail-closed: unknown, container, already
                                        installed, unsupported and non-elevated hosts
                                        all render nothing here. */}
                                    {canOfferContainerdInstall(host.host_info?.runtime_install) && (
                                        <div className="p-4 border-b border-border dark:border-white/5">
                                            <div className="flex items-center justify-between gap-4">
                                                <div>
                                                    <h4 className="text-sm font-semibold text-ink">Runtime</h4>
                                                    <p className="text-xs text-ink-muted mt-1">
                                                        This host is bare metal and has no containerd yet.
                                                        {host.host_info?.runtime_install?.reason ? ` ${host.host_info.runtime_install.reason}` : ''}
                                                    </p>
                                                </div>
                                                <button
                                                    onClick={() => setConfirmInstall({ isOpen: true, id: host.id, name: host.name })}
                                                    disabled={isInstalling}
                                                    className="shrink-0 inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong disabled:opacity-50 text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors"
                                                >
                                                    <CubeIcon className="w-4 h-4" />
                                                    Install containerd
                                                </button>
                                            </div>
                                            {install?.hostId === host.id && install.lines.length > 0 && (
                                                <div className="mt-3 max-h-64 overflow-y-auto rounded border border-border dark:border-white/5 bg-elevated/50 p-3 font-mono text-xs space-y-1">
                                                    {install.lines.map((line, i) => (
                                                        <div
                                                            key={i}
                                                            className={
                                                                line.status === 'error'
                                                                    ? 'text-critical'
                                                                    : line.status === 'done'
                                                                        ? 'text-healthy'
                                                                        : 'text-ink-muted'
                                                            }
                                                        >
                                                            <span className="opacity-60">[{line.stage}]</span> {line.message}
                                                        </div>
                                                    ))}
                                                    {install.running && <div className="text-ink-muted animate-pulse">working...</div>}
                                                </div>
                                            )}
                                        </div>
                                    )}

                                    {/* Containers */}
                                    <div className="p-4">
                                        <h4 className="text-sm font-semibold text-ink mb-3">
                                            Containers ({host.containers?.length || 0})
                                        </h4>
                                        {host.containers && host.containers.length > 0 ? (
                                            <div className="space-y-2">
                                                {host.containers.slice(0, 10).map((container) => (
                                                    <div key={container.id} className="flex items-center justify-between text-sm bg-elevated/50 border border-border dark:border-white/5 rounded px-3 py-2">
                                                        <div className="flex items-center space-x-3">
                                                            <span className={`w-2 h-2 rounded-full ${container.state === 'running' ? 'bg-healthy' : 'bg-elevated'}`} />
                                                            <span className="text-ink-muted font-mono">{container.name?.replace('/', '') || container.id.substring(0, 12)}</span>
                                                        </div>
                                                        <div className="flex items-center space-x-4">
                                                            <span className="text-xs text-ink-muted">{container.image}</span>
                                                            <span className={`text-xs px-2 py-0.5 rounded font-medium ${container.state === 'running' ? 'bg-healthy/20 text-healthy' : 'bg-elevated text-ink-muted'}`}>
                                                                {container.state}
                                                            </span>
                                                        </div>
                                                    </div>
                                                ))}
                                                {host.containers.length > 10 && (
                                                    <p className="text-xs text-ink-muted text-center py-2">
                                                        + {host.containers.length - 10} more containers
                                                    </p>
                                                )}
                                            </div>
                                        ) : (
                                            <p className="text-sm text-ink-muted">No containers</p>
                                        )}
                                    </div>
                                </div>
                            )}
                        </GlassCard>
                    ))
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

            <ConfirmModal
                isOpen={confirmInstall.isOpen}
                onClose={() => { if (!isInstalling) setConfirmInstall({ isOpen: false, id: '', name: '' }); }}
                onConfirm={executeInstall}
                title="Install containerd"
                message={`Install containerd on ${confirmInstall.name || 'this host'}? The archive is downloaded from the official containerd GitHub releases and its SHA-256 checksum is verified before anything is written. This registers a system service and changes the machine PATH, so the agent needs administrator/root rights. On Windows the Windows Containers / Hyper-V feature may need enabling, which requires a reboot — conman never reboots a host for you.`}
                confirmText="Install"
                isDestructive={true}
                isLoading={isInstalling}
                loadingText="Installing..."
            />

            <AddHostModal
                isOpen={showAddHost}
                onClose={() => setShowAddHost(false)}
                onHostAdded={() => { setShowAddHost(false); refreshHosts(); }}
            />
        </div>
    );
};
