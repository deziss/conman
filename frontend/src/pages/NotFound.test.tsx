import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { describe, it, expect } from 'vitest';
import '@testing-library/jest-dom/vitest';

const { NotFound } = await import('./NotFound');

const renderAt = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/some-garbage-path" element={<NotFound />} />
        <Route path="/containers" element={<p>containers page</p>} />
        <Route path="/hosts" element={<p>hosts page</p>} />
        <Route path="/" element={<p>dashboard</p>} />
      </Routes>
    </MemoryRouter>,
  );

/**
 * A 404 is the one page a visitor arrives at with no idea where they are, so it
 * has to be navigable: one heading, the address that failed, and real routes.
 */
describe('NotFound page', () => {
  it('shows one heading and the address that was not found', () => {
    renderAt('/some-garbage-path');
    expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1);
    expect(screen.getByRole('code')).toHaveTextContent('/some-garbage-path');
  });

  it('offers only routes the app actually has, and they navigate', async () => {
    const user = userEvent.setup();
    renderAt('/some-garbage-path');

    const nav = screen.getByRole('navigation', { name: /other places/i });
    const hrefs = within(nav)
      .getAllByRole('link')
      .map((l) => l.getAttribute('href'));
    // Every suggested destination is a route App.tsx actually registers.
    expect(hrefs).toEqual(expect.arrayContaining(['/containers', '/hosts', '/namespaces', '/images']));
    expect(hrefs.every((h) => h && /^\/(containers|hosts|namespaces|images)$/.test(h))).toBe(true);

    await user.click(within(nav).getByRole('link', { name: /^Containers/ }));
    expect(await screen.findByText('containers page')).toBeInTheDocument();
  });

  it('returns to the dashboard from the primary action', async () => {
    const user = userEvent.setup();
    renderAt('/some-garbage-path');
    await user.click(screen.getByRole('link', { name: /dashboard/i }));
    expect(await screen.findByText('dashboard')).toBeInTheDocument();
  });
});
