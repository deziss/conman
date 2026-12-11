import { Dialog, DialogPanel, DialogTitle } from '@headlessui/react';
import { XMarkIcon } from '@heroicons/react/24/outline';
import { Link } from 'react-router-dom';
import clsx from 'clsx';
import type { ScopePod } from '../../types/workloads';
import { blockTargetIce, focusRing } from '../../lib/ui';
import { crossHostContainerPath } from '../../lib/scopes';
import { ScopeEventTimeline } from './ScopeEventTimeline';
import { StateText } from './WorkloadTree';

interface PodDrawerProps {
  scopeKey: string;
  pod: ScopePod | null;
  onClose: () => void;
  /** Opens the consolidated log viewer filtered to this pod. Omit to hide the action. */
  onOpenLogs?: (pod: ScopePod) => void;
}

/**
 * Side drawer for one pod: its containers, restart count, labels and the
 * events that name this pod. Headless UI's Dialog supplies focus trapping and
 * Escape-to-close, so the drawer is keyboard-safe without extra wiring.
 */
export const PodDrawer = ({ scopeKey, pod, onClose, onOpenLogs }: PodDrawerProps) => (
  <Dialog open={pod !== null} onClose={onClose} className="relative z-40">
    <div className="fixed inset-0 bg-scrim/60" aria-hidden="true" />
    <div className="fixed inset-y-0 right-0 flex max-w-full">
      <DialogPanel className="flex h-full w-screen max-w-xl flex-col overflow-hidden border-l border-border bg-canvas shadow-lg">
        {pod && (
          <>
            <div className="flex items-start justify-between gap-3 border-b border-border px-5 py-4">
              <div className="min-w-0">
                <DialogTitle className="truncate font-mono text-base font-semibold text-ink" title={pod.name}>
                  {pod.name}
                </DialogTitle>
                <p className="mt-1 text-xs text-ink-muted">
                  namespace {pod.namespace || '—'} · {pod.host_name}
                </p>
              </div>
              <div className="flex shrink-0 items-center gap-2">
              {onOpenLogs && pod && (
                <button
                  type="button"
                  onClick={() => onOpenLogs(pod)}
                  className={clsx('rounded-ui border border-border px-2.5 py-1 text-xs text-ink transition-colors hover:bg-elevated', focusRing)}
                >
                  Logs
                </button>
              )}
              <button
                type="button"
                onClick={onClose}
                aria-label="Close pod details"
                className={clsx('rounded-ui p-1.5 text-ink-muted transition-colors hover:bg-elevated hover:text-ink', focusRing)}
              >
                <XMarkIcon className="h-5 w-5" />
              </button>
              </div>
            </div>

            <div className="flex-1 space-y-6 overflow-y-auto px-5 py-4">
              <dl className="grid grid-cols-3 divide-x divide-border rounded-ui border border-border text-sm">
                <div className="px-3 py-2">
                  <dt className="text-xs text-ink-muted">State</dt>
                  <dd className="mt-0.5"><StateText state={pod.state} /></dd>
                </div>
                <div className="px-3 py-2">
                  <dt className="text-xs text-ink-muted">Restarts</dt>
                  <dd className="mt-0.5 font-mono text-ink">{pod.restarts}</dd>
                </div>
                <div className="px-3 py-2">
                  <dt className="text-xs text-ink-muted">Containers</dt>
                  <dd className="mt-0.5 font-mono text-ink">{pod.containers.length}</dd>
                </div>
              </dl>

              <section aria-labelledby="pod-containers">
                <h3 id="pod-containers" className="mb-2 text-sm font-semibold text-ink">Containers</h3>
                {pod.containers.length === 0 ? (
                  <p className="text-sm text-ink-muted">No containers reported for this pod.</p>
                ) : (
                  <ul className="divide-y divide-border rounded-ui border border-border">
                    {pod.containers.map((c) => (
                      <li key={`${c.host_id}/${c.id}`} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                        <Link
                          to={crossHostContainerPath(c.host_id, c.id, c.namespace || undefined)}
                          className={clsx(blockTargetIce, 'min-w-0 truncate text-ink')}
                        >
                          {c.name}
                        </Link>
                        <span className="flex shrink-0 items-center gap-3 text-xs">
                          <StateText state={c.state} />
                          <span className="font-mono text-ink-muted">restarts {c.restart_count}</span>
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </section>

              {pod.labels && Object.keys(pod.labels).length > 0 && (
                <section aria-labelledby="pod-labels">
                  <h3 id="pod-labels" className="mb-2 text-sm font-semibold text-ink">Labels</h3>
                  <ul className="flex flex-wrap gap-1.5">
                    {Object.entries(pod.labels).map(([k, v]) => (
                      <li key={k} className="max-w-full truncate rounded-ui border border-border bg-elevated px-2 py-0.5 font-mono text-[11px] text-ink" title={`${k}=${v}`}>
                        {k}={v}
                      </li>
                    ))}
                  </ul>
                </section>
              )}

              <section aria-labelledby="pod-events">
                <h3 id="pod-events" className="mb-2 text-sm font-semibold text-ink">Events</h3>
                <ScopeEventTimeline scopeKey={scopeKey} fixed={{ pod: pod.name }} />
              </section>
            </div>
          </>
        )}
      </DialogPanel>
    </div>
  </Dialog>
);
