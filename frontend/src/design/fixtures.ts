/**
 * Fixtures for the design lab.
 *
 * Every direction renders *this* data, unmodified. If a direction looks better
 * only because it was handed an easier dataset, the comparison is worthless.
 * Shapes mirror the real API models so the markup we prototype here maps 1:1
 * onto the real components later.
 */

export type ContainerState = 'running' | 'exited' | 'paused' | 'restarting' | 'unhealthy' | 'stopped';

export interface DemoContainer {
  id: string;
  name: string;
  image: string;
  state: ContainerState;
  /** Seconds since start. 0 when not running. */
  uptime: number;
  cpu: number;
  memMb: number;
  memLimitMb: number;
  restarts: number;
  stack?: string;
  /** True for the container serving this dashboard — cannot be stopped. */
  system: boolean;
  health?: 'healthy' | 'unhealthy' | 'none';
  ports?: string[];
}

export const STATE_LABEL: Record<ContainerState, string> = {
  running: 'Running',
  exited: 'Exited',
  paused: 'Paused',
  restarting: 'Restarting',
  unhealthy: 'Unhealthy',
  stopped: 'Stopped',
};

/** Uptime in the terse form operators read: 3d 4h / 2h 11m / 46s. */
export function formatUptime(seconds: number): string {
  if (!seconds || seconds < 1) return '—';
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${seconds % 60}s`;
  return `${seconds}s`;
}

export function formatMb(mb: number): string {
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`;
  return `${Math.round(mb)} MB`;
}

export const DEMO_CONTAINERS: DemoContainer[] = [
  {
    id: '1a2b3c4d5e6f',
    name: 'meet-admin-rabbitmq',
    image: 'docker.io/library/rabbitmq:3.13-management',
    state: 'running',
    uptime: 298_740,
    cpu: 2.4,
    memMb: 412,
    memLimitMb: 1024,
    restarts: 0,
    stack: 'meet-admin',
    system: false,
    health: 'healthy',
    ports: ['5672', '15672'],
  },
  {
    id: '2b3c4d5e6f70',
    name: 'meet-admin-mediasoup-sfu',
    image: 'docker.io/library/meetadmin-sfu:2.4.1',
    state: 'running',
    uptime: 298_712,
    cpu: 18.6,
    memMb: 688,
    memLimitMb: 2048,
    restarts: 0,
    stack: 'meet-admin',
    system: false,
    health: 'healthy',
    ports: ['44444/udp'],
  },
  {
    id: '3c4d5e6f7081',
    name: 'meet-admin-postgres',
    image: 'docker.io/library/postgres:16.4-alpine',
    state: 'running',
    uptime: 604_118,
    cpu: 1.1,
    memMb: 256,
    memLimitMb: 512,
    restarts: 0,
    stack: 'meet-admin',
    system: false,
    health: 'healthy',
    ports: ['5432'],
  },
  {
    id: '4d5e6f708192',
    name: 'meet-admin-api',
    image: 'docker.io/library/meetadmin-api:2.4.1',
    state: 'restarting',
    uptime: 0,
    cpu: 0,
    memMb: 0,
    memLimitMb: 1024,
    restarts: 27,
    stack: 'meet-admin',
    system: false,
    health: 'unhealthy',
    ports: ['8080'],
  },
  {
    id: '5e6f70819203',
    name: 'meet-admin-ws',
    image: 'docker.io/library/meetadmin-ws:2.4.1',
    state: 'running',
    uptime: 7_302,
    cpu: 4.8,
    memMb: 198,
    memLimitMb: 512,
    restarts: 3,
    stack: 'meet-admin',
    system: false,
    health: 'healthy',
    ports: ['8081'],
  },
  {
    id: '6f7081920314',
    name: 'meet-admin-s3',
    image: 'docker.io/versity/versitygw:v1.2.0',
    state: 'running',
    uptime: 604_101,
    cpu: 0.3,
    memMb: 74,
    memLimitMb: 256,
    restarts: 0,
    stack: 'meet-admin',
    system: false,
    health: 'none',
    ports: ['9000', '9001'],
  },
  {
    id: '708192031425',
    name: 'meet-admin-worker',
    image: 'docker.io/library/meetadmin-worker:2.4.0',
    state: 'unhealthy',
    uptime: 1_840,
    cpu: 61.2,
    memMb: 978,
    memLimitMb: 1024,
    restarts: 12,
    stack: 'meet-admin',
    system: false,
    health: 'unhealthy',
  },
  {
    id: '819203142536',
    name: 'meet-admin-frontend',
    image: 'docker.io/library/meetadmin-web:2.4.1',
    state: 'running',
    uptime: 298_700,
    cpu: 0.6,
    memMb: 112,
    memLimitMb: 256,
    restarts: 0,
    stack: 'meet-admin',
    system: false,
    health: 'healthy',
    ports: ['3000'],
  },
  {
    id: '920314253647',
    name: 'conman-server',
    image: 'docker.io/library/conman-server:1.6.0',
    state: 'running',
    uptime: 1_209_600,
    cpu: 3.2,
    memMb: 148,
    memLimitMb: 0,
    restarts: 0,
    stack: 'conman',
    system: true,
    health: 'healthy',
    ports: ['5173'],
  },
  {
    id: '031425364758',
    name: 'conman-agent',
    image: 'docker.io/library/conman-agent:1.6.0',
    state: 'running',
    uptime: 1_209_598,
    cpu: 0.9,
    memMb: 62,
    memLimitMb: 0,
    restarts: 0,
    stack: 'conman',
    system: true,
    health: 'healthy',
  },
  {
    id: '142536475869',
    name: 'analytics-ingest',
    image: 'ghcr.io/acme/ingest:sha-8f3c1a9',
    state: 'exited',
    uptime: 0,
    cpu: 0,
    memMb: 0,
    memLimitMb: 512,
    restarts: 4,
    stack: 'analytics',
    system: false,
    health: 'none',
  },
  {
    id: '25364758697a',
    name: 'analytics-clickhouse',
    image: 'clickhouse/clickhouse-server:24.8',
    state: 'running',
    uptime: 431_220,
    cpu: 22.4,
    memMb: 3_884,
    memLimitMb: 8_192,
    restarts: 1,
    stack: 'analytics',
    system: false,
    health: 'healthy',
    ports: ['8123', '9000'],
  },
  {
    id: '364758697a8b',
    name: 'analytics-grafana',
    image: 'grafana/grafana:11.2.0',
    state: 'paused',
    uptime: 0,
    cpu: 0,
    memMb: 140,
    memLimitMb: 512,
    restarts: 0,
    stack: 'analytics',
    system: false,
    health: 'none',
    ports: ['3001'],
  },
  {
    id: '4758697a8b9c',
    name: 'edge-caddy',
    image: 'caddy:2.8-alpine',
    state: 'running',
    uptime: 1_209_590,
    cpu: 1.4,
    memMb: 48,
    memLimitMb: 128,
    restarts: 0,
    stack: 'edge',
    system: false,
    health: 'healthy',
    ports: ['80', '443', '443/udp'],
  },
  {
    id: '58697a8b9c0d',
    name: 'edge-authentik',
    image: 'ghcr.io/goauthentik/server:2024.10.2',
    state: 'running',
    uptime: 86_140,
    cpu: 5.1,
    memMb: 1_120,
    memLimitMb: 2_048,
    restarts: 0,
    stack: 'edge',
    system: false,
    health: 'healthy',
    ports: ['9000'],
  },
  {
    id: '697a8b9c0d1e',
    name: 'backup-restic',
    image: 'docker.io/restic/restic:0.17.1',
    state: 'stopped',
    uptime: 0,
    cpu: 0,
    memMb: 0,
    memLimitMb: 256,
    restarts: 0,
    system: false,
    health: 'none',
  },
];

export interface DemoHost {
  name: string;
  hostname: string;
  runtime: 'containerd' | 'docker' | 'podman';
  online: boolean;
  cpuPct: number;
  cores: number;
  memUsedGb: number;
  memTotalGb: number;
  diskUsedGb: number;
  diskTotalGb: number;
  containersRunning: number;
  containersTotal: number;
  images: number;
  volumes: number;
  agentVersion: string;
  lastSeen: string;
  uptimeDays: number;
  kernel: string;
}

export const DEMO_HOSTS: DemoHost[] = [
  {
    name: 'Containerd Agent',
    hostname: 'containerd-agent',
    runtime: 'containerd',
    online: true,
    cpuPct: 10,
    cores: 12,
    memUsedGb: 6.4,
    memTotalGb: 15.1,
    diskUsedGb: 52.6,
    diskTotalGb: 1006.9,
    containersRunning: 11,
    containersTotal: 11,
    images: 22,
    volumes: 10,
    agentVersion: '1.6.0',
    lastSeen: 'just now',
    uptimeDays: 14,
    kernel: '6.8.0-58-generic',
  },
  {
    name: 'edge-01',
    hostname: 'edge-01.frankfurt',
    runtime: 'docker',
    online: true,
    cpuPct: 62,
    cores: 8,
    memUsedGb: 11.8,
    memTotalGb: 16,
    diskUsedGb: 210,
    diskTotalGb: 480,
    containersRunning: 14,
    containersTotal: 16,
    images: 41,
    volumes: 22,
    agentVersion: '1.5.2',
    lastSeen: '8s ago',
    uptimeDays: 92,
    kernel: '6.1.0-25-amd64',
  },
  {
    name: 'build-03',
    hostname: 'build-03.ashburn',
    runtime: 'docker',
    online: false,
    cpuPct: 0,
    cores: 32,
    memUsedGb: 0,
    memTotalGb: 64,
    diskUsedGb: 812,
    diskTotalGb: 2_048,
    containersRunning: 0,
    containersTotal: 0,
    images: 118,
    volumes: 7,
    agentVersion: '1.4.9',
    lastSeen: '14m ago',
    uptimeDays: 0,
    kernel: 'unknown',
  },
];

/** Compact 24-point series used for sparklines. */
export const DEMO_SERIES = {
  cpu: [
    8, 11, 14, 22, 31, 44, 38, 29, 41, 56, 62, 48, 35, 44, 51, 39, 28, 24, 31, 37, 42, 38, 33, 36,
  ],
  mem: [
    38, 39, 41, 44, 49, 55, 58, 57, 61, 66, 71, 69, 64, 62, 67, 70, 68, 65, 61, 58, 56, 54, 52, 51,
  ],
  netRx: [
    0, 0, 1, 0, 3, 12, 41, 88, 64, 22, 8, 2, 0, 1, 6, 19, 44, 71, 38, 14, 5, 1, 0, 2,
  ],
  diskRead: [3, 2, 8, 26, 61, 44, 18, 7, 4, 12, 31, 52, 38, 21, 9, 5, 14, 29, 47, 33, 16, 8, 4, 6],
} as const;

export const DEMO_LOGS: { ts: string; level: 'info' | 'warn' | 'error'; source: string; msg: string }[] = [
  { ts: '09:41:02.114', level: 'info', source: 'api', msg: 'GET /v1/rooms 200 12ms uid=8f21 role=host' },
  { ts: '09:41:02.998', level: 'info', source: 'ws', msg: 'peer joined room=r-41dc participants=7' },
  { ts: '09:41:05.230', level: 'warn', source: 'worker', msg: 'queue depth 1840 exceeds soft limit 1500' },
  { ts: '09:41:07.001', level: 'error', source: 'api', msg: 'upstream mediasoup timeout after 5000ms — retrying 1/3' },
  { ts: '09:41:07.884', level: 'info', source: 'api', msg: 'reconnect ok upstream=mediasoup latency=41ms' },
  { ts: '09:41:11.400', level: 'warn', source: 'worker', msg: 'retry backoff 2000ms queue=2115' },
  { ts: '09:41:14.762', level: 'error', source: 'worker', msg: 'job job-9c21 failed permanently after 3 attempts' },
  { ts: '09:41:15.020', level: 'info', source: 'api', msg: 'GET /v1/rooms 200 9ms uid=11a4 role=guest' },
];

/** Aggregate numbers shown in the KPI strip, derived from the fixtures. */
export const demoTotals = () => {
  const running = DEMO_CONTAINERS.filter((c) => c.state === 'running').length;
  const unhealthy = DEMO_CONTAINERS.filter(
    (c) => c.state === 'unhealthy' || c.state === 'restarting' || c.health === 'unhealthy',
  ).length;
  const memMb = DEMO_CONTAINERS.reduce((sum, c) => sum + c.memMb, 0);
  const restarts = DEMO_CONTAINERS.reduce((sum, c) => sum + c.restarts, 0);
  return {
    total: DEMO_CONTAINERS.length,
    running,
    unhealthy,
    memGb: memMb / 1024,
    restarts,
    stacks: new Set(DEMO_CONTAINERS.map((c) => c.stack).filter(Boolean)).size,
  };
};
