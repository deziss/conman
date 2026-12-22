import { AreaChart, Area, XAxis, YAxis, Tooltip, ResponsiveContainer, CartesianGrid } from 'recharts';
import type { ReactNode } from 'react';
import { clsx } from 'clsx';
import { formatChartValue, timeStyleFor, type ChartUnit, type TimeStyle } from './chartTheme';

/**
 * Multi-series time chart for history and reports. Generalises StatsChart:
 * several series, optional stacking, a unit-aware formatter, and a time axis
 * whose labels adapt to the span of the data.
 *
 * Colours are passed as CSS values (`var(--token)`), so they follow the theme
 * without re-rendering. Use the series tokens in `SERIES_COLORS` (chartTheme.ts) so a chart
 * reads the same on every page.
 */

export interface SeriesDef {
  key: string;
  label: string;
  /** A CSS colour, normally `var(--token)`. */
  color: string;
}

export type ChartPoint = { t: number };

export interface MultiSeriesChartProps {
  data: ReadonlyArray<ChartPoint>;
  series: SeriesDef[];
  unit: ChartUnit;
  stacked?: boolean;
  height?: number;
  /** Window length in seconds, used for axis labels when the data is sparse. */
  rangeSeconds?: number;
  emptyText?: string;
  /** Tighter legend, axes and gutters, for cards packed three to a row. */
  compact?: boolean;
}




const TIME_OPTIONS: Record<TimeStyle, Intl.DateTimeFormatOptions> = {
  clock: { hour: '2-digit', minute: '2-digit' },
  'day-clock': { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' },
  day: { month: 'short', day: 'numeric' },
};

const FULL_TIME_OPTIONS: Intl.DateTimeFormatOptions = {
  month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit',
};

export const MultiSeriesChart = ({
  data,
  series,
  unit,
  stacked = false,
  height = 160,
  rangeSeconds,
  emptyText = 'No data in this window',
  compact = false,
}: MultiSeriesChartProps) => {
  if (data.length === 0) {
    return (
      <div className="flex items-center justify-center text-xs text-ink-muted" style={{ height }}>
        {emptyText}
      </div>
    );
  }

  const first = data[0].t;
  const last = data[data.length - 1].t;
  const span = rangeSeconds ?? Math.max(0, last - first);
  const style = timeStyleFor(span);
  const timeFmt = new Intl.DateTimeFormat(undefined, TIME_OPTIONS[style]);
  const fullFmt = new Intl.DateTimeFormat(undefined, FULL_TIME_OPTIONS);

  return (
    <div className="w-full min-w-0">
      <ul
        className={
          compact
            ? 'mb-1.5 flex flex-wrap gap-x-2.5 gap-y-1 px-0.5 text-[11px] text-ink-muted'
            : 'mb-2 flex flex-wrap gap-x-4 gap-y-1 px-1 text-xs text-ink-muted'
        }
        aria-label="Series"
      >
        {series.map(s => (
          <li key={s.key} className="flex items-center gap-1.5">
            <span aria-hidden className="inline-block h-2 w-2 rounded-full" style={{ backgroundColor: s.color }} />
            {s.label}
          </li>
        ))}
      </ul>
      <div style={{ width: '100%', minWidth: 0, height }}>
        <ResponsiveContainer width="100%" height="100%" minWidth={0} minHeight={height}>
          <AreaChart data={data} margin={compact ? { top: 2, right: 4, left: 0, bottom: 0 } : { top: 4, right: 8, left: 4, bottom: 4 }}>
            <CartesianGrid strokeDasharray="3 3" vertical={false} stroke="var(--border-subtle)" />
            <XAxis
              dataKey="t"
              type="number"
              domain={['dataMin', 'dataMax']}
              tickFormatter={(t: number) => timeFmt.format(new Date(t * 1000))}
              tick={{ fill: 'var(--text-secondary)', fontSize: compact ? 9 : 10 }}
              stroke="var(--border-subtle)"
              /* Narrow cards need to tolerate closer-spaced ticks, or a 3-up row
                 ends up with a single lonely label per chart. */
              minTickGap={compact ? 12 : 24}
            />
            <YAxis
              domain={[0, 'auto']}
              tickFormatter={(v: number) => formatChartValue(v, unit)}
              tick={{ fill: 'var(--text-secondary)', fontSize: compact ? 9 : 10 }}
              stroke="var(--border-subtle)"
              width={compact ? 46 : 64}
            />
            <Tooltip
              labelFormatter={(t) => fullFmt.format(new Date(Number(t) * 1000))}
              contentStyle={{
                backgroundColor: 'var(--bg-elevated)',
                borderColor: 'var(--border-subtle)',
                borderRadius: 'var(--ui-radius, 6px)',
              }}
              itemStyle={{ color: 'var(--text-primary)', fontSize: '12px', fontFamily: 'monospace' }}
              labelStyle={{ color: 'var(--text-secondary)', fontSize: '11px' }}
              formatter={(value, name) => {
                const num = typeof value === 'number' ? value : Number(value);
                const text = Number.isFinite(num) ? formatChartValue(num, unit) : String(value);
                return [text, name];
              }}
            />
            {series.map(s => (
              <Area
                key={s.key}
                type="monotone"
                dataKey={s.key}
                name={s.label}
                stroke={s.color}
                fill={s.color}
                fillOpacity={stacked ? 0.45 : 0.12}
                strokeWidth={2}
                stackId={stacked ? 'stack' : undefined}
                connectNulls
                isAnimationActive={false}
              />
            ))}
          </AreaChart>
        </ResponsiveContainer>
      </div>
    </div>
  );
};

/** Titled card around a chart, used by the dashboard history and reports. */
export const ChartPanel = ({
  title,
  subtitle,
  children,
  compact = false,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
  compact?: boolean;
}) => (
  <section className={clsx('rounded-ui border border-border bg-surface min-w-0', compact ? 'p-3' : 'p-4')}>
    <header className={compact ? 'mb-2' : 'mb-3'}>
      <h3 className="text-sm font-semibold text-ink">{title}</h3>
      {subtitle && <p className="text-xs text-ink-muted">{subtitle}</p>}
    </header>
    {children}
  </section>
);
