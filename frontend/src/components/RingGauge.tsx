import { loadColor, type Gauge } from '../lib/hostStats';

/**
 * Circular usage gauge: an arc for the percentage, and the labelled
 * used/total value under it. Used in the middle of the Hosts list row, where
 * three horizontal bars would not fit, and on the host detail page.
 *
 * `percent === null` means "the agent has not told us", which is drawn as a
 * full-width neutral track with a dash rather than an empty arc - an unknown
 * host is not an idle host.
 */

const colorMap: Record<string, string> = {
    indigo: 'var(--status-info)',
    purple: 'var(--brand-accent-strong)',
    emerald: 'var(--status-healthy)',
    cyan: 'var(--accent-secondary)',
    rose: 'var(--status-critical)',
    amber: 'var(--status-warning)',
};

/** Fixed 36x36 viewBox; the component is sized by the parent class. */
const SIZE = 36;
const STROKE = 3.5;
const RADIUS = (SIZE - STROKE) / 2;
const CIRCUMFERENCE = 2 * Math.PI * RADIUS;
/** A dash starts at 3 o'clock; -90deg starts the fill at the top instead. */
const ROTATE = `rotate(-90 ${SIZE / 2} ${SIZE / 2})`;

interface RingGaugeProps {
    label: string;
    gauge: Gauge;
    /** Tailwind token name from `colorMap`; the arc turns amber/red under load. */
    color?: string;
    className?: string;
}

export const RingGauge = ({ label, gauge, color = 'indigo', className = '' }: RingGaugeProps) => {
    const raw = gauge.percent;
    const unknown = raw === null || raw === undefined;
    const pct = raw === null || raw === undefined ? 0 : Math.min(100, Math.max(0, raw));
    const stroke = colorMap[loadColor(unknown ? null : pct, color)] || colorMap.indigo;

    return (
        <div className={`flex items-center gap-2.5 ${className}`} title={`${label}: ${gauge.value}`}>
            <div className="relative h-9 w-9 shrink-0">
                <svg viewBox={`0 0 ${SIZE} ${SIZE}`} className="h-9 w-9" aria-hidden="true">
                    <circle
                        cx={SIZE / 2}
                        cy={SIZE / 2}
                        r={RADIUS}
                        fill="none"
                        stroke="var(--border-subtle)"
                        strokeWidth={STROKE}
                    />
                    {!unknown && (
                        <circle
                            cx={SIZE / 2}
                            cy={SIZE / 2}
                            r={RADIUS}
                            fill="none"
                            stroke={stroke}
                            strokeWidth={STROKE}
                            strokeLinecap="round"
                            strokeDasharray={`${(CIRCUMFERENCE * pct) / 100} ${CIRCUMFERENCE}`}
                            transform={ROTATE}
                            className="transition-all duration-700 ease-out"
                        />
                    )}
                </svg>
                <span className="absolute inset-0 flex items-center justify-center text-[10px] font-bold leading-none text-ink">
                    {unknown ? '—' : `${pct}`}
                </span>
            </div>
            <div className="min-w-0 leading-tight">
                <p className="text-[10px] uppercase tracking-wide text-ink-muted">{label}</p>
                <p className="text-[11px] font-mono whitespace-nowrap" style={{ color: stroke }}>
                    {gauge.value}
                </p>
            </div>
        </div>
    );
};

/** The three rings together, in a row that can wrap on narrow rows. */
export const HostRings = ({
    gauges,
    className = '',
}: {
    gauges: { cpu: Gauge; memory: Gauge; disk: Gauge };
    className?: string;
}) => (
    <div className={`flex items-center gap-5 ${className}`}>
        <RingGauge label="CPU" gauge={gauges.cpu} color="indigo" />
        <RingGauge label="Memory" gauge={gauges.memory} color="purple" />
        <RingGauge label="Disk" gauge={gauges.disk} color="emerald" />
    </div>
);

/**
 * Health as a dot instead of a pill. Three states because "degraded" is a real
 * answer here (agent reachable, pushes failing) and folding it into "offline"
 * would hide it.
 */
export const HealthDot = ({ status, className = '' }: { status?: string; className?: string }) => {
    const healthy = status === 'healthy';
    const degraded = status === 'degraded';
    const color = healthy ? 'bg-healthy' : degraded ? 'bg-warning' : 'bg-critical';
    const title = status || 'unknown';
    return (
        <span
            className={`relative inline-flex h-2.5 w-2.5 shrink-0 ${className}`}
            title={title}
            role="img"
            aria-label={`Health: ${title}`}
        >
            {healthy && (
                <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-healthy opacity-40" />
            )}
            <span className={`relative inline-flex h-2.5 w-2.5 rounded-full ${color}`} />
        </span>
    );
};
