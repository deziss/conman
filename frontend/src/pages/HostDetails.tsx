import { useParams, useNavigate } from 'react-router-dom';
import { clsx } from 'clsx';
import { useState, useEffect } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { ContainerdInstallPanel } from '../components/ContainerdInstallPanel';
import { HealthDot, HostRings } from '../components/RingGauge';
import { ArrowLeftIcon, CursorArrowRaysIcon, CubeIcon } from '@heroicons/react/24/outline';
import api from '../services/api';
import { Loading } from '../components/ui/Loading';
import { inlineTargetIce } from '../lib/ui';
import type { ContainerMetric, Host } from '../types/host';
import {
    formatBytes,
    formatTimeAgo,
    hostCounts,
    hostGauges,
    hostRuntime,
    runtimeBadge,
} from '../lib/hostStats';

/** The fields this page reads off a container in a host report. */
interface HostContainer {
    id: string;
    name?: string;
    names?: string[];
    image?: string;
    state?: string;
}

/** Cumulative counters are optional; an agent that hasn't reported has no rate. */
const formatBytesOrDash = (bytes: number | undefined) =>
    typeof bytes === 'number' ? formatBytes(bytes) : '—';

/** Label/value pair used by the compact cards on this page. */
const Fact = ({ label, value, mono }: { label: string; value: string; mono?: boolean }) => (
    <div className="min-w-0">
        <dt className="text-xs text-ink-muted">{label}</dt>
        <dd className={`mt-1 text-ink truncate ${mono ? 'num' : ''}`}>{value}</dd>
    </div>
);

/**
 * One host: what it is (system information), how loaded it is (the same
 * CPU/Memory/Disk rings the Hosts list shows) and what runs on it.
 *
 * The detail fetch is the agent's full report, which carries fields the list
 * response omits (`metrics` per container), so it is fetched directly rather
 * than read out of HostContext.
 */
export const HostDetails = () => {
    const { id } = useParams();
    const navigate = useNavigate();
    const [agent, setAgent] = useState<Host | null>(null);
    const [loading, setLoading] = useState(true);

    const fetchAgent = async () => {
        try {
            const { data } = await api.get(`/agents/${id}`);
            setAgent(data);
        } catch (error) {
            console.error('Failed to fetch agent', error);
        } finally {
            setLoading(false);
        }
    };

    useEffect(() => {
        fetchAgent();
        const interval = setInterval(fetchAgent, 10000); // Poll every 10s
        return () => clearInterval(interval);
    }, [id]);

    if (loading) return <Loading />;
    if (!agent) return <div className="text-center py-10 text-ink-muted">Host not found</div>;

    const systemInfo = agent.host_info || {};
    const metrics = agent.metrics || {}; // detail response only
    const hostname = systemInfo.hostname || agent.id;

    const containers: HostContainer[] = (agent.containers as HostContainer[] | undefined || []).map((c) => ({
        ...c,
        name: c.name || (c.names && c.names.length > 0 ? c.names[0].replace(/^\//, '') : 'Unnamed'),
    }));

    const gauges = hostGauges(agent.stats, systemInfo.cpus || 0);
    const runtime = hostRuntime(agent);
    const running = containers.filter((c) => c.state === 'running').length;
    const counts = hostCounts(agent);
    // Only counts the detail report actually carries; the table below owns the
    // container counts, so these stay to the objects it does not list.
    const inventory = [
        { label: 'Images', value: counts.images },
        { label: 'Volumes', value: agent.volumes?.length },
        { label: 'Networks', value: agent.networks?.length },
        { label: 'Runtime namespaces', value: systemInfo.namespaces?.length },
    ].filter((i) => typeof i.value === 'number');

    /** Fields the agent may not have answered; "Unknown" beats a blank cell.
     *  OS is not here — the header already states it. */
    const facts: { label: string; value: string }[] = [
        { label: 'Runtime version', value: systemInfo.runtime_version || systemInfo.docker_version || 'Unknown' },
        { label: 'Kernel', value: systemInfo.kernel_version || 'Unknown' },
        { label: 'Architecture', value: systemInfo.architecture || 'Unknown' },
        { label: 'Mode', value: agent.mode || 'hybrid' },
        { label: 'Agent version', value: agent.agent_version || 'unknown' },
        { label: 'Storage driver', value: systemInfo.storage_driver || 'Unknown' },
        { label: 'Runtime root', value: systemInfo.runtime_root_dir || 'Unknown' },
        ...(systemInfo.namespace ? [{ label: 'Namespace', value: String(systemInfo.namespace) }] : []),
        { label: 'Last Report', value: formatTimeAgo(agent.last_report) },
        { label: 'Last Heartbeat', value: formatTimeAgo(agent.last_heartbeat) },
    ];

    return (
        <div className="space-y-6">
            <div className="flex items-center justify-between gap-4 flex-wrap">
                <button
                    onClick={() => navigate('/hosts')}
                    className={clsx(inlineTargetIce, 'text-sm text-ink-muted hover:text-ice')}
                >
                    <ArrowLeftIcon className="w-4 h-4 shrink-0" />
                    Back to Hosts
                </button>
            </div>

            {/* Header states identity once: name, hostname + OS, runtime. Nothing
                below repeats any of it. */}
            <div className="flex items-start justify-between gap-4 flex-wrap">
                <div className="flex items-center gap-2.5 min-w-0">
                    <HealthDot status={agent.status} className="mt-1.5" />
                    <div className="min-w-0">
                        <h1 className="page-title text-ink mb-1">{agent.name}</h1>
                        <p className="text-ink-muted font-mono text-sm">
                            {hostname}
                            {systemInfo.os ? ` • ${systemInfo.os}` : ''}
                        </p>
                    </div>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                    <span className={`px-2 py-1 rounded text-xs font-medium border ${runtimeBadge(runtime)}`}>
                        {runtime}
                    </span>
                    <span className="text-xs text-ink-muted capitalize">{agent.status}</span>
                </div>
            </div>

            {/* Utilisation fills the row: the rings the Hosts list uses, plus the
                I/O and inventory numbers that card used to crowd out. */}
            <div className="grid grid-cols-1 xl:grid-cols-3 gap-6">
                <GlassCard className="p-6 xl:col-span-2">
                    <h3 className="text-lg font-medium text-ink mb-4">System Resources</h3>
                    <HostRings gauges={gauges} className="flex-wrap gap-x-10 gap-y-4" />
                </GlassCard>
                <GlassCard className="p-6">
                    {/* Cumulative counters since boot, not rates — the agent
                        reports totals, so the card says totals. */}
                    <h3 className="text-lg font-medium text-ink mb-4">I/O since boot</h3>
                    <dl className="grid grid-cols-2 gap-4 text-sm">
                        <Fact label="Network in" value={formatBytesOrDash(agent.stats?.network_rx)} mono />
                        <Fact label="Network out" value={formatBytesOrDash(agent.stats?.network_tx)} mono />
                        <Fact label="Disk read" value={formatBytesOrDash(agent.stats?.disk_read)} mono />
                        <Fact label="Disk write" value={formatBytesOrDash(agent.stats?.disk_write)} mono />
                    </dl>
                    {inventory.length > 0 && (
                        <dl className="mt-4 space-y-2 border-t border-border pt-4 text-sm">
                            {inventory.map((i) => (
                                <div key={i.label} className="flex items-center justify-between gap-4">
                                    <dt className="text-xs text-ink-muted">{i.label}</dt>
                                    <dd className="num text-ink">{i.value}</dd>
                                </div>
                            ))}
                        </dl>
                    )}
                </GlassCard>
            </div>

            <GlassCard className="p-6">
                <h3 className="text-lg font-medium text-ink mb-4">System Information</h3>
                <div className="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-4 gap-4 text-sm">
                    {facts.map((f) => (
                        <div key={f.label} className="min-w-0">
                            <p className="text-xs uppercase tracking-wide text-ink-muted">{f.label}</p>
                            <p className="text-ink font-medium truncate mt-0.5" title={f.value}>
                                {f.value}
                            </p>
                        </div>
                    ))}
                </div>
            </GlassCard>

            {/* containerd bootstrap: renders nothing unless the agent reports it
                can install here (bare metal, no containerd, elevated). */}
            <ContainerdInstallPanel host={agent} onInstalled={fetchAgent} />

            <div>
                <h3 className="text-xl font-bold text-ink mb-4">
                    Containers{' '}
                    <span className="text-ink-muted font-normal text-base">
                        ({running} running / {containers.length})
                    </span>
                </h3>
                <GlassCard className="p-0 overflow-hidden">
                    <table className="w-full text-left text-sm text-ink-muted">
                        <thead className="bg-elevated dark:bg-black/20 text-xs text-ink-muted uppercase font-medium">
                            <tr>
                                <th className="px-6 py-3">Name</th>
                                <th className="px-6 py-3">Image</th>
                                <th className="px-6 py-3 text-right">State</th>
                                <th className="px-6 py-3 text-right">CPU</th>
                                <th className="px-6 py-3 text-right">Memory</th>
                                <th className="px-6 py-3 text-right">Net I/O</th>
                            </tr>
                        </thead>
                        <tbody className="divide-y divide-border dark:divide-white/5">
                            {containers.map((c) => {
                                const m: ContainerMetric = metrics[c.id] ?? {};
                                return (
                                    <tr
                                        key={c.id}
                                        className="hover:bg-elevated dark:hover:bg-surface/5 transition-colors cursor-pointer"
                                        onClick={() => navigate(`/hosts/${agent.id}/containers/${c.id}`)}
                                    >
                                        <td className="px-6 py-4 font-medium text-ink">
                                            <div className="flex items-center space-x-3">
                                                <span
                                                    className={`w-2 h-2 rounded-full shrink-0 ${
                                                        c.state === 'running' ? 'bg-healthy' : 'bg-elevated'
                                                    }`}
                                                />
                                                <CubeIcon className="w-4 h-4 text-ink-muted shrink-0" />
                                                <span className="truncate max-w-[220px]" title={c.name}>
                                                    {c.name || 'Unnamed'}
                                                </span>
                                            </div>
                                        </td>
                                        <td
                                            className="px-6 py-4 font-mono text-xs text-ink-muted truncate max-w-[220px]"
                                            title={c.image}
                                        >
                                            {c.image?.split(':')[0] || '<none>'}
                                        </td>
                                        <td className="px-6 py-4 text-right">
                                            <span
                                                className={`inline-flex items-center px-2 py-0.5 rounded text-xs font-bold border ${
                                                    c.state === 'running'
                                                        ? 'bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20'
                                                        : 'bg-elevated text-ink-muted border-border'
                                                }`}
                                            >
                                                {c.state}
                                            </span>
                                        </td>
                                        <td className="px-6 py-4 text-right font-mono text-xs text-info">
                                            {m.cpu_percent !== undefined ? `${m.cpu_percent.toFixed(2)}%` : '-'}
                                        </td>
                                        <td className="px-6 py-4 text-right font-mono text-xs text-copper">
                                            {m.memory_usage ? formatBytes(m.memory_usage) : '-'}
                                        </td>
                                        <td className="px-6 py-4 text-right font-mono text-xs text-ink-muted">
                                            {m.network_rx ? `↓${formatBytes(m.network_rx)}` : '-'}
                                        </td>
                                    </tr>
                                );
                            })}
                            {(!containers || containers.length === 0) && (
                                <tr>
                                    <td colSpan={6} className="text-center py-6 text-ink-muted">
                                        No containers found
                                    </td>
                                </tr>
                            )}
                        </tbody>
                    </table>
                </GlassCard>
            </div>

            <div className="text-xs text-ink-muted flex items-center gap-1.5">
                <CursorArrowRaysIcon className="w-3.5 h-3.5" />
                Click a container row to open it.
            </div>
        </div>
    );
};
