import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';

const get = vi.fn();
vi.mock('../services/api', () => ({
  default: { get: (...a: unknown[]) => get(...a), post: vi.fn() },
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/SettingsContext', () => ({
  useSettings: () => ({ refreshInterval: 600000 }),
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: { id: 'host-1', name: 'prod-1', host_info: { cpus: 2 } } }),
}));

vi.mock('../contexts/CacheContext', () => ({
  useCache: () => ({ invalidateHost: vi.fn() }),
}));

vi.mock('../components/AddHostModal', () => ({ AddHostModal: () => null }));
// Rendering a marker proves the dashboard stopped embedding the charts.
vi.mock('../components/dashboard/HistoryPanel', () => ({ HistoryPanel: () => <div>charts-marker</div> }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));

const { Dashboard } = await import('./Dashboard');

const hostFetch = (extra: Record<string, unknown> = {}) =>
  get.mockImplementation((url: string) =>
    Promise.resolve({
      data:
        url === '/agents'
          ? []
          : {
              name: 'prod-1',
              host_info: { cpus: 2 },
              containers: [],
              images: [],
              stats: { cpu_percent: 12.5, memory_used: 2048, memory_total: 8192 },
              ...extra,
            },
    }),
  );

describe('Dashboard live status', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    hostFetch();
  });

  it('shows the build cache size reported by the runtime', async () => {
    hostFetch({
      disk_usage: {
        build_cache_size: 2 * 1024 * 1024 * 1024,
        build_cache: [{ id: 'a' }, { id: 'b' }],
      },
    });
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));

    expect(screen.getByText('Build Cache')).toBeInTheDocument();
    expect(screen.getByText('2 GB')).toBeInTheDocument();
    expect(screen.getByText('2 entries')).toBeInTheDocument();
  });

  it('omits the build cache KPI when the runtime cannot measure it', async () => {
    hostFetch({ disk_usage: { build_cache_size: -1 } });
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));
    expect(screen.queryByText('Build Cache')).not.toBeInTheDocument();
  });

  it('links to the analytics page instead of embedding the charts', async () => {
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));

    expect(screen.queryByText('charts-marker')).not.toBeInTheDocument();
    const link = screen.getByRole('link', { name: /View more/ });
    expect(link).toHaveAttribute('href', '/analytics');
  });
});
