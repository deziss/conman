import type { ComponentType, SVGProps } from 'react';
import { GlassCard } from './ui/GlassCard';
import { HealthDot } from './RingGauge';
import type { Host } from '../types/host';
import {
    CpuChipIcon,
    ServerIcon,
    CircleStackIcon,
    TrashIcon,
} from '@heroicons/react/24/outline';
import { hostCounts, hostGauges, hostRuntime, runtimeBadge } from '../lib/hostStats';

type IconComponent = ComponentType<SVGProps<SVGSVGElement>>;

/**
 * The host card with CPU / Memory / Disk gauges. Shared by the Hosts page (grid
 * view) and anywhere else a host needs to be shown at a glance, so the numbers
 * cannot drift apart between pages the way they did when the Dashboard kept its
 * own copy.
 *
 * Everything here reads `host.stats`, which the agent pushes with each report.
 * A host that has never reported has no `stats` at all, so each gauge falls back
 * to a dash rather than 0% - "we don't know" and "idle" are different claims.
 */

const colorMap: Record<string, string> = {
    indigo: 'var(--status-info)',
    purple: 'var(--brand-accent-strong)',
    emerald: 'var(--status-healthy)',
    cyan: 'var(--accent-secondary)',
    rose: 'var(--status-critical)',
    amber: 'var(--status-warning)',
};

const LinearProgress = ({ percent, color }: { percent: number; color: string }) => (
    <div className="w-full bg-elevated rounded-full h-2 overflow-hidden">
        <div
            className="h-2 rounded-full transition-all duration-1000 ease-out"
            style={{ width: `${Math.min(100, Math.max(0, percent))}%`, backgroundColor: colorMap[color] || 'var(--status-info)' }}
        />
    </div>
);

interface StatCardProps {
    title: string;
    /** null renders a dash: "unknown" is not the same claim as "0%". */
    percent: number | null;
    used: string;
    total: string;
    icon: IconComponent;
    color: string;
}

const StatCard = ({ title, percent, used, total, icon: Icon, color }: StatCardProps) => {
    const textColor = colorMap[color] || 'var(--status-info)';
    const unknown = percent === null || percent === undefined;

    return (
        <div className="p-2 bg-elevated dark:bg-black/20 rounded-lg border border-border dark:border-white/5">
            <div className="flex items-center justify-between gap-1.5 mb-1">
                <div className="flex items-center space-x-1.5 min-w-0">
                    <Icon className="w-3.5 h-3.5 shrink-0" style={{ color: textColor }} />
                    <span className="text-xs font-medium text-ink-muted truncate">{title}</span>
                </div>
                <span className="text-xs font-bold text-ink shrink-0">{unknown ? '—' : `${percent}%`}</span>
            </div>

            <LinearProgress percent={unknown ? 0 : percent} color={color} />

            {/* nowrap on both: "1017.6 MB" breaking after the number reads as
                two unrelated figures rather than one value. */}
            <div className="flex items-center justify-between gap-1 text-[10px] mt-1 font-mono whitespace-nowrap">
                <span style={{ color: textColor }}>{used}</span>
                <span className="text-ink-muted">{total}</span>
            </div>
        </div>
    );
};

export interface HostStatCardProps {
    host: Host;
    isActive?: boolean;
    onClick?: () => void;
    onDelete?: () => void;
}

export const HostStatCard = ({ host, isActive, onClick, onDelete }: HostStatCardProps) => {
    const totalCores = host.host_info?.cpus || 0;
    const { cpu, memory, disk } = hostGauges(host.stats, totalCores);
    const { running, total, images } = hostCounts(host);
    const runtime = hostRuntime(host);

    return (
        <GlassCard
            className={`p-5 cursor-pointer transition-all hover:scale-[1.02] ${isActive ? 'ring-2 ring-ice' : ''}`}
            onClick={onClick}
        >
            {/* Header. No leading icon and no status pill: the name is the
                identifier, and the health dot says what the pill spelled out. */}
            <div className="flex items-start justify-between mb-4">
                <div className="flex items-center gap-2 min-w-0">
                    <HealthDot status={host.status} />
                    <div className="min-w-0">
                        <h3 className="font-semibold text-ink truncate">{host.name}</h3>
                        <p className="text-xs text-ink-muted font-mono truncate">
                            {host.host_info?.hostname || host.id?.substring(0, 12) || 'localhost'}
                        </p>
                    </div>
                </div>
                <div className="flex items-center gap-2 shrink-0">
                    <span className={`px-2 py-1 rounded text-xs font-medium border ${runtimeBadge(runtime)}`}>
                        {runtime}
                    </span>
                    {onDelete && (
                        <button
                            onClick={(e) => { e.stopPropagation(); onDelete(); }}
                            className="text-ink-muted hover:text-critical/85 transition-colors p-1"
                            aria-label="Remove host"
                        >
                            <TrashIcon className="w-4 h-4" />
                        </button>
                    )}
                </div>
            </div>

            {/* CPU / Memory / Disk */}
            <div className="grid grid-cols-3 gap-3">
                <StatCard title="CPU" icon={CpuChipIcon} color="indigo" {...cpu} />
                <StatCard title="Memory" icon={CircleStackIcon} color="purple" {...memory} />
                <StatCard title="Disk" icon={ServerIcon} color="emerald" {...disk} />
            </div>

            {/* Quick Info */}
            <div className="mt-4 pt-4 border-t border-border dark:border-white/5 flex items-center justify-between text-xs">
                <div className="flex space-x-4">
                    <span className="text-ink-muted">
                        <span className="text-healthy font-bold">{running}</span> running
                    </span>
                    <span className="text-ink-muted">
                        <span className="text-ink font-bold">{total}</span> total
                    </span>
                </div>
                <span className="text-ink-muted">{images} images</span>
            </div>
        </GlassCard>
    );
};
