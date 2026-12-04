/**
 * Read design tokens from CSS custom properties.
 *
 * Some surfaces cannot take Tailwind classes — the xterm.js terminal theme and
 * the Recharts sparklines both want real colour values in JS. Reading them from
 * the live `:root` keeps those surfaces on the same tokens as the rest of the
 * UI, so they follow theme switches with no duplicated hex list to maintain.
 */
import { useMemo } from 'react';
import { useTheme } from '../contexts/ThemeContext';

/** Value of a CSS custom property on `<html>`, e.g. `token('--brand-accent')`. */
export function token(name: string, fallback = ''): string {
  if (typeof window === 'undefined') return fallback;
  const value = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return value || fallback;
}

/**
 * Terminal palette for xterm.js.
 *
 * The 16 ANSI slots use status/runtime tokens and are identical in both modes:
 * log output is machine data and shouldn't change hue when you change chrome.
 * Background, foreground, cursor and selection track the theme.
 */
export function terminalTheme(): Record<string, string> {
  return {
    background: token('--bg-canvas', '#0f1419'),
    foreground: token('--text-primary', '#e6edf3'),
    cursor: token('--accent-secondary', '#7cc4d8'),
    cursorAccent: token('--bg-canvas', '#0f1419'),
    selectionBackground: token('--accent-secondary-muted', '#162c36'),
    black: '#1f2933',
    red: token('--status-critical', '#f87171'),
    green: token('--status-healthy', '#34d399'),
    yellow: token('--status-warning', '#fbbf24'),
    blue: token('--status-info', '#818cf8'),
    magenta: token('--runtime-podman', '#e879c9'),
    cyan: token('--accent-secondary', '#7cc4d8'),
    white: token('--text-secondary', '#8b9bb0'),
    brightBlack: token('--border-strong', '#5a7691'),
    brightRed: '#fca5a5',
    brightGreen: '#6ee7b7',
    brightYellow: '#fcd34d',
    brightBlue: '#a5b4fc',
    brightMagenta: '#f0abfc',
    brightCyan: token('--accent-secondary-strong', '#97d1e1'),
    brightWhite: token('--text-primary', '#e6edf3'),
  };
}

/**
 * Chart line/fill colours bound to the active theme.
 *
 * Callers render SVG attributes, so they need concrete values *and* a re-render
 * when the theme flips. `theme` looks unnecessary to the linter — the effect
 * reads globals — but it is what changes when `.dark`/`.light` is committed to
 * `<html>`, which is exactly when the token values change.
 */
export function useChartColors(): { cpu: string; memory: string } {
  const { theme } = useTheme();
  // eslint-disable-next-line react-hooks/exhaustive-deps
  return useMemo(
    () => ({
      // CPU is live telemetry (ice); memory is capacity (copper).
      cpu: token('--accent-secondary', '#7cc4d8'),
      memory: token('--brand-accent', '#e08e5a'),
    }),
    [theme],
  );
}
