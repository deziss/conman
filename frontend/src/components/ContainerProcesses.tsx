import { useState, useEffect, useCallback, useMemo } from 'react';
import { 
  CommandLineIcon, 
  ArrowPathIcon, 
  MagnifyingGlassIcon, 
  PlayIcon, 
  ClipboardDocumentIcon, 
  CheckIcon,
  FunnelIcon,
  UserIcon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import { useHostCapability } from '../lib/containerActions';
import { GlassCard } from './ui/GlassCard';
import clsx from 'clsx';
import toast from 'react-hot-toast';

interface ContainerProcessesProps {
  containerId: string;
  agentId?: string;
  containerState?: string;
  onStartContainer?: () => void;
}

interface TopResponse {
  Titles: string[];
  Processes: string[][];
}

/**
 * The agent allowlists option-free ps operands (agent/internal/agent/security.go
 * `validatePsArgs`), so any value beginning with a dash is rejected with 400
 * "Invalid ps_args". Empty means "let the agent choose": it tries -ef and falls
 * back to ps's own default, which is the only portable option across busybox and
 * procps images.
 */
const PS_PRESETS = [
  { label: 'Default', value: '' },
  { label: 'All processes (aux)', value: 'aux' },
  { label: 'Environment (e)', value: 'e' },
];

export const ContainerProcesses = ({
  containerId,
  agentId,
  containerState,
  onStartContainer
}: ContainerProcessesProps) => {
  const [titles, setTitles] = useState<string[]>([]);
  const [processes, setProcesses] = useState<string[][]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [psArgs, setPsArgs] = useState('');
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [refreshInterval] = useState(5000);
  const [copiedPid, setCopiedPid] = useState<string | null>(null);
  const [sortColumn, setSortColumn] = useState<number | null>(null);
  const [sortAsc, setSortAsc] = useState(true);

  // Process listing needs container.top. Show the agent's reason rather than a failed request.
  const topCap = useHostCapability(agentId, 'container.top');
  const topReason = topCap.supported ? undefined : (topCap.reason ?? 'Process listing is not supported by this host');

  const fetchProcesses = useCallback(async (isSilent = false) => {
    if (!agentId || !containerId) return;
    if (topReason) {
      setError(topReason);
      setLoading(false);
      return;
    }
    if (!isSilent) setRefreshing(true);
    setError(null);

    try {
      const { data } = await api.get<TopResponse>(
        `/agents/${agentId}/containers/${encodeURIComponent(containerId)}/top`,
        // An empty value must be omitted, not sent as "ps_args="; the agent
        // then picks -ef with a fallback, which is what works everywhere.
        { params: psArgs ? { ps_args: psArgs } : {} }
      );

      setTitles(data?.Titles || []);
      setProcesses(data?.Processes || []);
    } catch (err: any) {
      const raw = err.isUnsupported ? err.unsupportedReason : (err.response?.data?.error || err.response?.data || err.message || 'Failed to fetch processes');
      let errMsg = typeof raw === 'object' ? JSON.stringify(raw) : String(raw);
      if (err.response?.status === 400 && /ps_args/i.test(errMsg)) {
        errMsg = `${errMsg} — "${psArgs}" is not accepted. Pick "Default", or an option-free value such as "aux".`;
      }
      setError(errMsg);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [agentId, containerId, psArgs, topReason]);

  // Initial load and reload on psArgs change
  useEffect(() => {
    setLoading(true);
    fetchProcesses();
  }, [fetchProcesses]);

  // Auto-refresh interval
  useEffect(() => {
    if (!autoRefresh || containerState === 'exited' || containerState === 'stopped') return;

    const interval = setInterval(() => {
      fetchProcesses(true);
    }, refreshInterval);

    return () => clearInterval(interval);
  }, [autoRefresh, refreshInterval, fetchProcesses, containerState]);

  const handleCopyCommand = (cmd: string, pid: string) => {
    navigator.clipboard.writeText(cmd);
    setCopiedPid(pid);
    toast.success('Command copied to clipboard');
    setTimeout(() => setCopiedPid(null), 2000);
  };

  // Identify column indices for smart display
  const colIndices = useMemo(() => {
    const map: Record<string, number> = {};
    titles.forEach((t, i) => {
      const upper = t.toUpperCase();
      if (upper === 'UID' || upper === 'USER') map.user = i;
      else if (upper === 'PID') map.pid = i;
      else if (upper === 'PPID') map.ppid = i;
      else if (upper === 'C' || upper === '%CPU') map.cpu = i;
      else if (upper === '%MEM') map.mem = i;
      else if (upper === 'TIME') map.time = i;
      else if (upper === 'STIME' || upper === 'START') map.stime = i;
      else if (upper === 'CMD' || upper === 'COMMAND') map.cmd = i;
    });
    return map;
  }, [titles]);

  // Filtered and sorted processes
  const filteredProcesses = useMemo(() => {
    let list = processes;

    if (searchQuery.trim()) {
      const query = searchQuery.toLowerCase();
      list = list.filter(row => row.some(cell => cell.toLowerCase().includes(query)));
    }

    if (sortColumn !== null && sortColumn < titles.length) {
      list = [...list].sort((a, b) => {
        const valA = a[sortColumn] || '';
        const valB = b[sortColumn] || '';
        const numA = parseFloat(valA);
        const numB = parseFloat(valB);

        if (!isNaN(numA) && !isNaN(numB)) {
          return sortAsc ? numA - numB : numB - numA;
        }
        return sortAsc ? valA.localeCompare(valB) : valB.localeCompare(valA);
      });
    }

    return list;
  }, [processes, searchQuery, sortColumn, sortAsc, titles.length]);

  // Unique users
  const uniqueUsers = useMemo(() => {
    if (colIndices.user === undefined) return 0;
    const users = new Set(processes.map(p => p[colIndices.user]));
    return users.size;
  }, [processes, colIndices.user]);

  const handleSort = (index: number) => {
    if (sortColumn === index) {
      setSortAsc(!sortAsc);
    } else {
      setSortColumn(index);
      setSortAsc(true);
    }
  };

  if (containerState === 'exited' || containerState === 'stopped') {
    return (
      <GlassCard className="p-12 text-center flex flex-col items-center justify-center min-h-[350px]">
        <div className="p-4 rounded-full bg-elevated dark:bg-surface/5 border border-border text-ink-muted mb-4">
          <CommandLineIcon className="w-10 h-10" />
        </div>
        <h3 className="text-xl font-bold text-ink mb-2">Container is not running</h3>
        <p className="text-sm text-ink-muted max-w-md mb-6">
          Processes are only available while the container is actively running. Start the container to inspect live processes.
        </p>
        {onStartContainer && (
          <button
            onClick={onStartContainer}
            className="inline-flex items-center gap-2 px-5 py-2.5 rounded-xl bg-copper hover:bg-copper-strong text-copper-on font-medium shadow-lg shadow-copper/25 transition-all"
          >
            <PlayIcon className="w-5 h-5" />
            Start Container
          </button>
        )}
      </GlassCard>
    );
  }

  return (
    <div className="space-y-6">
      {/* Top Controls Card */}
      <GlassCard className="p-5">
        <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-4">
          {/* Header & Stats */}
          <div className="flex items-center space-x-3">
            <div className="p-2.5 bg-info/10 border border-info/20 rounded-xl text-info">
              <CommandLineIcon className="w-6 h-6" />
            </div>
            <div>
              <div className="flex items-center gap-2.5">
                <h3 className="text-lg font-bold text-ink tracking-tight">Running Processes</h3>
                <span className="px-2.5 py-0.5 rounded-full text-xs font-semibold bg-info/10 text-info border border-info/30 dark:border-info/20">
                  {processes.length} {processes.length === 1 ? 'Process' : 'Processes'}
                </span>
                {uniqueUsers > 0 && (
                  <span className="hidden sm:inline-flex items-center gap-1 px-2.5 py-0.5 rounded-full text-xs font-medium bg-elevated text-ink border border-border">
                    <UserIcon className="w-3 h-3" />
                    {uniqueUsers} {uniqueUsers === 1 ? 'User' : 'Users'}
                  </span>
                )}
              </div>
              <p className="text-xs text-ink-muted mt-0.5">Live process tree inspection inside container namespace</p>
            </div>
          </div>

          {/* Action Tools */}
          <div className="flex flex-wrap items-center gap-3">
            {/* Search Filter */}
            <div className="relative flex-1 sm:w-64">
              <MagnifyingGlassIcon className="w-4 h-4 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2" />
              <input
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="Filter PID, user, cmd..."
                className="w-full pl-9 pr-3 py-1.5 text-xs bg-surface/50 border border-border rounded-lg text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice/50"
              />
            </div>

            {/* PS Arguments Preset */}
            <div className="flex items-center gap-1.5">
              <FunnelIcon className="w-4 h-4 text-ink-muted hidden sm:block" />
              <select
                value={psArgs}
                onChange={(e) => setPsArgs(e.target.value)}
                className="text-xs bg-surface/50 border border-border rounded-lg px-2.5 py-1.5 text-ink focus:outline-none focus:ring-2 focus:ring-ice/50"
                title='Arguments passed to ps inside the container. The agent only accepts option-free values such as "aux".'
              >
                {PS_PRESETS.map((p) => (
                  <option key={p.value} value={p.value}>
                    {p.label}
                  </option>
                ))}
              </select>
            </div>

            {/* Auto-Refresh Toggle */}
            <button
              onClick={() => setAutoRefresh(!autoRefresh)}
              className={clsx(
                "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
                autoRefresh
                  ? "bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20"
                  : "bg-elevated text-ink-muted border-border"
              )}
              title={autoRefresh ? "Auto-refreshing every 5s" : "Auto-refresh paused"}
            >
              <span className={clsx("w-2 h-2 rounded-full", autoRefresh ? "bg-healthy animate-ping" : "bg-elevated")} />
              <span>{autoRefresh ? 'Live' : 'Paused'}</span>
            </button>

            {/* Manual Refresh */}
            <button
              onClick={() => fetchProcesses(false)}
              disabled={refreshing}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium bg-elevated hover:bg-border text-ink border border-border transition-colors disabled:opacity-50"
              title="Refresh processes"
            >
              <ArrowPathIcon className={clsx("w-3.5 h-3.5", refreshing && "animate-spin text-info")} />
              <span>Refresh</span>
            </button>
          </div>
        </div>
      </GlassCard>

      {/* Error State */}
      {error && (
        <div className="p-4 rounded-xl bg-critical/10 border border-critical/20 text-critical text-sm flex items-center justify-between">
          <span>Failed to inspect processes: {error}</span>
          <button
            onClick={() => fetchProcesses(false)}
            className="text-xs font-semibold text-ice underline decoration-ice/40 underline-offset-2 hover:no-underline ml-4"
          >
            Retry
          </button>
        </div>
      )}

      {/* Loading Skeleton */}
      {loading && !error && (
        <GlassCard className="p-8 text-center space-y-4">
          <div className="w-8 h-8 border-2 border-info/30 border-t-info rounded-full animate-spin mx-auto" />
          <p className="text-sm text-ink-muted font-mono animate-pulse">Inspecting container processes...</p>
        </GlassCard>
      )}

      {/* Processes Table */}
      {!loading && !error && (
        <GlassCard className="p-0 overflow-hidden shadow-xl border border-border">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs text-ink">
              <thead className="bg-elevated/90 text-ink border-b border-border backdrop-blur-sm sticky top-0 uppercase font-semibold tracking-wider text-[11px]">
                <tr>
                  {titles.map((title, idx) => (
                    <th
                      key={idx}
                      onClick={() => handleSort(idx)}
                      className={clsx(
                        "px-4 py-3 cursor-pointer hover:bg-elevated/60 dark:hover:bg-surface/5 transition-colors select-none",
                        idx === colIndices.cmd ? "min-w-[300px]" : "whitespace-nowrap"
                      )}
                    >
                      <div className="flex items-center gap-1.5">
                        <span>{title}</span>
                        {sortColumn === idx && (
                          <span className="text-info font-bold">{sortAsc ? '↑' : '↓'}</span>
                        )}
                      </div>
                    </th>
                  ))}
                  <th className="px-4 py-3 text-right">Actions</th>
                </tr>
              </thead>

              <tbody className="divide-y divide-border dark:divide-white/5 font-mono">
                {filteredProcesses.length === 0 ? (
                  <tr>
                    <td colSpan={titles.length + 1} className="px-6 py-12 text-center text-ink-muted">
                      {searchQuery ? `No processes matching "${searchQuery}"` : 'No running processes found in container'}
                    </td>
                  </tr>
                ) : (
                  filteredProcesses.map((proc, rowIdx) => {
                    const pid = colIndices.pid !== undefined ? proc[colIndices.pid] : String(rowIdx);
                    const isPidOne = pid === '1';
                    const cmd = colIndices.cmd !== undefined ? proc[colIndices.cmd] : proc[proc.length - 1] || '';
                    const user = colIndices.user !== undefined ? proc[colIndices.user] : '';
                    const isRoot = user === 'root' || user === '0';

                    return (
                      <tr 
                        key={rowIdx}
                        className={clsx(
                          "transition-colors group",
                          isPidOne 
                            ? "bg-info/5 hover:bg-info/10" 
                            : "hover:bg-elevated dark:hover:bg-surface/[0.03]"
                        )}
                      >
                        {proc.map((val, cellIdx) => {
                          const isCmd = cellIdx === colIndices.cmd;
                          const isPid = cellIdx === colIndices.pid;
                          const isUser = cellIdx === colIndices.user;

                          return (
                            <td 
                              key={cellIdx} 
                              className={clsx(
                                "px-4 py-3 align-middle",
                                isCmd ? "font-mono text-ink text-ink max-w-xl" : "whitespace-nowrap"
                              )}
                            >
                              {isPid && (
                                <div className="flex items-center gap-2">
                                  <span className="font-bold text-ink">{val}</span>
                                  {isPidOne && (
                                    <span className="px-1.5 py-0.5 rounded text-[10px] font-sans font-semibold bg-info/10 dark:bg-info/20 text-info border border-info/30">
                                      init (PID 1)
                                    </span>
                                  )}
                                </div>
                              )}

                              {isUser && (
                                <span className={clsx(
                                  "px-2 py-0.5 rounded text-[11px] font-sans font-medium border",
                                  isRoot 
                                    ? "bg-warning/10 text-warning border-warning/30 dark:border-warning/20" 
                                    : "bg-elevated text-ink border-border"
                                )}>
                                  {val}
                                </span>
                              )}

                              {isCmd && (
                                <div className="flex items-center justify-between gap-3 group/cmd">
                                  <span className="truncate block font-mono text-xs text-ink" title={val}>
                                    {val}
                                  </span>
                                </div>
                              )}

                              {!isPid && !isUser && !isCmd && (
                                <span className="text-ink-muted">{val || '-'}</span>
                              )}
                            </td>
                          );
                        })}

                        {/* Action Column */}
                        <td className="px-4 py-3 text-right whitespace-nowrap">
                          <button
                            onClick={() => handleCopyCommand(cmd, pid)}
                            className="p-1.5 rounded-lg text-ink-muted hover:text-info/85 dark:hover:text-info/85 hover:bg-elevated dark:hover:bg-surface/10 transition-colors"
                            title="Copy command line"
                          >
                            {copiedPid === pid ? (
                              <CheckIcon className="w-4 h-4 text-healthy" />
                            ) : (
                              <ClipboardDocumentIcon className="w-4 h-4" />
                            )}
                          </button>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          {/* Table Footer Stats */}
          <div className="px-4 py-3 bg-surface/60 border-t border-border dark:border-white/5 flex flex-col sm:flex-row items-center justify-between text-xs text-ink-muted gap-2">
            <div>
              Showing <span className="font-semibold text-ink">{filteredProcesses.length}</span> of{' '}
              <span className="font-semibold text-ink">{processes.length}</span> total processes
            </div>
            <div className="flex items-center gap-3 font-mono text-[11px]">
              <span>PS Args: <strong className="text-info">{psArgs || 'default'}</strong></span>
              <span>•</span>
              <span>Refreshed: {new Date().toLocaleTimeString()}</span>
            </div>
          </div>
        </GlassCard>
      )}
    </div>
  );
};
