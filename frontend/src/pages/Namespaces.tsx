import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate, useSearchParams } from 'react-router-dom';
import clsx from 'clsx';
import toast from 'react-hot-toast';
import api, { getApiErrorMessage } from '../services/api';
import { useHost } from '../contexts/HostContext';
import { useLicense } from '../contexts/LicenseContext';
import type { ScopeKind, ScopeSummary } from '../types/workloads';
import {
  SCOPE_KIND_LABEL,
  SCOPE_KIND_ORDER,
  SCOPE_POLL_MS,
  filterScopes,
  formatAgo,
  groupScopes,
  namespaceDetailPath,
} from '../lib/scopes';
import { blockTargetIce, buttonVariants, controlBase, focusRing, inlineAction } from '../lib/ui';
import { Loading } from '../components/ui/Loading';
import { ReplicaGroupForm } from '../components/workloads/ReplicaGroupForm';
import { canWriteReplicaGroups, replicaAccessBlockReason } from '../lib/replicaGroups';


const KIND_VALUES = SCOPE_KIND_ORDER;

export const Namespaces = () => {
  const { hasFeature } = useLicense();
  const { hosts } = useHost();
  const entitled = hasFeature('workloads');
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const [createOpen, setCreateOpen] = useState(false);
  const replicaBlock = replicaAccessBlockReason({ entitled: hasFeature('replica_groups'), canWrite: canWriteReplicaGroups() });

  const kind = (params.get('kind') ?? '') as ScopeKind | '';
  const host = params.get('host') ?? '';
  const query = params.get('q') ?? '';

  const [scopes, setScopes] = useState<ScopeSummary[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [updatedAt, setUpdatedAt] = useState<number | null>(null);

  useEffect(() => {
    if (!entitled) return;
    let alive = true;
    const load = async () => {
      try {
        const { data } = await api.get('/scopes');
        if (!alive) return;
        setScopes(data?.scopes ?? []);
        setError(null);
        setUpdatedAt(Date.now());
      } catch (err) {
        // Keep the last good list on screen; the banner says it is stale.
        if (alive) setError(getApiErrorMessage(err, 'Could not refresh namespaces'));
      }
    };
    void load();
    const timer = setInterval(load, SCOPE_POLL_MS);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, [entitled]);

  const setFilter = (name: 'kind' | 'host' | 'q', value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(name, value);
    else next.delete(name);
    setParams(next, { replace: true });
  };

  const visible = useMemo(
    () => filterScopes(scopes ?? [], { kind, host, query }),
    [scopes, kind, host, query],
  );
  const groups = useMemo(() => groupScopes(visible), [visible]);
  const filtersActive = Boolean(kind || host || query);

  if (!entitled) {
    return (
      <section className="mx-auto max-w-2xl space-y-3 py-16">
        <h1 className="text-2xl font-semibold tracking-tight text-ink">Namespaces</h1>
        <p className="text-sm text-ink-muted">
          Namespaces are not included in this licence. Check the plan under Settings, then reload this page.
        </p>
        <Link to="/settings" className={clsx(blockTargetIce, 'inline-block text-sm text-ice')}>
          Open licence settings
        </Link>
      </section>
    );
  }

  if (scopes === null && !error) return <Loading />;

  const hostCount = new Set((scopes ?? []).flatMap((s) => s.hosts.map((h) => h.id))).size;

  return (
    <div className="space-y-5">
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight text-ink">Namespaces</h1>
          <p className="mt-1 text-sm text-ink-muted">
            {scopes?.length ?? 0} scopes across {hostCount} {hostCount === 1 ? 'host' : 'hosts'}
            {updatedAt !== null && <> · updated {formatAgo(new Date(updatedAt).toISOString())}</>} · refreshes every 10 s
          </p>
        </div>
        <div className="flex flex-col items-end gap-1">
          <button
            type="button"
            onClick={() => setCreateOpen(true)}
            disabled={replicaBlock !== null}
            title={replicaBlock ?? 'Create a group of replicated containers'}
            className={buttonVariants({ variant: 'primary', size: 'sm' })}
          >
            New replica group
          </button>
          {replicaBlock && (
            <p className="text-xs text-ink-muted">
              {replicaBlock}
              {!hasFeature('replica_groups') && (
                <>
                  {' · '}
                  <Link to="/settings" className={inlineAction()}>Licence settings</Link>
                </>
              )}
            </p>
          )}
        </div>
      </header>

      {error && (
        <p role="alert" className="rounded-ui border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-warning">
          Refresh failed, showing the last data received. {error}
        </p>
      )}

      <div className="flex flex-wrap items-end gap-2">
        <button
          type="button"
          aria-pressed={kind === 'swarm'}
          onClick={() => setFilter('kind', kind === 'swarm' ? '' : 'swarm')}
          className={clsx(
            'rounded-full border px-3 py-1 text-xs transition-colors',
            kind === 'swarm' ? 'border-ice bg-ice-muted text-ice' : 'border-border text-ink-muted hover:text-ink',
            focusRing,
          )}
        >
          Swarm
        </button>
        <button
          type="button"
          aria-pressed={kind === 'conman'}
          onClick={() => setFilter('kind', kind === 'conman' ? '' : 'conman')}
          className={clsx(
            'rounded-full border px-3 py-1 text-xs transition-colors',
            kind === 'conman' ? 'border-ice bg-ice-muted text-ice' : 'border-border text-ink-muted hover:text-ink',
            focusRing,
          )}
        >
          Replica groups
        </button>
        <label className="flex w-44 flex-col gap-1 text-xs text-ink-muted">
          Kind
          <select className={clsx(controlBase, 'py-1.5 text-xs')} value={kind} onChange={(e) => setFilter('kind', e.target.value)}>
            <option value="">All kinds</option>
            {KIND_VALUES.map((k) => (
              <option key={k} value={k}>
                {SCOPE_KIND_LABEL[k]}
              </option>
            ))}
          </select>
        </label>
        <label className="flex w-48 flex-col gap-1 text-xs text-ink-muted">
          Host
          <select className={clsx(controlBase, 'py-1.5 text-xs')} value={host} onChange={(e) => setFilter('host', e.target.value)}>
            <option value="">All hosts</option>
            {[...hosts]
              .sort((a, b) => a.name.localeCompare(b.name))
              .map((h) => (
                <option key={h.id} value={h.id}>
                  {h.name}
                </option>
              ))}
          </select>
        </label>
        <label className="flex min-w-[14rem] flex-1 flex-col gap-1 text-xs text-ink-muted">
          Search
          <input
            type="search"
            aria-label="Search namespaces"
            className={clsx(controlBase, 'py-1.5 text-xs')}
            placeholder="name, cluster or key"
            value={query}
            onChange={(e) => setFilter('q', e.target.value)}
          />
        </label>
        {filtersActive && (
          <button
            type="button"
            className={buttonVariants({ variant: 'ghost', size: 'sm' })}
            onClick={() => setParams(new URLSearchParams(), { replace: true })}
          >
            Clear filters
          </button>
        )}
      </div>

      {scopes !== null && scopes.length === 0 && (
        <p className="text-sm text-ink-muted">No scopes yet. They appear once an agent reports containers.</p>
      )}
      {scopes !== null && scopes.length > 0 && groups.length === 0 && (
        <p className="text-sm text-ink-muted">No namespaces match these filters.</p>
      )}

      {createOpen && (
        <ReplicaGroupForm
          mode="create"
          hosts={hosts}
          onClose={() => setCreateOpen(false)}
          onSaved={(saved) => {
            setCreateOpen(false);
            toast.success(`${saved.name} created in ${saved.namespace}`);
            navigate(namespaceDetailPath(`conman/${saved.namespace}`));
          }}
        />
      )}

      {groups.length > 0 && (
        <div className="overflow-x-auto rounded-ui border border-border">
          <table className="w-full min-w-[60rem] text-left text-sm text-ink">
            <thead className="bg-elevated text-xs text-ink-muted">
              <tr>
                <th scope="col" className="px-3 py-2 font-medium">Name</th>
                <th scope="col" className="px-3 py-2 font-medium">Hosts</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Running</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Pods</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Workloads</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">Restarts 1h</th>
                <th scope="col" className="px-3 py-2 text-right font-medium">OOMs 1h</th>
                <th scope="col" className="px-3 py-2 font-medium">CrashLoop</th>
                <th scope="col" className="px-3 py-2 font-medium">Last event</th>
              </tr>
            </thead>
            {groups.map((group) => (
              <tbody key={group.kind} className="divide-y divide-border">
                <tr className="bg-surface">
                  <th scope="rowgroup" colSpan={9} className="px-3 py-1.5 text-left text-xs font-semibold text-ink">
                    {group.label}
                    <span className="ml-2 font-normal text-ink-muted">{group.scopes.length}</span>
                  </th>
                </tr>
                {group.scopes.map((s) => (
                  <ScopeRow key={s.key} scope={s} />
                ))}
              </tbody>
            ))}
          </table>
        </div>
      )}
    </div>
  );
};

const ScopeRow = ({ scope: s }: { scope: ScopeSummary }) => {
  const hostNames = s.hosts.map((h) => h.name);
  return (
    <tr className="align-top hover:bg-elevated/60">
      <td className="px-3 py-2">
        <div className="flex items-center gap-2">
          <Link to={namespaceDetailPath(s.key)} className={clsx(blockTargetIce, 'min-w-0 truncate font-medium text-ink', focusRing)}>
            {s.name}
          </Link>
          {!s.fresh && (
            <span
              className="inline-flex shrink-0 items-center gap-1 text-[11px] text-warning"
              title="This snapshot is older than the freshness window. Counts may be out of date."
            >
              <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-warning" />
              stale
            </span>
          )}
        </div>
        {s.cluster && <div className="px-1.5 text-xs text-ink-muted">{s.cluster}</div>}
      </td>
      <td className="px-3 py-2 text-ink-muted">
        {hostNames.length <= 2 ? hostNames.join(', ') : `${hostNames.slice(0, 2).join(', ')} +${hostNames.length - 2}`}
      </td>
      <td className="px-3 py-2 text-right font-mono tabular-nums">
        {s.containers.running}/{s.containers.total}
      </td>
      <td className="px-3 py-2 text-right font-mono tabular-nums">{s.pods}</td>
      <td className="px-3 py-2 text-right font-mono tabular-nums">{s.workloads}</td>
      <td className={clsx('px-3 py-2 text-right font-mono tabular-nums', s.restarts_1h > 0 && 'text-warning')}>{s.restarts_1h}</td>
      <td className={clsx('px-3 py-2 text-right font-mono tabular-nums', s.ooms_1h > 0 && 'text-critical')}>{s.ooms_1h}</td>
      <td className="px-3 py-2">
        {s.crashloop ? (
          <span className="rounded-ui border border-critical/30 bg-critical/10 px-1.5 py-0.5 text-[11px] font-medium text-critical">CrashLoop</span>
        ) : (
          <span className="text-ink-muted">—</span>
        )}
      </td>
      <td className="whitespace-nowrap px-3 py-2 text-xs text-ink-muted">{formatAgo(s.last_event_at)}</td>
    </tr>
  );
};
