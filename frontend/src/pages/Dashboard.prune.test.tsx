import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';

const get = vi.fn();
const post = vi.fn();
vi.mock('../services/api', () => ({
  default: { get: (...a: unknown[]) => get(...a), post: (...a: unknown[]) => post(...a) },
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/SettingsContext', () => ({
  useSettings: () => ({ refreshInterval: 600000 }),
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: { id: 'host-1', name: 'prod-1' } }),
}));

const invalidateHost = vi.fn();
vi.mock('../contexts/CacheContext', () => ({
  useCache: () => ({ invalidateHost }),
}));

vi.mock('../components/AddHostModal', () => ({ AddHostModal: () => null }));
vi.mock('../components/dashboard/HistoryPanel', () => ({ HistoryPanel: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({
  ConfirmModal: ({ isOpen, onConfirm }: { isOpen: boolean; onConfirm: () => void }) =>
    isOpen ? <button onClick={onConfirm}>confirm-prune</button> : null,
}));

const { Dashboard } = await import('./Dashboard');

describe('Dashboard system prune refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    get.mockImplementation((url: string) => Promise.resolve({
      data: url === '/agents'
        ? []
        : { name: 'prod-1', host_info: { cpus: 2 }, containers: [], images: [] },
    }));
    post.mockResolvedValue({ data: { containers_space: 0, images_space: 0, volumes_space: 0 } });
  });

  it('invalidates the host cache and refetches the dashboard after a system prune', async () => {
    render(
      <MemoryRouter>
        <Dashboard />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1'));
    const before = get.mock.calls.filter(c => c[0] === '/agents/host-1').length;

    fireEvent.click(screen.getByRole('button', { name: /System Prune/ }));
    fireEvent.click(screen.getByText('confirm-prune'));

    await waitFor(() => expect(post).toHaveBeenCalledWith('/agents/host-1/system/prune'));
    await waitFor(() => expect(invalidateHost).toHaveBeenCalledWith('host-1'));
    await waitFor(() =>
      expect(get.mock.calls.filter(c => c[0] === '/agents/host-1').length).toBeGreaterThan(before));
  });
});
