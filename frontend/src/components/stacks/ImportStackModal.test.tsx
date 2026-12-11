import { render, screen, fireEvent, waitFor, act } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';

const post = vi.fn();

vi.mock('../../services/api', () => ({
    default: { get: vi.fn(), post: (...args: unknown[]) => post(...args) },
    STACK_OP_TIMEOUT: 180000,
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

// The modal asks the host's compose.apply capability; a host that reports
// nothing is treated as supported, which is what these tests exercise.
vi.mock('../../contexts/HostContext', () => ({
    useHost: () => ({ hosts: [{ id: 'h1' }], currentHost: { id: 'h1' } }),
}));

const { ImportStackModal } = await import('./ImportStackModal');

/** A source with a base compose file plus two overrides — the case the UI used to drop. */
const previewResponse = (expiresIn = 1800) => ({
    data: {
        import_id: 'imp_1',
        expires_in: expiresIn,
        preview: {
            source_kind: 'directory',
            suggested_name: 'my-app',
            compose_candidates: ['docker-compose.yml', 'docker-compose.override.yml', 'deploy/prod.yml'],
            base_file: 'docker-compose.yml',
            files: [{ path: 'docker-compose.yml', size: 128 }],
            total_bytes: 128,
            services: ['web'],
            warnings: [],
        },
    },
});

const commitBody = () => post.mock.calls.find(([url]) => String(url).endsWith('/import/commit'))?.[1];

// Before a preview exists the "Preview import" action is rendered twice (once
// in the body, once in the footer); the footer copy is the last one.
const previewButton = () => {
    const all = screen.getAllByRole('button', { name: /^preview import$/i });
    return all[all.length - 1];
};

// `waitFor` cannot drive its own timers while vitest fake timers are active, so
// the expiry tests flush the pending preview promise by hand instead.
const flush = async () => {
    await act(async () => {
        for (let i = 0; i < 8; i += 1) await Promise.resolve();
    });
};

/** Drives the modal to the preview stage through the (cheapest) directory source. */
async function stagePreview(response = previewResponse(), useFlush = false) {
    post.mockResolvedValueOnce(response);
    fireEvent.click(screen.getByRole('button', { name: /folder on host/i }));
    fireEvent.change(screen.getByPlaceholderText('/opt/stacks/my-app'), { target: { value: '/srv/app' } });
    fireEvent.click(previewButton());
    if (useFlush) await flush();
    else await waitFor(() => expect(screen.getByText('my-app')).toBeInTheDocument());
}

// Clicking the input directly: jsdom forwards a click on an input nested inside
// its own label a second time, so clicking the label would cancel the toggle.
const setOverride = (index: number, on: boolean) => {
    const box = screen.getAllByRole('checkbox')[index] as HTMLInputElement;
    if (box.checked !== on) fireEvent.click(box);
};

describe('ImportStackModal compose override selection', () => {
    beforeEach(() => {
        post.mockReset();
    });

    it('sends every remaining compose candidate as extra_compose_files, in candidate order', async () => {
        render(<ImportStackModal isOpen hostId="h1" onClose={() => {}} />);
        await stagePreview();

        expect(screen.getByRole('checkbox', { name: /docker-compose\.override\.yml/ })).toBeChecked();
        expect(screen.getByRole('checkbox', { name: /deploy\/prod\.yml/ })).toBeChecked();

        fireEvent.click(screen.getByRole('button', { name: /^import stack$/i }));
        await waitFor(() => expect(commitBody()).toBeTruthy());

        expect(commitBody()).toMatchObject({
            import_id: 'imp_1',
            compose_file: 'docker-compose.yml',
            extra_compose_files: ['docker-compose.override.yml', 'deploy/prod.yml'],
            include_env: false,
            replace: false,
        });
    });

    it('drops deselected overrides and omits the key entirely when nothing is left', async () => {
        render(<ImportStackModal isOpen hostId="h1" onClose={() => {}} />);
        await stagePreview();

        setOverride(0, false);
        setOverride(1, false);
        expect(screen.getByRole('checkbox', { name: /docker-compose\.override\.yml/ })).not.toBeChecked();
        expect(screen.getByRole('checkbox', { name: /deploy\/prod\.yml/ })).not.toBeChecked();

        fireEvent.click(screen.getByRole('button', { name: /^import stack$/i }));
        await waitFor(() => expect(commitBody()).toBeTruthy());

        expect(commitBody()).not.toHaveProperty('extra_compose_files');
    });

    it('orders the overrides by the candidate list when the base file changes', async () => {
        render(<ImportStackModal isOpen hostId="h1" onClose={() => {}} />);
        await stagePreview();

        fireEvent.change(screen.getByRole('combobox'), { target: { value: 'deploy/prod.yml' } });

        fireEvent.click(screen.getByRole('button', { name: /^import stack$/i }));
        await waitFor(() => expect(commitBody()).toBeTruthy());

        // The previous base becomes the first override: merge order follows the
        // candidate list, not the order the operator clicked in.
        expect(commitBody().extra_compose_files).toEqual(['docker-compose.yml', 'docker-compose.override.yml']);
    });
});

describe('ImportStackModal preview expiry', () => {
    beforeEach(() => {
        post.mockReset();
        vi.useFakeTimers();
    });

    afterEach(() => {
        vi.useRealTimers();
    });

    it('counts the staged preview down and switches to a re-preview action when it lapses', async () => {
        render(<ImportStackModal isOpen hostId="h1" onClose={() => {}} />);
        await stagePreview(previewResponse(120), true);

        expect(screen.getByRole('timer')).toHaveTextContent(/^2:00$/);
        expect(screen.getByRole('button', { name: /^import stack$/i })).toBeEnabled();

        await act(async () => {
            await vi.advanceTimersByTimeAsync(1000);
        });
        expect(screen.getByRole('timer')).toHaveTextContent(/^1:59$/);

        await act(async () => {
            await vi.advanceTimersByTimeAsync(120_000);
        });

        expect(screen.queryByRole('timer')).toBeNull();
        expect(screen.getByText(/preview expired/i)).toBeInTheDocument();
        expect(screen.getByRole('button', { name: /re-run preview/i })).toBeEnabled();
        expect(screen.queryByRole('button', { name: /^import stack$/i })).toBeNull();
    });

    it('turns a 410 from the commit into the same recoverable expired state', async () => {
        render(<ImportStackModal isOpen hostId="h1" onClose={() => {}} />);
        await stagePreview(undefined, true);

        post.mockRejectedValueOnce({
            response: { status: 410, data: 'This preview has expired or was already used; run the preview again' },
        });
        fireEvent.click(screen.getByRole('button', { name: /^import stack$/i }));
        await flush();

        expect(screen.getByText(/preview expired/i)).toBeInTheDocument();
        expect(screen.getByText(/This preview has expired or was already used/i)).toBeInTheDocument();
        expect(screen.getByRole('button', { name: /re-run preview/i })).toBeEnabled();
    });
});
