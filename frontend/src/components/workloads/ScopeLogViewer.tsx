interface ScopeLogViewerProps {
  scopeKey: string;
}

/**
 * Slot for the consolidated namespace log view. Phase 4 (2.0) replaces the body
 * with a fan-out stream merged by timestamp; the props and placement stay put.
 */
export const ScopeLogViewer = ({ scopeKey }: ScopeLogViewerProps) => (
  <section
    aria-labelledby="scope-logs-title"
    data-scope-key={scopeKey}
    className="rounded-ui border border-border bg-surface p-6"
  >
    <h2 id="scope-logs-title" className="text-base font-semibold text-ink">
      Consolidated logs are coming in 2.0
    </h2>
    <p className="mt-2 max-w-prose text-sm text-ink-muted">
      Live logs from every container in this namespace, merged by timestamp, will appear here. Until then, open a container to read its own logs.
    </p>
  </section>
);
