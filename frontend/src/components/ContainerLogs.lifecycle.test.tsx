import { StrictMode, act } from 'react';
import { render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Terminal } from 'xterm';

vi.mock('../contexts/HostContext', () => ({
  useHost: () => ({
    currentHost: { id: 'host-1', name: 'node-a' },
    hosts: [{ id: 'host-1', name: 'node-a' }],
  }),
}));

vi.mock('../contexts/ThemeContext', () => ({
  useTheme: () => ({ theme: 'light' }),
}));

const capability = vi.hoisted(() => ({ supported: true, reason: undefined as string | undefined }));
vi.mock('../lib/containerActions', () => ({
  useHostCapability: () => capability,
}));

vi.mock('./StructuredLogViewer', () => ({
  StructuredLogViewer: () => <div />,
}));

import { ContainerLogs } from './ContainerLogs';

/** Mirrors the accessor xterm's Viewport reaches for from its queued animation frame. */
const readDimensions = (term: Terminal) =>
  (term as unknown as { _core?: { _renderService?: { dimensions?: unknown } } })._core?._renderService
    ?.dimensions;

class FakeSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: FakeSocket[] = [];
  url: string;
  readyState = 1;
  onopen: (() => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;
  constructor(url: string) {
    this.url = url;
    FakeSocket.instances.push(this);
  }
  send() {}
  close() {
    this.readyState = 3;
  }
}

let disposed: Terminal[] = [];
let realDispose: typeof Terminal.prototype.dispose;

beforeEach(() => {
  disposed = [];
  capability.supported = true;
  capability.reason = undefined;
  FakeSocket.instances = [];
  vi.stubGlobal('WebSocket', FakeSocket);
  // The shared setup's ResizeObserver double is not constructible; the component
  // needs a real `new ResizeObserver(cb)`.
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  // Record which terminals get torn down without changing dispose's behaviour,
  // so the assertions can inspect xterm's internals afterwards.
  realDispose = Terminal.prototype.dispose;
  Terminal.prototype.dispose = function (this: Terminal) {
    disposed.push(this);
    return realDispose.call(this);
  };
});

afterEach(() => {
  Terminal.prototype.dispose = realDispose;
  vi.unstubAllGlobals();
});

const renderLogs = () =>
  render(
    <StrictMode>
      <ContainerLogs containerId="abc123def456" agentId="host-1" />
    </StrictMode>,
  );

describe('ContainerLogs terminal lifecycle', () => {
  it('keeps the render dimensions readable after unmount', () => {
    // StrictMode runs mount → unmount → mount, i.e. output and teardown land in
    // the same frame — the ordering that crashed xterm on every page visit.
    const { unmount } = renderLogs();
    expect(disposed.length).toBeGreaterThan(0);
    const term = disposed[disposed.length - 1];
    unmount();

    // Without the dispose guard this getter throws
    // "Cannot read properties of undefined (reading 'dimensions')", which is the
    // exact error xterm's pending requestAnimationFrame then reported.
    expect(() => readDimensions(term)).not.toThrow();
    expect(readDimensions(term)).toBeDefined();
  });

  it('does not leak xterm DOM nodes across the StrictMode remount', () => {
    const { container, unmount } = renderLogs();
    expect(container.querySelectorAll('.xterm').length).toBeLessThanOrEqual(1);
    unmount();
    expect(container.querySelectorAll('.xterm').length).toBe(0);
  });

  it('gives every icon-only toolbar control an accessible name', () => {
    const { container } = render(<ContainerLogs containerId="abc123def456" agentId="host-1" />);
    const unnamed = Array.from(container.querySelectorAll('button'))
      .filter((b) => !b.getAttribute('aria-label') && !b.textContent?.trim())
      .map((b) => b.getAttribute('title') ?? 'untitled button');
    expect(unnamed).toEqual([]);
  });

  it('exposes the log output as a labelled live region', () => {
    const { container } = render(<ContainerLogs containerId="abc123def456" agentId="host-1" />);
    const region = container.querySelector('[role="log"]');
    expect(region).not.toBeNull();
    expect(region?.getAttribute('aria-label')).toBeTruthy();
  });

  it('reports a loading state while connecting and an empty state once connected with no lines', async () => {
    const { getByText, queryByText } = render(
      <ContainerLogs containerId="abc123def456" agentId="host-1" />,
    );
    expect(getByText('Streaming logs…')).toBeInTheDocument();
    expect(queryByText('No log output yet')).toBeNull();

    const socket = FakeSocket.instances[FakeSocket.instances.length - 1];
    await act(async () => {
      socket.onopen?.();
    });

    expect(await screen.findByText('No log output yet')).toBeInTheDocument();
  });

  it('explains why streaming is unavailable when the host lacks container.logs', async () => {
    capability.supported = false;
    capability.reason = 'Host agent is too old for log streaming';
    render(<ContainerLogs containerId="abc123def456" agentId="host-1" />);
    expect(await screen.findByText('Log streaming is unavailable')).toBeInTheDocument();
    expect(screen.getByText('Host agent is too old for log streaming')).toBeInTheDocument();
  });
});
