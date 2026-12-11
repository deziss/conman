import { useMemo } from 'react';
import { useHost } from '../contexts/HostContext';
import type { ContainerOwnership, Host, HostCapabilities } from '../types/host';
import { isConmanSystemContainer } from '../utils/systemProtection';

/**
 * Decides which container actions the UI may offer. Three inputs are merged:
 *  (a) the host's capability map (agent facts),
 *  (b) the container's server-derived ownership (kubelet / swarm / replica group),
 *  (c) Conman's own system-container protection (utils/systemProtection.ts).
 *
 * Back-compat: a host without a capabilities map (older agents) allows every
 * capability, and so does a capability key the agent did not report.
 */

export const CONTAINER_ACTIONS = [
  'start',
  'stop',
  'kill',
  'restart',
  'pause',
  'unpause',
  'remove',
  'update',
  'logs',
  'exec',
  'stats',
  'top',
  'files.read',
  'files.write',
] as const;

export type ContainerActionKey = (typeof CONTAINER_ACTIONS)[number];

export interface ActionState {
  enabled: boolean;
  /** Why the action is disabled. Shown as the tooltip. */
  reason?: string;
  /** Extra guidance, e.g. the kubectl command that does the job instead. */
  hint?: string;
  /** Enabled, but the user should confirm: the effect is wider than it looks. */
  warning?: string;
}

export type ContainerActions = Record<ContainerActionKey, ActionState>;

/** Minimal container shape. Accepts both agent lists (`name`) and inspect output (`Name`). */
export interface ContainerLike {
  name?: string;
  Name?: string;
  image?: string;
  Image?: string;
  state?: string;
  ownership?: ContainerOwnership | null;
}

export interface HostLike {
  host_info?: { capabilities?: HostCapabilities | null } | null;
}

export interface ContainerActionOptions {
  /** Kubernetes namespaces where stop/kill/restart/pause are refused. */
  protectedNamespaces?: string[];
}

export const DEFAULT_PROTECTED_NAMESPACES: readonly string[] = ['kube-system'];

/** Action -> capability key reported by the agent. */
export const ACTION_CAPABILITY: Record<ContainerActionKey, string> = {
  start: 'container.start',
  stop: 'container.stop',
  kill: 'container.kill',
  restart: 'container.restart',
  pause: 'container.pause',
  unpause: 'container.pause',
  remove: 'container.remove',
  update: 'container.update',
  logs: 'container.logs',
  exec: 'container.exec',
  stats: 'container.stats',
  top: 'container.top',
  'files.read': 'container.files.read',
  'files.write': 'container.files.write',
};

/** Actions Conman refuses on its own core containers (matches the pre-existing UI rule, plus kill/pause). */
const SYSTEM_BLOCKED: ReadonlySet<ContainerActionKey> = new Set(['stop', 'kill', 'pause', 'remove']);
/** Actions that take a protected Kubernetes pod down. restart is a kill, so it is included. */
const PROTECTED_NS_BLOCKED: ReadonlySet<ContainerActionKey> = new Set(['stop', 'kill', 'restart', 'pause']);

const SYSTEM_REASON = 'Protected: Conman core system container cannot be changed from within the panel';

/** Capability check only. A missing map or missing key means supported. */
export function getHostCapability(
  host: HostLike | null | undefined,
  key: string,
): { supported: boolean; reason?: string } {
  const caps = host?.host_info?.capabilities;
  if (!caps) return { supported: true };
  const cap = caps[key];
  if (!cap || cap.supported) return { supported: true };
  return { supported: false, reason: cap.reason || `Not supported by this host's runtime` };
}

/** First unsupported capability among keys, or supported. Used for compound operations such as system prune. */
export function getHostCapabilitiesAll(
  host: HostLike | null | undefined,
  keys: readonly string[],
): { supported: boolean; reason?: string } {
  for (const key of keys) {
    const res = getHostCapability(host, key);
    if (!res.supported) return res;
  }
  return { supported: true };
}

export function getContainerActions(
  container: ContainerLike | null | undefined,
  host: HostLike | null | undefined,
  options: ContainerActionOptions = {},
): ContainerActions {
  const protectedNamespaces = options.protectedNamespaces ?? [...DEFAULT_PROTECTED_NAMESPACES];
  const name = container?.name ?? container?.Name ?? '';
  const image = container?.image ?? container?.Image ?? '';
  const isSystem = isConmanSystemContainer(name, image);
  const owner = container?.ownership ?? undefined;
  const kind = owner?.kind;
  const scope = owner?.scope;
  const inProtectedNs = kind === 'kubelet' && !!scope && protectedNamespaces.includes(scope);
  const podLabel = owner?.pod || owner?.workload || name;

  const out = {} as ContainerActions;

  for (const action of CONTAINER_ACTIONS) {
    let reason: string | undefined;
    let hint: string | undefined;
    let warning: string | undefined;
    const block = (r: string, h?: string) => {
      reason ??= r;
      hint ??= h;
    };

    // (a) host capability
    const cap = getHostCapability(host, ACTION_CAPABILITY[action]);
    if (!cap.supported) block(cap.reason ?? 'Not supported by this host');

    // (c) Conman core containers
    if (isSystem && SYSTEM_BLOCKED.has(action)) block(SYSTEM_REASON);

    // (b) ownership
    if (kind === 'kubelet') {
      if (action === 'start') {
        block(
          `Managed by kubelet (${podLabel}); it restarts this container itself`,
          'Inspect with kubectl get events, or change the pod spec',
        );
      } else if (action === 'remove') {
        block(
          `Managed by kubelet (${podLabel}); removing it only gets it re-created`,
          owner?.pod && scope ? `kubectl delete pod ${owner.pod} -n ${scope}` : 'Delete the pod with kubectl instead',
        );
      } else if (action === 'update') {
        block(
          `Managed by kubelet (${podLabel}); resource limits come from the pod spec`,
          'Edit the pod spec or roll the workload with kubectl',
        );
      } else if (action === 'stop' || action === 'kill' || action === 'restart') {
        warning = 'Kubelet will re-create it';
      }
    } else if (kind === 'swarm') {
      if (action === 'remove') {
        block(
          `Managed by Swarm service ${owner?.workload ?? podLabel}; removing a task only gets it rescheduled`,
          'Scale or remove the service instead',
        );
      } else if (action === 'stop' || action === 'kill' || action === 'restart') {
        warning = 'Swarm will reschedule this task';
      }
    } else if (kind === 'replica_group') {
      if (action === 'remove') {
        block(
          `Part of replica group ${owner?.workload ?? podLabel}; the controller re-creates a removed replica. To remove one for good, scale down the group`,
          'Use Scale on the replica group',
        );
      } else if (action === 'stop' || action === 'kill') {
        warning = 'The replica controller will restart it';
      }
    }

    // Protected namespace applies on top of kubelet ownership.
    if (inProtectedNs && PROTECTED_NS_BLOCKED.has(action)) {
      block(
        `Protected Kubernetes namespace ${scope}; disrupting it can break the cluster`,
        'Change this workload with kubectl, outside the panel',
      );
    }

    // A blocking reason wins over a warning.
    if (reason !== undefined) warning = undefined;
    out[action] = { enabled: reason === undefined, reason, hint, warning };
  }

  return out;
}

/** Tooltip text for a button: the plain label when enabled, the reason when blocked, plus any warning. */
export function actionTitle(state: ActionState, label: string): string {
  if (!state.enabled) return state.reason ?? label;
  return state.warning ? `${label} (${state.warning})` : label;
}

/** Memoised per container and host. Uses the current host from HostContext. */
export function useContainerActions(container: ContainerLike | null | undefined): ContainerActions {
  const { currentHost } = useHost();
  return useMemo(() => getContainerActions(container, currentHost), [container, currentHost]);
}

/** Capability for a given host id, falling back to the current host. Unknown host means supported. */
export function useHostCapability(
  hostId: string | null | undefined,
  key: string,
): { supported: boolean; reason?: string } {
  const { hosts, currentHost } = useHost();
  let host: Host | null | undefined = currentHost;
  if (hostId) {
    host = (hosts ?? []).find((h) => h.id === hostId) ?? (currentHost?.id === hostId ? currentHost : undefined);
  }
  return getHostCapability(host, key);
}
