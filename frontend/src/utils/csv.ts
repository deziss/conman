import api from '../services/api';
import type { RangeQuery } from '../hooks/useTimeRange';

/** Save a Blob as a file through a temporary object URL. */
export function downloadBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

/** Lower-case, filename-safe fragment: host names may contain anything. */
export function safeFilenamePart(value: string): string {
  return value.trim().toLowerCase().replace(/[^a-z0-9._-]+/g, '-').replace(/^-+|-+$/g, '') || 'host';
}

/** `conman-<report>-<host>-<range>.csv`, e.g. `conman-containers-prod-1-24h.csv`. */
export function csvFilename(report: string, hostName: string | undefined, rangeName: string): string {
  return `conman-${safeFilenamePart(report)}-${safeFilenamePart(hostName ?? 'host')}-${safeFilenamePart(rangeName)}.csv`;
}

/**
 * Fetch a report as CSV from the backend (`format=csv`) and save it. The
 * backend builds the file, so the export matches the on-screen report exactly.
 */
export async function downloadReportCsv(
  agentId: string,
  reportPath: string,
  range: RangeQuery,
  filename: string,
): Promise<void> {
  const { data } = await api.get(`/agents/${encodeURIComponent(agentId)}/${reportPath}`, {
    params: { ...range, format: 'csv' },
    responseType: 'blob',
  });
  const blob = data instanceof Blob ? data : new Blob([data], { type: 'text/csv' });
  downloadBlob(blob, filename);
}
