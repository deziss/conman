/**
 * Client for the host-level containerd bootstrap.
 *
 * The setup call streams NDJSON (one JSON object per line) rather than replying
 * once, so it cannot go through the axios instance: axios buffers the body. This
 * uses fetch + a ReadableStream and hands each parsed event to a callback as it
 * arrives, which is what keeps the progress live.
 */
import { getApiErrorMessage } from '../services/api';

export interface RuntimeInstallStatus {
  base_metal?: boolean;
  containerd_found?: boolean;
  can_install?: boolean;
  reason?: string;
  /**
   * OCI runtime engine the agent execs containers with ("crun" | "runc").
   * Distinct from containerd_found on purpose: containerd is the daemon and the
   * engine is what actually starts a container, so a host can report a live
   * containerd endpoint and still have no engine to run anything with.
   */
  oci_engine?: string;
}

export interface ContainerdStatus {
  runtime_status?: RuntimeInstallStatus;
  endpoint?: string;
  version?: string;
  goos?: string;
  goarch?: string;
  bootstrap_enabled?: boolean;
  override_env?: string;
  /** Engine this host would use, and where it was found. */
  engine?: string;
  engine_path?: string;
  /** Why no engine applies (Windows) or why an existing one was reused. */
  engine_note?: string;
  /** Variable an operator sets to choose the engine; echoed on refusal. */
  engine_env?: string;
}

export interface InstallProgress {
  stage: string;
  status: 'start' | 'progress' | 'done' | 'error' | string;
  message: string;
}

const API_BASE = '/api/v1';

const authHeaders = (): Record<string, string> => {
  const headers: Record<string, string> = { Accept: 'application/json' };
  const token = typeof localStorage !== 'undefined' ? localStorage.getItem('token') : null;
  if (token) headers.Authorization = `Bearer ${token}`;
  return headers;
};

/** Reads the agent's verdict. Nothing is offered unless can_install is true. */
export const canOfferContainerdInstall = (status?: RuntimeInstallStatus): boolean =>
  Boolean(status?.can_install && status?.base_metal && !status?.containerd_found);

export async function fetchContainerdStatus(hostId: string): Promise<ContainerdStatus> {
  const res = await fetch(`${API_BASE}/hosts/${encodeURIComponent(hostId)}/system/containerd/status`, {
    headers: authHeaders(),
  });
  if (!res.ok) throw new Error(await getApiErrorMessage({ response: { data: await res.text() } }, 'Failed to read containerd status'));
  return (await res.json()) as ContainerdStatus;
}

/**
 * Runs the install and invokes onProgress for every NDJSON line as it lands.
 * Resolves when the stream ends; rejects on a non-2xx status or a transport
 * failure. A 4xx gate answer (bootstrap disabled, not base metal, not elevated)
 * arrives as a normal JSON error, not a stream.
 */
export async function streamContainerdSetup(
  hostId: string,
  onProgress: (event: InstallProgress) => void,
  signal?: AbortSignal,
): Promise<void> {
  const res = await fetch(`${API_BASE}/hosts/${encodeURIComponent(hostId)}/system/containerd/setup`, {
    method: 'POST',
    headers: { ...authHeaders(), 'Content-Type': 'application/json' },
    body: '{}',
    signal,
  });

  if (!res.ok) {
    const body = await res.text();
    throw new Error(getApiErrorMessage({ response: { data: body } }, `Containerd install failed (HTTP ${res.status})`));
  }
  if (!res.body) {
    throw new Error('The server did not stream install progress');
  }

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    // NDJSON: complete lines only. The tail is kept until its newline arrives.
    let nl = buffer.indexOf('\n');
    while (nl >= 0) {
      const line = buffer.slice(0, nl).trim();
      buffer = buffer.slice(nl + 1);
      if (line) emitLine(line, onProgress);
      nl = buffer.indexOf('\n');
    }
  }
  if (buffer.trim()) emitLine(buffer.trim(), onProgress);
}

function emitLine(line: string, onProgress: (event: InstallProgress) => void) {
  try {
    const parsed = JSON.parse(line) as InstallProgress;
    if (parsed && typeof parsed.message === 'string') onProgress(parsed);
  } catch {
    // A non-JSON line (an agent panic, a proxy error page) is not progress.
    onProgress({ stage: 'stream', status: 'progress', message: line });
  }
}

/** Human-readable one-liner for a refused install. */
export const installBlockedReason = (status?: RuntimeInstallStatus): string =>
  status?.reason || 'This host cannot be offered a containerd install.';
