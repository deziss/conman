import { render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { CacheProvider } from '../contexts/CacheContext';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// Table-row gating: Start/Stop, Restart, Kill, Pause and Remove must follow the
// host's capability map, Conman's system-container rule and kubelet ownership.

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, post: vi.fn(), delete: vi.fn(), defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn() },
}));

const hostState = { capabilities: undefined as undefined | Record<string, any> };
vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({
    currentHost: { id: 'host-1', name: 'local', host_info: hostState.capabilities ? { capabilities: hostState.capabilities } : {} },
    hosts: [],
  }),
}));

vi.mock('../contexts/TaskContext', () => ({
  useTask: () => ({ startTask: vi.fn(() => ({ update: vi.fn(), done: vi.fn(), setProgress: vi.fn(), appendLog: vi.fn(), complete: vi.fn(), fail: vi.fn() })) }),
}));

vi.mock('../contexts/SettingsContext', () => ({
  useSettings: () => ({ refreshInterval: 600000 }),
}));

vi.mock('../layouts/DashboardLayout', () => ({
  useSidebar: () => ({ isCollapsed: false }),
}));

vi.mock('../lib/theme', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../lib/theme')>();
  return { ...actual, useChartColors: () => ({}) };
});

vi.mock('recharts', () => ({ AreaChart: () => null, Area: () => null }));
vi.mock('../components/InspectModal', () => ({ InspectModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));
// The throughput section lists container names too; the page's own table must
// stay the only source of names for these queries.
vi.mock('../components/NetworkThroughput', () => ({ NetworkThroughputSection: () => null }));

const { Containers } = await import('./Containers');

const renderPage = () => render(<CacheProvider><MemoryRouter><Containers /></MemoryRouter></CacheProvider>);

const base = {
  image: 'nginx:alpine',
  image_id: 'sha256:1',
  command: '',
  created: 1700000000,
  status: 'Up 2 minutes',
  ports: [],
  labels: {},
  network_mode: 'bridge',
  mounts: [],
  cpu_usage: '0.00%',
  memory_usage: '10 MB',
  disk_io: '0 B / 0 B',
  network_rx: 0,
  network_tx: 0,
  ip_address: '',
};

const payload = (items: any[]) => items.map((c) => ({ ...base, ...c }));

describe('Containers page gating', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.setItem('conman_containers_view', 'table');
    hostState.capabilities = undefined;
  });

  it('keeps every control enabled on a host without a capability map', async () => {
    get.mockResolvedValue({ data: payload([{ id: 'c1', name: 'web', state: 'running' }]) });
    renderPage();
    await waitFor(() => expect(screen.getByText('web')).toBeInTheDocument());

    expect(screen.getByTitle('Stop Container')).toBeEnabled();
    expect(screen.getByTitle('Restart Container')).toBeEnabled();
    expect(screen.getByTitle('Kill Container (SIGKILL)')).toBeEnabled();
    expect(screen.getByTitle('Remove Container')).toBeEnabled();
  });

  it('disables Stop with the agent reason when container.stop is unsupported', async () => {
    hostState.capabilities = {
      'container.stop': { supported: false, reason: 'containerd is monitor-only' },
    };
    get.mockResolvedValue({ data: payload([{ id: 'c1', name: 'web', state: 'running' }]) });
    renderPage();
    await waitFor(() => expect(screen.getByText('web')).toBeInTheDocument());

    const stop = screen.getByTitle('containerd is monitor-only');
    expect(stop).toBeDisabled();
    expect(screen.getByTitle('Restart Container')).toBeEnabled();
  });

  it('protects Conman core containers from stop, kill and remove', async () => {
    get.mockResolvedValue({ data: payload([{ id: 'c2', name: 'conman-server', image: 'conman-server:1', state: 'running' }]) });
    renderPage();
    await waitFor(() => expect(screen.getByText('conman-server')).toBeInTheDocument());

    const row = screen.getByText('conman-server').closest('tr') as HTMLElement;
    const protectedButtons = within(row).getAllByTitle(/Protected: Conman core system container/);
    // Stop (and Kill, Pause) and Remove carry the protection reason; Restart does not.
    expect(protectedButtons.length).toBeGreaterThanOrEqual(2);
    protectedButtons.forEach((b) => expect(b).toBeDisabled());
    expect(within(row).getByTitle('Restart Container')).toBeEnabled();
  });

  it('disables Remove and explains kubelet ownership', async () => {
    get.mockResolvedValue({
      data: payload([
        { id: 'c3', name: 'api-7f9c', state: 'running', ownership: { kind: 'kubelet', scope: 'default', pod: 'api-7f9c' } },
      ]),
    });
    renderPage();
    await waitFor(() => expect(screen.getByText('api-7f9c')).toBeInTheDocument());

    const remove = screen.getByTitle(/Managed by kubelet/);
    expect(remove).toBeDisabled();
    // Stop and Restart both carry the warning; both stay enabled.
    screen.getAllByTitle(/Kubelet will re-create it/).forEach((b) => expect(b).toBeEnabled());
  });
});
