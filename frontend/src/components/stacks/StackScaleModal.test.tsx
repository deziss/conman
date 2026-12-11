import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import '@testing-library/jest-dom';

const get = vi.fn();
const post = vi.fn();
const hostState: { hosts: unknown[]; currentHost: unknown } = { hosts: [], currentHost: null };

vi.mock('../../services/api', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../services/api')>();
    return {
        ...actual,
        default: { get: (...args: unknown[]) => get(...args), post: (...args: unknown[]) => post(...args) },
    };
});

vi.mock('../../contexts/HostContext', () => ({
    useHost: () => hostState,
}));

vi.mock('react-hot-toast', () => ({
    default: { success: vi.fn(), error: vi.fn() },
}));

const { StackScaleModal, parseReplicas, countServiceReplicas } = await import('./StackScaleModal');

const host = (capabilities?: Record<string, { supported: boolean; reason?: string }>) => {
    const h = { id: 'h1', name: 'node-1', host_info: capabilities ? { capabilities } : {} };
    hostState.hosts = [h];
    hostState.currentHost = h;
};

const containers = [
    { name: 'shop-web-1', labels: { 'com.docker.compose.project': 'shop', 'com.docker.compose.service': 'web' } },
    { name: 'shop-web-2', labels: { 'com.docker.compose.project': 'shop', 'com.docker.compose.service': 'web' } },
    { name: 'shop-db-1', labels: { 'com.docker.compose.project': 'shop', 'com.docker.compose.service': 'db' } },
    { name: 'other-web-1', labels: { 'com.docker.compose.project': 'other', 'com.docker.compose.service': 'web' } },
];

const renderModal = (onScaled = vi.fn()) =>
    render(<StackScaleModal isOpen hostId="h1" stackName="shop" onClose={() => {}} onScaled={onScaled} />);

const input = (service: string) => screen.getByLabelText(`Replicas for ${service}`) as HTMLInputElement;
const applyButton = (service: string) =>
    input(service).closest('div')!.querySelector('button') as HTMLButtonElement;

describe('pure helpers', () => {
    it('counts only containers of the given project and service', () => {
        expect(countServiceReplicas(containers, 'shop')).toEqual({ web: 2, db: 1 });
    });

    it('validates replica drafts', () => {
        expect(parseReplicas('3')).toEqual({ value: 3 });
        expect(parseReplicas(' 0 ')).toEqual({ value: 0 });
        expect(parseReplicas('')).toEqual({ error: 'Enter a number of replicas.' });
        expect(parseReplicas('-1')).toEqual({ error: 'Replicas must be a whole number.' });
        expect(parseReplicas('2.5')).toEqual({ error: 'Replicas must be a whole number.' });
        expect(parseReplicas('101')).toEqual({ error: 'At most 100 replicas.' });
    });
});

describe('StackScaleModal', () => {
    beforeEach(() => {
        get.mockReset();
        post.mockReset();
        get.mockResolvedValue({ data: containers });
        host({ 'compose.scale': { supported: true } });
    });

    it('shows the current replica count per service from the host containers', async () => {
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        expect(get).toHaveBeenCalledWith('/agents/h1/containers');
        expect(input('web')).toHaveValue(2);
        expect(input('db')).toHaveValue(1);
        expect(screen.queryByLabelText('Replicas for other')).not.toBeInTheDocument();
    });

    it('rejects an invalid draft without calling the endpoint', async () => {
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        fireEvent.change(input('web'), { target: { value: '500' } });
        fireEvent.click(applyButton('web'));
        expect(await screen.findByText('At most 100 replicas.')).toBeInTheDocument();
        expect(post).not.toHaveBeenCalled();
    });

    it('keeps Apply disabled while the draft equals the current count', async () => {
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        expect(applyButton('web')).toBeDisabled();
        fireEvent.change(input('web'), { target: { value: '4' } });
        expect(applyButton('web')).toBeEnabled();
    });

    it('posts the service and replicas to the scale endpoint and refreshes', async () => {
        const onScaled = vi.fn();
        post.mockResolvedValue({ data: { service: 'web', replicas: 4 } });
        renderModal(onScaled);
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        fireEvent.change(input('web'), { target: { value: '4' } });
        fireEvent.click(applyButton('web'));

        await waitFor(() => expect(post).toHaveBeenCalledWith(
            '/agents/h1/stacks/shop/scale',
            { service: 'web', replicas: 4 },
        ));
        await waitFor(() => expect(onScaled).toHaveBeenCalled());
    });

    it('shows the agent 400 reason for a service it cannot scale', async () => {
        post.mockRejectedValue({
            response: { status: 400, data: { error: 'service web has container_name or fixed host ports' } },
        });
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        fireEvent.change(input('web'), { target: { value: '3' } });
        fireEvent.click(applyButton('web'));
        expect(await screen.findByText('service web has container_name or fixed host ports')).toBeInTheDocument();
    });

    it('shows a plain-text 400 body from the agent (http.Error) as the reason', async () => {
        post.mockRejectedValue(
            Object.assign(new Error('Request failed with status code 400'), {
                response: { status: 400, data: 'service web has container_name or fixed host ports\n' },
            }),
        );
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        fireEvent.change(input('web'), { target: { value: '3' } });
        fireEvent.click(applyButton('web'));
        expect(await screen.findByText('service web has container_name or fixed host ports')).toBeInTheDocument();
        expect(screen.queryByText('Request failed with status code 400')).not.toBeInTheDocument();
    });

    it('shows the 501 capability reason through getApiErrorMessage', async () => {
        const err = Object.assign(new Error('Request failed'), {
            response: { status: 501, data: { error: 'not supported', capability: 'compose.scale', reason: 'nerdctl not installed' } },
            isUnsupported: true,
            unsupportedReason: 'nerdctl not installed',
        });
        post.mockRejectedValue(err);
        renderModal();
        await waitFor(() => expect(input('db')).toBeInTheDocument());
        fireEvent.change(input('db'), { target: { value: '2' } });
        fireEvent.click(applyButton('db'));
        expect(await screen.findByText('nerdctl not installed')).toBeInTheDocument();
    });

    it('disables the controls and shows the reason when the host lacks compose.scale', async () => {
        host({ 'compose.scale': { supported: false, reason: 'containerd has no compose support' } });
        renderModal();
        await waitFor(() => expect(input('web')).toBeInTheDocument());
        expect(input('web')).toBeDisabled();
        expect(applyButton('web')).toBeDisabled();
        expect(screen.getByText('containerd has no compose support')).toBeInTheDocument();
        expect(post).not.toHaveBeenCalled();
    });
});
