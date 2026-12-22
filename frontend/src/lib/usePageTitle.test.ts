import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { formatTitle, titleForPath, BRAND_SUFFIX } from './usePageTitle';

/**
 * Guards for per-page document titles. Before this, every route inherited one
 * static <title> from index.html, so a browser with several Conman tabs open
 * had several identically-labelled tabs - and the label claimed the product was
 * a Docker manager when it drives containerd.
 */
describe('titleForPath', () => {
  it('names the dashboard for the root path', () => {
    expect(titleForPath('/')).toBe('Dashboard');
  });

  it('labels a section from its prefix, not its id', () => {
    expect(titleForPath('/containers')).toBe('Containers');
    expect(titleForPath('/containers/121fe94dd8aa')).toBe('Containers');
    expect(titleForPath('/hosts/containerd-agent')).toBe('Hosts');
  });

  it('prefers the more specific prefix for the namespace detail view', () => {
    // /namespaces/view must not be swallowed by the /namespaces entry.
    expect(titleForPath('/namespaces/view')).toBe('Namespace');
    expect(titleForPath('/namespaces')).toBe('Namespaces');
  });

  it('ignores a trailing slash', () => {
    expect(titleForPath('/images/')).toBe('Images');
  });

  it('does not match a prefix across a path segment boundary', () => {
    // A naive startsWith("/hosts") would also title /hosts-notes or /hostsX.
    expect(titleForPath('/hosts-archive')).toBe('Not found');
  });

  it('labels an unknown route instead of leaving the previous title up', () => {
    expect(titleForPath('/definitely-not-a-route')).toBe('Not found');
  });

  it('never describes the product as Docker', () => {
    expect(BRAND_SUFFIX.toLowerCase()).not.toContain('docker');
  });
});

describe('formatTitle', () => {
  it('joins the page and the brand with the separator', () => {
    expect(formatTitle('Reports')).toBe('Reports \u00b7 Conman \u00b7 containerd control plane');
  });

  it('falls back to the bare brand for an untitled page', () => {
    expect(formatTitle()).toBe('Conman \u00b7 containerd control plane');
  });
});

describe('document title updates', () => {
  const original = document.title;

  beforeEach(() => {
    document.title = '';
  });

  afterEach(() => {
    document.title = original;
    vi.useRealTimers();
  });

  it('writes the routed title to the document', async () => {
    const { renderHook } = await import('@testing-library/react');
    const { useRouteTitle } = await import('./usePageTitle');
    renderHook(({ path }) => useRouteTitle(path), { initialProps: { path: '/volumes' } });
    expect(document.title).toBe('Volumes \u00b7 Conman \u00b7 containerd control plane');
  });
});
