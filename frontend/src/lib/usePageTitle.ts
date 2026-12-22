import { useEffect } from 'react';

export const BRAND = 'Conman';

/**
 * The product drives containerd directly, so the word "Docker" in the document
 * title was both wrong and a support magnet. Kept as a constant so the suffix
 * cannot drift from how the landing page describes this.
 */
export const BRAND_SUFFIX = 'containerd control plane';

const SEP = String.fromCharCode(0x00b7);
const SUFFIX = [BRAND, BRAND_SUFFIX].join(' ' + SEP + ' ');

/** The full document title for a page, or the bare brand suffix when untitled. */
export const formatTitle = (page?: string) =>
  page ? [page, BRAND, BRAND_SUFFIX].join(' ' + SEP + ' ') : SUFFIX;

/**
 * Path prefix -> human page name. Ordered: the first prefix that matches wins,
 * so a more specific segment is listed before its parent.
 *
 * Titles are derived from the route rather than set per page on purpose. Every
 * authenticated route renders inside DashboardLayout, so one lookup covers all
 * of them and a page cannot forget to restore the title on unmount.
 */
const SECTION_TITLES: ReadonlyArray<readonly [string, string]> = [
  ['/containers', 'Containers'],
  ['/images', 'Images'],
  ['/networks', 'Networks'],
  ['/volumes', 'Volumes'],
  ['/namespaces/view', 'Namespace'],
  ['/namespaces', 'Namespaces'],
  ['/stacks', 'Stacks'],
  ['/activities', 'Activities'],
  ['/reports', 'Reports'],
  ['/analytics', 'Analytics'],
  ['/hosts', 'Hosts'],
  ['/users', 'Users'],
  ['/profile', 'Profile'],
  ['/settings', 'Settings'],
];

/** Maps a location to the label shown before the brand suffix. */
export const titleForPath = (pathname: string): string => {
  if (pathname === '/') return 'Dashboard';
  const path = pathname.replace(/\/+$/, '') || '/';
  for (const [prefix, label] of SECTION_TITLES) {
    if (path === prefix || path.startsWith(prefix + '/')) return label;
  }
  return 'Not found';
};

/**
 * Keeps the document title in step with the route.
 *
 * Before this, every route inherited one static title from index.html, so ten
 * open Conman tabs were ten identically-labelled tabs. Nothing else in the app
 * should assign document.title for an authenticated page.
 */
export const useRouteTitle = (pathname: string) => {
  useEffect(() => {
    document.title = formatTitle(titleForPath(pathname));
  }, [pathname]);
};
