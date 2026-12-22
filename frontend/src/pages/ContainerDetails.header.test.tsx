import { render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The page heading used to wrap the status badge, so its accessible name came
// out as "api-7f9crunning". The h1 must be the container name alone.

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, post: vi.fn(), delete: vi.fn(), put: vi.fn(), defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: { id: 'host-1', name: 'agent-1', host_info: {} }, hosts: [] }),
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: () => true }),
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return {
    ...actual,
    useParams: () => ({ id: 'abc123' }),
    useSearchParams: () => [new URLSearchParams(), vi.fn()],
  };
});

vi.mock('../components/Terminal', () => ({ Terminal: () => null }));
vi.mock('../components/FileBrowser', () => ({ FileBrowser: () => null }));
vi.mock('../components/ContainerLogs', () => ({ ContainerLogs: () => null }));
vi.mock('../components/ContainerProcesses', () => ({ ContainerProcesses: () => null }));
vi.mock('../components/ActivityTimeline', () => ({ ActivityTimeline: () => null }));
vi.mock('../components/StatsChart', () => ({ StatsChart: () => null }));
vi.mock('../components/ResourceTuningModal', () => ({ ResourceTuningModal: () => null }));
vi.mock('../components/stacks/StackConfigEditorModal', () => ({ StackConfigEditorModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));

const { ContainerDetails } = await import('./ContainerDetails');

// Shapes mirror what the containerd agent actually returns: the runtime leaves
// Platform, LogPath and the sandbox fields empty, and reports no StartedAt.
const details = {
  Id: 'abc123def456',
  Name: 'api-7f9c',
  Created: '2026-01-01T00:00:00Z',
  Image: 'docker.io/library/api:1',
  Driver: 'overlayfs',
  Path: 'docker-entrypoint.sh',
  Args: ['api-server'],
  State: {
    Status: 'running', Running: true, Paused: false, Restarting: false,
    OOMKilled: false, Dead: false, Pid: 42, ExitCode: 0, Error: '',
    StartedAt: '', FinishedAt: '',
  },
  Config: {
    Hostname: 'api-7f9c', Image: 'docker.io/library/api:1', WorkingDir: '/srv', Tty: false,
    Env: ['PATH=/usr/bin', 'RA_BUN=1'],
    Labels: {
      tier: 'backend',
      'nerdctl/platform': 'linux/amd64',
      'nerdctl/namespace': 'default',
      'containerd.io/restart.policy': 'unless-stopped',
    },
    Cmd: [], Entrypoint: [],
  },
  NetworkSettings: {
    Networks: { bridge: { IPAddress: '10.4.0.7', Gateway: '10.4.0.1' } },
    Ports: { '5672/tcp': [{ HostIp: '0.0.0.0', HostPort: '5672' }] },
    IPAddress: '', Gateway: '', MacAddress: '', SandboxID: '',
  },
  Mounts: [
    {
      Type: 'none', Name: 'apidata', Source: '/var/lib/volumes/apidata/_data',
      Destination: '/var/lib/api', Driver: '', Mode: 'rbind', RW: true, Propagation: '',
    },
  ],
  HostConfig: {
    RestartPolicy: { Name: 'unless-stopped', MaximumRetryCount: 0 },
    NetworkMode: 'bridge', CapAdd: [], CapDrop: [], Privileged: false,
    Memory: 0, CpuQuota: 0, PidsLimit: 4096, AutoRemove: false, LogConfig: { Type: 'json-file' },
  },
};

const renderPage = async () => {
  render(<ContainerDetails />);
  await screen.findByRole('heading', { level: 1 });
};

describe('ContainerDetails header', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    get.mockResolvedValue({ data: details });
    vi.stubGlobal('WebSocket', class { close() {} send() {} });
  });

  it('names the heading after the container only, without the status text', async () => {
    await renderPage();
    const headings = screen.getAllByRole('heading', { level: 1 });
    expect(headings).toHaveLength(1);
    expect(headings[0]).toHaveTextContent('api-7f9c');
    // The bug: the status pill sat inside the h1.
    expect(headings[0].textContent).toBe('api-7f9c');
    expect(headings[0].textContent).not.toMatch(/running/i);
  });

  it('still shows the status as a separate element next to the name', async () => {
    await renderPage();
    const h1 = screen.getByRole('heading', { level: 1 });
    const badges = screen.getAllByText('running').filter((el) => el.tagName === 'SPAN');
    expect(badges.length).toBeGreaterThan(0);
    for (const badge of badges) expect(h1.contains(badge)).toBe(false);
  });

  it('surfaces the reported config without inventing the empty fields', async () => {
    await renderPage();
    expect(await screen.findByText('docker-entrypoint.sh')).toBeInTheDocument();
    expect(screen.getByText('/srv')).toBeInTheDocument();
    expect(screen.getByText('unless-stopped')).toBeInTheDocument();
    expect(screen.getByText('4096')).toBeInTheDocument();
    // containerd leaves Platform/namespace unset in the inspect body; they come
    // from labels. The restart policy is in both places and must print once.
    expect(screen.getByText('linux/amd64')).toBeInTheDocument();
    expect(screen.getByText('default')).toBeInTheDocument();
    expect(screen.getAllByText('unless-stopped')).toHaveLength(1);
    // Reported as "" by containerd, so it must not be painted as a dash.
    expect(screen.queryByText('Started At')).not.toBeInTheDocument();
    expect(screen.queryByText(/Log Path/i)).not.toBeInTheDocument();
  });

  it('renders the mounts as a table row with its access mode', async () => {
    await renderPage();
    expect(await screen.findByText('/var/lib/api')).toBeInTheDocument();
    expect(screen.getByText('RW')).toBeInTheDocument();
  });

  it('states that nothing is published instead of an empty ports card', async () => {
    get.mockResolvedValue({
      data: {
        ...details,
        NetworkSettings: { ...details.NetworkSettings, Ports: null, Networks: {} },
      },
    });
    await renderPage();
    expect(await screen.findByText('No published ports')).toBeInTheDocument();
    // No attached networks reported, so the "Attached to" line must not appear.
    expect(screen.queryByText(/Attached to/)).not.toBeInTheDocument();
  });
});
