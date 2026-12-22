import { render, screen, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The header states the host identity, and the card underneath it used to state
// the same name, agent id and `containerd` badge a second time.

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, post: vi.fn(), delete: vi.fn(), put: vi.fn(), defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../components/ContainerdInstallPanel', () => ({
  ContainerdInstallPanel: () => null,
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return { ...actual, useParams: () => ({ id: 'containerd-agent' }), useNavigate: () => vi.fn() };
});

const { HostDetails } = await import('./HostDetails');

// Field set mirrors the live agent report: `host_info`, `stats`, server-computed
// arrays and per-container `metrics`.
const agent = {
  id: 'containerd-agent',
  name: 'Containerd Agent',
  status: 'healthy',
  mode: 'hybrid',
  runtime_type: 'containerd',
  agent_version: 'v2.5.3',
  last_report: '2026-01-02T00:00:00Z',
  last_heartbeat: '2026-01-02T00:00:05Z',
  host_info: {
    hostname: 'dev-box',
    os: 'linux 3.25.0',
    architecture: 'x8_64',
    kernel_version: '6.18.58-1',
    cpus: 12,
    memory_total: 16178221056,
    runtime_type: 'containerd',
    runtime_version: 'v2.4.3',
    runtime_root_dir: '',
    storage_driver: 'overlayfs',
    namespace: 'default,moby',
    namespaces: ['default', 'moby'],
  },
  stats: {
    cpu_percent: 4.7,
    memory_total: 16178221056,
    memory_used: 10337816576,
    memory_percent: 63.9,
    disk_total: 1059765493760,
    disk_used: 84150312960,
    disk_percent: 7.94,
    network_rx: 219137204,
    network_tx: 381128896,
    disk_read: 11405573120,
    disk_write: 15506374656,
  },
  containers: [
    { id: 'c1', name: 'rabbitmq', image: 'rabbitmq:4', state: 'running' },
    { id: 'c2', name: 'redis', image: 'redis:7', state: 'exited' },
  ],
  images: [{ id: 'i1' }, { id: 'i2' }, { id: 'i3' }],
  volumes: [{ name: 'v1' }],
  networks: [{ id: 'n1', name: 'bridge' }],
  metrics: {},
};

const renderPage = async () => {
  render(<HostDetails />);
  return screen.findByRole('heading', { level: 1 });
};

describe('HostDetails', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    get.mockResolvedValue({ data: agent });
  });

  it('states the host name, id and runtime exactly once', async () => {
    await renderPage();
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1);
    const h1 = screen.getByRole('heading', { level: 1 });
    expect(h1).toHaveTextContent('Containerd Agent');
    expect(screen.getAllByText('Containerd Agent')).toHaveLength(1);
    expect(screen.getAllByText('containerd')).toHaveLength(1);
    // Hostname and OS live in the header line only.
    expect(screen.getByText(/^dev-box • linux/)).toBeInTheDocument();
  });

  it('replaces the duplicated card with full-width resource cards', async () => {
    await renderPage();
    expect(await screen.findByText('System Resources')).toBeInTheDocument();
    expect(screen.getByText('I/O since boot')).toBeInTheDocument();
    expect(screen.getByText(/Network in/)).toBeInTheDocument();
    expect(screen.getByText('209 MB')).toBeInTheDocument();
    expect(screen.getByText('Images')).toBeInTheDocument();
  });

  it('does not restate the OS or the totals the rings already draw', async () => {
    await renderPage();
    await screen.findByText('System Information');
    const grid = screen.getByText('Runtime version').parentElement?.parentElement;
    expect(grid).not.toBeNull();
    const facts = within(grid as HTMLElement);
    // OS was a fact row *and* header text; CPU/Memory/Disk totals are on the rings.
    expect(facts.queryByText('OS')).not.toBeInTheDocument();
    expect(facts.queryByText('Memory')).not.toBeInTheDocument();
    expect(facts.queryByText('CPUs')).not.toBeInTheDocument();
  });

  it('shows the containers the agent reported with their state', async () => {
    await renderPage();
    const rows = await screen.findAllByRole('row');
    // header row + one row per reported container
    expect(rows).toHaveLength(3);
    expect(within(rows[1]).getByText('running')).toBeInTheDocument();
    expect(within(rows[2]).getByText('exited')).toBeInTheDocument();
  });
});
