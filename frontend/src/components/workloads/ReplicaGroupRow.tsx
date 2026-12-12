import { useEffect, useState, type FormEvent } from 'react';
import { createPortal } from 'react-dom';
import clsx from 'clsx';
import toast from 'react-hot-toast';
import { ArrowPathIcon, ChevronRightIcon, PauseIcon, PencilSquareIcon, PlayIcon, ScaleIcon, TrashIcon, XMarkIcon } from '@heroicons/react/24/outline';
import { getApiErrorMessage } from '../../services/api';
import type { Host } from '../../types/host';
import type { ReplicaDeleteMode, ReplicaGroupView } from '../../types/replicaGroups';
import { buttonVariants, focusRing } from '../../lib/ui';
import {
  canWriteReplicaGroups,
  deleteReplicaGroup,
  pauseReplicaGroup,
  replicaAccessBlockReason,
  replicaCapacityBlockReason,
  restartReplicaGroup,
  resumeReplicaGroup,
  scaleReplicaGroup,
} from '../../lib/replicaGroups';
import { ConfirmModal } from '../ui/ConfirmModal';
import { ReplicaGroupForm } from './ReplicaGroupForm';
import { ScaleDialog } from './ScaleDialog';

interface ReplicaGroupRowProps {
  /**
   * Render only the counts and actions, inline in an existing workload header. The workload tree
   * already shows the group name and lists its containers, so repeating them reads as a second group.
   */
  embedded?: boolean;
  group: ReplicaGroupView;
  hosts: Host[];
  /** Licence check: the `replica_groups` feature. */
  entitled: boolean;
  /** Defaults to the stored token's role (viewers cannot write). */
  canWrite?: boolean;
  onChanged?: () => void;
}

const ReplicaActionButton = ({
  label,
  icon: Icon,
  disabled,
  title,
  onClick,
}: {
  label: string;
  icon: typeof ScaleIcon;
  disabled: boolean;
  title?: string;
  onClick: () => void;
}) => (
  <button
    type="button"
    onClick={onClick}
    disabled={disabled}
    title={title ?? label}
    aria-label={label}
    className={clsx(
      'inline-flex items-center gap-1 rounded-ui border border-border px-2 py-0.5 text-xs text-ink transition-colors hover:bg-elevated disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent',
      focusRing,
    )}
  >
    <Icon className="h-3.5 w-3.5" aria-hidden="true" />
    {label.split(' ')[0]}
  </button>
);

/**
 * One replica group: desired against running, ready and updated counts, the operator actions and the
 * replica list. Rendered under its workload in a conman namespace, or on its own when no workload matches.
 */
export const ReplicaGroupRow = ({ group, hosts, entitled, canWrite, onChanged, embedded = false }: ReplicaGroupRowProps) => {
  const writable = canWrite ?? canWriteReplicaGroups();
  const access = replicaAccessBlockReason({ entitled, canWrite: writable });
  // Scale and restart create or remove containers, so they also need a capable placement host.
  const capacity = access ?? replicaCapacityBlockReason(group, hosts);

  const [scaleOpen, setScaleOpen] = useState(false);
  const [restartOpen, setRestartOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [showReplicas, setShowReplicas] = useState(false);
  const [busy, setBusy] = useState(false);

  const { status } = group;
  const short = status.running < group.desired;
  const stale = status.updated < group.desired;

  const run = async (fail: string, ok: string, call: () => Promise<unknown>): Promise<boolean> => {
    setBusy(true);
    try {
      await call();
      toast.success(ok);
      onChanged?.();
      return true;
    } catch (err) {
      toast.error(getApiErrorMessage(err, fail));
      return false;
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      aria-label={`Replica group ${group.name}`}
      className={embedded ? 'min-w-0 flex-1' : 'rounded-ui border border-border bg-surface'}
      data-testid="replica-group-row"
    >
      <div className={clsx('flex flex-wrap items-center gap-x-3 gap-y-2', !embedded && 'px-3 py-2')}>
        {!embedded && (
        <>
        <button
          type="button"
          onClick={() => setShowReplicas((o) => !o)}
          aria-expanded={showReplicas}
          aria-label={`${showReplicas ? 'Hide' : 'Show'} replicas of ${group.name}`}
          className={clsx('rounded-md p-0.5 text-ink-muted transition-colors hover:text-ink', focusRing)}
        >
          <ChevronRightIcon className={clsx('h-4 w-4 transition-transform duration-150 motion-reduce:transition-none', showReplicas && 'rotate-90')} />
        </button>
        <span className="min-w-0 truncate font-medium text-ink" title={group.name}>{group.name}</span>
        <span className="text-xs text-ink-muted">Replica group</span>
        </>
        )}
        {group.paused && (
          <span className="rounded-ui border border-warning/30 bg-warning/10 px-1.5 py-0.5 text-[11px] font-medium text-warning" data-testid="replica-paused">
            Paused
          </span>
        )}
        <span
          className={clsx('font-mono text-xs tabular-nums', short ? 'text-warning' : 'text-ink-muted')}
          title="running / desired replicas"
          data-testid="replica-counts"
        >
          {status.running}/{group.desired} running
        </span>
        <span className="font-mono text-xs tabular-nums text-ink-muted" title="running and on the current generation" data-testid="replica-ready">
          ready {status.ready}
        </span>
        <span
          className={clsx('font-mono text-xs tabular-nums', stale ? 'text-warning' : 'text-ink-muted')}
          title="on the current generation"
          data-testid="replica-updated"
        >
          updated {status.updated}
        </span>

        <div className="ml-auto flex flex-wrap items-center gap-1">
          <ReplicaActionButton
            label={`Scale ${group.name}`}
            icon={ScaleIcon}
            disabled={capacity !== null}
            title={capacity ?? undefined}
            onClick={() => setScaleOpen(true)}
          />
          <ReplicaActionButton
            label={`Restart ${group.name}`}
            icon={ArrowPathIcon}
            disabled={capacity !== null}
            title={capacity ?? 'Rolling restart: replaces every replica, one batch at a time'}
            onClick={() => setRestartOpen(true)}
          />
          <ReplicaActionButton
            label={`${group.paused ? 'Resume' : 'Pause'} ${group.name}`}
            icon={group.paused ? PlayIcon : PauseIcon}
            disabled={access !== null}
            title={access ?? undefined}
            onClick={() =>
              void run(
                `Could not ${group.paused ? 'resume' : 'pause'} ${group.name}`,
                `${group.name} ${group.paused ? 'resumed' : 'paused'}`,
                () => (group.paused ? resumeReplicaGroup(group.id) : pauseReplicaGroup(group.id)),
              )
            }
          />
          <ReplicaActionButton label={`Edit ${group.name}`} icon={PencilSquareIcon} disabled={access !== null} title={access ?? undefined} onClick={() => setEditOpen(true)} />
          <ReplicaActionButton label={`Delete ${group.name}`} icon={TrashIcon} disabled={access !== null} title={access ?? undefined} onClick={() => setDeleteOpen(true)} />
        </div>
      </div>

      {!embedded && showReplicas && (
        <ul className="divide-y divide-border border-t border-border px-3 py-1" aria-label={`Replicas of ${group.name}`}>
          {status.replicas.length === 0 && <li className="py-2 text-xs text-ink-muted">No replicas observed yet.</li>}
          {[...status.replicas]
            .sort((a, b) => a.index - b.index)
            .map((r) => (
              <li key={`${r.index}/${r.container_id}`} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-1.5 text-xs" data-testid="replica-row">
                <span className="font-mono text-ink">#{r.index}</span>
                <span className="text-ink-muted">{r.host_name}</span>
                <span className={clsx(r.state === 'running' ? 'text-healthy' : 'text-warning')}>{r.state || 'unknown'}</span>
                {r.generation < group.generation && (
                  <span className="rounded-ui border border-warning/30 bg-warning/10 px-1.5 py-0.5 text-[11px] text-warning">old generation</span>
                )}
                <span className="font-mono text-ink-muted">restarts {r.restart_count}</span>
                <span className="font-mono text-ink-muted" title={r.container_id}>{r.container_id.slice(0, 12)}</span>
              </li>
            ))}
        </ul>
      )}

      {scaleOpen && (
        <ScaleDialog
          groupName={group.name}
          current={group.desired}
          onClose={() => setScaleOpen(false)}
          onSubmit={async (replicas) => {
            await scaleReplicaGroup(group.id, replicas);
            toast.success(`${group.name} scaled to ${replicas}`);
            setScaleOpen(false);
            onChanged?.();
          }}
        />
      )}

      <ConfirmModal
        isOpen={restartOpen}
        onClose={() => setRestartOpen(false)}
        onConfirm={async () => {
          const ok = await run(`Could not restart ${group.name}`, `${group.name} restarting`, () => restartReplicaGroup(group.id));
          if (ok) setRestartOpen(false);
        }}
        isLoading={busy}
        title={`Restart ${group.name}?`}
        message="Every replica is replaced, one batch at a time, within the group's max-unavailable limit. Replicas are briefly down during each batch."
        confirmText="Restart"
      />

      {deleteOpen && (
        <DeleteReplicaDialog
          groupName={group.name}
          onClose={() => setDeleteOpen(false)}
          onSubmit={async (mode) => {
            const res = await deleteReplicaGroup(group.id, mode);
            const left = res?.data?.left?.length ?? 0;
            toast.success(left > 0 ? `${group.name} deleted; ${left} container${left === 1 ? '' : 's'} left running` : `${group.name} deleted`);
            setDeleteOpen(false);
            onChanged?.();
          }}
        />
      )}

      {editOpen && (
        <ReplicaGroupForm
          mode="edit"
          group={group}
          hosts={hosts}
          onClose={() => setEditOpen(false)}
          onSaved={() => {
            setEditOpen(false);
            onChanged?.();
          }}
        />
      )}
    </section>
  );
};

/** Delete with an explicit choice: remove the replica containers (server default) or keep them running. */
export const DeleteReplicaDialog = ({
  groupName,
  onClose,
  onSubmit,
}: {
  groupName: string;
  onClose: () => void;
  onSubmit: (mode: ReplicaDeleteMode) => Promise<void>;
}) => {
  const [mode, setMode] = useState<ReplicaDeleteMode>('remove');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [busy, onClose]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await onSubmit(mode);
    } catch (err) {
      setError(getApiErrorMessage(err, `Could not delete ${groupName}`));
    } finally {
      setBusy(false);
    }
  };

  const options: { value: ReplicaDeleteMode; label: string; hint: string }[] = [
    { value: 'remove', label: 'Remove containers', hint: 'Stops and removes every replica. This is the default.' },
    { value: 'keep', label: 'Keep containers', hint: 'Deletes the group only. Its containers keep running but are no longer reconciled.' },
  ];

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim/60 p-4" role="presentation">
      <div role="dialog" aria-modal="true" aria-labelledby="replica-delete-title" className="w-full max-w-md rounded-ui border border-border bg-surface shadow-xl">
        <form onSubmit={submit} noValidate className="space-y-3 p-4">
          <div className="flex items-center justify-between">
            <h2 id="replica-delete-title" className="text-sm font-semibold text-ink">Delete {groupName}?</h2>
            <button type="button" onClick={onClose} disabled={busy} aria-label="Close" className="rounded-md p-1 text-ink-muted hover:text-ink disabled:opacity-40">
              <XMarkIcon className="h-5 w-5" />
            </button>
          </div>
          <fieldset className="space-y-2">
            <legend className="mb-1 text-xs text-ink-muted">Containers</legend>
            {options.map((o) => (
              <label key={o.value} className="flex cursor-pointer items-start gap-2 rounded-ui border border-border p-2">
                <input
                  type="radio"
                  name="replica-delete-mode"
                  value={o.value}
                  checked={mode === o.value}
                  onChange={() => setMode(o.value)}
                  className="mt-0.5"
                />
                <span className="text-sm text-ink">
                  {o.label}
                  <span className="block text-xs text-ink-muted">{o.hint}</span>
                </span>
              </label>
            ))}
          </fieldset>
          {error && <p role="alert" className="text-xs text-critical">{error}</p>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={onClose} disabled={busy} className={buttonVariants({ variant: 'secondary', size: 'sm' })}>
              Cancel
            </button>
            <button type="submit" disabled={busy} className={buttonVariants({ variant: 'danger', size: 'sm' })}>
              {busy ? 'Deleting...' : 'Delete group'}
            </button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  );
};
