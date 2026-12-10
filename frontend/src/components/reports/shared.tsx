import type { ReactNode, ThHTMLAttributes } from "react";
import { clsx } from 'clsx';
import { buttonVariants } from '../../lib/ui';

export const ReportStatus = ({ loading, error }: { loading: boolean; error: string | null }) => {
  if (error) return <p role="alert" className="text-sm text-critical">{error}</p>;
  if (loading) return <p className="text-sm text-ink-muted animate-pulse">Loading report…</p>;
  return null;
};

export const NotAvailable = () => (
  <span className="text-sm font-normal text-ink-muted">Not available on this runtime</span>
);

export const StatTile = ({ label, value, hint }: { label: string; value: ReactNode; hint?: ReactNode }) => (
  <div className="rounded-ui border border-border bg-surface p-3 min-w-0">
    <p className="text-xs font-medium text-ink-muted">{label}</p>
    <div className="mt-1 text-lg font-semibold text-ink font-mono truncate">{value}</div>
    {hint && <p className="mt-0.5 text-xs text-ink-muted truncate">{hint}</p>}
  </div>
);

export const StatTileGrid = ({ children }: { children: ReactNode }) => (
  <div className="grid grid-cols-2 gap-3 md:grid-cols-4 xl:grid-cols-6">{children}</div>
);

export const CsvButton = ({ onClick, busy }: { onClick: () => void; busy: boolean }) => (
  <button type="button" onClick={onClick} disabled={busy} className={buttonVariants({ variant: 'secondary', size: 'sm' })}>
    {busy ? 'Exporting…' : 'Export CSV'}
  </button>
);

/** Table shell shared by the three reports. */
export const ReportTable = ({ children, label }: { children: ReactNode; label: string }) => (
  <div className="overflow-x-auto rounded-ui border border-border">
    <table aria-label={label} className="w-full text-left text-sm text-ink-muted">
      {children}
    </table>
  </div>
);

export const Th = ({ children, className, ...rest }: ThHTMLAttributes<HTMLTableCellElement>) => (
  <th scope="col" className={clsx('px-3 py-2 text-xs font-medium uppercase tracking-wide text-ink-muted bg-elevated', className)} {...rest}>
    {children}
  </th>
);

export const Td = ({ children, className }: { children: ReactNode; className?: string }) => (
  <td className={clsx('px-3 py-2 align-top text-ink', className)}>{children}</td>
);

export const ActionBadge = ({ action }: { action: string }) => {
  const tone =
    action === 'built' || action === 'pulled' || action === 'loaded' ? 'border-ice/30 bg-ice-muted/40 text-ice'
      : action === 'pruned' || action === 'removed' ? 'border-warning/30 bg-warning/10 text-warning'
        : 'border-border text-ink-muted';
  return (
    <span className={clsx('inline-flex items-center rounded border px-1.5 py-0.5 text-xs font-medium', tone)}>
      {action}
    </span>
  );
};
