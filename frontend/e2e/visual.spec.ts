import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { seedSession, type ThemeName } from './fixtures/session';
import { installApiMock, type MockLog, type Plan } from './fixtures/api';
import { NODE_A, NODE_B } from './fixtures/hosts';
import { CONMAN_KEY, CONTAINERD_CONTAINER_ID, K8S_KEY, KUBELET_CONTAINER_ID, SWARM_KEY } from './fixtures/scopes';

const OUT_DIR = path.resolve(process.cwd(), process.env.UI_SCREENSHOT_DIR ?? 'e2e-screens');
mkdirSync(OUT_DIR, { recursive: true });

const detailUrl = (key: string) => `/namespaces/view?key=${encodeURIComponent(key)}`;

interface Session {
  errors: string[];
  mock: MockLog;
}

/** Seeds the session, installs fixtures and records uncaught page errors for the whole test. */
async function start(page: Page, opts: { theme: ThemeName; plan: Plan; hostId?: string }): Promise<Session> {
  const session: Session = { errors: [], mock: { unmatched: [] } };
  page.on('pageerror', (err) => session.errors.push(err.message));
  await seedSession(page, { theme: opts.theme, hostId: opts.hostId });
  await installApiMock(page, opts.plan, session.mock);
  return session;
}

async function shot(page: Page, name: string, fullPage = true): Promise<void> {
  await page.waitForTimeout(400); // let framer-motion settle
  await page.screenshot({ path: path.join(OUT_DIR, name), fullPage });
}

/** Fails on uncaught exceptions, and notes any request the fixtures did not answer. */
function finish(session: Session): void {
  test.info().annotations.push({
    type: 'unmatched-requests',
    description: session.mock.unmatched.length ? [...new Set(session.mock.unmatched)].join('; ') : 'none',
  });
  expect(session.errors, 'uncaught page errors').toEqual([]);
}

const SCOPE_GROUP_LABELS = ['Kubernetes', 'Swarm', 'Conman groups', 'Podman pods', 'Compose', 'containerd', 'Standalone'];

// ---------- Namespaces list ----------

async function namespacesList(page: Page, theme: ThemeName, name: string) {
  const session = await start(page, { theme, plan: 'pro' });
  await page.goto('/namespaces');
  await expect(page.getByRole('heading', { name: 'Namespaces', level: 1 })).toBeVisible();
  for (const label of SCOPE_GROUP_LABELS) {
    await expect(page.locator('th[scope="rowgroup"]', { hasText: label })).toHaveCount(1);
  }
  await expect(page.getByRole('button', { name: 'New replica group' })).toBeEnabled();
  await shot(page, name);
  finish(session);
}

test('namespaces list (light, Pro): every scope kind', async ({ page }) => {
  await namespacesList(page, 'light', 'namespaces-list-light.png');
});

test('namespaces list (dark, Pro): every scope kind', async ({ page }) => {
  await namespacesList(page, 'dark', 'namespaces-list-dark.png');
});

test('namespaces: New replica group form opens', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto('/namespaces');
  await page.getByRole('button', { name: 'New replica group' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await shot(page, 'namespaces-replica-group-form-dark.png', false);
  finish(session);
});

test('namespaces list (Community): replica group button shows its reason', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'community' });
  await page.goto('/namespaces');
  const button = page.getByRole('button', { name: 'New replica group' });
  await expect(button).toBeDisabled();
  await expect(button).toHaveAttribute('title', /.+/);
  await expect(page.getByRole('link', { name: 'Licence settings' })).toBeVisible();
  await shot(page, 'namespaces-list-community-light.png');
  finish(session);
});

// ---------- NamespaceDetails: Kubernetes ----------

test('namespace details, Kubernetes: overview (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(K8S_KEY));
  await expect(page.getByRole('heading', { name: 'payments', level: 1 })).toBeVisible();
  await expect(page.getByText('Running', { exact: true })).toBeVisible();
  await shot(page, 'ns-k8s-overview-dark.png');
  finish(session);
});

test('namespace details, Kubernetes: workloads tree (light)', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'pro' });
  await page.goto(detailUrl(K8S_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await expect(page.getByRole('list', { name: 'Workloads' })).toBeVisible();
  await expect(page.getByText('worker', { exact: true }).first()).toBeVisible();
  await shot(page, 'ns-k8s-workloads-light.png');
  finish(session);
});

test('namespace details, Kubernetes: events timeline (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(K8S_KEY));
  await page.getByRole('tab', { name: 'Events' }).click();
  await expect(page.getByRole('tabpanel')).toContainText('worker-5c8d9f7b44-q8l2m');
  await shot(page, 'ns-k8s-events-dark.png');
  finish(session);
});

test('namespace details, Kubernetes: logs with streamed lines (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(K8S_KEY));
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByRole('tabpanel')).toContainText('server listening on :8080', { timeout: 15_000 });
  await expect(page.getByRole('tabpanel')).toContainText('FATAL out of memory');
  await shot(page, 'ns-k8s-logs-dark.png');
  finish(session);
});

test('namespace details, Kubernetes: logs upgrade prompt on Community (light)', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'community' });
  await page.goto(detailUrl(K8S_KEY));
  await page.getByRole('tab', { name: 'Logs' }).click();
  await expect(page.getByRole('heading', { name: /requires/ })).toBeVisible();
  await shot(page, 'ns-k8s-logs-community-light.png');
  finish(session);
});

// ---------- NamespaceDetails: Swarm ----------

test('namespace details, Swarm: service rows and Tasks drawer (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(SWARM_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await expect(page.getByText('web_frontend', { exact: true }).first()).toBeVisible();
  await shot(page, 'ns-swarm-workloads-dark.png');
  await page.getByRole('button', { name: 'Tasks service' }).first().click();
  await expect(page.getByRole('dialog', { name: 'Tasks: web_frontend' })).toBeVisible();
  await shot(page, 'ns-swarm-tasks-drawer-dark.png', false);
  finish(session);
});

test('namespace details, Swarm: Logs drawer streams service output (light)', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'pro' });
  await page.goto(detailUrl(SWARM_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await page.getByRole('button', { name: 'Logs service' }).first().click();
  await expect(page.getByRole('dialog', { name: 'Logs: web_frontend' })).toContainText('listening on :8080');
  await shot(page, 'ns-swarm-logs-drawer-light.png', false);
  finish(session);
});

test('namespace details, Swarm on Community: controls explained (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'community' });
  await page.goto(detailUrl(SWARM_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await expect(page.getByText('Swarm service controls are not included in this licence.')).toBeVisible();
  await shot(page, 'ns-swarm-community-dark.png');
  finish(session);
});

// ---------- NamespaceDetails: conman replica groups ----------

test('namespace details, conman: replica group row (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(CONMAN_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await expect(page.getByRole('region', { name: 'Replica group demo-api' })).toBeVisible();
  // The group's controls sit in the workload header: one header, not a second block under it, and no kubectl outside k8s.
  await expect(page.getByRole('region', { name: 'Replica group demo-api' }).getByRole('button', { name: 'Scale demo-api' })).toBeVisible();
  await expect(page.getByText('demo-api', { exact: true })).toHaveCount(1);
  await expect(page.getByRole('button', { name: /kubectl/ })).toHaveCount(0);
  await shot(page, 'ns-conman-replica-row-dark.png');
  finish(session);
});

test('namespace details, conman: Scale dialog (light)', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'pro' });
  await page.goto(detailUrl(CONMAN_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await page.getByRole('button', { name: 'Scale demo-api' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await shot(page, 'ns-conman-scale-dialog-light.png', false);
  finish(session);
});

test('namespace details, conman: replica group edit form (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro' });
  await page.goto(detailUrl(CONMAN_KEY));
  await page.getByRole('tab', { name: 'Workloads' }).click();
  await page.getByRole('button', { name: 'Edit demo-api' }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await shot(page, 'ns-conman-edit-form-dark.png', false);
  finish(session);
});

// ---------- Containers and ContainerDetails ----------

test('containers list on containerd host (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro', hostId: NODE_B.id });
  await page.goto('/containers');
  await expect(page.getByText('billing-worker', { exact: true }).first()).toBeVisible();
  await shot(page, 'containers-list-containerd-dark.png');
  finish(session);
});

test('container details, kubelet-owned: kubelet re-creates warning (dark)', async ({ page }) => {
  const session = await start(page, { theme: 'dark', plan: 'pro', hostId: NODE_A.id });
  await page.goto(`/hosts/${NODE_A.id}/containers/${KUBELET_CONTAINER_ID}`);
  await expect(page.getByRole('heading', { level: 1 })).toContainText('api');
  // Stop is allowed but warns; remove is refused with the pod as the reason.
  await expect(page.locator('button[title*="Kubelet will re-create it"]').first()).toBeVisible();
  await expect(page.locator('button[title*="Managed by kubelet"]').first()).toBeVisible();
  // The ownership warning is on the page itself, and adopting a controller-owned container is refused.
  await expect(page.getByTestId('owner-notice')).toContainText('Managed by kubelet');
  await expect(page.getByRole('button', { name: /Adopt as Stack/ })).toBeDisabled();
  await shot(page, 'container-kubelet-dark.png');
  finish(session);
});

test('container details, containerd: capability-gated actions (light)', async ({ page }) => {
  const session = await start(page, { theme: 'light', plan: 'pro', hostId: NODE_B.id });
  await page.goto(`/hosts/${NODE_B.id}/containers/${CONTAINERD_CONTAINER_ID}`);
  await expect(page.getByRole('heading', { level: 1 })).toContainText('billing-worker');
  await page.getByRole('button', { name: 'Resources', exact: true }).click();
  await expect(page.locator('button[title*="re-create the container"]').first()).toBeDisabled();
  await shot(page, 'container-containerd-light.png');
  finish(session);
});
