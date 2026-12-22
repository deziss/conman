import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';

vi.mock('../services/api', () => ({
  default: { get: vi.fn(), post: vi.fn(), put: vi.fn(), delete: vi.fn() },
  getApiErrorMessage: (err: unknown) => (err instanceof Error ? err.message : String(err)),
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ plan: 'pro', tier: 'pro', hasFeature: () => true, loading: false }),
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({
    hosts: [{ id: 'host-1', name: 'agent-1' }],
    hostsLoading: false,
    currentHost: { id: 'host-1', name: 'agent-1' },
    setCurrentHost: vi.fn(),
  }),
}));

// Both panels open a WebSocket on mount, which jsdom cannot serve.
vi.mock('../components/workloads/ScopeLogViewer', () => ({
  ScopeLogViewer: ({ filter }: { filter: { workload?: string } }) => <p>logs-panel:{filter.workload ?? 'scope'}</p>,
}));
vi.mock('../components/workloads/ScopeEventTimeline', () => ({
  ScopeEventTimeline: () => <p>events-panel</p>,
}));

import api from '../services/api';
import { NamespaceDetails } from './NamespaceDetails';

const get = vi.mocked(api.get);

const scope = {
  key: 'compose/containerd-agent/conman-dev',
  kind: 'compose' as const,
  cluster: '',
  name: 'conman-dev',
  hosts: [{ id: 'host-1', name: 'agent-1' }],
  containers: { running: 1, total: 1 },
  pods: 0,
  workloads: 1,
  restarts_1h: 0,
  ooms_1h: 0,
  crashloop: false,
  last_event_at: '2026-01-01T12:00:00Z',
  fresh: true,
};

const workload = {
  name: 'api',
  kind: 'compose_service',
  inferred: true,
  owner_kind: 'compose',
  desired: 1,
  running: 1,
  pods: [],
  containers: [
    {
      id: 'c-1', name: 'conman-dev-api-1', host_id: 'host-1', host_name: 'agent-1',
      state: 'running', status: 'Up 2 hours', image: 'api:v1', restart_count: 0,
      namespace: 'conman-dev', ownership: null, crashloop: false,
    },
  ],
};

const renderAt = (search = '?key=compose%2Fcontainerd-agent%2Fconman-dev') =>
  render(
    <MemoryRouter initialEntries={[`/namespaces/view${search}`]}>
      <Routes>
        <Route path="/namespaces/view" element={<NamespaceDetails />} />
      </Routes>
    </MemoryRouter>,
  );

const detailFor = (workloads: unknown[]) => ({ scope, workloads });
const routeDetail = (workloads: unknown[]) =>
  get.mockImplementation((url: string) =>
    Promise.resolve({ data: url === '/scopes/detail' ? detailFor(workloads) : {} }),
  );

const tablist = () => screen.getByRole('tablist');
const tabs = () => within(tablist()).getAllByRole('tab');
const TAB_LABELS = ['Overview', 'Workloads', 'Logs', 'Events'];

describe('NamespaceDetails tabs', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    routeDetail([workload]);
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('renders a labelled tablist whose tabs drive one labelled panel', async () => {
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    expect(tabs().map((t) => t.textContent)).toEqual(TAB_LABELS);
    expect(tabs().map((t) => t.getAttribute('aria-selected'))).toEqual(['true', 'false', 'false', 'false']);
    // Roving tabindex: the whole tablist is one stop in the tab order.
    expect(tabs().map((t) => t.getAttribute('tabindex'))).toEqual(['0', '-1', '-1', '-1']);

    const panel = screen.getByRole('tabpanel');
    expect(panel).toHaveAttribute('aria-labelledby', 'ns-tab-overview');
    expect(tabs()[0]).toHaveAttribute('aria-controls', panel.id);
    // The overview shows real fetched data, not an empty placeholder.
    expect(within(panel).getByText('agent-1')).toBeInTheDocument();
    expect(within(panel).getByText('1/1')).toBeInTheDocument();
    expect(within(panel).getByText('1 container')).toBeInTheDocument();
  });

  it('arrow keys move both the selection and the focus', async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    tabs()[0].focus();
    await user.keyboard('{ArrowRight}');
    expect(tabs()[1]).toHaveAttribute('aria-selected', 'true');
    expect(tabs()[1]).toHaveFocus();
    expect(screen.getByRole('tabpanel')).toHaveAttribute('aria-labelledby', 'ns-tab-workloads');

    await user.keyboard('{ArrowLeft}');
    expect(tabs()[0]).toHaveAttribute('aria-selected', 'true');
    expect(tabs()[0]).toHaveFocus();

    await user.keyboard('{End}');
    expect(tabs()[3]).toHaveAttribute('aria-selected', 'true');
    expect(tabs()[3]).toHaveFocus();

    await user.keyboard('{Home}');
    expect(tabs()[0]).toHaveAttribute('aria-selected', 'true');
    expect(tabs()[0]).toHaveFocus();
  });

  it('every tab renders a real panel, including the log and event views', async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    await user.click(within(tablist()).getByRole('tab', { name: 'Workloads' }));
    expect(await screen.findByText('api')).toBeInTheDocument();
    expect(await screen.findByText('conman-dev-api-1')).toBeInTheDocument();

    await user.click(within(tablist()).getByRole('tab', { name: 'Logs' }));
    expect(await screen.findByText('logs-panel:scope'));
    expect(screen.queryByText('conman-dev-api-1')).toBeNull();

    await user.click(within(tablist()).getByRole('tab', { name: 'Events' }));
    expect(await screen.findByText('events-panel'));
  });

  it('says so when the scope has no workloads', async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    routeDetail([]);
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    await user.click(within(tablist()).getByRole('tab', { name: 'Workloads' }));
    expect(await screen.findByText('No workloads in this scope yet.')).toBeInTheDocument();
  });

  it('says so when no host reports the scope', async () => {
    get.mockImplementation((url: string) =>
      Promise.resolve({
        data: url === '/scopes/detail'
          ? { scope: { ...scope, hosts: [], last_event_at: null }, workloads: [workload] }
          : {},
      }),
    );
    renderAt();
    const panel = await screen.findByRole('tabpanel');
    expect(await within(panel).findByText('No hosts report this scope.')).toBeInTheDocument();
  });

  it('reports a refresh failure without losing the loaded data', async () => {
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    get.mockImplementation(() => Promise.reject(new Error('agent unreachable')));
    await vi.advanceTimersByTimeAsync(10_000);

    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(/Refresh failed, showing the last data received/));
    expect(screen.getByText('1 container')).toBeInTheDocument();
  });

  it('explains itself when the deep link carries no key, and links back to the list', async () => {
    renderAt('');
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('Namespace');
    expect(screen.getByText('No namespace selected.')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /Back to Namespaces/i })).toHaveAttribute('href', '/namespaces');
    expect(screen.queryByRole('tablist')).toBeNull();
  });

  it('links back to the namespace list once loaded and keeps one h1', async () => {
    renderAt();
    await screen.findByRole('heading', { level: 1, name: 'conman-dev' });

    expect(screen.getByRole('link', { name: /^Namespaces$/ })).toHaveAttribute('href', '/namespaces');
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1);
    expect(get).toHaveBeenCalledWith('/scopes/detail', { params: { key: 'compose/containerd-agent/conman-dev' } });
  });
});
