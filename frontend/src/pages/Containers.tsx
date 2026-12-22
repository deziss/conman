import { isConmanSystemContainer } from '../utils/systemProtection';
import { useState, useEffect, useMemo } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { PortBadgeList } from '../components/ui/PortBadgeList';
import { NetworkThroughputSection } from '../components/NetworkThroughput';
import { useSettings } from '../contexts/SettingsContext';
import { 
  PlayIcon,
  StopIcon,
  PauseIcon,
  BoltIcon,
  ArrowPathIcon,
  TrashIcon, 
  EyeIcon, 
  DocumentTextIcon,
  ShieldCheckIcon,
  Squares2X2Icon,
  TableCellsIcon,
  CommandLineIcon
} from '@heroicons/react/24/solid';
import { EllipsisVerticalIcon } from '@heroicons/react/24/outline';
import { Menu, Transition } from '@headlessui/react';
import { Fragment } from 'react';
import { AreaChart, Area } from 'recharts';
import api, { getApiErrorMessage } from '../services/api';
import { toast } from 'react-hot-toast';
import { actionTitle, getContainerActions } from '../lib/containerActions';
import type { ContainerOwnership } from '../types/host';
import { Link } from 'react-router-dom';
import { InspectModal } from '../components/InspectModal';
import { useSidebar } from '../layouts/DashboardLayout';
import { useHost } from '../contexts/HostContext';
import { useCache } from '../contexts/CacheContext';
import { useTask } from '../contexts/TaskContext';
import { useChartColors } from '../lib/theme';
import { PageTransition } from '../components/ui/PageTransition';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { LoadingState } from '../components/ui/LoadingState';
import { type ActionType } from '../components/ui/SituationalBanner';
import { AnimatePresence, motion } from 'framer-motion';
import { Pagination } from '../components/ui/Pagination';
import HostBadge from '../components/ui/HostBadge';
import clsx from 'clsx';
import { blockTargetIce } from '../lib/ui';
import { formatUptime, formatStartedAt } from '../utils/uptime';

interface Container {
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  created: number;
  ports: any[];
  labels?: Record<string, string>;
  cpu_usage: string;
  memory_usage: string;
  disk_io: string;
  network_rx: number;
  network_tx: number;
  ownership?: ContainerOwnership | null;
}

type LifecycleAction = 'start' | 'stop' | 'kill' | 'restart' | 'pause' | 'unpause' | 'remove';

const ACTION_GERUND: Record<LifecycleAction, string> = {
  start: 'Starting', stop: 'Stopping', kill: 'Killing', restart: 'Restarting',
  pause: 'Pausing', unpause: 'Unpausing', remove: 'Removing',
};
const ACTION_PAST: Record<LifecycleAction, string> = {
  start: 'started', stop: 'stopped', kill: 'killed', restart: 'restarted',
  pause: 'paused', unpause: 'unpaused', remove: 'removed',
};

const formatNetBytes = (bytes: number): string => {
  if (!bytes) return '0 B';
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
};

// Parses a single formatted size like "21.58 MB" / "512 B" into raw bytes for sorting.
const parseByteValue = (s: string): number => {
  const match = /([\d.]+)\s*(B|KB|MB|GB|TB)/i.exec(s);
  if (!match) return 0;
  const value = parseFloat(match[1]);
  const unit = match[2].toUpperCase();
  const multiplier = unit === 'TB' ? 1024 ** 4 : unit === 'GB' ? 1024 ** 3 : unit === 'MB' ? 1024 ** 2 : unit === 'KB' ? 1024 : 1;
  return value * multiplier;
};

// Disk I/O renders as "<read> / <write>" (e.g. "1.2 MB / 512 KB") — sum both sides for sorting.
const parseDiskIOTotal = (s: string): number => {
  if (!s) return 0;
  return s.split('/').reduce((sum, part) => sum + parseByteValue(part.trim()), 0);
};

type ContainerSortField = 'created' | 'cpu' | 'memory' | 'net_io' | 'disk_io';
interface ColumnSort { field: ContainerSortField; direction: 'asc' | 'desc'; }

export const Containers = () => {
  const [containers, setContainers] = useState<Container[]>([]);
  const { refreshInterval } = useSettings();
  const [statsHistory, setStatsHistory] = useState<Record<string, { cpu: {value: number}[], mem: {value: number}[] }>>({});
  const [loading, setLoading] = useState(true);
  const [filterStatus, setFilterStatus] = useState<'all' | 'running' | 'exited' | 'paused'>('all');
  const [sortOrder, setSortOrder] = useState<'name' | 'status' | 'state'>('state');
  const [columnSort, setColumnSort] = useState<ColumnSort | null>(null);

  const toggleColumnSort = (field: ContainerSortField) => {
    setColumnSort(prev => {
      if (prev?.field === field) {
        return prev.direction === 'asc' ? { field, direction: 'desc' } : null; // asc -> desc -> off
      }
      return { field, direction: 'asc' };
    });
  };

  const sortIndicator = (field: ContainerSortField) => {
    if (columnSort?.field !== field) return null;
    return columnSort.direction === 'asc' ? ' ▲' : ' ▼';
  };
  // The triangle alone is silent to a screen reader, and these columns cycle
  // asc -> desc -> unsorted, which "sorted" does not describe. `aria-sort`
  // reports all three states, and `none` is the value for "sortable, currently
  // not sorted" — so every sortable header declares itself, sorted or not.
  const ariaSort = (field: ContainerSortField): 'ascending' | 'descending' | 'none' =>
    columnSort?.field !== field ? 'none' : columnSort.direction === 'asc' ? 'ascending' : 'descending';
  // A plain function (not a component) so React keeps the same <th> identity
  // across renders — a nested component would remount the cell and steal focus
  // from whoever is keyboard-navigating the header row.
  //
  // These headers were already clickable but only responded to the mouse.
  // `tabIndex` + Enter/Space makes the same action reachable from the keyboard.
  const sortableTh = (
    field: ContainerSortField,
    label: string,
    opts: { className?: string; title?: string } = {},
  ) => (
    <th
      aria-sort={ariaSort(field)}
      tabIndex={0}
      title={opts.title}
      className={`px-4 py-3 cursor-pointer select-none hover:bg-ice/10 focus-visible:bg-ice/10 focus:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ice transition-colors ${opts.className ?? ''}`}
      onClick={() => toggleColumnSort(field)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          toggleColumnSort(field);
        }
      }}
    >
      {label}{sortIndicator(field)}
    </th>
  );
  const [searchQuery, setSearchQuery] = useState('');
  const [viewMode, setViewMode] = useState<'table' | 'grid'>(() => {
    return (localStorage.getItem('conman_containers_view') as 'table' | 'grid') || 'table';
  });
  const [inspectData, setInspectData] = useState<any>(null);
  const [inspectModalOpen, setInspectModalOpen] = useState(false);
  const { isCollapsed } = useSidebar();
  const { currentHost } = useHost();
  const { startTask } = useTask();
  const { invalidateHost } = useCache();
  const chartColors = useChartColors();

  const handleViewModeChange = (mode: 'table' | 'grid') => {
    setViewMode(mode);
    localStorage.setItem('conman_containers_view', mode);
  };

  const [, setOperatingContainers] = useState<Record<string, string>>({});
  const [, setIsPruningContainers] = useState(false);
  const [, setActiveBanner] = useState<{ action: ActionType; title: string; description: string; isVisible: boolean }>({
    action: 'generic',
    title: '',
    description: '',
    isVisible: false
  });

  // Confirmation Modal State
  const [confirmModal, setConfirmModal] = useState({
    isOpen: false,
    title: '',
    message: '',
    onConfirm: async () => {},
    isDestructive: false,
  });

  const fetchContainers = async () => {
    try {
      if (!currentHost) return;
      const endpoint = '/agents/' + currentHost.id + '/containers';
      const { data } = await api.get(endpoint);
      setContainers((data || []).map((c: any) => ({
        ...c,
        name: c.name || (c.names && c.names.length > 0 ? c.names[0].replace(/^\//, '') : 'Unnamed'),
        ports: c.ports || []
      })));

      setStatsHistory(prev => {
        const newHistory = { ...prev };
        (data || []).forEach((c: Container) => {
           const id = c.id;
           if (!newHistory[id]) newHistory[id] = { cpu: [], mem: [] };
           
           const cpuVal = c.cpu_usage ? parseFloat(c.cpu_usage.replace('%', '')) : 0;
           let memVal = 0;
           if (c.memory_usage) {
               memVal = parseFloat(c.memory_usage);
               if (c.memory_usage.includes('GB')) memVal *= 1024;
           }

           const maxPoints = 20;
           const newCpu = [...(newHistory[c.id]?.cpu || []), { value: cpuVal }].slice(-maxPoints);
           const newMem = [...(newHistory[c.id]?.mem || []), { value: memVal }].slice(-maxPoints);
           
           newHistory[c.id] = { cpu: newCpu, mem: newMem };
        });
        return newHistory;
      });

    } catch (error: any) {
      console.error("Failed to fetch containers", error);
      if (loading) { 
          toast.error("Failed to load containers: " + (error.response?.data?.error || error.message));
      }
    } finally {
      if (loading) setLoading(false);
    }
  };

  useEffect(() => {
    fetchContainers();
    const interval = setInterval(fetchContainers, refreshInterval);
    return () => clearInterval(interval);
  }, [currentHost, refreshInterval]);

  const executeAction = async (id: string, action: LifecycleAction) => {
      if (!currentHost) return;

      let endpoint = '/agents/' + currentHost.id + '/containers/' + id;
      if (action !== 'remove') endpoint += '/' + action;

      const method: 'post' | 'delete' = action === 'remove' ? 'delete' : 'post';
      const actionName = ACTION_GERUND[action];
      const targetCont = containers.find(c => c.id === id);
      const contName = targetCont?.name || id.substring(0, 12);

      setOperatingContainers(prev => ({ ...prev, [id]: actionName }));
      setActiveBanner({
        action: action === 'remove' ? 'deleting' : 'restarting',
        title: `${actionName} Container`,
        description: `Sending docker ${action} signal to container ${contName}...`,
        isVisible: true
      });

      const task = startTask({
        type: action === 'remove' ? 'remove' : (action === 'start' || action === 'stop' || action === 'restart') ? action : 'generic',
        title: `${action.charAt(0).toUpperCase() + action.slice(1)} Container`,
        resource: contName,
        initialLog: `Dispatching ${action} command to Docker engine for ${contName}...`
      });

      try {
          task.setProgress(40);
          task.appendLog(`Waiting for container lifecycle transition on host ${currentHost.name}...`);

          await api[method](endpoint);

          task.appendLog(`Container ${contName} state updated.`);
          task.complete(`Container ${contName} ${ACTION_PAST[action]} successfully`);
          toast.success(`Container ${ACTION_PAST[action]} successfully`);
          invalidateHost(currentHost.id);
          fetchContainers();
      } catch (e: any) {
          const errMsg = getApiErrorMessage(e, `Failed to ${action} container`);
          task.fail(errMsg);
          toast.error(errMsg);
      } finally {
          setOperatingContainers(prev => {
              const next = { ...prev };
              delete next[id];
              return next;
          });
          setTimeout(() => {
              setActiveBanner(prev => ({ ...prev, isVisible: false }));
          }, 800);
      }
  };

  const handlePrune = async () => {
      if (!currentHost) return;
      setIsPruningContainers(true);
      const task = startTask({
          type: 'prune',
          title: 'Pruning Containers',
          resource: 'Stopped / exited containers',
          initialLog: 'Sending container prune request to Docker host...'
      });

      try {
          task.setProgress(40);
          const { data } = await api.post(`/agents/${currentHost.id}/containers/prune`);
          const count = data?.containers_deleted?.length || 0;
          task.appendLog(`Docker pruned ${count} stopped containers.`);
          task.complete(`Pruned ${count} stopped containers`);
          toast.success(`Pruned ${count} stopped containers`);
          invalidateHost(currentHost.id);
          fetchContainers();
      } catch (err: any) {
          const errMsg = err.response?.data?.error || err.message || 'Failed to prune containers';
          task.fail(errMsg);
          toast.error(errMsg);
      } finally {
          setIsPruningContainers(false);
      }
  };

  const handleActionClick = (id: string, action: LifecycleAction) => {
      const targetCont = containers.find(c => c.id === id);
      // Capability, system-container and ownership rules; the buttons are disabled
      // with the same reason, so this is the guard for keyboard/menu paths too.
      const state = targetCont ? getContainerActions(targetCont, currentHost)[action] : undefined;
      if (state && !state.enabled) {
          toast.error(state.reason || `Cannot ${action} this container`);
          return;
      }
      const destructive = action === 'remove' || action === 'stop' || action === 'kill';
      if (destructive || state?.warning) {
          const label = action.charAt(0).toUpperCase() + action.slice(1);
          const base = destructive
              ? `Are you sure you want to ${action} this container? This action cannot be undone.`
              : `Are you sure you want to ${action} this container?`;
          setConfirmModal({
              isOpen: true,
              title: `${label} Container`,
              message: state?.warning ? `${base} Note: ${state.warning}.` : base,
              isDestructive: destructive,
              onConfirm: async () => {
                  setConfirmModal(prev => ({ ...prev, isOpen: false }));
                  executeAction(id, action);
              }
          });
      } else {
          executeAction(id, action);
      }
  };

  const handleInspect = async (id: string, e: React.MouseEvent) => {
      e.preventDefault();
      e.stopPropagation();
      try {
          if (!currentHost) return;
          const endpoint = `/agents/${currentHost.id}/containers/${id}`;
          const { data } = await api.get(endpoint);
          setInspectData(data);
          setInspectModalOpen(true);
      } catch (error) {
          toast.error("Failed to inspect container");
      }
  };

  const getStatusColor = (state: string) => {
      switch(state) {
          case 'running': return 'bg-healthy shadow-healthy/50';
          case 'exited': return 'bg-critical shadow-critical/50';
          case 'paused': return 'bg-warning shadow-warning/50';
          default: return 'bg-elevated shadow-border/50';
      }
  };

  const filteredContainers = useMemo(() => {
    let list = containers;

    if (filterStatus !== 'all') {
      list = list.filter(c => c.state === filterStatus);
    }

    if (searchQuery.trim()) {
      const query = searchQuery.toLowerCase();
      list = list.filter(c => 
        c.name.toLowerCase().includes(query) ||
        c.image.toLowerCase().includes(query) ||
        (c.labels?.['com.docker.compose.project'] && c.labels['com.docker.compose.project'].toLowerCase().includes(query))
      );
    }

    if (columnSort) {
      const { field, direction } = columnSort;
      const dir = direction === 'asc' ? 1 : -1;
      return [...list].sort((a, b) => {
        let av = 0, bv = 0;
        switch (field) {
          case 'created':
            // Lower `created` timestamp = existed longer, so negate to sort
            // oldest-first when direction is ascending.
            av = -a.created; bv = -b.created;
            break;
          case 'cpu':
            av = parseFloat(a.cpu_usage || '0') || 0;
            bv = parseFloat(b.cpu_usage || '0') || 0;
            break;
          case 'memory':
            av = parseByteValue(a.memory_usage || '0 B');
            bv = parseByteValue(b.memory_usage || '0 B');
            break;
          case 'net_io':
            av = (a.network_rx || 0) + (a.network_tx || 0);
            bv = (b.network_rx || 0) + (b.network_tx || 0);
            break;
          case 'disk_io':
            av = parseDiskIOTotal(a.disk_io || '0 B / 0 B');
            bv = parseDiskIOTotal(b.disk_io || '0 B / 0 B');
            break;
        }
        return (av - bv) * dir;
      });
    }

    return [...list].sort((a, b) => {
      if (sortOrder === 'name') return a.name.localeCompare(b.name);
      if (sortOrder === 'status') return a.status.localeCompare(b.status);
      if (sortOrder === 'state') {
          if (a.state === 'running' && b.state !== 'running') return -1;
          if (a.state !== 'running' && b.state === 'running') return 1;
          return 0;
      }
      return 0;
    });
  }, [containers, filterStatus, searchQuery, sortOrder, columnSort]);

  // Pagination state
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const paginatedContainers = filteredContainers.slice((page - 1) * pageSize, page * pageSize);

  useEffect(() => { setPage(1); }, [sortOrder, filterStatus, searchQuery, columnSort]);

  return (
    <PageTransition>
    <div className="space-y-6 w-full pb-12">
      {/* Header */}
      <div className="flex flex-col md:flex-row md:items-center justify-between gap-4">
        <div>
           <h1 className="page-title text-ink flex items-center gap-3">
              <span>Containers</span>
              <span className="sr-only">{containers.length} total</span>
              <span
                aria-hidden="true"
                className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-ice/10 text-ice border border-ice/30 dark:border-ice/20"
              >
                {containers.length}
              </span>
           </h1>
           <p className="text-sm text-ink-muted mt-1">Manage and inspect lifecycle of container workloads across hosts</p>
        </div>
        
        {/* Actions & View Controls */}
        <div className="flex flex-wrap items-center gap-3">
             {/* Host Badge */}
             <HostBadge name={currentHost?.name} />

            {/* View Mode Toggle (Dockhand style) */}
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

            {/* Prune */}
            <button 
                onClick={handlePrune}
                className="inline-flex h-8 items-center gap-1.5 bg-critical/10 hover:bg-critical/20 text-critical border border-critical/30 dark:border-critical/20 px-3.5 rounded-lg text-xs font-medium transition-colors"
                title="Prune stopped containers"
            >
                <TrashIcon className="w-4 h-4" />
                <span>Prune</span>
            </button>

            {/* Refresh */}
            <button 
                onClick={fetchContainers}
                className="inline-flex h-8 items-center gap-1.5 bg-elevated hover:bg-border text-ink border border-border px-3.5 rounded-lg text-xs font-medium transition-colors"
                title="Refresh containers list"
            >
                <ArrowPathIcon className={clsx("w-4 h-4", loading && "animate-spin text-ice")} />
                <span>Refresh</span>
            </button>
        </div>
      </div>

      {/* Filter & Search Toolbar */}
      <GlassCard className="p-3 flex flex-col md:flex-row items-center justify-between gap-3">
          {/* Search Box */}
          <div className="relative flex-1 w-full">
              <input 
                  type="text" 
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                  placeholder="Search containers, image, stack..."
                  className="w-full bg-surface/50 border border-border rounded-lg px-3 py-1.5 text-xs text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice/50"
              />
          </div>

          <div className="flex items-center gap-3 w-full md:w-auto justify-between md:justify-end">
              {/* Status Filter */}
              <div className="flex items-center space-x-1 bg-elevated/80 p-1 rounded-lg border border-border text-xs">
                  {(['all', 'running', 'exited', 'paused'] as const).map((status) => (
                      <button
                          key={status}
                          onClick={() => setFilterStatus(status)}
                          className={clsx(
                              "px-2.5 py-1 rounded-md font-medium capitalize transition-all",
                              filterStatus === status 
                                  ? "bg-surface text-ink shadow-sm" 
                                  : "text-ink-muted hover:text-ink"
                          )}
                      >
                          {status}
                      </button>
                  ))}
              </div>

              {/* Sort Order */}
              <select 
                  value={sortOrder}
                  onChange={(e) => setSortOrder(e.target.value as any)}
                  className="bg-surface/50 border border-border text-ink text-xs rounded-lg px-2.5 py-1.5 focus:outline-none focus:ring-2 focus:ring-ice/50"
              >
                  <option value="state">Sort by State</option>
                  <option value="name">Sort by Name</option>
                  <option value="status">Sort by Status</option>
              </select>
          </div>
      </GlassCard>

      {/* Loading Skeleton */}
      {loading && containers.length === 0 && (
          <LoadingState type="containers" viewMode={viewMode} count={viewMode === 'grid' ? 8 : 6} />
      )}

      {/* --- TABLE / LIST VIEW (Dockhand Style) --- */}
      {!loading && viewMode === 'table' && (
        <GlassCard className="p-0 overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs text-ink">
              {/* Opaque, not /90 + backdrop-blur. This header is `sticky`, so rows
                  scroll *underneath* it; a translucent one lets half a row of
                  container names bleed through the column titles. Blur also cannot
                  recover it here — the backdrop is a moving table, not a static
                  surface. */}
              <thead className="bg-elevated text-ink border-b border-border uppercase font-semibold tracking-wider text-[11px] sticky top-0 z-10">
                <tr>
                  <th className="px-4 py-3 min-w-[200px] sticky left-0 z-20 bg-elevated shadow-[2px_0_4px_-2px_rgba(0,0,0,0.15)]">Name</th>
                  <th className="px-4 py-3 min-w-[160px]">Image</th>
                  <th className="px-4 py-3">State</th>
                  {/* "Created", not "Uptime". The payload carries `created` only —
                      there is no started_at on either the Docker model or the agent
                      payload — so for a container that has restarted this number is
                      its age, not how long it has been up. Labelling it Uptime would
                      be the same species of lie as the `status` text it replaced.
                      Matches `docker ps`'s own CREATED column. */}
                  {sortableTh('created', 'Created', { className: 'min-w-[110px]', title: 'Age since the container was created' })}
                  {sortableTh('cpu', 'CPU', { title: 'Percent of one core (100% = 1 core)' })}
                  {sortableTh('memory', 'Memory', { title: 'Percent of the host\'s total memory' })}
                  {sortableTh('net_io', 'Net I/O')}
                  {sortableTh('disk_io', 'Disk I/O')}
                  <th className="px-4 py-3 min-w-[140px]">Ports</th>
                  <th className="px-4 py-3">Stack</th>
                  <th className="px-4 py-3 text-right sticky right-0 z-20 bg-elevated shadow-[-2px_0_4px_-2px_rgba(0,0,0,0.15)]">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border dark:divide-white/5 font-sans">
                {filteredContainers.length === 0 ? (
                  <tr>
                    <td colSpan={11} className="px-6 py-12 text-center text-ink-muted">
                      No containers matching filters found.
                    </td>
                  </tr>
                ) : (
                  paginatedContainers.map((container) => {
                    const isSystem = isConmanSystemContainer(container.name, container.image);
                    const isRunning = container.state === 'running';
                    const acts = getContainerActions(container, currentHost);
                    const toggle = acts[isRunning ? 'stop' : 'start'];
                    const pauseKey = container.state === 'paused' ? 'unpause' as const : 'pause' as const;
                    const pauseState = acts[pauseKey];
                    const stackName = container.labels?.['com.docker.compose.project'] || container.labels?.['com.docker.stack.namespace'] || '';

                    return (
                      <tr 
                        key={container.id}
                        className={clsx(
                          "transition-colors hover:bg-row-hover group",
                          isSystem && "bg-ice/[0.02]"
                        )}
                      >
                        {/* Name */}
                        {/* The pinned cell must paint an opaque hover colour, or the
                            columns scrolling underneath it show through the name. */}
                        <td className="px-4 py-3 align-middle sticky left-0 z-10 bg-surface group-hover:bg-row-hover shadow-[2px_0_4px_-2px_rgba(0,0,0,0.1)]">
                          <div className="flex items-center space-x-2.5 min-w-0">
                            <span className={clsx("w-2.5 h-2.5 rounded-full shrink-0", getStatusColor(container.state))} />
                            <div className="min-w-0">
                              <Link 
                                to={`/containers/${container.id}`}
                                className={clsx('font-semibold text-ink block truncate max-w-[190px]', blockTargetIce)}
                                title={container.name}
                              >
                                {container.name}
                              </Link>
                              {isSystem && (
                                <span className="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded text-[10px] font-semibold bg-ice/10 text-ice border border-ice/30 dark:border-ice/20 mt-0.5" title="Protected System Container">
                                  <ShieldCheckIcon className="w-3 h-3 text-ice" />
                                  System
                                </span>
                              )}
                            </div>
                          </div>
                        </td>

                        {/* Image */}
                        <td className="px-4 py-3 align-middle font-mono text-xs">
                          <span 
                            className="text-ink truncate block max-w-[150px]" 
                            title={container.image}
                          >
                            {container.image}
                          </span>
                        </td>

                        {/* State */}
                        <td className="px-4 py-3 align-middle whitespace-nowrap">
                          <span className={clsx(
                            "inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium border",
                            isRunning 
                              ? "bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20"
                              : container.state === 'exited'
                                ? "bg-critical/10 text-critical border-critical/30 dark:border-critical/20"
                                : "bg-elevated text-ink-muted border-border"
                          )}>
                            <span>{isRunning ? '▷' : '▢'}</span>
                            <span className="capitalize">{container.state}</span>
                          </span>
                        </td>

                        {/* Created (time since the container object was created),
                            NOT uptime. The payload has no started_at, so labelling
                            this "Uptime" would read as "long-lived" for a container
                            that is in a crash loop. See the Created <th> above. */}
                        <td
                          className="px-4 py-3 align-middle whitespace-nowrap text-ink-muted text-[11px] font-mono"
                          title={formatStartedAt(container.created) ?? undefined}
                        >
                          {formatUptime(container.created)}
                        </td>

                        {/* CPU */}
                        <td className="px-4 py-3 align-middle font-mono text-xs text-ink whitespace-nowrap">
                          {container.cpu_usage || '0.00%'}
                        </td>

                        {/* Memory */}
                        <td className="px-4 py-3 align-middle font-mono text-xs text-ink whitespace-nowrap">
                          {container.memory_usage || '0 B'}
                        </td>

                        {/* Net I/O */}
                        <td className="px-4 py-3 align-middle font-mono text-[11px] text-ink-muted whitespace-nowrap" title={`${formatNetBytes(container.network_rx)} received / ${formatNetBytes(container.network_tx)} sent`}>
                          ↓{formatNetBytes(container.network_rx)} ↑{formatNetBytes(container.network_tx)}
                        </td>

                        {/* Disk I/O */}
                        <td className="px-4 py-3 align-middle font-mono text-[11px] text-ink-muted whitespace-nowrap">
                          {container.disk_io || '0 B / 0 B'}
                        </td>

                        {/* Ports with Clickable External Link & Compact Range Grouping */}
                        <td className="px-4 py-3 align-middle whitespace-nowrap">
                          <PortBadgeList
                            ports={container.ports}
                            host={currentHost}
                            maxVisible={2}
                          />
                        </td>

                        {/* Stack. The chip is clamped: an unbounded one (a project
                            called `llm-secure-gateway`) widened the column until the
                            chip ran under the sticky Actions cell. `max-w-*` on an
                            inline span does nothing, so it is inline-block. */}
                        <td className="px-4 py-3 align-middle font-mono text-xs">
                          {stackName ? (
                            // A block with a definite max-width, so the auto table
                            // layout caps the column here and the chip's own
                            // `max-w-full` has something definite to clamp against.
                            <div className="max-w-[152px]">
                              <span
                                title={stackName}
                                className="inline-block max-w-full truncate border border-copper/30 bg-copper/10 px-1.5 py-0.5 rounded align-middle text-copper dark:border-copper/20"
                              >
                                {stackName}
                              </span>
                            </div>
                          ) : (
                            <span className="text-ink-muted">-</span>
                          )}
                        </td>

                        {/* Actions */}
                        <td className="px-4 py-3 align-middle text-right whitespace-nowrap sticky right-0 z-10 bg-surface group-hover:bg-row-hover shadow-[-2px_0_4px_-2px_rgba(0,0,0,0.1)]">
                          <div className="flex items-center justify-end space-x-1 opacity-90 group-hover:opacity-100">
                            {/* Start/Stop */}
                            <button 
                              onClick={() => handleActionClick(container.id, isRunning ? 'stop' : 'start')}
                              disabled={!toggle.enabled}
                              className={clsx(
                                "p-1.5 rounded-lg transition-colors",
                                !toggle.enabled
                                  ? "opacity-20 cursor-not-allowed text-ink-muted"
                                  : isRunning 
                                    ? "hover:bg-warning/10 text-warning" 
                                    : "hover:bg-healthy/10 text-healthy"
                              )}
                              title={actionTitle(toggle, isRunning ? 'Stop Container' : 'Start Container')}
                            >
                              {isRunning ? <StopIcon className="w-4 h-4" /> : <PlayIcon className="w-4 h-4" />}
                            </button>

                            {/* Kill */}
                            {isRunning && (
                              <button
                                onClick={() => handleActionClick(container.id, 'kill')}
                                disabled={!acts.kill.enabled}
                                className="p-1.5 rounded-lg hover:bg-critical/10 text-ink-muted hover:text-critical/85 transition-colors disabled:opacity-20 disabled:cursor-not-allowed"
                                title={actionTitle(acts.kill, 'Kill Container (SIGKILL)')}
                              >
                                <BoltIcon className="w-4 h-4" />
                              </button>
                            )}

                            {/* Pause / Unpause */}
                            {(isRunning || container.state === 'paused') && (
                              <button
                                onClick={() => handleActionClick(container.id, pauseKey)}
                                disabled={!pauseState.enabled}
                                className="p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted transition-colors disabled:opacity-20 disabled:cursor-not-allowed"
                                title={actionTitle(pauseState, pauseKey === 'pause' ? 'Pause Container' : 'Unpause Container')}
                              >
                                {pauseKey === 'pause' ? <PauseIcon className="w-4 h-4" /> : <PlayIcon className="w-4 h-4" />}
                              </button>
                            )}

                            {/* Restart */}
                            <button
                              onClick={() => handleActionClick(container.id, 'restart')}
                              disabled={!acts.restart.enabled}
                              className="p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted transition-colors"
                              title={actionTitle(acts.restart, 'Restart Container')}
                            >
                              <ArrowPathIcon className="w-4 h-4" />
                            </button>

                            {/* Terminal / Exec */}
                            <Link
                              to={`/containers/${container.id}`}
                              className="p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-info/85 transition-colors"
                              title="Open Terminal / Shell"
                            >
                              <CommandLineIcon className="w-4 h-4" />
                            </Link>

                            {/* Logs */}
                            <Link 
                              to={`/containers/${container.id}/logs`} 
                              className="p-1.5 rounded-lg hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-ink transition-colors" 
                              title="View Logs"
                            >
                              <DocumentTextIcon className="w-4 h-4" />
                            </Link>

                            {/* Inspect */}
                            <button 
                              onClick={(e) => handleInspect(container.id, e)}
                              className="p-1.5 rounded-lg hover:bg-ice/10 text-ink-muted transition-colors"
                              title="Inspect JSON"
                            >
                              <EyeIcon className="w-4 h-4" />
                            </button>

                            {/* Remove (System Protected) */}
                            <button 
                              onClick={() => handleActionClick(container.id, 'remove')}
                              disabled={!acts.remove.enabled}
                              className={clsx(
                                "p-1.5 rounded-lg transition-colors",
                                !acts.remove.enabled
                                  ? "opacity-20 cursor-not-allowed text-ink-muted"
                                  : "hover:bg-critical/10 text-ink-muted hover:text-critical/85"
                              )}
                              title={actionTitle(acts.remove, 'Remove Container')}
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
      )}

      {/* --- GRID / CARDS VIEW --- */}
      {!loading && viewMode === 'grid' && (
        <div className={`grid gap-6 items-stretch ${isCollapsed ? 'grid-cols-1 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4' : 'grid-cols-1 md:grid-cols-2 lg:grid-cols-3'}`}>
        <AnimatePresence mode="popLayout">
          {paginatedContainers.map((container) => {
            const isSystem = isConmanSystemContainer(container.name, container.image);
            const isRunning = container.state === 'running';
                    const acts = getContainerActions(container, currentHost);
                    const toggle = acts[isRunning ? 'stop' : 'start'];
                    const pauseKey = container.state === 'paused' ? 'unpause' as const : 'pause' as const;
                    const pauseState = acts[pauseKey];

            return (
              <motion.div
                key={container.id}
                initial={{ opacity: 0, y: 10 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, scale: 0.95 }}
                transition={{ duration: 0.2 }}
                layout
                className="h-full flex flex-col"
              >
              <GlassCard className="p-0 overflow-hidden hover:ring-1 hover:ring-ice/30 transition-all duration-300 group h-full flex flex-col justify-between hover:z-20 focus-within:z-30">
                <div>
                  {/* Standardized Header Slot */}
                  <div className="p-4 border-b border-border/50 flex justify-between items-start bg-elevated/30 min-h-[82px]">
                      <div className="flex items-start space-x-2.5 min-w-0 flex-1">
                          <div className={`w-3 h-3 mt-1.5 rounded-full ${getStatusColor(container.state)} transition-all duration-500 flex-shrink-0`}></div>
                          <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-1.5 flex-wrap">
                                  <Link to={'/containers/' + container.id} className="min-w-0">
                                      <h3 className="font-semibold text-base text-ink group-hover:text-ice transition-colors cursor-pointer truncate max-w-[160px] sm:max-w-[190px]" title={container.name}>
                                          {container.name}
                                      </h3>
                                  </Link>
                                  {isSystem && (
                                      <span className="px-1.5 py-0.2 rounded text-[10px] font-semibold bg-ice/10 text-ice border border-ice/30 dark:border-ice/20 flex items-center gap-0.5 shrink-0" title="Protected: Conman System Container">
                                          <ShieldCheckIcon className="w-3 h-3 text-ice" />
                                          System
                                      </span>
                                  )}
                              </div>
                              <div className="flex items-center gap-1.5 mt-1 flex-wrap">
                                  <p className="text-[11px] font-mono text-ink-muted bg-elevated/80 px-1.5 py-0.5 rounded truncate max-w-[140px]" title={container.image}>{container.image}</p>
                                  <p className="text-[11px] font-mono text-ink-muted truncate max-w-[120px]" title={formatStartedAt(container.created) ?? container.status}>
                                    {formatUptime(container.created)}
                                  </p>
                              </div>
                          </div>
                      </div>

                      {/* Header Actions: Quick Start/Stop + 3-Dot Menu */}
                      <div className="flex items-center space-x-1 flex-shrink-0 ml-2">
                        <button 
                              onClick={() => handleActionClick(container.id, isRunning ? 'stop' : 'start')}
                              disabled={!toggle.enabled}
                              className={clsx(
                                  "p-1.5 rounded-lg transition-colors",
                                  !toggle.enabled
                                      ? "opacity-20 cursor-not-allowed text-ink-muted"
                                      : isRunning
                                          ? "hover:bg-warning/10 text-warning"
                                          : "hover:bg-healthy/10 text-healthy"
                              )}
                              title={actionTitle(toggle, isRunning ? 'Stop Container' : 'Start Container')}
                          >
                              {isRunning ? <StopIcon className="w-4 h-4" /> : <PlayIcon className="w-4 h-4" />}
                          </button>

                          {/* 3-Dot Dropdown Menu */}
                          <Menu as="div" className="relative inline-block text-left">
                            <Menu.Button 
                              className="p-1.5 rounded-lg text-ink-muted hover:text-ink dark:hover:text-ink hover:bg-elevated/60 dark:hover:bg-surface/10 transition-colors"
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
                              <Menu.Items className="absolute right-0 mt-2 w-44 origin-top-right rounded-xl bg-surface border border-border shadow-xl focus:outline-none z-50 p-1 divide-y divide-border">
                                <div className="py-1">
                                  {/* Restart */}
                                  <Menu.Item>
                                    {({ active }) => (
                                      <button
                                        onClick={() => handleActionClick(container.id, 'restart')}
                              disabled={!acts.restart.enabled}
                                        className={clsx(
                                          "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                          active ? "bg-ice/10 text-ice" : "text-ink"
                                        )}
                                      >
                                        <ArrowPathIcon className="w-3.5 h-3.5 text-ice" />
                                        <span>Restart</span>
                                      </button>
                                    )}
                                  </Menu.Item>

                                  {/* Kill and pause (grid menu) */}
                                  {isRunning && (
                                    <Menu.Item>
                                      {({ active }) => (
                                        <button
                                          onClick={() => handleActionClick(container.id, 'kill')}
                                          disabled={!acts.kill.enabled}
                                          title={actionTitle(acts.kill, 'Kill Container (SIGKILL)')}
                                          className={clsx(
                                            "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors disabled:opacity-40 disabled:cursor-not-allowed",
                                            active ? "bg-warning/10 text-warning" : "text-ink"
                                          )}
                                        >
                                          <BoltIcon className="w-3.5 h-3.5 text-warning" />
                                          <span>Kill</span>
                                        </button>
                                      )}
                                    </Menu.Item>
                                  )}
                                  {(isRunning || container.state === 'paused') && (
                                    <Menu.Item>
                                      {({ active }) => (
                                        <button
                                          onClick={() => handleActionClick(container.id, pauseKey)}
                                          disabled={!pauseState.enabled}
                                          title={actionTitle(pauseState, pauseKey === 'pause' ? 'Pause Container' : 'Unpause Container')}
                                          className={clsx(
                                            "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors disabled:opacity-40 disabled:cursor-not-allowed",
                                            active ? "bg-ice/10 text-ice" : "text-ink"
                                          )}
                                        >
                                          {pauseKey === 'pause'
                                            ? <PauseIcon className="w-3.5 h-3.5 text-ice" />
                                            : <PlayIcon className="w-3.5 h-3.5 text-healthy" />}
                                          <span>{pauseKey === 'pause' ? 'Pause' : 'Unpause'}</span>
                                        </button>
                                      )}
                                    </Menu.Item>
                                  )}

                                  {/* Terminal / Exec */}
                                  <Menu.Item>
                                    {({ active }) => (
                                      <Link
                                        to={`/containers/${container.id}`}
                                        className={clsx(
                                          "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                          active ? "bg-ice/10 text-ice" : "text-ink"
                                        )}
                                      >
                                        <CommandLineIcon className="w-3.5 h-3.5 text-info" />
                                        <span>Terminal / Exec</span>
                                      </Link>
                                    )}
                                  </Menu.Item>

                                  {/* View Logs */}
                                  <Menu.Item>
                                    {({ active }) => (
                                      <Link
                                        to={`/containers/${container.id}/logs`}
                                        className={clsx(
                                          "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                          active ? "bg-copper/10 text-copper" : "text-ink"
                                        )}
                                      >
                                        <DocumentTextIcon className="w-3.5 h-3.5 text-copper" />
                                        <span>View Logs</span>
                                      </Link>
                                    )}
                                  </Menu.Item>

                                  {/* Inspect JSON */}
                                  <Menu.Item>
                                    {({ active }) => (
                                      <button
                                        onClick={(e) => handleInspect(container.id, e)}
                                        className={clsx(
                                          "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                          active ? "bg-ice/10 text-ice" : "text-ink"
                                        )}
                                      >
                                        <EyeIcon className="w-3.5 h-3.5 text-ice" />
                                        <span>Inspect Details</span>
                                      </button>
                                    )}
                                  </Menu.Item>
                                </div>

                                {/* Destructive Action: Remove */}
                                <div className="py-1">
                                  <Menu.Item disabled={!acts.remove.enabled}>
                                    {({ active }) => (
                                      <button
                                        onClick={() => handleActionClick(container.id, 'remove')}
                                        disabled={!acts.remove.enabled}
                                        className={clsx(
                                          "w-full flex items-center gap-2 px-2.5 py-1.5 text-xs rounded-lg transition-colors",
                                          !acts.remove.enabled 
                                            ? "opacity-30 cursor-not-allowed text-ink-muted" 
                                            : active 
                                              ? "bg-critical/10 text-critical" 
                                              : "text-critical"
                                        )}
                                        title={actionTitle(acts.remove, 'Remove container')}
                                      >
                                        <TrashIcon className="w-3.5 h-3.5 text-critical" />
                                        <span>Remove</span>
                                      </button>
                                    )}
                                  </Menu.Item>
                                </div>
                              </Menu.Items>
                            </Transition>
                          </Menu>
                      </div>
                  </div>

                  {/* Ports slot (consistent height across all cards) */}
                  <div className="px-4 py-2 bg-elevated/70 border-b border-border/50 flex flex-wrap items-center justify-end gap-2 text-xs min-h-[38px]">
                    <PortBadgeList
                      ports={container.ports}
                      host={currentHost}
                      maxVisible={3}
                      isCompact
                    />
                  </div>
                </div>
                
                {/* Standardized Metrics & Stats Footer */}
                <div className="p-4 grid grid-cols-2 gap-4 flex-1 flex flex-col justify-between">
                    <div className="space-y-1">
                        <p className="text-[11px] font-medium text-ink-muted uppercase tracking-wider">CPU Usage</p>
                        <div className="flex items-end space-x-2">
                            <span className="text-lg font-bold text-ink">{container.cpu_usage || '0.00%'}</span>
                            <div className="h-6 w-20 flex-shrink-0">
                              {statsHistory[container.id]?.cpu?.length > 0 && (
                                <AreaChart width={80} height={24} data={statsHistory[container.id].cpu}>
                                  <Area type="monotone" dataKey="value" stroke={chartColors.cpu} fill={chartColors.cpu} fillOpacity={0.1} strokeWidth={2} isAnimationActive={false} />
                                </AreaChart>
                              )}
                            </div>
                        </div>
                    </div>
                    <div className="space-y-1">
                        <p className="text-[11px] font-medium text-ink-muted uppercase tracking-wider">Memory</p>
                        <div className="flex items-end space-x-2">
                            <span className="text-lg font-bold text-ink">{container.memory_usage || '0 B'}</span>
                            <div className="h-6 w-20 flex-shrink-0">
                              {statsHistory[container.id]?.mem?.length > 0 && (
                                <AreaChart width={80} height={24} data={statsHistory[container.id].mem}>
                                  <Area type="monotone" dataKey="value" stroke={chartColors.memory} fill={chartColors.memory} fillOpacity={0.1} strokeWidth={2} isAnimationActive={false} />
                                </AreaChart>
                              )}
                            </div>
                        </div>
                    </div>
                    <div className="space-y-1 pt-2 border-t border-border/60 mt-auto">
                        <p className="text-[11px] font-medium text-ink-muted uppercase tracking-wider">Net I/O</p>
                        <p className="text-xs font-mono text-ink-muted">↓{formatNetBytes(container.network_rx)} ↑{formatNetBytes(container.network_tx)}</p>
                    </div>
                    <div className="space-y-1 pt-2 border-t border-border/60 mt-auto">
                        <p className="text-[11px] font-medium text-ink-muted uppercase tracking-wider">Block I/O</p>
                        <p className="text-xs font-mono text-ink-muted">{container.disk_io || '0 B / 0 B'}</p>
                    </div>
                </div>
              </GlassCard>
              </motion.div>
            );
          })}
          {filteredContainers.length === 0 && (
              <div className="col-span-full py-12 text-center text-ink-muted">
                  <p>No containers found matching filters.</p>
              </div>
          )}
        </AnimatePresence>
        </div>
      )}

      {/* Pagination */}
      <Pagination
        currentPage={page}
        totalItems={filteredContainers.length}
        pageSize={pageSize}
        onPageChange={setPage}
        onPageSizeChange={(s) => { setPageSize(s); setPage(1); }}
      />

      {/* Network throughput: live + history for every container, per-row graph */}
      {!loading && (
        <NetworkThroughputSection
          agentId={currentHost?.id}
          containers={containers.map((c) => ({ id: c.id, name: c.name }))}
        />
      )}

      <InspectModal
        isOpen={inspectModalOpen}
        onClose={() => setInspectModalOpen(false)}
        title="Container Details"
        data={inspectData}
      />

      <ConfirmModal 
        isOpen={confirmModal.isOpen}
        onClose={() => setConfirmModal(prev => ({...prev, isOpen: false}))}
        onConfirm={confirmModal.onConfirm}
        title={confirmModal.title}
        message={confirmModal.message}
        isDestructive={confirmModal.isDestructive}
        confirmText={confirmModal.title.split(' ')[0]}
      />
    </div>
    </PageTransition>
  );
};
