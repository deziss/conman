/**
 * Contrast guard for the Tactical Ice & Copper tokens.
 *
 * These numbers were all computed by hand while the palette was being chosen,
 * and several of them failed: the proposed light copper could not carry a white
 * button label, `--status-healthy` in light mode was 3.60:1, and two of the
 * runtime badges were the same hue. Baking the checks into the suite is the
 * only way they stay true once someone tweaks a hex during a UI review.
 *
 * The test parses src/tokens.css itself, so it cannot drift from what ships.
 */
import { existsSync, readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

// Reads the stylesheet source rather than importing it, so the test checks the
// hex values that actually ship instead of Vite's processed output (a `?raw`
// import is rewritten into a style-injecting module under this config, and the
// jsdom environment gives import.meta.url an http: scheme). Type-checked by
// tsconfig.node.json, which is the project that enables node types.
function readTokensCss(): string {
  let dir = process.cwd();
  for (let up = 0; up < 6; up += 1) {
    const candidate = resolve(dir, 'src/tokens.css');
    if (existsSync(candidate)) return readFileSync(candidate, 'utf8');
    dir = resolve(dir, '..');
  }
  throw new Error(`src/tokens.css not found while walking up from ${process.cwd()}`);
}

const css = readTokensCss();

type Tokens = Record<string, string>;

function parseTheme(pattern: string, flags = ''): Tokens {
  const m = css.match(new RegExp(`${pattern}\\s*\\{([\\s\\S]*?)\\n\\}`, flags));
  if (!m) throw new Error(`could not locate block /${pattern}/ in tokens.css`);
  const body = m[1].replace(/\/\*[\s\S]*?\*\//g, '');
  const tokens: Tokens = {};
  for (const [, name, value] of body.matchAll(/(--[\w-]+):\s*(#[0-9a-fA-F]{6})/g)) {
    tokens[name] = value;
  }
  return tokens;
}

const dark = parseTheme(':root,\\s*\\.dark');
const light = parseTheme('^\\.light', 'm');

function channelLum(v: number): number {
  const c = v / 255;
  return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
}

function luminance(hex: string): number {
  const h = hex.replace('#', '');
  const r = parseInt(h.slice(0, 2), 16);
  const g = parseInt(h.slice(2, 4), 16);
  const b = parseInt(h.slice(4, 6), 16);
  return 0.2126 * channelLum(r) + 0.7152 * channelLum(g) + 0.0722 * channelLum(b);
}

/** WCAG 2.x contrast ratio between two hex colours. */
function contrast(a: string, b: string): number {
  const la = luminance(a);
  const lb = luminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

function hue(hex: string): number {
  const h = hex.replace('#', '');
  const r = parseInt(h.slice(0, 2), 16) / 255;
  const g = parseInt(h.slice(2, 4), 16) / 255;
  const b = parseInt(h.slice(4, 6), 16) / 255;
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  if (max === min) return 0;
  const d = max - min;
  let hueDeg: number;
  if (max === r) hueDeg = ((g - b) / d + (g < b ? 6 : 0)) / 6;
  else if (max === g) hueDeg = ((b - r) / d + 2) / 6;
  else hueDeg = ((r - g) / d + 4) / 6;
  return hueDeg * 360;
}

function hueGap(a: string, b: string): number {
  const d = Math.abs(hue(a) - hue(b));
  return Math.min(d, 360 - d);
}

const TEXT = 4.5; // WCAG AA for normal-size text
const UI = 3.0; // WCAG 1.4.11 for non-text UI components

describe('design tokens: structure', () => {
  it('defines every token in both themes', () => {
    const required = [
      '--bg-canvas',
      '--bg-surface',
      '--bg-elevated',
      '--bg-body',
      '--border-subtle',
      '--border-strong',
      '--text-primary',
      '--text-secondary',
      '--brand-accent',
      '--brand-accent-strong',
      '--brand-accent-text',
      '--brand-muted',
      '--accent-secondary',
      '--accent-secondary-strong',
      '--accent-secondary-text',
      '--accent-secondary-muted',
      '--status-healthy',
      '--status-warning',
      '--status-critical',
      '--status-info',
      '--status-info-strong',
      '--runtime-containerd',
      '--runtime-podman',
      '--runtime-docker',
      '--runtime-kiri',
      '--bg-scrim',
      '--text-on-accent',
    ];
    for (const token of required) {
      expect(dark[token], `dark ${token}`).toBeTruthy();
      expect(light[token], `light ${token}`).toBeTruthy();
    }
  });

  it('exposes each semantic token to Tailwind through @theme inline', () => {
    const theme = css.match(/@theme inline\s*\{([\s\S]*?)\n\}/);
    expect(theme, 'missing @theme inline block').toBeTruthy();
    const block = theme![1];
    for (const token of Object.keys(dark)) {
      if (token === '--ui-radius') continue;
      expect(block, `@theme inline does not map ${token}`).toContain(`var(${token})`);
    }
  });
});

describe('design tokens: text contrast', () => {
  for (const [mode, t] of [['dark', dark], ['light', light]] as const) {
    const pairs: Array<[string, string, string]> = [
      ['body text', '--text-primary', '--bg-canvas'],
      ['body text on surface', '--text-primary', '--bg-surface'],
      ['body text on elevated', '--text-primary', '--bg-elevated'],
      ['muted text', '--text-secondary', '--bg-canvas'],
      ['muted text on surface', '--text-secondary', '--bg-surface'],
      ['muted text on elevated', '--text-secondary', '--bg-elevated'],
      ['copper used as text', '--brand-accent', '--bg-canvas'],
      ['copper text on surface', '--brand-accent', '--bg-surface'],
      ['copper button label', '--brand-accent-text', '--brand-accent'],
      ['copper hover button label', '--brand-accent-text', '--brand-accent-strong'],
      ['ice used as text (links)', '--accent-secondary', '--bg-canvas'],
      ['ice text on surface', '--accent-secondary', '--bg-surface'],
      ['ice text on elevated', '--accent-secondary', '--bg-elevated'],
      ['ice button label', '--accent-secondary-text', '--accent-secondary'],
      ['ice text on ice-muted', '--accent-secondary', '--accent-secondary-muted'],
      ['healthy', '--status-healthy', '--bg-canvas'],
      ['healthy on surface', '--status-healthy', '--bg-surface'],
      ['warning', '--status-warning', '--bg-canvas'],
      ['warning on surface', '--status-warning', '--bg-surface'],
      ['critical', '--status-critical', '--bg-canvas'],
      ['critical on surface', '--status-critical', '--bg-surface'],
      ['info', '--status-info', '--bg-canvas'],
      ['info on surface', '--status-info', '--bg-surface'],
    ];

    it.each(pairs)(`%s stays >= 4.5:1 (${mode})`, (_label, fgTok, bgTok) => {
      const ratio = contrast(t[fgTok], t[bgTok]);
      expect(
        ratio,
        `${mode} ${_label}: ${t[fgTok]} on ${t[bgTok]} = ${ratio.toFixed(2)}:1`,
      ).toBeGreaterThanOrEqual(TEXT);
    });

    // Every saturated fill shares one label token. This is what lets a button
    // say `bg-copper text-on-accent` and stay readable in both themes: in dark
    // the fills are bright (so the label is near-black), in light they are deep
    // (so the label is white). Hardcoding `text-white` breaks one mode or the
    // other, which is exactly what the previous palette did.
    const fills: Array<[string, string]> = [
      ['copper button', '--brand-accent'],
      ['copper hover button', '--brand-accent-strong'],
      ['ice button', '--accent-secondary'],
      ['ice hover button', '--accent-secondary-strong'],
      ['healthy fill', '--status-healthy'],
      ['warning fill', '--status-warning'],
      ['critical fill', '--status-critical'],
      ['info fill', '--status-info'],
      ['info hover fill', '--status-info-strong'],
    ];

    it.each(fills)(`%s label is the more readable of white/ink (${mode})`, (_label, fillTok) => {
      const onTok = t['--text-on-accent'];
      const ratio = contrast(onTok, t[fillTok]);
      expect(
        ratio,
        `${mode} ${_label}: ${onTok} on ${t[fillTok]} = ${ratio.toFixed(2)}:1`,
      ).toBeGreaterThanOrEqual(TEXT);
      // and the *other* choice must be worse, or the token is not earning its keep
      const other = onTok.toLowerCase() === '#ffffff' ? '#0f1419' : '#ffffff';
      expect(
        contrast(other, t[fillTok]),
        `${mode} ${_label}: on-accent should beat ${other}`,
      ).toBeLessThan(ratio);
    });
  }
});

describe('design tokens: non-text UI contrast', () => {
  for (const [mode, t] of [['dark', dark], ['light', light]] as const) {
    const pairs: Array<[string, string, string]> = [
      ['input/focus border vs canvas', '--border-strong', '--bg-canvas'],
      ['input/focus border vs surface', '--border-strong', '--bg-surface'],
      ['containerd badge', '--runtime-containerd', '--bg-canvas'],
      ['podman badge', '--runtime-podman', '--bg-canvas'],
      ['docker badge', '--runtime-docker', '--bg-canvas'],
      ['kiri badge', '--runtime-kiri', '--bg-canvas'],
    ];

    it.each(pairs)(`%s stays >= 3:1 (${mode})`, (_label, fgTok, bgTok) => {
      const ratio = contrast(t[fgTok], t[bgTok]);
      expect(
        ratio,
        `${mode} ${_label}: ${t[fgTok]} on ${t[bgTok]} = ${ratio.toFixed(2)}:1`,
      ).toBeGreaterThanOrEqual(UI);
    });
  }
});

describe('design tokens: accents and status stay distinguishable', () => {
  for (const [mode, t] of [['dark', dark], ['light', light]] as const) {
    // Adjacent-in-practice pairs. These are all rendered as small chips/dots on
    // the same screen, so they must differ in hue even when their luminance is
    // similar (luminance separation between mid-tone accents is never >= 1.5).
    const mustDiffer: Array<[string, string]> = [
      ['--accent-secondary', '--status-info'],
      ['--brand-accent', '--status-warning'],
      ['--brand-accent', '--status-critical'],
      ['--status-healthy', '--status-warning'],
      ['--status-healthy', '--accent-secondary'],
      ['--runtime-docker', '--status-info'],
      ['--runtime-docker', '--accent-secondary'],
      ['--runtime-containerd', '--runtime-podman'],
      ['--runtime-docker', '--runtime-containerd'],
      // Kiri is Docker-API compatible but must never share Docker's blue: in a
      // mixed fleet the badge is the only thing saying which engine a host runs.
      ['--runtime-kiri', '--runtime-docker'],
      ['--runtime-kiri', '--runtime-containerd'],
      ['--runtime-kiri', '--runtime-podman'],
    ];

    it.each(mustDiffer)(`%s vs %s differ by >= 15 degrees (${mode})`, (aTok, bTok) => {
      const gap = hueGap(t[aTok], t[bTok]);
      expect(
        gap,
        `${mode}: ${aTok} ${t[aTok]} and ${bTok} ${t[bTok]} are only ${gap.toFixed(1)} degrees apart`,
      ).toBeGreaterThanOrEqual(15);
    });
  }
});
