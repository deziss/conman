import type { ReplicaGroupView } from '../../types/replicaGroups';
import { render, screen, waitFor, fireEvent, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import { scopeDetail, containerStandalone, HOST_A, HOST_B } from '../../test/workloadFixtures';

const get = vi.fn();
const post = vi.fn();
const del = vi.fn();

vi.mock('../../services/api', () => ({
  default: { get, post, delete: del, defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
}));

const { WorkloadTree } = await import('./WorkloadTree');

const hints = [
  { label: 'Delete the pod', command: 'kubectl delete pod payments-7f9 -n prod' },
  { label: 'Rolling restart', command: 'kubectl rollout restart deployment/payments -n prod' },
];

const renderTree = (onChanged = vi.fn()) =>
  render(
    <MemoryRouter>
      <WorkloadTree
        scopeKey="k8s/prod/payments"
        workloads={[
          ...scopeDetail.workloads,
          // A non-pod Compose container on the second host. Compose ownership does not block remove;
          // kubelet ownership does, which the disabled-action test relies on.
          {
            name: 'shop',
            kind: 'Compose',
            inferred: false,
            owner_kind: 'compose',
            desired: null,
            running: 0,
            pods: [],
            containers: [{ ...containerStandalone, ownership: { kind: 'compose', scope: 'shop', workload: 'shop', inferred: false } }],
          },
        ]}
        hosts={[HOST_A, HOST_B]}
        onChanged={onChanged}
      />
    </MemoryRouter>,
  );

describe('WorkloadTree', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    // Headless UI's disappear hook constructs ResizeObserver; the shared setup stub is not constructable.
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
    get.mockResolvedValue({ data: { hints } });
    post.mockResolvedValue({ data: {} });
    del.mockResolvedValue({ data: {} });
  });

  it('renders workload → pod → container rows with the inferred marker and ownership', () => {
    renderTree();
    expect(screen.getByText('payments')).toBeInTheDocument();
    expect(screen.getAllByText('inferred').length).toBeGreaterThan(0);
    expect(screen.getByRole('button', { name: 'payments-7f9' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'payments-api-7f9' })).toBeInTheDocument();
    expect(screen.getAllByText('Kubelet').length).toBeGreaterThan(0);
    expect(screen.getByText('CrashLoop')).toBeInTheDocument();
  });

  it('links container rows to the cross-host route with the namespace pinned', () => {
    renderTree();
    expect(screen.getByRole('link', { name: 'payments-api-7f9' })).toHaveAttribute(
      'href',
      '/hosts/agent-a/containers/c1?ns=prod',
    );
  });

  it('collapses and expands a workload', () => {
    renderTree();
    const toggle = screen.getByRole('button', { name: 'Collapse payments' });
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(toggle);
    expect(screen.queryByRole('link', { name: 'payments-api-7f9' })).not.toBeInTheDocument();
  });

  it('copies a kubectl hint from the popover', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });

    renderTree();
    fireEvent.click(screen.getAllByRole('button', { name: 'kubectl' })[0]);

    await waitFor(() => expect(get).toHaveBeenCalledWith('/scopes/kubectl-hints', {
      params: { key: 'k8s/prod/payments', pod: undefined, workload: 'payments' },
    }));
    const panel = await screen.findByText('kubectl delete pod payments-7f9 -n prod');
    const row = panel.closest('li') as HTMLElement;
    fireEvent.click(within(row).getByRole('button', { name: 'Copy command: Delete the pod' }));

    await waitFor(() => expect(writeText).toHaveBeenCalledWith('kubectl delete pod payments-7f9 -n prod'));
  });

  it('acts on a container through the host from its own row, not the global host', async () => {
    renderTree();
    // Row belongs to agent-b even though the first workload is on agent-a.
    fireEvent.click(screen.getByRole('button', { name: 'Restart payments-sidecar' }));
    await waitFor(() => expect(post).toHaveBeenCalledWith('/agents/agent-b/containers/c2/restart'));
  });

  it('asks before a destructive action and removes via DELETE', async () => {
    const onChanged = vi.fn();
    renderTree(onChanged);
    fireEvent.click(screen.getByRole('button', { name: 'Remove payments-sidecar' }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/Its volumes are kept/)).toBeInTheDocument();
    expect(del).not.toHaveBeenCalled();

    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove' }));
    await waitFor(() => expect(del).toHaveBeenCalledWith('/agents/agent-b/containers/c2'));
    await waitFor(() => expect(onChanged).toHaveBeenCalled());
  });

  it('disables actions that the owner rules block, with the reason as the tooltip', () => {
    renderTree();
    // Kubelet-owned containers cannot be removed directly; the tooltip says why.
    const remove = screen.getByRole('button', { name: 'Remove payments-api-7f9' });
    expect(remove).toBeDisabled();
    expect(remove).toHaveAttribute('title', expect.stringContaining('kubelet'));
  });
});

describe('WorkloadTree kind labels', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  });

  it('shows replica_group as a readable label, never the raw wire name', () => {
    render(
      <MemoryRouter>
        <WorkloadTree
          scopeKey="conman/demo"
          workloads={[
            { name: 'demo-api', kind: 'replica_group', inferred: false, owner_kind: 'replica_group', desired: 3, running: 2, pods: [], containers: [] },
          ]}
          hosts={[HOST_A]}
          onChanged={vi.fn()}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByText('replica_group')).not.toBeInTheDocument();
    expect(screen.getAllByText('Replica group').length).toBeGreaterThan(0);
  });

  it('puts replica-group controls in the workload header instead of a second header, and offers no kubectl outside k8s', () => {
    const group = {
      id: 7, name: 'demo-api', namespace: 'demo',
      template: { image: 'nginx:1.27', cmd: [], env: [], ports: [], volumes: [], labels: {}, resources: { cpus: 0, memory_mb: 0 }, restart_policy: 'unless-stopped' },
      placement: { host_ids: [HOST_A.id], strategy: 'spread' },
      desired: 3, update: { max_unavailable: 1, pause_seconds: 0 }, paused: false, generation: 1, created_at: '', updated_at: '',
      status: { running: 2, ready: 2, updated: 2, scope_key: 'conman/demo', replicas: [] },
    } as unknown as ReplicaGroupView;
    render(
      <MemoryRouter>
        <WorkloadTree
          scopeKey="conman/demo"
          workloads={[
            { name: 'demo-api', kind: 'replica_group', inferred: false, owner_kind: 'replica_group', desired: 3, running: 2, pods: [], containers: [] },
          ]}
          hosts={[HOST_A]}
          replica={{ namespace: 'demo', groups: [group], entitled: true }}
          onChanged={vi.fn()}
        />
      </MemoryRouter>,
    );
    expect(screen.getAllByText('demo-api')).toHaveLength(1);
    expect(screen.getByRole('button', { name: 'Scale demo-api' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^kubectl$/ })).not.toBeInTheDocument();
  });
});
