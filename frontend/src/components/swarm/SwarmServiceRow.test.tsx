import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';
import type { Host } from '../../types/host';
import type { SwarmCluster, SwarmClusterService } from '../../types/swarm';

const get = vi.fn();
const post = vi.fn();
const toastError = vi.fn();
const toastSuccess = vi.fn();

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>();
  return {
    ...actual,
    default: {
      get: (...args: unknown[]) => get(...args),
      post: (...args: unknown[]) => post(...args),
    },
  };
});

vi.mock('react-hot-toast', () => ({
  default: { success: (...a: unknown[]) => toastSuccess(...a), error: (...a: unknown[]) => toastError(...a) },
}));

const { SwarmServiceRow } = await import('./SwarmServiceRow');
const {
  parseSwarmReplicas,
  swarmActionBlockReason,
  swarmClusterIdFromKey,
  swarmServiceLogsUrl,
  swarmScaleBlockReason,
  SWARM_MAX_REPLICAS,
} = await import('../../lib/swarm');

const service = (over: Partial<SwarmClusterService> = {}): SwarmClusterService => ({
  id: 's1',
  name: 'web',
  stack: 'shop',
  mode: 'replicated',
  desired: 3,
  running: 3,
  image: 'nginx:1.27',
  update_state: '',
  update_message: '',
  created_at: '2026-12-10T10:00:00Z',
  updated_at: '2026-12-10T10:00:00Z',
  labels: {},
  scope_key: 'swarm/c1/shop',
  ...over,
});

const cluster = (svc: Partial<SwarmClusterService> = {}, managers?: SwarmCluster['managers']): SwarmCluster => ({
  cluster_id: 'c1',
  managers: managers ?? [{ host_id: 'h1', host_name: 'mgr-1', reachable: true }],
  services: [service(svc)],
});

const hostsWith = (caps?: Record<string, { supported: boolean; reason?: string }>): Host[] =>
  [{ id: 'h1', name: 'mgr-1', host_info: caps ? { capabilities: caps } : {} }] as unknown as Host[];

const renderRow = (opts: {
  svc?: Partial<SwarmClusterService>;
  entitled?: boolean;
  hosts?: Host[];
  managers?: SwarmCluster['managers'];
  desired?: number | null;
  running?: number;
  onChanged?: () => void;
} = {}) =>
  render(
    <SwarmServiceRow
      scope={{
        clusterId: 'c1',
        cluster: cluster(opts.svc, opts.managers),
        hosts: opts.hosts ?? hostsWith(),
        entitled: opts.entitled ?? true,
      }}
      serviceName="web"
      desired={opts.desired === undefined ? 3 : opts.desired}
      running={opts.running ?? 3}
      onChanged={opts.onChanged}
    />,
  );

beforeEach(() => {
  vi.clearAllMocks();
  // Headless UI's disappear hook constructs ResizeObserver; the shared setup stub is not constructable.
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  post.mockResolvedValue({ data: {} });
  get.mockResolvedValue({ data: { tasks: [] } });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('desired vs running rendering', () => {
  it('shows running/desired and marks it as a warning when running is below desired', () => {
    renderRow({ svc: { desired: 3, running: 2 }, desired: 3, running: 2 });
    const counts = screen.getByTestId('swarm-replicas');
    expect(counts).toHaveTextContent('2/3');
    expect(counts.className).toContain('text-warning');
  });

  it('does not warn when running matches desired', () => {
    renderRow({ svc: { desired: 3, running: 3 }, desired: 3, running: 3 });
    const counts = screen.getByTestId('swarm-replicas');
    expect(counts).toHaveTextContent('3/3');
    expect(counts.className).not.toContain('text-warning');
  });

  it('renders the update_state badge with a readable label', () => {
    renderRow({ svc: { update_state: 'rollback_started' } });
    expect(screen.getByTestId('swarm-update-state')).toHaveTextContent('Rolling back');
  });

  it('shows the non-replicated mode so a global service is recognisable', () => {
    renderRow({ svc: { mode: 'global' } });
    expect(screen.getByTestId('swarm-mode')).toHaveTextContent('global');
  });
});

describe('scale dialog', () => {
  const openScale = () => fireEvent.click(screen.getByRole('button', { name: 'Scale service' }));

  it('rejects values outside 0..1000 and non-integers without calling the API', () => {
    renderRow();
    openScale();
    const input = screen.getByRole('spinbutton', { name: 'Replicas' });

    fireEvent.change(input, { target: { value: '1001' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    expect(screen.getByRole('alert')).toHaveTextContent(`At most ${SWARM_MAX_REPLICAS} replicas.`);

    fireEvent.change(input, { target: { value: '-1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Replicas must be a whole number, 0 or more.');

    fireEvent.change(input, { target: { value: '2.5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    expect(screen.getByRole('alert')).toHaveTextContent('whole number');

    fireEvent.change(input, { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Enter a number of replicas.');

    expect(post).not.toHaveBeenCalled();
  });

  it('POSTs the validated count to the scale endpoint', async () => {
    const onChanged = vi.fn();
    renderRow({ onChanged });
    openScale();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Replicas' }), { target: { value: '5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));

    await waitFor(() => expect(post).toHaveBeenCalledWith('/swarm/clusters/c1/services/s1/scale', { replicas: 5 }));
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('web scaled to 5'));
    expect(onChanged).toHaveBeenCalled();
  });

  it('accepts zero replicas', async () => {
    renderRow();
    openScale();
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Replicas' }), { target: { value: '0' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/swarm/clusters/c1/services/s1/scale', { replicas: 0 }));
  });

  it('shows the server reason inside the dialog when the scale request fails', async () => {
    post.mockRejectedValueOnce({ response: { status: 403, data: { error: 'operator role required' } } });
    renderRow();
    openScale();
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('operator role required'));
  });
});

describe('global and job services', () => {
  it('disables Scale for a global service with the one-task-per-node reason', () => {
    renderRow({ svc: { mode: 'global' } });
    const scale = screen.getByRole('button', { name: 'Scale service' });
    expect(scale).toBeDisabled();
    expect(scale).toHaveAttribute('title', 'global service runs one task per node');
  });

  it('keeps Restart and Rollback available for a global service', () => {
    renderRow({ svc: { mode: 'global' } });
    expect(screen.getByRole('button', { name: 'Restart service' })).toBeEnabled();
    expect(screen.getByRole('button', { name: 'Rollback service' })).toBeEnabled();
  });

  it('disables Scale for job services', () => {
    renderRow({ svc: { mode: 'replicated-job' } });
    expect(screen.getByRole('button', { name: 'Scale service' })).toBeDisabled();
  });

  it('reports global mode through the pure helper', () => {
    expect(swarmScaleBlockReason('global')).toBe('global service runs one task per node');
    expect(swarmScaleBlockReason('global-job')).toBe('global service runs one task per node');
    expect(swarmScaleBlockReason('replicated')).toBeNull();
  });
});

describe('restart and rollback confirmation', () => {
  it('restart asks for confirmation before POSTing', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Restart service' }));
    expect(await screen.findByText('Restart web?')).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Restart' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/swarm/clusters/c1/services/s1/restart'));
  });

  it('rollback asks for confirmation before POSTing', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Rollback service' }));
    expect(await screen.findByText('Roll back web?')).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: 'Rollback' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/swarm/clusters/c1/services/s1/rollback'));
  });

  it('surfaces a 403 through getApiErrorMessage instead of a raw status', async () => {
    post.mockRejectedValueOnce({ response: { status: 403, data: { error: 'forbidden: swarm write needs operator' } } });
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Restart service' }));
    await screen.findByText('Restart web?');
    fireEvent.click(screen.getByRole('button', { name: 'Restart' }));
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('forbidden: swarm write needs operator'));
  });
});

describe('tasks drawer', () => {
  it('lists the tasks returned by the tasks endpoint', async () => {
    get.mockResolvedValueOnce({
      data: {
        tasks: [
          {
            id: 't1',
            slot: 2,
            node_id: 'abcdefghijklmnopq',
            state: 'running',
            desired_state: 'running',
            container_id: 'cont1',
            message: 'started',
            error: '',
            updated_at: '2026-12-10T10:00:00Z',
          },
          {
            id: 't2',
            slot: 3,
            node_id: 'zyx',
            state: 'failed',
            desired_state: 'shutdown',
            container_id: '',
            message: '',
            error: 'task: non-zero exit (1)',
            updated_at: '2026-12-10T10:01:00Z',
          },
        ],
      },
    });
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Tasks service' }));

    const dialog = await screen.findByRole('dialog', { name: 'Tasks: web' });
    expect(get).toHaveBeenCalledWith('/swarm/clusters/c1/services/s1/tasks');
    const rows = await within(dialog).findAllByTestId('swarm-task-row');
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent('running');
    expect(rows[0]).toHaveTextContent('abcdefghijkl');
    expect(rows[1]).toHaveTextContent('task: non-zero exit (1)');
  });

  it('shows an empty state when the service has no tasks', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Tasks service' }));
    expect(await screen.findByText('This service has no tasks.')).toBeInTheDocument();
  });
});

describe('licence and capability gating', () => {
  it('disables every operator action without the swarm feature', () => {
    renderRow({ entitled: false });
    for (const name of ['Scale service', 'Restart service', 'Rollback service', 'Tasks service', 'Logs service']) {
      expect(screen.getByRole('button', { name })).toBeDisabled();
    }
    expect(screen.getByRole('button', { name: 'Restart service' })).toHaveAttribute(
      'title',
      'Swarm services are not included in this licence',
    );
  });

  it('does not POST when a disabled action is somehow triggered', () => {
    renderRow({ entitled: false });
    fireEvent.click(screen.getByRole('button', { name: 'Restart service' }));
    expect(screen.queryByText('Restart web?')).not.toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
  });

  it('disables actions when the host reports swarm.services unsupported', () => {
    renderRow({
      hosts: hostsWith({ 'swarm.services': { supported: false, reason: 'Host is not a swarm manager' } }),
    });
    const restart = screen.getByRole('button', { name: 'Restart service' });
    expect(restart).toBeDisabled();
    expect(restart).toHaveAttribute('title', 'Host is not a swarm manager');
  });

  it('disables actions when no manager is reachable', () => {
    renderRow({ managers: [{ host_id: 'h1', host_name: 'mgr-1', reachable: false }] });
    expect(screen.getByRole('button', { name: 'Restart service' })).toBeDisabled();
  });

  it('the pure gate reports licence first, then capability, then loading', () => {
    const managers = [{ host_id: 'h1', host_name: 'mgr-1', reachable: true }];
    expect(swarmActionBlockReason({ entitled: false, managers, hosts: hostsWith(), service: undefined })).toMatch(/licence/);
    expect(swarmActionBlockReason({ entitled: true, managers, hosts: hostsWith(), service: undefined })).toBe(
      'Service details are still loading',
    );
    expect(swarmActionBlockReason({ entitled: true, managers, hosts: hostsWith(), service: service() })).toBeNull();
  });
});

describe('scope key and URL helpers', () => {
  it('reads the cluster id from a swarm scope key only', () => {
    expect(swarmClusterIdFromKey('swarm/c1/shop')).toBe('c1');
    expect(swarmClusterIdFromKey('k8s/default/payments')).toBe('');
    expect(swarmClusterIdFromKey('swarm/')).toBe('');
  });

  it('parses replica drafts into integers 0..1000', () => {
    expect(parseSwarmReplicas('0')).toEqual({ value: 0 });
    expect(parseSwarmReplicas(' 1000 ')).toEqual({ value: 1000 });
    expect(parseSwarmReplicas('1001')).toEqual({ error: 'At most 1000 replicas.' });
    expect(parseSwarmReplicas('abc')).toEqual({ error: 'Replicas must be a whole number, 0 or more.' });
  });

  it('builds the service logs WebSocket URL with the token in the query', () => {
    const url = swarmServiceLogsUrl({
      clusterId: 'c1',
      serviceId: 's1',
      token: 'tok',
      protocol: 'https:',
      host: 'conman.example',
      tail: 50,
    });
    expect(url).toBe('wss://conman.example/api/v1/swarm/clusters/c1/services/s1/logs?token=tok&tail=50');
  });

  it('streams the service logs into a text panel', async () => {
    const sockets: { url: string; onmessage?: (m: MessageEvent) => void; onopen?: () => void; close: () => void }[] = [];
    class FakeSocket {
      onopen?: () => void;
      onmessage?: (m: MessageEvent) => void;
      onclose?: () => void;
      onerror?: () => void;
      url: string;
      constructor(url: string) {
        this.url = url;
        sockets.push(this);
      }
      close() {}
    }
    vi.stubGlobal('WebSocket', FakeSocket);
    localStorage.setItem('token', 'tok');

    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Logs service' }));
    await screen.findByRole('dialog', { name: 'Logs: web' });

    const sock = sockets[0];
    expect(sock.url).toContain('/api/v1/swarm/clusters/c1/services/s1/logs?');
    expect(sock.url).toContain('token=tok');
    sock.onopen?.();
    sock.onmessage?.({ data: 'line one\nline two\n' } as MessageEvent);
    expect(await screen.findByTestId('swarm-log-lines')).toHaveTextContent('line one');
    expect(screen.getByTestId('swarm-log-lines')).toHaveTextContent('line two');
    localStorage.removeItem('token');
  });
});
