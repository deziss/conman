import { describe, it, expect, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';

/**
 * The landing page is the first thing a signed-out visitor sees, and it used to
 * not exist at all - `/` bounced straight to a bare login form. Two things are
 * worth pinning: it must work with no session and no data, and it must not make
 * claims the product cannot support.
 */
const authMock = vi.hoisted(() => ({ state: { isAuthenticated: false } }));

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({
    isAuthenticated: authMock.state.isAuthenticated,
    loading: false,
    login: vi.fn(),
    logout: vi.fn(),
    user: null,
  }),
}));
vi.mock('../contexts/ThemeContext', () => ({
  useTheme: () => ({ theme: 'dark', toggleTheme: vi.fn(), setTheme: vi.fn() }),
}));
// api.ts redirects to /login on 401 at import time, so it stays mocked out.
vi.mock('../services/api', () => ({ default: {} }));

const renderLanding = async () => {
  const { Landing } = await import('../pages/Landing');
  return render(
    <MemoryRouter>
      <Landing />
    </MemoryRouter>
  );
};

describe('Landing', () => {
  it('renders for a logged-out visitor with no session', async () => {
    authMock.state.isAuthenticated = false;
    await renderLanding();
    expect(
      screen.getByRole('heading', {
        level: 1,
        name: /one console for every containerd host/i,
      })
    ).toBeTruthy();
  });

  it('has exactly one h1 so the outline stays readable', async () => {
    await renderLanding();
    expect(document.querySelectorAll('h1')).toHaveLength(1);
  });

  it('offers a sign-in path to a visitor and a console path to an operator', async () => {
    authMock.state.isAuthenticated = false;
    const { unmount } = await renderLanding();
    const links = Array.from(document.querySelectorAll('a[href="/login"]'));
    expect(links.length).toBeGreaterThan(0);
    expect(screen.queryByRole('link', { name: /open console/i })).toBeNull();
    unmount();

    authMock.state.isAuthenticated = true;
    await renderLanding();
    expect(screen.getByRole('link', { name: /open console/i })).toBeTruthy();
  });

  it('only links to routes that exist in the app', async () => {
    await renderLanding();
    // Any other in-app href would be a dead end on a marketing surface.
    const internal = Array.from(document.querySelectorAll('a[href^="/"]')).map((a) =>
      (a.getAttribute('href') as string).split('#')[0]
    );
    expect(internal.length).toBeGreaterThan(0);
    const known = ['/', '/login'];
    for (const href of internal) {
      expect(known, `unrouted link ${href}`).toContain(href);
    }
  });

  it('identifies the runtime it drives as containerd', async () => {
    await renderLanding();
    expect(document.title).toContain('containerd');
    expect(
      screen.getByRole('heading', { level: 1 }).textContent
    ).toMatch(/containerd/);
    // The old static <title> branded the product a Docker manager, which is the
    // mislabelling this page exists to correct. Mentioning Docker Engine to say
    // this product does not need it is still fine.
    expect(document.title).not.toMatch(/docker/i);
    expect(document.body.textContent).not.toMatch(/Docker Container Manager/i);
  });
});