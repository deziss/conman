import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

const get = vi.fn();
const post = vi.fn();

vi.mock('../../services/api', () => ({
    default: { get: (...args: unknown[]) => get(...args), post: (...args: unknown[]) => post(...args) },
    STACK_OP_TIMEOUT: 180000,
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

const { ExportStackModal } = await import('./ExportStackModal');

const summaryPayload = {
    data: { files: ['docker-compose.yml'], total_bytes: 128, env_included: false, env_keys: [] },
};

const gitBody = () => post.mock.calls.find(([url]) => String(url).endsWith('/export/git'))?.[1];

const repoUrl = /conman-stacks/;

// The tab and the footer action share a label ("Download zip" / "Push to git");
// the footer action is the last one in the document.
const actionButton = (name: RegExp | string) => {
    const matches = screen.getAllByRole('button', { name });
    return matches[matches.length - 1];
};

async function openGitTab() {
    fireEvent.click(screen.getAllByRole('button', { name: /push to git/i })[0]);
    await waitFor(() => expect(screen.getByPlaceholderText(repoUrl)).toBeInTheDocument());
}

describe('ExportStackModal git identity', () => {
    beforeEach(() => {
        get.mockReset();
        post.mockReset();
        get.mockResolvedValue(summaryPayload);
        post.mockResolvedValue({ data: { status: 'pushed', commit: '0123456789abcdef' } });
    });

    it('omits author and email entirely when both are left blank', async () => {
        render(<ExportStackModal isOpen hostId="h1" stackName="api" onClose={() => {}} />);
        await openGitTab();

        fireEvent.change(screen.getByPlaceholderText(repoUrl), { target: { value: 'https://example.com/r.git' } });
        fireEvent.click(actionButton(/^push to git$/i));

        await waitFor(() => expect(gitBody()).toBeTruthy());
        // Empty strings would overwrite the agent's default identity.
        expect(gitBody()).not.toHaveProperty('author');
        expect(gitBody()).not.toHaveProperty('email');
        expect(gitBody()).toMatchObject({ url: 'https://example.com/r.git', ref: 'main' });
    });

    it('sends the trimmed author and email once they are filled in', async () => {
        render(<ExportStackModal isOpen hostId="h1" stackName="api" onClose={() => {}} />);
        await openGitTab();

        fireEvent.change(screen.getByPlaceholderText(repoUrl), { target: { value: 'https://example.com/r.git' } });
        fireEvent.change(screen.getByPlaceholderText('ConMan (agent default)'), {
            target: { value: '  Ada Lovelace  ' },
        });
        fireEvent.change(screen.getByPlaceholderText('conman@localhost'), {
            target: { value: ' ada@example.com ' },
        });
        fireEvent.click(actionButton(/^push to git$/i));

        await waitFor(() => expect(gitBody()).toBeTruthy());
        expect(gitBody()).toMatchObject({ author: 'Ada Lovelace', email: 'ada@example.com' });
    });

    it('sends whichever half of the identity was provided', async () => {
        render(<ExportStackModal isOpen hostId="h1" stackName="api" onClose={() => {}} />);
        await openGitTab();

        fireEvent.change(screen.getByPlaceholderText(repoUrl), { target: { value: 'https://example.com/r.git' } });
        fireEvent.change(screen.getByPlaceholderText('conman@localhost'), { target: { value: 'ada@example.com' } });
        fireEvent.click(actionButton(/^push to git$/i));

        await waitFor(() => expect(gitBody()).toBeTruthy());
        expect(gitBody()).not.toHaveProperty('author');
        expect(gitBody().email).toBe('ada@example.com');
    });
});

describe('ExportStackModal download feedback', () => {
    beforeEach(() => {
        get.mockReset();
        post.mockReset();
        get.mockResolvedValue(summaryPayload);
        HTMLAnchorElement.prototype.click = vi.fn();
        URL.createObjectURL = vi.fn(() => 'blob:archive');
        URL.revokeObjectURL = vi.fn();
    });

    it('reports the bytes received while the archive is still buffering', async () => {
        let onProgress: ((e: { loaded: number; total?: number }) => void) | undefined;
        let finish: ((value: { data: Blob }) => void) | undefined;
        // The summary call is already stubbed by beforeEach; only the archive
        // request is deferred so the buffering window can be observed.
        get.mockImplementation((url: string, config?: { onDownloadProgress?: typeof onProgress }) =>
            url.includes('/export/archive')
                ? new Promise(resolve => {
                      onProgress = config?.onDownloadProgress;
                      finish = resolve;
                  })
                : Promise.resolve(summaryPayload),
        );

        render(<ExportStackModal isOpen hostId="h1" stackName="api" onClose={() => {}} />);
        // The action stays disabled until the export summary has landed.
        await screen.findByText(/1 files/);
        fireEvent.click(actionButton(/download zip/i));
        await waitFor(() => expect(onProgress).toBeTruthy());

        onProgress?.({ loaded: 2048 });

        const bytes = await screen.findByText(/received/);
        expect(bytes.parentElement?.textContent).toMatch(/Preparing api\.zip/);
        expect(bytes).toHaveTextContent('2.0 KB received');

        finish?.({ data: new Blob(['zip']) });
    });
});
