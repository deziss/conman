import clsx from 'clsx';
import type { OwnershipKind } from '../../types/host';

const LABEL: Record<OwnershipKind, string> = {
  kubelet: 'Kubelet',
  swarm: 'Swarm',
  compose: 'Compose',
  replica_group: 'Replica group',
  podman_pod: 'Podman pod',
  none: 'Standalone',
};

interface OwnershipBadgeProps {
  kind: string | null | undefined;
  /** Workload was inferred from sandbox labels rather than declared by the runtime. */
  inferred?: boolean;
  className?: string;
}

/**
 * Who manages a container or workload. Neutral on purpose: ownership is a fact,
 * not a status, so it takes no status colour and no action accent.
 */
export const OwnershipBadge = ({ kind, inferred, className }: OwnershipBadgeProps) => {
  const known = (kind ?? 'none') as OwnershipKind;
  const label = LABEL[known] ?? kind ?? 'Unknown';
  return (
    <span className={clsx('inline-flex items-center gap-1.5 whitespace-nowrap', className)}>
      <span className="rounded-ui border border-border-strong bg-elevated px-1.5 py-0.5 text-[11px] font-medium text-ink">
        {label}
      </span>
      {inferred && (
        <span
          className="text-[11px] italic text-ink-muted"
          title="Inferred from pod labels, not declared by the runtime. The replica count is what was observed."
        >
          inferred
        </span>
      )}
    </span>
  );
};
