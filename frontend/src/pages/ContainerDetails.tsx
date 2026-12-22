import { isConmanSystemContainer } from '../utils/systemProtection';
import { useParams, useSearchParams } from 'react-router-dom';
import { GlassCard } from '../components/ui/GlassCard';
import { RuntimeEventsPanel } from '../components/workloads/RuntimeEventsPanel';
import { resolveRouteHost } from '../lib/hostResolution';
import { Terminal } from '../components/Terminal';
import { FileBrowser } from '../components/FileBrowser';
import { ContainerLogs } from '../components/ContainerLogs';
import { ContainerProcesses } from '../components/ContainerProcesses';
import { ActivityTimeline } from '../components/ActivityTimeline';

import { StatsChart } from '../components/StatsChart';
import { 
    ArrowLeftIcon, 
    PlayIcon, 
    StopIcon, 
    ArrowPathIcon, 
    TrashIcon, 
    InformationCircleIcon,
    FolderIcon,

    GlobeAltIcon,

    ShieldCheckIcon,
    CpuChipIcon,
    TagIcon,
    ServerStackIcon,
    KeyIcon,
    CircleStackIcon,
    WrenchScrewdriverIcon
} from '@heroicons/react/24/solid';
import { useState, useEffect, useRef } from 'react';
import { SENSITIVE_KEY_PATTERNS } from '../components/stacks/EnvVariableTable';
import api, { getApiErrorMessage } from '../services/api';
import { BoltIcon, PauseIcon } from '@heroicons/react/24/solid';
import { actionTitle, getContainerActions, getHostCapability, type ContainerActionKey } from '../lib/containerActions';

import { toast } from 'react-hot-toast';
import { clsx } from 'clsx';
import { useHost } from '../contexts/HostContext';
import { useLicense } from '../contexts/LicenseContext';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { ResourceTuningModal } from '../components/ResourceTuningModal';
import { PortBadgeList } from '../components/ui/PortBadgeList';
import { StackConfigEditorModal } from '../components/stacks/StackConfigEditorModal';

interface ContainerDetails {
    Id: string;
    Name: string;
    State: {
        Status: string;
        Running: boolean;
        Paused: boolean;
        StartedAt: string;
        Pid: number;
        // Present on every inspect response; the overview block reads them.
        Restarting?: boolean;
        OOMKilled?: boolean;
        Dead?: boolean;
        ExitCode?: number;
        Error?: string;
        FinishedAt?: string;
    };
    Created: string;
    Image: string;
    // OCI entrypoint the runtime actually exec'd, plus its argv.
    Path?: string;
    Args?: string[];
    RestartCount?: number;
    LogPath?: string;
    ResolvConfPath?: string;
    HostnamePath?: string;
    HostsPath?: string;
    Config?: {
        Cmd?: string[];
        Entrypoint?: string[];
        WorkingDir?: string;
        Env?: string[];
        Labels?: Record<string, string>;
        User?: string;
        Tty?: boolean;
        OpenStdin?: boolean;
        AttachStdin?: boolean;
        AttachStdout?: boolean;
        AttachStderr?: boolean;
        Hostname?: string;
        Domainname?: string;
        Image?: string;
        Volumes?: Record<string, Record<string, never>>;
    };
    NetworkSettings?: {
        IPAddress?: string;
        Gateway?: string;
        MacAddress?: string;
        Networks?: Record<string, any>; // Relaxed type for now or fix strict structure
        Ports?: Record<string, Array<{ HostIp: string; HostPort: string }> | null>;
        SandboxID?: string;
        SandboxKey?: string;
        Bridge?: string;
        IPPrefixLen?: number;
    };
    Mounts?: Array<{ 
        Type: string; 
        Source: string; 
        Destination: string;
        Mode?: string;
        RW?: boolean;
        Propagation?: string;
        Driver?: string;
        Name?: string;
    }>;
    HostConfig?: {
        RestartPolicy?: { Name: string; MaximumRetryCount?: number };
        Privileged?: boolean;
        ReadonlyRootfs?: boolean;
        CapAdd?: string[];
        CapDrop?: string[];
        SecurityOpt?: string[];
        CpuShares?: number;
        Memory?: number;
        MemorySwap?: number;
        MemoryReservation?: number;
        NanoCpus?: number;
        CpuPeriod?: number;
        CpuQuota?: number;
        CpusetCpus?: string;
        CpusetMems?: string;
        Devices?: Array<{ PathOnHost: string; PathInContainer: string; CgroupPermissions: string }>;
        DeviceRequests?: Array<{ Driver?: string; Count?: number; DeviceIDs?: string[]; Capabilities?: string[][] }>;
        NetworkMode?: string;
        PidMode?: string;
        UsernsMode?: string;
        IpcMode?: string;
        Ulimits?: Array<{ Name: string; Soft: number; Hard: number }>;
        OomScoreAdj?: number;
        ShmSize?: number;
        // Present on the inspect payload; block-IO scheduling weight.
        BlkioWeight?: number;
        PidsLimit?: number;
        LogConfig?: { Type?: string; Config?: Record<string, string> | null };
        Dns?: string[];
        DnsSearch?: string[];
        ExtraHosts?: string[];
        AutoRemove?: boolean;
        PublishAllPorts?: boolean;
        CgroupnsMode?: string;
        CgroupParent?: string;
    };
    Platform?: string;
    Driver?: string;
    GraphDriver?: {
        Name?: string;
        Data?: Record<string, string>;
    };
}

interface StatPoint {
    time: string;
    value: number;
}

/**
 * The detail tabs, in render order. `TabType` is derived from this list so the
 * tab bar and the panels below it cannot drift apart — previously the type was
 * maintained by hand and had lost `processes`/`activity` while still carrying a
 * `metrics` tab that no panel rendered.
 */
const CONTAINER_TABS = [
    'overview',
    'logs',
    'processes',
    'activity',
    'shell',
    'files',
    'config',
    'networks',
    'resources',
] as const;

type TabType = (typeof CONTAINER_TABS)[number];


// Helper to format time ago

declare global {
    interface Window {
        lastCpu?: number;
        lastSys?: number;
        lastNetRx?: number;
        lastNetTx?: number;
        lastDisk?: number;
    }
}


const formatBytes = (bytes: number) => {
    if (!bytes || bytes === 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.floor(Math.log(bytes) / Math.log(k));
    return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
};

// The agent answers with the full Docker-shaped inspect object, but containerd
// leaves many of those fields empty (Platform, the sandbox key, StartedAt on a
// runtime that does not record it). Painting them as "-" invents nothing but it
// does read as data, so an absent value drops the row instead.
const isEmptyValue = (value: React.ReactNode) =>
    value === undefined || value === null || value === '' ||
    (Array.isArray(value) && value.length === 0);

// A timestamp the runtime never set arrives as "" or as Go's zero time.
const formatTimestamp = (value?: string) => {
    if (!value || value.startsWith('0001-01-01')) return undefined;
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? undefined : date.toLocaleString();
};

const yesNo = (value?: boolean) => (typeof value === 'boolean' ? (value ? 'Yes' : 'No') : undefined);

// Compact single-purpose field: unlike InfoCard it renders nothing when the
// runtime did not report the value.
const DetailField = ({ label, value, mono = false, className = '' }: {
    label: string;
    value?: React.ReactNode;
    mono?: boolean;
    className?: string;
}) => {
    if (isEmptyValue(value)) return null;
    return (
        <div className={clsx('rounded-ui border border-border dark:border-white/5 bg-elevated/50 px-3 py-2.5', className)}>
            <div className="text-xs text-ink-muted uppercase tracking-wider mb-1">{label}</div>
            <div className={clsx('text-sm text-ink break-all', mono && 'font-mono text-xs')}>{value}</div>
        </div>
    );
};

// Small label/value pair used by the read-only overview tables, where a full
// InfoCard per row would be far too heavy.
const SpecRow = ({ label, value }: { label: string; value?: React.ReactNode }) => {
    if (isEmptyValue(value)) return null;
    return (
        <div className="flex items-baseline justify-between gap-4 py-2">
            <dt className="text-xs text-ink-muted uppercase tracking-wider shrink-0">{label}</dt>
            <dd className="text-sm text-ink text-right break-all min-w-0">{value}</dd>
        </div>
    );
};

// Info Card Component
const InfoCard = ({ label, value, mono = false, className = '' }: {
    label: string;
    value: React.ReactNode;
    mono?: boolean;
    className?: string;
}) => (
    <div className={clsx("bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5", className)}>
        <div className="text-xs text-ink-muted uppercase tracking-wider mb-2">{label}</div>
        <div className={clsx(
            "text-sm text-ink text-ink break-all",
            mono && "font-mono text-xs"
        )}>
            {value || '-'}
        </div>
    </div>
);

// Environment Variable Card
const EnvVarCard = ({ name, value }: { name: string; value: string }) => {
    const isSensitive = SENSITIVE_KEY_PATTERNS.some(pat => name.toUpperCase().includes(pat));
    const [revealed, setRevealed] = useState(false);
    const masked = isSensitive && !revealed;
    return (
        <div className="bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5">
            <div className="text-xs text-ink-muted uppercase tracking-wider mb-2 truncate" title={name}>{name}</div>
            {isSensitive ? (
                <button
                    type="button"
                    onClick={() => setRevealed(r => !r)}
                    className="text-sm text-ink font-mono break-all truncate w-full text-left"
                    title={revealed ? 'Click to hide' : 'Click to reveal'}
                >
                    {masked ? '••••••' : (value || '-')}
                </button>
            ) : (
                <div className="text-sm text-ink font-mono break-all truncate" title={value}>
                    {value || '-'}
                </div>
            )}
        </div>
    );
};



// Network Card
const NetworkCard = ({ name, network }: { 
    name: string; 
    network: NonNullable<NonNullable<ContainerDetails['NetworkSettings']>['Networks']>[string];
}) => (
    <div className="bg-elevated/30 rounded-xl p-5 border border-border dark:border-white/5">
        <div className="flex items-center space-x-3 mb-5">
            <div className="p-2 bg-copper/20 rounded-lg">
                <GlobeAltIcon className="w-4 h-4 text-copper" />
            </div>
            <div>
                <div className="text-sm font-medium text-ink">{name}</div>
                <div className="text-xs text-ink-muted">Network Interface</div>
            </div>
        </div>
        
        <div className="grid grid-cols-2 gap-4 mb-4">
            <div>
                <div className="text-xs text-ink-muted mb-1">IP Address</div>
                <div className="text-sm text-ice font-mono">{network.IPAddress || '-'}</div>
            </div>
            <div>
                <div className="text-xs text-ink-muted mb-1">Gateway</div>
                <div className="text-sm text-ink-muted font-mono">{network.Gateway || '-'}</div>
            </div>
            <div>
                <div className="text-xs text-ink-muted mb-1">MAC Address</div>
                <div className="text-sm text-ink-muted font-mono">{network.MacAddress || '-'}</div>
            </div>
            <div>
                <div className="text-xs text-ink-muted mb-1">Subnet</div>
                <div className="text-sm text-ink-muted font-mono">
                    {network.IPAddress && network.IPPrefixLen ? `${network.IPAddress}/${network.IPPrefixLen}` : '-'}
                </div>
            </div>
        </div>
        
        <div className="space-y-3">
            <div>
                <div className="text-xs text-ink-muted mb-1">Network ID</div>
                <div className="text-sm text-ink-muted font-mono text-xs break-all">{network.NetworkID || '-'}</div>
            </div>
            <div>
                <div className="text-xs text-ink-muted mb-1">Endpoint ID</div>
                <div className="text-sm text-ink-muted font-mono text-xs break-all">{network.EndpointID || '-'}</div>
            </div>
            {network.Aliases && network.Aliases.length > 0 && (
                <div>
                    <div className="text-xs text-ink-muted mb-1">Aliases</div>
                    <div className="text-sm text-ink-muted">
                        {network.Aliases.map((alias: string, i: number) => (
                            <div key={i} className="font-mono">{alias}</div>
                        ))}
                    </div>
                </div>
            )}
        </div>
    </div>
);

export const ContainerDetails = () => {
    const { id, agentId } = useParams<{ id: string; agentId?: string }>();
    const [searchParams] = useSearchParams();
    // containerd namespace pin from the cross-host link (?ns=); absent for Docker and legacy links.
    const nsParam = searchParams.get('ns') ?? undefined;
    const [container, setContainer] = useState<ContainerDetails | null>(null);
    const [loading, setLoading] = useState(true);
    // Background refresh in flight *while* existing details are on screen. Kept
    // separate from `loading` so the page can say "updating" without throwing
    // away the view (and its log/terminal tabs) on every action.
    const [refreshing, setRefreshing] = useState(false);
    const [cpuData, setCpuData] = useState<StatPoint[]>([]);
    const [memData, setMemData] = useState<StatPoint[]>([]);
    const [netData, setNetData] = useState<StatPoint[]>([]);
    const [, setDiskData] = useState<StatPoint[]>([]);
    const [activeTab, setActiveTab] = useState<TabType>('overview');
    const [isTuningModalOpen, setIsTuningModalOpen] = useState<boolean>(false);
    const [adoptedStackModal, setAdoptedStackModal] = useState<string | null>(null);
    const [adopting, setAdopting] = useState(false);
    const wsRef = useRef<WebSocket | null>(null);

    const { currentHost: globalHost, hosts, loading: hostsLoading } = useHost();
    // A cross-host route names its agent in the path; only the legacy route falls back to the global selection.
    const currentHost = resolveRouteHost(hosts, agentId, globalHost);
    const routeHostMissing = Boolean(agentId) && !hostsLoading && currentHost === null;
    const { hasFeature } = useLicense();
    const liveTuningEntitled = hasFeature('live_tuning');
    const auditEntitled = hasFeature('audit_logs');

    const handleAdoptStack = async () => {
        if (!currentHost || !container) return;
        setAdopting(true);
        try {
            const { data } = await api.post(`/agents/${currentHost.id}/containers/${container.Id}/adopt-stack`, {
                container_id: container.Id,
            });
            toast.success(`Container adopted into persistent stack "${data.stack_name}"!`);
            setAdoptedStackModal(data.stack_name);
        } catch (err: any) {
            console.error('Failed to adopt container as stack', err);
            const msg = err.response?.data?.error || err.message;
            toast.error(`Adoption failed: ${msg}`);
        } finally {
            setAdopting(false);
        }
    };

    const fetchDetails = async () => {
        if (!id || !currentHost) {
            // Nothing to ask. Without clearing `loading` here this page sits on
            // "Loading details..." forever when the fleet is empty or the saved
            // host has been removed — the early return skipped the `finally`.
            setLoading(false);
            return;
        }
        // Blank the page only when there is nothing to show yet. Every action
        // (start/stop/restart/tune) re-fetches, and wiping the page at that
        // point unmounts the tab the operator is reading — logs, terminal and
        // websocket subscriptions included — to say "Loading details...".
        if (!container) setLoading(true);
        else setRefreshing(true);

        try {
             // Unified API Fetch
             const { data } = await api.get(`/agents/${currentHost.id}/containers/${id}`, { params: nsParam ? { ns: nsParam } : undefined });
             // If we need custom mapping for agent containers vs local?
             // The unified API should ideally return consistent structure.
             // But if `data` is raw docker JSON from agent, we might need mapping depending on how backend proxies it.
             // Backend ProxyContainerDetails usually returns raw Docker JSON.
             // Let's assume consistent structure or map if needed.
             // Previous code mapped agent containers from `currentHost.containers` list but fetched local from `/docker/...`
             // Now we fetch from `/agents/...`.
             
             if (data.Name && data.Name.startsWith('/')) {
                data.Name = data.Name.substring(1);
             }
             setContainer(data);

        } catch (error) {
            console.error("Failed to fetch container details", error);
            toast.error("Failed to load container details");
        } finally {
            setLoading(false);
            setRefreshing(false);
        }
    };

    useEffect(() => {
        fetchDetails();
        
        if (!id || !currentHost) return;
        
        // Do not open the stats socket on hosts whose runtime cannot stream stats.
        if (!getHostCapability(currentHost, 'container.stats').supported) return;
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        const token = localStorage.getItem('token');
        
        // Unified WebSocket URL
        const wsUrl = `${protocol}//${window.location.host}/api/v1/agents/${currentHost.id}/containers/${id}/stats?token=${token}`;

        if (wsUrl) {
            const ws = new WebSocket(wsUrl);
            wsRef.current = ws;

            ws.onmessage = (event) => {
                try {
                    const stats = JSON.parse(event.data);
                    const now = new Date().toLocaleTimeString();
                    
                    // Memory
                    if (stats.memory_stats && stats.memory_stats.usage) {
                        const memMb = stats.memory_stats.usage / 1024 / 1024;
                        setMemData(prev => [...prev.slice(-29), { time: now, value: memMb }]);
                    }

                    // CPU
                    if (stats.cpu_stats && stats.cpu_stats.cpu_usage && stats.cpu_stats.system_cpu_usage) {
                        if (window.lastCpu && window.lastSys) {
                            const deltaCpu = stats.cpu_stats.cpu_usage.total_usage - window.lastCpu;
                            const deltaSys = stats.cpu_stats.system_cpu_usage - window.lastSys;
                            if (deltaSys > 0) {
                                const perc = (deltaCpu / deltaSys) * (stats.cpu_stats.online_cpus || 1) * 100;
                                setCpuData(prev => [...prev.slice(-29), { time: now, value: perc }]);
                            }
                        }
                        window.lastCpu = stats.cpu_stats.cpu_usage.total_usage;
                        window.lastSys = stats.cpu_stats.system_cpu_usage;
                    }

                    // Network I/O (Sum of all interfaces)
                    if (stats.networks) {
                        let rx = 0;
                        let tx = 0;
                        Object.values(stats.networks).forEach((net: any) => {
                            rx += net.rx_bytes || 0;
                            tx += net.tx_bytes || 0;
                        });
                        // Use RX for the chart for simplicity, or sum? Let's use RX + TX or just RX.
                        // Chart usually shows rate, but here we show total bytes or current usage? 
                        // Docker stats stream gives cumulative counters. We need rate.
                        // For simplicity in this demo, let's just show total KB transferred delta? 
                        // Actually, standard stats charts usually plot the counter or the rate.
                        // Let's plot rate if we can store previous state, but calculating rate requires previous timestamp.
                        // For now, let's just plot the cumulative value converted to KB creates a rising line, which is fine for "Total I/O".
                        // OR better: Windowed diff.
                        
                        // We will use a global window variable for prev net stats to calculate rate if possible, 
                        // but React state is cleaner. Since we are inside onmessage closure, we rely on window or refs.
                        // Let's stick to simple "Total KB" for now to match the "Memory Usage" (which is state, not rate).
                        // Wait, Memory is usage (state), CPU is usage (rate). 
                        // Network I/O typically implies Rate (KB/s).
                        // Let's try to calculate rate.
                        
                        if (window.lastNetRx !== undefined && window.lastNetTx !== undefined) {
                             const delta = (rx - window.lastNetRx) + (tx - window.lastNetTx);
                             setNetData(prev => [...prev.slice(-29), { time: now, value: delta / 1024 }]); // KB delta
                        }
                        window.lastNetRx = rx;
                        window.lastNetTx = tx;
                    }

                    // Disk I/O
                    if (stats.blkio_stats && stats.blkio_stats.io_service_bytes_recursive) {
                        let io = 0;
                        stats.blkio_stats.io_service_bytes_recursive.forEach((s: any) => {
                            if (s.op.toLowerCase() === 'read' || s.op.toLowerCase() === 'write') {
                                io += s.value;
                            }
                        });
                        
                        if (window.lastDisk !== undefined) {
                            const delta = io - window.lastDisk;
                            setDiskData(prev => [...prev.slice(-29), { time: now, value: delta / 1024 }]); // KB delta
                        }
                        window.lastDisk = io;
                    }

                } catch (e) {}
            };

            return () => {
                if (wsRef.current) wsRef.current.close();
            };
        }
    }, [id, currentHost, nsParam]);

    // Derived State
    const envVars = container?.Config?.Env?.map(e => {
        const [name, ...rest] = e.split('=');
        return { name, value: rest.join('=') };
    }) || [];

    const labels = container?.Config?.Labels || {};

    const [confirmAction, setConfirmAction] = useState<{ isOpen: boolean; action: string }>({ isOpen: false, action: '' });
    const [isActionLoading, setIsActionLoading] = useState(false);

    const ACTION_PAST: Record<string, string> = {
        start: 'started', stop: 'stopped', kill: 'killed', restart: 'restarted',
        pause: 'paused', unpause: 'unpaused',
    };

    const executeAction = async (action: string) => {
        if (!container || !currentHost) return;
        setIsActionLoading(true);
        try {
            if (action === 'remove') {
                await api.delete(`/agents/${currentHost.id}/containers/${container.Id}`);
                toast.success('Container removed');
                window.history.back();
                return;
            }
            await api.post(`/agents/${currentHost.id}/containers/${container.Id}/${action}`);
            toast.success(`Container ${ACTION_PAST[action] ?? action}`);
            setTimeout(fetchDetails, 1000);
        } catch (error) {
             toast.error(getApiErrorMessage(error, `Failed to ${action} container`));
        } finally {
             setIsActionLoading(false);
             setConfirmAction({ isOpen: false, action: '' });
        }
    };

    const isSystem = container ? isConmanSystemContainer(container.Name, container.Image) : false;
    // Ownership comes from the host's container list; the inspect payload does not carry it.
    const listEntry = currentHost?.containers?.find((c: any) => c.id === id || c.id === container?.Id);
    const acts = getContainerActions(
        { Name: container?.Name, Image: container?.Image, ownership: listEntry?.ownership ?? null },
        currentHost,
    );
    const ownerKind: string | undefined = listEntry?.ownership?.kind;
    const ownerName: string = listEntry?.ownership?.workload || listEntry?.ownership?.pod || '';
    /** A container something else re-creates: say so on the page, not only in a button tooltip. */
    const ownerNotice =
        ownerKind === 'kubelet'
            ? `Managed by kubelet${ownerName ? ` (${ownerName})` : ''}. Stopping or killing it only makes kubelet re-create it; change the pod with kubectl.`
            : ownerKind === 'swarm'
              ? `Task of Swarm service${ownerName ? ` ${ownerName}` : ''}. Swarm reschedules it if it stops; scale or update the service instead.`
              : ownerKind === 'replica_group'
                ? `Replica of group${ownerName ? ` ${ownerName}` : ''}. The replica controller restarts or re-creates it; scale the group to remove it for good.`
                : null;
    const adoptCapRaw = getHostCapability(currentHost, 'stack.adopt');
    const adoptCap = ownerNotice
        ? { supported: false, reason: 'Owned by another controller; adopting it as a stack would fight that controller' }
        : adoptCapRaw;
    const statsCap = getHostCapability(currentHost, 'container.stats');
    const tuneCap = getHostCapability(currentHost, 'container.update');
    /** Blocked by the licence or by the runtime; both must look disabled, not just the entitlement case. */
    const tuneBlocked = !liveTuningEntitled || !tuneCap.supported;
    const confirmWarning = acts[confirmAction.action as ContainerActionKey]?.warning;

    const handleAction = (action: string) => {
        const state = acts[action as ContainerActionKey];
        if (state && !state.enabled) {
            toast.error(state.reason || `Cannot ${action} this container`);
            return;
        }
        if (action === 'stop' || action === 'remove' || action === 'restart' || action === 'kill' || state?.warning) {
            setConfirmAction({ isOpen: true, action });
        } else {
            executeAction(action);
        }
    };

    if (routeHostMissing) return <div className="text-center mt-20 text-ink-muted">That host is not in this dashboard. Check the host list.</div>;
    if (loading) {
        return (
            <div className="max-w-7xl mx-auto space-y-6 pb-20 animate-pulse" aria-busy="true">
                <div className="h-9 w-72 rounded-lg bg-elevated" />
                <div className="h-24 rounded-ui bg-elevated" />
                <div className="h-10 w-96 rounded-lg bg-elevated" />
                <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
                    {Array.from({ length: 6 }).map((_, i) => (
                        <div key={i} className="h-28 rounded-ui bg-elevated" />
                    ))}
                </div>
                <span className="sr-only">Loading container details…</span>
            </div>
        );
    }
    if (!container) {
        // "Not found" is a claim about the fleet, so it cannot be made before
        // the fleet is known: a hard refresh lands here with the host list
        // still in flight, and the old code said "Container not found" about a
        // container that was running fine the whole time.
        if (hostsLoading || !currentHost) {
            return (
                <div className="max-w-7xl mx-auto space-y-6 pb-20 animate-pulse" aria-busy="true">
                    <div className="h-9 w-72 rounded-lg bg-elevated" />
                    <div className="h-24 rounded-ui bg-elevated" />
                    <span className="sr-only">Waiting for host selection…</span>
                </div>
            );
        }
        return <div className="text-center mt-20 text-ink-muted">Container not found</div>;
    }

    const isRunning = container.State.Running;

    const networkEntries = Object.entries(container.NetworkSettings?.Networks || {});
    const netSettings = container.NetworkSettings;
    const hasAddressing = [
        netSettings?.IPAddress, netSettings?.Gateway, netSettings?.MacAddress,
        netSettings?.Bridge, netSettings?.SandboxID, netSettings?.SandboxKey,
    ].some((v) => !isEmptyValue(v));
    // containerd sends `Ports: null` when nothing is published, so an empty list
    // here means "no published ports", not "unknown".
    const hasPublishedPorts = Object.values(container.NetworkSettings?.Ports || {})
        .some((bindings) => Array.isArray(bindings) && bindings.length > 0);
    const restartPolicy = container.HostConfig?.RestartPolicy;
    const restartPolicyLabel = restartPolicy?.Name
        ? (restartPolicy.Name === 'on-failure' ? `${restartPolicy.Name} (${restartPolicy.MaximumRetryCount})` : restartPolicy.Name)
        : undefined;
    // The CRI/containerd inspect leaves HostConfig.RestartPolicy, Platform and
    // the namespace blank; the runtime records the real values as labels, so
    // read them there and let each row drop when its label is absent.
    const runtimeMeta: { label: string; value?: string }[] = [
        { label: 'Runtime namespace', value: labels['nerdctl/namespace'] },
        { label: 'Platform', value: labels['nerdctl/platform'] },
        // Only when HostConfig didn't carry it, so it never prints twice.
        { label: 'Restart policy', value: restartPolicyLabel ? undefined : labels['containerd.io/restart.policy'] },
        { label: 'Compose project', value: labels['com.docker.compose.project'] },
        { label: 'Compose service', value: labels['com.docker.compose.service'] },
        { label: 'Image digest', value: labels['nerdctl/image-digest'] },
    ];
    const runtimeMetaRows = runtimeMeta.filter((row) => !isEmptyValue(row.value));

    return (
        <div className="flex flex-col h-full overflow-hidden"  style={{ gap: '1.5rem' }}>
            {/* Header */}
            <div className="flex items-center justify-between">
                <div className="flex items-center space-x-4">
                    <button 
                        onClick={() => window.history.back()} 
                        className="p-2 hover:bg-elevated dark:hover:bg-surface/10 rounded-lg transition-colors text-ink-muted hover:text-ink"
                    >
                        <ArrowLeftIcon className="w-5 h-5" />
                    </button>
                    <div>
                        {/* The heading is the container name and nothing else. Badges
                            used to live inside it, which made the accessible name read
                            "meet-admin-rabbitmq running" and the visible text run
                            together as "meet-admin-rabbitmqrunning". */}
                        <h1 className="page-title text-ink truncate">{container.Name}</h1>
                        <div className="flex items-center flex-wrap gap-2 mt-1">
                            <span className={clsx(
                                "px-2 py-0.5 text-xs font-medium rounded uppercase",
                                isRunning ? "bg-healthy/10 text-healthy border border-healthy/20" : "bg-elevated text-ink-muted border border-border"
                            )}>
                                {container.State.Status}
                            </span>
                            {refreshing && (
                                // The detail refetch after start/stop/restart/tune no
                                // longer blanks the page, so it has to say so here
                                // instead — otherwise a stale view looks settled.
                                <span
                                    role="status"
                                    className="px-2 py-0.5 text-xs font-medium rounded bg-ice/10 text-ice border border-ice/30 dark:border-ice/20 flex items-center gap-1"
                                    title="Re-reading container state"
                                >
                                    <ArrowPathIcon className="w-3 h-3 animate-spin" />
                                    Updating
                                </span>
                            )}
                            {isConmanSystemContainer(container.Name, container.Image) && (
                                <span className="px-2 py-0.5 text-xs font-semibold rounded bg-ice/10 text-ice border border-ice/30 dark:border-ice/20 flex items-center gap-1" title="Protected: Conman System Container">
                                    <ShieldCheckIcon className="w-3.5 h-3.5 text-ice" />
                                    Protected System Container
                                </span>
                            )}
                        </div>
                        <div className="flex items-center space-x-4 text-xs text-ink-muted mt-1">
                            <span className="font-mono">{container.Id.substring(0, 12)}</span>
                            <span>•</span>
                            <span>{container.Image}</span>
                            <span>•</span>
                            <span>Created {new Date(container.Created).toLocaleDateString()}</span>
                        </div>
                    </div>
                </div>
                <div className="flex items-center space-x-2">
                    {isRunning ? (
                        <>
                            <button 
                                onClick={() => handleAction('stop')} 
                                disabled={!acts.stop.enabled}
                                className={clsx(
                                    "p-2 rounded-lg transition-colors",
                                    !acts.stop.enabled
                                        ? "opacity-25 cursor-not-allowed text-ink-muted"
                                        : "hover:bg-elevated dark:hover:bg-surface/10 text-critical"
                                )} 
                                title={actionTitle(acts.stop, 'Stop')}
                            >
                                <StopIcon className="w-5 h-5" />
                            </button>
                            <button
                                onClick={() => handleAction('kill')}
                                disabled={!acts.kill.enabled}
                                className={clsx(
                                    "p-2 rounded-lg transition-colors",
                                    acts.kill.enabled ? "hover:bg-elevated dark:hover:bg-surface/10 text-critical" : "opacity-25 cursor-not-allowed text-ink-muted"
                                )}
                                title={actionTitle(acts.kill, 'Kill (SIGKILL)')}
                            >
                                <BoltIcon className="w-5 h-5" />
                            </button>
                            <button
                                onClick={() => handleAction(container.State.Paused ? 'unpause' : 'pause')}
                                disabled={!acts[container.State.Paused ? 'unpause' : 'pause'].enabled}
                                className={clsx(
                                    "p-2 rounded-lg transition-colors",
                                    acts[container.State.Paused ? 'unpause' : 'pause'].enabled ? "hover:bg-elevated dark:hover:bg-surface/10 text-ink" : "opacity-25 cursor-not-allowed text-ink-muted"
                                )}
                                title={actionTitle(acts[container.State.Paused ? 'unpause' : 'pause'], container.State.Paused ? 'Unpause' : 'Pause')}
                            >
                                {container.State.Paused ? <PlayIcon className="w-5 h-5" /> : <PauseIcon className="w-5 h-5" />}
                            </button>
                            <button
                                onClick={() => handleAction('restart')}
                                disabled={!acts.restart.enabled}
                                className={clsx(
                                    "p-2 rounded-lg transition-colors",
                                    acts.restart.enabled ? "hover:bg-elevated dark:hover:bg-surface/10 text-warning" : "opacity-25 cursor-not-allowed text-ink-muted"
                                )}
                                title={actionTitle(acts.restart, 'Restart')}
                            >
                                <ArrowPathIcon className="w-5 h-5" />
                            </button>
                        </>
                    ) : (
                        <button
                            onClick={() => handleAction('start')}
                            disabled={!acts.start.enabled}
                            className={clsx(
                                "p-2 rounded-lg transition-colors",
                                acts.start.enabled ? "hover:bg-elevated dark:hover:bg-surface/10 text-healthy" : "opacity-25 cursor-not-allowed text-ink-muted"
                            )}
                            title={actionTitle(acts.start, 'Start')}
                        >
                            <PlayIcon className="w-5 h-5" />
                        </button>
                    )}
                    <button 
                        onClick={handleAdoptStack} 
                        disabled={adopting || isSystem || !adoptCap.supported}
                        className={clsx(
                            "flex items-center space-x-1.5 px-3 py-1.5 rounded-lg text-xs font-semibold border transition-all",
                            adopting 
                                ? "bg-info/40 text-info border-info/50 cursor-wait" 
                                : "bg-info/10 hover:bg-info/20 text-info hover:text-info/85 border-info/30",
                            !adopting && (isSystem || !adoptCap.supported) && "opacity-40 cursor-not-allowed hover:bg-info/10"
                        )}
                        title={adoptCap.supported ? "Reverse-engineer into Compose manifest & live reconfigure environment variables" : adoptCap.reason}
                    >
                        {adopting ? (
                            <ArrowPathIcon className="w-4 h-4 animate-spin text-info" />
                        ) : (
                            <ServerStackIcon className="w-4 h-4 text-info" />
                        )}
                        <span className="hidden sm:inline">Adopt as Stack / Live Config</span>
                    </button>
                    <button 
                        onClick={() => handleAction('remove')} 
                        disabled={!acts.remove.enabled}
                        className={clsx(
                            "p-2 rounded-lg transition-colors",
                            !acts.remove.enabled
                                ? "opacity-25 cursor-not-allowed text-ink-muted"
                                : "hover:bg-elevated dark:hover:bg-surface/10 text-ink-muted hover:text-critical/85"
                        )} 
                        title={actionTitle(acts.remove, 'Remove')}
                    >
                        <TrashIcon className="w-5 h-5" />
                    </button>
                </div>
            </div>

            {ownerNotice && (
                <div role="note" data-testid="owner-notice" className="rounded-lg border border-warning/30 bg-warning/10 px-4 py-2.5 text-sm text-warning">
                    {ownerNotice}
                </div>
            )}

            {/* Tabs */}
            <div className="flex space-x-1 bg-elevated/60 dark:bg-surface/5 p-1 rounded-lg w-fit border border-border dark:border-white/5">
                {CONTAINER_TABS.map((tab) => (
                    <button
                        key={tab}
                        onClick={() => setActiveTab(tab)}
                        className={clsx(
                            "px-4 py-2 rounded-md text-sm font-medium transition-all",
                            activeTab === tab 
                                ? "bg-copper text-on-accent shadow-lg shadow-copper/20"
                                : "text-ink-muted hover:text-ink hover:bg-surface/60 dark:hover:bg-surface/5"
                        )}
                    >
                        {tab === 'activity' ? (auditEntitled ? 'Activity' : 'Events') : tab.charAt(0).toUpperCase() + tab.slice(1)}
                    </button>
                ))}
            </div>

            <div className="flex-1 min-h-0 overflow-y-auto scrollbar-thin scrollbar-thumb-ink scrollbar-track-transparent">
                {activeTab === 'overview' && !statsCap.supported && (
                    <div className="rounded-lg border border-warning/30 bg-warning/10 px-4 py-3 text-sm text-warning">
                        Live stats unavailable: {statsCap.reason}
                    </div>
                )}
                {activeTab === 'overview' && (
                    <div className="grid grid-cols-1 lg:grid-cols-3 gap-6 pb-8">
                         {/* Stats Column */}
                         <div className="space-y-6">
                            <GlassCard className="p-4">
                                <h3 className="text-sm font-medium text-ink-muted mb-4 flex items-center space-x-2">
                                    <CpuChipIcon className="w-4 h-4" />
                                    <span>CPU Usage</span>
                                </h3>
                                <div>
                                    <StatsChart data={cpuData} color="var(--accent-secondary)" unit="%" label="CPU" />
                                </div>
                            </GlassCard>
                            <GlassCard className="p-4">
                                <h3 className="text-sm font-medium text-ink-muted mb-4 flex items-center space-x-2">
                                    <CircleStackIcon className="w-4 h-4" />
                                    <span>Memory Usage</span>
                                </h3>
                                <div>
                                    <StatsChart data={memData} color="var(--brand-accent)" unit="MB" label="Memory" />
                                </div>
                            </GlassCard>
                            <GlassCard className="p-4">
                                <h3 className="text-sm font-medium text-ink-muted mb-4 flex items-center space-x-2">
                                    <GlobeAltIcon className="w-4 h-4" />
                                    <span>Network I/O</span>
                                </h3>
                                <div>
                                    <StatsChart data={netData} color="var(--status-info)" unit="KB/s" label="Network" />
                                </div>
                            </GlassCard>
                         </div>

                         {/* Details Column */}
                         <div className="lg:col-span-2 space-y-6">
                             <GlassCard className="p-4">
                                 <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-4">Identity</h3>
                                 <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                                     <DetailField label="ID" value={container.Id} mono className="md:col-span-2" />
                                     <DetailField label="Image" value={container.Image} mono />
                                     <DetailField label="Snapshot driver" value={container.Driver} />
                                     <DetailField label="Created" value={new Date(container.Created).toLocaleString()} />
                                     <DetailField label="Entrypoint" value={container.Path} mono />
                                     <DetailField label="Arguments" value={container.Args?.join(' ')} mono />
                                 </div>
                             </GlassCard>

                             {/* Everything the runtime says about this task's current
                                 state. Rows the agent left empty are dropped rather
                                 than rendered as "-", which would read as a real
                                 value (see isEmptyValue). */}
                             <GlassCard className="p-4">
                                 <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-4">Runtime state</h3>
                                 <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                                     <DetailField label="Status" value={container.State.Status} />
                                     <DetailField label="PID" value={container.State.Pid ? <span className="num">{container.State.Pid}</span> : undefined} />
                                     <DetailField label="Exit code" value={container.State.ExitCode} />
                                     <DetailField label="Restart count" value={container.RestartCount} />
                                     <DetailField label="OOM killed" value={yesNo(container.State.OOMKilled)} />
                                     <DetailField label="Paused" value={yesNo(container.State.Paused)} />
                                     <DetailField label="Restarting" value={yesNo(container.State.Restarting)} />
                                     <DetailField label="Dead" value={yesNo(container.State.Dead)} />
                                     <DetailField label="Started" value={formatTimestamp(container.State.StartedAt)} />
                                     <DetailField label="Finished" value={formatTimestamp(container.State.FinishedAt)} />
                                     <DetailField label="State error" value={container.State.Error} className="md:col-span-2" />
                                 </div>
                             </GlassCard>

                             <GlassCard className="p-4">
                                 <div className="flex items-center justify-between mb-4">
                                     <h3 className="text-sm font-semibold text-ink uppercase tracking-wider">Ports</h3>
                                     {networkEntries.length > 0 && (
                                         <span className="text-xs text-ink-muted">
                                             Attached to {networkEntries.map(([name]) => name).join(', ')}
                                         </span>
                                     )}
                                 </div>
                                 {hasPublishedPorts ? (
                                     <PortBadgeList
                                         ports={container.NetworkSettings?.Ports || []}
                                         host={currentHost}
                                         maxVisible={8}
                                     />
                                 ) : (
                                     // containerd reports Ports: null when nothing is
                                     // published, which is a fact worth stating rather
                                     // than an empty slot.
                                     <p className="text-sm text-ink-muted">No published ports</p>
                                 )}
                             </GlassCard>

                             {/* Spec and filesystem in one row so the overview is not
                                 a single vertical stack. */}
                             <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
                                 <GlassCard className="p-4">
                                     <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-2">Process spec</h3>
                                     <dl className="divide-y divide-border dark:divide-white/5">
                                         <SpecRow label="Command" value={container.Config?.Cmd?.join(' ')} />
                                         <SpecRow label="Entrypoint" value={container.Config?.Entrypoint?.join(' ')} />
                                         <SpecRow label="Working dir" value={container.Config?.WorkingDir} />
                                         <SpecRow label="User" value={container.Config?.User} />
                                         <SpecRow label="Hostname" value={container.Config?.Hostname} />
                                         <SpecRow label="TTY" value={yesNo(container.Config?.Tty)} />
                                         <SpecRow label="Stdin open" value={yesNo(container.Config?.OpenStdin)} />
                                         <SpecRow label="Network mode" value={container.HostConfig?.NetworkMode} />
                                         <SpecRow label="IPC mode" value={container.HostConfig?.IpcMode} />
                                         <SpecRow label="PID namespace" value={container.HostConfig?.PidMode} />
                                         <SpecRow label="Privileged" value={yesNo(container.HostConfig?.Privileged)} />
                                         <SpecRow label="Read-only rootfs" value={yesNo(container.HostConfig?.ReadonlyRootfs)} />
                                     </dl>
                                 </GlassCard>

                                 <GlassCard className="p-4">
                                     <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-2">Limits</h3>
                                     <dl className="divide-y divide-border dark:divide-white/5">
                                         <SpecRow label="Restart policy" value={restartPolicyLabel} />
                                         <SpecRow label="CPU quota" value={container.HostConfig?.CpuQuota || 'Unlimited'} />
                                         <SpecRow label="CPU period" value={container.HostConfig?.CpuPeriod || undefined} />
                                         <SpecRow label="CPU set" value={container.HostConfig?.CpusetCpus} />
                                        <SpecRow label="PID limit" value={container.HostConfig?.PidsLimit} />
                                         <SpecRow label="Memory" value={container.HostConfig?.Memory ? formatBytes(container.HostConfig.Memory) : 'Unlimited'} />
                                         <SpecRow label="Memory swap" value={container.HostConfig?.MemorySwap ? formatBytes(container.HostConfig.MemorySwap) : undefined} />
                                         <SpecRow label="Shared memory" value={container.HostConfig?.ShmSize ? formatBytes(container.HostConfig.ShmSize) : undefined} />
                                         <SpecRow label="Blkio weight" value={container.HostConfig?.BlkioWeight || undefined} />
                                         <SpecRow label="OOM score adj" value={container.HostConfig?.OomScoreAdj} />
                                         <SpecRow label="Auto-remove" value={yesNo(container.HostConfig?.AutoRemove)} />
                                         <SpecRow label="Log driver" value={container.HostConfig?.LogConfig?.Type} />
                                         <SpecRow label="Cgroup namespace" value={container.HostConfig?.CgroupnsMode} />
                                         <SpecRow label="Cgroup parent" value={container.HostConfig?.CgroupParent} />
                                     </dl>
                                 </GlassCard>
                             </div>

                             {/* containerd leaves platform, namespace and the effective
                                 restart policy unset in the inspect body but records them
                                 as labels; only rows with a value are rendered. */}
                             {runtimeMetaRows.length > 0 && (
                             <GlassCard className="p-4">
                                 <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-4">Runtime metadata</h3>
                                 <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
                                     {runtimeMetaRows.map((row) => (
                                         <DetailField key={row.label} label={row.label} value={row.value} mono />
                                     ))}
                                 </div>
                             </GlassCard>
                             )}

                             {/* Addressing is the part containerd leaves empty most
                                 often, so the whole card is conditional rather than
                                 showing five blanks. */}
                             {hasAddressing && (
                             <GlassCard className="p-4">
                                 <h3 className="text-sm font-semibold text-ink uppercase tracking-wider mb-4">Addressing</h3>
                                 <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-4">
                                     <DetailField label="IP address" value={container.NetworkSettings?.IPAddress} mono />
                                     <DetailField label="Gateway" value={container.NetworkSettings?.Gateway} mono />
                                     <DetailField label="MAC address" value={container.NetworkSettings?.MacAddress} mono />
                                     <DetailField label="Bridge" value={container.NetworkSettings?.Bridge} mono />
                                     <DetailField label="Sandbox ID" value={container.NetworkSettings?.SandboxID} mono className="md:col-span-2" />
                                     <DetailField label="Sandbox key" value={container.NetworkSettings?.SandboxKey} mono className="md:col-span-2" />
                                 </div>
                             </GlassCard>
                             )}

                             {/* Mounts */}
                             <GlassCard className="p-4">
                                 <div className="flex items-center justify-between mb-4">
                                     <h3 className="text-sm font-semibold text-ink uppercase tracking-wider flex items-center space-x-2">
                                         <FolderIcon className="w-4 h-4 text-warning" />
                                         <span>Mounts</span>
                                     </h3>
                                     <span className="text-xs text-ink-muted num">{container.Mounts?.length || 0}</span>
                                 </div>
                                 {container.Mounts && container.Mounts.length > 0 ? (
                                    <table className="w-full text-left text-sm">
                                        <thead>
                                            {/* Opaque: rows scroll underneath a sticky header. */}
                                            <tr className="border-b border-border dark:border-white/10 bg-surface">
                                                <th scope="col" className="px-3 py-2 text-xs font-semibold text-ink-muted uppercase tracking-wider">Type</th>
                                                <th scope="col" className="px-3 py-2 text-xs font-semibold text-ink-muted uppercase tracking-wider">Source</th>
                                                <th scope="col" className="px-3 py-2 text-xs font-semibold text-ink-muted uppercase tracking-wider">Destination</th>
                                                <th scope="col" className="px-3 py-2 text-xs font-semibold text-ink-muted uppercase tracking-wider">Mode</th>
                                                <th scope="col" className="px-3 py-2 text-xs font-semibold text-ink-muted uppercase tracking-wider">Access</th>
                                            </tr>
                                        </thead>
                                        <tbody>
                                            {container.Mounts.map((mount, i) => (
                                                <tr key={i} className="border-b border-border dark:border-white/5 last:border-b-0">
                                                    <td className="px-3 py-2 text-ink-muted font-mono text-xs">{mount.Type}</td>
                                                    <td className="px-3 py-2 text-ink-muted font-mono text-xs break-all">{mount.Source}</td>
                                                    <td className="px-3 py-2 text-healthy font-mono text-xs break-all">{mount.Destination}</td>
                                                    <td className="px-3 py-2 text-ink-muted font-mono text-xs">{mount.Mode || '-'}</td>
                                                    <td className="px-3 py-2">
                                                        <span className={clsx(
                                                            'px-2 py-0.5 rounded text-xs font-medium uppercase',
                                                            mount.RW ? 'bg-warning/10 text-warning border border-warning/20' : 'bg-elevated text-ink-muted border border-border'
                                                        )}>
                                                            {mount.RW ? 'RW' : 'RO'}
                                                        </span>
                                                    </td>
                                                </tr>
                                            ))}
                                        </tbody>
                                    </table>
                                 ) : (
                                     <div className="text-ink-muted">No mounts configured</div>
                                 )}
                             </GlassCard>
                         </div>
                    </div>
                )}
                
          {activeTab === 'logs' && (
              <div className="h-full">
                  <ContainerLogs 
                    containerId={id || ''} 
                    agentId={currentHost?.id}
                  />
              </div>
          )}

          {/* Processes Tab */}
          {activeTab === 'processes' && (
              <div className="h-full">
                  <ContainerProcesses 
                    containerId={id || ''} 
                    agentId={currentHost?.id}
                    containerState={container.State?.Status || (container.State?.Running ? 'running' : 'stopped')}
                    onStartContainer={() => handleAction('start')}
                  />
              </div>
          )}

          {/* Activity Tab */}
          {activeTab === 'activity' && (
              <div className="h-full">
                  {auditEntitled || !currentHost ? (
                    <ActivityTimeline 
                      agentId={currentHost?.id}
                      targetName={container.Name}
                      compact
                    />
                  ) : (
                    // Without audit_logs the audit endpoint 403s; the runtime's own events are the honest fallback.
                    <RuntimeEventsPanel hostId={currentHost.id} containerId={container.Id} />
                  )}
              </div>
          )}

          {/* Shell Tab */}
          {activeTab === 'shell' && (
              <GlassCard className="h-full p-0 overflow-hidden">
                  <Terminal 
                    containerId={id || ''} 
                    agentId={currentHost?.id}
                  />
              </GlassCard>
          )}

          {/* Files Tab */}
          {activeTab === 'files' && (
              <GlassCard className="h-full p-0 overflow-hidden">
                  <FileBrowser 
                    containerId={id || ''} 
                    agentId={currentHost?.id}
                  />
              </GlassCard>
          )}




          {/* Configuration Tab */}
          {activeTab === 'config' && (
              <div className="space-y-6">
                  {/* Environment Variables */}
                  <GlassCard className="p-6">
                      <div className="flex items-center space-x-3 mb-6">
                          <div className="p-2 bg-healthy/20 rounded-lg">
                              <KeyIcon className="w-5 h-5 text-healthy" />
                          </div>
                          <div>
                              <h3 className="text-lg font-semibold text-ink">Environment Variables</h3>
                              <p className="text-xs text-ink-muted">Runtime environment variables for your container</p>
                          </div>
                      </div>
                      {envVars.length > 0 ? (
                          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
                              {envVars.map((env, i) => (
                                  <EnvVarCard key={i} name={env.name} value={env.value} />
                              ))}
                          </div>
                      ) : (
                          <div className="text-ink-muted text-sm">No environment variables configured</div>
                      )}
                  </GlassCard>

                  {/* Labels */}
                  <GlassCard className="p-6">
                      <div className="flex items-center space-x-3 mb-6">
                          <div className="p-2 bg-copper/20 rounded-lg">
                              <TagIcon className="w-5 h-5 text-copper" />
                          </div>
                          <div>
                              <h3 className="text-lg font-semibold text-ink">Labels</h3>
                              <p className="text-xs text-ink-muted">Metadata labels attached to this container for organization and automation</p>
                          </div>
                      </div>
                      {Object.keys(labels).length > 0 ? (
                          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
                              {Object.entries(labels).map(([key, value], i) => (
                                  <EnvVarCard key={i} name={key} value={value} />
                              ))}
                          </div>
                      ) : (
                          <div className="text-ink-muted text-sm">No labels configured</div>
                      )}
                  </GlassCard>
              </div>
          )}

          {/* Networks Tab */}
          {activeTab === 'networks' && (
              <GlassCard className="p-6">
                  <div className="flex items-center space-x-3 mb-6">
                      <div className="p-2 bg-copper/20 rounded-lg">
                          <GlobeAltIcon className="w-5 h-5 text-copper" />
                      </div>
                      <div>
                          <h3 className="text-lg font-semibold text-ink">Networks</h3>
                          <p className="text-xs text-ink-muted">Network interfaces and connectivity configuration for this container</p>
                      </div>
                  </div>
                  {container.NetworkSettings?.Networks && Object.keys(container.NetworkSettings.Networks).length > 0 ? (
                      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
                          {Object.entries(container.NetworkSettings.Networks).map(([name, network]) => (
                              <NetworkCard key={name} name={name} network={network} />
                          ))}
                      </div>
                  ) : (
                      <div className="text-ink-muted text-sm">No network interfaces configured</div>
                  )}
              </GlassCard>
          )}

          {/* Resources & Security Tab */}
          {activeTab === 'resources' && (
              <div className="space-y-6">
                  {/* Security Configuration */}
                  <GlassCard className="p-6">
                      <div className="flex items-center space-x-3 mb-6">
                          <div className="p-2 bg-critical/20 rounded-lg">
                              <ShieldCheckIcon className="w-5 h-5 text-critical" />
                          </div>
                          <div>
                              <h3 className="text-lg font-semibold text-ink">Security & Permissions</h3>
                              <p className="text-xs text-ink-muted">Container security configuration and access controls</p>
                          </div>
                      </div>
                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4 mb-6">
                          <InfoCard 
                              label="Privileged" 
                              value={
                                  <span className={container.HostConfig?.Privileged ? "text-critical" : "text-healthy"}>
                                      {container.HostConfig?.Privileged ? 'Yes' : 'No'}
                                  </span>
                              } 
                          />
                          <InfoCard 
                              label="Read-Only Rootfs" 
                              value={
                                  <span className={container.HostConfig?.ReadonlyRootfs ? "text-healthy" : "text-ink-muted"}>
                                      {container.HostConfig?.ReadonlyRootfs ? 'Yes' : 'No'}
                                  </span>
                              } 
                          />
                          <InfoCard label="User" value={container.Config?.User || 'root'} mono />
                          <InfoCard label="TTY" value={container.Config?.Tty ? 'Enabled' : 'Disabled'} />
                      </div>
                      
                      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                          <div className="bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5">
                              <div className="text-xs text-ink-muted uppercase tracking-wider mb-3">Capabilities Added</div>
                              <div className="flex flex-wrap gap-2">
                                  {container.HostConfig?.CapAdd && container.HostConfig.CapAdd.length > 0 ? (
                                      container.HostConfig.CapAdd.map((cap, i) => (
                                          <span key={i} className="text-xs px-2 py-1 bg-warning/20 text-warning rounded font-mono">{cap}</span>
                                      ))
                                  ) : (
                                      <span className="text-ink-muted text-sm">None</span>
                                  )}
                              </div>
                          </div>
                          <div className="bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5">
                              <div className="text-xs text-ink-muted uppercase tracking-wider mb-3">Capabilities Dropped</div>
                              <div className="flex flex-wrap gap-2">
                                  {container.HostConfig?.CapDrop && container.HostConfig.CapDrop.length > 0 ? (
                                      container.HostConfig.CapDrop.map((cap, i) => (
                                          <span key={i} className="text-xs px-2 py-1 bg-healthy/20 text-healthy rounded font-mono">{cap}</span>
                                      ))
                                  ) : (
                                      <span className="text-ink-muted text-sm">None</span>
                                  )}
                              </div>
                          </div>
                      </div>

                      {container.HostConfig?.SecurityOpt && container.HostConfig.SecurityOpt.length > 0 && (
                          <div className="mt-4 bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5">
                              <div className="text-xs text-ink-muted uppercase tracking-wider mb-3">Security Options</div>
                              <div className="flex flex-wrap gap-2">
                                  {container.HostConfig.SecurityOpt.map((opt, i) => (
                                      <span key={i} className="text-xs px-2 py-1 bg-elevated text-ink-muted rounded font-mono">{opt}</span>
                                  ))}
                              </div>
                          </div>
                      )}
                  </GlassCard>

                  {/* Resource Limits */}
                  <GlassCard className="p-6">
                      <div className="flex items-center justify-between mb-6 flex-wrap gap-3">
                          <div className="flex items-center space-x-3">
                              <div className="p-2 bg-ice/20 rounded-lg">
                                  <CpuChipIcon className="w-5 h-5 text-ice" />
                              </div>
                              <div>
                                  <h3 className="text-lg font-semibold text-ink">Resource Limits</h3>
                                  <p className="text-xs text-ink-muted">CPU, memory, and runtime resource quotas</p>
                              </div>
                          </div>
                          {/* Live tuning rides the live_tuning entitlement; the
                              /update routes refuse without it, so Community gets a
                              disabled affordance instead of the live-tuning action. */}
                          <button
                              onClick={() => setIsTuningModalOpen(true)}
                              disabled={tuneBlocked}
                              title={!liveTuningEntitled ? 'Requires the live_tuning entitlement' : (tuneCap.reason ?? undefined)}
                              className={clsx(
                                  'inline-flex items-center gap-2 px-3.5 py-2 text-xs font-semibold rounded-xl transition-all',
                                  tuneBlocked
                                      ? 'text-ink-muted bg-elevated border border-border dark:border-white/5 cursor-not-allowed'
                                      : 'text-on-accent bg-copper hover:bg-copper-strong shadow-md shadow-copper/20'
                              )}
                          >
                              <WrenchScrewdriverIcon className="w-4 h-4" />
                              <span>Live Resource Tuning{liveTuningEntitled ? '' : ' - upgrade'}</span>
                          </button>
                      </div>
                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4 mb-6">
                          <InfoCard 
                              label="CPU Shares" 
                              value={container.HostConfig?.CpuShares || 'Unlimited'} 
                          />
                          <InfoCard 
                              label="CPU Quota" 
                              value={container.HostConfig?.CpuQuota ? `${container.HostConfig.CpuQuota}` : 'Unlimited'} 
                          />
                          <InfoCard 
                              label="CPU Period" 
                              value={container.HostConfig?.CpuPeriod ? `${container.HostConfig.CpuPeriod}µs` : 'Default'} 
                          />
                          <InfoCard 
                              label="CPUset CPUs" 
                              value={container.HostConfig?.CpusetCpus || 'All'} 
                              mono 
                          />
                      </div>
                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4 mb-6">
                          <InfoCard 
                              label="Memory Limit" 
                              value={container.HostConfig?.Memory ? formatBytes(container.HostConfig.Memory) : 'Unlimited'} 
                          />
                          <InfoCard 
                              label="Memory Swap" 
                              value={container.HostConfig?.MemorySwap ? formatBytes(container.HostConfig.MemorySwap) : 'Unlimited'} 
                          />
                          <InfoCard 
                              label="Memory Reservation" 
                              value={container.HostConfig?.MemoryReservation ? formatBytes(container.HostConfig.MemoryReservation) : 'None'} 
                          />
                          <InfoCard 
                              label="SHM Size" 
                              value={container.HostConfig?.ShmSize ? formatBytes(container.HostConfig.ShmSize) : 'Default (64MB)'} 
                          />
                      </div>
                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
                          <InfoCard label="OOM Score Adj" value={container.HostConfig?.OomScoreAdj ?? 0} />
                          <InfoCard label="PID Mode" value={container.HostConfig?.PidMode || 'Default'} />
                          <InfoCard label="IPC Mode" value={container.HostConfig?.IpcMode || 'Default'} />
                          <InfoCard label="Network Mode" value={container.HostConfig?.NetworkMode || 'Default'} />
                      </div>
                  </GlassCard>

                  {/* GPU / Device Requests */}
                  {container.HostConfig?.DeviceRequests && container.HostConfig.DeviceRequests.length > 0 && (
                      <GlassCard className="p-6">
                          <div className="flex items-center space-x-3 mb-6">
                              <div className="p-2 bg-copper/20 rounded-lg">
                                  <ServerStackIcon className="w-5 h-5 text-copper" />
                              </div>
                              <div>
                                  <h3 className="text-lg font-semibold text-ink">GPU & Device Requests</h3>
                                  <p className="text-xs text-ink-muted">GPU and specialized device allocations</p>
                              </div>
                          </div>
                          <div className="space-y-4">
                              {container.HostConfig.DeviceRequests.map((device, i) => (
                                  <div key={i} className="bg-elevated/50 rounded-lg p-4 border border-border dark:border-white/5">
                                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
                                          <div>
                                              <div className="text-xs text-ink-muted uppercase mb-1">Driver</div>
                                              <div className="text-sm text-ink">{device.Driver || 'nvidia'}</div>
                                          </div>
                                          <div>
                                              <div className="text-xs text-ink-muted uppercase mb-1">Count</div>
                                              <div className="text-sm text-ink">{device.Count === -1 ? 'All' : device.Count}</div>
                                          </div>
                                          <div>
                                              <div className="text-xs text-ink-muted uppercase mb-1">Device IDs</div>
                                              <div className="text-sm text-ink">{device.DeviceIDs?.join(', ') || 'All'}</div>
                                          </div>
                                          <div>
                                              <div className="text-xs text-ink-muted uppercase mb-1">Capabilities</div>
                                              <div className="text-sm text-ink">{device.Capabilities?.flat().join(', ') || '-'}</div>
                                          </div>
                                      </div>
                                  </div>
                              ))}
                          </div>
                      </GlassCard>
                  )}

                  {/* Devices */}
                  {container.HostConfig?.Devices && container.HostConfig.Devices.length > 0 && (
                      <GlassCard className="p-6">
                          <div className="flex items-center space-x-3 mb-6">
                              <div className="p-2 bg-warning/20 rounded-lg">
                                  <WrenchScrewdriverIcon className="w-5 h-5 text-warning" />
                              </div>
                              <div>
                                  <h3 className="text-lg font-semibold text-ink">Device Mappings</h3>
                                  <p className="text-xs text-ink-muted">Host devices accessible to this container</p>
                              </div>
                          </div>
                          <div className="space-y-2">
                              {container.HostConfig.Devices.map((device, i) => (
                                  <div key={i} className="flex items-center space-x-3 p-3 bg-elevated/50 rounded-lg border border-border dark:border-white/5">
                                      <span className="text-sm text-ink-muted font-mono">{device.PathOnHost}</span>
                                      <span className="text-ink-muted">→</span>
                                      <span className="text-sm text-ice font-mono">{device.PathInContainer}</span>
                                      <span className="text-xs px-2 py-0.5 bg-elevated text-ink rounded font-medium">{device.CgroupPermissions}</span>
                                  </div>
                              ))}
                          </div>
                      </GlassCard>
                  )}

                  {/* Container Runtime Info */}
                  <GlassCard className="p-6">
                      <div className="flex items-center space-x-3 mb-6">
                          <div className="p-2 bg-elevated/20 rounded-lg">
                              <InformationCircleIcon className="w-5 h-5 text-ink-muted" />
                          </div>
                          <div>
                              <h3 className="text-lg font-semibold text-ink">Runtime Information</h3>
                              <p className="text-xs text-ink-muted">Container runtime and driver details</p>
                          </div>
                      </div>
                      <div className="grid grid-cols-2 md:grid-cols-4 gap-4">
                          <InfoCard label="Platform" value={container.Platform || 'linux'} />
                          <InfoCard label="Driver" value={container.Driver || '-'} />
                          <InfoCard label="Graph Driver" value={container.GraphDriver?.Name || '-'} />
                          <InfoCard label="Stdin Attached" value={container.Config?.AttachStdin ? 'Yes' : 'No'} />
                      </div>
                  </GlassCard>
              </div>
          )}
      </div>

      <ConfirmModal
        isOpen={confirmAction.isOpen}
        onClose={() => { if (!isActionLoading) setConfirmAction({ isOpen: false, action: '' }); }}
        onConfirm={() => executeAction(confirmAction.action)}
        title={`${confirmAction.action.charAt(0).toUpperCase()}${confirmAction.action.slice(1)} Container`}
        message={
          (confirmAction.action === 'remove'
            ? `Are you sure you want to remove "${container.Name}"? This action cannot be undone.`
            : confirmAction.action === 'restart'
            ? `Are you sure you want to restart "${container.Name}"? The container will briefly go offline.`
            : confirmAction.action === 'kill'
            ? `Are you sure you want to kill "${container.Name}"? It gets SIGKILL with no grace period.`
            : `Are you sure you want to ${confirmAction.action} "${container.Name}"?`) + (confirmWarning ? ` Note: ${confirmWarning}.` : '')
        }
        confirmText={confirmAction.action.charAt(0).toUpperCase() + confirmAction.action.slice(1)}
        isDestructive={['remove', 'stop', 'kill'].includes(confirmAction.action)}
        isLoading={isActionLoading}
        loadingText="Processing..."
      />

      {container && (
        <ResourceTuningModal
          isOpen={isTuningModalOpen}
          onClose={() => setIsTuningModalOpen(false)}
          onSuccess={() => fetchDetails()}
          containerId={container.Id}
          containerName={container.Name}
          currentHostId={currentHost?.id}
          currentHostConfig={container.HostConfig}
        />
      )}

      {/* Live Stack Reconfiguration Studio for Adopted Container */}
      {adoptedStackModal && currentHost && (
        <StackConfigEditorModal
          isOpen={!!adoptedStackModal}
          hostId={currentHost.id}
          stackName={adoptedStackModal}
          onClose={() => setAdoptedStackModal(null)}
          onReconciled={fetchDetails}
        />
      )}
    </div>
  );
};

declare global {
    interface Window {
        lastCpu?: number;
        lastSys?: number;
        lastNetRx?: number;
        lastNetTx?: number;
        lastDisk?: number;
    }
}
