import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The SIZE column costs a /system/df call (an expensive du/inspect scan on the
// host) and is a paid capability (`volume_sizes`). Community must neither make
// that request nor render the column; entitled plans keep today's behaviour.

const get = vi.fn();

vi.mock('../services/api', () => ({
    default: { get, defaults: { baseURL: '/api/v1' } },
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

vi.mock('../contexts/HostContext', () => ({
    useHost: () => ({ currentHost: { id: 'host-1' } }),
}));

vi.mock('../contexts/TaskContext', () => ({
    useTask: () => ({ startTask: vi.fn(() => ({ update: vi.fn(), done: vi.fn() })) }),
}));

vi.mock('../contexts/CacheContext', () => ({
    useCache: () => ({ getCache: () => null, setCache: vi.fn() }),
}));

// Modals and the file browser are irrelevant to the column assertion and pull
// in headlessui/xterm machinery we do not need in jsdom.
vi.mock('../components/InspectModal', () => ({ InspectModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));
vi.mock('../components/FileBrowser', () => ({ FileBrowser: () => null }));

const features = new Set<string>();

vi.mock('../contexts/LicenseContext', () => ({
    useLicense: () => ({ hasFeature: (f: string) => features.has(f) }),
}));

const { Volumes } = await import('./Volumes');

const volumesPayload = [
    { name: 'pg_data', Driver: 'local', Mountpoint: '/var/lib/docker/volumes/pg_data/_data', CreatedAt: '2025-01-01T00:00:00Z', Scope: 'local' },
];

describe('Volumes size-column entitlement', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        features.clear();
        get.mockImplementation((url: string) =>
            Promise.resolve({ data: url.endsWith('/volumes') ? volumesPayload : { Volumes: [] } }));
    });

    it('renders the SIZE column and fetches /system/df when volume_sizes is granted', async () => {
        features.add('volume_sizes');
        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        expect(screen.getByText('Size')).toBeInTheDocument();
        expect(get).toHaveBeenCalledWith(expect.stringContaining('/system/df'));
    });

    it('drops the SIZE column and skips the /system/df request on Community', async () => {
        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        expect(screen.queryByText('Size')).not.toBeInTheDocument();
        expect(get).not.toHaveBeenCalledWith(expect.stringContaining('/system/df'));
        // The rest of the table is untouched by the gate.
        expect(screen.getByText('Mountpoint')).toBeInTheDocument();
        expect(screen.getByText('Driver')).toBeInTheDocument();
    });
});
