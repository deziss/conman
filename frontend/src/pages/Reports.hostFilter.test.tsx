import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import '@testing-library/jest-dom/vitest';

const hostState = vi.hoisted(() => ({
  currentHost: null as { id: string; name: string } | null,
  hosts: [] as { id: string; name: string; status: string }[],
  setCurrentHost: vi.fn(),
  listeners: new Set<() => void>(),
}));

vi.mock('../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: () => true, license: { plan: 'enterprise', features: [] } }),
}));

/**
 * `setCurrentHost` has to actually change the selection, as the real context
 * does — a bare spy would let the page be broken (select never follows the
 * chosen agent) and still pass.
 */
vi.mock('../contexts/HostContext', async () => {
  const { useSyncExternalStore } = await import('react');
  return {
    useHost: () => ({
      currentHost: useSyncExternalStore(
        (onChange) => {
          hostState.listeners.add(onChange);
          return () => hostState.listeners.delete(onChange);
        },
        () => hostState.currentHost,
      ),
      hosts: hostState.hosts,
      setCurrentHost: (host: { id: string; name: string }) => {
        hostState.setCurrentHost(host);
        hostState.currentHost = host;
        hostState.listeners.forEach((onChange) => onChange());
      },
    }),
  };
});

// Reports is a thin shell over the three report components; those have their own
// coverage. Stubbing them keeps this file about host selection.
vi.mock('../components/reports/ImagesReport', () => ({ ImagesReport: () => <p>images report body</p> }));
vi.mock('../components/reports/ContainersReport', () => ({ ContainersReport: () => <p>containers report body</p> }));
vi.mock('../components/reports/VolumesReport', () => ({ VolumesReport: () => <p>volumes report body</p> }));

const { Reports } = await import('./Reports');

const renderPage = () =>
  render(
    <MemoryRouter>
      <Reports />
    </MemoryRouter>,
  );

/**
 * Reports are host-scoped (`/agents/{id}/reports/...`), so with no host selected
 * the page used to be a dead end: a sentence and nothing to click.
 */
describe('Reports host selection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    hostState.currentHost = null;
    hostState.hosts = [];
  });

  it('labels the host filter and points it at the current selection', async () => {
    hostState.currentHost = { id: 'agent-2', name: 'worker-b' };
    hostState.hosts = [
      { id: 'agent-1', name: 'worker-a', status: 'online' },
      { id: 'agent-2', name: 'worker-b', status: 'online' },
    ];
    renderPage();

    const select = await screen.findByLabelText('Host');
    expect(select).toHaveValue('agent-2');
    expect(select).toHaveDisplayValue(['worker-b']);
  });

  it('switching host re-points the reports at the other agent', async () => {
    const user = userEvent.setup();
    hostState.currentHost = { id: 'agent-1', name: 'worker-a' };
    hostState.hosts = [
      { id: 'agent-1', name: 'worker-a', status: 'online' },
      { id: 'agent-2', name: 'worker-b', status: 'online' },
    ];
    renderPage();

    const select = await screen.findByLabelText('Host');
    await user.selectOptions(select, 'agent-2');

    await waitFor(() => expect(hostState.setCurrentHost).toHaveBeenCalledWith(hostState.hosts[1]));
    expect(select).toHaveValue('agent-2');
  });

  it('explains how to pick a host when one exists but none is selected', async () => {
    hostState.hosts = [{ id: 'agent-1', name: 'worker-a', status: 'online' }];
    renderPage();

    expect(await screen.findByText('Pick a host to build its report')).toBeInTheDocument();
    expect(screen.getByText(/Reports cover one host at a time/)).toBeInTheDocument();
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(screen.getByLabelText('Host')).toBeInTheDocument();
  });

  it('tells the operator to connect a host when there are none', async () => {
    renderPage();

    expect(await screen.findByText(/No containerd hosts connected/)).toBeInTheDocument();
    expect(screen.queryByLabelText('Host')).not.toBeInTheDocument();
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
  });

  it('names the tablist so the three report sections are announceable', async () => {
    hostState.currentHost = { id: 'agent-1', name: 'worker-a' };
    hostState.hosts = [{ id: 'agent-1', name: 'worker-a', status: 'online' }];
    renderPage();

    await waitFor(() => expect(screen.getByRole('tablist', { name: /report sections/i })).toBeInTheDocument());
    expect(screen.getByRole('tab', { name: 'Images' })).toBeInTheDocument();
  });
});
