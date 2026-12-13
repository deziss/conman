import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { canOfferContainerdInstall, streamContainerdSetup, installBlockedReason } from './containerdInstall';

describe('canOfferContainerdInstall', () => {
  it('offers the install only for a known bare-metal host without containerd', () => {
    expect(
      canOfferContainerdInstall({ base_metal: true, containerd_found: false, can_install: true }),
    ).toBe(true);
  });

  it('offers nothing when the agent reported nothing', () => {
    // Old agents omit runtime_install entirely; that must not become a button.
    expect(canOfferContainerdInstall(undefined)).toBe(false);
    expect(canOfferContainerdInstall({})).toBe(false);
  });

  it('offers nothing when the host is not bare metal or the verdict is unknown', () => {
    expect(canOfferContainerdInstall({ base_metal: false, can_install: true })).toBe(false);
    // can_install is the fail-closed answer, so it alone gates the action.
    expect(canOfferContainerdInstall({ base_metal: false, can_install: false })).toBe(false);
  });

  it('offers nothing when containerd is already serving', () => {
    expect(
      canOfferContainerdInstall({ base_metal: true, containerd_found: true, can_install: false }),
    ).toBe(false);
  });

  it('is unaffected by the oci_engine field', () => {
    // oci_engine is informational: naming an engine never authorises an install.
    // A host that reports one is by definition already running containerd, so
    // the field must never turn a "false" into a button.
    expect(
      canOfferContainerdInstall({ base_metal: true, containerd_found: true, can_install: false, oci_engine: 'crun' }),
    ).toBe(false);
    expect(
      canOfferContainerdInstall({ base_metal: true, containerd_found: false, can_install: true, oci_engine: 'crun' }),
    ).toBe(true);
  });
});

describe('installBlockedReason', () => {
  it('surfaces the agent reason', () => {
    expect(installBlockedReason({ reason: 'not elevated' })).toBe('not elevated');
  });
  it('falls back when there is none', () => {
    expect(installBlockedReason()).toContain('cannot be offered');
  });
});

// A ReadableStream from a real Response body, fed with NDJSON chunks.
function streamOf(chunks: string[]) {
  const encoder = new TextEncoder();
  let i = 0;
  return new ReadableStream<Uint8Array>({
    pull(controller) {
      if (i < chunks.length) controller.enqueue(encoder.encode(chunks[i++]));
      else controller.close();
    },
  });
}

describe('streamContainerdSetup', () => {
  beforeEach(() => {
    localStorage.setItem('token', 'tok');
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it('posts to the host-scoped route with the bearer token', async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      body: streamOf(['{"stage":"plan","status":"done","message":"ok"}\n']),
    }));
    vi.stubGlobal('fetch', fetchMock);

    const events: string[] = [];
    await streamContainerdSetup('host 1', (e) => events.push(e.message));

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe('/api/v1/hosts/host%201/system/containerd/setup');
    expect(init.method).toBe('POST');
    expect((init.headers as Record<string, string>).Authorization).toBe('Bearer tok');
    expect(events).toEqual(['ok']);
  });

  it('parses NDJSON split across arbitrary chunk boundaries', async () => {
    // One event deliberately torn across three reads, plus a second event.
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      body: streamOf([
        '{"stage":"download","status":"s',
        'tart","message":"Downloading"}\n{"stage":"verify"',
        ',"status":"done","message":"Checksum ok"}\n',
      ]),
    }));
    vi.stubGlobal('fetch', fetchMock);

    const seen: { stage: string; status: string }[] = [];
    await streamContainerdSetup('h1', (e) => seen.push({ stage: e.stage, status: e.status }));

    expect(seen).toEqual([
      { stage: 'download', status: 'start' },
      { stage: 'verify', status: 'done' },
    ]);
  });

  it('surfaces a gate refusal as an error, not as progress', async () => {
    const fetchMock = vi.fn(async () => ({
      ok: false,
      status: 403,
      text: async () => JSON.stringify({ error: 'CONMAN_CONTAINERD_BOOTSTRAP is not enabled' }),
    }));
    vi.stubGlobal('fetch', fetchMock);

    const seen: string[] = [];
    await expect(streamContainerdSetup('h1', (e) => seen.push(e.message))).rejects.toThrow(
      /CONMAN_CONTAINERD_BOOTSTRAP/,
    );
    expect(seen).toEqual([]);
  });

  it('passes through a non-JSON line instead of dropping it', async () => {
    const fetchMock = vi.fn(async () => ({
      ok: true,
      status: 200,
      body: streamOf(['agent exploded\n']),
    }));
    vi.stubGlobal('fetch', fetchMock);

    const seen: { stage: string; message: string }[] = [];
    await streamContainerdSetup('h1', (e) => seen.push({ stage: e.stage, message: e.message }));
    expect(seen).toEqual([{ stage: 'stream', message: 'agent exploded' }]);
  });
});
