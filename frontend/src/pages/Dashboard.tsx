import { useState, useEffect, useCallback } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import {
    TrashIcon,
    CubeIcon,
    PhotoIcon,
    CircleStackIcon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import toast from 'react-hot-toast';
import { getHostCapabilitiesAll } from '../lib/containerActions';
import { Link, useNavigate } from 'react-router-dom';
import { useSettings } from '../contexts/SettingsContext';
import { useHost } from '../contexts/HostContext';
import { clsx } from 'clsx';
import { actionArrow, inlineAction } from '../lib/ui';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { SkeletonRow } from '../components/ui/Skeleton';
import { useCache } from '../contexts/CacheContext';
import type { ContainerMetric, DiskUsageReport, HostNetwork, HostVolume } from '../types/host';

const SectionHeader = ({ title, subTitle, actions }: any) => (
    <div className="flex items-center justify-between mb-6">
        <div>
            <h2 className="text-xl font-bold text-ink">{title}</h2>
            <p className="text-sm text-ink-muted mt-1">{subTitle}</p>
        </div>
        <div className="flex space-x-3">{actions}</div>
    </div>
);

export const Dashboard = () => {
    const navigate = useNavigate();
    const { refreshInterval } = useSettings();
    const { currentHost } = useHost();
    // System prune touches containers, images, volumes and networks; all four must be supported.
    const pruneCap = getHostCapabilitiesAll(currentHost, ['container.remove', 'image.prune', 'volume.remove', 'network.remove']);
    // Clearing build cache is its own capability: docker/podman support it, plain
    // containerd does not, and the button should hide rather than error there.
    const buildCacheCap = getHostCapabilitiesAll(currentHost, ['buildcache.prune']);
    // `loading` is deliberately a *first load* flag, not a per-request flag: the
    // poller below calls fetchData() on an interval, and re-arming a spinner
    // every tick would blank a dashboard an operator is actively reading. It
    // used to be `const [, setLoading]`, whose value was never read, so the
    // "No containers found" / "No images found" rows flashed during the initial
    // multi-second load and looked like an empty fleet.
    const [loading, setLoading] = useState(true);
    const [, setSystemInfo] = useState<any>(null);
    const [systemStats, setSystemStats] = useState<any>(null);
    // The runtime's `system df` snapshot, which the agent reports on its own
    // slower cadence. It is the only place the build cache's size is visible —
    // the container counts above say nothing about bytes the builder is holding.
    const [diskUsage, setDiskUsage] = useState<DiskUsageReport | null>(null);
    
    // View state
    const [containers, setContainers] = useState<any[]>([]);
    const [images, setImages] = useState<any[]>([]);
    // Volumes and networks arrive on the same agent detail response; the
    // dashboard used to ignore them, so the only way to see them was to leave
    // the page. `metrics` is the per-container CPU/memory sample keyed by id.
    const [volumes, setVolumes] = useState<HostVolume[]>([]);
    const [networks, setNetworks] = useState<HostNetwork[]>([]);
    const [metrics, setMetrics] = useState<Record<string, ContainerMetric>>({});

    // No setLoading(true) here on purpose. `loading` starts true and is
    // cleared in `finally`, which gives exactly "first load in flight";
    // re-arming it would make every poll flash a skeleton.
    const fetchData = useCallback(async () => {
             try {
                if (currentHost?.id) {
                     // Unified Fetch: Always use Agent API
                     const { data } = await api.get(`/agents/${currentHost.id}`);
                     
                     // Map agent data
                     setSystemInfo({
                         Name: data.name,
                         NCPU: data.host_info?.cpus,
                         ...data.host_info
                     });
                     setSystemStats(data.stats); 
                     setDiskUsage(data.disk_usage ?? null);
                     setContainers(data.containers || []);
                     setImages(data.images || []);
                     setVolumes(data.volumes || []);
                     setNetworks(data.networks || []);
                     setMetrics(data.metrics || {});
                }
             } catch (e) {
                 console.error("Dashboard data load error", e);
             } finally {
                 setLoading(false);
             }
    }, [currentHost]);

    useEffect(() => {
        fetchData();

        const interval = setInterval(() => {
            fetchData();
        }, refreshInterval);

        return () => clearInterval(interval);
    }, [refreshInterval, fetchData]);

    // A host switch swaps the whole dataset, so the previous host's rows are
    // momentarily wrong rather than merely stale. Re-arm the first-load flag on
    // host change only — never on the poll.
    useEffect(() => {
        setLoading(true);
    }, [currentHost]);

    // Derived States
    const recentContainers = [...containers].slice(0, 5); 
    const largestImages = [...images].sort((a, b) => b.size - a.size).slice(0, 5);

    // One decimal, but "0.0%" reads as dead when a container is simply idle
    // between requests, so anything non-zero keeps a visible digit.
    const formatCpu = (percent: unknown) => {
        if (typeof percent !== 'number' || !Number.isFinite(percent)) return '—';
        if (percent === 0) return '0%';
        return `${percent < 0.1 ? percent.toFixed(2) : percent.toFixed(1)}%`;
    };

    const formatSize = (bytes: number) => {
        if (!Number.isFinite(bytes)) return '0 B';
        // Math.log(0) is -Infinity, which used to fall through and produce "NaN".
        if (bytes === 0) return '0 B';
        const k = 1024;
        const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.floor(Math.log(bytes) / Math.log(k));
        return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
    };

    // KPI strip. A cell is pushed only when its source field actually arrived:
    // an absent `stats` or an agent that reports no healthcheck must drop the
    // cell, not render 0, because a confident zero on a fleet dashboard reads as
    // "nothing is wrong" — which is the opposite of what an unknown means.
    const stateCount = (states: string[]) =>
        containers.filter((c) => states.includes(String(c.state || '').toLowerCase())).length;
    const healthCount = (wanted: string) =>
        containers.filter((c) => String(c.health || '').toLowerCase() === wanted).length;

    const running = stateCount(['running']);
    const stopped = stateCount(['exited', 'dead']);
    const restarting = stateCount(['restarting']);
    const unhealthy = healthCount('unhealthy');

    const cpuPercent =
        typeof systemStats?.cpu_percent === 'number' && !Number.isNaN(systemStats.cpu_percent)
            ? Math.round(systemStats.cpu_percent)
            : null;
    const memUsed = systemStats?.memory_used > 0 ? systemStats.memory_used : null;
    const memTotal = systemStats?.memory_total > 0 ? systemStats.memory_total : null;

    const kpis: { label: string; value: string; unit?: string; tone?: string }[] = [];
    if (containers.length > 0) {
        kpis.push({ label: 'Running', value: String(running), unit: `/ ${containers.length}`, tone: 'text-healthy' });
        if (unhealthy > 0) kpis.push({ label: 'Unhealthy', value: String(unhealthy), tone: 'text-critical' });
        if (restarting > 0) kpis.push({ label: 'Restarting', value: String(restarting), tone: 'text-warning' });
        if (stopped > 0) kpis.push({ label: 'Exited', value: String(stopped), tone: 'text-critical' });
    }
    if (cpuPercent !== null) kpis.push({ label: 'CPU', value: String(cpuPercent), unit: '%' });
    if (memUsed !== null) {
        kpis.push({ label: 'Memory', value: formatSize(memUsed), unit: memTotal ? `/ ${formatSize(memTotal)}` : undefined });
    }
    // The builder's cache is usually the single largest thing an operator can
    // reclaim, so it belongs next to CPU and memory rather than buried in the
    // storage page. A negative size means the runtime could not measure it,
    // which is different from an empty cache: show nothing rather than 0 B.
    const buildCacheSize = typeof diskUsage?.build_cache_size === 'number' ? diskUsage.build_cache_size : null;
    if (buildCacheSize !== null && buildCacheSize >= 0) {
        const entries = Array.isArray(diskUsage?.build_cache) ? diskUsage.build_cache.length : 0;
        kpis.push({
            label: 'Build Cache',
            value: formatSize(buildCacheSize),
            unit: entries > 0 ? `${entries} ${entries === 1 ? 'entry' : 'entries'}` : undefined,
            tone: buildCacheSize > 0 ? 'text-copper' : undefined,
        });
    }
    // The rest of the runtime's byte-level footprint, same source and same
    // caveat as the build cache: these are `system df` numbers, not filesystem
    // numbers, so images and container layers share bytes and the sum is not
    // the disk usage. That is why the host's own disk reading is shown here.
    (['images_size', 'volumes_size', 'containers_size'] as const).forEach((field) => {
        const bytes = diskUsage?.[field];
        if (typeof bytes !== 'number' || bytes < 0) return;
        // Suffixed with "size" rather than plain "Images"/"Volumes": this page
        // already has sections with those names, and the suffix says what the
        // number is. The count travels as the unit, because 5 volumes at 450 MB
        // and 5 at 450 GB are different problems.
        // "Container RW", not "Snapshots": containerd has no snapshot-bucket
        // size in `system df`, and the field is the sum of container writable
        // layers, which is what grows as a container writes to its filesystem.
        const label = field === 'images_size' ? 'Image Size' : field === 'volumes_size' ? 'Volume Size' : 'Container RW';
        const count = field === 'images_size' ? images.length : field === 'volumes_size' ? volumes.length : null;
        kpis.push({
            label,
            value: formatSize(bytes),
            unit: count ? `${count} total` : undefined,
        });
    });
    if (networks.length > 0) {
        kpis.push({ label: 'Networks', value: String(networks.length) });
    }
    const diskUsed = systemStats?.disk_used > 0 ? systemStats.disk_used : null;
    const diskTotal = systemStats?.disk_total > 0 ? systemStats.disk_total : null;
    if (diskUsed !== null) {
        const pct = typeof systemStats?.disk_percent === 'number' ? Math.round(systemStats.disk_percent) : null;
        kpis.push({
            label: 'Host Disk',
            value: formatSize(diskUsed),
            unit: diskTotal ? `/ ${formatSize(diskTotal)}` : (pct !== null ? `${pct}%` : undefined),
            tone: pct !== null && pct >= 85 ? 'text-critical' : undefined,
        });
    }

    const problemParts = [
        unhealthy > 0 ? `${unhealthy} unhealthy` : null,
        restarting > 0 ? `${restarting} restarting` : null,
        stopped > 0 ? `${stopped} exited` : null,
    ].filter(Boolean).join(' · ');

    const [confirmPrune, setConfirmPrune] = useState(false);
    const [isPruning, setIsPruning] = useState(false);
    const [confirmBuildCache, setConfirmBuildCache] = useState(false);
    const [isClearingCache, setIsClearingCache] = useState(false);
    const { invalidateHost } = useCache();

    const handleSystemPrune = async () => {
        if (!currentHost) return;
        if (!pruneCap.supported) {
            toast.error(pruneCap.reason ?? 'System prune is not supported by this host');
            return;
        }
        setIsPruning(true);
        try {
            const { data } = await api.post(`/agents/${currentHost.id}/system/prune`);
            const space = ((data?.containers_space || 0) + (data?.images_space || 0) + (data?.volumes_space || 0)) / 1024 / 1024;
            toast.success(`System pruned, reclaimed ${space.toFixed(1)} MB`);
            invalidateHost(currentHost.id);
            await fetchData();
        } catch {
            toast.error('Failed to system prune'); 
        } finally {
            setIsPruning(false);
            setConfirmPrune(false);
        }
    };

    const handleClearBuildCache = async () => {
        if (!currentHost) return;
        if (!buildCacheCap.supported) {
            toast.error(buildCacheCap.reason ?? 'Clearing build cache is not supported by this host');
            return;
        }
        setIsClearingCache(true);
        try {
            const { data } = await api.post(`/agents/${currentHost.id}/system/build-cache/prune`);
            const mb = (data?.space_reclaimed || 0) / 1024 / 1024;
            const count = Array.isArray(data?.caches_deleted) ? data.caches_deleted.length : 0;
            toast.success(`Build cache cleared, reclaimed ${mb.toFixed(1)} MB (${count} entr${count === 1 ? 'y' : 'ies'})`);
            invalidateHost(currentHost.id);
            await fetchData();
        } catch {
            toast.error('Failed to clear build cache');
        } finally {
            setIsClearingCache(false);
            setConfirmBuildCache(false);
        }
    };


    return (
        <div className="space-y-8 pb-20">
            {/* Header */}
            <div className="flex items-center justify-between">
                <div>
                     <h1 className="page-title text-ink mb-1">
                        Dashboard
                    </h1>
                     <p className="text-ink-muted">
                        Managing {currentHost?.name || 'Host'}
                     </p>
                </div>
                <div className="flex items-center gap-3">
                    {/* Build cache first: it is the narrower, safer action, and
                        reads as the thing to try before the destructive prune. */}
                    <button
                        onClick={() => setConfirmBuildCache(true)}
                        disabled={!buildCacheCap.supported}
                        title={buildCacheCap.supported ? undefined : buildCacheCap.reason}
                        className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-border text-ink-muted hover:bg-elevated hover:text-ink transition-colors"
                    >
                        <CircleStackIcon className="w-4 h-4" />
                        Clear Build Cache
                    </button>
                    <button
                        onClick={() => setConfirmPrune(true)}
                        disabled={!pruneCap.supported}
                        title={pruneCap.supported ? undefined : pruneCap.reason}
                        className="inline-flex h-8 items-center gap-2 text-xs font-medium px-3.5 rounded-lg border border-critical/30 dark:border-critical/20 text-critical hover:bg-critical/10 dark:hover:bg-critical/10 transition-colors"
                    >
                        <TrashIcon className="w-4 h-4" />
                        System Prune
                    </button>
                </div>
            </div>

            {/* Hosts used to be rendered here as cards. They live on /hosts now,
                which owns both the list and the grid view (with CPU/Memory/Disk);
                hosting a second copy here meant two implementations of the same
                card drifting, and this one showed "NaN undefined" for any host
                that had not reported stats yet. */}

            {/* Problem banner: whatever is on fire is the first thing on the page.
                Absent when nothing is failing — an "all good" banner would train
                the eye to skip the slot that exists to be noticed. */}
            {problemParts && (
                /* Plain utilities rather than GlassCard: `.glass` is declared after
                   the border utilities inside @layer utilities, so a border-* class
                   on a .glass element loses the cascade and never paints. */
                <div
                    role="status"
                    className="flex items-center gap-3 rounded-ui border border-critical/40 bg-critical/10 p-4"
                >
                    <span className="h-2.5 w-2.5 flex-none rounded-full bg-critical" aria-hidden="true" />
                    <div className="min-w-0 flex-1">
                        <p className="num text-sm font-semibold text-ink">{problemParts}</p>
                        <p className="text-xs text-ink-muted">On {currentHost?.name || 'this host'}</p>
                    </div>
                    <button
                        onClick={() => navigate('/containers')}
                        className={clsx('text-xs font-medium', inlineAction())}
                    >
                        Review
                    </button>
                </div>
            )}

            {/* Live status only. The time-series charts moved to /analytics so that
                this page answers "what is happening right now" in one screen,
                instead of pushing the KPI strip off the top with twelve charts. */}
            {kpis.length > 0 && (
                <GlassCard className="p-0 overflow-hidden" role="group" aria-label="Key metrics">
                    <div className="flex items-center justify-between gap-4 border-b border-border px-4 py-2.5">
                        <p className="text-xs uppercase tracking-wide text-ink-muted">
                            Live status &middot; {currentHost?.name || 'this host'}
                        </p>
                        <Link
                            to="/analytics"
                            className={clsx(inlineAction({ tone: 'copper' }), 'group inline-flex flex-none items-center gap-1.5 text-xs font-medium')}
                        >
                            View more
                            <span aria-hidden className={actionArrow}>&rarr;</span>
                        </Link>
                    </div>
                    {/* Four across on a laptop (two rows once the byte-level cells
                        join), one row on an ultrawide. Cells wrap, so the hairline
                        dividers stay continuous either way. */}
                    <div className="grid grid-cols-2 gap-px bg-border sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-4 2xl:grid-cols-8">
                        {kpis.map((kpi) => (
                            <div key={kpi.label} className="bg-surface px-4 py-3">
                                <div className="flex flex-col gap-1 min-w-0">
                                    <span className="text-xs uppercase tracking-wide text-ink-muted">{kpi.label}</span>
                                    <span className="num font-mono text-xl font-semibold leading-none tracking-tight text-ink">
                                        <span className={kpi.tone}>{kpi.value}</span>
                                        {kpi.unit && <span className="text-sm text-ink-muted"> {kpi.unit}</span>}
                                    </span>
                                </div>
                            </div>
                        ))}
                    </div>
                </GlassCard>
            )}

            {/* Resources Grid */}
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-8">
                
                {/* Recent Containers */}
                <div>
                     <SectionHeader 
                        title="Containers" 
                        subTitle={`${containers.length} total \u00b7 most recent first`}
                        actions={
                             <button
                                onClick={() => navigate('/containers')}
                                className={clsx(inlineAction(), 'group text-xs font-medium')}
                            >
                                View All
                                <span aria-hidden className={actionArrow}>→</span>
                            </button>
                        }
                    />
                    <GlassCard className="p-0 overflow-hidden">
                        <table className="w-full text-left text-sm text-ink-muted">
                            <thead className="bg-elevated dark:bg-black/20 text-xs text-ink-muted uppercase font-medium">
                                <tr>
                                    <th className="px-6 py-3">Name</th>
                                    <th className="px-6 py-3">Image</th>
                                    {/* Per-container samples, so a host that looks idle in
                                        aggregate can still be traced to the one container
                                        pinning a core. */}
                                    <th className="px-6 py-3 text-right">CPU</th>
                                    <th className="px-6 py-3 text-right">Mem</th>
                                    <th className="px-6 py-3 text-right">State</th>
                                    <th className="px-6 py-3 text-right">Status</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border dark:divide-white/5">
                                {recentContainers.map(c => (
                                    <tr key={c.id} className="hover:bg-row-hover transition-colors cursor-pointer" onClick={() => navigate(`/containers/${c.id}`)}>
                                        <td className="px-6 py-4 font-medium text-ink flex items-center space-x-3">
                                            <CubeIcon className="w-4 h-4 text-ink-muted" />
                                            <span className="truncate max-w-[120px]" title={c.name}>{c.name?.replace('/', '') || 'Unnamed'}</span>
                                        </td>
                                        <td className="px-6 py-4 font-mono text-xs text-ink-muted truncate max-w-[150px]" title={c.image}>
                                            {c.image?.split(':')[0] || '<none>'}
                                        </td>
                                        <td className="px-6 py-4 text-right font-mono text-xs whitespace-nowrap">
                                            {formatCpu(metrics[c.id]?.cpu_percent)}
                                        </td>
                                        <td className="px-6 py-4 text-right font-mono text-xs whitespace-nowrap">
                                            {/* memory_percent is meaningless for a container with no
                                                cgroup limit (the runtime reports ~0), so the raw
                                                usage is what actually means something here. */}
                                            {(metrics[c.id]?.memory_usage ?? 0) > 0 ? formatSize(metrics[c.id]!.memory_usage!) : '—'}
                                        </td>
                                        <td className="px-6 py-4 text-right">
                                             <span className={`inline-flex items-center px-2 py-0.5 rounded text-xs font-bold border ${
                                                c.state === 'running' 
                                                ? 'bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20' 
                                                : 'bg-elevated text-ink-muted border-border'
                                            }`}>
                                                {c.state}
                                            </span>
                                        </td>
                                        <td className="px-6 py-4 text-right text-xs font-mono">
                                            {c.status}
                                        </td>
                                    </tr>
                                ))}
                                {loading ? (
                                    <SkeletonRow columns={6} label="Loading containers" />
                                ) : recentContainers.length === 0 ? (
                                    <tr><td colSpan={6} className="text-center py-6 text-ink-muted">No containers found</td></tr>
                                ) : null}
                            </tbody>
                        </table>
                    </GlassCard>
                </div>

                {/* Largest Images */}
                 <div>
                     <SectionHeader 
                        title="Images" 
                        subTitle={`${images.length} total \u00b7 largest first`}
                        actions={
                             <button
                                onClick={() => navigate('/images')}
                                className={clsx(inlineAction({ tone: 'copper' }), 'group text-xs font-medium')}
                            >
                                View All
                                <span aria-hidden className={actionArrow}>→</span>
                            </button>
                        }
                    />
                    <GlassCard className="p-0 overflow-hidden">
                        <table className="w-full text-left text-sm text-ink-muted">
                             <thead className="bg-elevated dark:bg-black/20 text-xs text-ink-muted uppercase font-medium">
                                <tr>
                                    <th className="px-6 py-3">Repository</th>
                                    <th className="px-6 py-3">Tag</th>
                                    <th className="px-6 py-3 text-right">Status</th>
                                    <th className="px-6 py-3 text-right">Size</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border dark:divide-white/5">
                                 {largestImages.map(img => (
                                    <tr key={img.id} className="hover:bg-row-hover transition-colors cursor-pointer" onClick={() => navigate(`/images/${img.id}`)}>
                                        <td className="px-6 py-4 font-medium text-ink flex items-center space-x-3">
                                            <PhotoIcon className="w-4 h-4 text-ink-muted" />
                                            <span className="truncate max-w-[140px]" title={img.repo}>{img.repo || (img.repo_tags && img.repo_tags[0]?.split(':')[0]) || (img.RepoTags && img.RepoTags[0]?.split(':')[0]) || '<none>'}</span>
                                        </td>
                                         <td className="px-6 py-4 font-mono text-xs text-ink-muted">
                                            {img.tags && img.tags.length > 0 ? img.tags[0].split(':')[1] || 'latest' : (img.repo_tags && img.repo_tags[0]?.split(':')[1]) || (img.RepoTags && img.RepoTags[0]?.split(':')[1]) || 'latest'}
                                        </td>
                                        <td className="px-6 py-4 text-right">
                                             <span className={`inline-flex items-center px-2 py-0.5 rounded text-xs font-bold border ${
                                                img.status === 'used' 
                                                ? 'bg-warning/10 text-warning border-warning/30 dark:border-warning/20' 
                                                : 'bg-elevated text-ink-muted border-border'
                                            }`}>
                                                {img.status === 'used' ? 'Used' : 'Unused'}
                                            </span>
                                        </td>
                                         <td className="px-6 py-4 text-right font-mono text-ink">
                                            {formatSize(img.size)}
                                        </td>
                                    </tr>
                                ))}
                                {loading ? (
                                    <SkeletonRow columns={4} label="Loading images" />
                                ) : largestImages.length === 0 ? (
                                    <tr><td colSpan={4} className="text-center py-6 text-ink-muted">No images found</td></tr>
                                ) : null}
                            </tbody>
                        </table>
                    </GlassCard>
                </div>

            </div>

            {/* Storage and connectivity, same agent detail response and same poll
                as everything above, so the four sections agree with each other. */}
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-8">
                <div>
                    <SectionHeader
                        title="Volumes"
                        subTitle={`${volumes.length} total`}
                        actions={
                            <button
                                onClick={() => navigate('/volumes')}
                                className={clsx(inlineAction({ tone: 'copper' }), 'group text-xs font-medium')}
                            >
                                View All
                                <span aria-hidden className={actionArrow}>&rarr;</span>
                            </button>
                        }
                    />
                    <GlassCard className="p-0 overflow-hidden">
                        <table className="w-full text-left text-sm text-ink-muted">
                            <thead className="bg-elevated dark:bg-black/20 text-xs text-ink-muted uppercase font-medium">
                                <tr>
                                    <th className="px-6 py-3">Name</th>
                                    <th className="px-6 py-3">Driver</th>
                                    <th className="px-6 py-3 text-right">Used by</th>
                                    <th className="px-6 py-3 text-right">Size</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border dark:divide-white/5">
                                {volumes.slice(0, 5).map((v) => {
                                    // The runtime reports -1 when it could not size a
                                    // volume; that is not the same as an empty volume.
                                    const size = typeof v?.usage_data?.size === 'number' && v.usage_data.size >= 0 ? v.usage_data.size : null;
                                    return (
                                        <tr key={v.name} className="hover:bg-row-hover transition-colors cursor-pointer" onClick={() => navigate('/volumes')}>
                                            <td className="px-6 py-4 font-medium text-ink">
                                                <span className="truncate max-w-[160px] block" title={v.name}>{v.name}</span>
                                            </td>
                                            <td className="px-6 py-4 font-mono text-xs">{v.driver || 'local'}</td>
                                            <td className="px-6 py-4 text-right text-xs">
                                                {(v.usage_data?.ref_count ?? 0) > 0 ? `${v.usage_data?.ref_count} container(s)` : 'unused'}
                                            </td>
                                            <td className="px-6 py-4 text-right font-mono text-ink">
                                                {size === null ? 'unknown' : formatSize(size)}
                                            </td>
                                        </tr>
                                    );
                                })}
                                {volumes.length === 0 && (
                                    <tr><td colSpan={4} className="text-center py-6 text-ink-muted">No volumes found</td></tr>
                                )}
                            </tbody>
                        </table>
                    </GlassCard>
                </div>

                <div>
                    <SectionHeader
                        title="Networks"
                        subTitle={`${networks.length} total`}
                        actions={
                            <button
                                onClick={() => navigate('/networks')}
                                className={clsx(inlineAction({ tone: 'copper' }), 'group text-xs font-medium')}
                            >
                                View All
                                <span aria-hidden className={actionArrow}>&rarr;</span>
                            </button>
                        }
                    />
                    <GlassCard className="p-0 overflow-hidden">
                        <table className="w-full text-left text-sm text-ink-muted">
                            <thead className="bg-elevated dark:bg-black/20 text-xs text-ink-muted uppercase font-medium">
                                <tr>
                                    <th className="px-6 py-3">Name</th>
                                    <th className="px-6 py-3">Driver</th>
                                    <th className="px-6 py-3">Subnet</th>
                                    <th className="px-6 py-3 text-right">Attached</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border dark:divide-white/5">
                                {networks.slice(0, 5).map((n) => {
                                    const attached = n.containers ?? 0;
                                    return (
                                    <tr key={n.id || n.name} className="hover:bg-row-hover transition-colors cursor-pointer" onClick={() => navigate('/networks')}>
                                        <td className="px-6 py-4 font-medium text-ink">{n.name}</td>
                                        <td className="px-6 py-4 font-mono text-xs">{n.driver || 'bridge'}</td>
                                        <td className="px-6 py-4 font-mono text-xs">{n?.ipam?.config?.[0]?.subnet || '—'}</td>
                                        <td className="px-6 py-4 text-right text-xs">
                                            <span className={clsx('inline-flex items-center px-2 py-0.5 rounded text-xs font-bold border', attached > 0 ? 'bg-elevated text-ink-muted border-border' : 'bg-surface-outlined text-ink-faint border-border')}>
                                                {attached > 0 ? attached : 'empty'}
                                            </span>
                                        </td>
                                    </tr>
                                    );
                                })}
                                {networks.length === 0 && (
                                    <tr><td colSpan={4} className="text-center py-6 text-ink-muted">No networks found</td></tr>
                                )}
                            </tbody>
                        </table>
                    </GlassCard>
                </div>
            </div>
            <ConfirmModal
                isOpen={confirmPrune}
                onClose={() => { if (!isPruning) setConfirmPrune(false); }}
                onConfirm={handleSystemPrune}
                title="System Prune"
                message="Remove all unused containers, images, networks, and volumes? This cannot be undone and may reclaim significant disk space."
                confirmText="Prune All"
                isDestructive={true}
                isLoading={isPruning}
                loadingText="Pruning System..."
            />
            <ConfirmModal
                isOpen={confirmBuildCache}
                onClose={() => { if (!isClearingCache) setConfirmBuildCache(false); }}
                onConfirm={handleClearBuildCache}
                title="Clear Build Cache"
                message="Remove unused build cache entries on this host. Images, containers and volumes are untouched; in-use cache is kept, so a build running right now is safe."
                confirmText="Clear Cache"
                isDestructive={false}
                isLoading={isClearingCache}
                loadingText="Clearing cache..."
            />
        </div>
    );
};
