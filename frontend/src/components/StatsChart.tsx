import { AreaChart, Area, XAxis, YAxis, Tooltip, ResponsiveContainer, CartesianGrid } from 'recharts';
import { useId } from 'react';
import { token } from '../lib/theme';

interface DataPoint {
  time: string;
  value: number;
}

interface StatsChartProps {
  data: DataPoint[];
  /** Any CSS colour, including a `var(--token)` reference. */
  color?: string;
  unit?: string;
  label?: string;
}

export const StatsChart = ({ data, color, unit = '', label = '' }: StatsChartProps) => {
  const accent = color ?? token('--accent-secondary', '#7cc4d8');
  // Recharts needs a DOM id for the gradient; useId keeps it unique across the
  // several charts rendered on a details page.
  const gradientId = `stats-gradient-${useId().replace(/:/g, '')}`;
  const displayValue = data.length > 0
    ? `${data[data.length - 1].value.toFixed(2)}${unit ? ' ' + unit : ''}`
    : '-';
  const chartHeight = label ? 120 : 140;

  return (
    <div className="w-full min-w-0">
      {label && (
        <div className="flex justify-between items-center mb-2 px-1">
           <span className="text-xs font-mono text-ink-muted uppercase">{label}</span>
           <span className="text-sm font-bold text-ink font-mono">{displayValue}</span>
        </div>
      )}
      <div style={{ width: '100%', minWidth: 0, height: chartHeight }}>
        <ResponsiveContainer width="100%" height="100%" minWidth={0} minHeight={chartHeight}>
          <AreaChart data={data} margin={{ top: 4, right: 4, left: 4, bottom: 4 }}>
            <defs>
              <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="5%" stopColor={accent} stopOpacity={0.3} />
                <stop offset="95%" stopColor={accent} stopOpacity={0} />
              </linearGradient>
            </defs>
            <CartesianGrid strokeDasharray="3 3" vertical={false} stroke="var(--border-subtle)" />
            <XAxis dataKey="time" hide />
            <YAxis domain={[0, 'dataMax']} hide />
            <Tooltip
              // Recharts paints these inline, so they must be real values: read
              // them from the live theme instead of hardcoding dark-only hexes.
              contentStyle={{
                backgroundColor: token('--bg-elevated'),
                borderColor: token('--border-subtle'),
                borderRadius: 'var(--ui-radius, 6px)',
              }}
              itemStyle={{ color: token('--text-primary'), fontSize: '12px', fontFamily: 'monospace' }}
              // Recharts types the value as number | string | (number | string)[],
              // so narrow rather than asserting it is always a number.
              formatter={(val) => {
                const num = typeof val === 'number' ? val : Number(val);
                const text = Number.isFinite(num) ? num.toFixed(2) : String(val);
                return [`${text}${unit ? ' ' + unit : ''}`, label || 'Value'];
              }}
              labelStyle={{ display: 'none' }}
            />
            <Area
              type="monotone"
              dataKey="value"
              stroke={accent}
              strokeWidth={2}
              fillOpacity={1}
              fill={`url(#${gradientId})`}
              isAnimationActive={false}
            />
          </AreaChart>
        </ResponsiveContainer>
      </div>
    </div>
  );
};
