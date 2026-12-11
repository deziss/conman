import { useEffect, useState, type FormEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import clsx from 'clsx';
import toast from 'react-hot-toast';
import { XMarkIcon } from '@heroicons/react/24/outline';
import { getApiErrorMessage } from '../../services/api';
import type { Host } from '../../types/host';
import type { ReplicaGroup, ReplicaGroupView } from '../../types/replicaGroups';
import { buttonVariants, controlBase, focusRing } from '../../lib/ui';
import {
  FORM_ERROR_KEY,
  REPLICA_MAX_DESIRED,
  REPLICA_RESTART_POLICIES,
  REPLICA_STRATEGIES,
  buildReplicaDraft,
  createReplicaGroup,
  emptyReplicaForm,
  hostCreateHint,
  mapServerFieldErrors,
  replicaErrorBody,
  replicaFormFromGroup,
  replicaUpdateBody,
  updateReplicaGroup,
  validateReplicaGroup,
  type FieldErrors,
  type ReplicaFormState,
} from '../../lib/replicaGroups';

interface ReplicaGroupFormProps {
  mode: 'create' | 'edit';
  /** The group being edited. Required in edit mode. */
  group?: ReplicaGroup | ReplicaGroupView;
  /** Dashboard hosts, for the placement picker. */
  hosts: Host[];
  defaultNamespace?: string;
  onClose: () => void;
  onSaved: (saved: ReplicaGroupView | ReplicaGroup) => void;
}

const HINT_TONE = {
  ok: 'text-ink-muted',
  warn: 'text-warning',
  block: 'text-critical',
} as const;

/**
 * Create or edit a replica group. Local checks run first, then POST /replica-groups/validate, then the
 * write. Server field errors are shown on the matching input.
 */
export const ReplicaGroupForm = ({ mode, group, hosts, defaultNamespace, onClose, onSaved }: ReplicaGroupFormProps) => {
  const isEdit = mode === 'edit' && group !== undefined;
  const [form, setForm] = useState<ReplicaFormState>(() =>
    isEdit && group ? replicaFormFromGroup(group) : emptyReplicaForm(defaultNamespace ?? 'default'),
  );
  const [errors, setErrors] = useState<FieldErrors>({});
  const [busy, setBusy] = useState(false);
  const [phase, setPhase] = useState<'idle' | 'validating' | 'saving'>('idle');

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [busy, onClose]);

  const set = <K extends keyof ReplicaFormState>(key: K, value: ReplicaFormState[K]) =>
    setForm((prev) => ({ ...prev, [key]: value }));

  const toggleHost = (id: string) =>
    setForm((prev) => ({
      ...prev,
      hostIds: prev.hostIds.includes(id) ? prev.hostIds.filter((h) => h !== id) : [...prev.hostIds, id],
    }));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const built = buildReplicaDraft(form, hosts);
    if (!built.draft) {
      setErrors(built.errors);
      return;
    }
    const draft = built.draft;
    setBusy(true);
    setErrors({});
    try {
      setPhase('validating');
      // An edit sends the group's id so the server does not report its own name as a duplicate.
      const verdict = await validateReplicaGroup(draft, isEdit && group ? group.id : undefined);
      if (!verdict.ok) {
        setErrors(mapServerFieldErrors(verdict.errors));
        return;
      }
      setPhase('saving');
      if (isEdit && group) {
        const saved = await updateReplicaGroup(group.id, replicaUpdateBody(draft));
        toast.success(`${group.name} updated`);
        onSaved(saved);
      } else {
        const saved = await createReplicaGroup(draft);
        toast.success(`${draft.name} created`);
        onSaved(saved);
      }
    } catch (err) {
      const body = replicaErrorBody(err);
      if (body && body.errors.length > 0) {
        setErrors(mapServerFieldErrors(body.errors));
      } else if (body?.status === 409) {
        setErrors({ name: body.message ?? 'A replica group with this name already exists in this namespace.' });
      } else {
        setErrors({ [FORM_ERROR_KEY]: getApiErrorMessage(err, 'Could not save the replica group.') });
      }
    } finally {
      setBusy(false);
      setPhase('idle');
    }
  };

  const formError = errors[FORM_ERROR_KEY];
  const errorCount = Object.keys(errors).length;
  const submitLabel = phase === 'validating' ? 'Checking...' : phase === 'saving' ? 'Saving...' : isEdit ? 'Save changes' : 'Create replica group';

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim/60 p-4" role="presentation">
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby="replica-form-title"
        className="flex max-h-[90vh] w-full max-w-2xl flex-col rounded-ui border border-border bg-surface shadow-xl"
      >
        <header className="flex items-center justify-between border-b border-border px-4 py-3">
          <h2 id="replica-form-title" className="text-sm font-semibold text-ink">
            {isEdit ? `Edit ${group?.name}` : 'New replica group'}
          </h2>
          <button type="button" onClick={onClose} disabled={busy} aria-label="Close" className="rounded-md p-1 text-ink-muted hover:text-ink disabled:opacity-40">
            <XMarkIcon className="h-5 w-5" />
          </button>
        </header>

        <form onSubmit={submit} noValidate className="min-h-0 flex-1 space-y-5 overflow-auto p-4">
          {errorCount > 0 && (
            <p role="alert" className="rounded-ui border border-critical/30 bg-critical/10 px-3 py-2 text-xs text-critical">
              {formError ?? `Fix ${errorCount === 1 ? 'the highlighted field' : `${errorCount} highlighted fields`} to continue.`}
            </p>
          )}

          <fieldset className="grid gap-3 sm:grid-cols-2">
            <legend className="mb-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">Identity</legend>
            <Field id="rg-name" label="Name" error={errors.name} hint="Unique within the namespace. Cannot change after create.">
              <input id="rg-name" className={controlBase} value={form.name} disabled={isEdit} onChange={(e) => set('name', e.target.value)} aria-invalid={!!errors.name} aria-describedby={errors.name ? 'rg-name-error' : undefined} />
            </Field>
            <Field id="rg-namespace" label="Namespace" error={errors.namespace}>
              <input id="rg-namespace" className={controlBase} value={form.namespace} disabled={isEdit} onChange={(e) => set('namespace', e.target.value)} aria-invalid={!!errors.namespace} />
            </Field>
          </fieldset>

          <fieldset className="grid gap-3">
            <legend className="mb-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">Template</legend>
            <Field id="rg-image" label="Image" error={errors['template.image']}>
              <input id="rg-image" className={controlBase} value={form.image} onChange={(e) => set('image', e.target.value)} aria-invalid={!!errors['template.image']} />
            </Field>
            <Field id="rg-cmd" label="Command" error={errors['template.cmd']} hint="One argument per line. Empty uses the image default.">
              <textarea id="rg-cmd" rows={2} className={clsx(controlBase, 'font-mono text-xs')} value={form.cmd} onChange={(e) => set('cmd', e.target.value)} />
            </Field>
            <Field id="rg-env" label="Environment" error={errors['template.env']} hint="One KEY=value per line.">
              <textarea id="rg-env" rows={3} className={clsx(controlBase, 'font-mono text-xs')} value={form.env} onChange={(e) => set('env', e.target.value)} aria-invalid={!!errors['template.env']} />
            </Field>
            <Field id="rg-ports" label="Ports" error={errors['template.ports']} hint="One [host:]container[/tcp|udp] per line. Host 0 or omitted picks a free port per replica.">
              <textarea id="rg-ports" rows={2} className={clsx(controlBase, 'font-mono text-xs')} value={form.ports} onChange={(e) => set('ports', e.target.value)} aria-invalid={!!errors['template.ports']} />
            </Field>
            <Field id="rg-volumes" label="Volumes" error={errors['template.volumes']} hint="One src:dst or src:dst:ro per line.">
              <textarea id="rg-volumes" rows={2} className={clsx(controlBase, 'font-mono text-xs')} value={form.volumes} onChange={(e) => set('volumes', e.target.value)} aria-invalid={!!errors['template.volumes']} />
            </Field>
            <Field id="rg-labels" label="Labels" error={errors['template.labels']} hint="One key=value per line. The io.conman. prefix is reserved.">
              <textarea id="rg-labels" rows={2} className={clsx(controlBase, 'font-mono text-xs')} value={form.labels} onChange={(e) => set('labels', e.target.value)} aria-invalid={!!errors['template.labels']} />
            </Field>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field id="rg-cpus" label="CPUs" error={errors['template.resources.cpus']}>
                <input id="rg-cpus" inputMode="decimal" className={controlBase} value={form.cpus} onChange={(e) => set('cpus', e.target.value)} aria-invalid={!!errors['template.resources.cpus']} />
              </Field>
              <Field id="rg-memory" label="Memory (MB)" error={errors['template.resources.memory_mb']}>
                <input id="rg-memory" inputMode="numeric" className={controlBase} value={form.memoryMb} onChange={(e) => set('memoryMb', e.target.value)} aria-invalid={!!errors['template.resources.memory_mb']} />
              </Field>
              <Field id="rg-restart" label="Restart policy" error={errors['template.restart_policy']}>
                <select id="rg-restart" className={controlBase} value={form.restartPolicy} onChange={(e) => set('restartPolicy', e.target.value)}>
                  {REPLICA_RESTART_POLICIES.map((p) => (
                    <option key={p} value={p}>{p}</option>
                  ))}
                </select>
              </Field>
              <Field id="rg-network" label="Network" error={errors['template.network']} hint="Optional. Empty uses the runtime default.">
                <input id="rg-network" className={controlBase} value={form.network} onChange={(e) => set('network', e.target.value)} aria-invalid={!!errors['template.network']} />
              </Field>
            </div>
          </fieldset>

          <fieldset className="grid gap-3">
            <legend className="mb-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">Placement</legend>
            <div className="space-y-1">
              <span className="text-xs text-ink-muted">Hosts</span>
              {hosts.length === 0 && <p className="text-xs text-ink-muted">No hosts are known to this dashboard yet.</p>}
              <ul className="divide-y divide-border rounded-ui border border-border" aria-label="Placement hosts">
                {[...hosts]
                  .sort((a, b) => a.name.localeCompare(b.name))
                  .map((h) => {
                    const hint = hostCreateHint(h);
                    const selected = form.hostIds.includes(h.id);
                    const blocked = hint.tone === 'block' && !selected;
                    return (
                      <li key={h.id} className="flex items-start gap-2 px-3 py-2">
                        <input
                          id={`rg-host-${h.id}`}
                          type="checkbox"
                          className="mt-0.5"
                          checked={selected}
                          disabled={blocked}
                          onChange={() => toggleHost(h.id)}
                        />
                        <label htmlFor={`rg-host-${h.id}`} className={clsx('min-w-0 flex-1 text-sm', blocked ? 'text-ink-muted' : 'text-ink')}>
                          {h.name}
                          <span className={clsx('block text-[11px]', HINT_TONE[hint.tone])} data-testid="host-hint">{hint.text}</span>
                        </label>
                      </li>
                    );
                  })}
              </ul>
              {errors['placement.host_ids'] && <p id="rg-host-error" className="text-xs text-critical">{errors['placement.host_ids']}</p>}
            </div>
            <div className="grid gap-3 sm:grid-cols-2">
              <Field id="rg-strategy" label="Strategy" error={errors['placement.strategy']} hint="Spread balances replicas across hosts. Pack fills the first host in the list.">
                <select id="rg-strategy" className={controlBase} value={form.strategy} onChange={(e) => set('strategy', e.target.value)}>
                  {REPLICA_STRATEGIES.map((s) => (
                    <option key={s} value={s}>{s}</option>
                  ))}
                </select>
              </Field>
            </div>
          </fieldset>

          <fieldset className="grid gap-3 sm:grid-cols-2">
            <legend className="mb-2 text-xs font-semibold uppercase tracking-wider text-ink-muted">Scale and rollout</legend>
            <Field id="rg-desired" label={`Desired replicas (0 to ${REPLICA_MAX_DESIRED})`} error={errors.desired}>
              <input id="rg-desired" type="number" min={0} max={REPLICA_MAX_DESIRED} step={1} className={controlBase} value={form.desired} onChange={(e) => set('desired', e.target.value)} aria-invalid={!!errors.desired} />
            </Field>
            <Field id="rg-max-unavailable" label="Max unavailable" error={errors['update.max_unavailable']} hint="Replicas that may be down during a rolling update.">
              <input id="rg-max-unavailable" type="number" min={1} step={1} className={controlBase} value={form.maxUnavailable} onChange={(e) => set('maxUnavailable', e.target.value)} aria-invalid={!!errors['update.max_unavailable']} />
            </Field>
            <Field id="rg-pause" label="Pause between batches (s)" error={errors['update.pause_seconds']}>
              <input id="rg-pause" type="number" min={0} step={1} className={controlBase} value={form.pauseSeconds} onChange={(e) => set('pauseSeconds', e.target.value)} aria-invalid={!!errors['update.pause_seconds']} />
            </Field>
          </fieldset>

          <div className="flex justify-end gap-2 border-t border-border pt-3">
            <button type="button" onClick={onClose} disabled={busy} className={buttonVariants({ variant: 'secondary', size: 'sm' })}>
              Cancel
            </button>
            <button type="submit" disabled={busy} className={buttonVariants({ variant: 'primary', size: 'sm' })}>
              {submitLabel}
            </button>
          </div>
        </form>
      </div>
    </div>,
    document.body,
  );
};

const Field = ({
  id,
  label,
  error,
  hint,
  children,
}: {
  id: string;
  label: string;
  error?: string;
  hint?: string;
  children: ReactNode;
}) => (
  <div className="flex min-w-0 flex-col gap-1">
    <label htmlFor={id} className={clsx('text-xs text-ink-muted', focusRing)}>
      {label}
    </label>
    {children}
    {error ? (
      <p id={`${id}-error`} className="text-xs text-critical">{error}</p>
    ) : (
      hint && <p className="text-[11px] text-ink-muted">{hint}</p>
    )}
  </div>
);
