import clsx from 'clsx';
import { useState, useEffect, useMemo } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { 
    SignalIcon, 
    TrashIcon, 
    PlusIcon, 
    ArrowPathIcon,
    EyeIcon,
    ChevronUpIcon,
    ChevronDownIcon,
    Square2StackIcon,
    LinkIcon,
    ClipboardDocumentIcon
} from '@heroicons/react/24/solid';
import api from '../services/api';
import { useHostCapability } from '../lib/containerActions';
import { toast } from 'react-hot-toast';
import { InspectModal } from '../components/InspectModal';
import { useHost } from '../contexts/HostContext';
import { useCache } from '../contexts/CacheContext';
import { useTask } from '../contexts/TaskContext';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { Pagination } from '../components/ui/Pagination';
import HostBadge from '../components/ui/HostBadge';
import { BusyTable } from '../components/ui/Skeleton';
import { Dialog, Transition } from '@headlessui/react';
import { Fragment } from 'react';
import { NetworkDetailPanel } from '../components/NetworkDetail';

interface Network {
  id: string; // Lowercase
  name: string; // Lowercase
  driver: string;
  scope: string;
  created: string; 
  internal: boolean;
  attachable: boolean;
  ingress: boolean;
  containers?: number;
  ipam?: { driver?: string; config?: { subnet?: string; gateway?: string }[] };
}

type SortField = 'name' | 'driver' | 'scope' | 'created' | 'id';
type SortDirection = 'asc' | 'desc';

const isPredefinedNetwork = (name: string, driver?: string) => {
    const n = (name || '').toLowerCase().trim();
    return n === 'bridge' || n === 'host' || n === 'none' || driver === 'null' || driver === 'host';
};

export const Networks = () => {
  const [networks, setNetworks] = useState<Network[]>([]);
  const [loading, setLoading] = useState(true);
  // Re-read in flight while the existing rows stay visible.
  const [refreshing, setRefreshing] = useState(false);
  const [inspectData, setInspectData] = useState<any>(null);
  const [inspectModalOpen, setInspectModalOpen] = useState(false);
  const [createModalOpen, setCreateModalOpen] = useState(false);

  // Connect Modal State
  const [connectModalOpen, setConnectModalOpen] = useState(false);
  const [selectedNetworkId, setSelectedNetworkId] = useState<string | null>(null);
  const [connectContainerId, setConnectContainerId] = useState('');
  const [containers, setContainers] = useState<any[]>([]); // Simple list

  const { currentHost } = useHost();
  const createCap = useHostCapability(currentHost?.id, 'network.create');
  const connectCap = useHostCapability(currentHost?.id, 'network.connect');
  const removeCap = useHostCapability(currentHost?.id, 'network.remove');
  const { startTask } = useTask();
  const { invalidateHost } = useCache();
  
  // Sort State
  const [sortField, setSortField] = useState<SortField>('name');
  const [sortDirection, setSortDirection] = useState<SortDirection>('asc');

  // Row-click detail: connections, traffic history and topology of one network.
  const [detailNetwork, setDetailNetwork] = useState<Network | null>(null);

  // Create Form State
  const [newNetworkName, setNewNetworkName] = useState('');
  const [newNetworkDriver, setNewNetworkDriver] = useState('bridge');

  const fetchNetworks = async (opts: { background?: boolean } = {}) => {
    // `background` is the Refresh path: keep the rows on screen and signal with
    // the busy bar, rather than blanking a table mid-read. Also disables the
    // button while a refresh is in flight so it cannot be stacked.
    if (opts.background) {
      if (refreshing) return;
      setRefreshing(true);
    }
    try {
      if (!currentHost) return;
      const endpoint = `/agents/${currentHost.id}/networks`;
      const { data } = await api.get(endpoint);
      setNetworks(data || []);
    } catch (error) {
      console.error("Failed to fetch networks", error);
      if (opts.background) toast.error('Failed to refresh networks');
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  };

  const fetchContainers = async () => {
       try {
           if (!currentHost) return;
           const endpoint = `/agents/${currentHost.id}/containers`;
           const { data } = await api.get(endpoint);
           setContainers(data || []);
           if (data && data.length > 0) setConnectContainerId(data[0].id); // Lowercase id
       } catch (error) {
           console.error("Failed to fetch containers", error);
       }
  };

  useEffect(() => {
    fetchNetworks();
  }, [currentHost]);

  const handleCreateNetwork = async (e: React.FormEvent) => {
    if (!createCap.supported) {
      toast.error(createCap.reason ?? "Network creation is not supported by this host");
      return;
    }
      e.preventDefault();
      if (!newNetworkName) return;

      try {
          if (!currentHost) return;
          await api.post(`/agents/${currentHost.id}/networks`, { 
              Name: newNetworkName, // Docker generic create often expects Name/Driver capital or not?
              // My Agent Create uses types.NetworkCreateRequest which expects Name (Pascal)? 
              // Wait, ops.go decodes types.NetworkCreateRequest.
              // Let's check types definition. Usually Go JSON decoder is case-insensitive if exact match not found.
              // I'll send PascalCase to be safe as previously it was likely Pascal.
              // Actually frontend interface is lowercase. Let's try lowercase input but Go struct often has specific tags.
              // backend/internal/agent/ops.go: types.NetworkCreateRequest.
              // Docker types usually have Name, Driver.
              name: newNetworkName,
              driver: newNetworkDriver
          });
          invalidateHost(currentHost.id);
          toast.success(`Network ${newNetworkName} created`);
          setCreateModalOpen(false);
          setNewNetworkName('');
          setNewNetworkDriver('bridge');
          fetchNetworks();
      } catch (error) {
          toast.error("Failed to create network");
      }
  };

  const handleDuplicate = async (id: string) => {
    if (!createCap.supported) {
      toast.error(createCap.reason ?? "Network duplication is not supported by this host");
      return;
    }
       try {
           if (!currentHost) return;
           await api.post(`/agents/${currentHost.id}/networks/${id}/duplicate`);
           toast.success("Network duplicated");
           fetchNetworks();
       } catch (error) {
           toast.error("Failed to duplicate network");
       }
  };

  const handleOpenConnect = (id: string) => {
      setSelectedNetworkId(id);
      fetchContainers();
      setConnectModalOpen(true);
  };

  const handleConnect = async (e: React.FormEvent) => {
    if (!connectCap.supported) {
      toast.error(connectCap.reason ?? "Connecting networks is not supported by this host");
      return;
    }
      e.preventDefault();
      if (!selectedNetworkId || !connectContainerId) return;
      try {
           if (!currentHost) return;
           await api.post(`/agents/${currentHost.id}/networks/${selectedNetworkId}/connect`, {
               container_id: connectContainerId
           });
           toast.success("Container connected to network");
           setConnectModalOpen(false);
      } catch (error) {
           toast.error("Failed to connect container");
       }
  };

  const handleCopyId = (id: string) => {
      navigator.clipboard.writeText(id);
      toast.success("ID copied to clipboard");
  };

  const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean; id: string }>({ isOpen: false, id: '' });
  const [confirmPrune, setConfirmPrune] = useState(false);
  const [, setIsPruningNetworks] = useState(false);
  const [, setDeletingNetworkIds] = useState<Record<string, boolean>>({});

  const handleRemoveNetwork = (id: string) => {
    if (!removeCap.supported) {
      toast.error(removeCap.reason ?? "Network removal is not supported by this host");
      return;
    }
      const net = networks.find(n => n.id === id);
      if (net && isPredefinedNetwork(net.name, net.driver)) {
          toast.error(`Predefined Docker network '${net.name}' cannot be removed.`);
          return;
      }
      setConfirmDelete({ isOpen: true, id });
  };

  const handlePruneNetworks = async () => {
    if (!removeCap.supported) {
      toast.error(removeCap.reason ?? "Network pruning is not supported by this host");
      return;
    }
      if (!currentHost) return;
      setIsPruningNetworks(true);
      const task = startTask({
          type: 'prune',
          title: 'Pruning Docker Networks',
          resource: 'Unused bridge/overlay networks',
          initialLog: 'Sending network prune command to Docker daemon...'
      });

      try {
          task.setProgress(35);
          const { data } = await api.post(`/agents/${currentHost.id}/networks/prune`);
          const count = data?.networks_deleted?.length || 0;
          task.appendLog(`Docker pruned ${count} unused networks.`);
          task.complete(`Pruned ${count} unused networks`);
          toast.success(`Pruned ${count} unused networks`);
          setConfirmPrune(false);
          invalidateHost(currentHost.id);
          fetchNetworks();
      } catch (err: any) { 
          const errMsg = err.response?.data?.error || err.message || 'Failed to prune networks';
          task.fail(errMsg);
          toast.error(`Failed to prune networks: ${errMsg}`); 
      } finally {
          setIsPruningNetworks(false);
      }
  };

  const executeRemoveNetwork = async () => {
      const networkId = confirmDelete.id;
      if (!currentHost || !networkId) return;

      setDeletingNetworkIds(prev => ({ ...prev, [networkId]: true }));
      setConfirmDelete({ isOpen: false, id: '' });

      const toastId = toast.loading('Removing network...');
      try {
          await api.delete(`/agents/${currentHost.id}/networks/${encodeURIComponent(networkId)}`);
          toast.success('Network removed', { id: toastId });
          setNetworks(prev => prev.filter(n => n.id !== networkId));
          invalidateHost(currentHost.id);
          fetchNetworks();
      } catch (error: any) {
          const errMsg = error.response?.data?.error || error.response?.data || error.message || 'Failed to remove network. Ensure no containers are using it.';
          toast.error(`Failed to remove network: ${errMsg}`, { id: toastId });
      } finally {
          setDeletingNetworkIds(prev => {
              const next = { ...prev };
              delete next[networkId];
              return next;
          });
      }
  };

  const handleInspect = async (id: string) => {
      // Use logic similar to Volumes, find inside list or fetch?
      // Networks typically fetched with full detail in List.
      // But inspect gives more?
      // For now finding in list is simplest for unified view.
      const net = networks.find(n => n.id === id);
      setInspectData(net);
      setInspectModalOpen(true);
      // Logic for separate route omitted for brevity/unified simplicity.
  }

  const handleSort = (field: SortField) => {
      if (sortField === field) {
          setSortDirection(sortDirection === 'asc' ? 'desc' : 'asc');
      } else {
          setSortField(field);
          setSortDirection('asc');
      }
  };

  const sortedNetworks = useMemo(() => {
      return [...networks].sort((a, b) => {
          let aValue: any = a[sortField]; 
          let bValue: any = b[sortField];

          // Handle dates or strings
          if (sortField === 'created') {
             aValue = new Date(a.created || 0).getTime();
             bValue = new Date(b.created || 0).getTime();
          } else {
             aValue = String(aValue || '').toLowerCase();
             bValue = String(bValue || '').toLowerCase();
          }

          if (aValue < bValue) return sortDirection === 'asc' ? -1 : 1;
          if (aValue > bValue) return sortDirection === 'asc' ? 1 : -1;
          return 0;
      });
  }, [networks, sortField, sortDirection]);

  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(24);
  const paginatedNetworks = sortedNetworks.slice((page - 1) * pageSize, page * pageSize);

  useEffect(() => { setPage(1); }, [sortField, sortDirection]);

  const SortIcon = ({ field }: { field: SortField }) => {
      if (sortField !== field) return <div className="w-4 h-4 ml-1 opacity-0 group-hover:opacity-50" />;
      return sortDirection === 'asc' ? 
        <ChevronUpIcon className="w-4 h-4 ml-1 text-copper" /> : 
        <ChevronDownIcon className="w-4 h-4 ml-1 text-copper" />;
  };

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <h2 className="text-3xl font-bold tracking-tight text-ink">
          Networks
        </h2>
        <div className="flex items-center gap-3">
             <HostBadge name={currentHost?.name} />

             <button
                onClick={() => setCreateModalOpen(true)}
                className="inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors shadow-lg shadow-copper/20"
            >
                <PlusIcon className="w-4 h-4" />
                Create Network
            </button>

            <button
                onClick={() => setConfirmPrune(true)}
                disabled={!removeCap.supported}
                title={removeCap.supported ? undefined : removeCap.reason}
                className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-critical/30 dark:border-critical/20 text-critical hover:bg-critical/10 dark:hover:bg-critical/10 transition-colors"
            >
                <TrashIcon className="w-4 h-4" />
                Prune
            </button>
            <button
                onClick={() => fetchNetworks({ background: true })}
                disabled={refreshing}
                className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-border text-ink-muted hover:bg-elevated dark:hover:bg-surface/5 transition-colors disabled:opacity-60"
            >
                <ArrowPathIcon className={clsx('w-4 h-4', refreshing && 'animate-spin')} />
                Refresh
            </button>
        </div>
      </div>

      {/* Network Table */}
      <BusyTable busy={refreshing} label="Refreshing networks">
      <GlassCard className="overflow-hidden p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm text-ink-muted">
                <thead className="bg-black/5 dark:bg-surface/5 text-ink uppercase font-medium">
                    <tr>
                        <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('name')}>
                            <div className="flex items-center">Name <SortIcon field="name" /></div>
                        </th>
                        <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('id')}>
                             <div className="flex items-center">ID <SortIcon field="id" /></div>
                        </th>
                        <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('driver')}>
                             <div className="flex items-center">Driver <SortIcon field="driver" /></div>
                        </th>
                         <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('scope')}>
                             <div className="flex items-center">Scope <SortIcon field="scope" /></div>
                        </th>
                         <th className="px-6 py-4 hidden md:table-cell cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('created')}>
                             <div className="flex items-center">Created <SortIcon field="created" /></div>
                        </th>
                        <th className="px-6 py-4 text-center">Connections</th>
                        <th className="px-6 py-4 text-right">Actions</th>
                    </tr>
                </thead>
                <tbody className="divide-y divide-border dark:divide-white/5">
                    {loading ? (
                        <tr><td colSpan={7} className="px-6 py-8 text-center text-ink-muted animate-pulse">Loading networks...</td></tr>
                    ) : networks.length === 0 ? (
                        <tr><td colSpan={7} className="px-6 py-8 text-center text-ink-muted">No networks found.</td></tr>
                    ) : (
                        paginatedNetworks.map((net) => {
                            const isPredefined = isPredefinedNetwork(net.name, net.driver);
                            return (
                            <tr
                                key={net.id}
                                onClick={() => setDetailNetwork(net)}
                                className={clsx("hover:bg-black/5 dark:hover:bg-surface/5 transition-colors group cursor-pointer", isPredefined && "bg-ice/[0.01]")}
                                title="Show connections, traffic history and topology"
                            >
                                <td className="px-6 py-4 font-medium text-ink">
                                    <div className="flex items-center space-x-3 flex-wrap">
                                        <SignalIcon className="w-5 h-5 text-copper/50 flex-shrink-0" />
                                        <span title={net.name} className="truncate max-w-[200px]">{net.name}</span>
                                        {isPredefined && (
                                            <span className="inline-flex items-center px-1.5 py-0.2 rounded text-[10px] font-semibold bg-ice/10 text-ice border border-ice/30 dark:border-ice/20" title="Protected: Predefined Docker Network">
                                                System
                                            </span>
                                        )}
                                    </div>
                                </td>
                                <td className="px-6 py-4 font-mono text-xs text-ink-muted">
                                    {net.id?.substring(0, 12) || '-'}
                                </td>
                                <td className="px-6 py-4">
                                    <span className="px-2 py-1 rounded-md bg-elevated text-ink border border-border dark:border-white/5 text-xs">
                                        {net.driver}
                                    </span>
                                </td>
                                <td className="px-6 py-4">
                                     <span className={`px-2 py-1 rounded-md text-xs border ${
                                         net.scope === 'local' 
                                            ? 'bg-elevated text-ink border-border dark:text-ink-muted dark:border-white/5' 
                                            : 'bg-info/10 text-info border-info/30 dark:bg-info/10 dark:text-info dark:border-info/20'
                                     }`}>
                                        {net.scope}
                                    </span>
                                </td>
                                <td className="px-6 py-4 hidden md:table-cell text-xs text-ink-muted">
                                    <span title={net.created || ''}>
                                        {net.created ? new Date(net.created).toLocaleString() : '-'}
                                    </span>
                                </td>
                                <td className="px-6 py-4 text-center">
                                    <span className="inline-flex min-w-[24px] justify-center rounded-md border border-border bg-elevated px-1.5 py-0.5 font-mono text-xs text-ink">
                                        {net.containers ?? 0}
                                    </span>
                                </td>
                                <td className="px-6 py-4 text-right">
                                    <div className="flex items-center justify-end space-x-2">
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleCopyId(net.id); }}
                                            className="p-1.5 text-ink-muted hover:text-info/85 dark:hover:text-info/85 hover:bg-info/10 dark:hover:bg-info/10 rounded-lg transition-colors"
                                            title="Copy ID"
                                        >
                                            <ClipboardDocumentIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleInspect(net.id); }}
                                            className="p-1.5 text-ink-muted hover:bg-ice/10 dark:hover:bg-ice/10 rounded-lg transition-colors"
                                            title="Inspect"
                                        >
                                            <EyeIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleOpenConnect(net.id); }}
                                            className="p-1.5 text-ink-muted hover:text-healthy/85 dark:hover:text-healthy/85 hover:bg-healthy/10 dark:hover:bg-healthy/10 rounded-lg transition-colors"
                                            title="Connect Container"
                                        >
                                            <LinkIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleDuplicate(net.id); }}
                                            className="p-1.5 text-ink-muted hover:text-warning/85 dark:hover:text-warning/85 hover:bg-warning/10 dark:hover:bg-warning/10 rounded-lg transition-colors"
                                            title="Duplicate"
                                        >
                                            <Square2StackIcon className="w-4 h-4" />
                                        </button>
                                        
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleRemoveNetwork(net.id); }}
                                            disabled={isPredefined}
                                            className={clsx(
                                                "p-1.5 rounded-lg transition-colors",
                                                isPredefined 
                                                    ? "text-ink-muted cursor-not-allowed opacity-40" 
                                                    : "text-ink-muted hover:text-critical/85 dark:hover:text-critical/85 hover:bg-critical/10 dark:hover:bg-critical/10"
                                            )}
                                            title={isPredefined ? "Predefined Docker network cannot be removed" : "Remove"}
                                        >
                                            <TrashIcon className="w-4 h-4" />
                                        </button>
                                        
                                    </div>
                                </td>
                            </tr>
                        );
                        })
                    )}
                </tbody>
            </table>
          </div>
      </GlassCard>
      </BusyTable>

      <Pagination
        currentPage={page}
        totalItems={sortedNetworks.length}
        pageSize={pageSize}
        onPageChange={setPage}
        onPageSizeChange={(s) => { setPageSize(s); setPage(1); }}
      />

      <InspectModal
        isOpen={inspectModalOpen}
        onClose={() => setInspectModalOpen(false)}
        title="Network Details" 
        data={inspectData} 
      />

      <NetworkDetailPanel
        open={detailNetwork !== null}
        onClose={() => setDetailNetwork(null)}
        agentId={currentHost?.id}
        network={detailNetwork}
      />

      {/* Create Modal */}
      <Transition.Root show={createModalOpen} as={Fragment}>
        <Dialog as="div" className="relative z-50" onClose={setCreateModalOpen}>
            <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
            <div className="fixed inset-0 overflow-y-auto">
                <div className="flex min-h-full items-center justify-center p-4">
                    <Dialog.Panel className="w-full max-w-md transform overflow-hidden rounded-2xl bg-surface border border-border p-6 text-left align-middle shadow-2xl transition-all">
                        <Dialog.Title as="h3" className="text-lg font-semibold leading-6 text-ink mb-4">
                            Create Network
                        </Dialog.Title>
                        <form onSubmit={handleCreateNetwork} className="space-y-4">
                            <div>
                                <label className="block text-sm font-medium text-ink mb-1">Name</label>
                                <input
                                    type="text"
                                    required
                                    value={newNetworkName}
                                    onChange={(e) => setNewNetworkName(e.target.value)}
                                    className="w-full bg-elevated/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice"
                                    placeholder="my-network"
                                />
                            </div>
                            <div>
                                <label className="block text-sm font-medium text-ink mb-1">Driver</label>
                                <select
                                    value={newNetworkDriver}
                                    onChange={(e) => setNewNetworkDriver(e.target.value)}
                                    className="w-full bg-elevated/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                                >
                                    <option value="bridge">Bridge</option>
                                    <option value="host">Host</option>
                                    <option value="overlay">Overlay</option>
                                    <option value="macvlan">Macvlan</option>
                                    <option value="none">None</option>
                                </select>
                            </div>
                            <div className="mt-6 flex justify-end space-x-3">
                                <button
                                    type="button"
                                    onClick={() => setCreateModalOpen(false)}
                                    className="px-4 py-2 text-sm font-medium text-ink-muted hover:text-ink hover:bg-elevated dark:hover:bg-surface/5 rounded-lg transition-colors"
                                >
                                    Cancel
                                </button>
                                <button
                                    type="submit"
                                    className="px-4 py-2 text-sm font-medium bg-copper hover:bg-copper-strong text-on-accent rounded-lg transition-colors shadow-lg shadow-copper/20"
                                >
                                    Create
                                </button>
                            </div>
                        </form>
                    </Dialog.Panel>
                </div>
            </div>
        </Dialog>
      </Transition.Root>

            <ConfirmModal
                isOpen={confirmDelete.isOpen}
                onClose={() => setConfirmDelete({ isOpen: false, id: '' })}
                onConfirm={executeRemoveNetwork}
                title="Remove Network"
                message="Are you sure you want to remove this network?"
                confirmText="Remove"
                isDestructive={true}
            />
            <ConfirmModal
                isOpen={confirmPrune}
                onClose={() => setConfirmPrune(false)}
                onConfirm={handlePruneNetworks}
                title="Prune Networks"
                message="Remove all unused networks? This cannot be undone."
                confirmText="Prune"
                isDestructive={true}
            />

      {/* Connect Modal */}
      <Transition.Root show={connectModalOpen} as={Fragment}>
        <Dialog as="div" className="relative z-50" onClose={setConnectModalOpen}>
            <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
            <div className="fixed inset-0 overflow-y-auto">
                <div className="flex min-h-full items-center justify-center p-4">
                    <Dialog.Panel className="w-full max-w-md transform overflow-hidden rounded-2xl bg-surface border border-border p-6 text-left align-middle shadow-2xl transition-all">
                        <Dialog.Title as="h3" className="text-lg font-semibold leading-6 text-ink mb-4">
                            Connect Container
                        </Dialog.Title>
                        <form onSubmit={handleConnect} className="space-y-4">
                            <div>
                                <label className="block text-sm font-medium text-ink mb-1">Select Container</label>
                                <select
                                    value={connectContainerId}
                                    onChange={(e) => setConnectContainerId(e.target.value)}
                                    className="w-full bg-elevated/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                                >
                                    {containers.map((c: any) => (
                                        <option key={c.id} value={c.id}>
                                            {c.name || (c.names ? c.names[0] : c.id.substring(0, 12))}
                                        </option>
                                    ))}
                                </select>
                            </div>
                            <div className="mt-6 flex justify-end space-x-3">
                                <button
                                    type="button"
                                    onClick={() => setConnectModalOpen(false)}
                                    className="px-4 py-2 text-sm font-medium text-ink-muted hover:text-ink hover:bg-elevated dark:hover:bg-surface/5 rounded-lg transition-colors"
                                >
                                    Cancel
                                </button>
                                <button
                                    type="submit"
                                    className="px-4 py-2 text-sm font-medium bg-copper hover:bg-copper-strong text-on-accent rounded-lg transition-colors shadow-lg shadow-copper/20"
                                >
                                    Connect
                                </button>
                            </div>
                        </form>
                    </Dialog.Panel>
                </div>
            </div>
        </Dialog>
      </Transition.Root>
    </div>
  );
};
