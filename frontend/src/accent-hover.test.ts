/**
 * Guard for accent hovers.
 *
 * `tokens.css` defines `--*-strong` as the *fill* behind a solid accent button
 * and pairs it with `--*-on` (the label knocked out of that fill). The values
 * invert between themes: dark mode's `-strong` is a light copper/ice, light
 * mode's is a dark one. So a `-strong` background painted on a control whose
 * label is `text-ink` / `text-ink-muted` is unreadable in at least one theme,
 * which is exactly how "View all" and the sortable table headers ended up as
 * solid copper and cyan slabs on hover.
 *
 * The legal shape is a solid accent fill plus its matching `-on` label, and
 * both tokens can sit on neighbouring lines of one `clsx(...)` call, so the
 * check looks at a window rather than a single line. Two more rules:
 *
 *   - a hover that also restates the accent in the dark: variant is the same
 *     defect; and
 *   - a control that carries both a tint hover (`bg-ice/10`) and a solid hover
 *     for the same accent has a leftover from a rename; the solid one wins in
 *     the cascade and the tint never appears.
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
    else if (/\.tsx?$/.test(entry) && !/\.test\.tsx?$/.test(entry)) out.push(full);
  }
  return out;
}

const WINDOW = 6;

describe('accent hover treatment', () => {
  const unlabelled: string[] = [];
  const doublePainted: string[] = [];

  for (const file of listSources(srcDir)) {
    const lines = readFileSync(file, 'utf8').split('\n');
    const rel = file.slice(srcDir.length + 1);

    lines.forEach((line, j) => {
      const tints = new Set<string>();
      const solids = new Set<string>();
      for (const m of line.matchAll(/hover:bg-(ice|copper)\/\d+/g)) tints.add(m[1]);
      for (const m of line.matchAll(/hover:bg-(ice|copper)-strong/g)) solids.add(m[1]);
      for (const accent of tints) {
        if (solids.has(accent)) {
          doublePainted.push(`${rel}:${j + 1}  ${line.trim().slice(0, 120)}`);
          break;
        }
      }
    });

    lines.forEach((line, i) => {
      for (const match of line.matchAll(/hover:bg-(ice|copper)-strong/g)) {
        const accent = match[1];
        const window = lines
          .slice(Math.max(0, i - WINDOW), i + WINDOW + 1)
          .join('\n');
        const labelled = new RegExp(
          `text-(?:${accent}-on|on-accent)(?![\\w-])`,
        ).test(window);
        const restOnFill = new RegExp(`(?<![\\w/-])bg-${accent}(?![\\w/-])`).test(
          window,
        );
        if (!labelled || !restOnFill) {
          unlabelled.push(`${rel}:${i + 1}  ${line.trim().slice(0, 120)}`);
        }
      }
    });
  }

  it('never paints a solid accent hover under a label it can invert against', () => {
    expect(unlabelled).toEqual([]);
  });

  it('never leaves a solid accent hover beside a tint hover for the same accent', () => {
    expect(doublePainted).toEqual([]);
  });
});
