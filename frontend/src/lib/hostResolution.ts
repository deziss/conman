import type { Host } from '../types/host';

/**
 * Resolves which agent a page should act on.
 *
 * Cross-host routes (`/hosts/:agentId/containers/:id`) name their agent in the
 * path, so the host must come from there and never from the global selection,
 * or a link from another host would act on the wrong machine. Routes without an
 * agent id (the legacy `/containers/:id`) keep using the current host.
 *
 * Returns `null` when a route names a host that is not in the list; callers
 * should show "not found" rather than fall back to a different host.
 */
export function resolveRouteHost(
  hosts: Host[],
  routeAgentId: string | undefined,
  currentHost: Host | null,
): Host | null {
  if (!routeAgentId) return currentHost;
  return hosts.find((h) => h.id === routeAgentId) ?? null;
}
