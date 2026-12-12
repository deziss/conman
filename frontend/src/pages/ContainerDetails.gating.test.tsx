import { fireEvent, render, screen } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';

// Header controls and the stats socket follow the host's capability map and the
// container's kubelet ownership (ownership is read from the host's container list).

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, post: vi.fn(), delete: vi.fn(), put: vi.fn(), defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn() },
}));

// The host must be a stable reference: the page's stats effect depends on it.
const hostState: { current: any } = { current: null };
const setHost = (capabilities?: Record<string, any>, containers: any[] = []) => {
  hostState.current = {
    id: 'host-1',
    name: 'k8s-node',
    host_info: capabilities ? { capabilities } : {},
    containers,
  };
};
vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: hostState.current, hosts: [] }),
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: () => true }),
}));

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  // useSearchParams reads the optional ?ns= pin; this suite renders without a router.
  return { ...actual, useParams: () => ({ id: 'abc123' }), useSearchParams: () => [new URLSearchParams(), vi.fn()] };
});

// Heavy children are irrelevant to header gating.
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

const details = {
  Id: 'abc123def456',
  Name: '/api-7f9c',
  Created: '2026-01-01T00:00:00Z',
  Image: 'api:1',
  State: { Status: 'running', Running: true, Paused: false, StartedAt: '2026-01-01T00:00:00Z', Pid: 42 },
  Config: { Env: [], Labels: {}, Cmd: [], Entrypoint: [] },
  NetworkSettings: { Networks: {}, Ports: {}, IPAddress: '', Gateway: '', MacAddress: '' },
  Mounts: [],
  HostConfig: { RestartPolicy: { Name: 'no', MaximumRetryCount: 0 }, NetworkMode: 'bridge', CapAdd: [], CapDrop: [], Privileged: false },
};

describe('ContainerDetails gating', () => {
  let sockets: number;
  beforeEach(() => {
    vi.clearAllMocks();
    sockets = 0;
    setHost();
    get.mockResolvedValue({ data: details });
    vi.stubGlobal('WebSocket', class {
      constructor() { sockets += 1; }
      close() {}
      send() {}
    });
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('enables lifecycle controls and opens the stats socket on a plain host', async () => {
    render(<ContainerDetails />);
    await screen.findAllByText('api-7f9c');

    expect(screen.getByTitle('Stop')).toBeEnabled();
    expect(screen.getByTitle('Kill (SIGKILL)')).toBeEnabled();
    expect(screen.getByTitle('Restart')).toBeEnabled();
    expect(screen.getByTitle('Remove')).toBeEnabled();
    expect(sockets).toBe(1);
  });

  it('blocks Remove and warns on Stop for a kubelet-owned container', async () => {
    setHost(undefined, [
      { id: 'abc123def456', ownership: { kind: 'kubelet', scope: 'default', pod: 'api-7f9c' } },
    ]);
    render(<ContainerDetails />);
    await screen.findAllByText('api-7f9c');

    expect(screen.getByTitle(/Managed by kubelet/)).toBeDisabled();
    expect(screen.getByTitle(/Stop \(Kubelet will re-create it\)/)).toBeEnabled();
    expect(screen.getByTestId('owner-notice')).toHaveTextContent(/Managed by kubelet \(api-7f9c\)/);
    expect(screen.getByRole('button', { name: /Adopt as Stack/ })).toBeDisabled();
  });

  it('disables the stats socket and shows the reason when container.stats is unsupported', async () => {
    setHost({
      'container.stats': { supported: false, reason: 'stats need the native runtime' },
    });
    render(<ContainerDetails />);
    await screen.findAllByText('api-7f9c');

    expect(screen.getByText(/Live stats unavailable: stats need the native runtime/)).toBeInTheDocument();
    expect(sockets).toBe(0);
  });

  it('disables Adopt when stack.adopt is unsupported', async () => {
    setHost({
      'stack.adopt': { supported: false, reason: 'adopt needs compose' },
    });
    render(<ContainerDetails />);
    await screen.findAllByText('api-7f9c');

    expect(screen.getByTitle('adopt needs compose').closest('button')).toBeDisabled();
  });

  it('disables live resource tuning with the runtime reason when container.update is unsupported, even when licensed', async () => {
    setHost({
      'container.update': { supported: false, reason: 'containerd re-creates instead of updating' },
    });
    render(<ContainerDetails />);
    await screen.findAllByText('api-7f9c');

    fireEvent.click(screen.getByRole('button', { name: 'Resources' }));
    const tune = screen.getByRole('button', { name: /Live Resource Tuning/ });
    expect(tune).toBeDisabled();
    expect(tune).toHaveAttribute('title', 'containerd re-creates instead of updating');
    expect(tune).toHaveClass('cursor-not-allowed');
  });
});
