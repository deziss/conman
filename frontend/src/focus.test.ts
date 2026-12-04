/**
 * Guard for focus treatment.
 *
 * index.css sets one app-wide `:focus-visible` outline, but it is written with
 * `:where(...)` so it contributes zero specificity - which means every
 * `focus:outline-none` in this codebase defeats it. On a control that has one
 * and no ring, keyboard focus is invisible, so `focus:outline-none` is legal
 * only next to an explicit ring or border.
 *
 * Focus is also where the *secondary* accent is mandatory: a ring drawn in a
 * status colour makes "this field is selected" read as "this field is broken",
 * which is how the app ended up with red and green focus rings.
 *
 * The JSX element a class string is applied to is what decides whether the rule
 * applies, so the check reads the tag preceding each class literal. Headless UI
 * puts `focus:outline-none` on containers it renders that are not themselves
 * focusable; those are listed in NON_FOCUSABLE. Everything else - input, select,
 * textarea, button, and Headless UI's Switch/Tab/Listbox.Button, all of which
 * render a real focusable element - must carry a replacement.
 */
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

function findSrcDir(): string {
  let dir = process.cwd();
  for (let up = 0; up < 6; up += 1) {
    const candidate = resolve(dir, 'src');
    if (existsSync(resolve(candidate, 'tokens.css'))) return candidate;
    dir = resolve(dir, '..');
  }
  throw new Error(`src/tokens.css not found while walking up from ${process.cwd()}`);
}

const srcDir = findSrcDir();

function listSources(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = resolve(dir, entry);
    if (statSync(full).isDirectory()) out.push(...listSources(full));
    else if (/\.tsx$/.test(entry) && !/\.test\.tsx?$/.test(entry)) out.push(full);
  }
  return out;
}

const files = listSources(srcDir);
const rel = (f: string) => f.slice(srcDir.length + 1).replace(/\\/g, '/');

/** Rendered by Headless UI, not focusable themselves - no ring needed. */
const NON_FOCUSABLE = new Set(['Tab.Panel', 'Tab.List', 'Tab.Panels', 'Menu.Items', 'Listbox.Options']);

type Site = { file: string; line: number; tag: string; cls: string };

/** Every className literal containing `focus:outline-none`, tagged with its JSX element. */
function outlineSites(): Site[] {
  const sites: Site[] = [];
  // Class strings are usually plain quotes, but a conditional toggle uses a
  // template literal, so `${...}` interpolations must be tolerated too. The
  // quote characters are built numerically to keep a backtick out of the source.
  const Q = String.fromCharCode(34, 39, 96);
  const body = String.raw`(?:[^` + Q + String.raw`{}]|\$\{[^}]*\})*`;
  const literal = new RegExp(`(?:className|class)=\\{?[${Q}](${body})[${Q}]`, 'g');
  for (const file of files) {
    const source = readFileSync(file, 'utf8');
    for (const m of source.matchAll(literal)) {
      if (!m[1].includes('focus:outline-none')) continue;
      const before = source.slice(0, m.index);
      const tags = [...before.matchAll(/<([A-Z][\w.]*|[a-z][\w]*)/g)].map((t) => t[1]);
      sites.push({
        file: rel(file),
        line: before.split('\n').length,
        tag: tags[tags.length - 1] ?? 'unknown',
        cls: m[1],
      });
    }
  }
  return sites;
}

const show = (s: Site) => `${s.file}:${s.line}  <${s.tag}>  ${s.cls.replace(/\s+/g, ' ').slice(0, 120)}`;

describe('focus treatment', () => {
  const sites = outlineSites();

  it('finds the focus:outline-none utilities this guard exists to police', () => {
    expect(sites.length).toBeGreaterThan(20);
  });

  it('covers every control kind the codebase suppresses outlines on', () => {
    const tags = new Set(sites.map((s) => s.tag));
    for (const t of ['input', 'select', 'textarea', 'button']) {
      expect(tags, `expected at least one <${t}> with focus:outline-none`).toContain(t);
    }
  });

  it('never suppresses the focus outline on a focusable element without replacing it', () => {
    const offenders = sites
      .filter((s) => !NON_FOCUSABLE.has(s.tag))
      .filter((s) => !/focus(-visible)?:(ring|border)-(?!none)/.test(s.cls))
      .map(show);
    expect(
      offenders,
      `focus:outline-none on a focusable element with no ring/border replacement:\n${offenders.join('\n')}`,
    ).toEqual([]);
  });

  it('uses ice for every focus ring and border', () => {
    const offenders: string[] = [];
    // ring-2 / ring-offset-* / ring-inset are geometry, not colour.
    const re = /\bfocus(-visible)?:(ring|border)-(?!ice\b|ice\/|none\b|inset\b|offset\b|\d)([\w/[\]#.-]+)/g;
    for (const file of files) {
      const source = readFileSync(file, 'utf8');
      for (const m of source.matchAll(re)) {
        const line = source.slice(0, m.index).split('\n').length;
        offenders.push(`${rel(file)}:${line}  ${m[0]}`);
      }
    }
    expect(
      offenders,
      `focus ring/border in a non-ice colour (focus is always the secondary accent):\n${offenders.join('\n')}`,
    ).toEqual([]);
  });
});
