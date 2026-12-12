import type { Page } from '@playwright/test';

/**
 * Fake, unsigned session. The app only decodes the payload client-side (expiry and
 * display name), so the signature segment is a placeholder. Every host, scope and
 * container in these fixtures is invented: node-a, demo-cluster, example.registry/...
 */
const b64 = (value: unknown): string => Buffer.from(JSON.stringify(value)).toString('base64');

export const FAKE_TOKEN = [
  b64({ alg: 'none', typ: 'JWT' }),
  b64({ sub: 'visual-admin@example.com', name: 'Visual Admin', role: 'admin', exp: 4102444800 }),
  'visual-fixture',
].join('.');

export type ThemeName = 'light' | 'dark';

/** Seeds localStorage before any app script runs: token, user, theme and the selected host. */
export async function seedSession(
  page: Page,
  opts: { theme: ThemeName; hostId?: string; user?: { name: string; email: string } },
): Promise<void> {
  await page.addInitScript(
    ({ token, theme, hostId, user }) => {
      localStorage.setItem('token', token);
      localStorage.setItem('user', JSON.stringify(user));
      localStorage.setItem('conman_theme', theme);
      if (hostId) localStorage.setItem('currentHostId', hostId);
    },
    {
      token: FAKE_TOKEN,
      theme: opts.theme,
      hostId: opts.hostId ?? '',
      user: opts.user ?? { name: 'Visual Admin', email: 'visual-admin@example.com' },
    },
  );
}
