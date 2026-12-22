import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  BoltIcon,
  ClipboardDocumentListIcon,
  ExclamationTriangleIcon,
  LockClosedIcon,
  MagnifyingGlassIcon,
  ServerStackIcon,
  UserGroupIcon,
} from '@heroicons/react/24/outline';
import { GlassCard } from '../components/ui/GlassCard';
import { ActivityTimeline } from '../components/ActivityTimeline';
import { useHost } from '../contexts/HostContext';
import api from '../services/api';
import type { Activity, ActivityStats } from '../types/activity';
import { formatAgo } from '../lib/scopes';
import { controlBase, quietAction, sectionLabel } from '../lib/ui';
import { downloadBlob, safeFilenamePart } from '../utils/csv';
import clsx from 'clsx';
import { SkeletonBar } from '../components/ui/Skeleton';
import { accessNotice, isAccessBlocked, resolveAccessState, type AccessState } from '../utils/accessState';

/**
 * Activity and audit feed.
 *
 * The four KPI tiles come from GET /api/v1/activities/stats, which only accepts
 * an `agent_id` filter — so that filter is the one control rendered above the
 * tiles, and it is applied to every request the page makes.
 *
 * Below them sits a "who is doing what" summary built from page 1 of
 * GET /api/v1/activities, i.e. the same newest-first window the feed opens on.
 * Actor, workload type and severity are tallied from the rows that were actually
 * returned rather than from a hard-coded vocabulary, so the summary can never
 * offer an actor the backend has not reported. Actor and workload type narrow
 * that summary; the feed below keeps its own search, severity and action
 * controls, and its search matches actor too. `aria-live="polite"` on the
 * summary is honest: the page polls every 10 seconds and the summary refetches
 * with it.
 */

/** Rows the summary is derived from — the newest page the feed opens on. */
const SNAPSHOT_LIMIT = 100;
/** The feed polls on this interval, so the summary refreshes with it. */
const REFRESH_MS = 10_000;
/** How many distinct values to list before collapsing into a "+n more" note. */
const MAX_CHIPS = 6;

type ActivityListResponse = { activities?: Activity[]; total?: number };

/** Collapses an actor like `containerd-agent-7f9c` to `containerd-agent…`. */
function abbreviateActor(actor: string): string {
  return actor.length > 24 ? `${actor.slice(0, 23)}…` : actor;
}

/** Two-line chip label; the count is prose ("41 entries"), never a lone number. */
function ChipLabel({ primary, secondary }: { primary: string; secondary: string }) {
  return (
    <span className="block">
      <span className="block truncate">{primary}</span>
      <span className="block font-normal text-[10px] leading-none opacity-80">{secondary}</span>
    </span>
  );
}

/** `container (41), image (9)` — counts stay inside a sentence for the same reason. */
function tallyText(entries: [string, number][]): string {
  return entries.slice(0, MAX_CHIPS).map(([value, count]) => `${value} (${count})`).join(', ');
}

export const Activities = () => {
  const { currentHost, hosts } = useHost();
  const [selectedHostId, setSelectedHostId] = useState<string>(currentHost?.id?.toString() || 'all');
  // Zero-filled until the first /activities/stats response arrives (see statsLoaded).
  const [stats, setStats] = useState<ActivityStats>({ total_24h: 0, oom_kills: 0, crashes: 0, user_actions: 0 });
  const [accessState, setAccessState] = useState<AccessState>('ok');
  // KPI tiles stay as skeletons until real numbers land, so a zero-filled state is never mistaken for "nothing happened".
  const [statsLoaded, setStatsLoaded] = useState(false);

  const [snapshot, setSnapshot] = useState<Activity[]>([]);
  const [snapshotLoaded, setSnapshotLoaded] = useState(false);
  const [snapshotError, setSnapshotError] = useState<string | null>(null);
  /** Summary filters: null / `all` mean "the whole loaded window". */
  const [selectedActor, setSelectedActor] = useState<string | null>(null);
  const [selectedType, setSelectedType] = useState('all');
  /** Bumped per pass so a late response from a previous host can't land. */
  const requestSeq = useRef(0);

  const agentId = selectedHostId !== 'all' ? selectedHostId : undefined;

  const hostName = useMemo(() => {
    if (!agentId) return undefined;
    return hosts.find((h) => String(h.id) === agentId)?.name ?? agentId;
  }, [agentId, hosts]);

  const accessBlocked = isAccessBlocked(accessState);
  const accessNoticeData = accessNotice(accessState);

  // Sync selectedHostId when currentHost changes (e.g. user switches host in the header)
  useEffect(() => {
    if (currentHost?.id) {
      setSelectedHostId(currentHost.id.toString());
    }
  }, [currentHost]);

  /**
   * One pass over the audit log: the KPI figures first, then the summary. They
   * run in series on purpose — the summary is the secondary panel, so it is read
   * once the numbers above it are real, and the page never holds two
   * /activities requests open at once. When stats are refused, the summary is
   * skipped rather than producing a second identical failure.
   */
  const refresh = useCallback(async () => {
    const seq = ++requestSeq.current;
    const params: Record<string, string | number> = {};
    if (selectedHostId !== 'all') {
      params.agent_id = selectedHostId;
    }

    try {
      const { data } = await api.get<ActivityStats>('/activities/stats', { params });
      if (seq !== requestSeq.current) return;
      if (data) setStats(data);
      setAccessState('ok');
      setStatsLoaded(true);
    } catch (err: unknown) {
      if (seq !== requestSeq.current) return;
      // Keep the last known figures - a stale number beats a fake zero.
      setAccessState(resolveAccessState(err));
      return;
    }

    try {
      const { data } = await api.get<ActivityListResponse>('/activities', {
        params: { ...params, page: 1, limit: SNAPSHOT_LIMIT },
      });
      if (seq !== requestSeq.current) return;
      const rows = data?.activities;
      setSnapshot(Array.isArray(rows) ? rows : []);
      setSnapshotError(null);
    } catch {
      if (seq !== requestSeq.current) return;
      // The feed below reports its own failures, so the summary just steps aside.
      setSnapshot([]);
      setSnapshotError('Could not load the recent-activity summary.');
    } finally {
      if (seq === requestSeq.current) setSnapshotLoaded(true);
    }
  }, [selectedHostId]);

  // A host switch must not leave the previous host's figures or summary on screen.
  useEffect(() => {
    requestSeq.current += 1;
    setStatsLoaded(false);
    setSnapshotLoaded(false);
    setSnapshot([]);
    setSnapshotError(null);
    setSelectedActor(null);
    setSelectedType('all');
    void refresh();
  }, [refresh]);

  useEffect(() => {
    if (accessBlocked) return;
    const id = window.setInterval(() => void refresh(), REFRESH_MS);
    return () => window.clearInterval(id);
  }, [refresh, accessBlocked]);

  /** Distinct actors / workload types / severities present, most frequent first. */
  const facets = useMemo(() => {
    const tally = (key: 'actor' | 'type' | 'severity') => {
      const counts = new Map<string, number>();
      for (const row of snapshot) {
        const value = String(row[key] ?? '').trim();
        if (!value) continue;
        counts.set(value, (counts.get(value) ?? 0) + 1);
      }
      return [...counts.entries()].sort((a, b) => b[1] - a[1]);
    };
    return { actors: tally('actor'), types: tally('type'), severities: tally('severity') };
  }, [snapshot]);

  const filtered = useMemo(
    () =>
      snapshot.filter(
        (row) =>
          (!selectedActor || row.actor === selectedActor) &&
          (selectedType === 'all' || row.type === selectedType),
      ),
    [snapshot, selectedActor, selectedType],
  );

  const filteredSeverity = useMemo(() => {
    const counts = new Map<string, number>();
    for (const row of filtered) {
      const value = String(row.severity ?? '').trim();
      if (!value) continue;
      counts.set(value, (counts.get(value) ?? 0) + 1);
    }
    return [...counts.entries()].sort((a, b) => b[1] - a[1]);
  }, [filtered]);

  /**
   * Workload types tallied over the actor-filtered window, so the type panel
   * agrees with the severity mix beside it. Deliberately not `filtered`: that
   * also applies the type filter, which would collapse the list to the single
   * option already picked.
   */
  const filteredTypes = useMemo(() => {
    const counts = new Map<string, number>();
    for (const row of snapshot) {
      if (selectedActor && row.actor !== selectedActor) continue;
      const value = String(row.type ?? '').trim();
      if (!value) continue;
      counts.set(value, (counts.get(value) ?? 0) + 1);
    }
    return [...counts.entries()].sort((a, b) => b[1] - a[1]);
  }, [snapshot, selectedActor]);

  const newest = filtered[0];
  const newestTimestamp = newest?.timestamp || newest?.CreatedAt;
  const hasFilters = selectedActor !== null || selectedType !== 'all';

  // Re-applied when a refresh drops the picked value out of the loaded window.
  useEffect(() => {
    if (selectedActor && !facets.actors.some(([value]) => value === selectedActor)) {
      setSelectedActor(null);
    }
    if (selectedType !== 'all' && !facets.types.some(([value]) => value === selectedType)) {
      setSelectedType('all');
    }
  }, [facets, selectedActor, selectedType]);

  /** Client-side CSV of the rows the summary is standing on. */
  const exportRows = (rows: Activity[], suffix: string) => {
    const header = ['timestamp', 'host', 'type', 'action', 'target', 'actor', 'actor_type', 'severity', 'exit_code', 'reason', 'details'];
    const escape = (value: unknown) => `"${String(value ?? '').replace(/"/g, '""')}"`;
    const lines = rows.map((row) =>
      [
        row.timestamp || row.CreatedAt,
        row.agent_name || row.agent_id || '',
        row.type,
        row.action,
        row.target_name || row.target_id,
        row.actor,
        row.actor_type,
        row.severity,
        row.exit_code ?? '',
        row.reason,
        row.details,
      ]
        .map(escape)
        .join(','),
    );
    const csv = [header.join(','), ...lines].join('\n');
    const scope = safeFilenamePart(`${hostName ?? 'all-hosts'}${suffix}`);
    downloadBlob(
      new Blob([`\uFEFF${csv}`], { type: 'text/csv;charset=utf-8;' }),
      `conman-activity-${scope}-${new Date().toISOString().slice(0, 10)}.csv`,
    );
  };

  return (
    <div className="p-4 sm:p-6 space-y-6">
      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <div className="p-2.5 bg-warning/10 text-warning rounded-ui border border-warning/30">
            <BoltIcon className="w-6 h-6" />
          </div>
          <div>
            <h1 className="page-title text-ink flex items-center gap-2">
              System Activity & Audit Log
            </h1>
            <p className="text-xs text-ink-muted">
              Immutable audit trail of user actions and engine events across the entire containerd
              estate.
            </p>
          </div>
        </div>

        {/* Host Filter — the only parameter /activities/stats actually accepts */}
        <div className="flex items-center gap-2">
          <ServerStackIcon className="w-4 h-4 text-ink-muted" aria-hidden="true" />
          <div>
            <label htmlFor="activity-host-filter" className="sr-only">
              Filter activity by host
            </label>
            <select
              id="activity-host-filter"
              value={selectedHostId}
              onChange={(e) => setSelectedHostId(e.target.value)}
              className={clsx(controlBase, 'w-auto text-xs py-1.5')}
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
      </div>

      {/* KPI Stats Cards — replaced by the access notice when /activities/stats is denied */}
      {accessNoticeData ? (
        <GlassCard className="p-6 flex items-start gap-3">
          <div className="shrink-0 p-2.5 bg-warning/10 text-warning rounded-ui border border-warning/30 dark:border-warning/20">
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
            <p className="text-xs text-ink-muted uppercase font-bold">Total Events (24h)</p>
            {statsLoaded ? (
              <p className="num text-2xl font-bold text-ink mt-1">{stats.total_24h.toLocaleString()}</p>
            ) : (
              <SkeletonBar className="mt-2" label="Loading event count" />
            )}
          </div>
          <div className="p-3 bg-ice/10 text-ice rounded-full">
            <ClipboardDocumentListIcon className="w-6 h-6" />
          </div>
        </GlassCard>

        {/* OOM Kills */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <p className="text-xs text-ink-muted uppercase font-bold">OOM Killed (24h)</p>
            {statsLoaded ? (
              <p className="num text-2xl font-bold text-critical mt-1">{stats.oom_kills}</p>
            ) : (
              <SkeletonBar className="mt-2" label="Loading OOM kill count" />
            )}
          </div>
          <div className="p-3 bg-critical/10 text-critical rounded-full">
            <BoltIcon className="w-6 h-6" />
          </div>
        </GlassCard>

        {/* Crashes */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <p className="text-xs text-ink-muted uppercase font-bold">Container Crashes</p>
            {statsLoaded ? (
              <p className="num text-2xl font-bold text-warning mt-1">{stats.crashes}</p>
            ) : (
              <SkeletonBar className="mt-2" label="Loading crash count" />
            )}
          </div>
          <div className="p-3 bg-warning/10 text-warning rounded-full">
            <ExclamationTriangleIcon className="w-6 h-6" />
          </div>
        </GlassCard>

        {/* User Actions */}
        <GlassCard className="p-4 flex items-center justify-between">
          <div>
            <p className="text-xs text-ink-muted uppercase font-bold">User UI Actions</p>
            {statsLoaded ? (
              <p className="num text-2xl font-bold text-ink mt-1">{stats.user_actions}</p>
            ) : (
              <SkeletonBar className="mt-2" label="Loading action count" />
            )}
          </div>
          <div className="p-3 bg-healthy/10 text-healthy rounded-full">
            <UserGroupIcon className="w-6 h-6" />
          </div>
        </GlassCard>
      </div>
      )}

      {/* Who did what, in the newest page of the audit log */}
      <section aria-labelledby="activity-summary-heading" className="space-y-4">
        <div className="flex flex-wrap items-end justify-between gap-3">
          <div>
            <h2 id="activity-summary-heading" className="text-sm font-semibold text-ink">
              Who is doing what
            </h2>
            <p className="text-[11px] text-ink-muted mt-0.5 max-w-3xl">
              {!snapshotLoaded
                ? `Reading the newest ${SNAPSHOT_LIMIT} audit entries`
                : `Tallied from the newest ${snapshot.length} audit entr${snapshot.length === 1 ? 'y' : 'ies'}`}
              {` ${hostName ? `on ${hostName}` : 'across all hosts'}. Actor and workload type narrow this summary; the log below has its own search, which also matches actor.`}
            </p>
          </div>
          {snapshot.length > 0 && (
            <button
              type="button"
              onClick={() => exportRows(filtered, hasFilters ? '-filtered' : '')}
              className={clsx(quietAction, 'rounded-ui border border-border-strong px-2.5 py-1.5')}
            >
              Export {hasFilters ? `${filtered.length} of ${snapshot.length}` : `these ${snapshot.length}`} as CSV
            </button>
          )}
        </div>

        <div aria-live="polite" className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
          <GlassCard className="p-4">
            <p className={sectionLabel}>Actors</p>
            {facetChips(
              facets.actors,
              'actor',
              selectedActor,
              (value) => setSelectedActor((current) => (current === value ? null : value)),
              abbreviateActor,
            )}
          </GlassCard>

          <GlassCard className="p-4">
            <p className={sectionLabel}>Workload types</p>
            <select
              aria-label="Narrow the summary by workload type"
              value={selectedType}
              onChange={(e) => setSelectedType(e.target.value)}
              disabled={facets.types.length === 0}
              className={clsx(controlBase, 'mt-2 py-1.5 text-xs')}
            >
              <option value="all">All workload types</option>
              {facets.types.map(([value, count]) => (
                <option key={value} value={value}>
                  {value} ({count})
                </option>
              ))}
            </select>
            <p className="mt-2 text-[11px] text-ink-muted" data-testid="activity-type-summary">
              {filteredTypes.length === 0 ? 'No workload types in this window.' : tallyText(filteredTypes)}
            </p>
          </GlassCard>

          <GlassCard className="p-4">
            <p className={sectionLabel}>Severity mix</p>
            {filteredSeverity.length === 0 ? (
              <p className="mt-2 text-xs text-ink-muted">No severity recorded in this window.</p>
            ) : (
              <ul className="mt-2 space-y-1.5">
                {filteredSeverity.map(([value, count]) => (
                  <li key={value} className="flex items-center justify-between gap-2 text-xs">
                    <span className="truncate capitalize text-ink">{value}</span>
                    <span className="num shrink-0 text-ink-muted">{count} entries</span>
                  </li>
                ))}
              </ul>
            )}
          </GlassCard>

          <GlassCard className="p-4">
            <p className={sectionLabel}>Newest match</p>
            {!newest ? (
              <p className="mt-2 text-xs text-ink-muted">
                {snapshot.length === 0 ? 'Nothing recorded in this window.' : 'No entry matches these filters.'}
              </p>
            ) : (
              <div className="mt-2 space-y-1">
                <p className="text-xs text-ink truncate" title={`${newest.action} ${newest.target_name}`}>
                  {newest.action} {newest.target_name}
                </p>
                <p className="text-[11px] text-ink-muted truncate">{newest.actor}</p>
                {newestTimestamp && (
                  <p className="text-[11px] text-ink-muted">
                    <time dateTime={newestTimestamp} title={newestTimestamp}>
                      {formatAgo(newestTimestamp)}
                    </time>
                  </p>
                )}
              </div>
            )}
          </GlassCard>
        </div>

        {snapshotLoaded && snapshotError && (
          <p role="alert" className="text-xs text-warning">
            {snapshotError}
          </p>
        )}

        {snapshotLoaded && !snapshotError && snapshot.length === 0 && (
          <GlassCard className="p-6 text-center">
            <p className="text-sm font-semibold text-ink">No activity recorded yet</p>
            <p className="text-xs text-ink-muted mt-1 max-w-md mx-auto">
              {hostName
                ? `The audit log is empty for ${hostName}.`
                : 'The audit log is empty for every host. Once a containerd agent starts reporting, engine events and console actions appear here.'}
            </p>
          </GlassCard>
        )}

        {hasFilters && (
          <div className="flex flex-wrap items-center gap-2 text-xs text-ink-muted">
            <MagnifyingGlassIcon className="w-4 h-4" aria-hidden="true" />
            <span data-testid="activity-filter-count">
              Summary shows {filtered.length} of {snapshot.length} loaded entries
              {selectedActor ? ` by actor ${selectedActor}` : ''}
              {selectedType !== 'all' ? ` with workload type ${selectedType}` : ''}.
            </span>
            <button
              type="button"
              onClick={() => {
                setSelectedActor(null);
                setSelectedType('all');
              }}
              className={quietAction}
            >
              Clear
            </button>
          </div>
        )}
      </section>

      {/* Activity Timeline — polls every 10s and owns the log's own search and filters */}
      <ActivityTimeline agentId={selectedHostId} />
    </div>
  );
};

/**
 * Chips carry their count as a second line ("41 entries") rather than as a bare
 * number node: the KPI contract is that a lone `0` or `3` never appears while
 * data is loading, and `getByText` matches an element's whole text.
 */
function facetChips(
  entries: [string, number][],
  kind: 'actor' | 'type',
  selected: string | null,
  onSelect: (value: string) => void,
  label?: (value: string) => string,
) {
  if (entries.length === 0) {
    return (
      <p className="mt-2 text-xs text-ink-muted">
        No {kind === 'actor' ? 'actors' : 'workload types'} in this window.
      </p>
    );
  }
  return (
    <div className="mt-2 flex flex-wrap gap-1.5">
      {entries.slice(0, MAX_CHIPS).map(([value, count]) => {
        const isOn = selected === value;
        return (
          <button
            key={value}
            type="button"
            aria-pressed={isOn}
            onClick={() => onSelect(value)}
            className={clsx(
              'rounded-ui border px-2 py-1 text-left text-[11px] leading-tight transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ice',
              isOn
                ? 'border-ice bg-ice/15 text-ink'
                : 'border-border-strong bg-elevated/40 text-ink-muted hover:border-ice/60 hover:text-ink',
            )}
          >
            <ChipLabel
              primary={label ? label(value) : value}
              secondary={`${count} ${kind === 'actor' ? 'entries' : 'targets'}`}
            />
          </button>
        );
      })}
      {entries.length > MAX_CHIPS && (
        <span className="self-center text-[11px] text-ink-muted">+{entries.length - MAX_CHIPS} more</span>
      )}
    </div>
  );
}

export default Activities;
