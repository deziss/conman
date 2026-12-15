import type { Host, SystemStats } from '../types/host';

/** Bytes → "1.5 GB". Zero, negatives and unknown return "0 B" rather than NaN. */
export const formatBytes = (bytes?: number) => {
    if (!bytes || bytes <= 0) return '0 B';
    const k = 1024;
    const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
    const i = Math.min(sizes.length - 1, Math.floor(Math.log(bytes) / Math.log(k)));
    return `${parseFloat((bytes / Math.pow(k, i)).toFixed(1))} ${sizes[i]}`;
};

const round = (v?: number) => (v === undefined || v === null || Number.isNaN(v) ? null : Math.round(v));

/**
 * Percentages the UI can print. A gauge is only as good as the report behind
 * it: without `stats` (a host that has never reported, or an agent older than
 * these fields) every value is null, which the renderers show as a dash instead
 * of a confident, wrong 0%.
 */
export interface Gauge {
    percent: number | null;
    used: string;
    total: string;
    /** "10.1/15.1 GB" - the pair the compact ring reads need, with the unit
     *  written once when both sides share it. */
    value: string;
}

/** "10.1 GB" + "15.1 GB" → "10.1/15.1 GB"; differing units are both kept. */
const pair = (used: string, total: string) => {
    if (used === '—' || total === '—') return '—';
    const u = used.lastIndexOf(' ');
    const t = total.lastIndexOf(' ');
    return u > 0 && t > 0 && used.slice(u) === total.slice(t)
        ? `${used.slice(0, u)}/${total}`
        : `${used}/${total}`;
};

export const hostGauges = (
    stats: SystemStats | undefined,
    totalCores: number,
): { cpu: Gauge; memory: Gauge; disk: Gauge } => {
    const cpuPercent = round(stats?.cpu_percent);
    const usedCores = cpuPercent === null || !totalCores ? null : Math.round((cpuPercent / 100) * totalCores * 10) / 10;
    const cpu: Gauge = {
        percent: cpuPercent,
        used: usedCores === null ? '—' : `${usedCores}`,
        total: totalCores ? `${totalCores} cores` : '—',
        value: usedCores === null || !totalCores ? '—' : `${usedCores}/${totalCores} cores`,
    };
    const memory: Gauge = {
        percent: round(stats?.memory_percent),
        used: stats?.memory_used ? formatBytes(stats.memory_used) : '—',
        total: stats?.memory_total ? formatBytes(stats.memory_total) : '—',
        value: '',
    };
    const disk: Gauge = {
        percent: round(stats?.disk_percent),
        used: stats?.disk_used ? formatBytes(stats.disk_used) : '—',
        total: stats?.disk_total ? formatBytes(stats.disk_total) : '—',
        value: '',
    };
    memory.value = pair(memory.used, memory.total);
    disk.value = pair(disk.used, disk.total);
    return { cpu, memory, disk };
};

/** Count fields the server sends alongside the arrays, with the arrays winning. */
export const hostCounts = (host: Host) => ({
    running: host.containers?.filter((c) => c?.state === 'running').length ?? host.running_containers ?? 0,
    total: host.containers?.length ?? host.total_containers ?? 0,
    images: host.images?.length ?? host.image_count ?? 0,
});

export const hostRuntime = (host: Host) => host.runtime_type || host.host_info?.runtime_type || 'docker';

/** Same palette everywhere, so a runtime reads the same in list, grid and detail. */
export const runtimeBadge = (runtime: string) => {
    switch (runtime) {
        case 'containerd': return 'bg-warning/10 text-warning border-warning/30';
        case 'podman': return 'bg-copper/10 text-copper border-copper/30';
        case 'kiri': return 'bg-runtime-kiri/10 text-runtime-kiri border-runtime-kiri/30';
        default: return 'bg-info/10 text-info border-info/30';
    }
};

/**
 * Colour a gauge by load, so an arc reads as a warning before you read the
 * number. Unknown stays neutral; 75%+ is amber, 90%+ red.
 */
export const loadColor = (percent: number | null | undefined, base = 'indigo') => {
    if (percent === null || percent === undefined) return 'indigo';
    if (percent >= 90) return 'rose';
    if (percent >= 75) return 'amber';
    return base;
};

/** "Just now" / "5m ago" / "3h ago" / "2d ago". Empty or epoch-zero is "Never". */
export const formatTimeAgo = (timestamp?: string) => {
    if (!timestamp) return 'Never';
    const date = new Date(timestamp);
    if (date.getFullYear() < 2000) return 'Never';
    const seconds = Math.floor((Date.now() - date.getTime()) / 1000);
    if (seconds < 60) return 'Just now';
    if (seconds < 3600) return `${Math.floor(seconds / 60)}m ago`;
    if (seconds < 86400) return `${Math.floor(seconds / 3600)}h ago`;
    return `${Math.floor(seconds / 86400)}d ago`;
};
