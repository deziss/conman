import clsx from 'clsx';
import { useState, useEffect, useMemo, useCallback } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { 
    ArchiveBoxIcon, 
    TrashIcon, 
    PlusIcon, 
    ArrowPathIcon,
    EyeIcon,
    ServerIcon,
    ChevronDownIcon,
    ChevronUpIcon
} from '@heroicons/react/24/solid';
import { ServerStackIcon } from '@heroicons/react/24/outline';
import api, { STACK_OP_TIMEOUT } from '../services/api';
import { BusyTable } from '../components/ui/Skeleton';
import { useHostCapability } from '../lib/containerActions';
import { toast } from 'react-hot-toast';
import { InspectModal } from '../components/InspectModal';
import { useHost } from '../contexts/HostContext';
import { useTask } from '../contexts/TaskContext';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { Pagination } from '../components/ui/Pagination';
import HostBadge from '../components/ui/HostBadge';
import { Dialog, Transition } from '@headlessui/react';
import { Fragment } from 'react';
import { FileBrowser } from '../components/FileBrowser';
import { useCache } from '../contexts/CacheContext';
import { useLicense } from '../contexts/LicenseContext';

interface Volume {
  name: string;
  driver: string;
  mountpoint: string;
  created_at: string;
  scope: string;
  size?: number; // Added from System DF
  usage?: string[];
}

type SortField = 'name' | 'driver' | 'mountpoint' | 'created_at' | 'size';
type SortDirection = 'asc' | 'desc';

export const Volumes = () => {
  const [volumes, setVolumes] = useState<Volume[]>([]);
  const [loading, setLoading] = useState(true);
  // Re-read in flight while the previous rows stay visible.
  const [refreshing, setRefreshing] = useState(false);
  const [inspectData, setInspectData] = useState<any>(null);
  const [inspectModalOpen, setInspectModalOpen] = useState(false);

  // Browse State
  const [browseModalOpen, setBrowseModalOpen] = useState(false);
  const [browseContainerId, setBrowseContainerId] = useState<string | null>(null);
  const [browseVolName, setBrowseVolName] = useState('');

  const [createModalOpen, setCreateModalOpen] = useState(false);
  const { currentHost } = useHost();
  const createCap = useHostCapability(currentHost?.id, 'volume.create');
  const removeCap = useHostCapability(currentHost?.id, 'volume.remove');
  const { startTask } = useTask();

  // Sort State
  const [sortField, setSortField] = useState<SortField>('name');
  const [sortDirection, setSortDirection] = useState<SortDirection>('asc');
  
  // Create Form State
  const [newVolumeName, setNewVolumeName] = useState('');
  const newVolumeDriver = 'local';

  const { setCache, getCache, invalidateHost } = useCache();
  const cacheKey = `volumes-${currentHost?.id || 'local'}`;

  // Volume sizes are a paid entitlement: without `volume_sizes` we skip the
  // /system/df request entirely (the server refuses it too) and drop the
  // SIZE column, so Community never sees or triggers the du/inspect scan.
  const { hasFeature, loading: licenseLoading } = useLicense();
  const showSizes = hasFeature('volume_sizes');
  const canDownload = hasFeature('file_download');

  // Sizes come from /system/df, an expensive du/inspect scan, so exactly one
  // call covers every row. It is *not* fetched inside fetchVolumes: the licence
  // resolves after mount, and coupling the two made the list's load depend on an
  // entitlement that was still unknown on the first render - the list then
  // cached with no sizes and the SIZE column read "N/A" for the whole session.
  // The fetch sizes into a side map and the table joins it at render.
  const [sizeByName, setSizeByName] = useState<Map<string, number> | null>(null);
  // The scan is the slowest thing on this page (10s+ against a real host), so
  // "N/A" is actively misleading for the whole window: it is the same string
  // used when a size genuinely cannot be known. Track the in-flight state and
  // render "computing" instead, and keep them distinct.
  const [sizesLoading, setSizesLoading] = useState(false);

  // Keyed on the host *id* rather than the host object: the context hands out a
  // new object identity on some renders, and depending on that would re-fire the
  // most expensive request this page makes.
  const hostId = currentHost?.id;

  const fetchSizes = useCallback(async () => {
    if (!showSizes || !hostId) {
      setSizeByName(null);
      setSizesLoading(false);
      return;
    }
    setSizesLoading(true);
    // Drop the previous results before scanning. Volume names are not unique
    // across hosts, so joining a stale map would show one host's number beside
    // another host's volume, which is worse than showing nothing.
    setSizeByName(null);
    try {
      const { data } = await api.get(`/agents/${hostId}/system/df`, { timeout: STACK_OP_TIMEOUT });
      const sizes = new Map<string, number>();
      // df answers with the daemon's own PascalCase payload, unlike the agent's
      // camelCase volume list.
      (data?.Volumes ?? []).forEach((v: any) => {
        if (v?.UsageData && v.UsageData.Size !== undefined) {
          sizes.set(v.Name, v.UsageData.Size);
        }
      });
      setSizeByName(sizes);
    } catch (error) {
      // A failed df must not blank the page: the list is perfectly usable without
      // sizes, and df is the slowest call here - most likely to time out or 502
      // while an agent is mid-restart.
      console.error("Volume sizes unavailable", error);
      setSizeByName(null);
    } finally {
      setSizesLoading(false);
    }
  }, [hostId, showSizes]);

  useEffect(() => {
    // Re-runs when the entitlement arrives after mount, which is the case that
    // used to be missed entirely.
    if (licenseLoading) return;
    fetchSizes();
  }, [fetchSizes, licenseLoading]);

  const fetchVolumes = async (forceRefresh = false) => {
    // Check cache
    if (!forceRefresh) {
        const cached = getCache(cacheKey);
        if (cached) {
            setVolumes(cached);
            setLoading(false);
            return;
        }
    }

    // A manual Refresh should not wipe a table the operator is reading. Show the
    // skeleton only when there is nothing to show; otherwise a top bar says the
    // list is being re-read.
    if (forceRefresh && volumes.length > 0) setRefreshing(true);
    else setLoading(true);
    try {
      if (!currentHost) return;
      const volRes = await api.get(`/agents/${currentHost.id}/volumes`);

      const volumesData: Volume[] = volRes.data || [];
      // Handle casing from legacy local endpoint if needed (PascalCase -> camelCase)
      // Agent uses lowercase protocol. Local might use PascalCase.
      // We normalize to lowercase.
      const normalizedVolumes = volumesData.map((v: any) => ({
          name: v.Name || v.name,
          driver: v.Driver || v.driver,
          mountpoint: v.Mountpoint || v.mountpoint,
          created_at: v.CreatedAt || v.created_at,
          scope: v.Scope || v.scope,
          usage: v.usage
      }));

      setVolumes(normalizedVolumes);
      setCache(cacheKey, normalizedVolumes); 

    } catch (error) {
      console.error("Failed to fetch volumes", error);
      toast.error("Failed to load volume data");
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  };

  useEffect(() => {
    fetchVolumes();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentHost]);

  const handleCreateVolume = async (e: React.FormEvent) => {
    if (!createCap.supported) {
      toast.error(createCap.reason ?? "Volume creation is not supported by this host");
      return;
    }
      e.preventDefault();
      if (!newVolumeName) return;

      try {
          if (!currentHost) return;
          await api.post(`/agents/${currentHost.id}/volumes`, { 
              name: newVolumeName,
              driver: newVolumeDriver
          });
          toast.success(`Volume ${newVolumeName} created`);
          setCreateModalOpen(false);
          setNewVolumeName('');
          fetchVolumes(true);
      } catch (error) {
          toast.error("Failed to create volume");
      }
  };

  const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean; id: string }>({ isOpen: false, id: '' });
  const [confirmPrune, setConfirmPrune] = useState(false);
  const [deletingVolumeIds, setDeletingVolumeIds] = useState<Record<string, boolean>>({});
  const [, setIsPruningVolumes] = useState(false);

  const handleRemoveVolume = (name: string) => {
    if (!removeCap.supported) {
      toast.error(removeCap.reason ?? "Volume removal is not supported by this host");
      return;
    }
      setConfirmDelete({ isOpen: true, id: name });
  };

  const handlePruneVolumes = async () => {
    if (!removeCap.supported) {
      toast.error(removeCap.reason ?? "Volume pruning is not supported by this host");
      return;
    }
      if (!currentHost) return;
      setIsPruningVolumes(true);
      const task = startTask({
          type: 'prune',
          title: 'Pruning Docker Volumes',
          resource: 'Unattached local storage volumes',
          initialLog: 'Requesting Docker daemon to clean unattached volumes...'
      });

      try {
          task.setProgress(35);
          const { data } = await api.post(`/agents/${currentHost.id}/volumes/prune`);
          const count = data?.volumes_deleted?.length || 0;
          task.appendLog(`Docker pruned ${count} unused volumes.`);
          task.complete(`Pruned ${count} unused volumes`);
          toast.success(`Pruned ${count} unused volumes`);
          setConfirmPrune(false);
          invalidateHost(currentHost.id);
          fetchVolumes(true);
      } catch (err: any) { 
          const errMsg = err.response?.data?.error || err.message || 'Failed to prune volumes';
          task.fail(errMsg);
          toast.error(`Failed to prune volumes: ${errMsg}`); 
      } finally {
          setIsPruningVolumes(false);
      }
  };

  const executeRemoveVolume = async () => {
      const volName = confirmDelete.id;
      if (!currentHost || !volName) return;

      setDeletingVolumeIds(prev => ({ ...prev, [volName]: true }));
      setConfirmDelete({ isOpen: false, id: '' });

      const task = startTask({
          type: 'remove',
          title: 'Removing Docker Volume',
          resource: volName,
          initialLog: `Requesting Docker daemon to remove volume ${volName}...`
      });

      try {
          task.setProgress(40);
          await api.delete(`/agents/${currentHost.id}/volumes/${encodeURIComponent(volName)}`);
          task.appendLog(`Volume ${volName} removed from filesystem.`);
          task.complete(`Volume ${volName} removed`);
          toast.success('Volume removed');
          setVolumes(prev => prev.filter(v => v.name !== volName));
          fetchVolumes(true);
      } catch (error: any) {
          const errMsg = error.response?.data?.error || error.response?.data || error.message || 'Failed to remove volume. Ensure it is not in use.';
          task.fail(errMsg);
          toast.error(`Failed to remove volume: ${errMsg}`);
      } finally {
          setDeletingVolumeIds(prev => {
              const next = { ...prev };
              delete next[volName];
              return next;
          });
      }
  };

  const handleInspect = async (name: string) => {
      try {
          // Use docker inspect logic? Or use object from list?
          // Agent LIST returns full objects.
          // Or we can fetch details.
          // Agent doesn't have explicit inspect endpoint for volumes other than list?
          // I added /api/volumes (list). I didn't add /api/volumes/{name}.
          // But I can just use the item from the list for now.
          const vol = volumes.find(v => v.name === name);
          setInspectData(vol);
          setInspectModalOpen(true);
      } catch (error) {
          toast.error("Failed to inspect volume");
      }
  }

  const handleDownloadVolume = async (name: string) => {
      try {
           if (!currentHost) return;
           const endpoint = `/agents/${currentHost.id}/volumes/${encodeURIComponent(name)}/browse`; 

           const { data } = await api.post(endpoint);
           if (!data.containerId) return;

           const downloadUrl = `${api.defaults.baseURL}/agents/${currentHost.id}/containers/${data.containerId}/files/download?path=/mnt/volume`;
           window.location.href = downloadUrl;
           toast.success("Download started");

      } catch (error) {
          toast.error("Failed to prepare download");
      }
  };

  const handleBrowse = async (name: string) => {
      try {
           if (!currentHost) return;
           const endpoint = `/agents/${currentHost.id}/volumes/${encodeURIComponent(name)}/browse`;

           const { data } = await api.post(endpoint);
           if (data.containerId) {
               setBrowseContainerId(data.containerId);
               setBrowseVolName(name);
               setBrowseModalOpen(true);
           }
      } catch (error) {
          console.error(error);
          toast.error("Failed to open volume browser");
      }
  };

  const handleSort = (field: SortField) => {
      if (sortField === field) {
          setSortDirection(sortDirection === 'asc' ? 'desc' : 'asc');
      } else {
          setSortField(field);
          setSortDirection('asc');
      }
  };

  // Join the size map at render rather than storing it on the rows: sizes are
  // volatile and are deliberately not written to the host cache, so a cached
  // list plus a fresh df always renders current numbers.
  const rowsWithSizes = useMemo<Volume[]>(() => {
      if (!sizeByName) return volumes;
      return volumes.map(v => (sizeByName.has(v.name) ? { ...v, size: sizeByName.get(v.name) } : v));
  }, [volumes, sizeByName]);

  // While df runs, every row's size is unknown-but-coming; once it has failed
  // or returned without an entry, "N/A" is the honest answer. Same cell, two
  // different meanings, so they must not share a string.
  const sizeLabel = (vol: Volume) =>
      (sizeByName === null && sizesLoading) ? null : formatSize(vol.size);

  const sortedVolumes = useMemo(() => {
      return [...rowsWithSizes].sort((a, b) => {
          let aValue: any = a[sortField];
          let bValue: any = b[sortField];
          
          if (sortField === 'size') {
             aValue = a.size ?? -1;
             bValue = b.size ?? -1;
             return sortDirection === 'asc' ? aValue - bValue : bValue - aValue;
          }

          if (sortField === 'created_at') {
             aValue = new Date(a.created_at || 0).getTime();
             bValue = new Date(b.created_at || 0).getTime();
          } else {
             aValue = String(aValue || '').toLowerCase();
             bValue = String(bValue || '').toLowerCase();
          }

          if (aValue < bValue) return sortDirection === 'asc' ? -1 : 1;
          if (aValue > bValue) return sortDirection === 'asc' ? 1 : -1;
          return 0;
      });
  }, [rowsWithSizes, sortField, sortDirection]);

  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(24);
  const paginatedVolumes = sortedVolumes.slice((page - 1) * pageSize, page * pageSize);

  useEffect(() => { setPage(1); }, [sortField, sortDirection]);

  const SortIcon = ({ field }: { field: SortField }) => {
      if (sortField !== field) return <div className="w-4 h-4 ml-1 opacity-0 group-hover:opacity-50" />;
      return sortDirection === 'asc' ? 
        <ChevronUpIcon className="w-4 h-4 ml-1 text-warning" /> : 
        <ChevronDownIcon className="w-4 h-4 ml-1 text-warning" />;
  };

  const formatSize = (bytes?: number) => {
      if (bytes === undefined || bytes === null) return 'N/A';
      if (bytes === 0) return '0 B';
      const k = 1024;
      const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
      const i = Math.floor(Math.log(bytes) / Math.log(k));
      return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
  };

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <h2 className="text-3xl font-bold tracking-tight text-ink">
          Volumes
        </h2>
        <div className="flex items-center gap-3">
             <HostBadge name={currentHost?.name} />

             <button
                onClick={() => setCreateModalOpen(true)}
                className="inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors shadow-lg shadow-copper/20"
            >
                <PlusIcon className="w-4 h-4" />
                Create Volume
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
                onClick={() => fetchVolumes(true)}
                disabled={refreshing}
                className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-border text-ink-muted hover:bg-elevated dark:hover:bg-surface/5 transition-colors disabled:opacity-60"
            >
                <ArrowPathIcon className={clsx('w-4 h-4', (refreshing || sizesLoading) && 'animate-spin')} />
                Refresh
            </button>
        </div>
      </div>

      {/* Volume Table */}
      <BusyTable busy={refreshing} label="Refreshing volumes">
      <GlassCard className="overflow-hidden p-0">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm text-ink-muted">
                <thead className="bg-black/5 dark:bg-surface/5 text-ink uppercase font-medium">
                    <tr>
                        <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('name')}>
                            <div className="flex items-center">Name <SortIcon field="name" /></div>
                        </th>
                        <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('driver')}>
                             <div className="flex items-center">Driver <SortIcon field="driver" /></div>
                        </th>
                         <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('mountpoint')}>
                             <div className="flex items-center">Mountpoint <SortIcon field="mountpoint" /></div>
                        </th>
                        {showSizes && (
                         <th className="px-6 py-4 cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('size')}>
                             {/* One df call fills this entire column, so the spinner belongs
                                 on the header rather than on all ~24 visible rows. */}
                             <div className="flex items-center gap-1.5">
                                 Size
                                 {sizesLoading && (
                                     <span role="status" aria-label="Scanning host disk usage" title="Scanning host disk usage">
                                         <ArrowPathIcon className="w-3 h-3 animate-spin text-ice" />
                                     </span>
                                 )}
                                 <SortIcon field="size" />
                             </div>
                        </th>
                        )}
                         <th className="px-6 py-4 hidden md:table-cell">
                             <div className="flex items-center">Used By</div>
                        </th>
                         <th className="px-6 py-4 hidden md:table-cell cursor-pointer group hover:bg-black/5 dark:hover:bg-surface/5 transition-colors" onClick={() => handleSort('created_at')}>
                             <div className="flex items-center">Created <SortIcon field="created_at" /></div>
                        </th>
                        <th className="px-6 py-4 text-right">Actions</th>
                    </tr>
                </thead>
                <tbody className="divide-y divide-border dark:divide-white/5">
                    {loading ? (
                        <tr><td colSpan={showSizes ? 7 : 6} className="px-6 py-8 text-center text-ink-muted animate-pulse">Loading volumes...</td></tr>
                    ) : sortedVolumes.length === 0 ? (
                        <tr><td colSpan={showSizes ? 7 : 6} className="px-6 py-8 text-center text-ink-muted">No volumes found.</td></tr>
                    ) : (
                        paginatedVolumes.map((vol) => {
                            const isDeleting = !!deletingVolumeIds[vol.name];
                            return (
                            <tr key={vol.name} className={clsx("hover:bg-black/5 dark:hover:bg-surface/5 transition-colors group relative", isDeleting && "opacity-50 bg-critical/5")}>
                                <td className="px-6 py-4 font-medium text-ink">
                                    <div className="flex items-center space-x-3">
                                        <ArchiveBoxIcon className="w-5 h-5 text-warning/50" />
                                        <span title={vol.name} className="truncate max-w-[200px]">{vol.name}</span>
                                    </div>
                                </td>
                                <td className="px-6 py-4">
                                     <span className="px-2 py-1 rounded-md bg-elevated text-ink border border-border dark:border-white/5 text-xs">
                                        {vol.driver}
                                    </span>
                                </td>
                                <td className="px-6 py-4 font-mono text-xs text-ink-muted">
                                    <div className="flex items-center space-x-2">
                                        <ServerIcon className="w-3 h-3 text-ink-muted" />
                                        <span className="truncate max-w-[250px]" title={vol.mountpoint}>{vol.mountpoint}</span>
                                    </div>
                                </td>
                                {showSizes && (
                                <td className="px-6 py-4 font-mono text-xs text-ink-muted">
                                    {sizeLabel(vol) ?? (
                                        <span className="text-ink-muted/70" title="Scanning host disk usage">—</span>
                                    )}
                                </td>
                                )}
                                <td className="px-6 py-4 hidden md:table-cell text-xs text-ink-muted">
                                    <div className="flex flex-wrap gap-1 max-w-[200px]">
                                        {vol.usage && vol.usage.length > 0 ? vol.usage.slice(0, 3).map(u => (
                                            <span key={u} className="px-1.5 py-0.5 rounded bg-info/10 text-info dark:bg-info/20">
                                                {u}
                                            </span>
                                        )) : <span className="text-ink-muted italic">Unused</span>}
                                        {vol.usage && vol.usage.length > 3 && (
                                            <span className="px-1.5 py-0.5 text-ink-muted">+{vol.usage.length - 3}</span>
                                        )}
                                    </div>
                                </td>
                                <td className="px-6 py-4 hidden md:table-cell text-xs text-ink-muted">
                                    {vol.created_at ? new Date(vol.created_at).toLocaleDateString() : 'N/A'}
                                </td>
                                <td className="px-6 py-4 text-right">
                                    <div className="flex items-center justify-end space-x-2">
                                        <button 
                                            onClick={(e) => { 
                                                e.stopPropagation(); 
                                                handleInspect(vol.name); 
                                            }}
                                            className="p-1.5 text-ink-muted hover:bg-ice/10 dark:hover:bg-ice/10 rounded-lg transition-colors"
                                            title="Inspect"
                                        >
                                            <EyeIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleBrowse(vol.name); }}
                                            title="Browse Files" 
                                            className="p-1.5 text-ink-muted hover:text-info/85 dark:hover:text-info/85 hover:bg-info/10 dark:hover:bg-info/10 rounded-lg transition-colors"
                                        >
                                           <ServerStackIcon className="w-4 h-4" />
                                        </button>
                                        {/* Downloads ride the file_download entitlement; the
                                            download route refuses without it, so no button. */}
                                        {canDownload && (
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleDownloadVolume(vol.name); }}
                                            title="Download Volume" 
                                            className="p-1.5 text-ink-muted hover:text-healthy/85 dark:hover:text-healthy/85 hover:bg-healthy/10 dark:hover:bg-healthy/10 rounded-lg transition-colors"
                                        >
                                           <ArrowPathIcon className="w-4 h-4" />
                                        </button>
                                        )}
                                        <button 
                                            onClick={(e) => { e.stopPropagation(); handleRemoveVolume(vol.name); }}
                                            className="p-1.5 text-ink-muted hover:text-critical/85 dark:hover:text-critical/85 hover:bg-critical/10 dark:hover:bg-critical/10 rounded-lg transition-colors"
                                            title="Remove"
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
        totalItems={sortedVolumes.length}
        pageSize={pageSize}
        onPageChange={setPage}
        onPageSizeChange={(s) => { setPageSize(s); setPage(1); }}
      />

      <InspectModal
        isOpen={inspectModalOpen}
        onClose={() => setInspectModalOpen(false)}
        title="Volume Details" 
        data={inspectData} 
      />

      {/* Create Modal */}
      <Transition.Root show={createModalOpen} as={Fragment}>
        <Dialog as="div" className="relative z-50" onClose={setCreateModalOpen}>
            <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
            <div className="fixed inset-0 overflow-y-auto">
                <div className="flex min-h-full items-center justify-center p-4">
                    <Dialog.Panel className="w-full max-w-md transform overflow-hidden rounded-2xl bg-surface border border-border p-6 text-left align-middle shadow-2xl transition-all">
                        <Dialog.Title as="h3" className="text-lg font-semibold leading-6 text-ink mb-4">
                            Create Volume
                        </Dialog.Title>
                        <form onSubmit={handleCreateVolume} className="space-y-4">
                            <div>
                                <label className="block text-sm font-medium text-ink mb-1">Name</label>
                                <input
                                    type="text"
                                    required
                                    value={newVolumeName}
                                    onChange={(e) => setNewVolumeName(e.target.value)}
                                    className="w-full bg-elevated/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice"
                                    placeholder="my-volume"
                                />
                            </div>
                            <div>
                                <label className="block text-sm font-medium text-ink mb-1">Driver</label>
                                <input
                                    type="text"
                                    readOnly
                                    value="local"
                                    className="w-full bg-elevated/20 border border-border dark:border-white/5 rounded-lg px-4 py-2 text-ink-muted cursor-not-allowed"
                                />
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
                onConfirm={executeRemoveVolume}
                title="Remove Volume"
                message="Are you sure you want to remove this volume? This action is irreversible."
                confirmText="Remove"
                isDestructive={true}
            />
            <ConfirmModal
                isOpen={confirmPrune}
                onClose={() => setConfirmPrune(false)}
                onConfirm={handlePruneVolumes}
                title="Prune Volumes"
                message="Remove all unused volumes? All data in unused volumes will be lost."
                confirmText="Prune"
                isDestructive={true}
            />

      {/* Browse Modal */}
      <Transition.Root show={browseModalOpen} as={Fragment}>
        <Dialog as="div" className="relative z-50" onClose={setBrowseModalOpen}>
            <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
            <div className="fixed inset-0 overflow-hidden flex justify-center items-center p-4">
                 <Dialog.Panel className="w-full max-w-5xl h-[80vh] transform overflow-hidden rounded-2xl bg-surface border border-border text-left align-middle shadow-2xl transition-all flex flex-col">
                      <div className="flex justify-between items-center p-4 border-b border-border dark:border-white/5 bg-elevated/50">
                          <Dialog.Title as="h3" className="text-lg font-semibold leading-6 text-ink flex items-center space-x-2">
                              <ServerStackIcon className="w-5 h-5 text-warning" />
                              <span>Browsing: {browseVolName}</span>
                          </Dialog.Title>
                          <button onClick={() => setBrowseModalOpen(false)} className="text-ink-muted p-1 rounded-lg hover:bg-elevated dark:hover:bg-surface/5 transition-colors">
                              <span className="sr-only">Close</span>
                              <svg className="h-6 w-6" fill="none" viewBox="0 0 24 24" strokeWidth="1.5" stroke="currentColor">
                                <path strokeLinecap="round" strokeLinejoin="round" d="M6 18L18 6M6 6l12 12" />
                              </svg>
                          </button>
                      </div>
                      <div className="flex-1 overflow-hidden bg-surface">
                          {browseContainerId && <FileBrowser containerId={browseContainerId} />}
                      </div>
                 </Dialog.Panel>
            </div>
        </Dialog>
      </Transition.Root>
    </div>
  );
};
