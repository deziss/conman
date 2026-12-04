/**
 * Guard for gradient utility usage.
 *
 * The token codemod rewrote hand-written hex gradients into token utilities and
 * left two artefacts behind, both of which are invisible in a screenshot and so
 * survive review:
 *
 *   - a no-op gradient (`from-info to-info`), which is a flat fill pretending to
 *     be a gradient, and
 *   - a hover rule whose stops equal the base stops (`hover:from-info` on a
 *     `from-info` base), i.e. hover feedback that does nothing.
 *
 * These are pure syntax checks over the class strings in source, so they run in
 * milliseconds and cannot drift from what ships. The semantic half of the rule
 * (copper for primary actions, ice for affordances — see lib/ui.ts) is a
 * judgement call and stays with the human reviewer.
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
    if (statSync(full).isDirectory()) {
      out.push(...listSources(full));
    } else if (/\.tsx?$/.test(entry) && !/\.test\.tsx?$/.test(entry)) {
      out.push(full);
    }
  }
  return out;
}

const files = listSources(srcDir);

type Site = { file: string; line: number; cls: string };

/**
 * Every string literal that mentions a Tailwind gradient direction, with its
 * line. Ternaries build className from several literals
 * (`cond ? 'bg-gradient-to-r from-ice …' : 'bg-border'`); each branch is its own
 * literal, so scanning literals covers both.
 */
function gradientClassStrings(file: string, source: string): Site[] {
  const hits: Site[] = [];
  const re = /["'`]([^"'`\n]*bg-gradient-to-[trblxy]+[^"'`\n]*)["'`]/g;
  for (const m of source.matchAll(re)) {
    const line = source.slice(0, m.index).split('\n').length;
    hits.push({ file: file.slice(srcDir.length + 1).replace(/\\/g, '/'), line, cls: m[1] });
  }
  return hits;
}

function sitesFor(files: string[]): Site[] {
  return files.flatMap((f) => gradientClassStrings(f, readFileSync(f, 'utf8')));
}

const describeSite = (s: Site) => `${s.file}:${s.line}  ${s.cls.replace(/\s+/g, ' ')}`;

type Stop = { variant: string; prop: 'from' | 'via' | 'to'; color: string };

function parseStops(cls: string): Stop[] {
  const stops: Stop[] = [];
  // Group variants like `group-hover/pair:from-ice` are captured whole so the
  // variant comparison below treats them as distinct from a bare `hover:`.
  const re = /(?:^|\s)((?:[a-z-]+(?::[a-z0-9/]+)?:)*)?(from|via|to)-(\[[^\]]+\]|[a-z]+(?:-\d+)?)(?=\s|$)/g;
  for (const m of cls.matchAll(re)) {
    const variant = (m[1] ?? '').replace(/:$/, '');
    stops.push({ variant, prop: m[2] as Stop['prop'], color: m[3] });
  }
  return stops;
}

const baseOf = (s: Stop) => s.variant === '';
const hoverOf = (s: Stop) => s.variant === 'hover' || s.variant.endsWith(':hover');

describe('gradient utilities: no dead stops', () => {
  const sites = sitesFor(files);

  it('scanned a non-trivial number of gradient class strings', () => {
    expect(sites.length).toBeGreaterThan(5);
  });

  it('never paints a gradient whose stops are all the same colour', () => {
    const offenders: string[] = [];
    for (const site of sites) {
      const base = parseStops(site.cls).filter(baseOf);
      const from = base.find((s) => s.prop === 'from');
      const to = base.find((s) => s.prop === 'to');
      if (from && to && from.color === to.color) {
        const via = base.find((s) => s.prop === 'via');
        if (!via || via.color === from.color) offenders.push(describeSite(site));
      }
    }
    expect(
      offenders,
      `flat gradients (a "gradient" that is one solid colour — use bg-<color>):\n${offenders.join('\n')}`,
    ).toEqual([]);
  });

  it('never restates a gradient stop on hover', () => {
    const offenders: string[] = [];
    for (const site of sites) {
      const stops = parseStops(site.cls);
      for (const hover of stops.filter(hoverOf)) {
        const same = stops.find((b) => baseOf(b) && b.prop === hover.prop && b.color === hover.color);
        if (same) {
          offenders.push(`${describeSite(site)}  [hover:${hover.prop}-${hover.color}]`);
          break;
        }
      }
    }
    expect(
      offenders,
      `hover gradient stops identical to their base (dead hover feedback):\n${offenders.join('\n')}`,
    ).toEqual([]);
  });
});
