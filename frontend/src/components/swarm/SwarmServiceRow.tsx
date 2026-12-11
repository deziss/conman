import { useEffect, useState, type FormEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import clsx from 'clsx';
import toast from 'react-hot-toast';
import { ArrowPathIcon, ArrowUturnLeftIcon, ClockIcon, DocumentTextIcon, ScaleIcon, XMarkIcon } from '@heroicons/react/24/outline';
import api, { getApiErrorMessage } from '../../services/api';
import type { SwarmTask, SwarmTasksResponse } from '../../types/swarm';
import { buttonVariants, focusRing } from '../../lib/ui';
import {
  SWARM_MAX_REPLICAS,
  parseSwarmReplicas,
  swarmActionBlockReason,
  swarmScaleBlockReason,
  swarmServiceLogsUrl,
  swarmServicePath,
} from '../../lib/swarm';
import type { Host } from '../../types/host';
import type { SwarmCluster } from '../../types/swarm';
import { ConfirmModal } from '../ui/ConfirmModal';

/** Lines kept in the logs drawer. Older lines are dropped from the head. */
export const SWARM_LOG_CAP = 2000;

/** Swarm context the namespace page hands to the workload tree for a swarm scope. */
export interface SwarmScopeContext {
  clusterId: string;
  /** Null until the first cluster load completes. */
  cluster: SwarmCluster | null;
  hosts: Host[];
  /** Licence check: the `swarm` feature. */
  entitled: boolean;
}

interface SwarmServiceRowProps {
  scope: SwarmScopeContext;
  serviceName: string;
  /** Desired and running counts from the scope snapshot. */
  desired: number | null;
  running: number;
  onChanged?: () => void;
}

const UPDATE_STATE_LABEL: Record<string, string> = {
  updating: 'Updating',
  paused: 'Paused',
  completed: 'Update completed',
  rollback_started: 'Rolling back',
  rollback_paused: 'Rollback paused',
  rollback_completed: 'Rolled back',
};

const UPDATE_STATE_WARNING = new Set(['updating', 'paused', 'rollback_started', 'rollback_paused']);

const updateStateTone = (state: string): string =>
  UPDATE_STATE_WARNING.has(state)
    ? 'border-warning/30 bg-warning/10 text-warning'
    : 'border-border bg-elevated text-ink-muted';

/**
 * Desired vs running replicas, the update state badge and the operator actions for one
 * swarm service. Rendered by the workload tree for workloads of kind "service" in a swarm scope.
 */
export const SwarmServiceRow = ({ scope, serviceName, desired, running, onChanged }: SwarmServiceRowProps) => {
  const service = scope.cluster?.services.find((s) => s.name === serviceName);
  const blockReason = swarmActionBlockReason({
    entitled: scope.entitled,
    managers: scope.cluster?.managers ?? [],
    hosts: scope.hosts,
    service,
  });
  const [scaleOpen, setScaleOpen] = useState(false);
  const [confirm, setConfirm] = useState<'restart' | 'rollback' | null>(null);
  const [busy, setBusy] = useState(false);
  const [tasksOpen, setTasksOpen] = useState(false);
  const [logsOpen, setLogsOpen] = useState(false);

  const want = desired ?? service?.desired ?? null;
  const have = service?.running ?? running;
  const short = want !== null && have < want;
  const scaleReason = service ? swarmScaleBlockReason(service.mode) : null;
  const scaleDisabled = blockReason !== null || scaleReason !== null;
  const actionDisabledTitle = blockReason ?? undefined;

  const post = async (op: 'restart' | 'rollback', message: string) => {
    if (!service) return;
    setBusy(true);
    try {
      await api.post(swarmServicePath(scope.clusterId, service.id, op));
      toast.success(message);
      setConfirm(null);
      onChanged?.();
    } catch (err) {
      toast.error(getApiErrorMessage(err, `Could not ${op} ${serviceName}`));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <div className="ml-auto flex flex-wrap items-center gap-x-3 gap-y-1">
        <span
          className={clsx('font-mono text-xs tabular-nums', short ? 'text-warning' : 'text-ink-muted')}
          title="running / desired replicas"
          data-testid="swarm-replicas"
        >
          {have}/{want ?? '—'}
        </span>
        {service?.mode && service.mode !== 'replicated' && (
          <span className="text-xs text-ink-muted" data-testid="swarm-mode">{service.mode}</span>
        )}
        {service?.update_state && (
          <span
            className={clsx('rounded-ui border px-1.5 py-0.5 text-[11px] font-medium', updateStateTone(service.update_state))}
            title={service.update_message || undefined}
            data-testid="swarm-update-state"
          >
            {UPDATE_STATE_LABEL[service.update_state] ?? service.update_state}
          </span>
        )}
        <div className="flex items-center gap-1">
          <ServiceActionButton
            label="Scale"
            icon={ScaleIcon}
            disabled={scaleDisabled}
            title={blockReason ?? scaleReason ?? undefined}
            onClick={() => setScaleOpen(true)}
          />
          <ServiceActionButton
            label="Restart"
            icon={ArrowPathIcon}
            disabled={blockReason !== null}
            title={actionDisabledTitle}
            onClick={() => setConfirm('restart')}
          />
          <ServiceActionButton
            label="Rollback"
            icon={ArrowUturnLeftIcon}
            disabled={blockReason !== null}
            title={actionDisabledTitle}
            onClick={() => setConfirm('rollback')}
          />
          <ServiceActionButton label="Tasks" icon={ClockIcon} disabled={blockReason !== null} title={actionDisabledTitle} onClick={() => setTasksOpen(true)} />
          <ServiceActionButton label="Logs" icon={DocumentTextIcon} disabled={blockReason !== null} title={actionDisabledTitle} onClick={() => setLogsOpen(true)} />
        </div>
      </div>

      {scaleOpen && service && (
        <SwarmScaleDialog
          serviceName={serviceName}
          current={want ?? service.desired}
          onClose={() => setScaleOpen(false)}
          onSubmit={async (replicas) => {
            await api.post(swarmServicePath(scope.clusterId, service.id, 'scale'), { replicas });
            toast.success(`${serviceName} scaled to ${replicas}`);
            setScaleOpen(false);
            onChanged?.();
          }}
        />
      )}

      <ConfirmModal
        isOpen={confirm !== null}
        onClose={() => setConfirm(null)}
        onConfirm={() => post(confirm === 'rollback' ? 'rollback' : 'restart', confirm === 'rollback' ? `${serviceName} rolled back` : `${serviceName} restarting`)}
        isLoading={busy}
        isDestructive={confirm === 'rollback'}
        title={confirm === 'rollback' ? `Roll back ${serviceName}?` : `Restart ${serviceName}?`}
        message={
          confirm === 'rollback'
            ? 'The service returns to its previous spec. Tasks are replaced by the rollback update.'
            : 'Every task is replaced (force update). Swarm reschedules them in the service update order.'
        }
        confirmText={confirm === 'rollback' ? 'Rollback' : 'Restart'}
      />

      {tasksOpen && (
        <SwarmTasksDrawer
          title={`Tasks: ${serviceName}`}
          clusterId={scope.clusterId}
          serviceId={service?.id ?? ''}
          onClose={() => setTasksOpen(false)}
        />
      )}

      {logsOpen && (
        <SwarmLogsDrawer
          title={`Logs: ${serviceName}`}
          clusterId={scope.clusterId}
          serviceId={service?.id ?? ''}
          onClose={() => setLogsOpen(false)}
        />
      )}
    </>
  );
};

const ServiceActionButton = ({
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
    aria-label={`${label} service`}
    className={clsx(
      'inline-flex items-center gap-1 rounded-ui border border-border px-2 py-0.5 text-xs text-ink transition-colors hover:bg-elevated disabled:cursor-not-allowed disabled:opacity-40 disabled:hover:bg-transparent',
      focusRing,
    )}
  >
    <Icon className="h-3.5 w-3.5" aria-hidden="true" />
    {label}
  </button>
);

/** Scale dialog: one integer 0..1000, validated before the request is sent. */
export const SwarmScaleDialog = ({
  serviceName,
  current,
  onClose,
  onSubmit,
}: {
  serviceName: string;
  current: number;
  onClose: () => void;
  onSubmit: (replicas: number) => Promise<void>;
}) => {
  const [draft, setDraft] = useState(String(current));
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
    const parsed = parseSwarmReplicas(draft);
    if ('error' in parsed) {
      setError(parsed.error);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onSubmit(parsed.value);
    } catch (err) {
      setError(getApiErrorMessage(err, 'Scale failed.'));
    } finally {
      setBusy(false);
    }
  };

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim/60 p-4" role="presentation">
      <div role="dialog" aria-modal="true" aria-labelledby="swarm-scale-title" className="w-full max-w-sm rounded-ui border border-border bg-surface shadow-xl">
        <form onSubmit={submit} noValidate className="space-y-3 p-4">
          <div className="flex items-center justify-between">
            <h2 id="swarm-scale-title" className="text-sm font-semibold text-ink">
              Scale {serviceName}
            </h2>
            <button type="button" onClick={onClose} disabled={busy} aria-label="Close" className="rounded-md p-1 text-ink-muted hover:text-ink disabled:opacity-40">
              <XMarkIcon className="h-5 w-5" />
            </button>
          </div>
          <label className="flex flex-col gap-1 text-xs text-ink-muted">
            Replicas (0 to {SWARM_MAX_REPLICAS})
            <input
              type="number"
              inputMode="numeric"
              min={0}
              max={SWARM_MAX_REPLICAS}
              step={1}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              aria-label="Replicas"
              aria-invalid={error !== null}
              className="rounded-md border border-border-strong bg-canvas px-2 py-1 font-mono text-sm text-ink"
            />
          </label>
          {error && <p role="alert" className="text-xs text-critical">{error}</p>}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={onClose} disabled={busy} className={buttonVariants({ variant: 'secondary', size: 'sm' })}>
              Cancel
            </button>
            <button type="submit" disabled={busy} className={buttonVariants({ variant: 'primary', size: 'sm' })}>
              {busy ? 'Scaling...' : 'Scale'}
            </button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  );
};

const SwarmDrawer = ({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) => {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);

  return createPortal(
    <div className="fixed inset-0 z-50 flex justify-end bg-scrim/60" role="presentation" onClick={onClose}>
      <aside
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        className="flex h-full w-full max-w-2xl flex-col border-l border-border bg-surface shadow-xl"
      >
        <header className="flex items-center justify-between border-b border-border px-4 py-3">
          <h2 className="truncate text-sm font-semibold text-ink">{title}</h2>
          <button type="button" onClick={onClose} aria-label="Close" className="rounded-md p-1 text-ink-muted hover:text-ink">
            <XMarkIcon className="h-5 w-5" />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-auto p-4">{children}</div>
      </aside>
    </div>,
    document.body,
  );
};

/** Lists the tasks of one service from the tasks endpoint. */
export const SwarmTasksDrawer = ({
  title,
  clusterId,
  serviceId,
  onClose,
}: {
  title: string;
  clusterId: string;
  serviceId: string;
  onClose: () => void;
}) => {
  const [tasks, setTasks] = useState<SwarmTask[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!serviceId) return;
    let alive = true;
    api
      .get<SwarmTasksResponse>(swarmServicePath(clusterId, serviceId, 'tasks'))
      .then(({ data }) => {
        if (alive) setTasks(Array.isArray(data?.tasks) ? data.tasks : []);
      })
      .catch((err) => {
        if (alive) setError(getApiErrorMessage(err, 'Could not load tasks'));
      });
    return () => {
      alive = false;
    };
  }, [clusterId, serviceId]);

  return (
    <SwarmDrawer title={title} onClose={onClose}>
      {error && <p role="alert" className="text-sm text-critical">{error}</p>}
      {!error && tasks === null && <p className="text-sm text-ink-muted">Loading tasks...</p>}
      {tasks && tasks.length === 0 && <p className="text-sm text-ink-muted">This service has no tasks.</p>}
      {tasks && tasks.length > 0 && (
        <table className="w-full text-left text-xs">
          <thead className="text-ink-muted">
            <tr>
              <th className="py-1 pr-3 font-medium">Slot</th>
              <th className="py-1 pr-3 font-medium">Node</th>
              <th className="py-1 pr-3 font-medium">State</th>
              <th className="py-1 pr-3 font-medium">Desired</th>
              <th className="py-1 pr-3 font-medium">Message</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {tasks.map((t) => (
              <tr key={t.id} data-testid="swarm-task-row">
                <td className="py-1.5 pr-3 font-mono tabular-nums text-ink">{t.slot}</td>
                <td className="py-1.5 pr-3 font-mono text-ink-muted">{t.node_id.slice(0, 12)}</td>
                <td className={clsx('py-1.5 pr-3', t.state === 'running' ? 'text-healthy' : t.error ? 'text-critical' : 'text-ink')}>
                  {t.state}
                </td>
                <td className="py-1.5 pr-3 text-ink-muted">{t.desired_state}</td>
                <td className="py-1.5 pr-3 text-ink-muted">
                  {t.error || t.message || '—'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </SwarmDrawer>
  );
};

/** Single text stream from the service logs WebSocket. Text frames are split into lines. */
export const SwarmLogsDrawer = ({
  title,
  clusterId,
  serviceId,
  onClose,
}: {
  title: string;
  clusterId: string;
  serviceId: string;
  onClose: () => void;
}) => {
  const [lines, setLines] = useState<string[]>([]);
  const [status, setStatus] = useState<'connecting' | 'live' | 'closed' | 'error'>('connecting');

  useEffect(() => {
    if (!serviceId) return;
    const token = localStorage.getItem('token') ?? '';
    const socket = new WebSocket(
      swarmServiceLogsUrl({
        clusterId,
        serviceId,
        token,
        protocol: window.location.protocol,
        host: window.location.host,
      }),
    );
    socket.onopen = () => setStatus('live');
    socket.onmessage = (msg: MessageEvent) => {
      const text = String(msg.data);
      const next = text.split(/\r?\n/).filter((l) => l !== '');
      if (next.length === 0) return;
      setLines((prev) => {
        const merged = prev.concat(next);
        return merged.length > SWARM_LOG_CAP ? merged.slice(merged.length - SWARM_LOG_CAP) : merged;
      });
    };
    socket.onerror = () => setStatus('error');
    socket.onclose = () => setStatus((s) => (s === 'error' ? s : 'closed'));
    return () => {
      socket.onopen = null;
      socket.onmessage = null;
      socket.close();
    };
  }, [clusterId, serviceId]);

  return (
    <SwarmDrawer title={title} onClose={onClose}>
      <p className="mb-2 text-xs text-ink-muted" role="status">
        {status === 'live' ? 'Live' : status === 'connecting' ? 'Connecting...' : status === 'error' ? 'Connection error' : 'Closed'}
      </p>
      <pre className="whitespace-pre-wrap break-all rounded-ui border border-border bg-canvas p-3 font-mono text-xs text-ink" data-testid="swarm-log-lines">
        {lines.join('\n')}
      </pre>
    </SwarmDrawer>
  );
};
