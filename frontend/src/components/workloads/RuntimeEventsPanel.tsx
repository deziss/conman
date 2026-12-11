import { useEffect, useState } from 'react';
import api, { getApiErrorMessage } from '../../services/api';
import type { ScopeEvent } from '../../types/workloads';
import { EventRow } from './ScopeEventTimeline';

interface RuntimeEventsPanelProps {
  hostId: string;
  containerId: string;
}

/**
 * Runtime events for one container, for users without the audit_logs entitlement.
 * These are what the runtime observed (start, die with exit code, oom, kill);
 * they are not the audited record of who did what, which stays Enterprise-only.
 */
export const RuntimeEventsPanel = ({ hostId, containerId }: RuntimeEventsPanelProps) => {
  const [events, setEvents] = useState<ScopeEvent[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setEvents(null);
    setError(null);
    api
      .get(`/agents/${hostId}/containers/${containerId}/runtime-events`, { params: { limit: 200 } })
      .then(({ data }) => {
        if (!cancelled) setEvents(data?.events ?? []);
      })
      .catch((err) => {
        if (!cancelled) setError(getApiErrorMessage(err, 'Could not load runtime events'));
      });
    return () => {
      cancelled = true;
    };
  }, [hostId, containerId]);

  return (
    <section aria-label="Runtime events" className="space-y-3">
      <p className="text-xs text-ink-muted">
        Runtime events as the container runtime reported them. The audit trail of who made each change needs the audit log entitlement.
      </p>
      {error && <p className="text-xs text-critical">{error}</p>}
      {!error && events === null && <p className="text-sm text-ink-muted">Loading runtime events…</p>}
      {events?.length === 0 && <p className="text-sm text-ink-muted">No runtime events recorded for this container yet.</p>}
      {events && events.length > 0 && (
        <ol role="list" className="divide-y divide-border rounded-ui border border-border">
          {events.map((e) => (
            <EventRow key={e.id} event={e} />
          ))}
        </ol>
      )}
    </section>
  );
};
