import type { ReactNode } from 'react';
import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';
import type { HistoryResponse } from '../../types/reports';

// Same reason HistoryPanel.test.tsx does it: recharts' ResponsiveContainer needs
// a real ResizeObserver, which jsdom does not provide.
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

const { TrendStrip } = await import('./TrendStrip');

const t0 = 1_700_000_000_000;
const populated: HistoryResponse = {
  from: new Date(t0).toISOString(),
  to: new Date(t0 + 86_400_000).toISOString(),
  step: 300,
  source: '5m',
  series: {
    containers: [{ t: t0, total: 4, running: 3, stopped: 1, paused: 0, restarting: 0, unhealthy: 0 }],
    images: [{ t: t0, count: 4, size: 1000, unused_count: 1, unused_size: 500, dangling_count: 0, dangling_size: 0 }],
    volumes: [{ t: t0, count: 2, size: 4096, unused_count: 0 }],
    networks: [{ t: t0, count: 2 }],
    disk: [{ t: t0, host_used: 10, host_total: 100, host_percent: 10, images: 5, containers: 1, volumes: 2, build_cache: 7 }],
    host: [{ t: t0, cpu_percent: 12, memory_percent: 40, memory_used: 8, net_rx_rate: 0, net_tx_rate: 0, disk_read_rate: 0, disk_write_rate: 0, gpu_util: null, gpu_memory_used: null }],
    container_net: [],
  },
};
const empty: HistoryResponse = {
  from: new Date(t0).toISOString(), to: new Date(t0).toISOString(), step: 300, source: '5m',
  series: { containers: [], images: [], volumes: [], networks: [], disk: [], host: [], container_net: [] },
};

describe('TrendStrip', () => {
  beforeEach(() => getHistory.mockReset());

  it('fixes the window to 24h and renders the build-cache trend first', async () => {
    getHistory.mockResolvedValue(populated);
    render(<TrendStrip agentId="host-1" />);
    await waitFor(() => expect(getHistory).toHaveBeenCalledWith('host-1', { range: '24h' }));

    const titles = screen.getAllByRole('heading', { level: 3 }).map(h => h.textContent);
    expect(titles[0]).toBe('Build cache');
    expect(titles).toEqual(
      expect.arrayContaining(['Build cache', 'Containers', 'CPU and memory', 'Disk by category', 'Images', 'Volumes']),
    );
  });

  it('renders nothing before the host has any history', async () => {
    getHistory.mockResolvedValue(empty);
    const { container } = render(<TrendStrip agentId="host-1" />);
    await waitFor(() => expect(getHistory).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  it('does not request history without a host', () => {
    render(<TrendStrip agentId={undefined} />);
    expect(getHistory).not.toHaveBeenCalled();
  });

  it('refetches when refreshKey changes, e.g. after clearing the cache', async () => {
    getHistory.mockResolvedValue(populated);
    const { rerender } = render(<TrendStrip agentId="host-1" refreshKey={0} />);
    await waitFor(() => expect(getHistory).toHaveBeenCalledTimes(1));
    rerender(<TrendStrip agentId="host-1" refreshKey={1} />);
    await waitFor(() => expect(getHistory).toHaveBeenCalledTimes(2));
  });
});
