import { useCallback, useRef, useState, type ReactNode } from 'react';
import { clsx } from 'clsx';
import { createPortal } from 'react-dom';

/**
 * Rail tooltip.
 *
 * Collapsing the sidebar to an icon rail takes the text label away, and `title`
 * attributes are not a replacement: they are unreadable on touch, unreachable by
 * keyboard, and slow enough to scan that they hurt more than they help. Headless
 * UI ships no Tooltip component, so this is a small hand-rolled one that behaves
 * like the rails in shadcn's sidebar and Material's rail: it appears instantly, to
 * the right of the rail, for both pointer hover and keyboard focus.
 *
 * It positions from the trigger's bounding box into a `fixed` panel inside a
 * portal, because the sidebar's scroll container would otherwise clip the tip -
 * that clipping is exactly what broke the old host dropdown.
 *
 * The panel only mounts while open, so a collapsed rail with a dozen rows costs
 * nothing until you hover one. Callers pass `enabled={false}` in expanded mode,
 * where the control already shows its label.
 */
export interface RailTipProps {
  /** The label the rail no longer shows. */
  label: string;
  enabled?: boolean;
  /**
   * Distance from the rail's right edge, for triggers that deliberately sit on
   * the border (the fold knob) and would otherwise sit under the tip.
   */
  gap?: number;
  children: ReactNode;
}

const GAP_PX = 10;

export const RailTip = ({ label, enabled = true, gap = GAP_PX, children }: RailTipProps) => {
  const hostRef = useRef<HTMLSpanElement>(null);
  const [coords, setCoords] = useState<{ top: number; left: number } | null>(null);

  const show = useCallback(() => {
    const box = hostRef.current?.getBoundingClientRect();
    if (!box) return;
    // Rows sit inside the rail's gutter, so their own right edge is ~9px short
    // of the frame. Anchoring on the frame keeps a constant gap between the
    // rail and its tooltips instead of a ragged one per row depth.
    const rail = hostRef.current?.closest('[data-collapsed]')?.getBoundingClientRect();
    setCoords({
      top: box.top + box.height / 2,
      left: Math.max(box.right, rail?.right ?? 0) + gap,
    });
  }, [gap]);

  const hide = useCallback(() => setCoords(null), []);

  if (!enabled) return <>{children}</>;

  return (
    <span
      ref={hostRef}
      className="flex w-full min-w-0"
      onMouseEnter={show}
      onMouseLeave={hide}
      onFocus={show}
      onBlur={hide}
      onPointerDown={hide}
    >
      {children}
      {coords &&
        createPortal(
          // aria-hidden: the tip only repeats the accessible name the control
          // already carries, so announcing it again would be double speech.
          <span
            aria-hidden
            className={clsx(
              'pointer-events-none fixed z-[80] -translate-y-1/2 rounded-[0.375rem]',
              'border border-border-strong bg-elevated px-2 py-1 text-[11px] font-medium whitespace-nowrap text-ink',
              'shadow-[0_8px_24px_-8px_rgba(0,0,0,0.7)]',
            )}
            style={{ top: `${coords.top}px`, left: `${coords.left}px` }}
          >
            {label}
          </span>,
          document.body,
        )}
    </span>
  );
};
