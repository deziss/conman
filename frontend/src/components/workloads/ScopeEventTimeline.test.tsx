import { render, screen, waitFor, act, fireEvent, within } from '@testing-library/react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import '@testing-library/jest-dom';
import { scopeEvents, liveEvent } from '../../test/workloadFixtures';

const get = vi.fn();

vi.mock('../../services/api', () => ({
  default: { get, defaults: { baseURL: '/api/v1' } },
  getApiErrorMessage: (_e: unknown, fallback: string) => fallback,
}));

const { ScopeEventTimeline } = await import('./ScopeEventTimeline');

/** Minimal WebSocket double that lets a test push frames like the server would. */
class FakeSocket {
  static instances: FakeSocket[] = [];
  url: string;
  onopen: (() => void) | null = null;
  onmessage: ((msg: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  close = vi.fn();
  constructor(url: string) {
    this.url = url;
    FakeSocket.instances.push(this);
  }
  open() {
    this.onopen?.();
  }
  push(frame: unknown) {
    this.onmessage?.({ data: JSON.stringify(frame) });
  }
}

describe('ScopeEventTimeline', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    FakeSocket.instances = [];
    vi.stubGlobal('WebSocket', FakeSocket as unknown as typeof WebSocket);
    localStorage.setItem('token', 'tok-123');
    get.mockResolvedValue({ data: { events: scopeEvents } });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it('renders history with failure rows highlighted', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" />);
    await waitFor(() => expect(within(screen.getByRole('log')).getByText('die')).toBeInTheDocument());
    expect(get).toHaveBeenCalledWith('/scopes/events', expect.objectContaining({
      params: expect.objectContaining({ key: 'k8s/prod/payments' }),
    }));
    expect(screen.getByText('exit 137')).toBeInTheDocument();

    const dieRow = within(screen.getByRole('log')).getByText('die').closest('li') as HTMLElement;
    expect(dieRow).toHaveAttribute('data-tone', 'critical');
    const startRow = within(screen.getByRole('log')).getByText('start').closest('li') as HTMLElement;
    expect(startRow).toHaveAttribute('data-tone', 'neutral');
  });

  it('opens the live stream with the key and token in the query', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" />);
    await waitFor(() => expect(FakeSocket.instances).toHaveLength(1));
    const url = new URL(FakeSocket.instances[0].url);
    expect(url.pathname).toBe('/api/v1/scopes/events/stream');
    expect(url.searchParams.get('key')).toBe('k8s/prod/payments');
    expect(url.searchParams.get('token')).toBe('tok-123');
  });

  it('appends a live event frame to the top of the list and shows Live', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" />);
    await waitFor(() => expect(within(screen.getByRole('log')).getByText('die')).toBeInTheDocument());
    act(() => FakeSocket.instances[0].open());
    expect(screen.getByText('Live')).toBeInTheDocument();

    act(() => FakeSocket.instances[0].push({ type: 'event', event: liveEvent }));

    const rows = screen.getAllByRole('log')[0].querySelectorAll('li');
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent('oom');
    expect(rows[0]).toHaveAttribute('data-tone', 'critical');
  });

  it('does not duplicate an event that arrives twice', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" />);
    await waitFor(() => expect(within(screen.getByRole('log')).getByText('die')).toBeInTheDocument());
    act(() => FakeSocket.instances[0].push({ type: 'event', event: liveEvent }));
    act(() => FakeSocket.instances[0].push({ type: 'event', event: liveEvent }));
    expect(within(screen.getByRole('log')).getAllByText('oom')).toHaveLength(1);
  });

  it('surfaces a stream error frame', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" />);
    await waitFor(() => expect(within(screen.getByRole('log')).getByText('die')).toBeInTheDocument());
    act(() => FakeSocket.instances[0].push({ type: 'error', message: 'scope not found' }));
    expect(screen.getByText('scope not found')).toBeInTheDocument();
  });

  it('filters by action and pins the pod when a fixed filter is given', async () => {
    render(<ScopeEventTimeline scopeKey="k8s/prod/payments" fixed={{ pod: 'payments-7f9' }} />);
    await waitFor(() => expect(within(screen.getByRole('log')).getByText('die')).toBeInTheDocument());
    expect(get).toHaveBeenCalledWith('/scopes/events', expect.objectContaining({
      params: expect.objectContaining({ pod: 'payments-7f9' }),
    }));
    // The pinned pod filter is not editable.
    expect(screen.queryByLabelText('Pod')).not.toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Action'), { target: { value: 'start' } });
    expect(within(screen.getByRole('log')).queryByText('die')).not.toBeInTheDocument();
    expect(within(screen.getByRole('log')).getByText('start')).toBeInTheDocument();
  });
});
