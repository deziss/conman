import { isConmanSystemImage } from '../utils/systemProtection';
import { useState, useEffect } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { 
  ArrowDownTrayIcon, 
  TrashIcon, 
  EyeIcon, 
  ArrowPathIcon,
  CheckCircleIcon,
  ArrowUpCircleIcon,
  ExclamationCircleIcon,
  MagnifyingGlassIcon,
  ShieldCheckIcon,
  TableCellsIcon,
  Squares2X2Icon,
  EllipsisVerticalIcon
} from '@heroicons/react/24/outline';
import { Menu, Transition } from '@headlessui/react';
import { Fragment } from 'react';
import api from '../services/api';
import { toast } from 'react-hot-toast';
import { useHostCapability } from '../lib/containerActions';
import { InspectModal } from '../components/InspectModal';
import { useSidebar } from '../layouts/DashboardLayout';
import { useHost } from '../contexts/HostContext';
import { useCache } from '../contexts/CacheContext';
import { useTask } from '../contexts/TaskContext';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { LoadingState } from '../components/ui/LoadingState';
import { SituationalBanner } from '../components/ui/SituationalBanner';
import { Link } from 'react-router-dom';
import clsx from 'clsx';
import { Pagination } from '../components/ui/Pagination';
import HostBadge from '../components/ui/HostBadge';
import { inlineTargetIce } from '../lib/ui';

interface Image {
  id: string;
  repo_tags: string[];
  size: number;
  created: number;
  status: 'used' | 'unused';
  update_available: boolean;
}

interface UpdateCheckStatus {
  checking: boolean;
  available?: boolean;
  availableTag?: string;
  error?: string;
  checkedAt?: Date;
}

type ImageSortField = 'size' | 'status' | 'created' | 'update_status';
interface ImageColumnSort { field: ImageSortField; direction: 'asc' | 'desc'; }

// Ranks update-check state for sorting: update available > checked, up to date > error > not checked yet.
const updateStatusRank = (s: UpdateCheckStatus | undefined): number => {
  if (!s) return 0;
  if (s.available === true) return 3;
  if (s.available === false) return 2;
  if (s.error) return 1;
  return 0;
};

export const Images = () => {
  const [images, setImages] = useState<Image[]>([]);
  const [loading, setLoading] = useState(true);
  const [pulling, setPulling] = useState(false);
  const [pullImageName, setPullImageName] = useState('');
  const [statusFilter, setStatusFilter] = useState<'all' | 'used' | 'unused'>('all');
  const [columnSort, setColumnSort] = useState<ImageColumnSort | null>(null);

  const toggleColumnSort = (field: ImageSortField) => {
    setColumnSort(prev => {
      if (prev?.field === field) {
        return prev.direction === 'asc' ? { field, direction: 'desc' } : null; // asc -> desc -> off
      }
      return { field, direction: 'asc' };
    });
  };

  const sortIndicator = (field: ImageSortField) => {
    if (columnSort?.field !== field) return null;
    return columnSort.direction === 'asc' ? ' ▲' : ' ▼';
  };
  const [sortOrder, setSortOrder] = useState<'created' | 'name' | 'size' | 'status'>('created');
  const [viewMode, setViewMode] = useState<'table' | 'grid'>(() => {
    return (localStorage.getItem('conman_images_view') as 'table' | 'grid') || 'table';
  });
  const [inspectData, setInspectData] = useState<any>(null);
  const [inspectModalOpen, setInspectModalOpen] = useState(false);
  const [updateStatuses, setUpdateStatuses] = useState<Record<string, UpdateCheckStatus>>({});
  const [checkingAll, setCheckingAll] = useState(false);
  const { isCollapsed } = useSidebar();
  const { currentHost } = useHost();
  const pullCap = useHostCapability(currentHost?.id, 'image.pull');
  const pruneCap = useHostCapability(currentHost?.id, 'image.prune');
  const removeCap = useHostCapability(currentHost?.id, 'image.remove');
  const updateCheckCap = useHostCapability(currentHost?.id, 'image.update_check');
  const { startTask } = useTask();
  const { invalidateHost } = useCache();

  const handleViewModeChange = (mode: 'table' | 'grid') => {
    setViewMode(mode);
    localStorage.setItem('conman_images_view', mode);
  };

  const fetchImages = async () => {
    try {
      if (!currentHost) return;
      const { data } = await api.get('/agents/' + currentHost.id + '/images');
      setImages(data || []);
    } catch (error) {
      console.error("Failed to fetch images", error);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    fetchImages();
  }, [currentHost]);

  const checkImageUpdate = async (imageId: string) => {
    if (!currentHost) return;
    
    setUpdateStatuses(prev => ({
      ...prev,
      [imageId]: { checking: true }
    }));

    try {
      const { data } = await api.get(`/agents/${currentHost.id}/images/check-update?id=${encodeURIComponent(imageId)}`);
      setUpdateStatuses(prev => ({
        ...prev,
        [imageId]: {
          checking: false,
          available: !!data?.update_available,
          availableTag: data?.available_tag,
          error: data?.error,
          checkedAt: new Date()
        }
      }));
      if (data?.update_available) {
        toast.success(`New version available for ${data?.current_tag || 'image'}`);
      }
    } catch (error: any) {
      setUpdateStatuses(prev => ({
        ...prev,
        [imageId]: {
          checking: false,
          error: error.response?.data?.error || 'Failed to check update',
          checkedAt: new Date()
        }
      }));
    }
  };

  const checkAllUpdates = async () => {
    if (!currentHost || checkingAll) return;
    setCheckingAll(true);
    
    const task = startTask({
      type: 'generic',
      title: 'Checking Image Updates',
      resource: `${images.length} images`,
      initialLog: `Checking remote container registries for ${images.length} images...`
    });

    let updatedCount = 0;
    try {
      for (let i = 0; i < images.length; i++) {
        const img = images[i];
        const tag = img.repo_tags?.[0] || img.id.substring(0, 12);
        task.appendLog(`Querying registry digest for ${tag}...`);

        try {
          const { data } = await api.get(`/agents/${currentHost.id}/images/check-update?id=${encodeURIComponent(img.id)}`);
          if (data?.update_available) {
            updatedCount++;
            task.appendLog(`Update found for ${tag}!`, 'success');
          }
          setUpdateStatuses(prev => ({
            ...prev,
            [img.id]: {
              checking: false,
              available: !!data?.update_available,
              availableTag: data?.available_tag,
              error: data?.error,
              checkedAt: new Date()
            }
          }));
        } catch (e) {
          // Continue with next image
        }
        task.setProgress(Math.round(((i + 1) / images.length) * 100));
      }

      task.complete(`Check complete: ${updatedCount} update(s) found`);
      if (updatedCount > 0) {
        toast.success(`Found ${updatedCount} image update${updatedCount > 1 ? 's' : ''}!`);
      } else {
        toast.success('All images are up to date');
      }
    } catch (err: any) {
      task.fail(err.message || 'Failed to check image updates');
      toast.error('Failed to complete update check');
    } finally {
      setCheckingAll(false);
    }
  };

  const handleUpdateImage = async (img: Image) => {
    if (!currentHost) return;
    const tag = img.repo_tags && img.repo_tags.length > 0 ? img.repo_tags[0] : null;
    if (!tag) {
      toast.error('Cannot update image without repository tag');
      return;
    }

    const task = startTask({
      type: 'pull',
      title: 'Updating Image',
      resource: tag,
      initialLog: `Pulling latest version of ${tag}...`
    });

    try {
      task.setProgress(30);
      await api.post(`/agents/${currentHost.id}/images/pull`, { image: tag });
      invalidateHost(currentHost.id);
      task.appendLog(`Successfully pulled and updated ${tag}.`);
      task.complete(`Updated ${tag}`);
      toast.success(`Successfully updated ${tag}`);
      setUpdateStatuses(prev => ({
        ...prev,
        [img.id]: { checking: false, available: false, checkedAt: new Date() }
      }));
      fetchImages();
    } catch (err: any) {
      const errMsg = err.response?.data?.error || err.message || 'Failed to pull image';
      task.fail(errMsg);
      toast.error(`Failed to pull ${tag}: ${errMsg}`);
    }
  };

  const handlePullImage = async (e: React.FormEvent) => {
    e.preventDefault();
    const targetImage = pullImageName.trim();
    if (!targetImage) return;
    if (!pullCap.supported) {
      toast.error(pullCap.reason ?? 'Pulling images is not supported by this host');
      return;
    }

    setPulling(true);
    const task = startTask({
      type: 'pull',
      title: 'Pulling Docker Image',
      resource: targetImage,
      initialLog: `Initiating pull for ${targetImage} on host ${currentHost?.name || 'local'}...`
    });

    try {
        if (!currentHost) throw new Error('No agent host selected');
        task.appendLog('Contacting Docker daemon and verifying remote repository manifest...');
        task.setProgress(25);
        
        await api.post(`/agents/${currentHost.id}/images/pull`, { image: targetImage });
        invalidateHost(currentHost.id);

        task.appendLog('Unpacking layer tarballs and verifying SHA256 checksums...');
        task.setProgress(90);
        task.complete(`Successfully pulled image ${targetImage}`);
        toast.success(`Successfully pulled ${targetImage}`);
        setPullImageName('');
        fetchImages();
    } catch (error: any) {
        const msg = error.response?.data?.error || error.message || 'Failed to pull image';
        task.fail(msg);
        toast.error(`Failed to pull ${targetImage}: ${msg}`);
    } finally {
        setPulling(false);
    }
  };

  const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean; id: string }>({ isOpen: false, id: '' });
  const [confirmPrune, setConfirmPrune] = useState(false);
  const [deletingImageIds, setDeletingImageIds] = useState<Record<string, boolean>>({});
  const [isPruning, setIsPruning] = useState(false);

  const handleRemoveImage = (id: string) => {
      if (!removeCap.supported) {
          toast.error(removeCap.reason ?? 'Image removal is not supported by this host');
          return;
      }
      const targetImg = images.find(img => img.id === id);
      if (targetImg && isConmanSystemImage(targetImg.repo_tags, targetImg.id)) {
          toast.error('Cannot remove Conman core system image from within the panel.');
          return;
      }
      if (targetImg && targetImg.status === 'used') {
          toast.error('Cannot remove image: It is currently in use by one or more active containers. Stop and remove the containers first.');
          return;
      }
      setConfirmDelete({ isOpen: true, id });
  };

  const handlePruneImages = async () => {
      if (!currentHost) return;
      if (!pruneCap.supported) {
          toast.error(pruneCap.reason ?? 'Pruning is not supported by this host');
          return;
      }
      setIsPruning(true);
      const task = startTask({
          type: 'prune',
          title: 'Pruning Unused Images',
          resource: 'All unused & unreferenced images',
          initialLog: `Requesting Docker daemon to prune all images not currently in use by containers...`
      });

      try {
          task.setProgress(30);
          const { data } = await api.post(`/agents/${currentHost.id}/images/prune?all=true`);
          const count = data?.images_deleted?.length || 0;
          const space = data?.space_reclaimed || 0;
          const mbReclaimed = (space / 1024 / 1024).toFixed(1);
          task.appendLog(`Docker engine deleted ${count} unused image(s). Space reclaimed: ${mbReclaimed} MB`);
          task.complete(`Pruned ${count} unused image(s) (${mbReclaimed} MB reclaimed)`);
          toast.success(`Pruned ${count} unused image(s), reclaimed ${mbReclaimed} MB`);
          invalidateHost(currentHost.id);
          fetchImages();
      } catch (err: any) { 
          const msg = err.response?.data?.error || err.message || 'Failed to prune images';
          task.fail(msg);
          toast.error(`Failed to prune images: ${msg}`); 
      } finally {
          setIsPruning(false);
      }
  };

  const executeRemoveImage = async () => {
      const id = confirmDelete.id;
      if (!currentHost || !id) return;
      
      setDeletingImageIds(prev => ({ ...prev, [id]: true }));
      setConfirmDelete({ isOpen: false, id: '' });

      const targetImg = images.find(img => img.id === id);
      const displayName = targetImg?.repo_tags?.[0] || id.substring(0, 12);
      const task = startTask({
          type: 'remove',
          title: 'Removing Docker Image',
          resource: displayName,
          initialLog: `Requesting Docker daemon to untag and delete image ${displayName}...`
      });

      try {
          task.setProgress(40);
          await api.delete(`/agents/${currentHost.id}/images/${encodeURIComponent(id)}`);
          task.appendLog(`Image ${displayName} successfully removed from host storage.`);
          task.complete(`Removed ${displayName}`);
          toast.success(`Removed ${displayName}`);
          setImages(prev => prev.filter(img => img.id !== id));
      } catch (error: any) {
          const rawErr = error.response?.data?.error || error.response?.data?.message || (typeof error.response?.data === 'string' ? error.response?.data : null) || error.message || 'Failed to remove image';
          const errMsg = typeof rawErr === 'string' ? rawErr : JSON.stringify(rawErr);
          task.fail(errMsg);
          toast.error(`Cannot remove ${displayName}: ${errMsg}`);
      } finally {
          setDeletingImageIds(prev => {
              const next = { ...prev };
              delete next[id];
              return next;
          });
          invalidateHost(currentHost.id);
          fetchImages();
      }
  };

  const handleInspect = async (id: string) => {
    try {
        if (!currentHost) return;
        const endpoint = `/agents/${currentHost.id}/images/${encodeURIComponent(id)}`;
        const { data } = await api.get(endpoint);
        setInspectData(data);
        setInspectModalOpen(true);
    } catch (error) {
        toast.error("Failed to inspect image");
    }
  };

  const formatSize = (bytes: number) => {
    if (!bytes) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
  };

  const formatTime = (timestamp: number) => {
      if (!timestamp) return 'Unknown';
      const ms = timestamp > 1e11 ? timestamp : timestamp * 1000;
      const date = new Date(ms);
      const now = new Date();
      const diffDays = Math.floor((now.getTime() - date.getTime()) / (1000 * 3600 * 24));
      
      if (diffDays <= 0) return 'Today';
      if (diffDays === 1) return 'Yesterday';
      if (diffDays < 7) return `${diffDays} days ago`;
      if (diffDays < 30) return `${Math.floor(diffDays / 7)} weeks ago`;
      return `${Math.floor(diffDays / 30)} months ago`;
  };

  const getUpdateStatusBadge = (imageId: string) => {
    const status = updateStatuses[imageId];
    if (!status) return null;

    if (status.checking) {
      return (
        <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] bg-info/10 text-info border border-info/20 animate-pulse">
          <ArrowPathIcon className="w-2.5 h-2.5 mr-1 animate-spin" />
          Checking...
        </span>
      );
    }
    
    if (status.error) {
      return (
        <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] bg-critical/10 text-critical border border-critical/20" title={status.error}>
          <ExclamationCircleIcon className="w-2.5 h-2.5 mr-1" />
          Error
        </span>
      );
    }
    
    if (status.available === true) {
      return (
        <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] bg-healthy/20 text-healthy border border-healthy/30 animate-pulse" title="A newer version is available">
          <ArrowUpCircleIcon className="w-2.5 h-2.5 mr-1" />
          {status.availableTag ? status.availableTag : 'Update Available'}
        </span>
      );
    }
    
    if (status.available === false) {
      return (
        <span className="inline-flex items-center px-1.5 py-0.5 rounded text-[10px] bg-elevated/20 text-ink-muted border border-border/30">
          <CheckCircleIcon className="w-2.5 h-2.5 mr-1" />
          Up to date
        </span>
      );
    }
    
    return null;
  };

  const filteredImages = statusFilter === 'all'
      ? images
      : images.filter(img => img.status === statusFilter);

  const sortedImages = columnSort
    ? [...filteredImages].sort((a, b) => {
        const dir = columnSort.direction === 'asc' ? 1 : -1;
        let av = 0, bv = 0;
        switch (columnSort.field) {
          case 'size':
            av = a.size; bv = b.size;
            break;
          case 'created':
            av = a.created; bv = b.created;
            break;
          case 'status':
            av = a.status === 'used' ? 1 : 0;
            bv = b.status === 'used' ? 1 : 0;
            break;
          case 'update_status':
            av = updateStatusRank(updateStatuses[a.id]);
            bv = updateStatusRank(updateStatuses[b.id]);
            break;
        }
        return (av - bv) * dir;
      })
    : [...filteredImages].sort((a, b) => {
      if (sortOrder === 'name') {
          const nameA = a.repo_tags && a.repo_tags.length > 0 ? a.repo_tags[0] : a.id;
          const nameB = b.repo_tags && b.repo_tags.length > 0 ? b.repo_tags[0] : b.id;
          return nameA.localeCompare(nameB);
      }
      if (sortOrder === 'size') return b.size - a.size;
      if (sortOrder === 'created') return b.created - a.created;
      if (sortOrder === 'status') {
          if (a.status === 'used' && b.status !== 'used') return -1;
          if (a.status !== 'used' && b.status === 'used') return 1;
          return 0;
      }
      return 0;
  });

  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(24);
  const paginatedImages = sortedImages.slice((page - 1) * pageSize, page * pageSize);

  useEffect(() => { setPage(1); }, [sortOrder, statusFilter, columnSort]);

  return (
    <div className="space-y-6 w-full pb-12">
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <h1 className="page-title text-ink flex items-center gap-3">
            <span>Images</span>
            <span className="sr-only">{images.length} total</span>
            <span
              aria-hidden="true"
              className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-info/10 text-info border border-info/30 dark:border-info/20"
            >
              {images.length}
            </span>
          </h1>
          <p className="text-sm text-ink-muted mt-1">Image inventory and update management</p>
        </div>

        <div className="flex flex-wrap items-center gap-3">
          <HostBadge name={currentHost?.name} />

          {/* View Mode Toggle */}
          <div className="flex items-center h-8 bg-elevated p-1 rounded-lg border border-border">
            <button
              onClick={() => handleViewModeChange('table')}
              className={clsx(
                "h-6 px-2 rounded-md text-xs font-medium transition-all flex items-center gap-1.5",
                viewMode === 'table'
                  ? "bg-surface text-ink shadow-sm"
                  : "text-ink-muted hover:text-ink"
              )}
              title="List / Table View"
            >
              <TableCellsIcon className="w-4 h-4" />
              <span className="hidden sm:inline">List</span>
            </button>
            <button
              onClick={() => handleViewModeChange('grid')}
              className={clsx(
                "h-6 px-2 rounded-md text-xs font-medium transition-all flex items-center gap-1.5",
                viewMode === 'grid'
                  ? "bg-surface text-ink shadow-sm"
                  : "text-ink-muted hover:text-ink"
              )}
              title="Cards / Grid View"
            >
              <Squares2X2Icon className="w-4 h-4" />
              <span className="hidden sm:inline">Grid</span>
            </button>
          </div>

          <button
            onClick={checkAllUpdates}
            disabled={checkingAll || !updateCheckCap.supported}
            className="inline-flex h-8 items-center gap-1.5 px-3.5 rounded-lg text-xs font-medium bg-elevated hover:bg-border text-ink border border-border transition-colors disabled:opacity-50"
            title="Check all images for newer tags"
          >
            <ArrowPathIcon className={clsx("w-3.5 h-3.5", checkingAll && "animate-spin text-info")} />
            <span>Check Updates</span>
          </button>

          <button
            onClick={() => setConfirmPrune(true)}
            disabled={isPruning || !pruneCap.supported}
            className="inline-flex h-8 items-center gap-1.5 px-3.5 rounded-lg text-xs font-medium bg-critical/10 hover:bg-critical/20 text-critical border border-critical/30 dark:border-critical/20 transition-colors disabled:opacity-50"
          >
            <TrashIcon className="w-3.5 h-3.5" />
            <span>Prune Unused</span>
          </button>
        </div>
      </div>

       {/* Pull Image Card */}
       <GlassCard className="p-4">
            <h3 className="text-sm font-semibold text-ink mb-2 flex items-center gap-2">
                <ArrowDownTrayIcon className="w-4 h-4 text-info" />
                <span>Pull New Image</span>
            </h3>
            <form onSubmit={handlePullImage} className="flex gap-2">
                <input
                    type="text"
                    value={pullImageName}
                    onChange={(e) => setPullImageName(e.target.value)}
                    placeholder="e.g. nginx:alpine, redis:latest, postgres:16"
                    className="flex-1 min-w-0 bg-surface/50 border border-border text-ink placeholder:text-ink-muted/60 rounded-lg px-3 py-1.5 text-xs focus:ring-2 focus:ring-ice/50 outline-none transition-all"
                />
                <button
                    type="submit"
                    disabled={pulling || !pullImageName || !pullCap.supported}
                    className="bg-copper hover:bg-copper-strong disabled:opacity-50 disabled:cursor-not-allowed text-on-accent px-4 py-1.5 rounded-lg text-xs font-medium transition-all shadow-md shadow-copper/20 whitespace-nowrap flex items-center gap-1.5"
                >
                    <ArrowDownTrayIcon className="w-3.5 h-3.5" />
                    <span>{pulling ? 'Pulling...' : 'Pull Image'}</span>
                </button>
            </form>
        </GlassCard>

        {/* Toolbar */}
      <GlassCard className="p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <span className="text-xs font-semibold text-ink">
          Showing {filteredImages.length} of {images.length} images
        </span>
        
        <div className="flex items-center gap-2">
          <select
            value={statusFilter}
            onChange={(e) => setStatusFilter(e.target.value as any)}
            className="bg-surface/50 border border-border text-ink text-xs rounded-lg px-2.5 py-1.5 focus:outline-none focus:ring-2 focus:ring-ice/50"
          >
            <option value="all">All Statuses ({images.length})</option>
            <option value="used">Used ({images.filter(i => i.status === 'used').length})</option>
            <option value="unused">Unused ({images.filter(i => i.status === 'unused').length})</option>
          </select>
          <select
            value={sortOrder}
            onChange={(e) => setSortOrder(e.target.value as any)}
            className="bg-surface/50 border border-border text-ink text-xs rounded-lg px-2.5 py-1.5 focus:outline-none focus:ring-2 focus:ring-ice/50"
          >
            <option value="created">Sort by Created</option>
            <option value="name">Sort by Name</option>
            <option value="size">Sort by Size</option>
            <option value="status">Sort by Status</option>
          </select>
        </div>
      </GlassCard>

      {/* Loading Skeleton */}
      {loading && (
        <LoadingState type="images" viewMode={viewMode} count={viewMode === 'grid' ? 8 : 6} />
      )}

      {/* --- TABLE / LIST VIEW --- */}
      {!loading && viewMode === 'table' && (
        <GlassCard className="p-0 overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs text-ink">
              {/* Opaque, not /90 + blur: the header is sticky, so rows scroll under
              it and a translucent background let the row text bleed through the
              column labels. */}
              <thead className="bg-elevated text-ink border-b border-border uppercase font-semibold tracking-wider text-[11px] sticky top-0 z-10">
                <tr>
                  <th className="px-4 py-3 min-w-[220px] sticky left-0 z-20 bg-elevated shadow-[2px_0_4px_-2px_rgba(0,0,0,0.15)]">Repository & Tag</th>
                  <th className="px-4 py-3 min-w-[130px]">Image ID</th>
                  <th className="px-4 py-3 cursor-pointer select-none hover:bg-ice/10 transition-colors" onClick={() => toggleColumnSort('size')}>Size{sortIndicator('size')}</th>
                  <th className="px-4 py-3 cursor-pointer select-none hover:bg-ice/10 transition-colors" onClick={() => toggleColumnSort('status')}>Status{sortIndicator('status')}</th>
                  <th className="px-4 py-3 cursor-pointer select-none hover:bg-ice/10 transition-colors" onClick={() => toggleColumnSort('created')}>Created{sortIndicator('created')}</th>
                  <th className="px-4 py-3 min-w-[140px] cursor-pointer select-none hover:bg-ice/10 transition-colors" onClick={() => toggleColumnSort('update_status')}>Update Status{sortIndicator('update_status')}</th>
                  <th className="px-4 py-3 text-right sticky right-0 z-20 bg-elevated shadow-[-2px_0_4px_-2px_rgba(0,0,0,0.15)]">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border dark:divide-white/5 font-sans">
                {paginatedImages.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="px-6 py-12 text-center text-ink-muted">
                      No images matching filters found.
                    </td>
                  </tr>
                ) : (
                  paginatedImages.map((img) => {
                    const isDeleting = !!deletingImageIds[img.id];
                    const isSystem = isConmanSystemImage(img.repo_tags, img.id);
                    const repo = img.repo_tags && img.repo_tags.length > 0 ? img.repo_tags[0].split(':')[0] : '<none>';
                    const tag = img.repo_tags && img.repo_tags.length > 0 ? img.repo_tags[0].split(':')[1] || 'latest' : '<none>';

                    return (
                      <tr
                        key={img.id}
                        className={clsx(
                          "transition-colors hover:bg-row-hover group",
                          isDeleting && "opacity-50 bg-critical/5",
                          isSystem && "bg-ice/[0.02]"
                        )}
                      >
                        {/* Repository & Tag */}
                        {/* Opaque hover colour: a translucent one lets the columns
                            scrolling beneath the pinned cell show through. */}
                        <td className="px-4 py-3 align-middle sticky left-0 z-10 bg-surface group-hover:bg-row-hover shadow-[2px_0_4px_-2px_rgba(0,0,0,0.1)]">
                          <div className="flex items-center gap-2 flex-wrap min-w-0">
                            <Link
                              to={`/images/${encodeURIComponent(img.id)}`}
                              className="font-semibold text-ink hover:text-info/85 dark:hover:text-info/85 transition-colors truncate max-w-[200px]"
                              title={img.repo_tags?.[0]}
                            >
                              {repo}
                            </Link>
                            <span className="text-[10px] font-mono text-ink-muted bg-elevated px-1.5 py-0.5 rounded border border-border">
                              {tag}
                            </span>
                            {isSystem && (
                              <span className="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded text-[10px] font-semibold bg-ice/10 text-ice border border-ice/30 dark:border-ice/20" title="Protected System Image">
                                <ShieldCheckIcon className="w-3 h-3 text-ice" />
                                System
                              </span>
                            )}
                          </div>
                        </td>

                        {/* Image ID */}
                        <td className="px-4 py-3 align-middle font-mono text-xs text-ink-muted whitespace-nowrap">
                          {img.id.substring(7, 19)}
                        </td>

                        {/* Size */}
                        <td className="px-4 py-3 align-middle font-mono text-xs text-ink whitespace-nowrap">
                          {formatSize(img.size)}
                        </td>

                        {/* Status */}
                        <td className="px-4 py-3 align-middle whitespace-nowrap">
                          <span className={clsx(
                            "inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium border",
                            img.status === 'used'
                              ? "bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20"
                              : "bg-elevated text-ink-muted border-border"
                          )}>
                            <span className={clsx("w-1.5 h-1.5 rounded-full", img.status === 'used' ? "bg-healthy" : "bg-elevated")} />
                            <span>{img.status === 'used' ? 'In Use' : 'Unused'}</span>
                          </span>
                        </td>

                        {/* Created */}
                        <td className="px-4 py-3 align-middle whitespace-nowrap text-ink-muted text-[11px]">
                          {formatTime(img.created)}
                        </td>

                        {/* Update Status */}
                        <td className="px-4 py-3 align-middle whitespace-nowrap">
                          {getUpdateStatusBadge(img.id) || (
                            <button
                              onClick={() => checkImageUpdate(img.id)}
                              className="text-[10px] text-ice hover:underline"
                            >
                              Check
                            </button>
                          )}
                        </td>

                        {/* Actions */}
                        <td className="px-4 py-3 align-middle text-right whitespace-nowrap sticky right-0 z-10 bg-surface group-hover:bg-row-hover shadow-[-2px_0_4px_-2px_rgba(0,0,0,0.1)]">
                          <div className="flex items-center justify-end space-x-1 opacity-90 group-hover:opacity-100">
                            {/* Check Update */}
                            <button
                              onClick={() => checkImageUpdate(img.id)}
                              disabled={isDeleting || updateStatuses[img.id]?.checking}
                              className={clsx("p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-info/85 transition-colors", (isDeleting || updateStatuses[img.id]?.checking) && "opacity-40 cursor-not-allowed")}
                              title="Check for Updates"
                            >
                              <MagnifyingGlassIcon className={clsx("w-3.5 h-3.5", updateStatuses[img.id]?.checking && "animate-pulse")} />
                            </button>

                            {/* Pull Latest */}
                            <button
                              onClick={() => handleUpdateImage(img)}
                              disabled={isDeleting}
                              className={clsx("p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-healthy/85 transition-colors", isDeleting && "opacity-40 cursor-not-allowed")}
                              title="Pull Latest Version"
                            >
                              <ArrowUpCircleIcon className="w-3.5 h-3.5" />
                            </button>

                            {/* Security Scan & Details */}
                            <Link
                              to={`/images/${encodeURIComponent(img.id)}`}
                              className="p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted transition-colors inline-flex items-center"
                              title="Security Scan & Details"
                            >
                              <ShieldCheckIcon className="w-3.5 h-3.5" />
                            </Link>

                            {/* Inspect */}
                            <button
                              onClick={() => handleInspect(img.id)}
                              disabled={isDeleting}
                              className={clsx("p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted transition-colors", isDeleting && "opacity-40 cursor-not-allowed")}
                              title="Inspect JSON"
                            >
                              <EyeIcon className="w-3.5 h-3.5" />
                            </button>

                            {/* Remove */}
                            <button
                              onClick={() => handleRemoveImage(img.id)}
                              disabled={isDeleting || isSystem || !removeCap.supported}
                              className={clsx(
                                "p-1.5 rounded-lg transition-colors",
                                isSystem
                                  ? "opacity-20 cursor-not-allowed text-ink-muted"
                                  : isDeleting
                                    ? "opacity-40 cursor-not-allowed text-ink-muted"
                                    : "hover:bg-critical/10 text-ink-muted hover:text-critical/85"
                              )}
                              title={isSystem ? "Protected: Conman core system image cannot be removed from itself" : "Remove Image"}
                            >
                              <TrashIcon className="w-3.5 h-3.5" />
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
      )}

      {/* --- GRID / CARDS VIEW --- */}
      {!loading && viewMode === 'grid' && (
        <div className="space-y-4">
            <div className={`grid gap-6 items-stretch ${
                isCollapsed 
                  ? 'grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-5 2xl:grid-cols-6' 
                  : 'grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 xl:grid-cols-4 2xl:grid-cols-5'
              }`}>
                {paginatedImages.map((img) => {
                    const isDeleting = !!deletingImageIds[img.id];
                    const isSystem = isConmanSystemImage(img.repo_tags, img.id);

                    return (
                    <GlassCard 
                        key={img.id} 
                        className={clsx(
                            "p-4 relative transition-all duration-300 group border border-border h-full flex flex-col justify-between hover:z-20 focus-within:z-30",
                            isDeleting ? "ring-2 ring-critical/50 pointer-events-none" : "hover:ring-1 hover:ring-info/30",
                            isSystem && "bg-ice/[0.02]"
                        )}
                    >
                         {/* Deleting animation overlay */}
                         {isDeleting && (
                             <div className="absolute inset-0 bg-canvas/85 backdrop-blur-[2px] z-30 flex flex-col items-center justify-center gap-2 p-3 text-center animate-fadeIn rounded-ui">
                                 <div className="relative flex items-center justify-center">
                                     <div className="w-9 h-9 border-2 border-critical/30 border-t-critical rounded-full animate-spin" />
                                     <TrashIcon className="w-4 h-4 text-critical absolute animate-pulse" />
                                 </div>
                                 <div>
                                     <span className="text-xs font-semibold text-critical block tracking-wide">Removing Image</span>
                                     <span className="text-[10px] text-ink-muted font-mono block mt-0.5 animate-pulse">Untagging layers...</span>
                                 </div>
                             </div>
                         )}

                         {/* "In use" dot — top-left corner */}
                         {img.status === 'used' && !isDeleting && (
                             <span className="absolute top-2 left-2 flex h-2.5 w-2.5" title="Used by container">
                                 <span className="animate-ping absolute inline-flex h-full w-full rounded-full bg-healthy opacity-75"></span>
                                 <span className="relative inline-flex rounded-full h-2.5 w-2.5 bg-healthy"></span>
                             </span>
                         )}

                         {/* Header: name + actions */}
                         <div className="flex justify-between items-start gap-2 mb-2">
                            <div className="min-w-0">
                                <div className="flex items-center gap-1.5 flex-wrap">
                                    <h4 className="font-semibold text-sm text-ink truncate" title={img.repo_tags && img.repo_tags[0]}>
                                        <Link to={`/images/${encodeURIComponent(img.id)}`} className={inlineTargetIce}>
                                            {img.repo_tags && img.repo_tags.length > 0 ? img.repo_tags[0].split(':')[0] : '<none>'}
                                        </Link>
                                    </h4>
                                    {isSystem && (
                                        <span className="text-[10px] font-semibold text-ice bg-ice/10 px-1.5 py-px rounded border border-ice/30 dark:border-ice/20 flex items-center gap-0.5 shrink-0" title="Protected: Conman System Image">
                                            <ShieldCheckIcon className="w-3 h-3 text-ice" />
                                            System
                                        </span>
                                    )}
                                </div>
                                <div className="flex flex-wrap items-center gap-1 mt-1">
                                    <span className="text-[10px] font-mono text-ink-muted bg-elevated px-1 py-px rounded border border-border">
                                        {img.repo_tags && img.repo_tags.length > 0 ? img.repo_tags[0].split(':')[1] || 'latest' : '<none>'}
                                    </span>
                                    {getUpdateStatusBadge(img.id)}
                                </div>
                            </div>
                            <div className="flex items-center space-x-1 flex-shrink-0">
                                <button 
                                    onClick={(e) => { e.stopPropagation(); handleUpdateImage(img); }} 
                                    disabled={isDeleting}
                                    className={clsx("p-1 text-ink-muted hover:text-healthy/85 hover:bg-healthy/10 dark:hover:bg-healthy/10 rounded transition-colors", isDeleting && "opacity-40 cursor-not-allowed")} 
                                    title="Pull Latest Version"
                                ><ArrowUpCircleIcon className="w-4 h-4" /></button>

                                <button 
                                    onClick={(e) => { e.stopPropagation(); handleRemoveImage(img.id); }}
                                    disabled={isDeleting || isSystem || !removeCap.supported}
                                    className={clsx(
                                        "p-1 rounded transition-colors",
                                        isSystem 
                                            ? "opacity-20 cursor-not-allowed text-ink-muted"
                                            : isDeleting
                                                ? "opacity-40 cursor-not-allowed text-ink-muted"
                                                : "text-ink-muted hover:text-critical/85 hover:bg-critical/10 dark:hover:bg-critical/10"
                                    )}
                                    title={isSystem ? "Protected: Conman core system image cannot be removed" : img.status === 'used' ? "In use: Active container using this image" : "Remove Image"}
                                >
                                    <TrashIcon className="w-4 h-4" />
                                </button>

                                <Menu as="div" className="relative inline-block text-left">
                                  <Menu.Button 
                                    className="p-1 rounded text-ink-muted hover:text-ink dark:hover:text-ink hover:bg-elevated/60 dark:hover:bg-surface/10 transition-colors"
                                    title="More Options"
                                  >
                                    <EllipsisVerticalIcon className="w-4 h-4" />
                                  </Menu.Button>

                                  <Transition
                                    as={Fragment}
                                    enter="transition ease-out duration-100"
                                    enterFrom="transform opacity-0 scale-95"
                                    enterTo="transform opacity-100 scale-100"
                                    leave="transition ease-in duration-75"
                                    leaveFrom="transform opacity-100 scale-100"
                                    leaveTo="transform opacity-0 scale-95"
                                  >
                                    <Menu.Items className="absolute right-0 mt-2 w-48 origin-top-right rounded-xl bg-surface border border-border shadow-2xl focus:outline-none z-50 p-1 divide-y divide-border">
                                      <div className="py-1">
                                        <Menu.Item>
                                          {({ active }) => (
                                            <button
                                              onClick={(e) => { e.stopPropagation(); checkImageUpdate(img.id); }}
                                              disabled={isDeleting || updateStatuses[img.id]?.checking}
                                              className={clsx(
                                                "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                                active ? "bg-ice/10 text-ice" : "text-ink"
                                              )}
                                            >
                                              <MagnifyingGlassIcon className={clsx("w-3.5 h-3.5 text-info", updateStatuses[img.id]?.checking && "animate-pulse")} />
                                              <span>Check for Updates</span>
                                            </button>
                                          )}
                                        </Menu.Item>

                                        <Menu.Item>
                                          {({ active }) => (
                                            <Link
                                              to={`/images/${encodeURIComponent(img.id)}`}
                                              className={clsx(
                                                "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                                active ? "bg-ice/10 text-ice" : "text-ink"
                                              )}
                                            >
                                              <ShieldCheckIcon className="w-3.5 h-3.5 text-ice" />
                                              <span>Security & Details</span>
                                            </Link>
                                          )}
                                        </Menu.Item>

                                        <Menu.Item>
                                          {({ active }) => (
                                            <button
                                              onClick={(e) => { e.stopPropagation(); handleInspect(img.id); }}
                                              disabled={isDeleting}
                                              className={clsx(
                                                "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                                active ? "bg-ice/10 text-ice" : "text-ink"
                                              )}
                                            >
                                              <EyeIcon className="w-3.5 h-3.5 text-ice" />
                                              <span>Inspect JSON</span>
                                            </button>
                                          )}
                                        </Menu.Item>
                                      </div>

                                      <div className="py-1">
                                        <Menu.Item disabled={isDeleting || isSystem || !removeCap.supported}>
                                          {({ active }) => (
                                            <button
                                              onClick={(e) => { e.stopPropagation(); handleRemoveImage(img.id); }}
                                              disabled={isDeleting || isSystem || !removeCap.supported}
                                              className={clsx(
                                                "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                                isSystem
                                                  ? "opacity-30 cursor-not-allowed text-ink-muted" 
                                                  : isDeleting
                                                    ? "opacity-40 cursor-not-allowed text-ink-muted"
                                                    : active 
                                                      ? "bg-critical/10 text-critical" 
                                                      : "text-critical"
                                              )}
                                              title={
                                                isSystem 
                                                  ? "Protected: Conman core system image cannot be removed" 
                                                  : img.status === 'used' 
                                                    ? "In use: Image is currently being used by running container(s)" 
                                                    : "Remove Image"
                                              }
                                            >
                                              <TrashIcon className="w-3.5 h-3.5 text-critical shrink-0" />
                                              <span>Remove Image</span>
                                            </button>
                                          )}
                                        </Menu.Item>
                                      </div>
                                    </Menu.Items>
                                  </Transition>
                                </Menu>
                            </div>
                         </div>
                            
                            <div className="grid grid-cols-2 gap-2 text-xs text-ink-muted font-mono border-t border-border/50 pt-3 mt-auto">
                                <div>
                                    <span className="block text-[10px] uppercase text-ink-muted">ID</span>
                                    <span className="truncate block">{img.id.substring(7, 15)}</span>
                                </div>
                                <div>
                                    <span className="block text-[10px] uppercase text-ink-muted">Size</span>
                                    <span>{formatSize(img.size)}</span>
                                </div>
                                 <div className="col-span-2">
                                    <span className="block text-[10px] uppercase text-ink-muted">Created</span>
                                    <span>{formatTime(img.created)}</span>
                                </div>
                            </div>
                    </GlassCard>
                );
                })
            }
            </div>
        </div>
      )}

      {/* Pagination */}
      <Pagination
        currentPage={page}
        totalItems={sortedImages.length}
        pageSize={pageSize}
        onPageChange={setPage}
        onPageSizeChange={(s) => { setPageSize(s); setPage(1); }}
      />

      <InspectModal
        isOpen={inspectModalOpen}
        onClose={() => setInspectModalOpen(false)}
        title="Image Details"
        data={inspectData}
      />

      <ConfirmModal
          isOpen={confirmDelete.isOpen}
          onClose={() => setConfirmDelete({ isOpen: false, id: '' })}
          onConfirm={executeRemoveImage}
          title="Remove Image"
          message="Are you sure you want to remove this image? This cannot be undone."
          confirmText="Remove"
          isDestructive={true}
      />
      <ConfirmModal
          isOpen={confirmPrune}
          onClose={() => { if (!isPruning) setConfirmPrune(false); }}
          onConfirm={() => {
              setConfirmPrune(false);
              handlePruneImages();
          }}
          title="Prune Unused Images"
          message="Remove all images that are not currently in use by active containers? This will safely delete untagged layers and unused images to free disk space."
          confirmText="Prune Unused"
          loadingText="Pruning Unused Images..."
          isLoading={isPruning}
          isDestructive={true}
      />

      {/* Situational Background Activity Indicators */}
      <SituationalBanner 
          action="pruning"
          title="Pruning Unused Images"
          description="Deleting dangling layers and freeing host storage via Docker engine..."
          isVisible={isPruning}
      />
      <SituationalBanner 
          action="pulling"
          title={`Pulling ${pullImageName || 'Docker Image'}`}
          description="Streaming image manifest and unpacking layer blobs..."
          isVisible={pulling}
      />
      <SituationalBanner 
          action="updating"
          title="Checking Image Updates"
          description="Querying container registries for tag updates and hash changes..."
          isVisible={checkingAll}
      />
    </div>
  );
};

export default Images;
