import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

const post = vi.fn();

// services/api exports the axios instance as default *and* STACK_OP_TIMEOUT;
// a mock factory that omits the named export breaks every module that imports it.
vi.mock('../../services/api', () => ({
    default: { get: vi.fn(), post: (...args: unknown[]) => post(...args) },
    STACK_OP_TIMEOUT: 180000,
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

const toast = (await import('react-hot-toast')).default as unknown as {
    success: ReturnType<typeof vi.fn>;
    error: ReturnType<typeof vi.fn>;
};

const { DeployStackModal } = await import('./DeployStackModal');

const deployBody = () =>
    post.mock.calls.find(([url]) => String(url) === '/agents/h1/stacks')?.[1];

const deployButton = () => screen.getByRole('button', { name: /^deploy stack$/i });

const composeBox = () => screen.getByLabelText('docker-compose.yml');

/** Adds a file through the editor's inline "add file" row and fills it in. */
const addFile = (path: string, content: string) => {
    fireEvent.click(screen.getByRole('button', { name: /^add file$/i }));
    fireEvent.change(screen.getByLabelText('File path'), { target: { value: path } });
    fireEvent.change(screen.getByPlaceholderText('file contents'), { target: { value: content } });
};

const addDirectory = (path: string) => {
    fireEvent.click(screen.getByRole('button', { name: /^add directory$/i }));
    fireEvent.change(screen.getByLabelText('Directory path'), { target: { value: path } });
};

const openModal = (onCreated = vi.fn()) => {
    render(<DeployStackModal isOpen hostId="h1" onClose={() => {}} onCreated={onCreated} />);
    return onCreated;
};

describe('DeployStackModal payload', () => {
    beforeEach(() => {
        post.mockReset();
        post.mockResolvedValue({ data: { status: 'deploying' } });
    });

    it('sends name, compose and env only, with no extra_files key when nothing was added', async () => {
        const onCreated = openModal();

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'my-app' } });
        fireEvent.change(composeBox(), { target: { value: 'services:\n  web:\n    image: nginx' } });
        fireEvent.change(screen.getByLabelText('.env (Environment Variables)'), {
            target: { value: 'PORT=8080' },
        });
        fireEvent.click(deployButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        expect(deployBody()).toEqual({
            name: 'my-app',
            compose_content: 'services:\n  web:\n    image: nginx',
            env_content: 'PORT=8080',
        });
        // An empty list would read agent-side as "remove every other file".
        expect(deployBody()).not.toHaveProperty('extra_files');
        expect(deployBody()).not.toHaveProperty('remove_files');
        expect(toast.success).toHaveBeenCalledWith('Stack deploying...');
        expect(onCreated).toHaveBeenCalled();
    });

    it('sends an added file as extra_files: [{ path, content }]', async () => {
        openModal();

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        addFile('nginx/nginx.conf', 'worker_processes 1;');
        fireEvent.click(deployButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        expect(deployBody().extra_files).toEqual([
            { path: 'nginx/nginx.conf', content: 'worker_processes 1;' },
        ]);
        expect(deployBody()).not.toHaveProperty('remove_files');
    });

    it('sends an added directory as { path, dir: true } alongside the files', async () => {
        openModal();

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        addFile('nginx/nginx.conf', 'worker_processes 1;');
        addDirectory('certs');
        fireEvent.click(deployButton());

        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

        expect(deployBody().extra_files).toEqual([
            { path: 'nginx/nginx.conf', content: 'worker_processes 1;' },
            { path: 'certs', dir: true },
        ]);
    });

    it('refuses a path that escapes the stack directory and never sends the request', async () => {
        const onCreated = openModal();

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        addFile('../escape.conf', 'nope');
        fireEvent.click(deployButton());

        await waitFor(() =>
            expect(toast.error).toHaveBeenCalledWith(
                '../escape.conf: Parent traversal (..) is not allowed'
            )
        );
        expect(post).not.toHaveBeenCalled();
        expect(onCreated).not.toHaveBeenCalled();
    });

    it('refuses an absolute path too', async () => {
        openModal();

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        addFile('/etc/nginx/nginx.conf', 'nope');
        fireEvent.click(deployButton());

        await waitFor(() =>
            expect(toast.error).toHaveBeenCalledWith(
                '/etc/nginx/nginx.conf: Path must be relative to the stack directory'
            )
        );
        expect(post).not.toHaveBeenCalled();
    });

    it('requires a name', async () => {
        openModal();

        fireEvent.click(deployButton());

        await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Name is required'));
        expect(post).not.toHaveBeenCalled();
    });
});

describe('DeployStackModal bind-mount hint', () => {
    beforeEach(() => {
        post.mockReset();
        post.mockResolvedValue({ data: { status: 'deploying' } });
    });

    const mountCompose = `services:
  web:
    image: nginx:alpine
    volumes:
      - ./nginx/nginx.conf:/etc/nginx/nginx.conf:ro`;

    it('warns when the compose file bind mounts a path but no files are listed', () => {
        openModal();
        fireEvent.change(composeBox(), { target: { value: mountCompose } });

        expect(screen.getByText(/bind mounts a path from the stack directory/i)).toBeInTheDocument();
    });

    it('stays silent for the default compose sample', () => {
        openModal();
        expect(screen.queryByText(/bind mounts a path from the stack directory/i)).toBeNull();
    });

    it('clears once the mounted file is listed, and still does not block the deploy', async () => {
        openModal();
        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        fireEvent.change(composeBox(), { target: { value: mountCompose } });
        expect(screen.getByText(/bind mounts a path from the stack directory/i)).toBeInTheDocument();

        addFile('nginx/nginx.conf', 'worker_processes 1;');
        expect(screen.queryByText(/bind mounts a path from the stack directory/i)).toBeNull();

        fireEvent.click(deployButton());
        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
        expect(deployBody().extra_files).toEqual([
            { path: 'nginx/nginx.conf', content: 'worker_processes 1;' },
        ]);
    });

    // The hint is a nudge keyed on "the list is empty", not a bind-mount/path
    // matcher, so any entry dismisses it; a false nag on every deploy would be
    // worse than a miss.
    it('clears once any entry is listed, even a directory', async () => {
        openModal();
        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'proxy' } });
        fireEvent.change(composeBox(), { target: { value: mountCompose } });

        addDirectory('certs');
        expect(screen.queryByText(/bind mounts a path from the stack directory/i)).toBeNull();

        fireEvent.click(deployButton());
        await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
        expect(deployBody().extra_files).toEqual([{ path: 'certs', dir: true }]);
    });
});

describe('DeployStackModal state reset', () => {
    beforeEach(() => {
        post.mockReset();
        post.mockResolvedValue({ data: { status: 'deploying' } });
    });

    it('starts clean when reopened after a cancelled deploy', () => {
        const onClose = vi.fn();
        const { rerender } = render(
            <DeployStackModal isOpen hostId="h1" onClose={onClose} />
        );

        fireEvent.change(screen.getByPlaceholderText('my-app'), { target: { value: 'abandoned' } });
        fireEvent.change(composeBox(), { target: { value: 'services: {}' } });
        addFile('nginx/nginx.conf', 'stale');

        fireEvent.click(screen.getByRole('button', { name: /^cancel$/i }));
        rerender(<DeployStackModal isOpen={false} hostId="h1" onClose={onClose} />);
        rerender(<DeployStackModal isOpen hostId="h1" onClose={onClose} />);

        expect(screen.getByPlaceholderText('my-app')).toHaveValue('');
        expect(composeBox()).not.toHaveValue('services: {}');
        expect(screen.queryByPlaceholderText('file contents')).toBeNull();
        expect(screen.getByText(/no extra files\./i)).toBeInTheDocument();
    });
});
