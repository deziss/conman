import { Fragment, useMemo, useState } from 'react';
import { clsx } from 'clsx';
import { ChevronDownIcon, ChevronRightIcon } from '@heroicons/react/20/solid';
import toast from 'react-hot-toast';
import { getContainersReport, getContainerSeries, REPORT_PATHS } from '../../services/reports';
import type { RangeQuery } from '../../hooks/useTimeRange';
import { downloadReportCsv, csvFilename } from '../../utils/csv';
import { MultiSeriesChart, ChartPanel } from '../charts/MultiSeriesChart';
import { SERIES_COLORS } from '../charts/chartTheme';
import { formatBytes, formatDuration, formatPercent, formatRate } from '../../utils/reportFormat';
import type { ContainerReport, StatSummary, ContainerWarning } from '../../types/reports';
import {
  CsvButton, ReportStatus, ReportTable, StatTile, StatTileGrid, Td, Th,
} from './shared';
import { useReportData } from '../../hooks/useReportData';

interface ReportProps {
  agentId: string;
  hostName?: string;
  rangeName: string;
  query: RangeQuery;
}

type SortKey = 'name' | 'state' | 'uptime_percent' | 'restarts' | 'warnings' | 'cpu' | 'memory';
type SortDir = 'asc' | 'desc';

const sortValue = (c: ContainerReport, key: SortKey): number | string => {
  switch (key) {
    case 'name': return c.name.toLowerCase();
    case 'state': return c.state;
    case 'uptime_percent': return c.uptime_percent ?? -1;
    case 'restarts': return c.restarts;
    case 'warnings': return c.warnings.length;
    case 'cpu': return c.cpu_percent?.avg ?? -1;
    case 'memory': return c.memory_bytes?.avg ?? -1;
  }
};

const warningTone = (level: ContainerWarning['level']) =>
  level === 'error'
    ? 'border-critical/30 bg-critical/10 text-critical'
    : 'border-warning/30 bg-warning/10 text-warning';

const stateTone = (state: string) =>
  state === 'running' ? 'text-healthy' : state === 'restarting' || state === 'paused' ? 'text-warning' : 'text-ink-muted';

/** Average shown in the cell; min and max on hover. */
const StatCell = ({ stat, format }: { stat: StatSummary | null; format: (v: number) => string }) => {
  if (!stat) return <span className="text-ink-muted">—</span>;
  return (
    <span className="font-mono text-xs" title={`min ${format(stat.min)} · max ${format(stat.max)}`}>
      {format(stat.avg)}
    </span>
  );
};

const pct = (v: number) => formatPercent(v);
const bytes = (v: number) => formatBytes(v);
const rate = (v: number) => formatRate(v);

export const ContainersReport = ({ agentId, hostName, rangeName, query }: ReportProps) => {
  const key = `containers|${agentId}|${JSON.stringify(query)}`;
  const { data, error, loading } = useReportData(() => getContainersReport(agentId, query), key);
  const [sortKey, setSortKey] = useState<SortKey>('warnings');
  const [sortDir, setSortDir] = useState<SortDir>('desc');
  const [expanded, setExpanded] = useState<string | null>(null);
  const [exporting, setExporting] = useState(false);

  const rows = useMemo(() => {
    if (!data) return [];
    const copy = [...data.containers];
    copy.sort((a, b) => {
      const av = sortValue(a, sortKey);
      const bv = sortValue(b, sortKey);
      const cmp = av < bv ? -1 : av > bv ? 1 : 0;
      return sortDir === 'asc' ? cmp : -cmp;
    });
    return copy;
  }, [data, sortKey, sortDir]);

  const toggleSort = (key: SortKey) => {
    if (key === sortKey) setSortDir(d => (d === 'asc' ? 'desc' : 'asc'));
    else { setSortKey(key); setSortDir(key === 'name' || key === 'state' ? 'asc' : 'desc'); }
  };

  const ariaSort = (key: SortKey) =>
    sortKey === key ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none';

  const sortButton = (key: SortKey, label: string) => (
    <button
      type="button"
      onClick={() => toggleSort(key)}
      className="inline-flex items-center gap-1 rounded px-0.5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ice"
    >
      {label}
      {sortKey === key && <span aria-hidden>{sortDir === 'asc' ? '▲' : '▼'}</span>}
    </button>
  );

  const exportCsv = async () => {
    setExporting(true);
    try {
      await downloadReportCsv(agentId, REPORT_PATHS.containers, query, csvFilename('containers', hostName, rangeName));
    } catch {
      toast.error('CSV export failed');
    } finally {
      setExporting(false);
    }
  };

  if (!data) return <ReportStatus loading={loading} error={error} />;

  const running = data.containers.filter(c => c.state === 'running').length;
  const withWarnings = data.containers.filter(c => c.warnings.length > 0).length;
  const showGpu = data.containers.some(c => c.gpu_percent !== null || c.gpu_memory_bytes !== null);

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-3">
        <StatTileGrid>
          <StatTile label="Containers" value={data.containers.length} />
          <StatTile label="Running now" value={running} />
          <StatTile label="With warnings" value={withWarnings} />
        </StatTileGrid>
        <CsvButton onClick={exportCsv} busy={exporting} />
      </div>

      {data.containers.length === 0 ? (
        <p className="text-sm text-ink-muted">No containers reported in this window.</p>
      ) : (
        <ReportTable label="Containers">
          <thead>
            <tr>
              <Th className="w-8"><span className="sr-only">Details</span></Th>
              <Th aria-sort={ariaSort('name')}>{sortButton('name', 'Name')}</Th>
              <Th aria-sort={ariaSort('state')}>{sortButton('state', 'State')}</Th>
              <Th>Uptime</Th>
              <Th aria-sort={ariaSort('uptime_percent')}>{sortButton('uptime_percent', 'Uptime %')}</Th>
              <Th aria-sort={ariaSort('restarts')}>{sortButton('restarts', 'Restarts')}</Th>
              <Th aria-sort={ariaSort('warnings')}>{sortButton('warnings', 'Warnings')}</Th>
              <Th aria-sort={ariaSort('cpu')}>{sortButton('cpu', 'CPU avg')}</Th>
              <Th aria-sort={ariaSort('memory')}>{sortButton('memory', 'Memory avg')}</Th>
              <Th>Disk r / w</Th>
              <Th>Net rx / tx</Th>
              {showGpu && <Th>GPU avg</Th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {rows.map(c => {
              const isOpen = expanded === c.id;
              return (
                <Fragment key={c.id}>
                  <tr>
                    <Td>
                      <button
                        type="button"
                        aria-expanded={isOpen}
                        aria-label={`${isOpen ? 'Hide' : 'Show'} history for ${c.name}`}
                        onClick={() => setExpanded(isOpen ? null : c.id)}
                        className="rounded p-0.5 text-ink-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                      >
                        {isOpen ? <ChevronDownIcon className="h-4 w-4" /> : <ChevronRightIcon className="h-4 w-4" />}
                      </button>
                    </Td>
                    <Td>
                      <div className="font-medium text-ink truncate max-w-[220px]" title={c.name}>{c.name}</div>
                      <div className="font-mono text-xs text-ink-muted truncate max-w-[220px]" title={c.image}>{c.image}</div>
                    </Td>
                    <Td>
                      <span className={clsx('text-xs font-semibold', stateTone(c.state))}>{c.state}</span>
                      {c.health && c.health !== 'none' && <div className="text-xs text-ink-muted">{c.health}</div>}
                    </Td>
                    <Td className="whitespace-nowrap font-mono text-xs">{c.state === 'running' ? formatDuration(c.uptime_seconds) : '—'}</Td>
                    <Td className="font-mono text-xs">{formatPercent(c.uptime_percent)}</Td>
                    <Td className="font-mono text-xs">{c.restarts}</Td>
                    <Td>
                      {c.warnings.length === 0 ? (
                        <span className="text-xs text-ink-muted">None</span>
                      ) : (
                        <div className="flex flex-wrap gap-1">
                          {c.warnings.map(w => (
                            <span
                              key={`${w.code}-${w.level}`}
                              title={w.message}
                              className={clsx('inline-flex rounded border px-1.5 py-0.5 text-xs font-medium', warningTone(w.level))}
                            >
                              {w.code.replace(/_/g, ' ')}
                            </span>
                          ))}
                        </div>
                      )}
                    </Td>
                    <Td><StatCell stat={c.cpu_percent} format={pct} /></Td>
                    <Td><StatCell stat={c.memory_bytes} format={bytes} /></Td>
                    <Td className="whitespace-nowrap">
                      <StatCell stat={c.disk_read_rate} format={rate} /> <span className="text-ink-muted">/</span>{' '}
                      <StatCell stat={c.disk_write_rate} format={rate} />
                    </Td>
                    <Td className="whitespace-nowrap">
                      <StatCell stat={c.net_rx_rate} format={rate} /> <span className="text-ink-muted">/</span>{' '}
                      <StatCell stat={c.net_tx_rate} format={rate} />
                    </Td>
                    {showGpu && <Td><StatCell stat={c.gpu_percent} format={pct} /></Td>}
                  </tr>
                  {isOpen && (
                    <tr>
                      <td colSpan={showGpu ? 12 : 11} className="bg-elevated/40 px-4 py-4">
                        <ContainerDrilldown agentId={agentId} containerId={c.id} query={query} showGpu={showGpu} />
                      </td>
                    </tr>
                  )}
                </Fragment>
              );
            })}
          </tbody>
        </ReportTable>
      )}
    </div>
  );
};

/** Per-container series, fetched only when the row is expanded. */
const ContainerDrilldown = ({
  agentId, containerId, query, showGpu,
}: { agentId: string; containerId: string; query: RangeQuery; showGpu: boolean }) => {
  const key = `series|${agentId}|${containerId}|${JSON.stringify(query)}`;
  const { data, error, loading } = useReportData(
    () => getContainerSeries(agentId, containerId, query),
    key,
  );

  if (!data) return <ReportStatus loading={loading} error={error} />;
  const span = data.points.length > 1 ? data.points[data.points.length - 1].t - data.points[0].t : 0;
  const hasGpu = showGpu && data.points.some(p => p.gpu_percent !== null);

  return (
    <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
      <ChartPanel title="CPU" subtitle="Percent of host, sampled">
        <MultiSeriesChart data={data.points} unit="percent" rangeSeconds={span} series={[{ key: 'cpu_percent', label: 'CPU', color: SERIES_COLORS.ice }]} />
      </ChartPanel>
      <ChartPanel title="Memory" subtitle="Bytes in use">
        <MultiSeriesChart data={data.points} unit="bytes" rangeSeconds={span} series={[{ key: 'memory_bytes', label: 'Memory', color: SERIES_COLORS.copper }]} />
      </ChartPanel>
      <ChartPanel title="Network" subtitle="Bytes per second">
        <MultiSeriesChart
          data={data.points}
          unit="rate"
          rangeSeconds={span}
          series={[
            { key: 'net_rx_rate', label: 'Received', color: SERIES_COLORS.ice },
            { key: 'net_tx_rate', label: 'Sent', color: SERIES_COLORS.healthy },
          ]}
        />
      </ChartPanel>
      <ChartPanel title="Disk" subtitle="Bytes per second">
        <MultiSeriesChart
          data={data.points}
          unit="rate"
          rangeSeconds={span}
          series={[
            { key: 'disk_read_rate', label: 'Read', color: SERIES_COLORS.info },
            { key: 'disk_write_rate', label: 'Write', color: SERIES_COLORS.warning },
          ]}
        />
      </ChartPanel>
      {hasGpu && (
        <ChartPanel title="GPU" subtitle="Utilisation percent">
          <MultiSeriesChart data={data.points} unit="percent" rangeSeconds={span} series={[{ key: 'gpu_percent', label: 'GPU', color: SERIES_COLORS.healthy }]} />
        </ChartPanel>
      )}
    </div>
  );
};
