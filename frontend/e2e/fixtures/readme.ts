import type { Page } from '@playwright/test';
import type { Host } from '../../src/types/host';
import type { LicenseInfo } from '../../src/types/license';
import type {
  HistoryContainerPoint,
  HistoryDiskPoint,
  HistoryHostPoint,
  HistoryImagePoint,
  HistoryNetworkPoint,
  HistoryResponse,
  HistoryVolumePoint,
} from '../../src/types/reports';
import type { ScopeSummary } from '../../src/types/workloads';
import { PRO_LICENSE } from './license';
import { SCOPES, ago } from './scopes';

/**
 * Fixtures for the README screenshots (readme-screens.spec.ts).
 *
 * Everything here is invented. Hosts are prod-web-01, prod-db-01, staging-01 and
 * k8s-worker-03; images live under ghcr.io/acme; addresses are 10.0.x.x; the
 * admin is "Admin User" <admin@example.com>. Nothing was read from a real fleet.
 */

const GB = 1024 ** 3;
const MB = 1024 ** 2;

export const README_USER = { name: 'Admin User', email: 'admin@example.com' } as const;

export const README_LICENSE: LicenseInfo = {
  ...PRO_LICENSE,
  current_hosts: 4,
  license_key_masked: 'ACME-****-****-0000',
};

// ---------- hosts ----------

interface HostStats {
  cpu_percent: number;
  memory_percent: number;
  memory_used: number;
  memory_total: number;
  disk_percent: number;
  disk_used: number;
  disk_total: number;
}

type ReadmeHost = Host & { stats: HostStats };

interface HostSpec {
  id: string;
  name: string;
  runtime: 'docker' | 'podman' | 'containerd';
  runtimeVersion: string;
  cpus: number;
  stats: HostStats;
  containers: Array<{ name: string; image: string; state: 'running' | 'exited' }>;
  images: number;
  volumes: number;
}

// The dashboard card prints "<used> cores" next to "<total> cores" in a narrow box. Whole-number
// usage keeps both labels on one line (25% of 8 = 2, 38% of 8 = 3, 63% of 8 = 5, 25% of 16 = 4).
const stats = (
  cpu: number,
  memUsedGb: number,
  memTotalGb: number,
  diskUsedGb: number,
  diskTotalGb: number,
): HostStats => ({
  cpu_percent: cpu,
  memory_percent: (memUsedGb / memTotalGb) * 100,
  memory_used: memUsedGb * GB,
  memory_total: memTotalGb * GB,
  disk_percent: (diskUsedGb / diskTotalGb) * 100,
  disk_used: diskUsedGb * GB,
  disk_total: diskTotalGb * GB,
});

export const PROD_WEB_ID = 'agt-prod-web-01';

// Ids sort k8s-worker-03 < prod-db-01 < prod-web-01 < staging-01, which is the order the dashboard cards use.
const SPECS: HostSpec[] = [
  {
    id: 'agt-staging-01',
    name: 'staging-01',
    runtime: 'docker',
    runtimeVersion: '27.4.1',
    cpus: 8,
    stats: stats(25, 5.2, 16, 48, 250),
    containers: [
      { name: 'staging-web', image: 'ghcr.io/acme/web:2.9.0-rc1', state: 'running' },
      { name: 'staging-checkout', image: 'ghcr.io/acme/checkout:1.15.0-rc1', state: 'running' },
      { name: 'staging-db', image: 'postgres:16-alpine', state: 'running' },
      { name: 'staging-cache', image: 'redis:7.4-alpine', state: 'running' },
    ],
    images: 4,
    volumes: 1,
  },
  {
    id: PROD_WEB_ID,
    name: 'prod-web-01',
    runtime: 'docker',
    runtimeVersion: '27.4.1',
    cpus: 8,
    stats: stats(38, 18.6, 32, 208, 500),
    containers: [
      { name: 'edge-proxy', image: 'nginx:1.27-alpine', state: 'running' },
      { name: 'storefront-web', image: 'ghcr.io/acme/web:2.8.1', state: 'running' },
      { name: 'checkout-api', image: 'ghcr.io/acme/checkout:1.14.0', state: 'running' },
      { name: 'session-cache', image: 'redis:7.4-alpine', state: 'running' },
      { name: 'assets-cdn', image: 'ghcr.io/acme/assets:1.3.0', state: 'running' },
      { name: 'cert-renewer', image: 'certbot/certbot:v3.0.1', state: 'exited' },
    ],
    images: 7,
    volumes: 2,
  },
  {
    id: 'agt-prod-db-01',
    name: 'prod-db-01',
    runtime: 'podman',
    runtimeVersion: '5.3.1',
    cpus: 16,
    stats: stats(25, 46, 64, 1229, 2048),
    containers: [
      { name: 'orders-db', image: 'postgres:16-alpine', state: 'running' },
      { name: 'orders-db-replica', image: 'postgres:16-alpine', state: 'running' },
      { name: 'pgbouncer', image: 'edoburu/pgbouncer:v1.23.1', state: 'running' },
      { name: 'db-exporter', image: 'prometheuscommunity/postgres-exporter:v0.15.0', state: 'running' },
    ],
    images: 3,
    volumes: 3,
  },
  {
    id: 'agt-k8s-worker-03',
    name: 'k8s-worker-03',
    runtime: 'containerd',
    runtimeVersion: '2.0.2',
    cpus: 8,
    stats: stats(63, 21.2, 48, 258.3, 900),
    containers: [
      { name: 'payments-api', image: 'ghcr.io/acme/payments:3.2.0', state: 'running' },
      { name: 'payments-worker', image: 'ghcr.io/acme/payments-worker:3.2.0', state: 'running' },
      { name: 'coredns', image: 'registry.k8s.io/coredns/coredns:v1.11.3', state: 'running' },
      { name: 'kube-proxy', image: 'registry.k8s.io/kube-proxy:v1.31.4', state: 'running' },
      { name: 'billing-job', image: 'ghcr.io/acme/billing:0.9.0', state: 'exited' },
    ],
    images: 4,
    volumes: 2,
  },
];

const buildHost = (spec: HostSpec): ReadmeHost => ({
  id: spec.id,
  name: spec.name,
  status: 'healthy',
  mode: 'push',
  runtime_type: spec.runtime,
  agent_version: '2.5.0',
  last_heartbeat: new Date().toISOString(),
  last_report: new Date().toISOString(),
  stats: spec.stats,
  host_info: {
    hostname: spec.name,
    os: 'linux',
    runtime_type: spec.runtime,
    runtime_version: spec.runtimeVersion,
    kernel_version: '6.8.0-51-generic',
    cpus: spec.cpus,
    cpu_count: spec.cpus,
    memory_total: spec.stats.memory_total,
    mem_total: spec.stats.memory_total,
    ...(spec.runtime === 'containerd' ? { namespaces: ['k8s.io', 'default'] } : {}),
  },
  containers: spec.containers.map((c, i) => ({
    id: `${spec.id}-c${i}`,
    name: c.name,
    image: c.image,
    state: c.state,
    status: c.state === 'running' ? 'Up 3 days' : 'Exited (0) 2 hours ago',
  })),
  images: Array.from({ length: spec.images }, (_, i) => ({ id: `${spec.id}-i${i}` })),
  volumes: Array.from({ length: spec.volumes }, (_, i) => ({ name: `${spec.name}-vol${i}` })),
  networks: [],
});

/** Listed staging-01 first, as the previous screenshots did; the dashboard re-sorts by id. */
export const README_HOSTS: ReadmeHost[] = SPECS.map(buildHost);

// ---------- prod-web-01 containers and images ----------

const port = (pub: number, priv: number) => ({ IP: '0.0.0.0', PublicPort: pub, PrivatePort: priv, Type: 'tcp' });

interface WebContainer {
  name: string;
  image: string;
  state: 'running' | 'exited';
  status: string;
  cpu: string;
  mem: string;
  rx: number;
  tx: number;
  disk: string;
  ip: string;
  ports: Array<ReturnType<typeof port> | { PrivatePort: number; Type: string }>;
}

const WEB_CONTAINERS: WebContainer[] = [
  {
    name: 'edge-proxy',
    image: 'nginx:1.27-alpine',
    state: 'running',
    status: 'Up 12 days',
    cpu: '3.42%',
    mem: '84.31 MB',
    rx: 18.4 * GB,
    tx: 21.9 * GB,
    disk: '212.40 MB / 38.10 MB',
    ip: '10.0.4.2',
    ports: [port(80, 80), port(443, 443)],
  },
  {
    name: 'storefront-web',
    image: 'ghcr.io/acme/web:2.8.1',
    state: 'running',
    status: 'Up 12 days',
    cpu: '6.41%',
    mem: '552.87 MB',
    rx: 9.2 * GB,
    tx: 14.8 * GB,
    disk: '96.00 MB / 41.50 MB',
    ip: '10.0.4.3',
    ports: [{ PrivatePort: 3000, Type: 'tcp' }],
  },
  {
    name: 'checkout-api',
    image: 'ghcr.io/acme/checkout:1.14.0',
    state: 'running',
    status: 'Up 3 days',
    cpu: '10.32%',
    mem: '779.92 MB',
    rx: 6.7 * GB,
    tx: 3.9 * GB,
    disk: '48.20 MB / 120.70 MB',
    ip: '10.0.4.4',
    ports: [port(8080, 8080)],
  },
  {
    name: 'session-cache',
    image: 'redis:7.4-alpine',
    state: 'running',
    status: 'Up 12 days',
    cpu: '1.31%',
    mem: '142.08 MB',
    rx: 3.1 * GB,
    tx: 2.6 * GB,
    disk: '4.10 MB / 66.30 MB',
    ip: '10.0.4.5',
    ports: [{ PrivatePort: 6379, Type: 'tcp' }],
  },
  {
    name: 'assets-cdn',
    image: 'ghcr.io/acme/assets:1.3.0',
    state: 'running',
    status: 'Up 5 days',
    cpu: '1.87%',
    mem: '96.55 MB',
    rx: 1.4 * GB,
    tx: 11.2 * GB,
    disk: '305.90 MB / 9.80 MB',
    ip: '10.0.4.6',
    ports: [port(8081, 80)],
  },
  {
    name: 'cert-renewer',
    image: 'certbot/certbot:v3.0.1',
    state: 'exited',
    status: 'Exited (0) 2 hours ago',
    cpu: '0.00%',
    mem: '0 B',
    rx: 0,
    tx: 0,
    disk: '0 B / 0 B',
    ip: '',
    ports: [],
  },
];

const num = (v: string): number => parseFloat(v);

/**
 * Rows for GET /agents/{id}/containers, shaped like the agent proxy's enriched response.
 * `tick` counts polls: CPU and memory move a little with each one, so the grid view's
 * sparklines have a believable history to draw. The last tick lands on the base values.
 */
export function webContainerRows(tick: number) {
  const wave = (phase: number, amp: number) => Math.sin((tick + phase) * 0.9) * amp * Math.max(0, 1 - tick / 40);
  return WEB_CONTAINERS.map((c, i) => {
    const running = c.state === 'running';
    const cpu = running ? Math.max(0.2, num(c.cpu) + wave(i * 1.7, 2.4)) : 0;
    const mem = running ? num(c.mem) + wave(i * 2.3 + 1, num(c.mem) * 0.03) : 0;
    return {
      id: `3f9a1c${i}e7b2d4a58c1d09f6e3b7a2c4d8e5f1a0b9c6d3e2f4a5b6c7d8e9f0a1b2c3d4e${i}`.slice(0, 64),
      name: c.name,
      image: c.image,
      state: c.state,
      status: c.status,
      created: Math.floor(Date.now() / 1000) - 86400 * (running ? 12 : 1),
      ports: c.ports,
      ip_address: c.ip,
      labels: { 'com.docker.compose.project': 'storefront' },
      cpu_usage: running ? `${cpu.toFixed(2)}%` : c.cpu,
      memory_usage: running ? `${mem.toFixed(2)} MB` : c.mem,
      disk_io: c.disk,
      network_rx: c.rx,
      network_tx: c.tx,
      ownership: null,
    };
  });
}

const WEB_IMAGES = [
  { repo: 'ghcr.io/acme/web', tag: '2.8.1', size: 512 * MB, status: 'used' },
  { repo: 'ghcr.io/acme/web', tag: '2.7.4', size: 498 * MB, status: 'unused' },
  { repo: 'ghcr.io/acme/checkout', tag: '1.14.0', size: 386 * MB, status: 'used' },
  { repo: 'ghcr.io/acme/assets', tag: '1.3.0', size: 128 * MB, status: 'used' },
  { repo: 'certbot/certbot', tag: 'v3.0.1', size: 112 * MB, status: 'used' },
  { repo: 'redis', tag: '7.4-alpine', size: 61 * MB, status: 'used' },
  { repo: 'nginx', tag: '1.27-alpine', size: 52 * MB, status: 'used' },
].map((img, i) => ({
  id: `sha256:7c1e${i}b9d4f2a`,
  repo: img.repo,
  tags: [`${img.repo}:${img.tag}`],
  size: img.size,
  status: img.status,
}));

/** GET /agents/{id}: the host with its full container and image inventory, as the dashboard reads it. */
const webDetail = () => {
  const base = README_HOSTS.find((h) => h.id === PROD_WEB_ID)!;
  return { ...base, containers: webContainerRows(40), images: WEB_IMAGES };
};

// ---------- history ----------

/** Small deterministic PRNG so every run draws the same curves. */
function mulberry32(seed: number): () => number {
  let a = seed;
  return () => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const clamp = (v: number, lo: number, hi: number) => Math.min(hi, Math.max(lo, v));

/** 24 hours of 15-minute samples for prod-web-01. */
export function buildHistory(): HistoryResponse {
  const rnd = mulberry32(240412);
  const step = 900;
  const count = 96;
  const nowSec = Math.floor(Date.now() / 1000);
  const times = Array.from({ length: count }, (_, i) => nowSec - (count - 1 - i) * step);

  // A daytime load curve, so the host charts look like a real day instead of noise.
  const daily = (t: number) => 0.5 + 0.5 * Math.sin(((((t / 3600) % 24) - 9) / 24) * 2 * Math.PI);

  // cert-renewer is a short job: it runs for a few samples each day and is exited otherwise.
  const containers: HistoryContainerPoint[] = times.map((t, i) => {
    const jobRuns = i >= 85 && i <= 86;
    return { t, total: 6, running: jobRuns ? 6 : 5, stopped: jobRuns ? 0 : 1, paused: 0, restarting: 0, unhealthy: 0 };
  });

  const images: HistoryImagePoint[] = times.map((t, i) => {
    const pulled = i >= 40; // 2.8.1 pulled mid-window, leaving 2.7.4 unused
    return {
      t,
      count: pulled ? 7 : 6,
      size: pulled ? 1.75 * GB : 1.25 * GB,
      unused_count: pulled ? 1 : 0,
      unused_size: pulled ? 498 * MB : 0,
      dangling_count: 0,
      dangling_size: 0,
    };
  });

  const volumes: HistoryVolumePoint[] = times.map((t, i) => ({
    t,
    count: 2,
    size: 3.1 * GB + i * 3 * MB,
    unused_count: 0,
  }));

  const networks: HistoryNetworkPoint[] = times.map((t) => ({ t, count: 3 }));

  const disk: HistoryDiskPoint[] = times.map((t, i) => {
    const pct = 41.2 + (i / (count - 1)) * 0.9;
    return {
      t,
      host_used: (pct / 100) * 500 * GB,
      host_total: 500 * GB,
      host_percent: pct,
      images: i >= 40 ? 1.75 * GB : 1.25 * GB,
      containers: 0.4 * GB + (i % 8) * 4 * MB,
      volumes: 3.1 * GB + i * 3 * MB,
      build_cache: 0.8 * GB,
    };
  });

  const host: HistoryHostPoint[] = times.map((t, i) => {
    const load = daily(t);
    const deploy = i >= 56 && i <= 58 ? 22 : 0; // a deploy shows as a short CPU spike
    return {
      t,
      cpu_percent: clamp(22 + load * 18 + deploy + (rnd() - 0.5) * 7, 4, 96),
      memory_percent: clamp(55 + load * 3.5 + (rnd() - 0.5) * 1.4, 0, 100),
      memory_used: null,
      net_rx_rate: (0.5 + load * 1.6 + rnd() * 0.5) * MB,
      net_tx_rate: (0.4 + load * 1.2 + rnd() * 0.4) * MB,
      disk_read_rate: (0.15 + load * 0.9 + rnd() * 0.4) * MB,
      disk_write_rate: (0.4 + load * 1.8 + rnd() * 0.7) * MB,
      gpu_util: null,
      gpu_memory_used: null,
    };
  });

  return {
    from: new Date(times[0] * 1000).toISOString(),
    to: new Date(times[count - 1] * 1000).toISOString(),
    step,
    source: '5m',
    series: { containers, images, volumes, networks, disk, host },
  };
}

// ---------- namespaces ----------

const hostRef = (name: string) => {
  const h = README_HOSTS.find((x) => x.name === name)!;
  return { id: h.id, name: h.name };
};

/**
 * The shared scope fixtures, re-homed onto the README fleet: same counts, restarts
 * and CrashLoop, with hosts and cluster names swapped for prod-web-01 and friends.
 */
const SCOPE_REHOME: Record<string, Partial<ScopeSummary>> = {
  'k8s/demo-cluster/payments': {
    key: 'k8s/acme-prod/payments',
    cluster: 'acme-prod',
    hosts: [hostRef('k8s-worker-03')],
  },
  'k8s/demo-cluster/kube-system': {
    key: 'k8s/acme-prod/kube-system',
    cluster: 'acme-prod',
    hosts: [hostRef('k8s-worker-03')],
  },
  'swarm/swarm-demo-cluster/web': {
    key: 'swarm/acme-swarm/web',
    cluster: 'acme-swarm',
    hosts: [hostRef('prod-web-01'), hostRef('staging-01')],
  },
  'conman/demo': {
    key: 'conman/checkout',
    name: 'checkout',
    hosts: [hostRef('prod-web-01'), hostRef('k8s-worker-03')],
  },
  'podman/node-c/ingest-pod': {
    key: 'podman/prod-db-01/ingest-pod',
    hosts: [hostRef('prod-db-01')],
  },
  'compose/node-a/shop-demo': {
    key: 'compose/prod-web-01/storefront',
    name: 'storefront',
    hosts: [hostRef('prod-web-01')],
    containers: { running: 5, total: 6 },
    fresh: true,
    last_event_at: ago(7200),
  },
  'containerd/node-b/k8s.io': {
    key: 'containerd/k8s-worker-03/default',
    name: 'default',
    hosts: [hostRef('k8s-worker-03')],
  },
  'standalone/node-c': {
    key: 'standalone/staging-01',
    name: 'staging-01',
    hosts: [hostRef('staging-01')],
  },
};

export const README_SCOPES: ScopeSummary[] = SCOPES.map((s) => ({ ...s, ...SCOPE_REHOME[s.key] }));

// ---------- routing ----------

interface Reply {
  status?: number;
  body: unknown;
}

export interface ReadmeMockLog {
  unmatched: string[];
}

function resolve(method: string, path: string, polls: { containers: number }): Reply | undefined {
  if (method !== 'GET') return undefined;
  if (path === '/license') return { body: README_LICENSE };
  if (path === '/agents') return { body: README_HOSTS };
  if (path === '/scopes') return { body: { scopes: README_SCOPES } };
  if (path === `/agents/${PROD_WEB_ID}`) return { body: webDetail() };
  if (path === `/agents/${PROD_WEB_ID}/containers`) return { body: webContainerRows(polls.containers++) };
  if (path === `/agents/${PROD_WEB_ID}/history`) return { body: buildHistory() };
  return undefined;
}

/** Answers every /api/v1 call from the fixtures above; anything else is a 404 recorded in `log`. */
export async function installReadmeMock(page: Page, log: ReadmeMockLog): Promise<void> {
  const polls = { containers: 0 };
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.replace(/^\/api\/v1/, '');
    const reply = resolve(req.method(), path, polls);
    if (!reply) {
      log.unmatched.push(`${req.method()} ${path}`);
      await route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: 'not in readme fixtures' }) });
      return;
    }
    await route.fulfill({ status: reply.status ?? 200, contentType: 'application/json', body: JSON.stringify(reply.body) });
  });

  // Hold any socket open without data so nothing reaches the preview proxy.
  await page.routeWebSocket(/\/api\/v1\//, () => {});
}
