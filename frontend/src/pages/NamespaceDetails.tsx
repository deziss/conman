import { useCallback, useEffect, useMemo, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import clsx from 'clsx';
import { ArrowLeftIcon } from '@heroicons/react/24/outline';
import api, { getApiErrorMessage } from '../services/api';
import { useHost } from '../contexts/HostContext';
import { useLicense } from '../contexts/LicenseContext';
import type { Host } from '../types/host';
import type { ScopeContainer, ScopeDetail, ScopePod, ScopeWorkload } from '../types/workloads';
import { SCOPE_KIND_LABEL, SCOPE_POLL_MS, formatAgo } from '../lib/scopes';
import { blockTargetIce, focusRing, inlineAction } from '../lib/ui';
import { WorkloadTree } from '../components/workloads/WorkloadTree';
import { PodDrawer } from '../components/workloads/PodDrawer';
import { ScopeEventTimeline } from '../components/workloads/ScopeEventTimeline';
import { ScopeLogViewer } from '../components/workloads/ScopeLogViewer';
import type { ScopeLogFilter } from '../lib/scopeLogs';
import { swarmClusterIdFromKey } from '../lib/swarm';
import { KubectlHint } from '../components/workloads/KubectlHint';
import type { SwarmScopeContext } from '../components/swarm/SwarmServiceRow';
import type { SwarmCluster, SwarmClustersResponse } from '../types/swarm';
import { Loading } from '../components/ui/Loading';
import { ReplicaGroupRow } from '../components/workloads/ReplicaGroupRow';
import type { ReplicaTreeContext } from '../components/workloads/WorkloadTree';
import { listReplicaGroups, replicaNamespaceFromKey } from '../lib/replicaGroups';
import type { ReplicaGroupView } from '../types/replicaGroups';

const TABS = [
  { id: 'overview', label: 'Overview' },
  { id: 'workloads', label: 'Workloads' },
  { id: 'logs', label: 'Logs' },
  { id: 'events', label: 'Events' },
] as const;

type DetailTab = (typeof TABS)[number]['id'];

export const NamespaceDetails = () => {
  const [params] = useSearchParams();
  const key = params.get('key') ?? '';
  const { hosts } = useHost();
  const { hasFeature } = useLicense();
  const entitled = hasFeature('workloads');

  const [tab, setTab] = useState<DetailTab>('overview');
  const [detail, setDetail] = useState<ScopeDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [openPodKey, setOpenPodKey] = useState<string | null>(null);
  /** `key` bumps on every open so the viewer remounts with the new filter. */
  const [logView, setLogView] = useState<{ key: number; filter: ScopeLogFilter }>({ key: 0, filter: {} });

  const openLogs = useCallback((filter: ScopeLogFilter) => {
    setLogView((prev) => ({ key: prev.key + 1, filter }));
    setOpenPodKey(null);
    setTab('logs');
  }, []);

  /**
   * Arrow/Home/End move the selection within the tablist, and focus follows it —
   * the keyboard contract `role="tablist"` implies. The panel is a separate stop
   * (Down moves there), so it stays reachable with the tab key.
   */
  const handleTabKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const keys: Record<string, number> = {
      ArrowRight: 1,
      ArrowLeft: -1,
      Home: -99,
      End: 99,
    };
    const step = keys[event.key];
    if (step === undefined) return;
    event.preventDefault();
    const current = TABS.findIndex((t) => t.id === tab);
    const next =
      event.key === 'Home' ? 0
        : event.key === 'End' ? TABS.length - 1
          : (current + step + TABS.length) % TABS.length;
    const id = TABS[next].id;
    setTab(id);
    document.getElementById(`ns-tab-${id}`)?.focus();
  };

  // Swarm scopes (`swarm/<clusterID>/<stack>`) also need the cluster list: it carries the service ids and manager health.
  const swarmScope = key.startsWith('swarm/');
  const swarmEntitled = hasFeature('swarm');
  const clusterId = swarmClusterIdFromKey(key);
  const [swarmClusters, setSwarmClusters] = useState<SwarmCluster[] | null>(null);
  const [swarmError, setSwarmError] = useState<string | null>(null);

  const loadSwarm = useCallback(async () => {
    try {
      const { data } = await api.get<SwarmClustersResponse>('/swarm/clusters');
      setSwarmClusters(Array.isArray(data?.clusters) ? data.clusters : []);
      setSwarmError(null);
    } catch (err) {
      setSwarmError(getApiErrorMessage(err, 'Could not load swarm services'));
    }
  }, []);

  useEffect(() => {
    if (!swarmScope || !swarmEntitled) return;
    void loadSwarm();
    const timer = setInterval(loadSwarm, SCOPE_POLL_MS);
    return () => clearInterval(timer);
  }, [swarmScope, swarmEntitled, loadSwarm]);

  // Conman namespaces (`conman/<ns>`) carry replica groups. The API lists all of them; keep this namespace's.
  const replicaScope = key.startsWith('conman/');
  const replicaNamespace = replicaNamespaceFromKey(key);
  const replicaEntitled = hasFeature('replica_groups');
  const [replicaGroups, setReplicaGroups] = useState<ReplicaGroupView[] | null>(null);
  const [replicaError, setReplicaError] = useState<string | null>(null);

  const loadReplicas = useCallback(async () => {
    try {
      const all = await listReplicaGroups();
      setReplicaGroups(all.filter((g) => g.namespace === replicaNamespace));
      setReplicaError(null);
    } catch (err) {
      setReplicaError(getApiErrorMessage(err, 'Could not load replica groups'));
    }
  }, [replicaNamespace]);

  useEffect(() => {
    if (!replicaScope || !replicaEntitled) return;
    void loadReplicas();
    const timer = setInterval(loadReplicas, SCOPE_POLL_MS);
    return () => clearInterval(timer);
  }, [replicaScope, replicaEntitled, loadReplicas]);

  const load = useCallback(async () => {
    if (!key) return;
    try {
      const { data } = await api.get('/scopes/detail', { params: { key } });
      setDetail(data);
      setError(null);
    } catch (err) {
      setError(getApiErrorMessage(err, 'Could not load this namespace'));
    }
  }, [key]);

  useEffect(() => {
    if (!key || !entitled) return;
    void load();
    const timer = setInterval(load, SCOPE_POLL_MS);
    return () => clearInterval(timer);
  }, [key, entitled, load]);

  // Look the pod up on every refresh so the drawer shows current data, not the snapshot it opened with.
  const openPod = useMemo<ScopePod | null>(() => {
    if (!detail || !openPodKey) return null;
    for (const w of detail.workloads) {
      const found = w.pods.find((p) => `${p.namespace}/${p.name}` === openPodKey);
      if (found) return found;
    }
    return null;
  }, [detail, openPodKey]);

  // Every branch below is a full page render, so each one carries the page's
  // single <h1>; otherwise a licence, empty or failed load has no heading at all.
  if (!entitled) {
    return (
      <section className="space-y-3 py-16 text-center">
        <h1 className="page-title text-ink">Namespace</h1>
        <p className="text-sm text-ink-muted">Namespaces are not included in this licence.</p>
      </section>
    );
  }

  if (!key) {
    return (
      <section className="space-y-3 py-16 text-center">
        <h1 className="page-title text-ink">Namespace</h1>
        <p className="text-sm text-ink-muted">No namespace selected.</p>
        <Link to="/namespaces" className={inlineAction()}>
          Back to Namespaces
        </Link>
      </section>
    );
  }

  if (!detail) {
    return error ? (
      <section className="space-y-3 py-16 text-center">
        <h1 className="page-title text-ink">Namespace</h1>
        <p role="alert" className="text-sm text-critical">{error}</p>
        <Link to="/namespaces" className={inlineAction()}>
          Back to Namespaces
        </Link>
      </section>
    ) : (
      <Loading />
    );
  }

  const { scope, workloads } = detail;

  // A group whose workload is missing from the snapshot (for example, zero running containers and no
  // workload row) still gets a row, above the tree.
  const replicaStandalone = replicaScope && replicaEntitled
    ? (replicaGroups ?? []).filter((g) => !workloads.some((w) => w.kind === 'replica_group' && w.name === g.name))
    : [];
  const replicaTree: ReplicaTreeContext | undefined = replicaScope
    ? { namespace: replicaNamespace, groups: replicaGroups ?? [], entitled: replicaEntitled }
    : undefined;

  const swarm: SwarmScopeContext | undefined = swarmScope
    ? {
        clusterId,
        cluster: swarmClusters?.find((c) => c.cluster_id === clusterId) ?? null,
        hosts,
        entitled: swarmEntitled,
      }
    : undefined;

  return (
    <div className="space-y-5">
      <Link to="/namespaces" className={clsx(inlineAction(), 'text-sm', focusRing)}>
        <ArrowLeftIcon className="h-3.5 w-3.5" />
        Namespaces
      </Link>

      <header className="flex flex-wrap items-end justify-between gap-3">
        <div className="min-w-0">
          <h1 className="truncate text-2xl font-semibold tracking-tight text-ink" title={scope.name}>
            {scope.name}
          </h1>
          <p className="mt-1 text-sm text-ink-muted">
            {SCOPE_KIND_LABEL[scope.kind]}
            {scope.cluster && <> · cluster {scope.cluster}</>}
            {' · '}
            {scope.hosts.length} {scope.hosts.length === 1 ? 'host' : 'hosts'}
            {!scope.fresh && <span className="ml-2 text-warning">stale snapshot</span>}
          </p>
        </div>
        <KubectlHint scopeKey={key} label="kubectl for this namespace" />
      </header>

      {error && (
        <p role="alert" className="rounded-ui border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
          Refresh failed, showing the last data received. {error}
        </p>
      )}

      <div
        role="tablist"
        aria-label="Namespace sections"
        onKeyDown={handleTabKeyDown}
        className="flex gap-1 border-b border-border"
      >
        {TABS.map((t) => (
          <button
            key={t.id}
            id={`ns-tab-${t.id}`}
            role="tab"
            type="button"
            aria-selected={tab === t.id}
            aria-controls={`ns-panel-${tab}`}
            // Roving tabindex: the tablist is one stop in the tab order, and the
            // selected tab is that stop. Arrow keys move the selection.
            tabIndex={tab === t.id ? 0 : -1}
            onClick={() => setTab(t.id)}
            className={clsx(
              '-mb-px border-b-2 px-3 py-2 text-sm font-medium transition-colors',
              tab === t.id ? 'border-ice text-ink' : 'border-transparent text-ink-muted hover:text-ink',
              focusRing,
            )}
          >
            {t.label}
          </button>
        ))}
      </div>

      <div
        role="tabpanel"
        id={`ns-panel-${tab}`}
        aria-labelledby={`ns-tab-${tab}`}
        tabIndex={0}
        className="focus:outline-none focus-visible:ring-2 focus-visible:ring-ice rounded-ui"
      >
        {tab === 'overview' && <Overview scope={scope} workloads={workloads} hosts={hosts} />}
        {tab === 'workloads' && (
          <>
            {swarmScope && swarmError && (
              <p role="alert" className="mb-3 rounded-ui border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
                {swarmError}
              </p>
            )}
            {swarmScope && !swarmEntitled && (
              <p className="mb-3 text-xs text-ink-muted">Swarm service controls are not included in this licence.</p>
            )}
            {replicaScope && replicaError && (
              <p role="alert" className="mb-3 rounded-ui border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
                {replicaError}
              </p>
            )}
            {replicaScope && !replicaEntitled && (
              <p className="mb-3 text-xs text-ink-muted">Replica group controls are not included in this licence.</p>
            )}
            {replicaStandalone.length > 0 && (
              <div className="mb-3 space-y-2">
                {replicaStandalone.map((g) => (
                  <ReplicaGroupRow
                    key={g.id}
                    group={g}
                    hosts={hosts}
                    entitled={replicaEntitled}
                    onChanged={() => {
                      void load();
                      void loadReplicas();
                    }}
                  />
                ))}
              </div>
            )}
            <WorkloadTree
              scopeKey={key}
              workloads={workloads}
              hosts={hosts}
              onOpenPod={(p) => setOpenPodKey(`${p.namespace}/${p.name}`)}
              onOpenWorkloadLogs={(workload) => openLogs({ workload })}
              onChanged={() => {
                void load();
                void loadSwarm();
                void loadReplicas();
              }}
              swarm={swarm}
              replica={replicaTree}
            />
          </>
        )}
        {tab === 'logs' && <ScopeLogViewer key={logView.key} scopeKey={key} filter={logView.filter} />}
        {tab === 'events' && <ScopeEventTimeline scopeKey={key} />}
      </div>

      <PodDrawer
        scopeKey={key}
        pod={openPod}
        onClose={() => setOpenPodKey(null)}
        onOpenLogs={(p) => openLogs({ pod: p.name })}
      />
    </div>
  );
};

const Overview = ({
  scope,
  workloads,
  hosts,
}: {
  scope: ScopeDetail['scope'];
  workloads: ScopeWorkload[];
  hosts: Host[];
}) => {
  const tiles: { label: string; value: string; tone?: string }[] = [
    { label: 'Running', value: `${scope.containers.running}/${scope.containers.total}` },
    { label: 'Pods', value: String(scope.pods) },
    { label: 'Workloads', value: String(scope.workloads) },
    { label: 'Restarts, 1h', value: String(scope.restarts_1h), tone: scope.restarts_1h > 0 ? 'text-warning' : undefined },
    { label: 'OOMs, 1h', value: String(scope.ooms_1h), tone: scope.ooms_1h > 0 ? 'text-critical' : undefined },
    {
      label: 'CrashLoop',
      value: scope.crashloop ? 'Yes' : 'No',
      tone: scope.crashloop ? 'text-critical' : undefined,
    },
  ];

  const containersOn = (hostId: string): ScopeContainer[] => {
    const all: ScopeContainer[] = [];
    for (const w of workloads) {
      all.push(...w.containers);
      for (const p of w.pods) all.push(...p.containers);
    }
    return all.filter((c) => c.host_id === hostId);
  };

  return (
    <div className="space-y-6">
      <dl className="grid grid-cols-2 divide-x divide-y divide-border overflow-hidden rounded-ui border border-border md:grid-cols-3 xl:grid-cols-6 xl:divide-y-0">
        {tiles.map((t) => (
          <div key={t.label} className="px-4 py-3">
            <dt className="text-xs text-ink-muted">{t.label}</dt>
            <dd className={clsx('mt-1 font-mono text-xl tabular-nums', t.tone ?? 'text-ink')}>{t.value}</dd>
          </div>
        ))}
      </dl>
      <p className="text-xs text-ink-muted">Last event {formatAgo(scope.last_event_at)}</p>

      <section aria-labelledby="ns-hosts">
        <h2 id="ns-hosts" className="mb-2 text-sm font-semibold text-ink">Hosts</h2>
        {scope.hosts.length === 0 ? (
          <p className="text-sm text-ink-muted">No hosts report this scope.</p>
        ) : (
          <ul className="divide-y divide-border rounded-ui border border-border">
            {scope.hosts.map((h) => {
              const known = hosts.find((x) => x.id === h.id);
              const count = containersOn(h.id).length;
              return (
                <li key={h.id} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                  {known ? (
                    <Link to={`/hosts/${encodeURIComponent(h.id)}`} className={clsx(blockTargetIce, 'min-w-0 truncate text-ink', focusRing)}>
                      {h.name}
                    </Link>
                  ) : (
                    <span className="min-w-0 truncate text-ink">{h.name}</span>
                  )}
                  <span className="shrink-0 font-mono text-xs text-ink-muted">{count} {count === 1 ? 'container' : 'containers'}</span>
                </li>
              );
            })}
          </ul>
        )}
      </section>
    </div>
  );
};
