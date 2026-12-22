import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

/**
 * Contract tests for the image detail route.
 *
 * These exist because `/images/<digest>` used to render a bare "Failed to Load Image
 * Details" wall whose only escape was `window.location.reload()`, with no accessible
 * names on any control and no honest statement of what the runtime does not publish.
 * The assertions below fail against that implementation.
 */

const get = vi.fn();
const post = vi.fn();
const del = vi.fn();

vi.mock('../services/api', () => ({
    default: { get, post, delete: del, defaults: { baseURL: '/api/v1' } },
    getApiErrorMessage: (err: unknown, fallback: string) => {
        const data = (err as { response?: { data?: { error?: string } } })?.response?.data;
        return data?.error ?? fallback;
    },
}));

const hostState = { currentHost: { id: 'containerd-agent' } as { id: string } | null };

vi.mock('../contexts/HostContext', () => ({
    useHost: () => ({ hosts: [], currentHost: hostState.currentHost, loading: false }),
}));

const settingsState = { trivySecurityEnabled: false, updateSettings: vi.fn() };

vi.mock('../contexts/SettingsContext', () => ({
    useSettings: () => settingsState,
}));

vi.mock('../lib/containerActions', () => ({
    useHostCapability: () => ({ supported: true }),
}));

vi.mock('../components/ui/ConfirmModal', () => ({ ConfirmModal: () => null }));

const toast = Object.assign(vi.fn(), { success: vi.fn(), error: vi.fn() });
vi.mock('react-hot-toast', () => ({ default: toast }));

const { ImageDetailsPage } = await import('./ImageDetailsPage');

const IMAGE_ID = 'sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc';

/** Exactly what the deployed agent returns: only these four fields are non-empty. */
const inspectPayload = {
    Id: IMAGE_ID,
    RepoTags: ['docker.io/library/alpine:3.20'],
    RepoDigests: ['docker.io/library/alpine@sha256:d9e8'],
    Size: 3641182,
    Parent: '',
    Comment: '',
    Architecture: '',
    Os: '',
    Config: null,
    Created: 0,
};

const listPayload = [
    {
        id: IMAGE_ID,
        repo_tags: ['docker.io/library/alpine:3.20'],
        repo_digests: ['docker.io/library/alpine@sha256:d9e8'],
        created: 0,
        size: 3641182,
        virtual_size: 0,
        containers: 0,
        status: 'unused',
        update_available: false,
    },
];

const happyPaths = () =>
    get.mockImplementation((url: string) => {
        if (url === `/agents/containerd-agent/images/${encodeURIComponent(IMAGE_ID)}`) {
            return Promise.resolve({ data: inspectPayload });
        }
        if (url === '/agents/containerd-agent/images') {
            return Promise.resolve({ data: listPayload });
        }
        if (url === '/agents/containerd-agent/containers') {
            return Promise.resolve({
                data: [
                    {
                        id: 'abc123',
                        name: 'edge-proxy',
                        image: 'docker.io/library/alpine:3.20',
                        image_id: IMAGE_ID,
                        state: 'running',
                    },
                ],
            });
        }
        return Promise.resolve({ data: null });
    });

const renderRoute = () =>
    render(
        <MemoryRouter initialEntries={[`/images/${encodeURIComponent(IMAGE_ID)}`]}>
            <Routes>
                <Route path="/images/:id" element={<ImageDetailsPage />} />
            </Routes>
        </MemoryRouter>,
    );

describe('ImageDetailsPage', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        hostState.currentHost = { id: 'containerd-agent' };
        settingsState.trivySecurityEnabled = false;
        happyPaths();
    });

    it('asks the agent for the single image using an encoded reference', async () => {
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        expect(get).toHaveBeenCalledWith(`/agents/containerd-agent/images/${encodeURIComponent(IMAGE_ID)}`);
        // The dead docker daemon endpoints must never be called again.
        expect(get.mock.calls.map((c) => String(c[0]))).not.toContainEqual(expect.stringMatching(/^\/docker/));
    });

    it('renders one page-title h1 with the name, tag and digest in separate elements', async () => {
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        const headings = screen.getAllByRole('heading', { level: 1 });
        expect(headings).toHaveLength(1);
        const h1 = headings[0];
        expect(h1).toHaveClass('page-title');
        expect(h1.textContent).toBe('docker.io/library/alpine');
        // The tag is its own element, and the digest is not glued onto the name.
        expect(screen.getByText('3.20')).toBeInTheDocument();
        expect(h1.textContent).not.toContain('sha256:');
        const digest = screen.getByText(IMAGE_ID);
        expect(digest.tagName).toBe('CODE');
    });

    it('gives the digest a copy control that never rejects when the clipboard is blocked', async () => {
        // jsdom ships neither navigator.clipboard nor document.execCommand: the page
        // must degrade to a message instead of throwing NotAllowedError.
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        const copy = screen.getByRole('button', { name: 'Copy image digest' });
        await userEvent.click(copy);
        await waitFor(() => expect(toast.error).toHaveBeenCalled());
        expect(toast.error.mock.calls[0][0]).toMatch(/could not copy/i);
    });

    it('names every icon-only control', async () => {
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        for (const name of [/^Copy image digest$/, /^Copy repository tag/, /^Copy repository digest/]) {
            expect(screen.getAllByRole('button', { name }).length).toBeGreaterThan(0);
        }
        const anonymous = screen
            .getAllByRole('button')
            .filter((button) => !button.textContent?.trim())
            .filter((button) => !button.getAttribute('aria-label'));
        expect(anonymous).toHaveLength(0);
    });

    it('shows the fields the API really returns and labels sections', async () => {
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        // 3641182 bytes -> formatFileSize gives 3.5 MB.
        expect(screen.getByText(/3\.5 MB/)).toBeInTheDocument();
        expect(screen.getByRole('region', { name: 'Image summary' })).toBeInTheDocument();
        expect(screen.getByRole('region', { name: 'Repository references' })).toBeInTheDocument();
        expect(screen.getByRole('region', { name: 'Containers using this image' })).toBeInTheDocument();
        const refs = screen.getByRole('table', { name: /every reference that resolves/i });
        expect(within(refs).getByText('docker.io/library/alpine:3.20')).toBeInTheDocument();
        const users = screen.getByRole('table', { name: /containers whose image resolves/i });
        expect(within(users).getByText('edge-proxy')).toBeInTheDocument();
    });

    it('states plainly which details this runtime does not publish instead of inventing them', async () => {
        renderRoute();
        await screen.findByRole('heading', { level: 1 });
        // created: 0 must never become a 1970 date.
        expect(screen.queryByText(/1970/)).not.toBeInTheDocument();
        expect(screen.getByText(/not reported by this runtime — the agent publishes no image creation/i)).toBeInTheDocument();
        const unavailable = screen.getByRole('region', { name: 'Not reported by this runtime' });
        expect(within(unavailable).getByText('Architecture')).toBeInTheDocument();
        expect(within(unavailable).getByText(/null config/i)).toBeInTheDocument();
    });

    it('keeps the underlying reason on failure and retries in state, not by reloading', async () => {
        const reload = vi.fn();
        // If the page reloads the document, jsdom throws "Not implemented: navigation".
        Object.defineProperty(window, 'location', {
            configurable: true,
            value: { ...window.location, reload },
        });
        get.mockImplementation((url: string) =>
            url.endsWith('/containers')
                ? Promise.resolve({ data: [] })
                : Promise.reject({ response: { status: 500, data: { error: 'Failed to fetch image details' } } }),
        );
        renderRoute();
        expect(await screen.findByText('Failed to fetch image details')).toBeInTheDocument();
        expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1);
        expect(reload).not.toHaveBeenCalled();

        happyPaths();
        await userEvent.click(screen.getByRole('button', { name: 'Try again' }));
        expect(await screen.findByText(/3\.5 MB/)).toBeInTheDocument();
        expect(reload).not.toHaveBeenCalled();
    });

    it('reports a real not-found instead of rendering nothing', async () => {
        get.mockImplementation((url: string) => {
            if (url.endsWith('/containers')) return Promise.resolve({ data: [] });
            if (url === '/agents/containerd-agent/images') return Promise.resolve({ data: [] });
            return Promise.reject({ response: { status: 404, data: { error: 'image not found' } } });
        });
        renderRoute();
        expect(await screen.findByText('Image not found')).toBeInTheDocument();
        expect(screen.getByRole('button', { name: 'Check again' })).toBeInTheDocument();
    });

    it('says so when no host is selected', async () => {
        hostState.currentHost = null;
        renderRoute();
        expect(await screen.findByText(/no host is selected/i)).toBeInTheDocument();
        expect(get).not.toHaveBeenCalled();
    });
});
