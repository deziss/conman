import { formatBytes, formatSizeOrUnknown, formatUnixTime } from '../../utils/reportFormat';
import type { RangeQuery } from '../../hooks/useTimeRange';
import { downloadReportCsv, csvFilename } from '../../utils/csv';
import { useState } from 'react';
import {
  CsvButton, NotAvailable, ReportStatus, ReportTable, StatTile, StatTileGrid, Td, Th, ActionBadge,
} from './shared';
import { useReportData } from '../../hooks/useReportData';
import { getImagesReport, REPORT_PATHS } from "../../services/reports";
import toast from 'react-hot-toast';

interface ReportProps {
  agentId: string;
  hostName?: string;
  rangeName: string;
  query: RangeQuery;
}

export const ImagesReport = ({ agentId, hostName, rangeName, query }: ReportProps) => {
  const key = `images|${agentId}|${JSON.stringify(query)}`;
  const { data, error, loading } = useReportData(() => getImagesReport(agentId, query), key);
  const [exporting, setExporting] = useState(false);

  const exportCsv = async () => {
    setExporting(true);
    try {
      await downloadReportCsv(agentId, REPORT_PATHS.images, query, csvFilename('images', hostName, rangeName));
    } catch {
      toast.error('CSV export failed');
    } finally {
      setExporting(false);
    }
  };

  if (!data) return <ReportStatus loading={loading} error={error} />;

  const { summary: s, build_cache: bc, supported } = data;
  const cacheTile = (value: number) => (supported.build_cache ? formatSizeOrUnknown(value) : <NotAvailable />);
  const diskTile = (value: number) => (supported.disk_usage ? formatSizeOrUnknown(value) : <NotAvailable />);

  return (
    <div className="space-y-5">
      <div className="flex justify-end"><CsvButton onClick={exportCsv} busy={exporting} /></div>

      <StatTileGrid>
        <StatTile label="Built" value={s.built_count.toLocaleString()} hint={`${formatBytes(s.built_size)} added`} />
        <StatTile label="Pulled" value={s.pulled_count.toLocaleString()} hint={s.loaded_count ? `${s.loaded_count} loaded` : undefined} />
        <StatTile label="Removed" value={s.removed_count.toLocaleString()} hint={`${formatBytes(s.removed_size)} freed`} />
        <StatTile label="Pruned" value={formatBytes(s.prune_reclaimed)} hint={`${s.prune_runs} prune run(s)`} />
        <StatTile label="Cache created" value={cacheTile(bc.created_bytes)} hint={supported.build_cache ? `${bc.created_records} record(s)` : undefined} />
        <StatTile label="Cache reused" value={cacheTile(bc.reused_bytes)} hint={supported.build_cache ? `${bc.reused_records} record(s) while building` : undefined} />
        <StatTile label="Cache removed" value={cacheTile(bc.removed_bytes)} hint={supported.build_cache ? `${bc.removed_records} record(s)` : undefined} />
        <StatTile label="Cache reclaimable" value={cacheTile(bc.reclaimable_size)} hint={supported.build_cache ? `of ${formatBytes(bc.total_size)} total` : undefined} />
        <StatTile label="On disk" value={diskTile(s.images_size)} hint={supported.disk_usage ? `${formatBytes(s.images_unique_size)} unique` : undefined} />
        <StatTile label="Images" value={s.images_count.toLocaleString()} />
        <StatTile label="Unused" value={s.unused_count.toLocaleString()} hint={formatSizeOrUnknown(s.unused_size)} />
        <StatTile label="Dangling" value={s.dangling_count.toLocaleString()} hint={formatSizeOrUnknown(s.dangling_size)} />
      </StatTileGrid>
      {!supported.build_cache && <p className="text-xs text-ink-muted">Build cache figures need a Docker, Podman or Kiri socket runtime.</p>}

      <section className="space-y-2">
        <h3 className="text-sm font-semibold text-ink">Unused images</h3>
        {data.unused.length === 0 ? (
          <p className="text-sm text-ink-muted">No unused images at the end of this window.</p>
        ) : (
          <ReportTable label="Unused images">
            <thead><tr><Th>Image</Th><Th>ID</Th><Th className="text-right">Size</Th><Th>Created</Th><Th>Type</Th></tr></thead>
            <tbody className="divide-y divide-border">
              {data.unused.map(img => (
                <tr key={img.id}>
                  <Td className="font-mono text-xs break-all">{img.ref || '<none>'}</Td>
                  <Td className="font-mono text-xs">{img.id.replace('sha256:', '').slice(0, 12)}</Td>
                  <Td className="text-right font-mono">{formatSizeOrUnknown(img.size)}</Td>
                  <Td>{formatUnixTime(img.created)}</Td>
                  <Td>{img.dangling ? 'dangling' : 'unused'}</Td>
                </tr>
              ))}
            </tbody>
          </ReportTable>
        )}
      </section>

      <section className="space-y-2">
        <h3 className="text-sm font-semibold text-ink">Image events</h3>
        {data.events.length === 0 ? (
          <p className="text-sm text-ink-muted">No image events in this window.</p>
        ) : (
          <ReportTable label="Image events">
            <thead><tr><Th>Time</Th><Th>Image</Th><Th>Action</Th><Th className="text-right">Size</Th><Th className="text-right">Reclaimed</Th></tr></thead>
            <tbody className="divide-y divide-border">
              {data.events.map((ev, i) => (
                <tr key={`${ev.time}-${ev.image_id}-${i}`}>
                  <Td className="whitespace-nowrap">{new Date(ev.time).toLocaleString()}</Td>
                  <Td className="font-mono text-xs break-all">{ev.ref || ev.image_id.replace('sha256:', '').slice(0, 12)}</Td>
                  <Td><ActionBadge action={ev.action} /></Td>
                  <Td className="text-right font-mono">{formatSizeOrUnknown(ev.size)}</Td>
                  <Td className="text-right font-mono">{ev.reclaimed ? formatBytes(ev.reclaimed) : '—'}</Td>
                </tr>
              ))}
            </tbody>
          </ReportTable>
        )}
      </section>
    </div>
  );
};
