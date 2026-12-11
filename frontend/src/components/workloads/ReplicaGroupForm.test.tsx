import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';
import type { Host } from '../../types/host';
import type { ReplicaGroupView } from '../../types/replicaGroups';

const get = vi.fn();
const post = vi.fn();
const put = vi.fn();
const del = vi.fn();
const toastSuccess = vi.fn();
const toastError = vi.fn();

vi.mock('../../services/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api')>();
  return {
    ...actual,
    default: {
      get: (...a: unknown[]) => get(...a),
      post: (...a: unknown[]) => post(...a),
      put: (...a: unknown[]) => put(...a),
      delete: (...a: unknown[]) => del(...a),
    },
  };
});

vi.mock('react-hot-toast', () => ({
  default: { success: (...a: unknown[]) => toastSuccess(...a), error: (...a: unknown[]) => toastError(...a) },
}));

const { ReplicaGroupForm } = await import('./ReplicaGroupForm');

const capable = (id: string, name: string): Host =>
  ({ id, name, status: 'online', host_info: { capabilities: { 'container.create': { supported: true, via: 'native' } } } }) as unknown as Host;

const hosts: Host[] = [
  capable('h1', 'alpha'),
  { id: 'h2', name: 'beta', status: 'online', host_info: { capabilities: { 'container.create': { supported: false, reason: 'swarm worker' } } } } as unknown as Host,
];

const existing = {
  id: 7,
  name: 'api',
  namespace: 'shop',
  template: { image: 'api:1', cmd: [], env: ['A=1'], ports: [], volumes: [], labels: {}, resources: { cpus: 0, memory_mb: 0 }, restart_policy: 'unless-stopped' },
  placement: { host_ids: ['h1'], strategy: 'spread' },
  desired: 2,
  update: { max_unavailable: 1, pause_seconds: 0 },
  paused: false,
  generation: 1,
  created_at: '',
  updated_at: '',
  status: { running: 2, ready: 2, updated: 2, replicas: [], scope_key: 'conman/shop' },
} as ReplicaGroupView;

const renderCreate = (onSaved = vi.fn(), onClose = vi.fn()) => {
  render(<ReplicaGroupForm mode="create" hosts={hosts} onClose={onClose} onSaved={onSaved} />);
  return { onSaved, onClose };
};

const fillValid = () => {
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'web' } });
  fireEvent.change(screen.getByLabelText('Image'), { target: { value: 'nginx:1.27' } });
  fireEvent.click(screen.getByRole('checkbox', { name: /alpha/ }));
  fireEvent.change(screen.getByLabelText(/Desired replicas/), { target: { value: '2' } });
};

const validateCalls = () => post.mock.calls.filter(([url]) => url === '/replica-groups/validate');

beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('ReplicaGroupForm local validation', () => {
  it('shows field errors and sends nothing when the required fields are empty', async () => {
    renderCreate();
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));
    expect(await screen.findByText('Name is required.')).toBeInTheDocument();
    expect(screen.getByText('Image is required.')).toBeInTheDocument();
    expect(screen.getByText('Pick at least one host.')).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent('Fix 3 highlighted fields');
    expect(post).not.toHaveBeenCalled();
  });

  it('marks hosts that cannot create containers as unavailable, with the runtime reason', () => {
    renderCreate();
    expect(screen.getByRole('checkbox', { name: /beta/ })).toBeDisabled();
    expect(screen.getByText('swarm worker')).toBeInTheDocument();
  });
});

describe('ReplicaGroupForm server errors', () => {
  it('shows the field errors from /validate on the matching input and does not write', async () => {
    post.mockImplementation((url: string) =>
      url === '/replica-groups/validate'
        ? Promise.resolve({ data: { ok: false, errors: [{ field: 'name', message: 'name is taken in this namespace' }, { field: 'template.ports[1].host_port', message: 'port 8080 already used on alpha' }] } })
        : Promise.reject(new Error('should not write')),
    );
    const { onSaved } = renderCreate();
    fillValid();
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));

    expect(await screen.findByText('name is taken in this namespace')).toBeInTheDocument();
    expect(screen.getByText('port 8080 already used on alpha')).toBeInTheDocument();
    expect(screen.getByLabelText('Name')).toHaveAttribute('aria-invalid', 'true');
    expect(post).toHaveBeenCalledTimes(1);
    expect(onSaved).not.toHaveBeenCalled();
  });

  it('shows the errors when /validate itself answers 400 with a body', async () => {
    post.mockRejectedValue({ response: { status: 400, data: { error: 'invalid', errors: [{ field: 'placement.host_ids', message: 'beta lacks container.create' }] } } });
    renderCreate();
    fillValid();
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));
    expect(await screen.findByText('beta lacks container.create')).toBeInTheDocument();
  });

  it('maps a 409 on create to the name field', async () => {
    post.mockImplementation((url: string) =>
      url === '/replica-groups/validate'
        ? Promise.resolve({ data: { ok: true, errors: [] } })
        : Promise.reject({ response: { status: 409, data: { error: 'replica group "web" already exists in default' } } }),
    );
    renderCreate();
    fillValid();
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));
    expect(await screen.findByText('replica group "web" already exists in default')).toBeInTheDocument();
  });
});

describe('ReplicaGroupForm writes', () => {
  it('validates, then POSTs the draft with the contract field names', async () => {
    post.mockImplementation((url: string) =>
      url === '/replica-groups/validate'
        ? Promise.resolve({ data: { ok: true, errors: [] } })
        : Promise.resolve({ data: { id: 3, name: 'web', namespace: 'default' } }),
    );
    const { onSaved } = renderCreate();
    fillValid();
    fireEvent.change(screen.getByLabelText('Ports'), { target: { value: '8080:80' } });
    // A fixed host port allows one replica per host, and only one host is selected.
    fireEvent.change(screen.getByLabelText(/Desired replicas/), { target: { value: '1' } });
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));

    await waitFor(() => expect(onSaved).toHaveBeenCalledWith({ id: 3, name: 'web', namespace: 'default' }));
    expect(validateCalls()).toHaveLength(1);
    const body = post.mock.calls.find(([url]) => url === '/replica-groups')?.[1];
    expect(body).toMatchObject({
      name: 'web',
      namespace: 'default',
      desired: 1,
      placement: { host_ids: ['h1'], strategy: 'spread' },
      update: { max_unavailable: 1, pause_seconds: 0 },
      template: { image: 'nginx:1.27', ports: [{ container_port: 80, host_port: 8080, protocol: 'tcp' }] },
    });
    expect(toastSuccess).toHaveBeenCalledWith('web created');
  });

  it('edits with PUT to the group path and leaves the name out of the body', async () => {
    put.mockResolvedValue({ data: existing });
    post.mockResolvedValue({ data: { ok: true, errors: [] } });
    const onSaved = vi.fn();
    render(<ReplicaGroupForm mode="edit" group={existing} hosts={hosts} onClose={vi.fn()} onSaved={onSaved} />);
    expect(screen.getByLabelText('Name')).toBeDisabled();
    fireEvent.change(screen.getByLabelText(/Desired replicas/), { target: { value: '4' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    const [url, body] = put.mock.calls[0];
    expect(url).toBe('/replica-groups/7');
    expect(body).not.toHaveProperty('name');
    expect(body).toMatchObject({ desired: 4, placement: { host_ids: ['h1'] } });
    expect(onSaved).toHaveBeenCalled();
  });

  it('sends the group id in the validate body when editing, so the server does not flag its own name as taken', async () => {
    put.mockResolvedValue({ data: existing });
    post.mockResolvedValue({ data: { ok: true, errors: [] } });
    render(<ReplicaGroupForm mode="edit" group={existing} hosts={hosts} onClose={vi.fn()} onSaved={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    const calls = validateCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0][1]).toMatchObject({ id: 7, name: 'api', namespace: 'shop' });
  });

  it('does not send an id in the validate body when creating', async () => {
    post.mockImplementation((url: string) =>
      url === '/replica-groups/validate'
        ? Promise.resolve({ data: { ok: true, errors: [] } })
        : Promise.resolve({ data: { id: 3, name: 'web', namespace: 'default' } }),
    );
    const { onSaved } = renderCreate();
    fillValid();
    fireEvent.click(screen.getByRole('button', { name: 'Create replica group' }));

    await waitFor(() => expect(onSaved).toHaveBeenCalled());
    expect(validateCalls()[0][1]).not.toHaveProperty('id');
  });
});
