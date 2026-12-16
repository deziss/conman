import type { ReactNode } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';
import type { HistoryResponse } from '../../types/reports';

vi.mock('recharts', async () => {
  const original = await vi.importActual('recharts');
  return {
    ...original,
    ResponsiveContainer: ({ children }: { children: ReactNode }) => <div data-testid="responsive-container">{children}</div>,
  };
});

const getHistory = vi.fn();
vi.mock('../../services/reports', () => ({
  getHistory: (...args: unknown[]) => getHistory(...args),
}));

const { HistoryPanel } = await import('./HistoryPanel');

const point = { t: 1700000000 };
const populated: HistoryResponse = {
  from: '', to: '', step: 300, source: 'raw',
  series: {
    containers: [{ ...point, total: 3, running: 2, stopped: 1, paused: 0, restarting: 0, unhealthy: 0 }],
    images: [{ ...point, count: 4, size: 100, unused_count: 1, unused_size: 10, dangling_count: 0, dangling_size: 0 }],
    volumes: [{ ...point, count: 2, size: 50, unused_count: 0 }],
    networks: [{ ...point, count: 3 }],
    disk: [{ ...point, host_used: 1, host_total: 2, host_percent: 50, images: 1, containers: 1, volumes: 1, build_cache: 0 }],
    host: [{ ...point, cpu_percent: 10, memory_percent: 40, memory_used: 1, net_rx_rate: 1, net_tx_rate: 1, disk_read_rate: 0, disk_write_rate: 0, gpu_util: null, gpu_memory_used: null }],
    container_net: [{ ...point, net_rx_rate: 2, net_tx_rate: 3 }],
  },
};

const empty: HistoryResponse = {
  from: '', to: '', step: 300, source: 'raw',
  series: { containers: [], images: [], volumes: [], networks: [], disk: [], host: [], container_net: [] },
};

const renderPanel = (agentId?: string) =>
  render(
    <MemoryRouter>
      <HistoryPanel agentId={agentId} />
    </MemoryRouter>,
  );

describe('HistoryPanel', () => {
  beforeEach(() => {
    getHistory.mockReset();
  });

  it('renders the chart panels from history data and hides GPU when there is none', async () => {
    getHistory.mockResolvedValue(populated);
    renderPanel('host-1');
    await waitFor(() => expect(screen.getByText('Docker disk')).toBeInTheDocument());
    expect(screen.getByRole('heading', { name: 'Containers' })).toBeInTheDocument();
    expect(screen.getByText('Image size')).toBeInTheDocument();
    expect(screen.getByText('CPU and memory')).toBeInTheDocument();
    expect(screen.queryByText('GPU')).not.toBeInTheDocument();
    expect(getHistory).toHaveBeenCalledWith('host-1', { range: '24h' });
  });

  it('shows the collecting message when there is no history yet', async () => {
    getHistory.mockResolvedValue(empty);
    renderPanel('host-1');
    await waitFor(() =>
      expect(screen.getByText('History starts collecting after this upgrade.')).toBeInTheDocument());
  });

  it('shows the GPU panel when the host reports GPU data', async () => {
    getHistory.mockResolvedValue({
      ...populated,
      series: {
        ...populated.series,
        host: [{ ...populated.series.host[0], gpu_util: 35, gpu_memory_used: 1024 }],
      },
    });
    renderPanel('host-1');
    await waitFor(() => expect(screen.getByText('GPU')).toBeInTheDocument());
  });

  it('renders buckets where host and disk values are null', async () => {
    getHistory.mockResolvedValue({
      ...populated,
      series: {
        ...populated.series,
        disk: [{ ...populated.series.disk[0], host_used: null, host_total: null, host_percent: null }],
        host: [{
          t: 1700000000, cpu_percent: null, memory_percent: null, memory_used: null,
          net_rx_rate: null, net_tx_rate: null, disk_read_rate: null, disk_write_rate: null,
          gpu_util: null, gpu_memory_used: null,
        }],
      },
    });
    renderPanel('host-1');
    await waitFor(() => expect(screen.getByText('Host disk')).toBeInTheDocument());
    expect(screen.getByText('CPU and memory')).toBeInTheDocument();
    expect(screen.queryByText('GPU')).not.toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('does not request history without a host', () => {
    renderPanel();
    expect(getHistory).not.toHaveBeenCalled();
    expect(screen.getByText('Select a host to see its history.')).toBeInTheDocument();
  });
});
