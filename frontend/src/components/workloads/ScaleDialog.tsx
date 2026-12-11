import { useEffect, useState, type FormEvent } from 'react';
import { createPortal } from 'react-dom';
import { XMarkIcon } from '@heroicons/react/24/outline';
import { getApiErrorMessage } from '../../services/api';
import { buttonVariants } from '../../lib/ui';
import { REPLICA_MAX_DESIRED, parseReplicaCount, replicaErrorBody } from '../../lib/replicaGroups';

interface ScaleDialogProps {
  groupName: string;
  /** Current desired count, prefilled. */
  current: number;
  onClose: () => void;
  /** Throw to keep the dialog open and show the message. */
  onSubmit: (replicas: number) => Promise<void>;
}

/** Scale a replica group to a count from 0 to REPLICA_MAX_DESIRED, validated before any request. */
export const ScaleDialog = ({ groupName, current, onClose, onSubmit }: ScaleDialogProps) => {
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
    const parsed = parseReplicaCount(draft);
    if ('error' in parsed) {
      setError(parsed.error);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onSubmit(parsed.value);
    } catch (err) {
      // A 400 carries the reason as a field error ("errors"); the summary in "error" is only "invalid replica count".
      setError(replicaErrorBody(err)?.errors[0]?.message ?? getApiErrorMessage(err, 'Scale failed.'));
    } finally {
      setBusy(false);
    }
  };

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-scrim/60 p-4" role="presentation">
      <div role="dialog" aria-modal="true" aria-labelledby="replica-scale-title" className="w-full max-w-sm rounded-ui border border-border bg-surface shadow-xl">
        <form onSubmit={submit} noValidate className="space-y-3 p-4">
          <div className="flex items-center justify-between">
            <h2 id="replica-scale-title" className="text-sm font-semibold text-ink">
              Scale {groupName}
            </h2>
            <button type="button" onClick={onClose} disabled={busy} aria-label="Close" className="rounded-md p-1 text-ink-muted hover:text-ink disabled:opacity-40">
              <XMarkIcon className="h-5 w-5" />
            </button>
          </div>
          <label className="flex flex-col gap-1 text-xs text-ink-muted">
            Replicas (0 to {REPLICA_MAX_DESIRED})
            <input
              type="number"
              inputMode="numeric"
              min={0}
              max={REPLICA_MAX_DESIRED}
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
