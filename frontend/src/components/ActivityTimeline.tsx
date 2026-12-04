import React, { useState, useEffect, useCallback } from 'react';
import { 
  BoltIcon, 
  ArrowPathIcon, 
  MagnifyingGlassIcon, 
  ExclamationTriangleIcon,
  XCircleIcon,
  CheckCircleIcon,
  UserIcon,
  CommandLineIcon,
  CpuChipIcon,
  ClockIcon,
  EyeIcon,
  XMarkIcon,
  LockClosedIcon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import { GlassCard } from './ui/GlassCard';
import type { Activity } from '../types/activity';
import clsx from 'clsx';
import { Link } from 'react-router-dom';
import { accessNotice, isAccessBlocked, resolveAccessState, type AccessState } from '../utils/accessState';

interface ActivityTimelineProps {
  agentId?: string;
  targetName?: string;
  compact?: boolean;
}

const formatActivityTime = (rawTs: string | Date) => {
  const d = new Date(rawTs);
  const dateObj = (isNaN(d.getTime()) || d.getFullYear() > 2050 || d.getFullYear() < 2000) ? new Date() : d;
  return {
    time: dateObj.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }),
    date: dateObj.toLocaleDateString([], { year: 'numeric', month: 'numeric', day: 'numeric' }),
    full: dateObj.toLocaleString(),
  };
};

export const ActivityTimeline: React.FC<ActivityTimelineProps> = ({
  agentId,
  targetName,
  compact = false
}) => {
  const [activities, setActivities] = useState<Activity[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [selectedSeverity, setSelectedSeverity] = useState<string>('all');
  const [selectedType] = useState<string>('all');
  const [selectedAction, setSelectedAction] = useState<string>('all');
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [page, setPage] = useState(1);
  const [limit] = useState(compact ? 15 : 40);
  const [inspectActivity, setInspectActivity] = useState<Activity | null>(null);
  // 'ok' until a fetch proves the trail is unreachable for this caller.
  const [accessState, setAccessState] = useState<AccessState>('ok');
  const accessBlocked = isAccessBlocked(accessState);
  const accessNoticeData = accessNotice(accessState);

  const fetchActivities = useCallback(async (isSilent = false) => {
    if (!isSilent) setRefreshing(true);
    try {
      const params: Record<string, any> = {
        page,
        limit,
      };
      if (agentId && agentId !== 'all') params.agent_id = agentId;
      if (targetName) params.target_name = targetName;
      if (selectedSeverity !== 'all') params.severity = selectedSeverity;
      if (selectedType !== 'all') params.type = selectedType;
      if (selectedAction !== 'all') params.action = selectedAction;
      if (searchQuery.trim()) params.search = searchQuery.trim();

      const { data } = await api.get<{ activities: Activity[]; total: number }>('/activities', { params });
      setActivities(data?.activities || []);
      setTotal(data?.total || 0);
      setAccessState('ok');
    } catch (err) {
      const state = resolveAccessState(err);
      // A denied trail is not an empty trail: say so instead of showing "no records".
      setAccessState(state);
      if (!isAccessBlocked(state)) {
        console.error('Failed to fetch activities:', err);
      } else {
        setActivities([]);
        setTotal(0);
      }
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, [agentId, targetName, selectedSeverity, selectedType, selectedAction, searchQuery, page, limit]);

  useEffect(() => {
    setLoading(true);
    fetchActivities();
  }, [fetchActivities]);

  useEffect(() => {
    if (!autoRefresh || accessBlocked) return;
    const interval = setInterval(() => {
      fetchActivities(true);
    }, 6000);
    return () => clearInterval(interval);
  }, [autoRefresh, accessBlocked, fetchActivities]);

  const getSeverityBadge = (severity: string) => {
    switch (severity) {
      case 'critical':
        return {
          badge: 'bg-critical/10 text-critical border-critical/30',
          dot: 'bg-critical animate-ping',
          icon: <XCircleIcon className="w-4 h-4 text-critical" />
        };
      case 'error':
        return {
          badge: 'bg-critical/10 text-critical border-critical/30',
          dot: 'bg-critical',
          icon: <ExclamationTriangleIcon className="w-4 h-4 text-critical" />
        };
      case 'warning':
        return {
          badge: 'bg-warning/10 text-warning border-warning/30',
          dot: 'bg-warning',
          icon: <ExclamationTriangleIcon className="w-4 h-4 text-warning" />
        };
      default:
        return {
          badge: 'bg-healthy/10 text-healthy border-healthy/30',
          dot: 'bg-healthy',
          icon: <CheckCircleIcon className="w-4 h-4 text-healthy" />
        };
    }
  };

  const getActorBadge = (actor: string, actorType: string) => {
    if (actorType === 'user' || actor.startsWith('user:')) {
      const email = actor.replace(/^user:/, '');
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium bg-copper/10 text-copper border border-copper/30 dark:border-copper/20" title={`User action by ${email}`}>
          <UserIcon className="w-3 h-3 text-copper" />
          <span>{email}</span>
        </span>
      );
    }
    if (actor === 'system:oom-killer') {
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-bold bg-critical/10 dark:bg-critical/20 text-critical border border-critical/30 dark:border-critical/40 animate-pulse" title="Linux Kernel Out of Memory Killer">
          <CpuChipIcon className="w-3 h-3 text-critical" />
          <span>Kernel OOM Killer</span>
        </span>
      );
    }
    if (actorType === 'external' || actor.includes('external')) {
      return (
        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium bg-warning/10 text-warning border border-warning/30 dark:border-warning/20" title="Triggered outside Conman (Host CLI, Script, Docker Engine, etc.)">
          <CommandLineIcon className="w-3 h-3 text-warning" />
          <span>Host CLI / External</span>
        </span>
      );
    }
    return (
      <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-medium bg-elevated text-ink border border-border" title="Docker Engine / Daemon">
        <CpuChipIcon className="w-3 h-3 text-ink-muted" />
        <span>Docker Engine</span>
      </span>
    );
  };

  const formatAction = (action: string) => {
    switch (action) {
      case 'oom_killed':
        return <span className="text-critical font-bold">OOM KILLED</span>;
      case 'crashed':
        return <span className="text-critical font-bold">CRASHED</span>;
      case 'stopped':
        return <span className="text-ink-muted font-medium">STOPPED</span>;
      case 'started':
        return <span className="text-healthy font-medium">STARTED</span>;
      case 'restarted':
        return <span className="text-info font-medium">RESTARTED</span>;
      case 'unhealthy':
        return <span className="text-warning font-bold">UNHEALTHY</span>;
      case 'healthy':
        return <span className="text-healthy font-medium">HEALTHY</span>;
      case 'deleted':
        return <span className="text-critical font-medium">REMOVED</span>;
      case 'created':
        return <span className="text-info font-medium">CREATED</span>;
      default:
        return <span className="uppercase font-medium text-ink">{action}</span>;
    }
  };

  return (
    <div className="space-y-4">
      {/* Controls & Search */}
      <GlassCard className="p-4">
        <div className="flex flex-col md:flex-row md:items-center justify-between gap-3">
          {/* Search */}
          <div className="relative flex-1">
            <MagnifyingGlassIcon className="w-4 h-4 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2" />
            <input
              type="text"
              value={searchQuery}
              onChange={(e) => { setSearchQuery(e.target.value); setPage(1); }}
              placeholder="Search container, user, crash exit code, details..."
              className="w-full pl-9 pr-3 py-1.5 text-xs bg-surface/50 border border-border rounded-lg text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice/50"
            />
          </div>

          {/* Quick Filters */}
          <div className="flex flex-wrap items-center gap-2">
            {/* Severity Filter */}
            <select
              value={selectedSeverity}
              onChange={(e) => { setSelectedSeverity(e.target.value); setPage(1); }}
              className="text-xs bg-surface/50 border border-border rounded-lg px-2.5 py-1.5 text-ink focus:outline-none focus:ring-2 focus:ring-ice/50"
            >
              <option value="all">All Severities</option>
              <option value="critical">🚨 Critical (OOM)</option>
              <option value="error">❌ Errors (Crashes)</option>
              <option value="warning">⚠️ Warnings</option>
              <option value="info">ℹ️ Info</option>
            </select>

            {/* Action Filter */}
            <select
              value={selectedAction}
              onChange={(e) => { setSelectedAction(e.target.value); setPage(1); }}
              className="text-xs bg-surface/50 border border-border rounded-lg px-2.5 py-1.5 text-ink focus:outline-none focus:ring-2 focus:ring-ice/50"
            >
              <option value="all">All Actions</option>
              <option value="oom_killed">OOM Killed</option>
              <option value="crashed">Crashed</option>
              <option value="stopped">Stopped</option>
              <option value="started">Started</option>
              <option value="restarted">Restarted</option>
              <option value="unhealthy">Unhealthy</option>
              <option value="deleted">Removed</option>
            </select>

            {/* Auto-Refresh Toggle */}
            <button
              onClick={() => setAutoRefresh(!autoRefresh)}
              className={clsx(
                "inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg text-xs font-medium border transition-colors",
                autoRefresh && !accessBlocked
                  ? "bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20"
                  : "bg-elevated text-ink-muted border-border"
              )}
              title={accessBlocked ? "Live updates stopped — activity history is not accessible" : (autoRefresh ? "Auto-refreshing every 6s" : "Auto-refresh paused")}
            >
              <span className={clsx("w-2 h-2 rounded-full", autoRefresh && !accessBlocked ? "bg-healthy animate-ping" : "bg-elevated")} />
              <span>{autoRefresh && !accessBlocked ? 'Live' : 'Paused'}</span>
            </button>

            {/* Manual Refresh */}
            <button
              onClick={() => fetchActivities(false)}
              disabled={refreshing}
              className="p-1.5 rounded-lg bg-elevated hover:bg-border text-ink border border-border transition-colors disabled:opacity-50"
              title="Refresh activity log"
            >
              <ArrowPathIcon className={clsx("w-4 h-4", refreshing && "animate-spin text-info")} />
            </button>
          </div>
        </div>
      </GlassCard>

      {/* Loading Skeleton */}
      {loading && (
        <GlassCard className="p-8 text-center space-y-4">
          <div className="w-8 h-8 border-2 border-info/30 border-t-info rounded-full animate-spin mx-auto" />
          <p className="text-sm text-ink-muted font-mono animate-pulse">Loading system activity history...</p>
        </GlassCard>
      )}

      {/* Restricted / license-gated trail — distinct from "no records" */}
      {!loading && accessNoticeData && (
        <GlassCard className="p-8 text-center space-y-3">
          <div className="mx-auto w-11 h-11 rounded-xl flex items-center justify-center bg-warning/10 border border-warning/30 dark:border-warning/20 text-warning">
            <LockClosedIcon className="w-5 h-5" />
          </div>
          <p className="text-sm font-semibold text-ink">{accessNoticeData.title}</p>
          <p className="text-xs text-ink-muted max-w-lg mx-auto leading-relaxed">{accessNoticeData.detail}</p>
          <p className="text-[11px] text-ink-muted font-mono">Live updates paused for this view</p>
        </GlassCard>
      )}

      {/* Activity Table / List */}
      {!loading && !accessNoticeData && (
        <GlassCard className="p-0 overflow-hidden shadow-xl border border-border">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs text-ink">
              <thead className="bg-elevated/90 text-ink border-b border-border uppercase font-semibold tracking-wider text-[11px] sticky top-0">
                <tr>
                  <th className="px-4 py-3">Time</th>
                  <th className="px-4 py-3">Severity / Action</th>
                  <th className="px-4 py-3">Target</th>
                  <th className="px-4 py-3">Actor / Initiator</th>
                  <th className="px-4 py-3 min-w-[280px]">Details & Reason</th>
                  <th className="px-4 py-3 text-right">Inspect</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border dark:divide-white/5">
                {activities.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-6 py-12 text-center text-ink-muted">
                      No activity records matching filter criteria
                    </td>
                  </tr>
                ) : (
                  activities.map((act) => {
                    const sev = getSeverityBadge(act.severity);
                    const isOom = act.action === 'oom_killed';
                    const isCrash = act.action === 'crashed';

                    return (
                      <tr 
                        key={act.ID}
                        className={clsx(
                          "transition-colors hover:bg-elevated dark:hover:bg-surface/[0.03]",
                          isOom && "bg-critical/5 hover:bg-critical/10",
                          isCrash && "bg-critical/5 hover:bg-critical/10"
                        )}
                      >
                        {/* Time */}
                        <td className="px-4 py-3 whitespace-nowrap font-mono text-[11px] text-ink-muted">
                          {(() => {
                            const formatted = formatActivityTime(act.timestamp);
                            return (
                              <>
                                <div className="flex items-center gap-1.5">
                                  <ClockIcon className="w-3.5 h-3.5 text-ink-muted" />
                                  <span title={formatted.full}>
                                    {formatted.time}
                                  </span>
                                </div>
                                <span className="text-[10px] text-ink-muted block mt-0.5">
                                  {formatted.date}
                                </span>
                              </>
                            );
                          })()}
                        </td>

                        {/* Severity & Action */}
                        <td className="px-4 py-3 whitespace-nowrap">
                          <div className="flex items-center gap-2">
                            <span className={clsx("px-2 py-0.5 rounded-full text-[10px] font-semibold border flex items-center gap-1", sev.badge)}>
                              {sev.icon}
                              <span>{formatAction(act.action)}</span>
                            </span>
                          </div>
                        </td>

                        {/* Target Entity */}
                        <td className="px-4 py-3 whitespace-nowrap">
                          <div className="flex items-center gap-1.5">
                            {act.type === 'container' && (
                              <Link 
                                to={`/containers/${act.target_id || act.target_name}`}
                                className="font-semibold text-ink hover:text-info/85 dark:hover:text-info/85 transition-colors"
                              >
                                {act.target_name || act.target_id || '<unnamed>'}
                              </Link>
                            )}
                            {act.type === 'image' && (
                              <Link 
                                to={`/images/${encodeURIComponent(act.target_id)}`}
                                className="font-semibold text-ink hover:text-info/85 dark:hover:text-info/85 transition-colors"
                              >
                                {act.target_name || act.target_id}
                              </Link>
                            )}
                            {act.type !== 'container' && act.type !== 'image' && (
                              <span className="font-semibold text-ink">
                                {act.target_name || act.target_id}
                              </span>
                            )}
                            <span className="text-[10px] uppercase font-mono px-1 py-0.5 rounded bg-elevated text-ink-muted border border-border">
                              {act.type}
                            </span>
                          </div>
                          {act.agent_name && (
                            <span className="text-[10px] text-ink-muted block mt-0.5">
                              Host: {act.agent_name}
                            </span>
                          )}
                        </td>

                        {/* Actor / Initiator */}
                        <td className="px-4 py-3 whitespace-nowrap">
                          {getActorBadge(act.actor, act.actor_type)}
                        </td>

                        {/* Details & Exit Code */}
                        <td className="px-4 py-3">
                          <div className="flex items-start gap-2 flex-wrap">
                            <span className="text-ink font-medium">
                              {act.details}
                            </span>
                            {act.exit_code && (
                              <span className={clsx(
                                "px-1.5 py-0.5 rounded text-[10px] font-mono font-semibold border",
                                act.exit_code === '0' 
                                  ? "bg-elevated text-ink-muted border-border" 
                                  : "bg-critical/10 dark:bg-critical/20 text-critical border-critical/30"
                              )}>
                                Exit {act.exit_code}
                              </span>
                            )}
                            {act.reason && (
                              <span className="text-[10px] text-ink-muted italic block">
                                ({act.reason})
                              </span>
                            )}
                          </div>
                        </td>

                        {/* Action Column */}
                        <td className="px-4 py-3 text-right whitespace-nowrap">
                          <button
                            onClick={() => setInspectActivity(act)}
                            className="p-1 rounded hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-info/85 dark:hover:text-info/85 transition-colors"
                            title="Inspect event metadata"
                          >
                            <EyeIcon className="w-4 h-4" />
                          </button>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          {/* Footer Pagination */}
          <div className="px-4 py-3 bg-surface/60 border-t border-border dark:border-white/5 flex items-center justify-between text-xs text-ink-muted">
            <div>
              Showing <span className="font-semibold text-ink">{activities.length}</span> of{' '}
              <span className="font-semibold text-ink">{total}</span> events
            </div>
            <div className="flex items-center gap-2">
              <button
                onClick={() => setPage(Math.max(1, page - 1))}
                disabled={page <= 1}
                className="px-2.5 py-1 rounded bg-elevated border border-border disabled:opacity-40"
              >
                Previous
              </button>
              <span className="font-mono text-[11px]">Page {page}</span>
              <button
                onClick={() => setPage(page + 1)}
                disabled={activities.length < limit}
                className="px-2.5 py-1 rounded bg-elevated border border-border disabled:opacity-40"
              >
                Next
              </button>
            </div>
          </div>
        </GlassCard>
      )}

      {/* Inspect Modal */}
      {inspectActivity && (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-scrim/60 backdrop-blur-sm animate-fadeIn">
          <div className="w-full max-w-xl bg-surface border border-border rounded-2xl shadow-2xl overflow-hidden animate-scaleUp">
            <div className="flex items-center justify-between p-4 border-b border-border bg-elevated/50">
              <div className="flex items-center space-x-2">
                <BoltIcon className="w-5 h-5 text-info" />
                <h3 className="font-bold text-ink">Activity Event #{inspectActivity.ID}</h3>
              </div>
              <button
                onClick={() => setInspectActivity(null)}
                className="p-1 rounded-lg text-ink-muted"
              >
                <XMarkIcon className="w-5 h-5" />
              </button>
            </div>

            <div className="p-5 space-y-4 text-xs font-mono max-h-[70vh] overflow-y-auto">
              <div className="grid grid-cols-2 gap-3 text-ink-muted font-sans">
                <div>
                  <span className="text-ink-muted block text-[10px] uppercase">Action</span>
                  <span className="font-semibold text-ink text-sm">{inspectActivity.action}</span>
                </div>
                <div>
                  <span className="text-ink-muted block text-[10px] uppercase">Severity</span>
                  <span className="font-semibold text-ink">{inspectActivity.severity}</span>
                </div>
                <div>
                  <span className="text-ink-muted block text-[10px] uppercase">Target Entity</span>
                  <span className="font-semibold text-ink">{inspectActivity.target_name} ({inspectActivity.type})</span>
                </div>
                <div>
                  <span className="text-ink-muted block text-[10px] uppercase">Actor</span>
                  <span className="font-semibold text-ink">{inspectActivity.actor}</span>
                </div>
                <div className="col-span-2">
                  <span className="text-ink-muted block text-[10px] uppercase">Details</span>
                  <span className="text-ink font-medium">{inspectActivity.details}</span>
                </div>
                {inspectActivity.reason && (
                  <div className="col-span-2">
                    <span className="text-ink-muted block text-[10px] uppercase">Reason</span>
                    <span className="text-critical font-semibold">{inspectActivity.reason}</span>
                  </div>
                )}
              </div>

              <div>
                <span className="text-ink-muted block text-[10px] uppercase font-sans mb-1">Timestamp</span>
                <div className="p-2.5 rounded-lg bg-elevated border border-border dark:border-white/5 text-ink">
                  {formatActivityTime(inspectActivity.timestamp).full}
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
