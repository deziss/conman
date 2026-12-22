import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

/**
 * Compact Density is a user-visible switch in Settings. It once shipped with
 * three CSS rules whose selectors (`glass-card`, `compact-table-cell`,
 * `compact-dense-py`) matched no element in the app, so the toggle changed table
 * rows and silently nothing else. These tests pin the property that was actually
 * broken: the class the app applies must have rules, and those rules must target
 * selectors that exist.
 */

const cssPath = resolve(__dirname, '../index.css');
const css = readFileSync(cssPath, 'utf8');

/** Every `html.density-compact X` selector in the stylesheet. */
function densityRules(source: string): string[] {
  return [...source.matchAll(/html\.density-compact\s+([^{,]+)(?:\s*,\s*[^{]+)*\s*\{/g)]
    .flatMap((m) => m[0].slice(0, m[0].indexOf('{')).split(','))
    .map((s) => s.replace(/\s+/g, ' ').trim())
    .filter(Boolean);
}

const rules = densityRules(css);
const targets = rules.join(' ');

describe('compact density', () => {
  it('has rules for the class the app actually applies', () => {
    // SettingsContext adds `density-compact` to <html>. If that string is renamed
    // on one side only, the setting becomes a no-op again with no console error
    // and no failing render — invisible from inside the app.
    const ctx = readFileSync(resolve(__dirname, '../contexts/SettingsContext.tsx'), 'utf8');
    expect(ctx).toContain("root.classList.add('density-compact')");
    expect(rules.length).toBeGreaterThan(0);
  });

  it('reaches table cells and the page chrome, not tables alone', () => {
    expect(targets).toMatch(/table\s+(?:th|td)/);
    // Reaching only tables was the original bug.
    expect(targets).toMatch(/(?:^|\s)main(?:\s|$)/);
  });

  it('does not target the selectors that made it a no-op', () => {
    // These three class names appear nowhere in the component tree, so any rule
    // mentioning them is dead CSS pretending to be a feature.
    for (const dead of ['glass-card', 'compact-table-cell', 'compact-dense-py']) {
      expect(targets).not.toContain(dead);
    }
  });

  it('is additive, so comfortable mode is untouched', () => {
    // Every override must be gated behind the class. A bare `table td { ...
    // !important }` would tighten rows for users who never enabled the setting.
    expect(css).not.toMatch(/(^|\n)\s*(?:html\s+)?table\s+td\s*\{[^}]*!important/);
  });
});
