import api from './api';
import type { RangeQuery } from '../hooks/useTimeRange';
import type {
  ContainerSeriesResponse,
  ContainersReportResponse,
  HistoryResponse,
  ImagesReportResponse,
  VolumesReportResponse,
} from '../types/reports';

/**
 * Typed client for the history and reports API. Every call takes the range
 * query from `useTimeRange().query` so all views agree on one window.
 *
 * History is available on every tier. The three report endpoints are gated by
 * the `reports` feature; callers should not request them without it.
 */

const base = (agentId: string) => `/agents/${encodeURIComponent(agentId)}`;

export async function getHistory(agentId: string, range: RangeQuery): Promise<HistoryResponse> {
  const { data } = await api.get<HistoryResponse>(`${base(agentId)}/history`, { params: range });
  return data;
}

export async function getImagesReport(agentId: string, range: RangeQuery): Promise<ImagesReportResponse> {
  const { data } = await api.get<ImagesReportResponse>(`${base(agentId)}/reports/images`, { params: range });
  return data;
}

export async function getContainersReport(agentId: string, range: RangeQuery): Promise<ContainersReportResponse> {
  const { data } = await api.get<ContainersReportResponse>(`${base(agentId)}/reports/containers`, { params: range });
  return data;
}

export async function getContainerSeries(
  agentId: string,
  containerId: string,
  range: RangeQuery,
): Promise<ContainerSeriesResponse> {
  const { data } = await api.get<ContainerSeriesResponse>(
    `${base(agentId)}/reports/containers/${encodeURIComponent(containerId)}/series`,
    { params: range },
  );
  return data;
}

export async function getVolumesReport(agentId: string, range: RangeQuery): Promise<VolumesReportResponse> {
  const { data } = await api.get<VolumesReportResponse>(`${base(agentId)}/reports/volumes`, { params: range });
  return data;
}

/** Report paths for CSV export, relative to the agent. */
export const REPORT_PATHS = {
  images: 'reports/images',
  containers: 'reports/containers',
  volumes: 'reports/volumes',
} as const;
