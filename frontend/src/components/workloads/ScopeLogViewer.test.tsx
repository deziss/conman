import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import '@testing-library/jest-dom';

const hoisted = vi.hoisted(() => ({
  features: new Set<string>(),
  // Latest props handed to Virtuoso, so tests can check followOutput without a real scroll container.
  virtuosoProps: null as null | Record<string, unknown>,
}));

vi.mock('../../contexts/LicenseContext', () => ({
  useLicense: () => ({ hasFeature: (f: string) => hoisted.features.has(f) }),
}));

// Wraps the real Virtuoso so rendering stays genuine while props are observable.
vi.mock('react-virtuoso', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-virtuoso')>();
  const React = await vi.importActual<typeof import('react')>('react');
  const Wrapped = React.forwardRef((props: Record<string, unknown>, ref: unknown) => {
    hoisted.virtuosoProps = props;
    return React.createElement(actual.Virtuoso as unknown as React.ComponentType<Record<string, unknown>>, { ...props, ref });
  });
  return { ...actual, Virtuoso: Wrapped };
});

const { ScopeLogViewer } = await import('./ScopeLogViewer');

class FakeWebSocket {
  static instances: FakeWebSocket[] = [];
  url: string;
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onmessage: ((e: MessageEvent) => void) | null = null;
  onclose: ((e: CloseEvent) => void) | null = null;
  close = vi.fn();

  constructor(url: string) {
    this.url = url;
    FakeWebSocket.instances.push(this);
  }

  open() {
    act(() => this.onopen?.({} as Event));
  }

  send(frame: unknown) {
    act(() => this.onmessage?.({ data: JSON.stringify(frame) } as MessageEvent));
  }

  drop() {
    act(() => this.onclose?.({} as CloseEvent));
  }
}

const latestSocket = () => FakeWebSocket.instances[FakeWebSocket.instances.length - 1];

const SOURCES = {
  type: 'sources',
  containers: [
    { id: 'c1', name: 'api', pod: 'payments-7f9', workload: 'payments', host_id: 'h1', host_name: 'node-a', color: 3 },
    { id: 'c2', name: 'worker', pod: '', workload: 'jobs', host_id: 'h2', host_name: 'node-b', color: 9 },
  ],
};

const line = (c: string, m: string, s = 'stdout', t = '2026-12-11T10:00:00.000Z', late = false) => ({ c, t, s, m, late });

const renderViewer = (props: Partial<Parameters<typeof ScopeLogViewer>[0]> = {}) =>
  render(
    <MemoryRouter>
      <ScopeLogViewer scopeKey="k8s/prod/payments" {...props} />
    </MemoryRouter>,
  );

const readBlob = (b: Blob) =>
  new Promise<string>((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.readAsText(b);
  });

/** Connects, opens and delivers the sources frame, the usual first three messages. */
const connected = () => {
  renderViewer();
  const ws = latestSocket();
  ws.open();
  ws.send(SOURCES);
  return ws;
};

describe('ScopeLogViewer', () => {
  beforeEach(() => {
    hoisted.features.clear();
    hoisted.features.add('log_aggregation');
    hoisted.virtuosoProps = null;
    FakeWebSocket.instances = [];
    vi.stubGlobal('WebSocket', FakeWebSocket);
    localStorage.setItem('token', 'tok-123');
    vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it('connects to the scope logs endpoint with key, filters, streams and token', () => {
    renderViewer({ filter: { pod: 'payments-7f9', hosts: ['h1', 'h2'] }, tail: 50 });
    const url = new URL(latestSocket().url);
    expect(url.pathname).toBe('/api/v1/scopes/logs');
    expect(url.searchParams.get('key')).toBe('k8s/prod/payments');
    expect(url.searchParams.get('pod')).toBe('payments-7f9');
    expect(url.searchParams.get('hosts')).toBe('h1,h2');
    expect(url.searchParams.get('tail')).toBe('50');
    expect(url.searchParams.get('streams')).toBe('stdout,stderr');
    expect(url.searchParams.get('token')).toBe('tok-123');
  });

  it('renders sources with pod/container@host labels and stable colour gutters', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'hello from api'), line('c2', 'hello from worker')] });

    // Labels appear in the rows and again in the container chips.
    expect(screen.getAllByText('payments-7f9/api@node-a').length).toBeGreaterThan(0);
    expect(screen.getAllByText('worker@node-b').length).toBeGreaterThan(0);

    const gutterFor = (msg: string) => {
      const row = screen.getByText(msg).closest('[class*="items-start"]') as HTMLElement;
      return row.querySelector('[data-source-color]') as HTMLElement;
    };
    expect(gutterFor('hello from api').dataset.sourceColor).toBe('3');
    expect(gutterFor('hello from worker').dataset.sourceColor).toBe('9');

    // A later frame must not reshuffle colours.
    ws.send({ type: 'lines', lines: [line('c1', 'more')] });
    expect(gutterFor('hello from api').dataset.sourceColor).toBe('3');
    expect(gutterFor('more').dataset.sourceColor).toBe('3');
  });

  it('appends lines in arrival order', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'first line')] });
    ws.send({ type: 'lines', lines: [line('c1', 'second line'), line('c2', 'third line')] });

    const first = screen.getByText('first line');
    const second = screen.getByText('second line');
    const third = screen.getByText('third line');
    expect(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(second.compareDocumentPosition(third) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('filters by stream chip', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'out message', 'stdout'), line('c1', 'err message', 'stderr')] });
    expect(screen.getByText('err message')).toBeInTheDocument();

    const streamGroup = screen.getByRole('group', { name: 'Stream filter' });
    fireEvent.click(within(streamGroup).getByRole('button', { name: 'stderr' }));

    expect(screen.queryByText('out message')).not.toBeInTheDocument();
    expect(screen.getByText('err message')).toBeInTheDocument();
    expect(within(streamGroup).getByRole('button', { name: 'stderr' })).toHaveAttribute('aria-pressed', 'true');
  });

  it('filters by pod chip and by level chip', () => {
    const ws = connected();
    ws.send({
      type: 'lines',
      lines: [line('c1', 'api started'), line('c2', 'worker ERROR boom'), line('c2', 'worker info tick')],
    });

    fireEvent.click(within(screen.getByRole('group', { name: 'Pod filter' })).getByRole('button', { name: 'payments-7f9' }));
    expect(screen.getByText('api started')).toBeInTheDocument();
    expect(screen.queryByText('worker info tick')).not.toBeInTheDocument();

    fireEvent.click(within(screen.getByRole('group', { name: 'Pod filter' })).getByRole('button', { name: 'payments-7f9' }));
    fireEvent.click(within(screen.getByRole('group', { name: 'Level filter' })).getByRole('button', { name: 'error' }));
    expect(screen.getByText('worker ERROR boom')).toBeInTheDocument();
    expect(screen.queryByText('api started')).not.toBeInTheDocument();
  });

  it('applies a case-insensitive regex search and highlights matches', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'user 42 logged in'), line('c1', 'system idle')] });

    fireEvent.change(screen.getByRole('textbox', { name: /search logs/i }), { target: { value: 'USER \\d+' } });

    expect(screen.queryByText('system idle')).not.toBeInTheDocument();
    const mark = screen.getByText('user 42', { selector: 'mark' });
    expect(mark.tagName).toBe('MARK');
  });

  it('reports an invalid regex without hiding lines', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'still here')] });
    fireEvent.change(screen.getByRole('textbox', { name: /search logs/i }), { target: { value: '(' } });
    expect(screen.getByText(/Invalid pattern/)).toBeInTheDocument();
    expect(screen.getByText('still here')).toBeInTheDocument();
  });

  it('pause stops auto-scroll but keeps buffering, and resume follows again', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'before pause')] });
    expect((hoisted.virtuosoProps!.followOutput as (b: boolean) => unknown)(true)).toBe('auto');

    fireEvent.click(screen.getByRole('button', { name: 'Pause' }));
    const followOutput = hoisted.virtuosoProps!.followOutput as (b: boolean) => unknown;
    expect(followOutput(true)).toBe(false);

    ws.send({ type: 'lines', lines: [line('c1', 'while paused one'), line('c1', 'while paused two')] });
    expect(screen.getByText('while paused two')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Paused · 2 new lines/ })).toBeInTheDocument();
    expect(screen.getByText('Live · 3 of 3 lines', { exact: false })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Paused · 2 new lines/ }));
    expect((hoisted.virtuosoProps!.followOutput as (b: boolean) => unknown)(true)).toBe('auto');
  });

  it('shows dropped markers inline', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'before drop')] });
    ws.send({ type: 'dropped', c: 'c1', n: 37 });
    ws.send({ type: 'lines', lines: [line('c1', 'after drop')] });

    const marker = screen.getByText(/37 lines dropped/);
    expect(marker).toHaveTextContent('payments-7f9/api@node-a');
    const before = screen.getByText('before drop');
    const after = screen.getByText('after drop');
    expect(before.compareDocumentPosition(marker) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(marker.compareDocumentPosition(after) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('marks late lines subtly', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'straggler', 'stdout', '2026-12-11T10:00:00.000Z', true)] });
    expect(screen.getByText('late')).toBeInTheDocument();
  });

  it('shows per-host status and skew banners, then clears when the host reconnects', () => {
    const ws = connected();
    ws.send({ type: 'status', agent: 'h2', state: 'unreachable', message: 'dial timeout' });
    expect(screen.getByRole('status')).toHaveTextContent('node-b: unreachable (dial timeout)');

    ws.send({ type: 'skew', agent: 'h1', ms: 3200 });
    expect(screen.getByText(/clock skew 3200 ms/)).toBeInTheDocument();

    ws.send({ type: 'status', agent: 'h2', state: 'connected' });
    expect(screen.queryByText(/node-b: unreachable/)).not.toBeInTheDocument();
  });

  it('shows stream error frames as an alert', () => {
    const ws = connected();
    ws.send({ type: 'error', message: 'hub is full' });
    expect(screen.getByRole('alert')).toHaveTextContent('hub is full');
  });

  it('reconnects with backoff after the socket closes', () => {
    vi.useFakeTimers();
    const ws = connected();
    expect(FakeWebSocket.instances).toHaveLength(1);

    ws.drop();
    expect(screen.getByText(/Reconnecting/)).toBeInTheDocument();
    act(() => vi.advanceTimersByTime(999));
    expect(FakeWebSocket.instances).toHaveLength(1);
    act(() => vi.advanceTimersByTime(1));
    expect(FakeWebSocket.instances).toHaveLength(2);

    // Second failure waits twice as long.
    latestSocket().drop();
    act(() => vi.advanceTimersByTime(1999));
    expect(FakeWebSocket.instances).toHaveLength(2);
    act(() => vi.advanceTimersByTime(1));
    expect(FakeWebSocket.instances).toHaveLength(3);
  });

  it('clears the buffer on reconnect so the replayed ring does not duplicate lines', () => {
    vi.useFakeTimers();
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'replayed once')] });
    ws.drop();
    act(() => vi.advanceTimersByTime(1000));
    const next = latestSocket();
    next.open();
    next.send(SOURCES);
    next.send({ type: 'lines', lines: [line('c1', 'replayed once')] });
    expect(screen.getAllByText('replayed once')).toHaveLength(1);
  });

  it('download writes the visible buffer as a .log file', () => {
    const ws = connected();
    ws.send({ type: 'lines', lines: [line('c1', 'keep me'), line('c2', 'drop me')] });
    fireEvent.click(within(screen.getByRole('group', { name: 'Container filter' })).getByRole('button', { name: 'worker@node-b' }));

    let blob: Blob | null = null;
    const createObjectURL = vi.fn((b: Blob) => {
      blob = b;
      return 'blob:x';
    });
    const revokeObjectURL = vi.fn();
    const urlStatics = URL as unknown as Record<string, unknown>;
    urlStatics.createObjectURL = createObjectURL;
    urlStatics.revokeObjectURL = revokeObjectURL;
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});

    fireEvent.click(screen.getByRole('button', { name: /Download .log/ }));
    expect(click).toHaveBeenCalled();
    expect(blob).not.toBeNull();
    return readBlob(blob as unknown as Blob).then((text) => {
      expect(text).toContain('drop me');
      expect(text).not.toContain('keep me');
      click.mockRestore();
      delete urlStatics.createObjectURL;
      delete urlStatics.revokeObjectURL;
    });
  });

  it('renders nothing from the stream without the log_aggregation licence and opens no socket', () => {
    hoisted.features.clear();
    renderViewer();
    expect(FakeWebSocket.instances).toHaveLength(0);
    expect(screen.getByText('Consolidated Logs requires Pro')).toBeInTheDocument();
  });

  it('renders 10k buffered lines within a reasonable time', () => {
    const ws = connected();
    const lines = Array.from({ length: 10_000 }, (_, i) => line(i % 2 ? 'c1' : 'c2', `request ${i} completed status=200`));
    const started = performance.now();
    ws.send({ type: 'lines', lines });
    const elapsed = performance.now() - started;

    expect(screen.getByText(/10000 of 10000 lines/)).toBeInTheDocument();
    expect(elapsed).toBeLessThan(5000);
  });
});
