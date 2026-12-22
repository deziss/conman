import { useEffect, useMemo, useState } from 'react';
import { MultiSeriesChart, type SeriesDef } from '../charts/MultiSeriesChart';
import { SERIES_COLORS } from '../charts/chartTheme';
import { getHistory } from '../../services/reports';
import type { HistoryResponse } from '../../types/reports';

/**
 * Dashboard trends: the handful of series that explain the live KPI numbers.
 *
 * Deliberately not the analytics page. There is no time-range control and only
 * six plots, all pinned to the last 24 hours, because the dashboard's job is to
 * answer "is this normal?" in one glance; /analytics is where you go to pick a
 * window and see all twelve series.
 */
const REFRESH_MS = 60_000;
const RANGE = '24h';
const CHART_HEIGHT = 116;
const GRID = 'grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3';

const CONTAINER_SERIES: SeriesDef[] = [
  { key: 'running', label: 'Running', color: SERIES_COLORS.healthy },
  { key: 'stopped', label: 'Stopped', color: SERIES_COLORS.neutral },
  { key: 'unhealthy', label: 'Unhealthy', color: SERIES_COLORS.critical },
];

/** Stacked bytes by category, matching the analytics "Docker disk" chart. */
const DISK_SERIES: SeriesDef[] = [
  { key: 'images', label: 'Images', color: SERIES_COLORS.info },
  { key: 'containers', label: 'Containers', color: SERIES_COLORS.ice },
  { key: 'volumes', label: 'Volumes', color: SERIES_COLORS.copper },
  { key: 'build_cache', label: 'Build cache', color: SERIES_COLORS.containerd },
];

const BUILD_CACHE_SERIES: SeriesDef[] = [
  { key: 'build_cache', label: 'Build cache', color: SERIES_COLORS.containerd },
];

interface TrendStripProps {
  agentId: string | undefined;
  /** Bump to refetch, e.g. after a prune changed the byte-level series. */
  refreshKey?: number;
}

const TrendChart = ({
  title,
  subtitle,
  data,
  series,
  unit,
  stacked,
}: {
  title: string;
  subtitle: string;
  data: ReadonlyArray<{ t: number }>;
  series: SeriesDef[];
  unit: 'count' | 'bytes' | 'percent';
  stacked?: boolean;
}) => (
  <section className="min-w-0 rounded-ui border border-border bg-surface p-3">
    <header className="mb-2">
      <h3 className="text-sm font-semibold text-ink">{title}</h3>
      <p className="text-xs text-ink-muted">{subtitle}</p>
    </header>
    <MultiSeriesChart data={data} series={series} unit={unit} stacked={stacked} height={CHART_HEIGHT} compact rangeSeconds={24 * 3600} />
  </section>
);

export const TrendStrip = ({ agentId, refreshKey = 0 }: TrendStripProps) => {
  const [data, setData] = useState<HistoryResponse | null>(null);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    const timer = setInterval(() => setTick(t => t + 1), REFRESH_MS);
    return () => clearInterval(timer);
  }, []);

  useEffect(() => {
    if (!agentId) return;
    let cancelled = false;
    getHistory(agentId, { range: RANGE })
      .then(res => { if (!cancelled) setData(res); })
      .catch(() => { if (!cancelled) setData(null); });
    return () => { cancelled = true; };
  }, [agentId, refreshKey, tick]);

  // A response from an older server (or a stubbed one in tests) may carry no
  // `series` at all, so every access goes through `series`.
  const series = data?.series;
  const disk = useMemo(() => series?.disk ?? [], [series]);
  const buildCachePeak = useMemo(() => disk.reduce((m, p) => Math.max(m, p.build_cache || 0), 0), [disk]);

  if (!agentId || !series || isEmpty(series)) return null;

  return (
    <div className="space-y-3">
      <div className={GRID}>
        {/* First, not last: the builder's cache is the largest thing an operator
            can reclaim, and the KPI only shows its size, never its trend. A
            sawtooth here means builds are churning cache faster than the runtime
            evicts it. */}
        <TrendChart
          title="Build cache"
          subtitle={buildCachePeak > 0 ? 'Bytes held by BuildKit, last 24h' : 'Bytes held by the builder, last 24h'}
          data={disk}
          series={BUILD_CACHE_SERIES}
          unit="bytes"
        />
        <TrendChart
          title="Containers"
          subtitle="Count by state"
          data={series.containers}
          series={CONTAINER_SERIES}
          unit="count"
          stacked
        />
        <TrendChart
          title="CPU and memory"
          subtitle="Host percent"
          data={series.host}
          unit="percent"
          series={[
            { key: 'cpu_percent', label: 'CPU', color: SERIES_COLORS.ice },
            { key: 'memory_percent', label: 'Memory', color: SERIES_COLORS.copper },
          ]}
        />
        <TrendChart
          title="Disk by category"
          subtitle="Images, containers, volumes, build cache"
          data={disk}
          series={DISK_SERIES}
          unit="bytes"
          stacked
        />
        <TrendChart
          title="Images"
          subtitle="Total and unused bytes"
          data={series.images}
          unit="bytes"
          series={[
            { key: 'size', label: 'Total', color: SERIES_COLORS.copper },
            { key: 'unused_size', label: 'Unused', color: SERIES_COLORS.warning },
          ]}
        />
        <TrendChart
          title="Volumes"
          subtitle="Total bytes across volumes"
          data={series.volumes}
          unit="bytes"
          series={[{ key: 'size', label: 'Total', color: SERIES_COLORS.copper }]}
        />
      </div>
    </div>
  );
};

const isEmpty = (series: HistoryResponse['series']): boolean =>
  Object.values(series).every(rows => rows.length === 0);

export default TrendStrip;
