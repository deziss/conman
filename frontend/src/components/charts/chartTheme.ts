import { formatBytes, formatCount, formatPercent, formatRate } from '../../utils/reportFormat';

export type ChartUnit = 'bytes' | 'percent' | 'rate' | 'count';

/**
 * Colour roles for series. Each is an existing token, so no new hex values
 * enter the palette (tokens.test.ts keeps the accent/status hues apart):
 *   healthy/warning/critical/info are status; ice is telemetry; copper is capacity;
 *   the runtime colours distinguish Docker-specific categories.
 */
export const SERIES_COLORS = {
  healthy: 'var(--status-healthy)',
  warning: 'var(--status-warning)',
  critical: 'var(--status-critical)',
  info: 'var(--status-info)',
  ice: 'var(--accent-secondary)',
  copper: 'var(--brand-accent)',
  neutral: 'var(--text-secondary)',
  containerd: 'var(--runtime-containerd)',
  docker: 'var(--runtime-docker)',
} as const;

export function formatChartValue(value: number, unit: ChartUnit): string {
  switch (unit) {
    case 'bytes': return formatBytes(value);
    case 'percent': return formatPercent(value);
    case 'rate': return formatRate(value);
    case 'count': return formatCount(value);
  }
}

export type TimeStyle = 'clock' | 'day-clock' | 'day';

/** Short window: clock only. Up to a week: day and clock. Longer: day only. */
export function timeStyleFor(spanSeconds: number): TimeStyle {
  if (spanSeconds <= 24 * 3600) return 'clock';
  if (spanSeconds <= 7 * 24 * 3600) return 'day-clock';
  return 'day';
}

