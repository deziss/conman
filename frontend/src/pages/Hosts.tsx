import { useState, useEffect } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { AddHostModal } from '../components/AddHostModal';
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
    ChevronUpIcon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import toast from 'react-hot-toast';

export const Hosts = () => {
    // Single source of truth: HostContext owns the host list; this page just renders it
    // and keeps it fresh via the context's refreshHosts.
    const { hosts, loading, refreshHosts } = useHost();
    const [expandedHost, setExpandedHost] = useState<string | null>(null);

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
                <h2 className="text-3xl font-bold tracking-tight text-transparent bg-clip-text bg-gradient-to-r from-ice to-info">
                    Hosts
                </h2>
                <div className="flex items-center gap-3">
                    <button
                        onClick={() => setShowAddHost(true)}
                        className="inline-flex items-center gap-2 bg-copper hover:bg-copper-strong text-copper-on text-sm font-medium px-4 py-2 rounded-lg transition-colors shadow-lg shadow-info/20"
                    >
                        <PlusIcon className="w-4 h-4" />
                        Add Host
                    </button>
                    <button
                        onClick={refreshHosts}
                        className="inline-flex items-center gap-2 text-sm px-4 py-2 rounded-lg border border-border text-ink-muted hover:bg-elevated dark:hover:bg-surface/5 transition-colors"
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
                            Click on a host row to see containers and detailed system information.
                        </p>
                    </div>
                </div>
            </GlassCard>

            {/* Hosts List */}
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
