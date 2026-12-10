import { useState, useEffect, useCallback } from 'react';
import { GlassCard } from '../components/ui/GlassCard';
import { 
    CpuChipIcon, 
    ServerIcon, 
    CircleStackIcon, 
    TrashIcon, 
    CubeIcon,
    PhotoIcon,
    GlobeAltIcon
} from '@heroicons/react/24/outline';
import api from '../services/api';
import toast from 'react-hot-toast';
import { getHostCapabilitiesAll } from '../lib/containerActions';
import { useNavigate } from 'react-router-dom';
import { useSettings } from '../contexts/SettingsContext';
import { useHost } from '../contexts/HostContext';
import { clsx } from 'clsx';
import { actionArrow, inlineAction } from '../lib/ui';
import { AddHostModal } from '../components/AddHostModal';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { SkeletonRow } from '../components/ui/Skeleton';
import { HistoryPanel } from '../components/dashboard/HistoryPanel';
import { useCache } from '../contexts/CacheContext';

// -- Linear Progress Bar Component --
const LinearProgress = ({ percent, color }: { percent: number, color: string }) => {
    // Static color mapping using inline styles to prevent Tailwind purging
    const colorMap: Record<string, string> = {
        'indigo': 'var(--status-info)',
        'purple': 'var(--brand-accent)', 
        'emerald': 'var(--status-healthy)',
        'cyan': 'var(--accent-secondary)',
        'rose': 'var(--status-critical)',
        'amber': 'var(--status-warning)'
    };

    const barColor = colorMap[color] || 'var(--status-info)';

    return (
        <div className="w-full bg-elevated rounded-full h-2 overflow-hidden">
            <div 
                className="h-2 rounded-full transition-all duration-1000 ease-out"
                style={{ 
                    width: `${percent}%`,
                    backgroundColor: barColor 
                }}
            />
        </div>
    );
};

// -- Stat Card with Linear Bar (Compact) --
const StatCard = ({ title, percent, used, total, icon: Icon, color }: any) => {
    const textColorMap: Record<string, string> = {
        'indigo': 'var(--status-info)',
        'purple': 'var(--brand-accent-strong)',
        'emerald': 'var(--status-healthy)',
        'cyan': 'var(--accent-secondary)',
        'rose': 'var(--status-critical)',
        'amber': 'var(--status-warning)'
    };

    const textColor = textColorMap[color] || 'var(--status-info)';

    return (
        <div className="p-2 bg-elevated dark:bg-black/20 rounded-lg border border-border dark:border-white/5">
            <div className="flex items-center justify-between mb-1">
                <div className="flex items-center space-x-1.5">
                    <Icon className="w-3.5 h-3.5" style={{ color: textColor }} />
                    <span className="text-xs font-medium text-ink-muted">{title}</span>
                </div>
                <span className="text-xs font-bold text-ink">{percent}%</span>
            </div>
            
            <LinearProgress percent={percent} color={color} />
            
            <div className="flex justify-between text-[10px] mt-1 font-mono">
                <span style={{ color: textColor }}>{used}</span>
                <span className="text-ink-muted">{total}</span>
            </div>
        </div>
    );
};

// -- Environment Card with Stats --
const EnvironmentCard = ({ env, stats, systemInfo, isActive, onClick }: any) => {
    const formatSize = (bytes: number) => {
        if (!bytes && bytes !== 0) return '0 B';
        const k = 1024;
        const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.floor(Math.log(bytes) / Math.log(k));
        return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
    };

    const cpuPercent = stats?.cpu_percent ? Math.round(stats.cpu_percent) : 0;
    const totalCores = systemInfo?.NCPU || (env.host_info?.cpus) || 0;
    const usedCores = Math.round((cpuPercent / 100) * totalCores * 10) / 10; // Estimated used cores

    return (
        <GlassCard 
            className={`p-5 cursor-pointer transition-all hover:scale-[1.02] ${isActive ? 'ring-2 ring-ice' : ''}`}
            onClick={onClick}
        >
            {/* Header */}
            <div className="flex items-start justify-between mb-4">
                <div className="flex items-center space-x-3">
                    <div className={`p-2 rounded-lg ${isActive ? 'bg-ice/20 text-ice' : 'bg-elevated text-ink-muted'}`}>
                        <GlobeAltIcon className="w-5 h-5" />
                    </div>
                    <div>
                        <h3 className="font-semibold text-ink">{env.name}</h3>
                        <p className="text-xs text-ink-muted font-mono">
                            {env.host_info?.hostname || env.host || 'localhost'}
                        </p>
                    </div>
                </div>
                <span className={`px-2 py-1 rounded text-xs font-bold ${
                    isActive 
                        ? 'bg-healthy/10 dark:bg-healthy/20 text-healthy border border-healthy/30' 
                        : 'bg-elevated text-ink-muted border border-border'
                }`}>
                    {isActive ? 'Active' : 'Idle'}
                </span>
            </div>

            {/* Stats Grid */}
            <div className="grid grid-cols-3 gap-3">
                <StatCard 
                    title="CPU" 
                    percent={cpuPercent}
                    used={`${usedCores} cores`}
                    total={`${totalCores} cores`}
                    icon={CpuChipIcon}
                    color="indigo"
                />
                <StatCard 
                    title="Memory" 
                    percent={stats?.memory_percent ? Math.round(stats.memory_percent) : 0}
                    used={formatSize(stats?.memory_used || 0)}
                    total={formatSize(stats?.memory_total || 0)}
                    icon={CircleStackIcon}
                    color="purple"
                />
                <StatCard 
                    title="Disk" 
                    percent={stats?.disk_percent ? Math.round(stats.disk_percent) : 0}
                    used={formatSize(stats?.disk_used || 0)}
                    total={formatSize(stats?.disk_total || 0)}
                    icon={ServerIcon}
                    color="emerald"
                />
            </div>

            {/* Quick Info */}
            <div className="mt-4 pt-4 border-t border-border dark:border-white/5 flex items-center justify-between text-xs">
                <div className="flex space-x-4">
                    <span className="text-ink-muted">
                        <span className="text-healthy font-bold">{env.running_containers || (env.containers?.filter((c:any) => c.state === 'running').length) || 0}</span> running
                    </span>
                    <span className="text-ink-muted">
                        <span className="text-ink font-bold">{env.total_containers || (env.containers?.length) || 0}</span> total
                    </span>
                </div>
                <span className="text-ink-muted">{env.images?.length || env.image_count || 0} images</span>
            </div>
        </GlassCard>
    );
};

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
    // `loading` is deliberately a *first load* flag, not a per-request flag: the
    // poller below calls fetchData() on an interval, and re-arming a spinner
    // every tick would blank a dashboard an operator is actively reading. It
    // used to be `const [, setLoading]`, whose value was never read, so the
    // "No containers found" / "No images found" rows flashed during the initial
    // multi-second load and looked like an empty fleet.
    const [loading, setLoading] = useState(true);
    const [, setSystemInfo] = useState<any>(null);
    const [, setSystemStats] = useState<any>(null); 
    
    // View state
    const [containers, setContainers] = useState<any[]>([]);
    const [images, setImages] = useState<any[]>([]);
    const [remoteEnvs, setRemoteEnvs] = useState<any[]>([]);
    const [showAddHost, setShowAddHost] = useState(false);

    // No setLoading(true) here on purpose. `loading` starts true and is
    // cleared in `finally`, which gives exactly "first load in flight";
    // re-arming it would make every poll flash a skeleton.
    const fetchData = useCallback(async () => {
             try {
                // Fetch all agents for environment list
                const envRes = await api.get('/agents').catch(() => ({ data: [] }));
                // Sort by ID for stable rendering order (prevents card shuffling on refresh)
                const sorted = (envRes.data || []).sort((a: any, b: any) => (a.id || '').localeCompare(b.id || ''));
                setRemoteEnvs(sorted);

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
                     setContainers(data.containers || []);
                     setImages(data.images || []);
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

    const formatSize = (bytes: number) => {
        if (!bytes && bytes !== 0) return '0 B';
        const k = 1024;
        const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.floor(Math.log(bytes) / Math.log(k));
        return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
    };

    const [confirmPrune, setConfirmPrune] = useState(false);
    const [isPruning, setIsPruning] = useState(false);
    const [historyKey, setHistoryKey] = useState(0);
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
            setHistoryKey(k => k + 1);
        } catch {
            toast.error('Failed to system prune'); 
        } finally {
            setIsPruning(false);
            setConfirmPrune(false);
        }
    };


    return (
        <div className="space-y-8 pb-20">
            {/* Header */}
            <div className="flex items-center justify-between">
                <div>
                     <h1 className="text-3xl font-bold tracking-tight text-ink mb-1">
                        Dashboard
                    </h1>
                     <p className="text-ink-muted">
                        Managing {currentHost?.name || 'Host'}
                     </p>
                </div>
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

            {/* Hosts Section */}
            <div>
                <SectionHeader
                    title="Hosts"
                    subTitle="Connected agents with real-time resource monitoring"
                    actions={
                        <button
                            onClick={() => navigate('/hosts')}
                            className={clsx(inlineAction(), 'group text-xs font-medium')}
                        >
                            Manage
                            <span aria-hidden className={actionArrow}>→</span>
                        </button>
                    }
                />
                
                <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-6">
                    {/* Render All Environments (Agents) */}
                    {remoteEnvs.map((env: any) => (
                        <EnvironmentCard 
                            key={env.id}
                            env={env}
                            stats={env.stats}
                            systemInfo={null} // Agent list doesn't have full sys info usually, but stats has some
                            isActive={currentHost?.id === env.id}
                            onClick={() => {
                                // Switch host logic? 
                                // Ideally we should use setHost from context, but context is global.
                                // Navigate to hosts page or switch context?
                                // For now just navigate to hosts management which enables switching.
                                navigate('/hosts'); 
                            }}
                        />
                    ))}
                    
                    {/* Add Host Card */}
                    <GlassCard
                        className="p-5 cursor-pointer transition-all hover:scale-[1.02] border-dashed border-2 border-border dark:border-white/10 hover:border-ice/50 dark:hover:border-ice/30 flex items-center justify-center min-h-[200px]"
                        onClick={() => setShowAddHost(true)}
                    >
                        <div className="text-center">
                            <div className="w-12 h-12 rounded-full bg-elevated flex items-center justify-center mx-auto mb-3">
                                <span className="text-2xl text-ink-muted">+</span>
                            </div>
                            <p className="text-sm font-medium text-ink-muted">Add Host</p>
                            <p className="text-xs text-ink-muted mt-1">Connect a Docker, Podman, or containerd host</p>
                        </div>
                    </GlassCard>
                </div>
            </div>

            {/* History (all tiers) */}
            <HistoryPanel agentId={currentHost?.id} refreshKey={historyKey} />

            {/* Resources Grid */}
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-8">
                
                {/* Recent Containers */}
                <div>
                     <SectionHeader 
                        title="Containers" 
                        subTitle="Recent containers"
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
                                    <th className="px-6 py-3 text-right">State</th>
                                    <th className="px-6 py-3 text-right">Status</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border dark:divide-white/5">
                                {recentContainers.map(c => (
                                    <tr key={c.id} className="hover:bg-elevated dark:hover:bg-surface/5 transition-colors cursor-pointer" onClick={() => navigate(`/containers/${c.id}`)}>
                                        <td className="px-6 py-4 font-medium text-ink flex items-center space-x-3">
                                            <CubeIcon className="w-4 h-4 text-ink-muted" />
                                            <span className="truncate max-w-[120px]" title={c.name}>{c.name?.replace('/', '') || 'Unnamed'}</span>
                                        </td>
                                        <td className="px-6 py-4 font-mono text-xs text-ink-muted truncate max-w-[150px]" title={c.image}>
                                            {c.image?.split(':')[0] || '<none>'}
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
                                    <SkeletonRow columns={4} label="Loading containers" />
                                ) : recentContainers.length === 0 ? (
                                    <tr><td colSpan={4} className="text-center py-6 text-ink-muted">No containers found</td></tr>
                                ) : null}
                            </tbody>
                        </table>
                    </GlassCard>
                </div>

                {/* Largest Images */}
                 <div>
                     <SectionHeader 
                        title="Images" 
                        subTitle="Largest images"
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
                                    <tr key={img.id} className="hover:bg-elevated dark:hover:bg-surface/5 transition-colors cursor-pointer" onClick={() => navigate(`/images/${img.id}`)}>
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

            <AddHostModal
                isOpen={showAddHost}
                onClose={() => setShowAddHost(false)}
                onHostAdded={() => { setShowAddHost(false); }}
            />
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
        </div>
    );
};