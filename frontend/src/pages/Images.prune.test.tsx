import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom/vitest';

const get = vi.fn();
const post = vi.fn();
vi.mock('../services/api', () => ({
  default: {
    get: (...a: unknown[]) => get(...a),
    post: (...a: unknown[]) => post(...a),
    delete: vi.fn(),
  },
}));

vi.mock('react-hot-toast', () => ({
  default: { success: vi.fn(), error: vi.fn() },
  toast: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({ currentHost: { id: 'host-1', name: 'prod-1' } }),
}));

vi.mock('../contexts/TaskContext', () => ({
  useTask: () => ({
    startTask: () => ({ update: vi.fn(), done: vi.fn(), appendLog: vi.fn(), setProgress: vi.fn(), complete: vi.fn(), fail: vi.fn() }),
  }),
}));

const invalidateHost = vi.fn();
vi.mock('../contexts/CacheContext', () => ({
  useCache: () => ({ invalidateHost, getCache: () => null, setCache: vi.fn() }),
}));

vi.mock('../layouts/DashboardLayout', () => ({
  useSidebar: () => ({ isCollapsed: false }),
}));

vi.mock('../components/InspectModal', () => ({ InspectModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({
  ConfirmModal: ({ isOpen, onConfirm }: { isOpen: boolean; onConfirm: () => void }) =>
    isOpen ? <button onClick={onConfirm}>confirm-prune</button> : null,
}));

const { Images } = await import('./Images');

describe('Images prune refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    get.mockResolvedValue({ data: [] });
    post.mockResolvedValue({ data: { images_deleted: [], space_reclaimed: 0 } });
  });

  it('invalidates the host cache and refetches the image list after a prune', async () => {
    render(
      <MemoryRouter>
        <Images />
      </MemoryRouter>,
    );
    await waitFor(() => expect(get).toHaveBeenCalledWith('/agents/host-1/images'));
    const before = get.mock.calls.filter(c => c[0] === '/agents/host-1/images').length;

    fireEvent.click(screen.getByRole('button', { name: /Prune Unused/ }));
    fireEvent.click(screen.getByText('confirm-prune'));

    await waitFor(() => expect(post).toHaveBeenCalledWith('/agents/host-1/images/prune?all=true'));
    await waitFor(() => expect(invalidateHost).toHaveBeenCalledWith('host-1'));
    await waitFor(() =>
      expect(get.mock.calls.filter(c => c[0] === '/agents/host-1/images').length).toBeGreaterThan(before));
  });
});
