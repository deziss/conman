import { useState } from 'react';
import { Link } from 'react-router-dom';
import clsx from 'clsx';
import toast from 'react-hot-toast';
import { ChevronRightIcon, PlayIcon, StopIcon, ArrowPathIcon, BoltIcon, TrashIcon } from '@heroicons/react/24/outline';
import api, { getApiErrorMessage } from '../../services/api';
import type { Host } from '../../types/host';
import type { ScopeContainer, ScopePod, ScopeWorkload } from '../../types/workloads';
import { getContainerActions, actionTitle, type ContainerActionKey } from '../../lib/containerActions';
import { crossHostContainerPath } from '../../lib/scopes';
import { blockTargetIce, focusRing } from '../../lib/ui';
import { ConfirmModal } from '../ui/ConfirmModal';
import { OwnershipBadge } from './OwnershipBadge';
import { KubectlHint } from './KubectlHint';
import { SwarmServiceRow, type SwarmScopeContext } from '../swarm/SwarmServiceRow';
import { ReplicaGroupRow } from './ReplicaGroupRow';
import type { ReplicaGroupView } from '../../types/replicaGroups';
import { findReplicaGroup } from '../../lib/replicaGroups';

type RowAction = Extract<ContainerActionKey, 'start' | 'stop' | 'restart' | 'kill' | 'remove'>;

const ROW_ACTIONS: { key: RowAction; label: string; icon: typeof PlayIcon; confirm: boolean }[] = [
  { key: 'start', label: 'Start', icon: PlayIcon, confirm: false },
  { key: 'stop', label: 'Stop', icon: StopIcon, confirm: true },
  { key: 'restart', label: 'Restart', icon: ArrowPathIcon, confirm: false },
  { key: 'kill', label: 'Kill', icon: BoltIcon, confirm: true },
  { key: 'remove', label: 'Remove', icon: TrashIcon, confirm: true },
];

const PAST: Record<RowAction, string> = {
  start: 'started',
  stop: 'stopped',
  restart: 'restarted',
  kill: 'killed',
  remove: 'removed',
};

interface WorkloadTreeProps {
  scopeKey: string;
  workloads: ScopeWorkload[];
  /** Every host the dashboard knows about. Actions resolve their host from here by host_id. */
  hosts: Host[];
  onOpenPod?: (pod: ScopePod) => void;
  /** Opens the consolidated log viewer filtered to a workload. Omit to hide the action. */
  onOpenWorkloadLogs?: (workload: string) => void;
  /** Called after an action so the caller can refresh the snapshot. */
  onChanged?: () => void;
  /** Set for swarm scopes: workloads of kind "service" get swarm controls instead of the log and count cells. */
  swarm?: SwarmScopeContext;
  /** Set for conman scopes: workloads of kind "replica_group" get their group's controls under the header. */
  replica?: ReplicaTreeContext;
}

/** Replica groups of one conman namespace, and whether the licence allows managing them. */
/** Display text for workload kinds whose wire name is not user-facing. */
const WORKLOAD_KIND_LABEL: Record<string, string> = { replica_group: 'Replica group' };

export interface ReplicaTreeContext {
  namespace: string;
  groups: ReplicaGroupView[];
  entitled: boolean;
}

export const WorkloadTree = ({ scopeKey, workloads, hosts, onOpenPod, onOpenWorkloadLogs, onChanged, swarm, replica }: WorkloadTreeProps) => {
  const [pending, setPending] = useState<{ container: ScopeContainer; action: RowAction } | null>(null);
  const [busy, setBusy] = useState(false);

  const run = async (container: ScopeContainer, action: RowAction) => {
    const host = hosts.find((h) => h.id === container.host_id);
    if (!host) {
      toast.error('This host is not in the dashboard host list');
      return;
    }
    setBusy(true);
    try {
      if (action === 'remove') {
        await api.delete(`/agents/${host.id}/containers/${container.id}`);
      } else {
        await api.post(`/agents/${host.id}/containers/${container.id}/${action}`);
      }
      toast.success(`${container.name} ${PAST[action]}`);
      onChanged?.();
    } catch (err) {
      toast.error(getApiErrorMessage(err, `Failed to ${action} ${container.name}`));
    } finally {
      setBusy(false);
      setPending(null);
    }
  };

  const requestAction = (container: ScopeContainer, action: RowAction) => {
    const meta = ROW_ACTIONS.find((a) => a.key === action);
    if (meta?.confirm) setPending({ container, action });
    else void run(container, action);
  };

  if (workloads.length === 0) {
    return <p className="text-sm text-ink-muted">No workloads in this scope yet.</p>;
  }

  return (
    <>
      <ul className="divide-y divide-border rounded-ui border border-border" aria-label="Workloads">
        {workloads.map((w) => (
          <WorkloadNode
            key={`${w.kind}/${w.name}`}
            scopeKey={scopeKey}
            workload={w}
            hosts={hosts}
            onOpenPod={onOpenPod}
            onOpenWorkloadLogs={onOpenWorkloadLogs}
            onAction={requestAction}
            swarm={swarm}
            replica={replica}
            onChanged={onChanged}
          />
        ))}
      </ul>
      <ConfirmModal
        isOpen={pending !== null}
        onClose={() => setPending(null)}
        onConfirm={() => { if (pending) return run(pending.container, pending.action); }}
        isLoading={busy}
        isDestructive={pending?.action === 'remove' || pending?.action === 'kill'}
        title={pending ? `${ROW_ACTIONS.find((a) => a.key === pending.action)?.label} ${pending.container.name}?` : ''}
        message={
          pending?.action === 'remove'
            ? 'The container is removed. Its volumes are kept.'
            : pending?.action === 'kill'
              ? 'SIGKILL gives the process no chance to shut down cleanly.'
              : 'The container is stopped. Its owner may start it again.'
        }
        confirmText={pending ? ROW_ACTIONS.find((a) => a.key === pending.action)?.label : 'Confirm'}
      />
    </>
  );
};

interface WorkloadNodeProps {
  scopeKey: string;
  workload: ScopeWorkload;
  hosts: Host[];
  onOpenPod?: (pod: ScopePod) => void;
  onOpenWorkloadLogs?: (workload: string) => void;
  onAction: (container: ScopeContainer, action: RowAction) => void;
  swarm?: SwarmScopeContext;
  replica?: ReplicaTreeContext;
  onChanged?: () => void;
}

const WorkloadNode = ({ scopeKey, workload, hosts, onOpenPod, onOpenWorkloadLogs, onAction, swarm, replica, onChanged }: WorkloadNodeProps) => {
  const [open, setOpen] = useState(true);
  const desired = workload.desired === null ? '—' : workload.desired;
  const swarmService = swarm !== undefined && workload.kind === 'service';
  const group = replica && workload.kind === 'replica_group' ? findReplicaGroup(replica.groups, replica.namespace, workload.name) : undefined;
  return (
    <li>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 bg-surface px-3 py-2">
        <button
          type="button"
          onClick={() => setOpen((o) => !o)}
          aria-expanded={open}
          aria-label={`${open ? 'Collapse' : 'Expand'} ${workload.name}`}
          className={clsx('rounded-md p-0.5 text-ink-muted transition-colors hover:text-ink', focusRing)}
        >
          <ChevronRightIcon className={clsx('h-4 w-4 transition-transform duration-150 motion-reduce:transition-none', open && 'rotate-90')} />
        </button>
        <span className="min-w-0 truncate font-medium text-ink" title={workload.name}>
          {workload.name}
        </span>
        {(workload.kind || "Workload") !== workload.owner_kind && (
          <span className="text-xs text-ink-muted">{WORKLOAD_KIND_LABEL[workload.kind] ?? (workload.kind || "Workload")}</span>
        )}
        <OwnershipBadge kind={workload.owner_kind} inferred={workload.inferred} />
        {swarmService && swarm ? (
          <>
            <SwarmServiceRow
              scope={swarm}
              serviceName={workload.name}
              desired={workload.desired}
              running={workload.running}
              onChanged={onChanged}
            />
            <KubectlHint scopeKey={scopeKey} workload={workload.name} label="kubectl" />
          </>
        ) : (
          <>
          {group ? (
            <ReplicaGroupRow group={group} hosts={hosts} entitled={replica?.entitled ?? false} onChanged={onChanged} embedded />
          ) : (
            <span className="font-mono text-xs text-ink-muted" title="running / desired replicas">
              {workload.running}/{desired}
            </span>
          )}
          <span className={clsx('flex items-center gap-3', !group && 'ml-auto')}>
            {onOpenWorkloadLogs && (
              <button
                type="button"
                onClick={() => onOpenWorkloadLogs(workload.name)}
                aria-label={`Logs for ${workload.name}`}
                className={clsx('rounded-ui border border-border px-2 py-0.5 text-xs text-ink transition-colors hover:bg-elevated', focusRing)}
              >
                Logs
              </button>
            )}
            <KubectlHint scopeKey={scopeKey} workload={workload.name} label="kubectl" />
          </span>
          </>
        )}
      </div>
      {open && (
        <div className="space-y-px pb-2 pl-9 pr-3 pt-1">
          {workload.pods.map((pod) => (
            <PodRow key={`${pod.namespace}/${pod.name}`} scopeKey={scopeKey} pod={pod} hosts={hosts} onOpenPod={onOpenPod} onAction={onAction} />
          ))}
          {workload.containers.map((c) => (
            <ContainerRow key={`${c.host_id}/${c.id}`} container={c} hosts={hosts} onAction={onAction} />
          ))}
          {workload.pods.length === 0 && workload.containers.length === 0 && (
            <p className="py-1 text-xs text-ink-muted">No containers reported for this workload.</p>
          )}
        </div>
      )}
    </li>
  );
};

const PodRow = ({
  scopeKey,
  pod,
  hosts,
  onOpenPod,
  onAction,
}: {
  scopeKey: string;
  pod: ScopePod;
  hosts: Host[];
  onOpenPod?: (pod: ScopePod) => void;
  onAction: (container: ScopeContainer, action: RowAction) => void;
}) => (
  <div className="rounded-ui">
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 py-1.5 text-xs">
      <button
        type="button"
        onClick={() => onOpenPod?.(pod)}
        className={clsx('min-w-0 truncate rounded-md px-1.5 py-0.5 font-mono text-ink transition-colors hover:bg-ice/10 hover:text-ice', focusRing)}
        title={`Open pod ${pod.name}`}
      >
        {pod.name}
      </button>
      <StateText state={pod.state} />
      <span className="text-ink-muted">restarts {pod.restarts}</span>
      <span className="text-ink-muted">{pod.host_name}</span>
      <span className="ml-auto">
        <KubectlHint scopeKey={scopeKey} pod={pod.name} label="pod kubectl" />
      </span>
    </div>
    {pod.containers.map((c) => (
      <ContainerRow key={`${c.host_id}/${c.id}`} container={c} hosts={hosts} onAction={onAction} indent />
    ))}
  </div>
);

export const StateText = ({ state }: { state: string }) => {
  const s = state.toLowerCase();
  const tone =
    s === 'running' ? 'text-healthy' : s === 'restarting' || s === 'paused' ? 'text-warning' : 'text-ink-muted';
  return (
    <span className={clsx('inline-flex items-center gap-1.5', tone)}>
      <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-current" />
      {state || 'unknown'}
    </span>
  );
};

const ContainerRow = ({
  container,
  hosts,
  onAction,
  indent,
}: {
  container: ScopeContainer;
  hosts: Host[];
  onAction: (container: ScopeContainer, action: RowAction) => void;
  indent?: boolean;
}) => {
  const host = hosts.find((h) => h.id === container.host_id) ?? null;
  const acts = getContainerActions(
    { name: container.name, image: container.image, state: container.state, ownership: container.ownership },
    host,
  );
  // A row whose host is unknown to this session must not act on a guessed host.
  const unknownHost = !host;

  return (
    <div className={clsx('flex flex-wrap items-center gap-x-3 gap-y-1 py-1 text-xs', indent && 'pl-4')}>
      <Link
        to={crossHostContainerPath(container.host_id, container.id, container.namespace || undefined)}
        className={clsx(blockTargetIce, 'min-w-0 max-w-[20rem] truncate font-medium text-ink', focusRing)}
        title={container.name}
      >
        {container.name}
      </Link>
      <StateText state={container.state} />
      <span className="font-mono text-ink-muted">restarts {container.restart_count}</span>
      {container.crashloop && (
        <span className="rounded-ui border border-critical/30 bg-critical/10 px-1.5 py-0.5 text-[11px] font-medium text-critical">
          CrashLoop
        </span>
      )}
      <span className="text-ink-muted">{container.host_name}</span>
      {container.ownership && container.ownership.kind !== 'none' && (
        <OwnershipBadge kind={container.ownership.kind} inferred={container.ownership.inferred} />
      )}
      <div className="ml-auto flex items-center gap-0.5">
        {ROW_ACTIONS.map(({ key, label, icon: Icon }) => {
          const state = unknownHost
            ? { enabled: false, reason: 'This host is not in the dashboard host list' }
            : acts[key];
          const title = actionTitle(state, label);
          return (
            <button
              key={key}
              type="button"
              disabled={!state.enabled}
              onClick={() => onAction(container, key)}
              title={title}
              aria-label={`${label} ${container.name}`}
              className={clsx(
                'rounded-ui p-1.5 text-ink-muted transition-colors hover:bg-elevated hover:text-ink disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent',
                key === 'remove' && 'hover:text-critical',
                focusRing,
              )}
            >
              <Icon className="h-4 w-4" />
            </button>
          );
        })}
      </div>
    </div>
  );
};
