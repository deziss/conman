import { Link } from 'react-router-dom';
import { clsx } from 'clsx';
import { useHost } from '../contexts/HostContext';
import { HistoryPanel } from '../components/dashboard/HistoryPanel';
import { actionArrow, inlineAction } from '../lib/ui';

/**
 * Analytics: the full time-series view that used to sit on the dashboard.
 *
 * The dashboard reports what the fleet is doing right now; this page is where
 * you go for how it got there. HistoryPanel already owns the time-range picker,
 * per-host selection and all twelve series, so the page deliberately stays thin
 * (a heading plus a pointer at the byte-level reports) rather than re-implementing
 * any of that.
 */
export const Analytics = () => {
  const { currentHost } = useHost();

  return (
    <div className="p-4 sm:p-6 space-y-5 animate-fade-in">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <div>
          <h1 className="page-title text-ink">Analytics</h1>
          <p className="text-sm text-ink-muted">
            {currentHost?.name ? `${currentHost.name}: ` : ''}
            CPU, memory, disk, network and container counts sampled over time.
          </p>
        </div>
        <Link
          to="/reports"
          className={clsx(inlineAction({ tone: 'copper' }), 'group inline-flex flex-none items-center gap-1.5 text-xs font-medium')}
        >
          Byte-level reports
          <span aria-hidden className={actionArrow}>&rarr;</span>
        </Link>
      </div>

      {/* The page heading already describes this content, so the panel drops its
          own "History" title and keeps only the time-range controls. */}
      <HistoryPanel agentId={currentHost?.id} showTitle={false} />
    </div>
  );
};

export default Analytics;
