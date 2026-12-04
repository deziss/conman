import { useState } from 'react';
import { useHost } from '../../contexts/HostContext';
import { GlassCard } from '../ui/GlassCard';
import { ServerStackIcon, TrashIcon, PlusIcon } from '@heroicons/react/24/outline';
import { AddHostModal } from '../AddHostModal';
import { ConfirmModal } from '../ui/ConfirmModal';
import api from '../../services/api';
import { toast } from 'react-hot-toast';

export const HostSettings = () => {
    const { hosts, refreshHosts, loading } = useHost();
    const [addModalOpen, setAddModalOpen] = useState(false);
    const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean, hostId: string, hostName: string } | null>(null);

    const handleDelete = async () => {
        if (!confirmDelete) return;
        try {
            await api.delete(`/agents/${confirmDelete.hostId}`);
            toast.success(`Host ${confirmDelete.hostName} removed successfully`);
            refreshHosts();
        } catch (error) {
            toast.error("Failed to remove host");
        } finally {
            setConfirmDelete(null);
        }
    };

    return (
        <div className="space-y-6">
            <div className="flex justify-between items-center">
                <div>
                     <h3 className="text-lg font-medium text-ink">Registered Agents</h3>
                     <p className="text-sm text-ink-muted">Manage Docker hosts connected to this server</p>
                </div>
                <button 
                    onClick={() => setAddModalOpen(true)}
                    className="flex items-center space-x-2 bg-copper hover:bg-copper-strong text-on-accent px-4 py-2 rounded-lg text-sm font-medium transition-colors shadow-lg shadow-copper/20"
                >
                    <PlusIcon className="w-5 h-5" />
                    <span>Add Host</span>
                </button>
            </div>

            <GlassCard className="p-0 overflow-hidden">
                <div className="overflow-x-auto">
                    <table className="min-w-full divide-y divide-border">
                        <thead className="bg-surface/50">
                            <tr>
                                <th scope="col" className="px-6 py-3 text-left text-xs font-medium text-ink-muted uppercase tracking-wider">Status</th>
                                <th scope="col" className="px-6 py-3 text-left text-xs font-medium text-ink-muted uppercase tracking-wider">Name</th>
                                <th scope="col" className="px-6 py-3 text-left text-xs font-medium text-ink-muted uppercase tracking-wider">Mode</th>
                                <th scope="col" className="px-6 py-3 text-left text-xs font-medium text-ink-muted uppercase tracking-wider">Stats</th>
                                <th scope="col" className="px-6 py-3 text-right text-xs font-medium text-ink-muted uppercase tracking-wider opacity-0">Actions</th>
                            </tr>
                        </thead>
                        <tbody className="bg-surface/50 dark:bg-transparent divide-y divide-border">
                            {hosts.map((host) => (
                                <tr key={host.id} className="hover:bg-elevated dark:hover:bg-surface/5 transition-colors">
                                    <td className="px-6 py-4 whitespace-nowrap">
                                        <div className="flex items-center">
                                            <span className={`inline-flex h-2.5 w-2.5 rounded-full mr-2 ${host.status === 'healthy' ? 'bg-healthy' : 'bg-critical'}`}></span>
                                            <span className="text-sm text-ink-muted capitalize">{host.status}</span>
                                        </div>
                                    </td>
                                    <td className="px-6 py-4 whitespace-nowrap">
                                        <div className="flex items-center">
                                            <ServerStackIcon className="h-5 w-5 text-ink-muted mr-3" />
                                            <div className="text-sm font-medium text-ink">{host.name}</div>
                                        </div>
                                    </td>
                                    <td className="px-6 py-4 whitespace-nowrap text-sm text-ink-muted">
                                        <span className="px-2 py-1 bg-elevated rounded text-xs font-mono">{host.mode || 'unknown'}</span>
                                    </td>
                                    <td className="px-6 py-4 whitespace-nowrap text-sm text-ink-muted font-mono text-xs">
                                        {host.host_info ? (
                                             <>
                                             CPUs: {host.host_info.cpu_count || '-'} <br/>
                                             Mem: {host.host_info.mem_total ? Math.round(host.host_info.mem_total / 1024 / 1024 / 1024) + 'GB' : '-'}
                                             </>
                                        ) : '-'}
                                    </td>
                                    <td className="px-6 py-4 whitespace-nowrap text-right text-sm font-medium">
                                        {host.id !== 'local' && (
                                            <button 
                                                onClick={() => setConfirmDelete({ isOpen: true, hostId: host.id, hostName: host.name })}
                                                className="text-ink-muted hover:text-critical/85 transition-colors p-2 rounded-full hover:bg-critical/10"
                                            >
                                                <TrashIcon className="w-5 h-5" />
                                            </button>
                                        )}
                                    </td>
                                </tr>
                            ))}
                            {hosts.length === 0 && !loading && (
                                <tr>
                                    <td colSpan={5} className="px-6 py-8 text-center text-ink-muted">
                                        No agents connected. Click "Add Host" to get started.
                                    </td>
                                </tr>
                            )}
                        </tbody>
                    </table>
                </div>
            </GlassCard>

            <AddHostModal 
                isOpen={addModalOpen} 
                onClose={() => setAddModalOpen(false)} 
                onHostAdded={refreshHosts} 
            />

            <ConfirmModal
                isOpen={!!confirmDelete}
                onClose={() => setConfirmDelete(null)}
                onConfirm={handleDelete}
                title="Remove Host"
                message={`Are you sure you want to remove host "${confirmDelete?.hostName}"? This will stop monitoring but will not affect the host itself.`}
                isDestructive={true}
                confirmText="Remove"
            />
        </div>
    );
};
