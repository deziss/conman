import { Link, useLocation, useNavigate } from 'react-router-dom';
import {
  HomeIcon,
  ArrowLeftIcon,
  CubeIcon,
  ServerStackIcon,
  CircleStackIcon,
  SquaresPlusIcon,
} from '@heroicons/react/24/outline';
import { GlassCard } from '../components/ui/GlassCard';

/**
 * Catch-all for routes the app doesn't define.
 *
 * This used to render a bare "Work in Progress" line with no way out, which
 * turned every mistyped or stale URL into a dead end: the rail is still there,
 * but nothing on the page told you what happened or where to go. It names the
 * URL it could not match, because the usual cause is a link copied from an
 * older build, and seeing the path is what makes that obvious.
 *
 * The destinations below are the app's real top-level routes (see App.tsx), so
 * a visitor who arrived from a bookmark or a stale deep link can get back to
 * something useful in one click without hunting for the rail.
 */
const DESTINATIONS = [
  { to: '/containers', label: 'Containers', detail: 'Every container across the hosts', Icon: CubeIcon },
  { to: '/hosts', label: 'Hosts', detail: 'Connected containerd agents', Icon: ServerStackIcon },
  { to: '/namespaces', label: 'Namespaces', detail: 'Grouped workloads and stacks', Icon: CircleStackIcon },
  { to: '/images', label: 'Images', detail: 'Local image inventory per host', Icon: SquaresPlusIcon },
];

export const NotFound = () => {
  const location = useLocation();
  const navigate = useNavigate();

  return (
    <div className="mx-auto max-w-2xl p-4 sm:p-6">
      <GlassCard className="p-6 sm:p-8 text-center">
        <p className="num font-mono text-4xl font-bold text-copper" aria-hidden="true">404</p>
        <h1 className="page-title text-ink mt-3">No page at this address</h1>
        <p className="mt-2 text-sm text-ink-muted">
          <code className="px-1.5 py-0.5 rounded-ui bg-elevated text-ink font-mono text-xs break-all">
            {location.pathname}
          </code>{' '}
          isn&apos;t a route in Conman. It may have been renamed, or the link may be out of date.
        </p>

        <div className="mt-6 flex flex-wrap items-center justify-center gap-3">
          <button
            type="button"
            onClick={() => navigate(-1)}
            className="inline-flex items-center gap-2 px-4 py-2 rounded-ui border border-border text-sm text-ink hover:bg-elevated focus:outline-none focus-visible:ring-2 focus-visible:ring-ice transition-colors"
          >
            <ArrowLeftIcon className="w-4 h-4" />
            Go back
          </button>
          <Link
            to="/"
            className="inline-flex items-center gap-2 px-4 py-2 rounded-ui bg-copper text-copper-on text-sm font-medium hover:bg-copper-strong focus:outline-none focus-visible:ring-2 focus-visible:ring-ice transition-colors"
          >
            <HomeIcon className="w-4 h-4" />
            Dashboard
          </Link>
        </div>

        <nav aria-label="Other places in Conman" className="mt-8 text-left">
          <h2 className="text-xs font-semibold uppercase tracking-wider text-ink-muted">
            Or jump straight to
          </h2>
          <ul className="mt-3 grid grid-cols-1 sm:grid-cols-2 gap-2">
            {DESTINATIONS.map(({ to, label, detail, Icon }) => (
              <li key={to}>
                <Link
                  to={to}
                  className="flex items-start gap-3 rounded-ui border border-border px-3 py-2 hover:border-ice/60 hover:bg-elevated focus:outline-none focus-visible:ring-2 focus-visible:ring-ice transition-colors"
                >
                  <Icon className="mt-0.5 w-4 h-4 shrink-0 text-ice" />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium text-ink">{label}</span>
                    <span className="block text-xs text-ink-muted">{detail}</span>
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </nav>
      </GlassCard>
    </div>
  );
};

export default NotFound;
