import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import type { NetPoint } from '../hooks/useNetThroughput';
import { formatRate } from '../hooks/useNetThroughput';
import { toRows, type ChartRow } from '../utils/netMembership';

/** Shared throughput chart components used by the Containers page section and
 *  the Networks detail panel. Non-component helpers live in
 *  utils/netMembership so this file stays component-only (react-refresh). */

const timeLabel = (ms: number) =>
  new Date(ms).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

interface TooltipEntry {
  dataKey?: string | number;
  value?: number;
}

const NetTooltip = ({ active, payload, label }: { active?: boolean; payload?: TooltipEntry[]; label?: number }) => {
  if (!active || !payload?.length) return null;
  const pick = (key: string) => payload.find((p) => p.dataKey === key)?.value || 0;
  return (
    <div className="rounded-lg border border-border bg-surface px-2.5 py-1.5 text-[11px] font-mono shadow-xl">
      <div className="text-ink-muted mb-0.5">{new Date(label || 0).toLocaleTimeString()}</div>
      <div className="text-healthy">↓ {formatRate(pick('rx'))}</div>
      <div className="text-copper">↑ {formatRate(pick('tx'))}</div>
    </div>
  );
};

export const ThroughputChart = ({ data, height = 220 }: { data: ChartRow[]; height?: number }) => {
  if (data.length < 2) {
    return (
      <div className="flex items-center justify-center text-xs text-ink-muted italic" style={{ height }}>
        Collecting samples… throughput appears once the agent has reported twice.
      </div>
    );
  }
  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart data={data} margin={{ top: 8, right: 8, left: 0, bottom: 0 }}>
        <defs>
          <linearGradient id="netRxFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--status-healthy)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="var(--status-healthy)" stopOpacity={0.02} />
          </linearGradient>
          <linearGradient id="netTxFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="var(--brand-accent)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="var(--brand-accent)" stopOpacity={0.02} />
          </linearGradient>
        </defs>
        <CartesianGrid stroke="var(--border-subtle)" strokeDasharray="3 3" vertical={false} />
        <XAxis dataKey="t" tickFormatter={timeLabel} tick={{ fontSize: 10, fill: 'var(--text-secondary)' }} minTickGap={40} />
        <YAxis
          width={62}
          tickFormatter={(v: number) => formatRate(v)}
          tick={{ fontSize: 10, fill: 'var(--text-secondary)' }}
        />
        <Tooltip content={<NetTooltip />} />
        <Area type="monotone" dataKey="rx" stroke="var(--status-healthy)" fill="url(#netRxFill)" strokeWidth={1.5} isAnimationActive={false} />
        <Area type="monotone" dataKey="tx" stroke="var(--brand-accent)" fill="url(#netTxFill)" strokeWidth={1.5} isAnimationActive={false} />
      </AreaChart>
    </ResponsiveContainer>
  );
};

// Small inline sparkline for a container row (combined rx+tx).
export const RowSpark = ({ points }: { points: NetPoint[] }) => {
  const data = toRows(points).slice(-30);
  if (data.length < 2) return <div className="w-[90px] h-[24px]" />;
  return (
    <AreaChart width={90} height={24} data={data} margin={{ top: 2, right: 0, left: 0, bottom: 0 }}>
      <Area type="monotone" dataKey="rx" stroke="var(--status-healthy)" fill="var(--status-healthy)" fillOpacity={0.12} strokeWidth={1.2} isAnimationActive={false} />
      <Area type="monotone" dataKey="tx" stroke="var(--brand-accent)" fill="var(--brand-accent)" fillOpacity={0.1} strokeWidth={1.2} isAnimationActive={false} />
    </AreaChart>
  );
};
