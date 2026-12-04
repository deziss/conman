import { useParams, Link } from 'react-router-dom';
import { ContainerLogs } from '../components/ContainerLogs';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { ChevronLeftIcon } from '@heroicons/react/24/solid';
import { useHost } from '../contexts/HostContext';

export const ContainerLogsPage = () => {
    const { id } = useParams<{ id: string }>();
    const { currentHost } = useHost();

    if (!id) return <div>Invalid Container ID</div>;

    return (
        <div className="flex flex-col h-[calc(100vh-6rem)]">
            <div className="flex items-center space-x-4 mb-4">
                 <Link to="/containers" className="p-2 hover:bg-elevated dark:hover:bg-elevated rounded-lg text-ink-muted hover:text-ink transition-colors">
                    <ChevronLeftIcon className="w-5 h-5" />
                 </Link>
                 <h2 className="text-xl font-bold text-ink font-mono">
                    Logs: <span className="text-ice">{id.substring(0, 12)}</span>
                 </h2>
                 {currentHost && (
                     <span className="text-xs px-2.5 py-1 rounded-md bg-elevated text-ink-muted font-mono border border-border">
                         Host: {currentHost.name}
                     </span>
                 )}
            </div>
            
            <div className="flex-1 min-h-0 bg-canvas rounded-xl overflow-hidden relative border border-border shadow-sm">
                 <ErrorBoundary name="ContainerLogs">
                    <ContainerLogs containerId={id} agentId={currentHost?.id} />
                 </ErrorBoundary>
            </div>
        </div>
    );
};
