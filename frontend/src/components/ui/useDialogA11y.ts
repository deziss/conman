import { useEffect, useRef } from 'react';
import type { RefObject } from 'react';

/**
 * Dependency-free keyboard / screen-reader plumbing for floating layers that are
 * NOT built on Headless UI's <Dialog> (which already ships its own focus trap).
 *
 * While `open` is true it will, as opted into:
 *  - move focus into the layer on open and restore it to the previously focused
 *    element on close,
 *  - cycle Tab / Shift+Tab inside the layer,
 *  - call `onClose` on Escape (only when the layer is actually dismissible),
 *  - close on a click/touch outside the layer,
 *  - lock background scrolling without losing the user's scroll position.
 *
 * It deliberately does not render anything and does not change colours, spacing
 * or radii — behaviour and ARIA only.
 */

/** Focusable descendants, in document order. Mirrors what a focus trap needs. */
const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'audio[controls]',
  'video[controls]',
  '[tabindex]:not([tabindex="-1"])',
  '[contenteditable]:not([contenteditable="false"])',
].join(',');

function getFocusable(container: HTMLElement): HTMLElement[] {
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    el => el.tabIndex !== -1 && el.getAttribute('aria-hidden') !== 'true' && !el.hasAttribute('inert')
  );
}

function isVisible(el: HTMLElement): boolean {
  return el.offsetWidth > 0 || el.offsetHeight > 0 || el.getClientRects().length > 0;
}

/* Scroll lock is ref-counted so a toast + modal stack (or two dialogs in a row)
 * restores exactly the inline styles the page had before the first layer opened. */
let scrollLockCount = 0;
let savedBodyStyles: { overflow: string; paddingRight: string } | null = null;

function lockBodyScroll() {
  if (scrollLockCount === 0) {
    const body = document.body;
    savedBodyStyles = { overflow: body.style.overflow, paddingRight: body.style.paddingRight };
    const scrollbarWidth = window.innerWidth - document.documentElement.clientWidth;
    body.style.overflow = 'hidden';
    if (scrollbarWidth > 0) {
      const current = parseFloat(window.getComputedStyle(body).paddingRight) || 0;
      body.style.paddingRight = `${current + scrollbarWidth}px`;
    }
  }
  scrollLockCount += 1;
}

function unlockBodyScroll() {
  scrollLockCount = Math.max(0, scrollLockCount - 1);
  if (scrollLockCount === 0 && savedBodyStyles) {
    document.body.style.overflow = savedBodyStyles.overflow;
    document.body.style.paddingRight = savedBodyStyles.paddingRight;
    savedBodyStyles = null;
  }
}

export interface DialogA11yOptions {
  /** Whether the layer is currently mounted/visible. */
  open: boolean;
  /** The layer element itself (the thing that receives focus and is trapped). */
  containerRef: RefObject<HTMLElement | null>;
  /** Called when Escape or an outside click asks the layer to close. */
  onClose?: () => void;
  /**
   * False for genuinely unclosable layers (e.g. an in-flight destructive task).
   * Keeps the trap and the ARIA but suppresses Escape / outside-click dismissal.
   */
  dismissible?: boolean;
  /** Move focus into the layer on open and restore it on close. Default true. */
  trapFocus?: boolean;
  /** Tab / Shift+Tab cycle within the layer. Default true. */
  cycleFocus?: boolean;
  /** Escape (and outside click) closes it. Default true, gated on `dismissible`. */
  closeOnEscape?: boolean;
  /** A click outside the layer closes it. Default false. */
  closeOnOutsideClick?: boolean;
  /** Prevent background scrolling while open, without losing the scroll offset. Default true. */
  lockScroll?: boolean;
}

export function useDialogA11y({
  open,
  containerRef,
  onClose,
  dismissible = true,
  trapFocus = true,
  cycleFocus = true,
  closeOnEscape = true,
  closeOnOutsideClick = false,
  lockScroll = true,
}: DialogA11yOptions): void {
  // Kept in a ref so the keydown listener never goes stale when onClose is re-created each render.
  const closeRef = useRef(onClose);
  closeRef.current = onClose;

  /* Focus in on open, focus back out on close. The effect re-runs when `open`
   * flips, so cleanup sees the container that just closed. */
  useEffect(() => {
    if (!open || !trapFocus) return;
    const container = containerRef.current;
    if (!container) return;

    const previouslyFocused = document.activeElement instanceof HTMLElement ? document.activeElement : null;

    const focusInitial = () => {
      const target = container.querySelector<HTMLElement>('[data-autofocus]');
      if (target) {
        target.focus();
        return;
      }
      // An explicit tabindex="-1" on the panel is the usual "focus me first" hint.
      if (container.hasAttribute('tabindex') && isVisible(container)) {
        container.focus();
        return;
      }
      const focusables = getFocusable(container).filter(isVisible);
      (focusables[0] ?? container).focus();
    };

    // Wait a frame so freshly mounted (and animated) content is measurable.
    const raf = window.requestAnimationFrame(focusInitial);

    return () => {
      window.cancelAnimationFrame(raf);
      if (previouslyFocused && previouslyFocused.isConnected) {
        previouslyFocused.focus();
      }
    };
  }, [open, trapFocus, containerRef]);

  /* Keyboard (trap + Escape) and optional outside-click handling. */
  useEffect(() => {
    if (!open) return;
    if (!cycleFocus && !closeOnEscape && !closeOnOutsideClick) return;

    const onKeyDown = (event: KeyboardEvent) => {
      const container = containerRef.current;
      if (!container) return;

      if (event.key === 'Escape') {
        if (!closeOnEscape || !dismissible) return;
        event.stopPropagation();
        closeRef.current?.();
        return;
      }

      if (event.key !== 'Tab' || !cycleFocus) return;

      const focusables = getFocusable(container).filter(isVisible);
      if (focusables.length === 0) {
        event.preventDefault();
        container.focus();
        return;
      }

      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement as HTMLElement | null;
      const inside = active !== null && container.contains(active);

      if (event.shiftKey) {
        if (!inside || active === first || !focusables.includes(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (!inside || active === last) {
        event.preventDefault();
        first.focus();
      }
    };

    const onPointerDown = (event: PointerEvent) => {
      if (!closeOnOutsideClick || !dismissible) return;
      const container = containerRef.current;
      if (!container) return;
      const target = event.target;
      if (target instanceof Node && !container.contains(target)) {
        closeRef.current?.();
      }
    };

    document.addEventListener('keydown', onKeyDown, true);
    if (closeOnOutsideClick) document.addEventListener('pointerdown', onPointerDown, true);

    return () => {
      document.removeEventListener('keydown', onKeyDown, true);
      if (closeOnOutsideClick) document.removeEventListener('pointerdown', onPointerDown, true);
    };
  }, [open, cycleFocus, closeOnEscape, closeOnOutsideClick, dismissible, containerRef]);

  useEffect(() => {
    if (!open || !lockScroll) return;
    lockBodyScroll();
    return () => unlockBodyScroll();
  }, [open, lockScroll]);
}
