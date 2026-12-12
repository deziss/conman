import type { Page, WebSocketRoute } from '@playwright/test';
import type { LicenseInfo } from '../../src/types/license';
import { HOSTS, NODE_A, NODE_B } from './hosts';
import { COMMUNITY_LICENSE, PRO_LICENSE } from './license';
import { NODE_A_CONTAINERS, NODE_B_CONTAINERS, CONTAINERD_INSPECT, KUBELET_INSPECT } from './containers';
import { REPLICA_GROUPS } from './replicas';
import { SWARM_CLUSTERS, SWARM_LOG_LINES, SWARM_TASKS } from './swarm';
import {
  KUBECTL_HINTS,
  SCOPE_DETAILS,
  SCOPE_EVENTS,
  SCOPES,
  liveEventFrame,
  logFrames,
} from './scopes';

export type Plan = 'pro' | 'community';

export const LICENSES: Record<Plan, LicenseInfo> = { pro: PRO_LICENSE, community: COMMUNITY_LICENSE };

/** Every request the app made that no fixture answers. Reported by the spec, so a missing fixture is visible. */
export interface MockLog {
  unmatched: string[];
}

interface Reply {
  status?: number;
  body: unknown;
}

const hostContainers = (hostId: string) => {
  if (hostId === NODE_A.id) return NODE_A_CONTAINERS;
  if (hostId === NODE_B.id) return NODE_B_CONTAINERS;
  return [];
};

function resolveRest(plan: Plan, method: string, path: string, params: URLSearchParams): Reply | undefined {
  if (method === 'GET' && path === '/license') return { body: LICENSES[plan] };
  if (method === 'GET' && path === '/agents') return { body: HOSTS };

  if (method === 'GET' && path === '/scopes') return { body: { scopes: SCOPES } };
  if (method === 'GET' && path === '/scopes/detail') {
    const detail = SCOPE_DETAILS[params.get('key') ?? ''];
    return detail ? { body: detail } : { status: 404, body: { error: 'scope not in fixtures' } };
  }
  if (method === 'GET' && path === '/scopes/events') return { body: { events: SCOPE_EVENTS } };
  if (method === 'GET' && path === '/scopes/kubectl-hints') return { body: { hints: KUBECTL_HINTS } };

  if (method === 'GET' && path === '/swarm/clusters') return { body: { clusters: SWARM_CLUSTERS } };
  const tasks = path.match(/^\/swarm\/clusters\/[^/]+\/services\/([^/]+)\/tasks$/);
  if (method === 'GET' && tasks) return { body: { tasks: SWARM_TASKS[tasks[1]] ?? [] } };

  if (method === 'GET' && path === '/replica-groups') return { body: { groups: REPLICA_GROUPS } };
  if (method === 'POST' && path === '/replica-groups/validate') return { body: { ok: true, errors: [] } };

  const hostList = path.match(/^\/agents\/([^/]+)\/containers$/);
  if (method === 'GET' && hostList) return { body: hostContainers(hostList[1]) };
  const hostEvents = path.match(/^\/agents\/[^/]+\/containers\/[^/]+\/runtime-events$/);
  if (method === 'GET' && hostEvents) return { body: { events: [] } };
  const inspect = path.match(/^\/agents\/([^/]+)\/containers\/([^/]+)$/);
  if (method === 'GET' && inspect) {
    const [, , id] = inspect;
    if (id === KUBELET_INSPECT.Id) return { body: KUBELET_INSPECT };
    if (id === CONTAINERD_INSPECT.Id) return { body: CONTAINERD_INSPECT };
    return { status: 404, body: { error: 'container not in fixtures' } };
  }
  return undefined;
}

/**
 * Routes every /api/v1 request to fixtures and feeds the three socket endpoints.
 * Unknown requests get a 404 and are recorded in `log.unmatched`.
 */
export async function installApiMock(page: Page, plan: Plan, log: MockLog): Promise<void> {
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    const path = url.pathname.replace(/^\/api\/v1/, '');
    const reply = resolveRest(plan, req.method(), path, url.searchParams);
    if (!reply) {
      log.unmatched.push(`${req.method()} ${path}`);
      await route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ error: 'not in visual fixtures' }) });
      return;
    }
    await route.fulfill({
      status: reply.status ?? 200,
      contentType: 'application/json',
      body: JSON.stringify(reply.body),
    });
  });

  // Consolidated logs for a scope: send sources, status and a few lines once the browser subscribes.
  await page.routeWebSocket(/\/api\/v1\/scopes\/logs/, (ws: WebSocketRoute) => {
    for (const frame of logFrames()) ws.send(JSON.stringify(frame));
  });

  await page.routeWebSocket(/\/api\/v1\/scopes\/events\/stream/, (ws: WebSocketRoute) => {
    ws.send(JSON.stringify(liveEventFrame()));
  });

  // Container stats sockets are opened by the details page; hold them open with no data so nothing reaches the preview proxy.
  await page.routeWebSocket(/\/api\/v1\/agents\/[^/]+\/containers\/[^/]+\/stats/, () => {});

  // Swarm service logs are plain text, one chunk per message.
  await page.routeWebSocket(/\/api\/v1\/swarm\/clusters\/[^/]+\/services\/[^/]+\/logs/, (ws: WebSocketRoute) => {
    ws.send(SWARM_LOG_LINES.join('\n'));
  });
}
