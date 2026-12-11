import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, it, expect, vi } from 'vitest';
import '@testing-library/jest-dom/vitest';
import type { ContainerReport, ContainersReportResponse } from '../../types/reports';

const getContainersReport = vi.fn();
vi.mock('../../services/reports', () => ({
  REPORT_PATHS: { images: 'reports/images', containers: 'reports/containers', volumes: 'reports/volumes' },
  getContainersReport: (...args: unknown[]) => getContainersReport(...args),
  getContainerSeries: vi.fn(),
}));

const { ContainersReport } = await import('./ContainersReport');

const base: ContainerReport = {
  id: 'c1', name: 'web-1', image: 'nginx:1', state: 'running', health: 'healthy',
  started_at: 1700000000, uptime_seconds: 3600, uptime_percent: 99.5,
  restarts: 0, restart_count_total: 0, warnings: [],
  events: { oom: 0, crashes: 0, unhealthy: 0, restarts: 0, kills: 0 },
  cpu_percent: { avg: 1, min: 0.5, max: 2 }, memory_bytes: { avg: 1024, min: 512, max: 2048 },
  memory_percent: null, disk_read_rate: null, disk_write_rate: null,
  net_rx_rate: null, net_tx_rate: null, gpu_percent: null, gpu_memory_bytes: null,
  size_rw: 0, samples: 10,
};

// The backend sends null for uptime_percent, started_at and every stat object
// when the window has no samples (a container that appeared a moment ago).
const noSamples: ContainerReport = {
  ...base, id: 'c2', name: 'db-1', started_at: null, uptime_seconds: 0, uptime_percent: null,
  cpu_percent: null, memory_bytes: null, samples: 0,
};

const response = (containers: ContainerReport[]): ContainersReportResponse =>
  ({ from: '', to: '', step: 0, containers });

describe('ContainersReport with the backend null cases', () => {
  it('renders containers that have no samples, no start time and no stats', async () => {
    getContainersReport.mockResolvedValue(response([base, noSamples]));
    render(<ContainersReport agentId="host-1" rangeName="24h" query={{ range: '24h' }} />);
    await waitFor(() => expect(screen.getByText('db-1')).toBeInTheDocument());
    const row = screen.getByText('db-1').closest('tr') as HTMLElement;
    // uptime %, CPU, memory, disk and net cells all fall back to an em dash.
    expect(within(row).getAllByText('—').length).toBeGreaterThanOrEqual(5);
    expect(screen.getByText('web-1')).toBeInTheDocument();
  });

  it('sorts a null uptime percent below a real 0%', async () => {
    getContainersReport.mockResolvedValue(response([{ ...base, uptime_percent: 0 }, noSamples]));
    render(<ContainersReport agentId="host-1" rangeName="24h" query={{ range: '24h' }} />);
    await waitFor(() => expect(screen.getByText('web-1')).toBeInTheDocument());
    await userEvent.click(screen.getByRole('button', { name: 'Uptime %' }));
    const names = () => screen.getAllByRole('row').slice(1).map(r => r.querySelector('.font-medium')?.textContent);
    expect(names()).toEqual(['web-1', 'db-1']);
    await userEvent.click(screen.getByRole('button', { name: /Uptime %/ }));
    expect(names()).toEqual(['db-1', 'web-1']);
  });
});
