import { describe, it, expect } from 'vitest';
import type { Host } from '../types/host';
import type { ReplicaGroup } from '../types/replicaGroups';
import {
  REPLICA_MAX_DESIRED,
  buildReplicaDraft,
  canWriteReplicaGroups,
  containerdWithoutNerdctl,
  emptyReplicaForm,
  findReplicaGroup,
  hostCreateHint,
  mapServerFieldErrors,
  parsePortLine,
  parseReplicaCount,
  replicaAccessBlockReason,
  replicaCapacityBlockReason,
  replicaFormFromGroup,
  replicaGroupPath,
  replicaNamespaceFromKey,
  replicaRoleFromToken,
  replicaUpdateBody,
  REPLICA_FEATURE_REASON,
  REPLICA_ROLE_REASON,
} from './replicaGroups';

const host = (over: Record<string, unknown> = {}): Host =>
  ({
    id: 'h1',
    name: 'alpha',
    status: 'online',
    host_info: { capabilities: { 'container.create': { supported: true, via: 'native' } } },
    ...over,
  }) as unknown as Host;

const hosts: Host[] = [host({ id: 'h1', name: 'alpha' }), host({ id: 'h2', name: 'beta' })];

/** A form that builds cleanly against `hosts`. Tests override one field at a time. */
const valid = (over: Partial<ReturnType<typeof emptyReplicaForm>> = {}) => ({
  ...emptyReplicaForm(),
  name: 'web',
  image: 'nginx:1.27',
  hostIds: ['h1'],
  desired: '2',
  ...over,
});

describe('parseReplicaCount (scale bounds)', () => {
  it('accepts whole numbers from 0 to the maximum', () => {
    expect(parseReplicaCount('0')).toEqual({ value: 0 });
    expect(parseReplicaCount(' 100 ')).toEqual({ value: 100 });
    expect(REPLICA_MAX_DESIRED).toBe(100);
  });

  it('rejects 101, negatives, fractions and blanks', () => {
    expect(parseReplicaCount('101')).toEqual({ error: 'At most 100 replicas.' });
    expect(parseReplicaCount('-1')).toEqual({ error: 'Replicas must be a whole number, 0 or more.' });
    expect(parseReplicaCount('2.5')).toEqual({ error: 'Replicas must be a whole number, 0 or more.' });
    expect(parseReplicaCount('  ')).toEqual({ error: 'Enter a number of replicas.' });
  });
});

describe('parsePortLine', () => {
  it('reads host:container/proto and treats a missing host port as ephemeral', () => {
    expect(parsePortLine('8080:80/udp')).toEqual({ port: { container_port: 80, host_port: 8080, protocol: 'udp' } });
    expect(parsePortLine('80')).toEqual({ port: { container_port: 80, host_port: 0, protocol: 'tcp' } });
    expect(parsePortLine('0:443')).toEqual({ port: { container_port: 443, host_port: 0, protocol: 'tcp' } });
  });

  it('rejects out-of-range ports and malformed lines', () => {
    expect(parsePortLine('0')).toHaveProperty('error');
    expect(parsePortLine('70000')).toHaveProperty('error');
    expect(parsePortLine('8080:99999')).toHaveProperty('error');
    expect(parsePortLine('http')).toHaveProperty('error');
  });
});

describe('buildReplicaDraft (local validation)', () => {
  it('builds a draft from a valid form', () => {
    const { draft, errors } = buildReplicaDraft(valid({ env: 'A=1\n', labels: 'team=ops', ports: '8080:80', desired: '1' }), hosts);
    expect(errors).toEqual({});
    expect(draft).toMatchObject({
      name: 'web',
      namespace: 'default',
      desired: 1,
      placement: { host_ids: ['h1'], strategy: 'spread' },
      update: { max_unavailable: 1, pause_seconds: 0 },
      template: {
        image: 'nginx:1.27',
        env: ['A=1'],
        labels: { team: 'ops' },
        ports: [{ container_port: 80, host_port: 8080, protocol: 'tcp' }],
        restart_policy: 'unless-stopped',
      },
    });
    expect(draft?.template).not.toHaveProperty('network');
  });

  it('requires a name, an image and at least one host', () => {
    const { draft, errors } = buildReplicaDraft(valid({ name: '', image: ' ', hostIds: [] }), hosts);
    expect(draft).toBeNull();
    expect(errors.name).toBe('Name is required.');
    expect(errors['template.image']).toBe('Image is required.');
    expect(errors['placement.host_ids']).toBe('Pick at least one host.');
  });

  it('rejects names outside the contract pattern', () => {
    for (const bad of ['Web', '-web', 'web-', 'a'.repeat(43)]) {
      const { errors } = buildReplicaDraft(valid({ name: bad }), hosts);
      expect(errors.name, bad).toBeDefined();
    }
  });

  it('rejects io.conman. label keys and malformed env, volumes and ports', () => {
    const { errors } = buildReplicaDraft(
      valid({ labels: 'io.conman.x=1', env: 'NOEQUALS', volumes: 'just-one', ports: 'http' }),
      hosts,
    );
    expect(errors['template.labels']).toMatch(/reserved/);
    expect(errors['template.env']).toMatch(/KEY=value/);
    expect(errors['template.volumes']).toMatch(/src:dst/);
    expect(errors['template.ports']).toMatch(/\[host:\]container/);
  });

  it('enforces the 0..100 desired bound', () => {
    expect(buildReplicaDraft(valid({ desired: '101' }), hosts).errors.desired).toBe('At most 100 replicas.');
  });

  it('refuses a fixed host port when desired exceeds the hosts selected', () => {
    const { errors } = buildReplicaDraft(valid({ ports: '8080:80', desired: '2', hostIds: ['h1'] }), hosts);
    expect(errors['template.ports']).toMatch(/at most 1/);
  });

  it('refuses a host that cannot create containers, with the host reason', () => {
    const blocked = [host({ id: 'h3', name: 'gamma', host_info: { capabilities: { 'container.create': { supported: false, reason: 'no create here' } } } as never })];
    const { errors } = buildReplicaDraft(valid({ hostIds: ['h3'] }), blocked);
    expect(errors['placement.host_ids']).toBe('gamma cannot create containers: no create here');
  });

  it('refuses ports and custom networks on containerd without nerdctl', () => {
    const cd = [host({ id: 'c1', name: 'cd', runtime_type: 'containerd', host_info: { capabilities: { 'container.create': { supported: true, via: 'cli' } } } as never })];
    expect(containerdWithoutNerdctl(cd[0])).toBe(true);
    expect(buildReplicaDraft(valid({ hostIds: ['c1'], ports: '80' }), cd).errors['template.ports']).toMatch(/without nerdctl/);
    expect(buildReplicaDraft(valid({ hostIds: ['c1'], network: 'corp' }), cd).errors['template.network']).toMatch(/host network/);
    expect(buildReplicaDraft(valid({ hostIds: ['c1'], network: 'host' }), cd).draft).not.toBeNull();
  });

  it('round-trips an existing group through the edit form', () => {
    const group = {
      id: 7,
      name: 'api',
      namespace: 'shop',
      template: {
        image: 'api:2',
        cmd: ['serve', '--port', '80'],
        env: ['MODE=prod'],
        ports: [{ container_port: 80, host_port: 0, protocol: 'tcp' as const }],
        volumes: ['/data:/data:ro'],
        labels: { team: 'ops' },
        resources: { cpus: 0.5, memory_mb: 256 },
        restart_policy: 'always',
      },
      placement: { host_ids: ['h2'], strategy: 'pack' },
      desired: 3,
      update: { max_unavailable: 2, pause_seconds: 5 },
      paused: false,
      generation: 4,
      created_at: '',
      updated_at: '',
    } as ReplicaGroup;
    const form = replicaFormFromGroup(group);
    const { draft, errors } = buildReplicaDraft(form, hosts);
    expect(errors).toEqual({});
    expect(draft?.template.cmd).toEqual(['serve', '--port', '80']);
    expect(draft?.template.resources).toEqual({ cpus: 0.5, memory_mb: 256 });
    expect(draft?.update).toEqual({ max_unavailable: 2, pause_seconds: 5 });
    expect(replicaUpdateBody(draft!)).toEqual({
      template: draft!.template,
      placement: draft!.placement,
      update: draft!.update,
      desired: 3,
    });
  });
});

describe('server field errors', () => {
  it('maps dotted and indexed server paths onto the matching form key', () => {
    const mapped = mapServerFieldErrors([
      { field: 'name', message: 'name taken' },
      { field: 'template.ports[1].host_port', message: 'collides with web' },
      { field: 'placement.host_ids', message: 'host gamma lacks container.create' },
    ]);
    expect(mapped).toEqual({
      name: 'name taken',
      'template.ports': 'collides with web',
      'placement.host_ids': 'host gamma lacks container.create',
    });
  });

  it('sends paths it does not know to the form-level error', () => {
    expect(mapServerFieldErrors([{ field: 'replicas', message: 'bad scale' }])).toEqual({ form: 'bad scale' });
  });
});

describe('gating helpers', () => {
  it('reports the feature before the role', () => {
    expect(replicaAccessBlockReason({ entitled: false, canWrite: false })).toBe(REPLICA_FEATURE_REASON);
    expect(replicaAccessBlockReason({ entitled: true, canWrite: false })).toBe(REPLICA_ROLE_REASON);
    expect(replicaAccessBlockReason({ entitled: true, canWrite: true })).toBeNull();
  });

  it('reads the role claim from a stored token and treats viewers as read-only', () => {
    const b64 = (o: object) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_');
    const token = `${b64({ alg: 'HS256' })}.${b64({ role: 'viewer' })}.sig`;
    expect(replicaRoleFromToken(token)).toBe('viewer');
    expect(replicaRoleFromToken('not-a-token')).toBeNull();
    expect(replicaRoleFromToken(null)).toBeNull();

    localStorage.setItem('token', token);
    expect(canWriteReplicaGroups()).toBe(false);
    localStorage.setItem('token', `${b64({ alg: 'HS256' })}.${b64({ role: 'operator' })}.sig`);
    expect(canWriteReplicaGroups()).toBe(true);
    localStorage.removeItem('token');
  });

  it('blocks scale when no placement host can create containers', () => {
    const group = { placement: { host_ids: ['h1'], strategy: 'spread' } } as ReplicaGroup;
    expect(replicaCapacityBlockReason(group, hosts)).toBeNull();
    expect(replicaCapacityBlockReason(group, [])).toMatch(/None of the placement hosts is in the dashboard host list/);
    const noCreate = [host({ id: 'h1', host_info: { capabilities: { 'container.create': { supported: false, reason: 'swarm only' } } } as never })];
    expect(replicaCapacityBlockReason(group, noCreate)).toBe('swarm only');
  });

  it('hints per host: ok, unsupported and containerd without nerdctl', () => {
    expect(hostCreateHint(hosts[0]).tone).toBe('ok');
    expect(hostCreateHint(null).tone).toBe('block');
    const cd = host({ runtime_type: 'containerd', host_info: { capabilities: { 'container.create': { supported: true, via: 'cli' } } } as never });
    expect(hostCreateHint(cd)).toEqual({ tone: 'warn', text: 'containerd without nerdctl: no ports or custom network' });
  });

  it('finds a group by namespace and workload name, and derives the namespace from the scope key', () => {
    const groups = [{ id: 1, name: 'web', namespace: 'shop' }, { id: 2, name: 'web', namespace: 'blog' }] as never[];
    expect(findReplicaGroup(groups, 'blog', 'web')).toMatchObject({ id: 2 });
    expect(findReplicaGroup(groups, 'other', 'web')).toBeUndefined();
    expect(replicaNamespaceFromKey('conman/shop')).toBe('shop');
    expect(replicaNamespaceFromKey('swarm/c1/shop')).toBe('');
    expect(replicaGroupPath(9, 'scale')).toBe('/replica-groups/9/scale');
  });
});
