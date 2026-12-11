import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import { HOST_A, HOST_B } from '../test/workloadFixtures';

// The cross-host route must act on the host named in its path, never on the
// global selection. Heavy child panels are stubbed: this test is about which
// agent the page talks to, not about the terminal, charts or file browser.

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, post: vi.fn(), delete: vi.fn(), defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

const hostState = { hosts: [] as typeof HOST_A[], currentHost: HOST_A as typeof HOST_A | null, loading: false };

vi.mock('../contexts/HostContext', () => ({
  useHost: () => hostState,
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: () => false }),
}));

vi.mock('../components/Terminal', () => ({ Terminal: () => null }));
vi.mock('../components/FileBrowser', () => ({ FileBrowser: () => null }));
vi.mock('../components/ContainerLogs', () => ({ ContainerLogs: () => null }));
vi.mock('../components/ContainerProcesses', () => ({ ContainerProcesses: () => null }));
vi.mock('../components/ActivityTimeline', () => ({ ActivityTimeline: () => <div>audit timeline</div> }));
vi.mock('../components/StatsChart', () => ({ StatsChart: () => null }));
vi.mock('../components/ResourceTuningModal', () => ({ ResourceTuningModal: () => null }));
vi.mock('../components/stacks/StackConfigEditorModal', () => ({ StackConfigEditorModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));
vi.mock('../components/workloads/RuntimeEventsPanel', () => ({
  RuntimeEventsPanel: ({ hostId }: { hostId: string }) => <div>runtime events for {hostId}</div>,
}));

const { ContainerDetails } = await import('./ContainerDetails');

const detailPayload = {
  Id: 'c9',
  Name: 'payments-api',
  Image: 'payments:1.4',
  State: { Status: 'running' },
  Config: { Env: [], Labels: {} },
  HostConfig: {},
  NetworkSettings: { Ports: {} },
};

const renderAt = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/containers/:id" element={<ContainerDetails />} />
        <Route path="/hosts/:agentId/containers/:id" element={<ContainerDetails />} />
      </Routes>
    </MemoryRouter>,
  );

describe('ContainerDetails host resolution', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.setItem('token', 't');
    hostState.hosts = [HOST_A, HOST_B];
    hostState.currentHost = HOST_A;
    hostState.loading = false;
    get.mockImplementation((url: string) =>
      Promise.resolve({ data: url.includes('/containers/') ? detailPayload : {} }),
    );
  });

  it('fetches from the host named in the route, not the global selection', async () => {
    renderAt('/hosts/agent-b/containers/c9?ns=k8s.io');
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/agent-b/containers/c9', { params: { ns: 'k8s.io' } }));
    expect(get).not.toHaveBeenCalledWith('/agents/agent-a/containers/c9', expect.anything());
  });

  it('keeps the legacy route on the current host with no ns pin', async () => {
    renderAt('/containers/c9');
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/agent-a/containers/c9', { params: undefined }));
  });

  it('reports a missing host instead of falling back to another host', async () => {
    renderAt('/hosts/agent-z/containers/c9');
    expect(await screen.findByText(/not in this dashboard/i)).toBeInTheDocument();
    expect(get).not.toHaveBeenCalled();
  });

  it('shows runtime events instead of the audit timeline without audit_logs', async () => {
    renderAt('/hosts/agent-b/containers/c9');
    await screen.findAllByText('payments-api');
    screen.getByRole('button', { name: 'Events' }).click();
    expect(await screen.findByText('runtime events for agent-b')).toBeInTheDocument();
    expect(screen.queryByText('audit timeline')).not.toBeInTheDocument();
  });
});
