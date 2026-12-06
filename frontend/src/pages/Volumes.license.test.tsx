import { render, screen, waitFor, fireEvent } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The SIZE column costs a /system/df call (an expensive du/inspect scan on the
// host) and is a paid capability (`volume_sizes`). Community must neither make
// that request nor render the column; entitled plans keep today's behaviour.
//
// The entitlement is ASYNCHRONOUS: GET /license resolves after mount. The
// original version of this file answered hasFeature() synchronously, which is
// exactly the assumption that let the bug ship - the page decided "no sizes" on
// its first fetch, cached a size-less list under the host's key, and showed
// "N/A" forever on a licensed server. `licenseState` is therefore mutable and a
// test flips it the way the real LicenseContext does.

const get = vi.fn();

vi.mock('../services/api', () => ({
    default: { get, defaults: { baseURL: '/api/v1' } },
    STACK_OP_TIMEOUT: 180000,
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

let store: Record<string, unknown> = {};
const setCache = vi.fn((key: string, data: unknown) => { store[key] = data; });

vi.mock('../contexts/CacheContext', () => ({
    useCache: () => ({ getCache: (key: string) => store[key], setCache, clearCache: vi.fn() }),
}));

// Modals and the file browser are irrelevant to these assertions and pull in
// headlessui/xterm machinery we do not need in jsdom.
vi.mock('../components/InspectModal', () => ({ InspectModal: () => null }));
vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));
vi.mock('../components/FileBrowser', () => ({ FileBrowser: () => null }));

const features = new Set<string>();
const licenseState = { loading: false };

vi.mock('../contexts/LicenseContext', () => ({
    useLicense: () => ({ hasFeature: (f: string) => features.has(f), loading: licenseState.loading }),
}));

const { Volumes } = await import('./Volumes');

const volumesPayload = [
    { name: 'pg_data', driver: 'local', mountpoint: '/var/lib/docker/volumes/pg_data/_data', created_at: '2025-01-01T00:00:00Z', scope: 'local' },
];

// /volumes answers camelCase; /system/df answers with the daemon's own
// PascalCase payload, and UsageData is what carries the size.
const dfWithSize = { Volumes: [{ Name: 'pg_data', UsageData: { Size: 72, RefCount: 0 } }] };

const dfCalls = () => get.mock.calls.filter((c: readonly unknown[]) => String(c[0]).includes('/system/df'));

const route = (dfData: unknown) => (url: string) =>
    Promise.resolve({ data: String(url).includes('/system/df') ? dfData : volumesPayload });

describe('Volumes size-column entitlement', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        store = {};
        features.clear();
        licenseState.loading = false;
        get.mockImplementation(route({ Volumes: [] }));
    });

    it('renders the SIZE column and fetches /system/df when volume_sizes is granted', async () => {
        features.add('volume_sizes');
        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        expect(screen.getByText('Size')).toBeInTheDocument();
        expect(get).toHaveBeenCalledWith(expect.stringContaining('/system/df'), expect.anything());
    });

    it('drops the SIZE column and skips the /system/df request on Community', async () => {
        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        expect(screen.queryByText('Size')).not.toBeInTheDocument();
        expect(dfCalls()).toHaveLength(0);
        // The rest of the table is untouched by the gate.
        expect(screen.getByText('Mountpoint')).toBeInTheDocument();
        expect(screen.getByText('Driver')).toBeInTheDocument();
    });

    it('fills in sizes when the entitlement resolves after the list has loaded', async () => {
        // The regression, end to end: licence still loading at mount, so the
        // first decision must not be permanent.
        licenseState.loading = true;
        get.mockImplementation(route(dfWithSize));

        const { rerender } = render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        // While the entitlement is unknown the scan must not run at all - an
        // unentitled host would pay for a du walk the licence does not allow.
        expect(dfCalls()).toHaveLength(0);
        expect(screen.queryByText('Size')).not.toBeInTheDocument();

        // GET /license lands, exactly as the real context flips these two.
        licenseState.loading = false;
        features.add('volume_sizes');
        rerender(<Volumes />);

        await waitFor(() => expect(screen.getByText('72 B')).toBeInTheDocument());
        expect(screen.queryByText('N/A')).not.toBeInTheDocument();
        expect(dfCalls()).toHaveLength(1);
    });

    it('makes exactly one /system/df call for the whole table', async () => {
        features.add('volume_sizes');
        get.mockImplementation(route(dfWithSize));

        const { rerender } = render(<Volumes />);
        await waitFor(() => expect(screen.getByText('72 B')).toBeInTheDocument());

        // Re-renders that change nothing about the entitlement must not re-scan:
        // df is the most expensive call this page can make.
        rerender(<Volumes />);
        rerender(<Volumes />);
        await waitFor(() => expect(screen.getByText('72 B')).toBeInTheDocument());

        expect(dfCalls()).toHaveLength(1);
    });

    it('sizes a list served from cache', async () => {
        features.add('volume_sizes');
        // A cached entry carries no sizes: sizes are deliberately not cached,
        // being the volatile part of the row.
        store['volumes-host-1'] = [
            { name: 'pg_data', driver: 'local', mountpoint: '/x', created_at: '', scope: 'local' },
        ] as unknown;
        get.mockImplementation(route(dfWithSize));

        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('72 B')).toBeInTheDocument());

        expect(dfCalls()).toHaveLength(1);
    });

    it('still lists volumes when /system/df fails', async () => {
        features.add('volume_sizes');
        get.mockImplementation((url: string) =>
            String(url).includes('/system/df')
                ? Promise.reject({ response: { status: 502, data: { error: 'Failed to contact agent' } } })
                : Promise.resolve({ data: volumesPayload }));

        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        // The column is offered because the plan is entitled, the value is simply
        // unknown, and a slow or wedged df must not blank the whole table.
        expect(screen.getByText('Size')).toBeInTheDocument();
        expect(screen.getByText('N/A')).toBeInTheDocument();
    });

    it('reports a zero-byte volume as 0 B rather than N/A', async () => {
        features.add('volume_sizes');
        get.mockImplementation(route({ Volumes: [{ Name: 'pg_data', UsageData: { Size: 0, RefCount: 0 } }] }));

        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('0 B')).toBeInTheDocument());
        expect(screen.queryByText('N/A')).not.toBeInTheDocument();
    });

    it('shows the size column as pending, not N/A, while the scan runs', async () => {
        // The scan takes seconds against a real host. "N/A" is the wording for a
        // size that cannot be known, so showing it during the scan tells the
        // operator the answer is "unavailable" when the truth is "still working"
        // - and invites a reload that starts a second expensive scan.
        features.add('volume_sizes');
        let resolveDf: (v: unknown) => void = () => {};
        get.mockImplementation((url: string) =>
            String(url).includes('/system/df')
                ? new Promise(resolve => { resolveDf = resolve; })
                : Promise.resolve({ data: volumesPayload }));

        render(<Volumes />);
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        // The row is listed, so the table is usable while the number is pending.
        expect(screen.getByRole('status', { name: /scanning host disk usage/i })).toBeInTheDocument();
        expect(screen.getByText('\u2014')).toBeInTheDocument();
        expect(screen.queryByText('N/A')).not.toBeInTheDocument();

        resolveDf({ data: dfWithSize });
        await waitFor(() => expect(screen.getByText('72 B')).toBeInTheDocument());
        expect(screen.queryByRole('status', { name: /scanning host disk usage/i })).not.toBeInTheDocument();
    });

    it('keeps the rows on screen and marks the table busy when refreshing', async () => {
        features.add('volume_sizes');
        render(<Volumes />);
        // Default mock resolves immediately, so there is a rendered table to refresh.
        await waitFor(() => expect(screen.getByText('pg_data')).toBeInTheDocument());

        // Now make the *next* list call hang and hit Refresh.
        let hang: (v: unknown) => void = () => {};
        get.mockImplementation((url: string) =>
            String(url).includes('/system/df')
                ? Promise.resolve({ data: { Volumes: [] } })
                : new Promise(resolve => { hang = resolve; }));

        fireEvent.click(screen.getByRole('button', { name: /^refresh$/i }));

        // A full skeleton here would destroy the row the operator was reading, so
        // it stays visible while the table reports itself busy.
        expect(screen.getByText('pg_data')).toBeInTheDocument();

        const table = screen.getByRole('table');
        await waitFor(() => expect(table.closest('[aria-busy="true"]')).not.toBeNull());

        hang({ data: volumesPayload });
        await waitFor(() =>
            expect(screen.getByRole('table').closest('[aria-busy="true"]')).toBeNull(),
        );
    });
});
