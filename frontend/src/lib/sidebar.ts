import type { CSSProperties } from 'react';

/**
 * Sidebar chrome helpers.
 *
 * One number drives everything: the layout root owns `--sidebar-width`, the
 * sidebar reads it as its `width` and the main region reads it as its
 * `margin-left`. Because only the custom property's value flips, both width
 * transitions animate from a single source of truth and cannot drift apart.
 *
 * Geometric motion (width, margin) is linear and 200ms with no spring; labels
 * fade and slide on a shorter 120ms clock with the standard easing curve, so
 * text is already gone before the rail narrows around it.
 */

/* 72px = the rail's own row geometry: 12px gutter + a 40px icon box + 20px of
   slack, which is where the scrollbar pill sits instead of on top of the icons. */

export const RAIL_WIDTH_REM = 4.5;

/** 256px: fits "Notification Preferences"-length labels without truncation. */
export const EXPANDED_WIDTH_REM = 16;

export const COLLAPSED_STORAGE_KEY = 'conman.sidebarCollapsed.v1';

/** Below this viewport width the sidebar starts collapsed. */
export const COLLAPSE_BREAKPOINT_PX = 1280;

export type SidebarWidthVars = CSSProperties & {
  '--sidebar-width': string;
};

/** Inline style for the layout root; the only place the width is decided. */
export function sidebarWidthVars(isCollapsed: boolean): SidebarWidthVars {
  const rem = isCollapsed ? RAIL_WIDTH_REM : EXPANDED_WIDTH_REM;
  return { '--sidebar-width': `${rem}rem` };
}

/** Reads the layout root's token; never set a width class alongside this. */
export const sidebarFrameClass =
  'w-[var(--sidebar-width)] min-w-[var(--sidebar-width)] transition-[width] duration-200 ease-linear motion-reduce:transition-none';

/** The main region begins exactly where the sidebar ends. */
export const mainInsetClass =
  'ml-[var(--sidebar-width)] transition-[margin-left] duration-200 ease-linear motion-reduce:transition-none';

const LABEL_MOTION =
  'transition-[opacity,transform] duration-[120ms] ease-[cubic-bezier(0.2,0,0,1)] motion-reduce:transition-none';

/**
 * Label reveal for the rail: opacity plus a small x-shift, nothing that changes
 * layout. `hidden` and `w-0` cannot be interpolated, which is why the previous
 * implementation snapped instead of sliding.
 *
 * `flex-1 min-w-0 overflow-hidden` is load-bearing, not decoration: it lets the
 * label shrink below its intrinsic width so the crop happens at the row's inner
 * edge. A label given `flex-none` (or `width: max-content`) instead keeps its
 * intrinsic 100-150px width, and the rail then paints words, `kbd` hints and
 * badges 40px past its own right border while the text is at opacity 0.
 */
export function railLabelClass(isCollapsed: boolean): string {
  return [
    'min-w-0 flex-1 overflow-hidden whitespace-nowrap',
    LABEL_MOTION,
    isCollapsed ? '-translate-x-1 opacity-0' : 'translate-x-0 opacity-100',
  ].join(' ');
}

/** Copper bar for the active nav item, present in both rail and expanded modes. */
export const ACTIVE_INDICATOR =
  'pointer-events-none absolute left-0 top-1/2 h-5 w-[2px] -translate-y-1/2 rounded-full bg-copper';

/* ---------------------------------------------------------------------------
   Row geometry
   Same classes in both modes; only labels fade. A row that changed height,
   padding or icon box between modes is what made the old rail reflow and jump.
   ------------------------------------------------------------------------ */

/* ---------------------------------------------------------------------------
   Rail grid
   72px of rail, 40px of icon box, and I want that box optically centered, but
   every block lives inside the aside's 1px right border, so the usable band is
   71px and its centre is x=35.5. Centering the box means its left edge is
   x=15.5, which is 8px of container gutter plus 7.5px of row padding. Stating
   both numbers once keeps the logo, the fold control, the host switcher, the
   nav rows and the footer columns on the same line; when each block picked its
   own gutter the icons sat ~4px left of the rail's centre and the whole rail
   read as drifted left even though nothing looked wrong individually.
   ------------------------------------------------------------------------ */

/* A block row in a column flex container inherits `min-width: auto`, so its
   min-content width is allowed to push it wider than the 72px parent. That is
   why a `flex-1 min-w-0` label still drew at x=111 in a 72px rail: the label
   was innocent, the row around it was 145px wide and hung off the frame. Every
   child of the rail opts out with this, which is what makes the labels' crop
   happen at the rail's inner edge as intended. */
export const RAIL_BLOCK = 'w-full min-w-0';

/** Container gutter for each block of the rail. */
export const RAIL_PAD = 'px-2';

/**
 * Horizontal padding of a full-bleed row inside that gutter: 8 + 7.5 = 15.5px to
 * the icon box, which centres its 40px inside the 71px band left by the frame's
 * 1px right border.
 */
export const ROW_PAD = 'pl-[7.5px] pr-2';

/**
 * The same inset for a row that is a direct child of the frame instead of
 * living inside a padded block (the logo row). Both routes must land the icon
 * box on the same x or the rail's columns visibly refuse to line up.
 */
export const FRAME_ROW_PAD = 'pl-[15.5px] pr-2';

/** Nav row: 44px pitch, icon box on the rail's centre line. */
export const NAV_ROW = `group/nav relative flex h-11 w-full items-center rounded-[0.375rem] ${ROW_PAD} text-sm font-medium text-ink-muted`;

/** Leading icon box, shared by nav rows, the host switcher and footer controls. */
export const ICON_SLOT =
  'grid h-10 w-10 shrink-0 place-items-center rounded-[0.375rem] transition-colors duration-[120ms]';

/**
 * Row that holds the version stamp and the plan name; short to stay quiet.
 * `text-left` is not cosmetic: a `<button>`'s UA `text-align: center` inherits
 * into its children, which is how the footer labels ended up floating in the
 * middle of the sidebar, detached from their icons.
 */
export const META_ROW = `flex h-6 items-center gap-1.5 text-left ${ROW_PAD}`;

/* ---------------------------------------------------------------------------
   Fold knob

   A round control that straddles the rail's right border. It has to be `fixed`:
   the aside is `overflow-y: auto` (load-bearing, see RAIL_BLOCK), and a `auto`
   overflow on one axis forces the other axis to clip too, so an `absolute`
   child can never cross that border. A fixed box takes the viewport as its
   containing block and ignores the aside's clipping, while still inheriting
   `--sidebar-width` from the layout root through the DOM, which is what lets
   the knob track the fold with the same 200ms linear clock as the frame.

   Centring it on the border means `left = width - size/2`.
   ------------------------------------------------------------------------ */

/** Diameter of the fold control. */
export const FOLD_KNOB_SIZE_PX = 26;

/** Vertical centre of the control: the middle of the 56px brand row, so it reads
 *  as part of the header rather than floating above the list. */
export const FOLD_KNOB_CENTRE_PX = 28;

/**
 * The knob's own box. `left` is a `calc()` on the layout root's token rather
 * than a class so the value stays derived from the single width source. The
 * stacking context is the aside's (z-50), so the knob's z-index only has to sit
 * above the rail's rows, and the portaled tooltip above it again.
 */
export const foldKnobBoxStyle: CSSProperties = {
  top: `${FOLD_KNOB_CENTRE_PX - FOLD_KNOB_SIZE_PX / 2}px`,
  left: `calc(var(--sidebar-width) - ${FOLD_KNOB_SIZE_PX / 2}px)`,
  width: `${FOLD_KNOB_SIZE_PX}px`,
  height: `${FOLD_KNOB_SIZE_PX}px`,
};

/** Frame that holds the knob: out of flow, and it slides with the frame. It is a
 *  grid so the tooltip wrapper inside it fills the 26×26 box and stays a hover
 *  target; the knob itself is the wrapper's only child. */
export const FOLD_KNOB_FRAME =
  'fixed z-[55] grid place-items-stretch transition-[left] duration-200 ease-linear motion-reduce:transition-none';

/**
 * The control itself. The surface has to be opaque and carry a border: it sits
 * half on the rail and half on the page, so a translucent fill would show the
 * seam straight through it.
 */
export const FOLD_KNOB_BUTTON =
  'grid h-full w-full place-items-center rounded-full border border-border-strong bg-elevated ' +
  'text-ink-muted shadow-[0_2px_10px_-2px_rgba(0,0,0,0.65)] transition-[color,background-color,border-color,transform] duration-[120ms] ' +
  'hover:border-ice/60 hover:text-ink active:scale-95';

/**
 * Account / action menu entry: quieter than a nav row, same type scale.
 * The hover fill is inset and rounded (the panel adds the horizontal gutter)
 * so it reads as a target, not as a highlight over the whole panel width.
 */
export const MENU_ITEM =
  'flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-left text-[12px] text-ink-muted transition-colors hover:bg-elevated hover:text-ink';

/**
 * Popover body shared by the host switcher and the account menu.
 *
 * `z-30` is not decoration: nav rows are `position: relative` (they carry the
 * active indicator), and a positioned sibling that comes later in the DOM paints
 * above an unpositioned panel, which is how the host list ended up behind the
 * menu instead of in front of it.
 */
/**
 * Gutter inside every menu panel. Rows carry a rounded hover highlight, and a
 * rounded highlight that kisses the panel border looks like a clipping bug, so
 * the panel owes each row one step of air on all four sides.
 */
export const MENU_PANEL_PADDING = 'p-1';

export const MENU_PANEL =
  `z-30 max-h-72 overflow-y-auto thin-scroll rounded-[0.375rem] border border-border bg-surface ${MENU_PANEL_PADDING} shadow-[0_16px_40px_-12px_rgba(0,0,0,0.65)]`;

/**
 * Filter box for a menu that can outgrow the panel (the host switcher). It is
 * `sticky` because the panel scrolls: a search field that scrolls away in a
 * 40-agent list is a field you cannot read what you typed into.
 */
export const MENU_FIELD_STICKY =
  'sticky top-0 z-10 -m-1 mb-1 border-b border-border bg-surface p-1';

export const MENU_FIELD =
  'w-full rounded-md border border-border bg-canvas px-2.5 py-1.5 pl-7 text-[12px] text-ink ' +
  'placeholder:text-ink-muted/70 transition-colors hover:border-ice/50 ' +
  'focus:outline-none focus-visible:border-ice focus-visible:ring-2 focus-visible:ring-ice/30';

/**
 * Fleet size above which the panel gains a scroll region tall enough that a
 * glance is no longer enough. The search field itself is always available
 * (see HostList); this constant marks the point where the field earns its
 * place and the placeholder switches to the counted form.
 */
export const HOST_SEARCH_THRESHOLD = 4;

export interface HostSearchRow {
  name: string;
  hostname?: string;
  host_info?: { hostname?: string };
}

/**
 * Which agents a filter keeps. Matches on the name and the reported hostname
 * (agents are often registered under one and known by the other), case-insensitive
 * and whitespace-trimmed. The API nests the reported hostname under `host_info`
 * while some local rows carry it flat, so both shapes are read. Pure so the rule
 * is testable without rendering 40 fake hosts.
 */
export function filterHosts<T extends HostSearchRow>(hosts: T[], query: string): T[] {
  const q = query.trim().toLowerCase();
  if (!q) return hosts;
  return hosts.filter(
    (h) =>
      h.name.toLowerCase().includes(q) ||
      (h.hostname ?? h.host_info?.hostname)?.toLowerCase().includes(q) ||
      false,
  );
}

/* -------------------------------------------------------------------------
   Host flyout

   The rail is `overflow-y: auto` so that nothing in it can be painted outside
   the frame (a `flex` child's `min-width: auto` otherwise lets label boxes hang
   off a 72px rail). That clips an absolutely positioned dropdown, so the panel
   is positioned `fixed` against the trigger's box instead; a fixed box ignores
   its ancestors' clipping. Pure function so the geometry is testable.
   ---------------------------------------------------------------------- */
export interface Rect {
  top: number;
  bottom: number;
  left: number;
  right: number;
}

export interface FlyoutPlacement {
  top: number;
  left: number;
  width: number;
}

const FLYOUT_GAP_PX = 4;
const FLYOUT_EDGE_PX = 8;
/** Enough room for the host list without a scrollbar in most cases. */
const FLYOUT_HEIGHT_PX = 288;

/**
 * Where a popover body goes for a given trigger.
 *
 * A `side` panel (the rail) is anchored to the frame's outer edge and vertically
 * aligned with the trigger; a `below` panel (expanded) drops under the trigger and
 * is aligned with its left edge. `above: true` lifts the panel so it grows upward
 * instead, which is what the account menu at the bottom of the rail needs.
 */
export interface FlyoutSpec {
  anchor: 'side' | 'below';
  above?: boolean;
  width: number;
  /** Approximate panel height, used only to keep the panel inside the viewport. */
  height: number;
}

export function flyoutPlacement(
  trigger: Rect,
  spec: FlyoutSpec,
  viewport: { width: number; height: number },
): FlyoutPlacement {
  const width = Math.min(
    spec.width,
    viewport.width - FLYOUT_EDGE_PX * 2,
  );

  const left =
    spec.anchor === 'side'
      ? Math.min(trigger.right + FLYOUT_GAP_PX, viewport.width - width - FLYOUT_EDGE_PX)
      : Math.max(FLYOUT_EDGE_PX, Math.min(trigger.left, viewport.width - width - FLYOUT_EDGE_PX));

  let top: number;
  if (spec.above) {
    // Grow upward from the trigger, but never past the top edge.
    top = trigger.top - spec.height - FLYOUT_GAP_PX;
    if (top < FLYOUT_EDGE_PX) top = FLYOUT_EDGE_PX;
  } else {
    top = spec.anchor === 'side' ? trigger.top : trigger.bottom + FLYOUT_GAP_PX;
    const max = viewport.height - spec.height - FLYOUT_EDGE_PX;
    if (top > max) top = Math.max(FLYOUT_EDGE_PX, max);
  }
  return { top, left, width };
}

export function hostFlyoutPlacement(
  trigger: Rect,
  isCollapsed: boolean,
  viewport: { width: number; height: number },
): FlyoutPlacement {
  return flyoutPlacement(
    trigger,
    {
      anchor: isCollapsed ? 'side' : 'below',
      width: isCollapsed ? 256 : Math.max(trigger.right - trigger.left, 224),
      height: FLYOUT_HEIGHT_PX,
    },
    viewport,
  );
}
