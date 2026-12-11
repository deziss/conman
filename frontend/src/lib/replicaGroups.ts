import api from '../services/api';
import type { Host } from '../types/host';
import type {
  ReplicaDeleteMode,
  ReplicaDeleteResponse,
  ReplicaFieldError,
  ReplicaGroup,
  ReplicaGroupDraft,
  ReplicaGroupUpdateBody,
  ReplicaGroupView,
  ReplicaGroupsResponse,
  ReplicaPort,
  ReplicaRestartPolicy,
  ReplicaScaleRequest,
  ReplicaGroupValidateBody,
  ReplicaValidateResponse,
} from '../types/replicaGroups';
import { getHostCapability } from './containerActions';

/** Largest desired replica count the server accepts. */
export const REPLICA_MAX_DESIRED = 100;
export const REPLICA_NAME_PATTERN = /^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$/;
export const REPLICA_RESTART_POLICIES: ReplicaRestartPolicy[] = ['unless-stopped', 'always', 'on-failure', 'no'];
export const REPLICA_STRATEGIES = ['spread', 'pack'] as const;
export const REPLICA_LABEL_RESERVED_PREFIX = 'io.conman.';
/** Capability a placement host must report to create replicas. */
export const REPLICA_CREATE_CAPABILITY = 'container.create';

export const REPLICA_FEATURE_REASON = 'Replica groups are not included in this licence';
export const REPLICA_ROLE_REASON = 'Replica groups need the operator role or higher';

/** Key for errors that do not belong to one input. */
export const FORM_ERROR_KEY = 'form';
export type FieldErrors = Record<string, string>;

const enc = encodeURIComponent;
const BASE = '/replica-groups';

/** Relative API path (under /api/v1) for one group, or one of its operations. */
export const replicaGroupPath = (id: number, op?: 'scale' | 'restart' | 'pause' | 'resume'): string =>
  op ? `${BASE}/${enc(String(id))}/${op}` : `${BASE}/${enc(String(id))}`;

// ---- Parsing helpers (pure, used by the form and the scale dialog) ----

/** Desired replica count: an integer from 0 to REPLICA_MAX_DESIRED. */
export const parseReplicaCount = (raw: string): { value: number } | { error: string } => {
  const trimmed = raw.trim();
  if (trimmed === '') return { error: 'Enter a number of replicas.' };
  if (!/^\d+$/.test(trimmed)) return { error: 'Replicas must be a whole number, 0 or more.' };
  const value = Number(trimmed);
  if (value > REPLICA_MAX_DESIRED) return { error: `At most ${REPLICA_MAX_DESIRED} replicas.` };
  return { value };
};

export const splitLines = (text: string): string[] =>
  text
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l !== '');

/** `[host:]container[/tcp|udp]`. A host port of 0, or none, means ephemeral. */
export const parsePortLine = (line: string): { port: ReplicaPort } | { error: string } => {
  const m = /^(?:(\d+):)?(\d+)(?:\/(tcp|udp))?$/i.exec(line.trim());
  if (!m) return { error: `"${line}" must be [host:]container[/tcp|udp].` };
  const hostPort = m[1] !== undefined ? Number(m[1]) : 0;
  const containerPort = Number(m[2]);
  if (containerPort < 1 || containerPort > 65535) return { error: `Container port in "${line}" must be 1 to 65535.` };
  if (hostPort > 65535) return { error: `Host port in "${line}" must be 0 to 65535 (0 picks a free port).` };
  return {
    port: {
      container_port: containerPort,
      host_port: hostPort,
      protocol: (m[3] ?? 'tcp').toLowerCase() as ReplicaPort['protocol'],
    },
  };
};

export const formatPort = (p: ReplicaPort): string =>
  `${p.host_port ? `${p.host_port}:` : ''}${p.container_port}${p.protocol && p.protocol !== 'tcp' ? `/${p.protocol}` : ''}`;

/** Where a replica group's error should be shown, from the server's dotted field path. */
export const REPLICA_FIELD_KEYS = [
  'name',
  'namespace',
  'template.image',
  'template.cmd',
  'template.env',
  'template.ports',
  'template.volumes',
  'template.labels',
  'template.resources.cpus',
  'template.resources.memory_mb',
  'template.restart_policy',
  'template.network',
  'placement.host_ids',
  'placement.strategy',
  'desired',
  'update.max_unavailable',
  'update.pause_seconds',
];

/** Maps the server's field paths onto form keys. `ports[1].host_port` lands on `template.ports`. Unknown paths return null. */
export const resolveFieldKey = (raw: string): string | null => {
  const field = raw.replace(/\[\d+\]/g, '');
  return REPLICA_FIELD_KEYS.find((k) => field === k || field.startsWith(`${k}.`)) ?? null;
};

/** Server validation errors as form errors. Unmatched paths go to the form-level key. */
export const mapServerFieldErrors = (errors: ReplicaFieldError[] | undefined): FieldErrors => {
  const out: FieldErrors = {};
  for (const e of errors ?? []) {
    const key = resolveFieldKey(e.field ?? '') ?? FORM_ERROR_KEY;
    if (!(key in out)) out[key] = e.message;
    else if (key === FORM_ERROR_KEY) out[key] = `${out[key]} ${e.message}`;
  }
  return out;
};

// ---- Form state and draft building ----

export interface ReplicaFormState {
  name: string;
  namespace: string;
  image: string;
  /** One argument per line. */
  cmd: string;
  /** One `KEY=value` per line. */
  env: string;
  /** One `[host:]container[/proto]` per line. */
  ports: string;
  /** One `src:dst[:ro]` per line. */
  volumes: string;
  /** One `key=value` per line. */
  labels: string;
  cpus: string;
  memoryMb: string;
  restartPolicy: string;
  network: string;
  hostIds: string[];
  strategy: string;
  desired: string;
  maxUnavailable: string;
  pauseSeconds: string;
}

export const emptyReplicaForm = (namespace = 'default'): ReplicaFormState => ({
  name: '',
  namespace,
  image: '',
  cmd: '',
  env: '',
  ports: '',
  volumes: '',
  labels: '',
  cpus: '',
  memoryMb: '',
  restartPolicy: 'unless-stopped',
  network: '',
  hostIds: [],
  strategy: 'spread',
  desired: '1',
  maxUnavailable: '1',
  pauseSeconds: '0',
});

export const replicaFormFromGroup = (g: ReplicaGroup): ReplicaFormState => ({
  name: g.name,
  namespace: g.namespace,
  image: g.template.image ?? '',
  cmd: (g.template.cmd ?? []).join('\n'),
  env: (g.template.env ?? []).join('\n'),
  ports: (g.template.ports ?? []).map(formatPort).join('\n'),
  volumes: (g.template.volumes ?? []).join('\n'),
  labels: Object.entries(g.template.labels ?? {})
    .map(([k, v]) => `${k}=${v}`)
    .join('\n'),
  cpus: g.template.resources?.cpus ? String(g.template.resources.cpus) : '',
  memoryMb: g.template.resources?.memory_mb ? String(g.template.resources.memory_mb) : '',
  restartPolicy: g.template.restart_policy || 'unless-stopped',
  network: g.template.network ?? '',
  hostIds: [...(g.placement.host_ids ?? [])],
  strategy: g.placement.strategy || 'spread',
  desired: String(g.desired),
  maxUnavailable: String(g.update?.max_unavailable ?? 1),
  pauseSeconds: String(g.update?.pause_seconds ?? 0),
});

const parseWhole = (raw: string, fallback: number, min: number, label: string): { value: number } | { error: string } => {
  const t = raw.trim();
  if (t === '') return { value: fallback };
  if (!/^\d+$/.test(t)) return { error: `${label} must be a whole number.` };
  const v = Number(t);
  if (v < min) return { error: `${label} must be at least ${min}.` };
  return { value: v };
};

/** Whether a host is a containerd host whose nerdctl is missing (ports and custom networks unavailable). */
export const containerdWithoutNerdctl = (host: Host | null | undefined): boolean => {
  const runtime = host?.runtime_type ?? host?.host_info?.runtime_type;
  const cap = host?.host_info?.capabilities?.[REPLICA_CREATE_CAPABILITY];
  return runtime === 'containerd' && !!cap && cap.supported && !!cap.via && cap.via !== 'nerdctl';
};

/** One-line capability hint for a placement host checkbox. */
export const hostCreateHint = (host: Host | null | undefined): { tone: 'ok' | 'warn' | 'block'; text: string } => {
  if (!host) return { tone: 'block', text: 'Not in the dashboard host list' };
  const cap = getHostCapability(host, REPLICA_CREATE_CAPABILITY);
  if (!cap.supported) return { tone: 'block', text: cap.reason ?? 'This host cannot create containers' };
  if (containerdWithoutNerdctl(host)) {
    return { tone: 'warn', text: 'containerd without nerdctl: no ports or custom network' };
  }
  return { tone: 'ok', text: 'Can create containers' };
};

export interface ReplicaDraftResult {
  draft: ReplicaGroupDraft | null;
  errors: FieldErrors;
}

/**
 * Turns form text into a request body and checks what can be checked without the server.
 * The server stays the authority: its /validate answer is still required before a save.
 */
export const buildReplicaDraft = (f: ReplicaFormState, hosts: Host[]): ReplicaDraftResult => {
  const errors: FieldErrors = {};
  const set = (key: string, message: string) => {
    if (!(key in errors)) errors[key] = message;
  };

  const name = f.name.trim();
  if (name === '') set('name', 'Name is required.');
  else if (!REPLICA_NAME_PATTERN.test(name)) {
    set('name', 'Use lowercase letters, digits and hyphens, starting and ending with a letter or digit (at most 42 characters).');
  }
  const namespace = f.namespace.trim() || 'default';
  if (!REPLICA_NAME_PATTERN.test(namespace)) {
    set('namespace', 'Use lowercase letters, digits and hyphens, starting and ending with a letter or digit (at most 42 characters).');
  }

  const image = f.image.trim();
  if (image === '') set('template.image', 'Image is required.');

  const cmd = splitLines(f.cmd);

  const env: string[] = [];
  for (const line of splitLines(f.env)) {
    if (/^[^=\s]+=/.test(line)) env.push(line);
    else set('template.env', `"${line}" must be KEY=value.`);
  }

  const ports: ReplicaPort[] = [];
  for (const line of splitLines(f.ports)) {
    const parsed = parsePortLine(line);
    if ('error' in parsed) set('template.ports', parsed.error);
    else ports.push(parsed.port);
  }

  const volumes: string[] = [];
  for (const line of splitLines(f.volumes)) {
    if (/^[^:\s]+:[^:\s]+(:(ro|rw))?$/.test(line)) volumes.push(line);
    else set('template.volumes', `"${line}" must be src:dst or src:dst:ro.`);
  }

  const labels: Record<string, string> = {};
  for (const line of splitLines(f.labels)) {
    const m = /^([^=\s]+)=(.*)$/.exec(line);
    if (!m) set('template.labels', `"${line}" must be key=value.`);
    else if (m[1].startsWith(REPLICA_LABEL_RESERVED_PREFIX)) {
      set('template.labels', `"${m[1]}": the ${REPLICA_LABEL_RESERVED_PREFIX} prefix is reserved for Conman.`);
    } else labels[m[1]] = m[2];
  }

  let cpus = 0;
  const cpuRaw = f.cpus.trim();
  if (cpuRaw !== '') {
    if (!/^\d+(\.\d+)?$/.test(cpuRaw)) set('template.resources.cpus', 'CPUs must be a number, 0 or more.');
    else cpus = Number(cpuRaw);
  }
  let memoryMb = 0;
  const memRaw = f.memoryMb.trim();
  if (memRaw !== '') {
    const parsed = parseWhole(memRaw, 0, 0, 'Memory (MB)');
    if ('error' in parsed) set('template.resources.memory_mb', parsed.error);
    else memoryMb = parsed.value;
  }

  if (!REPLICA_RESTART_POLICIES.includes(f.restartPolicy as ReplicaRestartPolicy)) {
    set('template.restart_policy', 'Choose a restart policy.');
  }
  const network = f.network.trim();

  const hostIds = [...f.hostIds];
  if (hostIds.length === 0) set('placement.host_ids', 'Pick at least one host.');
  if (!(REPLICA_STRATEGIES as readonly string[]).includes(f.strategy)) set('placement.strategy', 'Choose spread or pack.');
  for (const id of hostIds) {
    const host = hosts.find((h) => h.id === id);
    if (!host) {
      set('placement.host_ids', `Host ${id} is not in the dashboard host list.`);
      continue;
    }
    const cap = getHostCapability(host, REPLICA_CREATE_CAPABILITY);
    if (!cap.supported) set('placement.host_ids', `${host.name} cannot create containers: ${cap.reason ?? 'not supported'}`);
    if (containerdWithoutNerdctl(host)) {
      if (ports.length > 0) {
        set('template.ports', `${host.name} runs containerd without nerdctl, so it cannot publish ports.`);
      } else if (network !== '' && network !== 'host') {
        set('template.network', `${host.name} runs containerd without nerdctl, so only the host network is available.`);
      }
    }
  }

  const desiredParsed = parseReplicaCount(f.desired);
  let desired = 0;
  if ('error' in desiredParsed) set('desired', desiredParsed.error);
  else desired = desiredParsed.value;

  if (ports.some((p) => p.host_port > 0) && desired > hostIds.length && hostIds.length > 0) {
    set(
      'template.ports',
      `A fixed host port allows one replica per host, so desired must be at most ${hostIds.length} (the hosts selected).`,
    );
  }

  const maxUnavailable = parseWhole(f.maxUnavailable, 1, 1, 'Max unavailable');
  if ('error' in maxUnavailable) set('update.max_unavailable', maxUnavailable.error);
  const pauseSeconds = parseWhole(f.pauseSeconds, 0, 0, 'Pause between batches (seconds)');
  if ('error' in pauseSeconds) set('update.pause_seconds', pauseSeconds.error);

  if (Object.keys(errors).length > 0 || 'error' in maxUnavailable || 'error' in pauseSeconds) {
    return { draft: null, errors };
  }

  const draft: ReplicaGroupDraft = {
    name,
    namespace,
    template: {
      image,
      cmd,
      env,
      ports,
      volumes,
      labels,
      resources: { cpus, memory_mb: memoryMb },
      restart_policy: f.restartPolicy,
      ...(network !== '' ? { network } : {}),
    },
    placement: { host_ids: hostIds, strategy: f.strategy },
    desired,
    update: { max_unavailable: maxUnavailable.value, pause_seconds: pauseSeconds.value },
  };
  return { draft, errors };
};

/** PUT body: the draft without the group's identity (name and namespace). */
export const replicaUpdateBody = (draft: ReplicaGroupDraft): ReplicaGroupUpdateBody => ({
  template: draft.template,
  placement: draft.placement,
  update: draft.update,
  desired: draft.desired,
});

// ---- Errors from axios responses ----

export const replicaErrorBody = (err: unknown): { status?: number; errors: ReplicaFieldError[]; message?: string } | null => {
  const response = (err as { response?: { status?: number; data?: unknown } } | undefined)?.response;
  if (!response) return null;
  const data = response.data as { error?: string; errors?: ReplicaFieldError[] } | undefined;
  return {
    status: response.status,
    errors: Array.isArray(data?.errors) ? data.errors : [],
    message: typeof data?.error === 'string' ? data.error : undefined,
  };
};

// ---- Access and capacity gating ----

/** `role` claim of the stored JWT, or null when there is no readable token. */
export const replicaRoleFromToken = (token: string | null): string | null => {
  if (!token) return null;
  const payload = token.split('.')[1];
  if (!payload) return null;
  try {
    const json = JSON.parse(atob(payload.replace(/-/g, '+').replace(/_/g, '/'))) as { role?: unknown };
    return typeof json.role === 'string' ? json.role : null;
  } catch {
    return null;
  }
};

/**
 * Viewers are read-only for replica groups. Any other role, or an unreadable token, is left to the
 * server to decide: the UI only hides what is known to be refused.
 */
export const canWriteReplicaGroups = (): boolean => {
  const token = typeof localStorage !== 'undefined' ? localStorage.getItem('token') : null;
  return replicaRoleFromToken(token) !== 'viewer';
};

export const replicaAccessBlockReason = (opts: { entitled: boolean; canWrite: boolean }): string | null => {
  if (!opts.entitled) return REPLICA_FEATURE_REASON;
  if (!opts.canWrite) return REPLICA_ROLE_REASON;
  return null;
};

/** Why scale or restart would fail for lack of a capable placement host, or null. */
export const replicaCapacityBlockReason = (group: ReplicaGroup, hosts: Host[]): string | null => {
  const placed = group.placement.host_ids
    .map((id) => hosts.find((h) => h.id === id))
    .filter((h): h is Host => h !== undefined);
  if (placed.length === 0) return 'None of the placement hosts is in the dashboard host list';
  if (placed.some((h) => getHostCapability(h, REPLICA_CREATE_CAPABILITY).supported)) return null;
  return getHostCapability(placed[0], REPLICA_CREATE_CAPABILITY).reason ?? 'Placement hosts cannot create containers';
};

/** The group a workload in a namespace belongs to. Names are unique within a namespace. */
export const findReplicaGroup = (groups: ReplicaGroupView[], namespace: string, name: string): ReplicaGroupView | undefined =>
  groups.find((g) => g.namespace === namespace && g.name === name);

/** Namespace from a `conman/<ns>` scope key, or '' for other scopes. */
export const replicaNamespaceFromKey = (key: string): string => (key.startsWith('conman/') ? key.slice('conman/'.length) : '');

// ---- API wrappers ----

export const listReplicaGroups = async (): Promise<ReplicaGroupView[]> => {
  const { data } = await api.get<ReplicaGroupsResponse>(BASE);
  return Array.isArray(data?.groups) ? data.groups : [];
};

/** Pass `groupId` when editing: the server then excludes that group from the duplicate-name check. */
export const validateReplicaGroup = async (draft: ReplicaGroupDraft, groupId?: number): Promise<ReplicaValidateResponse> => {
  const body: ReplicaGroupValidateBody = groupId !== undefined ? { ...draft, id: groupId } : draft;
  const { data } = await api.post<ReplicaValidateResponse>(`${BASE}/validate`, body);
  return { ok: data?.ok ?? false, errors: Array.isArray(data?.errors) ? data.errors : [] };
};

export const createReplicaGroup = async (draft: ReplicaGroupDraft): Promise<ReplicaGroupView> => {
  const { data } = await api.post<ReplicaGroupView>(BASE, draft);
  return data;
};

export const updateReplicaGroup = async (id: number, body: ReplicaGroupUpdateBody): Promise<ReplicaGroupView> => {
  const { data } = await api.put<ReplicaGroupView>(replicaGroupPath(id), body);
  return data;
};

export const scaleReplicaGroup = (id: number, replicas: number) =>
  api.post(replicaGroupPath(id, 'scale'), { replicas } satisfies ReplicaScaleRequest);

export const restartReplicaGroup = (id: number) => api.post(replicaGroupPath(id, 'restart'));

export const pauseReplicaGroup = (id: number) => api.post(replicaGroupPath(id, 'pause'));

export const resumeReplicaGroup = (id: number) => api.post(replicaGroupPath(id, 'resume'));

export const deleteReplicaGroup = (id: number, mode: ReplicaDeleteMode) =>
  api.delete<ReplicaDeleteResponse>(`${replicaGroupPath(id)}?containers=${mode}`);
