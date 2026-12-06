import { render, screen, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

// The activity KPI cards are initialised to 0 and filled by GET /activities/stats.
// Before this test the page had no loading concept at all, so for the first
// second of every visit it asserted "0 OOM kills / 0 crashes / 0 events" about a
// fleet that might have plenty of each. On a NOC dashboard an unverified zero is
// not a blank - it is a wrong answer, and it is the one people act on.
//
// These tests hang the stats request rather than resolving it immediately, which
// is the only way to observe the pending state at all.

const get = vi.fn();

vi.mock('../services/api', () => ({
    default: { get, defaults: { baseURL: '/api/v1' } },
}));

const hostState: { currentHost: unknown } = { currentHost: { id: 'host-1' } };
vi.mock('../contexts/HostContext', () => ({
    useHost: () => ({ currentHost: hostState.currentHost, hosts: [] }),
}));

// The timeline owns its own loading state and pulls in more machinery than
// these assertions need.
vi.mock('../components/ActivityTimeline', () => ({
    ActivityTimeline: () => null,
}));

const { Activities } = await import('./Activities');

const stats = (over: Partial<{ total_24h: number; oom_kills: number; crashes: number; user_actions: number }> = {}) => ({
    data: { total_24h: 0, oom_kills: 0, crashes: 0, user_actions: 0, ...over },
});

const oomPlaceholder = () => screen.queryByRole('status', { name: /loading oom kill count/i });

describe('Activities first-load state', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        hostState.currentHost = { id: 'host-1' };
    });

    it('placeholders the KPI numbers instead of asserting zeroes', async () => {
        let resolveStats: (v: unknown) => void = () => {};
        get.mockImplementation(() => new Promise(resolve => { resolveStats = resolve; }));

        render(<Activities />);

        // A pending stat must not look like a measured zero.
        expect(screen.getByText('OOM Killed (24h)')).toBeInTheDocument();
        expect(screen.queryByText('0')).not.toBeInTheDocument();
        expect(oomPlaceholder()).toBeInTheDocument();

        resolveStats(stats({ total_24h: 1234, oom_kills: 3, crashes: 2, user_actions: 7 }));

        await waitFor(() => expect(screen.getByText('1,234')).toBeInTheDocument());
        expect(screen.getByText('3')).toBeInTheDocument();
        expect(oomPlaceholder()).not.toBeInTheDocument();
    });

    it('still shows a real zero as a zero once loaded', async () => {
        get.mockImplementation(() => Promise.resolve(stats()));

        render(<Activities />);

        // The point of the test above is not "hide zeros" - a genuinely clean day
        // must still read as clean, or the placeholder is just a new lie.
        await waitFor(() => expect(oomPlaceholder()).not.toBeInTheDocument());
        expect(screen.getAllByText('0').length).toBeGreaterThanOrEqual(3);
    });

    it('re-places the placeholder when the host selection changes', async () => {
        // Switching agents makes the numbers on screen belong to a different
        // host. They are not merely stale, they describe the wrong machine, so
        // the pending state has to come back rather than linger on old values.
        let resolveFirst: (v: unknown) => void = () => {};
        get.mockImplementation(() => new Promise(resolve => { resolveFirst = resolve; }));

        const { rerender } = render(<Activities />);
        resolveFirst(stats({ total_24h: 10, oom_kills: 1 }));
        await waitFor(() => expect(screen.getByText('10')).toBeInTheDocument());

        hostState.currentHost = { id: 'host-2' };
        let resolveSecond: (v: unknown) => void = () => {};
        get.mockImplementation(() => new Promise(resolve => { resolveSecond = resolve; }));
        rerender(<Activities />);

        await waitFor(() => expect(oomPlaceholder()).toBeInTheDocument());

        resolveSecond(stats({ total_24h: 99 }));
        await waitFor(() => expect(screen.getByText('99')).toBeInTheDocument());
        expect(oomPlaceholder()).not.toBeInTheDocument();
    });
});
