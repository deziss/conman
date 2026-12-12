import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { seedSession } from './fixtures/session';
import { installReadmeMock, PROD_WEB_ID, README_USER, type ReadmeMockLog } from './fixtures/readme';

/**
 * Regenerates the README screenshots (docs/images/*.png) from fake fixtures.
 * Runs only in the `readme-screens` project, never in the normal visual job:
 *
 *   cd frontend && npm run screens:readme
 *
 * Output goes to README_SCREENS_DIR, default ../docs/images.
 */

const OUT_DIR = path.resolve(process.cwd(), process.env.README_SCREENS_DIR ?? '../docs/images');
mkdirSync(OUT_DIR, { recursive: true });

// Transitions and animations are finished before the shot, not mid-flight; toasts never appear in a README image.
const SETTLE_CSS = `
  *, *::before, *::after {
    animation-duration: 0s !important;
    animation-delay: 0s !important;
    transition-duration: 0s !important;
    transition-delay: 0s !important;
    caret-color: transparent !important;
  }
  div[style*="position: fixed"][style*="z-index: 9999"] { display: none !important; }
`;

interface Session {
  log: ReadmeMockLog;
  errors: string[];
}

async function start(page: Page): Promise<Session> {
  const session: Session = { log: { unmatched: [] }, errors: [] };
  page.on('pageerror', (err) => session.errors.push(err.message));
  await seedSession(page, { theme: 'dark', hostId: PROD_WEB_ID, user: README_USER });
  await page.addInitScript(() => {
    localStorage.setItem('conman_containers_view', 'grid');
    localStorage.setItem('conman.sidebarCollapsed.v1', 'false');
  });
  await installReadmeMock(page, session.log);
  return session;
}

async function shot(page: Page, name: string, settleMs: number): Promise<void> {
  await page.addStyleTag({ content: SETTLE_CSS });
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(settleMs); // framer-motion page transition and chart entry
  await page.screenshot({ path: path.join(OUT_DIR, name), fullPage: false });
}

function finish(session: Session): void {
  expect(session.errors, 'uncaught page errors').toEqual([]);
  expect(session.log.unmatched, 'requests no fixture answers').toEqual([]);
}

test('dashboard.png: four hosts above the 24h history charts', async ({ page }) => {
  const session = await start(page);
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Dashboard', level: 1 })).toBeVisible();
  await expect(page.getByText('Managing prod-web-01')).toBeVisible();
  for (const host of ['k8s-worker-03', 'prod-db-01', 'prod-web-01', 'staging-01']) {
    await expect(page.getByRole('heading', { name: host, level: 3 })).toBeVisible();
  }
  await expect(page.getByText('edge-proxy', { exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'History' })).toBeVisible();
  await expect(page.locator('section[aria-labelledby="history-heading"] svg.recharts-surface').first()).toBeVisible();
  await shot(page, 'dashboard.png', 2500);
  finish(session);
});

test('containers.png: six containers in grid view with live usage', async ({ page }) => {
  const session = await start(page);
  await page.goto('/containers');
  await expect(page.getByRole('heading', { name: 'Containers', level: 1 })).toBeVisible();
  await expect(page.getByRole('link', { name: 'checkout-api' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'cert-renewer' })).toBeVisible();
  // Each refresh adds a sample to the cards' CPU and memory sparklines; start from a populated history.
  const refresh = page.getByRole('button', { name: 'Refresh' });
  for (let i = 0; i < 16; i++) {
    await refresh.click();
    await page.waitForTimeout(120);
  }
  await shot(page, 'containers.png', 1200);
  finish(session);
});

test('hosts.png: agents on docker, podman and containerd', async ({ page }) => {
  const session = await start(page);
  await page.goto('/hosts');
  await expect(page.getByRole('heading', { name: 'Hosts', level: 2 })).toBeVisible();
  for (const runtime of ['docker', 'podman', 'containerd']) {
    await expect(page.getByText(runtime, { exact: true }).first()).toBeVisible();
  }
  await expect(page.getByText('Showing 4 host(s)')).toBeVisible();
  await shot(page, 'hosts.png', 1200);
  finish(session);
});

test('namespaces.png: every scope kind in one list', async ({ page }) => {
  const session = await start(page);
  await page.goto('/namespaces');
  await expect(page.getByRole('heading', { name: 'Namespaces', level: 1 })).toBeVisible();
  for (const label of ['Kubernetes', 'Swarm', 'Conman groups', 'Podman pods', 'Compose', 'containerd', 'Standalone']) {
    await expect(page.locator('th[scope="rowgroup"]', { hasText: label })).toHaveCount(1);
  }
  await expect(page.getByRole('button', { name: 'New replica group' })).toBeEnabled();
  await shot(page, 'namespaces.png', 1200);
  finish(session);
});
