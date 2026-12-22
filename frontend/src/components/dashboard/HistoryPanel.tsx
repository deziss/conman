import { useEffect, useMemo, useState } from 'react';
import { useTimeRange, rangeSpanSeconds } from '../../hooks/useTimeRange';
import { TimeRangePicker } from '../ui/TimeRangePicker';
import {
  MultiSeriesChart,
  ChartPanel,
  type MultiSeriesChartProps,
  type SeriesDef,
} from '../charts/MultiSeriesChart';
import { SERIES_COLORS } from '../charts/chartTheme';
import { getHistory } from '../../services/reports';
import type { HistoryResponse } from '../../types/reports';

/** History refreshes on its own cadence; the dashboard's 5-second poll is too fast for it. */
const REFRESH_MS = 60_000;

interface HistoryPanelProps {
  agentId: string | undefined;
  /** Bump to force a refetch, e.g. after a prune changes the inventory. */
  refreshKey?: number;
  /**
   * Set false when the embedding page already titles this section. Without it,
   * a page like /analytics ends up with two headings and two descriptions for
   * the same content, and the second one wins the accessible name.
   */
  showTitle?: boolean;
}

const CONTAINER_SERIES: SeriesDef[] = [
  { key: 'running', label: 'Running', color: SERIES_COLORS.healthy },
  { key: 'stopped', label: 'Stopped', color: SERIES_COLORS.neutral },
  { key: 'paused', label: 'Paused', color: SERIES_COLORS.info },
  { key: 'restarting', label: 'Restarting', color: SERIES_COLORS.warning },
  { key: 'unhealthy', label: 'Unhealthy', color: SERIES_COLORS.critical },
];

const DOCKER_DISK_SERIES: SeriesDef[] = [
  { key: 'images', label: 'Images', color: SERIES_COLORS.info },
  { key: 'containers', label: 'Containers', color: SERIES_COLORS.ice },
  { key: 'volumes', label: 'Volumes', color: SERIES_COLORS.copper },
  { key: 'build_cache', label: 'Build cache', color: SERIES_COLORS.containerd },
];

/**
 * Twelve charts is a lot of vertical space, so the grid runs three to a row on
 * wide screens. Narrower cards need a shorter plot and a tighter legend/axes or
 * they stop reading as one row, hence the compact wrapper below.
 */
const HISTORY_GRID = 'grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3';
const HISTORY_CHART_HEIGHT = 124;

const HistoryChart = (props: Omit<MultiSeriesChartProps, 'compact' | 'height'>) => (
  <MultiSeriesChart {...props} compact height={HISTORY_CHART_HEIGHT} />
);

const isEmptyHistory = (h: HistoryResponse): boolean =>
  Object.values(h.series).every(rows => rows.length === 0);

/**
 * Dashboard history for every tier: container states, images, volumes,
 * networks, disk and host telemetry over the selected window. GPU charts only
 * appear when the host reports a GPU.
 */
export const HistoryPanel = ({ agentId, refreshKey = 0, showTitle = true }: HistoryPanelProps) => {
  const { range, query, setPreset, setCustom } = useTimeRange();
  const queryKey = JSON.stringify(query);
  const [data, setData] = useState<HistoryResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);

  useEffect(() => {
    const timer = setInterval(() => setTick(t => t + 1), REFRESH_MS);
    return () => clearInterval(timer);
  }, []);

  useEffect(() => {
    if (!agentId) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    getHistory(agentId, JSON.parse(queryKey) as Record<string, string>)
      .then(res => { if (!cancelled) setData(res); })
      .catch(() => { if (!cancelled) setError('Could not load history.'); })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [agentId, queryKey, refreshKey, tick]);

  const spanSeconds = rangeSpanSeconds(range);
  const hasGpu = useMemo(
    () => (data?.series.host ?? []).some(p => p.gpu_util != null || p.gpu_memory_used != null),
    [data],
  );

  return (
    <section aria-labelledby="history-heading" className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 id="history-heading" className={showTitle ? 'text-xl font-bold text-ink' : 'sr-only'}>History</h2>
          {showTitle && (
            <p className="text-sm text-ink-muted">
              Containers, images, volumes, disk and host load over time
              {data?.source ? ` (${data.source === 'raw' ? 'raw samples' : `${data.source} rollups`})` : ''}
            </p>
          )}
        </div>
        <div className="flex items-center gap-2">
          <TimeRangePicker
            value={range}
            onPresetChange={setPreset}
            onCustomApply={setCustom}
          />
        </div>
      </div>

      {!agentId && <p className="text-sm text-ink-muted">Select a host to see its history.</p>}

      {agentId && error && (
        <p role="alert" className="text-sm text-critical">{error}</p>
      )}

      {agentId && !error && data && isEmptyHistory(data) && (
        <div className="rounded-ui border border-dashed border-border-strong p-6 text-center">
          <p className="text-sm font-medium text-ink">History starts collecting after this upgrade.</p>
          <p className="mt-1 text-xs text-ink-muted">Charts fill in as samples arrive, usually within a few minutes.</p>
        </div>
      )}

      {agentId && !error && data && !isEmptyHistory(data) && (
        <div className={loading ? `${HISTORY_GRID} opacity-70 transition-opacity` : HISTORY_GRID}>
          <ChartPanel title="Containers" subtitle="Count by state" compact>
            <HistoryChart data={data.series.containers} series={CONTAINER_SERIES} unit="count" stacked rangeSeconds={spanSeconds} />
          </ChartPanel>

          <ChartPanel title="Images" subtitle="Total and unused" compact>
            <HistoryChart
              data={data.series.images}
              unit="count"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'count', label: 'Total', color: SERIES_COLORS.ice },
                { key: 'unused_count', label: 'Unused', color: SERIES_COLORS.warning },
              ]}
            />
          </ChartPanel>

          <ChartPanel title="Image size" subtitle="Total and unused bytes" compact>
            <HistoryChart
              data={data.series.images}
              unit="bytes"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'size', label: 'Total', color: SERIES_COLORS.copper },
                { key: 'unused_size', label: 'Unused', color: SERIES_COLORS.warning },
              ]}
            />
          </ChartPanel>

          <ChartPanel title="Volumes" subtitle="Count and unused" compact>
            <HistoryChart
              data={data.series.volumes}
              unit="count"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'count', label: 'Total', color: SERIES_COLORS.ice },
                { key: 'unused_count', label: 'Unused', color: SERIES_COLORS.warning },
              ]}
            />
          </ChartPanel>

          <ChartPanel title="Volume size" subtitle="Total bytes across volumes" compact>
            <HistoryChart
              data={data.series.volumes}
              unit="bytes"
              rangeSeconds={spanSeconds}
              series={[{ key: 'size', label: 'Total', color: SERIES_COLORS.copper }]}
            />
          </ChartPanel>

          <ChartPanel title="Networks" subtitle="Count" compact>
            <HistoryChart
              data={data.series.networks}
              unit="count"
              rangeSeconds={spanSeconds}
              series={[{ key: 'count', label: 'Networks', color: SERIES_COLORS.ice }]}
            />
          </ChartPanel>

          <ChartPanel title="Host disk" subtitle="Used percent of the host filesystem" compact>
            <HistoryChart
              data={data.series.disk}
              unit="percent"
              rangeSeconds={spanSeconds}
              series={[{ key: 'host_percent', label: 'Used', color: SERIES_COLORS.ice }]}
            />
          </ChartPanel>

          <ChartPanel title="Docker disk" subtitle="Bytes by category, stacked" compact>
            <HistoryChart data={data.series.disk} unit="bytes" stacked rangeSeconds={spanSeconds} series={DOCKER_DISK_SERIES} />
          </ChartPanel>

          <ChartPanel title="CPU and memory" subtitle="Host percent" compact>
            <HistoryChart
              data={data.series.host}
              unit="percent"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'cpu_percent', label: 'CPU', color: SERIES_COLORS.ice },
                { key: 'memory_percent', label: 'Memory', color: SERIES_COLORS.copper },
              ]}
            />
          </ChartPanel>

          <ChartPanel title="Network" subtitle="Combined container throughput" compact>
            <HistoryChart
              data={data.series.container_net ?? []}
              unit="rate"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'net_rx_rate', label: 'Received', color: SERIES_COLORS.ice },
                { key: 'net_tx_rate', label: 'Sent', color: SERIES_COLORS.healthy },
              ]}
            />
          </ChartPanel>

          <ChartPanel title="Disk I/O" subtitle="Host read and write throughput" compact>
            <HistoryChart
              data={data.series.host}
              unit="rate"
              rangeSeconds={spanSeconds}
              series={[
                { key: 'disk_read_rate', label: 'Read', color: SERIES_COLORS.info },
                { key: 'disk_write_rate', label: 'Write', color: SERIES_COLORS.warning },
              ]}
            />
          </ChartPanel>

          {hasGpu && (
            <ChartPanel title="GPU" subtitle="Utilisation and memory" compact>
              <HistoryChart
                data={data.series.host}
                unit="percent"
                rangeSeconds={spanSeconds}
                series={[{ key: 'gpu_util', label: 'Utilisation', color: SERIES_COLORS.healthy }]}
              />
              <div className="mt-3">
                <HistoryChart
                  data={data.series.host}
                  unit="bytes"
                  rangeSeconds={spanSeconds}
                  series={[{ key: 'gpu_memory_used', label: 'Memory used', color: SERIES_COLORS.copper }]}
                />
              </div>
            </ChartPanel>
          )}
        </div>
      )}
    </section>
  );
};
