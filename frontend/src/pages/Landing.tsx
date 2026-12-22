import { useEffect } from 'react';
import { Link } from 'react-router-dom';
import {
  Square3Stack3DIcon,
  ServerIcon,
  CircleStackIcon,
  CommandLineIcon,
  ShareIcon,
  CodeBracketIcon,
  ClockIcon,
  ShieldCheckIcon,
  MoonIcon,
  SunIcon,
  ArrowRightIcon,
  CheckIcon,
} from '@heroicons/react/24/outline';
import { ConmanLogo, BrandWordmark } from '../components/ConmanLogo';
import { useTheme } from '../contexts/ThemeContext';
import { useAuth } from '../contexts/AuthContext';
import { formatTitle } from '../lib/usePageTitle';

/**
 * Public landing page. Deliberately self-contained: it must render for a
 * logged-out visitor with no token, no host selected and no API data, so it
 * never fetches. Every capability listed here is a route that actually exists
 * in App.tsx - no invented metrics, no testimonials, no roadmap promises.
 */
interface Capability {
  icon: typeof Square3Stack3DIcon;
  title: string;
  body: string;
}

const CAPABILITIES: Capability[] = [
  {
    icon: Square3Stack3DIcon,
    title: 'Containers',
    body: 'Every task across every registered host in one table - sortable CPU, memory and I/O, live state, and a terminal or log stream on any of them.',
  },
  {
    icon: ServerIcon,
    title: 'Multi-host fleet',
    body: 'A lightweight agent per machine reports inventory and metrics back to the control plane. Add a host from the browser and drill into one node or read the fleet as a whole.',
  },
  {
    icon: CircleStackIcon,
    title: 'containerd namespaces',
    body: 'Namespace-aware down to the CRI. Browse images, containers and objects per namespace instead of having them silently flattened into one default view.',
  },
  {
    icon: CommandLineIcon,
    title: 'Logs and exec',
    body: 'Stream logs with search and follow, or open an interactive shell against a running task without leaving the console or pasting SSH commands around.',
  },
  {
    icon: ShareIcon,
    title: 'Networks, volumes, images',
    body: 'Inspect attachments and live throughput on a network, see which task holds a volume, and read an image digest, size and provenance.',
  },
  {
    icon: CodeBracketIcon,
    title: 'Stacks',
    body: 'Deploy grouped workloads from a git repository or an archive, with long-running import, push and export work tracked to completion instead of timing out in the browser.',
  },
  {
    icon: ClockIcon,
    title: 'Audit trail',
    body: 'Who changed what, when, and against which host. Mutating operations land in a reviewable activity history.',
  },
  {
    icon: ShieldCheckIcon,
    title: 'Roles and sessions',
    body: 'Account-based access with admin and operator roles, session management, and per-user settings that survive a refresh.',
  },
];

const PRINCIPLES: { label: string; detail: string }[] = [
  {
    label: 'Speaks containerd directly',
    detail:
      'No Docker Engine dependency and no daemon shim. The agent talks to the containerd socket already running on your node.',
  },
  {
    label: 'Non-destructive by default',
    detail:
      'Inventory and metric collection never mutate a workload. Destructive actions are explicit, per-resource controls.',
  },
  {
    label: 'Self-hosted',
    detail:
      'The control plane runs inside your perimeter. No telemetry leaves the fleet and no container metadata goes to a third party.',
  },
  {
    label: 'Built for the terminal people',
    detail:
      'Dense, monospace-aligned numbers, keyboard-operable tables and a dark-first instrument surface. A console, not a dashboard toy.',
  },
];

export const Landing = () => {
  const { isAuthenticated } = useAuth();
  const { theme, toggleTheme } = useTheme();

  useEffect(() => {
    document.title = formatTitle();
  }, []);

  return (
    <div className="min-h-screen bg-canvas">
      <a
        href="#landing-main"
        className="sr-only focus:not-sr-only focus:absolute focus:left-4 focus:top-4 focus:z-50 focus:rounded-ui focus:bg-elevated focus:px-3 focus:py-2 focus:text-ink"
      >
        Skip to content
      </a>

      <header className="sticky top-0 z-40 border-b border-border bg-canvas">
        <div className="mx-auto flex h-14 max-w-6xl items-center justify-between gap-4 px-4 sm:px-6">
          <ConmanLogo size="sm" showText />
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={toggleTheme}
              className="rounded-ui border border-border p-1.5 text-ink-muted transition-colors hover:bg-elevated hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
            >
              {theme === 'dark' ? (
                <SunIcon className="h-4 w-4" aria-hidden="true" />
              ) : (
                <MoonIcon className="h-4 w-4" aria-hidden="true" />
              )}
              <span className="sr-only">
                Switch to {theme === 'dark' ? 'light' : 'dark'} theme
              </span>
            </button>
            {isAuthenticated ? (
              <Link
                to="/"
                className="inline-flex items-center gap-1.5 rounded-ui bg-copper px-3 py-1.5 text-on-accent transition-[filter] hover:brightness-110 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
              >
                Open console
                <ArrowRightIcon className="h-3.5 w-3.5" aria-hidden="true" />
              </Link>
            ) : (
              <>
                <Link
                  to="/login"
                  className="rounded-ui border border-border-strong px-3 py-1.5 text-ink transition-colors hover:bg-elevated focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                >
                  Sign in
                </Link>
                <Link
                  to="/login"
                  className="hidden items-center gap-1.5 rounded-ui bg-copper px-3 py-1.5 text-on-accent transition-[filter] hover:brightness-110 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice sm:inline-flex"
                >
                  Get started
                  <ArrowRightIcon className="h-3.5 w-3.5" aria-hidden="true" />
                </Link>
              </>
            )}
          </div>
        </div>
      </header>

      <main id="landing-main">
        <section className="border-b border-border">
          <div className="mx-auto max-w-6xl px-4 py-16 sm:px-6 sm:py-24">
            <div className="grid items-center gap-12 lg:grid-cols-[minmax(0,1.15fr)_minmax(0,1fr)]">
              <div className="max-w-3xl">
              <p className="num text-[11px] uppercase tracking-[0.18em] text-copper">
                Container Operations Console
              </p>
              <h1 className="mt-4 text-4xl font-semibold leading-[1.1] tracking-tight text-ink sm:text-5xl">
                One console for every containerd host you run.
              </h1>
              <p className="mt-5 max-w-2xl text-[15px] leading-relaxed text-ink">
                Conman gives an operator a single instrument surface over a fleet of
                containerd machines: live inventory, resource pressure, namespaces,
                images, networks, volumes, stacks, logs and exec. Without a Docker
                daemon anywhere in the path.
              </p>
              <div className="mt-8 flex flex-wrap items-center gap-3">
                <Link
                  to="/login"
                  className="inline-flex items-center gap-2 rounded-ui bg-copper px-4 py-2 text-[13px] font-medium text-on-accent transition-[filter] hover:brightness-110 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                >
                  Sign in to your console
                  <ArrowRightIcon className="h-4 w-4" aria-hidden="true" />
                </Link>
                <a
                  href="#capabilities"
                  className="inline-flex items-center gap-2 rounded-ui border border-border-strong px-4 py-2 text-[13px] font-medium text-ink transition-colors hover:bg-elevated focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                >
                  What it does
                </a>
              </div>
              <p className="mt-5 text-[12px] text-ink-muted">
                Self-hosted. Your control plane, your network, your container metadata.
              </p>
            </div>

              {/* Static mock of the inventory table. Decorative: it mirrors the
                  real Containers screen so a visitor recognises the product, and
                  carries no information a screen reader needs to hear twice. */}
              <div
                aria-hidden="true"
                className="hidden rounded-ui border border-border bg-elevated p-4 shadow-lg lg:block"
              >
                <div className="flex items-center justify-between border-b border-border pb-3">
                  <span className="num text-[11px] uppercase tracking-[0.14em] text-ink-muted">
                    fleet / containers
                  </span>
                  <span className="inline-flex items-center gap-1.5 rounded-full border border-healthy/30 bg-healthy/10 px-2 py-0.5 text-[11px] text-healthy">
                    <span className="h-1.5 w-1.5 rounded-full bg-healthy" />
                    3 hosts online
                  </span>
                </div>
                <div className="grid grid-cols-[1fr_auto_auto] gap-x-4 border-b border-border py-2 text-[11px] uppercase tracking-[0.12em] text-ink-muted">
                  <span>Container</span>
                  <span className="text-right">CPU</span>
                  <span className="text-right">State</span>
                </div>
                {[
                  { name: 'nginx-edge', cpu: '12%', state: 'running', tone: 'healthy' },
                  { name: 'redis-cache', cpu: '4%', state: 'running', tone: 'healthy' },
                  { name: 'payments-api', cpu: '78%', state: 'degraded', tone: 'warning' },
                  { name: 'worker-batch', cpu: '0%', state: 'stopped', tone: 'critical' },
                ].map((row) => (
                  <div
                    key={row.name}
                    className="grid grid-cols-[1fr_auto_auto] items-center gap-x-4 border-b border-border/60 py-2 text-[12px]"
                  >
                    <span className="num text-ink">{row.name}</span>
                    <span className="num text-right text-ink-muted">{row.cpu}</span>
                    <span
                      className={`justify-self-end rounded-full px-2 py-0.5 text-[11px] ${
                        row.tone === 'healthy'
                          ? 'bg-healthy/10 text-healthy'
                          : row.tone === 'warning'
                            ? 'bg-warning/10 text-warning'
                            : 'bg-critical/10 text-critical'
                      }`}
                    >
                      {row.state}
                    </span>
                  </div>
                ))}
                <div className="pt-3 text-[11px] text-ink-muted">
                  42 containers · 27 images · 6 namespaces
                </div>
              </div>
            </div>
          </div>
        </section>

        <section id="capabilities" className="border-b border-border scroll-mt-14">
          <div className="mx-auto max-w-6xl px-4 py-16 sm:px-6">
            <h2 className="page-title">What you get</h2>
            <p className="mt-2 max-w-2xl text-[13px] text-ink">
              Every item below is a screen in the product, not a roadmap bullet.
            </p>
            <div className="mt-8 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
              {CAPABILITIES.map(({ icon: Icon, title, body }) => (
                <div key={title} className="glass rounded-ui p-4">
                  <div className="flex h-7 w-7 items-center justify-center rounded-ui border border-border bg-elevated">
                    <Icon className="h-4 w-4 text-copper" aria-hidden="true" />
                  </div>
                  <h3 className="mt-3 text-[13px] font-semibold text-ink">{title}</h3>
                  <p className="mt-1.5 text-[12px] leading-relaxed text-ink">{body}</p>
                </div>
              ))}
            </div>
          </div>
        </section>

        <section className="border-b border-border">
          <div className="mx-auto grid max-w-6xl gap-10 px-4 py-16 sm:px-6 lg:grid-cols-[1fr_1.1fr]">
            <div>
              <h2 className="page-title">Built for containerd operators</h2>
              <p className="mt-3 text-[13px] leading-relaxed text-ink">
                Most container UIs were built for Docker Engine and bolted on afterwards.
                Conman starts at the containerd socket, so it understands namespaces, CRI
                layouts and the way a real node stores its objects. It never asks you to
                run a compatibility daemon just to get a console.
              </p>
            </div>
            <ul className="space-y-3">
              {PRINCIPLES.map(({ label, detail }) => (
                <li key={label} className="flex gap-3">
                  <span className="mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded-full border border-border-strong bg-elevated">
                    <CheckIcon className="h-2.5 w-2.5 text-healthy" aria-hidden="true" />
                  </span>
                  <span>
                    <span className="block text-[13px] font-medium text-ink">{label}</span>
                    <span className="mt-0.5 block text-[12px] leading-relaxed text-ink">
                      {detail}
                    </span>
                  </span>
                </li>
              ))}
            </ul>
          </div>
        </section>

        <section>
          <div className="mx-auto max-w-6xl px-4 py-16 sm:px-6">
            <div className="glass rounded-ui p-6 sm:p-8">
              <h2 className="mt-3 text-xl font-semibold tracking-tight text-ink">
                Point it at a host and you are operating.
              </h2>
              <p className="mt-2 max-w-xl text-[13px] leading-relaxed text-ink">
                Sign in with your operator account, register a machine, and the fleet view
                fills in. Nothing to phone home, nothing to migrate.
              </p>
              <Link
                to="/login"
                className="mt-6 inline-flex items-center gap-2 rounded-ui bg-copper px-4 py-2 text-[13px] font-medium text-on-accent transition-[filter] hover:brightness-110 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
              >
                Sign in
                <ArrowRightIcon className="h-4 w-4" aria-hidden="true" />
              </Link>
            </div>
          </div>
        </section>
      </main>

      <footer className="border-t border-border">
        <div className="num mx-auto flex max-w-6xl flex-wrap items-center justify-between gap-3 px-4 py-6 text-[11px] uppercase tracking-[0.12em] text-ink-muted sm:px-6">
          <BrandWordmark className="text-[11px]" />
          <span>containerd control plane</span>
        </div>
      </footer>
    </div>
  );
};

export default Landing;