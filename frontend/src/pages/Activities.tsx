import { useState, useEffect } from 'react';
import { 
  BoltIcon, 
  CpuChipIcon, 
  ExclamationTriangleIcon, 
  LockClosedIcon, 
  UserIcon, 
  ServerStackIcon 
} from '@heroicons/react/24/outline';
import api from '../services/api';
import { GlassCard } from '../components/ui/GlassCard';
import { ActivityTimeline } from '../components/ActivityTimeline';
import { useHost } from '../contexts/HostContext';
import type { ActivityStats } from '../types/activity';
import { accessNotice, isAccessBlocked, resolveAccessState, type AccessState } from '../utils/accessState';
import { SkeletonBar } from '../components/ui/Skeleton';

export const Activities = () => {
  const { currentHost, hosts } = useHost();
  const [selectedHostId, setSelectedHostId] = useState<string>('all');
  const [stats, setStats] = useState<ActivityStats>({
    total_24h: 0,
    oom_kills: 0,
    crashes: 0,
    user_actions: 0
  });
  const [accessState, setAccessState] = useState<AccessState>('ok');
  const accessBlocked = isAccessBlocked(accessState);
  const accessNoticeData = accessNotice(accessState);
  // The stats start at zero, and "0 OOM kills" is exactly as loud as a real
  // clean day. Track whether the first response landed so the cards can show
  // "unknown" instead of a confident, wrong zero. The 10s poller deliberately
  // does not reset this: once numbers are on screen they should stay.
  const [statsLoaded, setStatsLoaded] = useState(false);

  useEffect(() => {
    if (currentHost) {
      setSelectedHostId(currentHost.id);
    }
  }, [currentHost]);

  const fetchStats = async () => {
    try {
      const params: Record<string, string> = {};
      if (selectedHostId !== 'all') {
        params.agent_id = selectedHostId;
      }
      const { data } = await api.get<ActivityStats>('/activities/stats', { params });
      if (data) setStats(data);
      setStatsLoaded(true);
      setAccessState('ok');
    } catch (err) {
      const state = resolveAccessState(err);
      setAccessState(state);
      if (!isAccessBlocked(state)) {
        console.error('Failed to fetch activity stats:', err);
      }
    }
  };

  useEffect(() => {
    // A denied stats call must not be re-tried every 10s.
    if (accessBlocked) return;
    // Switching hosts makes the current numbers wrong for the new selection;
    // show "unknown" until that host's stats land. This runs only on
    // selection change, not on the 10s poll, so loaded numbers don't blink.
    setStatsLoaded(false);
    fetchStats();
    const interval = setInterval(fetchStats, 10000);
    return () => clearInterval(interval);
  }, [selectedHostId, accessBlocked]);

  return (
    <div className="space-y-6 max-w-7xl mx-auto pb-16">
      {/* Hero Header */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-3">
            <div className="p-2.5 bg-gradient-to-tr from-warning to-critical rounded-xl text-on-accent shadow-lg shadow-warning/20">
              <BoltIcon className="w-6 h-6" />
            </div>
            <div>
              <h1 className="text-2xl font-bold tracking-tight text-ink flex items-center gap-2">
                System Activity & Audit Log
              </h1>
              <p className="text-xs text-ink-muted">
                Live full-system event tracking: container crashes, OOM killer terminations, host CLI changes, and user audits
              </p>
            </div>
          </div>
        </div>

        {/* Host Filter */}
        <div className="flex items-center gap-2">
          <ServerStackIcon className="w-4 h-4 text-ink-muted" />
          <select
            value={selectedHostId}
            onChange={(e) => setSelectedHostId(e.target.value)}
            className="text-xs bg-surface border border-border rounded-lg px-3 py-2 text-ink font-medium focus:outline-none focus:ring-2 focus:ring-ice"
          >
            <option value="all">All Hosts / Agents ({hosts.length})</option>
            {hosts.map((h) => (
              <option key={h.id} value={h.id}>
                {h.name} ({h.status})
              </option>
            ))}
          </select>
        </div>
      </div>

      {/* KPI Stats Cards — replaced by the access notice when /activities/stats is denied */}
      {accessNoticeData ? (
        <GlassCard className="p-6 flex items-start gap-3">
          <div className="shrink-0 p-2.5 bg-warning/10 text-warning rounded-xl border border-warning/30 dark:border-warning/20">
            <LockClosedIcon className="w-5 h-5" />
          </div>
          <div>
            <p className="text-sm font-semibold text-ink">{accessNoticeData.title}</p>
            <p className="text-xs text-ink-muted mt-1 leading-relaxed max-w-2xl">{accessNoticeData.detail}</p>
          </div>
        </GlassCard>
      ) : (
      <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
        {/* Total Events */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <span className="text-xs font-semibold text-ink-muted uppercase tracking-wider">Total Events (24h)</span>
            <div className="text-2xl font-bold text-ink mt-1">
              {statsLoaded ? stats.total_24h.toLocaleString() : <SkeletonBar className="h-7 w-20" label="Loading event count" />}
            </div>
          </div>
          <div className="p-3 bg-info/10 text-info rounded-xl border border-info/30 dark:border-info/20">
            <BoltIcon className="w-5 h-5" />
          </div>
        </GlassCard>

        {/* OOM Kills */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <span className="text-xs font-semibold text-ink-muted uppercase tracking-wider">OOM Killed (24h)</span>
            <div className="text-2xl font-bold text-critical mt-1 flex items-center gap-2">
              {statsLoaded ? (
                <span>{stats.oom_kills}</span>
              ) : (
                <SkeletonBar className="h-7 w-8" label="Loading OOM kill count" />
              )}
              {statsLoaded && stats.oom_kills > 0 && (
                <span className="text-[11px] font-medium px-2 py-0.5 rounded-full bg-critical/10 dark:bg-critical/20 text-critical">
                  Critical
                </span>
              )}
            </div>
          </div>
          <div className="p-3 bg-critical/10 text-critical rounded-xl border border-critical/30 dark:border-critical/20">
            <CpuChipIcon className="w-5 h-5" />
          </div>
        </GlassCard>

        {/* Crashes */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <span className="text-xs font-semibold text-ink-muted uppercase tracking-wider">Container Crashes</span>
            <div className="text-2xl font-bold text-warning mt-1">
              {statsLoaded ? stats.crashes : <SkeletonBar className="h-7 w-8" label="Loading crash count" />}
            </div>
          </div>
          <div className="p-3 bg-warning/10 text-warning rounded-xl border border-warning/30 dark:border-warning/20">
            <ExclamationTriangleIcon className="w-5 h-5" />
          </div>
        </GlassCard>

        {/* User Actions */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <span className="text-xs font-semibold text-ink-muted uppercase tracking-wider">User UI Actions</span>
            <div className="text-2xl font-bold text-copper mt-1">
              {statsLoaded ? stats.user_actions : <SkeletonBar className="h-7 w-8" label="Loading action count" />}
            </div>
          </div>
          <div className="p-3 bg-copper/10 text-copper rounded-xl border border-copper/30 dark:border-copper/20">
            <UserIcon className="w-5 h-5" />
          </div>
        </GlassCard>
      </div>
      )}

      {/* Main Activity Timeline Feed */}
      <ActivityTimeline agentId={selectedHostId} />
    </div>
  );
};
export default Activities;
