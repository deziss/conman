import { render, screen, fireEvent, waitFor, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';
import type { Host } from '../../types/host';
import type { ReplicaGroupView } from '../../types/replicaGroups';

const get = vi.fn();
const post = vi.fn();
const put = vi.fn();
const del = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>();
  return {
    ...actual,
    default: {
      get: (...a: unknown[]) => get(...a),
      post: (...a: unknown[]) => post(...a),
      put: (...a: unknown[]) => put(...a),
      delete: (...a: unknown[]) => del(...a),
    },
  };
});

vi.mock('react-hot-toast', () => ({
  default: { success: (...a: unknown[]) => toastSuccess(...a), error: (...a: unknown[]) => toastError(...a) },
}));

const { ReplicaGroupRow } = await import('./ReplicaGroupRow');

const hosts: Host[] = [
  { id: 'h1', name: 'alpha', status: 'online', host_info: { capabilities: { 'container.create': { supported: true, via: 'native' } } } } as unknown as Host,
];

const group = (over: Partial<ReplicaGroupView> = {}): ReplicaGroupView =>
  ({
    id: 7,
    name: 'web',
    namespace: 'default',
    template: { image: 'nginx:1.27', cmd: [], env: [], ports: [], volumes: [], labels: {}, resources: { cpus: 0, memory_mb: 0 }, restart_policy: 'unless-stopped' },
    placement: { host_ids: ['h1'], strategy: 'spread' },
    desired: 3,
    update: { max_unavailable: 1, pause_seconds: 0 },
    paused: false,
    generation: 2,
    created_at: '',
    updated_at: '',
    status: {
      running: 2,
      ready: 2,
      updated: 3,
      scope_key: 'conman/default',
      replicas: [
        { index: 0, agent_id: 'h1', host_name: 'alpha', container_id: 'abcdef1234567890', state: 'running', generation: 2, restart_count: 0 },
        { index: 1, agent_id: 'h1', host_name: 'alpha', container_id: 'bcdef12345678901', state: 'exited', generation: 1, restart_count: 4 },
      ],
    },
    ...over,
  }) as ReplicaGroupView;

const renderRow = (opts: { g?: ReplicaGroupView; entitled?: boolean; canWrite?: boolean; onChanged?: () => void } = {}) =>
  render(
    <ReplicaGroupRow
      group={opts.g ?? group()}
      hosts={hosts}
      entitled={opts.entitled ?? true}
      canWrite={opts.canWrite ?? true}
      onChanged={opts.onChanged}
    />,
  );

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  post.mockResolvedValue({ data: {} });
  del.mockResolvedValue({ data: {} });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('counts', () => {
  it('shows running against desired, plus ready and updated', () => {
    renderRow();
    expect(screen.getByTestId('replica-counts')).toHaveTextContent('2/3 running');
    expect(screen.getByTestId('replica-counts').className).toContain('text-warning');
    expect(screen.getByTestId('replica-ready')).toHaveTextContent('ready 2');
    expect(screen.getByTestId('replica-updated')).toHaveTextContent('updated 3');
  });

  it('lists replicas on demand and flags the one on an old generation', () => {
    renderRow();
    expect(screen.queryAllByTestId('replica-row')).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: 'Show replicas of web' }));
    const rows = screen.getAllByTestId('replica-row');
    expect(rows).toHaveLength(2);
    expect(within(rows[1]).getByText('old generation')).toBeInTheDocument();
    expect(within(rows[0]).queryByText('old generation')).toBeNull();
  });
});

describe('gating', () => {
  it('disables every action with the licence reason when the feature is missing', () => {
    renderRow({ entitled: false });
    for (const name of ['Scale web', 'Restart web', 'Pause web', 'Edit web', 'Delete web']) {
      const btn = screen.getByRole('button', { name });
      expect(btn).toBeDisabled();
      expect(btn).toHaveAttribute('title', 'Replica groups are not included in this licence');
    }
  });

  it('disables writes for viewers with the role reason', () => {
    renderRow({ canWrite: false });
    expect(screen.getByRole('button', { name: 'Delete web' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Delete web' })).toHaveAttribute('title', 'Replica groups need the operator role or higher');
  });

  it('disables scale and restart when no placement host can create containers', () => {
    renderRow({ g: group({ placement: { host_ids: ['gone'], strategy: 'spread' } } as Partial<ReplicaGroupView>) });
    expect(screen.getByRole('button', { name: 'Scale web' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Restart web' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Pause web' })).toBeEnabled();
  });

  it('never calls the API while gated', () => {
    renderRow({ entitled: false });
    fireEvent.click(screen.getByRole('button', { name: 'Pause web' }));
    fireEvent.click(screen.getByRole('button', { name: 'Delete web' }));
    expect(post).not.toHaveBeenCalled();
    expect(del).not.toHaveBeenCalled();
  });
});

describe('row actions call the right endpoints', () => {
  it('scale posts the validated count', async () => {
    const onChanged = vi.fn();
    renderRow({ onChanged });
    fireEvent.click(screen.getByRole('button', { name: 'Scale web' }));
    fireEvent.change(screen.getByRole('spinbutton', { name: 'Replicas' }), { target: { value: '5' } });
    fireEvent.click(screen.getByRole('button', { name: 'Scale' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/replica-groups/7/scale', { replicas: 5 }));
    await waitFor(() => expect(onChanged).toHaveBeenCalled());
  });

  it('rolling restart asks first, then posts restart', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Restart web' }));
    expect(await screen.findByText('Restart web?')).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Restart' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/replica-groups/7/restart'));
  });

  it('pauses a running group and resumes a paused one', async () => {
    const { unmount } = renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Pause web' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/replica-groups/7/pause'));
    unmount();

    renderRow({ g: group({ paused: true }) });
    expect(screen.getByTestId('replica-paused')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Resume web' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/replica-groups/7/resume'));
  });

  it('surfaces a failed action as an error toast', async () => {
    post.mockRejectedValueOnce({ response: { status: 403, data: { error: 'operator role required' } } });
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Restart web' }));
    await screen.findByText('Restart web?');
    fireEvent.click(screen.getByRole('button', { name: 'Restart' }));
    await waitFor(() => expect(toastError).toHaveBeenCalledWith('operator role required'));
  });
});

describe('delete keep or remove', () => {
  it('defaults to removing the containers', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Delete web' }));
    const remove = screen.getByRole('radio', { name: /Remove containers/ });
    expect(remove).toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: 'Delete group' }));
    await waitFor(() => expect(del).toHaveBeenCalledWith('/replica-groups/7?containers=remove'));
  });

  it('keeps the containers when that choice is picked', async () => {
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Delete web' }));
    fireEvent.click(screen.getByRole('radio', { name: /Keep containers/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Delete group' }));
    await waitFor(() => expect(del).toHaveBeenCalledWith('/replica-groups/7?containers=keep'));
  });

  it('says how many containers were left running', async () => {
    del.mockResolvedValue({ data: { deleted: true, containers: 'keep', left: ['c1', 'c2'] } });
    renderRow();
    fireEvent.click(screen.getByRole('button', { name: 'Delete web' }));
    fireEvent.click(screen.getByRole('radio', { name: /Keep containers/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Delete group' }));
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith('web deleted; 2 containers left running'));
  });
});
