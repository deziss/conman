import { useState } from 'react';
import { Popover, PopoverButton, PopoverPanel } from '@headlessui/react';
import { ClipboardDocumentIcon, CheckIcon } from '@heroicons/react/24/outline';
import toast from 'react-hot-toast';
import api, { getApiErrorMessage } from '../../services/api';
import type { KubectlHint as Hint } from '../../types/workloads';
import { focusRing, inlineAction } from '../../lib/ui';
import clsx from 'clsx';

interface KubectlHintProps {
  scopeKey: string;
  pod?: string;
  workload?: string;
  /** Override the trigger text. */
  label?: string;
}

/**
 * Operations Conman does not perform itself (scale, rollout, pod delete) are
 * handed to kubectl. The hints come from the server so they name the real
 * pod, namespace and workload.
 */
export const KubectlHint = ({ scopeKey, pod, workload, label = 'kubectl' }: KubectlHintProps) => {
  const [hints, setHints] = useState<Hint[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState<string | null>(null);

  const load = async () => {
    if (hints || error) return;
    try {
      const { data } = await api.get('/scopes/kubectl-hints', { params: { key: scopeKey, pod, workload } });
      setHints(data?.hints ?? []);
    } catch (err) {
      setError(getApiErrorMessage(err, 'Could not load kubectl hints'));
    }
  };

  const copy = async (command: string) => {
    try {
      await navigator.clipboard.writeText(command);
      setCopied(command);
      toast.success('Command copied');
      setTimeout(() => setCopied((c) => (c === command ? null : c)), 1500);
    } catch {
      toast.error('Copy failed. Select the command and copy it manually.');
    }
  };

  // Only Kubernetes namespaces have kubectl objects behind them. A conman, compose or swarm scope
  // offering "kubectl" would hand out commands that refer to nothing.
  if (!scopeKey.startsWith('k8s/')) return null;

  return (
    <Popover className="relative inline-block">
      <PopoverButton onClick={load} className={clsx(inlineAction(), 'text-xs', focusRing)}>
        {label}
      </PopoverButton>
      <PopoverPanel
        anchor="bottom start"
        className="z-30 mt-2 w-[min(28rem,90vw)] rounded-ui border border-border-strong bg-elevated p-3 shadow-lg"
      >
        <p className="mb-2 text-xs text-ink-muted">Run these with kubectl. Conman does not change Kubernetes objects.</p>
        {error && <p className="text-xs text-critical">{error}</p>}
        {!error && hints === null && <p className="text-xs text-ink-muted">Loading hints…</p>}
        {hints?.length === 0 && <p className="text-xs text-ink-muted">No kubectl hints for this scope.</p>}
        <ul className="space-y-2">
          {hints?.map((h) => (
            <li key={`${h.label}:${h.command}`} className="rounded-ui border border-border bg-surface p-2">
              <div className="flex items-start justify-between gap-2">
                <span className="text-xs font-medium text-ink">{h.label}</span>
                <button
                  type="button"
                  onClick={() => copy(h.command)}
                  aria-label={`Copy command: ${h.label}`}
                  className={clsx(
                    'inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs text-ink-muted transition-colors hover:bg-ice/10 hover:text-ice',
                    focusRing,
                  )}
                >
                  {copied === h.command ? (
                    <CheckIcon className="h-3.5 w-3.5" />
                  ) : (
                    <ClipboardDocumentIcon className="h-3.5 w-3.5" />
                  )}
                  {copied === h.command ? 'Copied' : 'Copy'}
                </button>
              </div>
              <code className="mt-1 block break-all font-mono text-[12px] text-ink">{h.command}</code>
            </li>
          ))}
        </ul>
      </PopoverPanel>
    </Popover>
  );
};
