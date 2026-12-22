import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';

const get = vi.fn();
const post = vi.fn();
vi.mock('../services/api', () => ({
  default: { get: (...a: unknown[]) => get(...a), post: (...a: unknown[]) => post(...a) },
}));

const success = vi.fn();
const error = vi.fn();
vi.mock('react-hot-toast', () => ({
  default: { success: (...a: unknown[]) => success(...a), error: (...a: unknown[]) => error(...a) },
}));

vi.mock('../contexts/SettingsContext', () => ({
  useSettings: () => ({ refreshInterval: 600000 }),
}));

// buildcache.prune capability is toggled per test so both the supported and the
// hidden path can be exercised.
let caps: Record<string, { supported: boolean; reason?: string }> | undefined;
vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({
    currentHost: { id: 'host-1', name: 'prod-1', host_info: { cpus: 2, capabilities: caps } },
  }),
}));

const invalidateHost = vi.fn();
vi.mock('../contexts/CacheContext', () => ({
  useCache: () => ({ invalidateHost }),
}));

vi.mock('../components/AddHostModal', () => ({ AddHostModal: () => null }));
vi.mock('../components/dashboard/HistoryPanel', () => ({ HistoryPanel: () => null }));
// Title-aware so the build-cache confirm is distinguishable from the prune one.
vi.mock('../components/ui/ConfirmModal', () => ({
  ConfirmModal: ({ isOpen, onConfirm, title }: { isOpen: boolean; onConfirm: () => void; title: string }) =>
    isOpen ? <button onClick={onConfirm}>confirm::{title}</button> : null,
}));

const { Dashboard } = await import('./Dashboard');

const hostFetch = () =>
  get.mockImplementation((url: string) =>
    Promise.resolve({
      data:
        url === '/agents'
          ? []
          : { name: 'prod-1', host_info: { cpus: 2, capabilities: caps }, containers: [], images: [] },
    }),
  );

describe('Dashboard clear build cache', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    caps = undefined;
    hostFetch();
    post.mockResolvedValue({ data: { caches_deleted: ['a', 'b'], space_reclaimed: 2097152 } });
  });

  it('posts the build-cache prune and reports reclaimed MiB', async () => {
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));

    fireEvent.click(screen.getByRole('button', { name: /Clear Build Cache/ }));
    fireEvent.click(screen.getByText('confirm::Clear Build Cache'));

    await waitFor(() => expect(post).toHaveBeenCalledWith('/agents/host-1/system/build-cache/prune'));
    await waitFor(() => expect(invalidateHost).toHaveBeenCalledWith('host-1'));
    await waitFor(() => expect(success).toHaveBeenCalledWith(expect.stringContaining('2.0 MB')));
  });

  it('disables the action and shows the reason when buildcache.prune is unsupported', async () => {
    caps = { 'buildcache.prune': { supported: false, reason: 'containerd has no cache store' } };
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));
    // Present but disabled with the runtime's reason as the tooltip.
    const btn = screen.getByRole('button', { name: /Clear Build Cache/ });
    expect(btn).toBeDisabled();
    expect(btn).toHaveAttribute('title', 'containerd has no cache store');
  });
});
