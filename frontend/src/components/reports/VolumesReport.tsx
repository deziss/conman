import { useState } from 'react';
import { clsx } from 'clsx';
import toast from 'react-hot-toast';
import { getVolumesReport, REPORT_PATHS } from '../../services/reports';
import type { RangeQuery } from '../../hooks/useTimeRange';
import { downloadReportCsv, csvFilename } from '../../utils/csv';
import { formatBytes, formatSizeOrUnknown } from '../../utils/reportFormat';
import {
  CsvButton, NotAvailable, ReportStatus, ReportTable, StatTile, StatTileGrid, Td, Th,
} from './shared';
import { useReportData } from '../../hooks/useReportData';

interface ReportProps {
  agentId: string;
  hostName?: string;
  rangeName: string;
  query: RangeQuery;
}

const stateTone = (state: string) =>
  state === 'running' ? 'border-healthy/30 bg-healthy/10 text-healthy' : 'border-border text-ink-muted';

export const VolumesReport = ({ agentId, hostName, rangeName, query }: ReportProps) => {
  const key = `volumes|${agentId}|${JSON.stringify(query)}`;
  const { data, error, loading } = useReportData(() => getVolumesReport(agentId, query), key);
  const [exporting, setExporting] = useState(false);

  const exportCsv = async () => {
    setExporting(true);
    try {
      await downloadReportCsv(agentId, REPORT_PATHS.volumes, query, csvFilename('volumes', hostName, rangeName));
    } catch {
      toast.error('CSV export failed');
    } finally {
      setExporting(false);
    }
  };

  const copyPath = async (path: string) => {
    try {
      await navigator.clipboard.writeText(path);
      toast.success('Host path copied');
    } catch {
      toast.error('Could not copy the path');
    }
  };

  if (!data) return <ReportStatus loading={loading} error={error} />;

  const sizes = data.supported.sizes;

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-3">
        <StatTileGrid>
          <StatTile label="Volumes" value={data.summary.count} />
          <StatTile
            label="Total size"
            value={sizes ? formatSizeOrUnknown(data.summary.total_size) : <NotAvailable />}
          />
          <StatTile label="Unused" value={data.summary.unused_count} />
          <StatTile
            label="Unused size"
            value={sizes ? formatSizeOrUnknown(data.summary.unused_size) : <NotAvailable />}
          />
        </StatTileGrid>
        <CsvButton onClick={exportCsv} busy={exporting} />
      </div>

      {data.volumes.length === 0 ? (
        <p className="text-sm text-ink-muted">No volumes reported.</p>
      ) : (
        <ReportTable label="Volumes">
          <thead>
            <tr>
              <Th>Name</Th>
              <Th>Driver</Th>
              <Th>Host path</Th>
              <Th className="text-right">Size</Th>
              <Th className="text-right">Growth</Th>
              <Th>Used by</Th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {data.volumes.map(v => (
              <tr key={v.name}>
                <Td>
                  <span className="font-medium text-ink break-all">{v.name}</span>
                  {v.unused && (
                    <span className="ml-2 inline-flex rounded border border-warning/30 bg-warning/10 px-1.5 py-0.5 text-xs font-medium text-warning">
                      unused
                    </span>
                  )}
                </Td>
                <Td className="text-xs">{v.driver}</Td>
                <Td>
                  <div className="flex items-center gap-2 min-w-0">
                    <code className="font-mono text-xs break-all text-ink-muted">{v.mountpoint || '—'}</code>
                    {v.mountpoint && (
                      <button
                        type="button"
                        onClick={() => copyPath(v.mountpoint)}
                        className="shrink-0 rounded border border-border-strong px-1.5 py-0.5 text-xs text-ink-muted hover:text-ink hover:bg-elevated focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                      >
                        Copy
                      </button>
                    )}
                  </div>
                </Td>
                <Td className="text-right font-mono text-xs">
                  {sizes ? formatSizeOrUnknown(v.size) : <NotAvailable />}
                </Td>
                <Td className="text-right font-mono text-xs">
                  {!sizes || v.size < 0 ? '—' : (
                    <span className={clsx(v.growth > 0 ? 'text-warning' : 'text-ink-muted')}>
                      {v.growth > 0 ? '+' : v.growth < 0 ? '−' : ''}{formatBytes(Math.abs(v.growth))}
                    </span>
                  )}
                </Td>
                <Td>
                  {v.used_by.length === 0 ? (
                    <span className="text-xs text-ink-muted">none</span>
                  ) : (
                    <ul className="flex flex-wrap gap-1">
                      {v.used_by.map(u => (
                        <li key={u.id} className={clsx('inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-xs', stateTone(u.state))}>
                          {u.name}
                          <span className="opacity-75">({u.state})</span>
                        </li>
                      ))}
                    </ul>
                  )}
                </Td>
              </tr>
            ))}
          </tbody>
        </ReportTable>
      )}
    </div>
  );
};
