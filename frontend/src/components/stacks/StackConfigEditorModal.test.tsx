import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

const get = vi.fn();
const post = vi.fn();

// services/api exports the axios instance as default *and* STACK_OP_TIMEOUT;
// a mock factory that omits the named export breaks every test in this file.
vi.mock('../../services/api', () => ({
    default: {
        get: (...args: unknown[]) => get(...args),
        post: (...args: unknown[]) => post(...args),
    },
    STACK_OP_TIMEOUT: 180000,
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

// The modal reads the host's compose capability (useHostCapability), which needs
// a HostContext. An unknown capability means supported, so a bare host is enough.
vi.mock('../../contexts/HostContext', () => ({
    useHost: () => ({ currentHost: { id: 'h1' }, hosts: [] }),
}));

const toast = (await import('react-hot-toast')).default as unknown as {
    success: ReturnType<typeof vi.fn>;
    error: ReturnType<typeof vi.fn>;
};

const { StackConfigEditorModal } = await import('./StackConfigEditorModal');

const CONFIG_URL = '/agents/h1/stacks/app/config';

interface InventoryEntry {
    path: string;
    dir?: boolean;
    size?: number;
    mode?: string;
}

/** What a current agent answers; `capabilities` is dropped for the old-agent case. */
const configResponse = (
    files: InventoryEntry[] = [],
    options: { supported?: boolean } = {}
) => ({
    data: {
        name: 'app',
        compose_content: 'services:\n  web:\n    image: nginx:alpine\n',
        env_content: 'PORT=8080',
        parsed_env: { PORT: '8080' },
        directory: '/stacks/app',
        ...(options.supported === false ? {} : { capabilities: { extra_files: true } }),
        files,
    },
});

const mockConfig = (response: ReturnType<typeof configResponse>, fileContent = 'worker_processes 1;') => {
    get.mockImplementation((url: string) => {
        if (String(url).endsWith('/config/file')) {
            return Promise.resolve({ data: { path: 'x', content: fileContent, binary: false } });
        }
        return Promise.resolve(response);
    });
};

const openModal = () => {
    render(
        <StackConfigEditorModal isOpen onClose={() => {}} hostId="h1" stackName="app" />
    );
};

const filesTab = () => screen.getByRole('button', { name: /stack files/i });

/** Waits for the load to settle, then switches to the files tab. */
const goToFilesTab = async (response: ReturnType<typeof configResponse>) => {
    mockConfig(response);
    openModal();
    await waitFor(() => expect(filesTab()).toBeInTheDocument());
    fireEvent.click(filesTab());
};

const saveButton = () => screen.getByRole('button', { name: /save & live reconcile/i });

const configPostBody = () =>
    post.mock.calls.find(([url]) => String(url) === CONFIG_URL)?.[1];

const addFile = (path: string, content: string) => {
    fireEvent.click(screen.getByRole('button', { name: /^add file$/i }));
    fireEvent.change(screen.getByLabelText('File path'), { target: { value: path } });
    fireEvent.change(screen.getByPlaceholderText('file contents'), { target: { value: content } });
};

/** A file/dir row. Files are expand buttons; directories are buttons too, just disabled. */
const rowButton = (path: string) => screen.getByRole('button', { name: path });

/** Expands an already-deployed file, which is what triggers the lazy content read. */
const openDeployedFile = async (path: string) => {
    fireEvent.click(rowButton(path));
    await waitFor(() => expect(screen.getByPlaceholderText('file contents')).toBeInTheDocument());
};

describe('StackConfigEditorModal stack files tab', () => {
    beforeEach(() => {
        get.mockReset();
        post.mockReset();
        toast.success.mockClear();
        toast.error.mockClear();
        post.mockResolvedValue({ data: { output: 'converged' } });
    });

    it('renders the inventory the agent reported, files and directories alike', async () => {
        await goToFilesTab(
            configResponse([
                { path: 'nginx/nginx.conf', size: 512, mode: '0644' },
                { path: 'certs', dir: true, mode: '0755' },
                { path: 'seed/dump.sql', size: 42, mode: '0644' },
            ])
        );

        expect(rowButton('nginx/nginx.conf')).toBeInTheDocument();
        expect(rowButton('certs')).toBeInTheDocument();
        expect(rowButton('seed/dump.sql')).toBeInTheDocument();
        // Nothing is "new" just because it was listed.
        expect(screen.queryAllByText('new')).toHaveLength(0);
        expect(screen.getByRole('button', { name: /^add file$/i })).toBeEnabled();
    });

    it('explains that the agent is too old instead of showing an empty editable list', async () => {
        await goToFilesTab(configResponse([{ path: 'nginx/nginx.conf' }], { supported: false }));

        // The tab must stay visible - hiding it would read as "no files".
        expect(filesTab()).toBeInTheDocument();
        expect(screen.getByText(/does not report custom stack files/i)).toBeInTheDocument();
        // ...and it must not collect input the old agent would silently drop.
        expect(screen.queryByRole('button', { name: /^add file$/i })).toBeNull();
        expect(screen.queryByRole('button', { name: /^add directory$/i })).toBeNull();
    });

    it('sends an added file as extra_files in the reconcile body', async () => {
        await goToFilesTab(configResponse([]));

        addFile('nginx/nginx.conf', 'worker_processes 4;');
        fireEvent.click(saveButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        expect(configPostBody()).toMatchObject({
            name: 'app',
            extra_files: [{ path: 'nginx/nginx.conf', content: 'worker_processes 4;' }],
        });
        expect(configPostBody()).not.toHaveProperty('remove_files');
    });

    // The mtime guard: a file nobody opened must never be rewritten, or every
    // save bumps every mtime and Compose recreates containers for nothing.
    it('sends only the file that was edited, not every listed file', async () => {
        await goToFilesTab(
            configResponse([
                { path: 'nginx/nginx.conf', size: 512 },
                { path: 'seed/dump.sql', size: 42 },
                { path: 'certs', dir: true },
            ])
        );

        await openDeployedFile('nginx/nginx.conf');
        fireEvent.change(screen.getByPlaceholderText('file contents'), {
            target: { value: 'worker_processes 8;' },
        });
        fireEvent.click(saveButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        const extra = configPostBody().extra_files;
        expect(extra).toHaveLength(1);
        expect(extra).toEqual([{ path: 'nginx/nginx.conf', content: 'worker_processes 8;' }]);
        expect(JSON.stringify(configPostBody())).not.toContain('seed/dump.sql');
    });

    it('blocks the request when a path is invalid', async () => {
        await goToFilesTab(configResponse([]));

        addFile('../escape.conf', 'nope');
        fireEvent.click(saveButton());

        await waitFor(() =>
            expect(toast.error).toHaveBeenCalledWith(
                '../escape.conf: Parent traversal (..) is not allowed'
            )
        );
        expect(post).not.toHaveBeenCalled();
    });

    it('refuses to edit a file list when the configuration could not be read', async () => {
        get.mockRejectedValue({ response: { data: { error: 'stack directory is not mounted' } } });
        openModal();

        await waitFor(() => expect(filesTab()).toBeInTheDocument());
        fireEvent.click(filesTab());

        expect(screen.getByText(/could not be read because the stack configuration/i)).toBeInTheDocument();
        expect(screen.queryByRole('button', { name: /^add file$/i })).toBeNull();
    });

    it('reads a listed file lazily from the single-file endpoint', async () => {
        await goToFilesTab(configResponse([{ path: 'nginx/nginx.conf', size: 512 }]));

        // Nothing is fetched until the row is opened.
        expect(
            get.mock.calls.filter(([url]) => String(url).endsWith('/config/file'))
        ).toHaveLength(0);

        await openDeployedFile('nginx/nginx.conf');

        const call = get.mock.calls.find(([url]) => String(url).endsWith('/config/file'));
        expect(call?.[0]).toBe('/agents/h1/stacks/app/config/file');
        expect(call?.[1]).toEqual({ params: { path: 'nginx/nginx.conf' } });
        expect(screen.getByPlaceholderText('file contents')).toHaveValue('worker_processes 1;');
    });

    it('surfaces a refused single-file read instead of an empty editor', async () => {
        await goToFilesTab(configResponse([{ path: 'seed/dump.sql', size: 42 }]));

        get.mockImplementation((url: string) => {
            if (String(url).endsWith('/config/file')) {
                return Promise.reject({ response: { status: 403, data: { error: 'path is not a regular file' } } });
            }
            return Promise.resolve(configResponse([{ path: 'seed/dump.sql', size: 42 }]));
        });

        fireEvent.click(rowButton('seed/dump.sql'));
        await waitFor(() => expect(screen.getByText('path is not a regular file')).toBeInTheDocument());
    });

    it('re-reads the configuration after a successful reconcile', async () => {
        await goToFilesTab(configResponse([{ path: 'nginx/nginx.conf', size: 512 }]));

        await openDeployedFile('nginx/nginx.conf');
        fireEvent.change(screen.getByPlaceholderText('file contents'), {
            target: { value: 'worker_processes 2;' },
        });
        fireEvent.click(saveButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        // The on-disk inventory changed, so the working set is rebuilt from the
        // agent instead of trusting local state.
        const configReads = () =>
            get.mock.calls.filter(([url]) => String(url) === CONFIG_URL).length;
        await waitFor(() => expect(configReads()).toBe(2));
    });
});
