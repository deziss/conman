import type { ReactNode } from 'react';
import clsx from 'clsx';

/**
 * Small inline placeholder for a value that has not arrived yet.
 *
 * LoadingState owns the "whole page is loading" case, but most slow numbers
 * live inside chrome that is already on screen (a KPI card, a table cell, a
 * stat strip). Rendering `0` or `-` there is worse than rendering nothing: a
 * dashboard that says "0 OOM kills" while the request is still in flight is
 * an authoritative-looking lie, and operators make decisions from these
 * panels. This is the "we do not know yet, and we are still working" state.
 */
export const SkeletonBar = ({
  className,
  label,
}: {
  className?: string;
  /**
   * Announced in place of the missing value. Set it on the *first* placeholder
   * in a group only, so a screen reader hears "Loading" once instead of once
   * per bar; the rest are hidden from assistive tech as decoration.
   */
  label?: string;
}) => {
  const cls = clsx(
    'inline-block align-middle rounded bg-elevated animate-pulse select-none',
    className ?? 'h-4 w-16',
  );
  return label ? (
    <span role="status" aria-label={label} className={cls} />
  ) : (
    <span aria-hidden="true" className={cls} />
  );
};

/**
 * Skeleton rows for a table body.
 *
 * Tables are where a missing loader hurts most: the header is already painted,
 * so an empty `<tbody>` reads as "zero rows" rather than "still loading".
 * Matching the column count keeps the header and the placeholder aligned, which
 * is what makes it feel like the same table filling in.
 */
export const SkeletonRow = ({
  columns,
  rows = 4,
  label,
}: {
  columns: number;
  rows?: number;
  label?: string;
}) => (
  <>
    {Array.from({ length: rows }).map((_, i) => (
      <tr key={i} aria-hidden={i > 0}>
        <td colSpan={columns} className="py-3 px-1">
          <SkeletonBar
            className="h-4 w-full"
            label={i === 0 ? (label ?? 'Loading rows') : undefined}
          />
        </td>
      </tr>
    ))}
  </>
);

/**
 * A table that keeps its rows while re-fetching should still say so.
 *
 * Full-page skeletons are right for a first load, wrong for a refresh: replacing
 * a table an operator is reading with a pulsing placeholder destroys the thing
 * they were looking at. This keeps the rows and marks the container busy.
 */
export const BusyTable = ({
  busy,
  children,
  label = 'Refreshing',
}: {
  busy: boolean;
  children: ReactNode;
  label?: string;
}) => (
  <div className="relative" aria-busy={busy || undefined}>
    {children}
    {busy && (
      <div className="pointer-events-none absolute inset-x-0 top-0 z-10 h-0.5 overflow-hidden rounded-full">
        <div className="h-full w-1/3 rounded-full bg-ice/70 animate-track-indeterminate" />
      </div>
    )}
    {busy && <span className="sr-only">{label}…</span>}
  </div>
);

export default SkeletonBar;
