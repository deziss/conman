import { useEffect, useState } from 'react';
import { useParams, Link, useSearchParams } from 'react-router-dom';
import { ContainerLogs } from '../components/ContainerLogs';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { ChevronLeftIcon } from '@heroicons/react/24/solid';
import { useHost } from '../contexts/HostContext';
import HostBadge from '../components/ui/HostBadge';
import api from '../services/api';

export const ContainerLogsPage = () => {
    const { id } = useParams<{ id: string }>();
    const [searchParams] = useSearchParams();
    const nsParam = searchParams.get('ns') ?? undefined;
    const { currentHost } = useHost();
    const [containerName, setContainerName] = useState<string | null>(null);

    // Plain fetch (no react-query: the app never installs a QueryClientProvider).
    // Best-effort — the log stream must work even if this request fails.
    useEffect(() => {
        if (!id || !currentHost?.id) return;
        let active = true;
        api.get(`/agents/${currentHost.id}/containers/${id}`, { params: nsParam ? { ns: nsParam } : undefined })
            .then(({ data }) => {
                if (!active) return;
                const raw = String(data?.Name ?? data?.name ?? '');
                if (raw) setContainerName(raw.replace(/^\//, ''));
            })
            .catch(() => { /* the header just falls back to the short id */ });
        return () => { active = false; };
    }, [id, currentHost?.id, nsParam]);

    if (!id) {
        return (
            <div className="p-6">
                <h1 className="page-title text-ink">Logs</h1>
                <p className="mt-2 text-sm text-critical">Invalid container ID.</p>
            </div>
        );
    }

    const subtitle = [
        containerName ? `Container ${id.substring(0, 12)}` : undefined,
        nsParam ? `Namespace ${nsParam}` : undefined,
    ].filter(Boolean).join(' · ');

    return (
        <div className="flex flex-col h-[calc(100vh-6rem)]">
            <header className="mb-4">
                <div className="flex items-center gap-3">
                     <Link
                        to="/containers"
                        aria-label="Back to containers"
                        className="p-2 rounded-ui text-ink-muted transition-colors hover:bg-elevated hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                     >
                        <ChevronLeftIcon className="w-5 h-5" />
                     </Link>
                     {/* One h1 per page: the dashboard layout renders <main> without
                         a heading, so the page owns it. The container name is kept
                         out of the heading so the accessible name stays "Logs". */}
                     <h1 className="page-title text-ink">Logs</h1>
                     <span className="rounded-ui border border-border bg-elevated px-2 py-0.5 text-[12px] num text-ink">
                        {containerName ?? id.substring(0, 12)}
                     </span>
                     {currentHost && (
                         <HostBadge name={currentHost.name} />
                     )}
                </div>
                <p className="mt-1 pl-11 text-sm text-ink-muted">
                    {subtitle || 'Live stdout and stderr for this container'}
                </p>
            </header>

            <div className="flex-1 min-h-0 bg-canvas rounded-ui overflow-hidden relative border border-border">
                 <ErrorBoundary name="ContainerLogs">
                    <ContainerLogs containerId={id} agentId={currentHost?.id} />
                 </ErrorBoundary>
            </div>
        </div>
    );
};
