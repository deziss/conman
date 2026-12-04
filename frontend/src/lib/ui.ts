import { clsx } from 'clsx';

/**
 * Shared class recipes so the two accents mean the same thing everywhere.
 *
 * Before this file, every surface picked its own accent: the sidebar used eight
 * different "active" colours, focus rings came in cyan/indigo/amber/purple/green
 * depending on which page you were on, and the primary button recipe was
 * copy-pasted across ~50 places. The dual-accent rule is:
 *
 *   copper -> primary actions, active nav, destructive confirmation, wordmark
 *   ice    -> focus, selection, links, telemetry, secondary actions, filters
 */

export const focusRing =
  'outline-none focus-visible:ring-2 focus-visible:ring-ice focus-visible:ring-offset-2 focus-visible:ring-offset-canvas';

export const controlBase = clsx(
  'w-full rounded-ui border border-border-strong bg-surface px-3 py-2 text-sm text-ink',
  'placeholder:text-ink-muted/70 transition-colors',
  'hover:border-ice/60',
  focusRing,
);

type ButtonVariant = 'primary' | 'secondary' | 'ghost' | 'danger' | 'subtle';
type ButtonSize = 'sm' | 'md' | 'lg';

const VARIANT: Record<ButtonVariant, string> = {
  // Copper: the one place the primary accent is always allowed.
  primary: clsx(
    'bg-copper text-copper-on font-semibold shadow-sm',
    'hover:bg-copper-strong active:bg-copper-strong',
    'disabled:hover:bg-copper',
  ),
  // Ice as an outline, not a fill: keeps secondary actions visually quieter.
  secondary: clsx(
    'border border-ice/45 bg-ice-muted/45 text-ice font-medium',
    'hover:bg-ice-muted hover:border-ice',
  ),
  ghost: 'text-ink-muted hover:text-ink hover:bg-elevated',
  subtle: 'bg-elevated text-ink hover:bg-border/60',
  // Danger is a state, not the brand: reserved red, never copper, so a
  // destructive control can never be mistaken for the primary action.
  danger: clsx(
    'bg-critical text-on-accent font-semibold shadow-sm',
    'hover:brightness-110 active:brightness-95',
  ),
};

const SIZE: Record<ButtonSize, string> = {
  sm: 'px-2.5 py-1.5 text-xs gap-1.5',
  md: 'px-4 py-2 text-sm gap-2',
  lg: 'px-5 py-2.5 text-base gap-2',
};

export function buttonVariants(
  opts: { variant?: ButtonVariant; size?: ButtonSize; className?: string } = {},
): string {
  const { variant = 'primary', size = 'md', className } = opts;
  return clsx(
    'inline-flex items-center justify-center rounded-ui transition-colors duration-150',
    'disabled:opacity-50 disabled:cursor-not-allowed',
    focusRing,
    VARIANT[variant],
    SIZE[size],
    className,
  );
}

/**
 * Sidebar item states. Used to render eight different colours depending on the
 * destination; the active indicator is copper everywhere.
 */
export const navItem = (isActive: boolean): string =>
  clsx(
    'relative flex items-center rounded-lg text-sm font-medium transition-colors duration-200 py-2',
    focusRing,
    isActive
      ? 'bg-elevated text-ink before:absolute before:left-0 before:top-1/2 before:-translate-y-1/2 before:h-5 before:w-[2px] before:rounded-full before:bg-copper'
      : 'text-ink-muted hover:bg-elevated hover:text-ink',
  );

export const sectionLabel = 'text-xs font-semibold uppercase tracking-wider text-ink-muted';

/** Inline links and freshness/live indicators use ice. */
export const inlineLink = clsx(
  'text-ice underline decoration-ice/40 underline-offset-2 transition-colors hover:decoration-ice',
  focusRing,
);

/**
 * Small chrome buttons (sidebar footer, toolbar icon buttons). Reads as quiet
 * until hovered, then takes the secondary accent. Not `inlineLink`: these carry
 * an icon and underlining them is wrong.
 */
export const quietAction = clsx(
  'inline-flex items-center gap-1 text-xs text-ink-muted transition-colors hover:text-ice',
  focusRing,
);
