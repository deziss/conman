import React, { Fragment } from 'react';
import { Dialog, Transition } from '@headlessui/react';
import { 
    XMarkIcon, 
    SparklesIcon, 
    ArrowTopRightOnSquareIcon,
    ShieldCheckIcon,
    ServerStackIcon,
    BellAlertIcon,
    Squares2X2Icon,
    ServerIcon
} from '@heroicons/react/24/outline';
import { APP_CONFIG } from '../../constants/app';

interface UpdatesModalProps {
    isOpen: boolean;
    onClose: () => void;
}

export const UpdatesModal: React.FC<UpdatesModalProps> = ({ isOpen, onClose }) => {
    const releases = [
        {
            version: 'v1.7.0',
            date: 'December 2026',
            badge: 'Current Version',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'The release publishes itself',
                    desc: 'Pushing a tag now writes the GitHub Release from CHANGELOG.md and publishes it. Before this, releases were created as drafts with placeholder notes, which is why the installer links kept handing out the previous version for two releases without anyone noticing.'
                },
                {
                    icon: BellAlertIcon,
                    title: 'The v1.4.0 security notes are back',
                    desc: 'That release\u2019s changelog entry had been deleted when v1.5.0 was cut, so the hardening notes for the unauthenticated agent scrape port were missing from the documented history. Restored, and a release can no longer publish without its entry.'
                }
            ]
        },
        {
            version: 'v1.6.0',
            date: 'December 2026',
            badge: 'Previous',
            features: [
                {
                    icon: BellAlertIcon,
                    title: 'The dashboard says when it does not know',
                    desc: 'Pages that showed a confident zero, a false "not found", or a blank panel while their request was in flight now show a real loading state. Refreshing keeps the rows you are reading and reports the re-read instead of blanking the table.'
                },
                {
                    icon: ServerStackIcon,
                    title: 'A stack carries the files it mounts',
                    desc: 'Deploy and reconfigure can now write the config files, certificate directories and seed assets a compose project bind-mounts, and every write is rolled back if the deploy fails. Before this, a missing bind-mount source became a silently created empty directory.'
                },
                {
                    icon: ShieldCheckIcon,
                    title: 'Real volume sizes on a licensed plan',
                    desc: 'The SIZE column no longer reads N/A on an enterprise licence. Disk usage is fetched independently of the volume list, so a late-arriving licence entitlement or a slow scan can no longer decide the answer for you.'
                }
            ]
        },
        {
            version: 'v1.5.0',
            date: 'December 2026',
            badge: 'Previous',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'Reliable First-Boot',
                    desc: 'ADMIN_PASSWORD is now genuinely read from the environment, so fresh installs bootstrap their administrator instead of restart-looping, and compose passes it through without blanking it.'
                },
                {
                    icon: SparklesIcon,
                    title: 'Config Regression Guard',
                    desc: 'A new load-from-environment test fails if any configuration field is added without a viper default entry, so this class of silently-ignored setting can no longer ship.'
                }
            ]
        },
        {
            version: 'v1.4.0',
            date: 'December 2026',
            badge: 'Previous',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'Authenticated Agent Scrape API',
                    desc: 'Every agent scrape endpoint now demands the shared PSK, scrape and proxy destinations are validated against an allowlist and SSRF-safe address checks, and agents connect to the server over verified TLS by default.'
                },
                {
                    icon: BellAlertIcon,
                    title: 'Full RBAC & Secret Hygiene',
                    desc: 'Stacks, environments, alerts, scanner and license routes are permission-gated; stack .env files and alert channel secrets no longer round-trip in API responses, and the audit trail is admin-only.'
                },
                {
                    icon: ServerStackIcon,
                    title: 'Hardened Auth & Egress',
                    desc: 'Login rate limiting with user-enumeration protection, HS256-pinned JWTs, query-string tokens only for WebSocket upgrades, restricted webhook/registry egress, and a token-free Prometheus endpoint by default.'
                },
                {
                    icon: SparklesIcon,
                    title: 'Reliable Agent Persistence',
                    desc: 'Agent snapshots are written through a bounded queue with a shutdown budget, so final reports and heartbeats survive restarts, and denied API access now explains the missing permission instead of looking empty.'
                }
            ]
        },
        {
            version: 'v1.3.0',
            date: 'November 2026',
            badge: 'Previous',
            features: [
                {
                    icon: ServerStackIcon,
                    title: 'Live Stack Reconfiguration & State Convergence',
                    desc: 'Edit compose YAML manifests and .env variables live. Reconciles running services with atomic rollbacks, persisting state across raw container restarts and host reboots.'
                },
                {
                    icon: ServerIcon,
                    title: 'Persistent Stack State Storage',
                    desc: 'Migrated stack configuration persistence from ephemeral directories to /var/lib/conman/stacks with metadata specs (.conman.spec.json).'
                },
                {
                    icon: Squares2X2Icon,
                    title: 'Interactive Port Range Management',
                    desc: 'New PortBadgeList component groups high-density and contiguous port allocations into interactive, selectable badges with click-to-copy.'
                },
                {
                    icon: SparklesIcon,
                    title: 'Brand Identity & Container Adoption',
                    desc: 'New vector Conman brand identity and favicon, plus reverse-adoption synthesis of standalone containers into compose stacks.'
                }
            ]
        },
        {
            version: 'v1.2.2',
            date: 'September 2026',
            badge: 'Previous',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'Type Checking Actually Enforced',
                    desc: 'The build and CI now run a type check that reads the project, clearing 132 previously invisible errors and stopping broken code from reaching main.'
                },
                {
                    icon: Squares2X2Icon,
                    title: 'Container Detail Tabs Fixed',
                    desc: 'The Processes and Activity tabs are now part of the tab contract instead of drifting from it, and the container inspect dialog shows its heading.'
                },
                {
                    icon: ServerStackIcon,
                    title: 'Stack Port Details',
                    desc: 'Published stack ports now carry their target port and protocol through to the UI, matching what the server already sends.'
                }
            ]
        },
        {
            version: 'v1.2.1',
            date: 'September 2026',
            badge: 'Previous Release',
            features: [
                {
                    icon: SparklesIcon,
                    title: 'Working Frontend CI',
                    desc: 'The dashboard lockfile is now tracked, so the frontend install, type check, and unit test job actually runs on every push instead of failing before it starts.'
                }
            ]
        },
        {
            version: 'v1.2.0',
            date: 'September 2026',
            badge: 'Previous Release',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'Hardened Authorization & Secrets',
                    desc: 'RBAC enforced on every multi-host route, HMAC-signed deploy webhooks, enforced API key expiry, and a server that refuses to boot on placeholder secrets.'
                },
                {
                    icon: ServerStackIcon,
                    title: 'Podman & containerd Runtimes',
                    desc: 'Agents auto-detect Docker, Podman, Kiri, or containerd at startup, with rootless Podman and namespace-aware containerd support.'
                },
                {
                    icon: Squares2X2Icon,
                    title: 'Sortable Full-Width Inventory',
                    desc: 'Containers and Images pages use the full viewport with sortable columns and sticky Name/Actions while the table scrolls.'
                },
                {
                    icon: SparklesIcon,
                    title: 'Continuous Integration',
                    desc: 'GitHub Actions runs backend, agent, and frontend checks on every push and pull request to main.'
                }
            ]
        },
        {
            version: 'v1.1.0',
            date: 'September 2026',
            badge: 'Previous Release',
            features: [
                {
                    icon: ShieldCheckIcon,
                    title: 'Aqua Security Trivy Scanner',
                    desc: 'On-demand and automated vulnerability auditing with CVE breakdown, severity filtering, and managed container lifecycle.'
                },
                {
                    icon: BellAlertIcon,
                    title: 'Standard Alerts & Notification Channels',
                    desc: 'Monitor agent heartbeats, container crashes, and system state with Slack, Discord, and Com0 multi-channel webhook dispatching.'
                },
                {
                    icon: ServerStackIcon,
                    title: 'Multi-Node Fleet Architecture',
                    desc: 'Deploy lightweight Go host agents with hybrid scrape/pull and reverse connection capabilities for edge nodes.'
                },
                {
                    icon: Squares2X2Icon,
                    title: 'Compose V2 Stack Orchestration',
                    desc: 'Deploy, rollback, update, and manage multi-container Docker Compose stacks with environment variable isolation.'
                }
            ]
        },
        {
            version: 'v1.0.1',
            date: 'August 2026',
            badge: 'Initial GA',
            features: [
                {
                    icon: SparklesIcon,
                    title: 'Unified Server & Web UI',
                    desc: 'High-performance Go Chi REST engine with integrated Vite React SPA and real-time WebSocket metrics streaming.'
                }
            ]
        }
    ];

    return (
        <Transition appear show={isOpen} as={Fragment}>
            <Dialog as="div" className="relative z-50" onClose={onClose}>
                <Transition.Child
                    as={Fragment}
                    enter="ease-out duration-200"
                    enterFrom="opacity-0"
                    enterTo="opacity-100"
                    leave="ease-in duration-150"
                    leaveFrom="opacity-100"
                    leaveTo="opacity-0"
                >
                    <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
                </Transition.Child>

                <div className="fixed inset-0 overflow-y-auto">
                    <div className="flex min-h-full items-center justify-center p-4">
                        <Transition.Child
                            as={Fragment}
                            enter="ease-out duration-200"
                            enterFrom="opacity-0 scale-95"
                            enterTo="opacity-100 scale-100"
                            leave="ease-in duration-150"
                            leaveFrom="opacity-100 scale-100"
                            leaveTo="opacity-0 scale-95"
                        >
                            <Dialog.Panel className="w-full max-w-xl transform overflow-hidden rounded-2xl bg-surface p-6 border border-border shadow-2xl transition-all">
                                <div className="flex items-center justify-between pb-4 border-b border-border">
                                    <div className="flex items-center gap-2.5">
                                        <div className="p-2 rounded-xl bg-healthy/10 text-healthy">
                                            <SparklesIcon className="w-5 h-5" />
                                        </div>
                                        <div>
                                            <Dialog.Title as="h3" className="text-base font-semibold text-ink">
                                                Conman Release Notes & Updates
                                            </Dialog.Title>
                                            <p className="text-xs text-ink-muted">
                                                Latest features, improvements, and system updates
                                            </p>
                                        </div>
                                    </div>
                                    <button
                                        onClick={onClose}
                                        className="p-1.5 text-ink-muted hover:text-ink rounded-lg"
                                    >
                                        <XMarkIcon className="w-5 h-5" />
                                    </button>
                                </div>

                                <div className="my-4 space-y-6 max-h-[60vh] overflow-y-auto pr-1">
                                    {releases.map((rel, idx) => (
                                        <div key={idx} className="space-y-3">
                                            <div className="flex items-center justify-between">
                                                <div className="flex items-center gap-2">
                                                    <span className="text-sm font-mono font-bold text-ink">{rel.version}</span>
                                                    <span className="text-xs text-ink-muted">({rel.date})</span>
                                                </div>
                                                <span className="text-[10px] uppercase font-semibold px-2 py-0.5 rounded-full bg-healthy/10 text-healthy border border-healthy/30 dark:border-healthy/20">
                                                    {rel.badge}
                                                </span>
                                            </div>

                                            <div className="space-y-2">
                                                {rel.features.map((feat, fIdx) => {
                                                    const Icon = feat.icon;
                                                    return (
                                                        <div key={fIdx} className="flex items-start gap-3 p-3 rounded-xl bg-elevated/40 border border-border dark:border-white/5">
                                                            <div className="p-1.5 rounded-lg bg-elevated/60 text-ink shrink-0 mt-0.5">
                                                                <Icon className="w-4 h-4" />
                                                            </div>
                                                            <div>
                                                                <p className="text-xs font-semibold text-ink">{feat.title}</p>
                                                                <p className="text-xs text-ink-muted leading-relaxed mt-0.5">{feat.desc}</p>
                                                            </div>
                                                        </div>
                                                    );
                                                })}
                                            </div>
                                        </div>
                                    ))}
                                </div>

                                <div className="mt-6 pt-4 border-t border-border flex items-center justify-between">
                                    <a
                                        href={APP_CONFIG.UPDATES_URL}
                                        target="_blank"
                                        rel="noreferrer"
                                        className="inline-flex items-center gap-1.5 text-xs text-ice hover:underline font-medium"
                                    >
                                        <span>View GitHub Releases</span>
                                        <ArrowTopRightOnSquareIcon className="w-3.5 h-3.5" />
                                    </a>
                                    <button
                                        onClick={onClose}
                                        className="px-4 py-2 text-xs font-medium text-ink hover:bg-elevated dark:hover:bg-elevated rounded-xl transition-colors"
                                    >
                                        Close
                                    </button>
                                </div>
                            </Dialog.Panel>
                        </Transition.Child>
                    </div>
                </div>
            </Dialog>
        </Transition>
    );
};
