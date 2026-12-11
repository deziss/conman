import { render, screen, waitFor, within, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';
import { scopeSummaries, HOST_A, HOST_B } from '../test/workloadFixtures';

const get = vi.fn();

vi.mock('../services/api', () => ({
  default: { get, defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ hosts: [HOST_A, HOST_B], currentHost: HOST_A }),
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: (f: string) => f === 'workloads' }),
}));

const { Namespaces } = await import('./Namespaces');

const renderPage = (url = '/namespaces') =>
  render(
    <MemoryRouter initialEntries={[url]}>
      <Namespaces />
    </MemoryRouter>,
  );

describe('Namespaces list', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    get.mockResolvedValue({ data: { scopes: scopeSummaries } });
  });

  it('fetches the scope list and renders one group per kind present', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    expect(get).toHaveBeenCalledWith('/scopes');

    const table = screen.getByRole('table');
    expect(within(table).getByText('Kubernetes')).toBeInTheDocument();
    expect(within(table).getByText('Compose')).toBeInTheDocument();
    expect(within(table).getByText('Standalone')).toBeInTheDocument();
    // Kinds with no scopes are not rendered as empty groups.
    expect(within(table).queryByText('Swarm')).not.toBeInTheDocument();
  });

  it('groups in plan order: Kubernetes before Compose before Standalone', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    const groupLabels = screen
      .getAllByRole("rowgroup")
      .map((g) => (g.querySelector('th[scope="rowgroup"]')?.textContent ?? "").replace(/\d+$/, "").trim())
      .filter(Boolean);
    expect(groupLabels).toEqual(["Kubernetes", "Compose", "Standalone"]);
  });

  it('shows cluster, running/total, CrashLoop, OOMs and a stale marker for a stale snapshot', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    const row = screen.getByRole('link', { name: 'payments' }).closest('tr') as HTMLElement;
    expect(within(row).getByText('prod')).toBeInTheDocument();
    expect(within(row).getByText('2/3')).toBeInTheDocument();
    expect(within(row).getByText('CrashLoop')).toBeInTheDocument();

    const stale = screen.getByRole('link', { name: 'shop' }).closest('tr') as HTMLElement;
    expect(within(stale).getByText('stale')).toBeInTheDocument();
    expect(within(row).queryByText('stale')).not.toBeInTheDocument();
  });

  it('links each name to the namespace detail route with an encoded key', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    expect(screen.getByRole('link', { name: 'payments' })).toHaveAttribute(
      'href',
      '/namespaces/view?key=k8s%2Fprod%2Fpayments',
    );
  });

  it('filters by kind', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Kind'), { target: { value: 'compose' } });
    expect(screen.getByText('shop')).toBeInTheDocument();
    expect(screen.queryByText('payments')).not.toBeInTheDocument();
  });

  it('filters by host', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Host'), { target: { value: 'agent-b' } });
    expect(screen.getByText('shop')).toBeInTheDocument();
    expect(screen.getByText('node-b standalone')).toBeInTheDocument();
    expect(screen.queryByText('payments')).not.toBeInTheDocument();
  });

  it('searches by name and offers a way to clear the filters', async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText('payments')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Search namespaces'), { target: { value: 'zzz' } });
    expect(screen.getByText('No namespaces match these filters.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
    expect(screen.getByText('payments')).toBeInTheDocument();
  });

  it('reads initial filters from the URL', async () => {
    renderPage('/namespaces?kind=standalone');
    await waitFor(() => expect(screen.getByText('node-b standalone')).toBeInTheDocument());
    expect(screen.queryByText('payments')).not.toBeInTheDocument();
  });
});
