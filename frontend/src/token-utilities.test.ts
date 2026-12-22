import { describe, expect, it } from 'vitest';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

/**
 * Tailwind v4 emits a colour utility only when a matching --color-* exists in the
 * @theme inline block of tokens.css. An invented name therefore compiles,
 * type-checks and builds green while styling nothing - the element silently
 * inherits. This guard exists because that mistake was made twice while writing
 * the landing and sign-in screens: bg-field, text-text and text-status-healthy
 * all looked plausible and all rendered unstyled text.
 *
 * The check is deliberately narrow: only colour utilities written as a single
 * token-shaped word. Numeric scales (shadow-sm, ring-2), CSS keywords
 * (border-transparent) and white/black are Tailwinds own, so they are
 * allow-listed rather than reported as failures.
 */
const findSrcRoot = (): string => {
  let dir = resolve(process.cwd());
  for (let i = 0; i < 8; i += 1) {
    if (existsSync(join(dir, 'src', 'tokens.css'))) return join(dir, 'src');
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  throw new Error('src/tokens.css not found while walking up from ' + process.cwd());
};

const srcDir = findSrcRoot();

const listSources = (dir: string): string[] => {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      if (entry === 'design') continue; // dev-only lab, intentionally freeform
      out.push(...listSources(full));
    } else if (/\.tsx$/.test(entry) && !/\.test\./.test(entry)) {
      out.push(full);
    }
  }
  return out;
};

const files = listSources(srcDir);

const tokensCss = readFileSync(join(srcDir, 'tokens.css'), 'utf8');
const themeBlock = tokensCss.slice(tokensCss.indexOf('@theme inline'));
const defined = new Set<string>();
for (const m of themeBlock.matchAll(/--color-([a-z0-9-]+)\s*:/g)) defined.add(m[1]);

/** Prefixes whose bare suffix has to name a colour token. */
const COLOUR_PREFIXES = new Set([
  'bg', 'text', 'border', 'ring', 'outline', 'fill', 'stroke',
  'shadow', 'from', 'via', 'to', 'decoration', 'accent', 'caret',
]);

/** Tailwinds own non-token suffixes for those prefixes, plus white/black. */
const BUILTIN_SUFFIXES = new Set([
  'white', 'black', 'transparent', 'current', 'inherit',
  'none', 'solid', 'dashed', 'dotted', 'double', 'hidden', 'collapse',
  'separate', 'inset', 'clip', 'padding', 'border', 'content',
  'fixed', 'local', 'scroll', 'repeat', 'no-repeat', 'repeat-x', 'repeat-y',
  'center', 'top', 'bottom', 'left', 'right', 'cover', 'contain',
  '2xs', 'xs', 'sm', 'md', 'lg', 'xl', '2xl', '3xl', 'inner',
  'justify', 'start', 'end',
  'base', '4xl', '5xl', '6xl', '7xl', '8xl', '9xl',
  'ellipsis', 'wrap', 'nowrap', 'balance', 'pretty', 'uppercase',
  'lowercase', 'capitalize', 'normal-case',
]);

/** Extracts the value of every className literal in a source file. */
const classStrings = (source: string): string[] => {
  const out: string[] = [];
  const re = /className\s*=\s*(?:"([^"]*)"|'([^']*)'|\{`([^`]*)`\}|\{"([^"]*)"\})/g;
  for (const m of source.matchAll(re)) out.push(m[1] ?? m[2] ?? m[3] ?? m[4] ?? '');
  return out;
};

/** Class tokens in one className value that must resolve but do not. */
const SIDES = new Set(['t', 'r', 'b', 'l', 'x', 'y', 's', 'e']);
const unknownColour = (value: string): string[] => {
  const hits: string[] = [];
  for (const raw of value.split(/[\s`{}$'"]+/)) {
    const token = raw.replace(/[,'")\]]+$/, '');
    if (!token || !token.includes('-')) continue;
    // Drop variants and state prefixes: hover:, dark:, focus-visible:, sm:,
    // group-hover/, aria-expanded:, max-sm: ...
    const base = token.slice(token.lastIndexOf(':') + 1);
    if (!base || !base.includes('-')) continue;
    const parts = base.split('-');
    const prefix = parts[0];
    if (!COLOUR_PREFIXES.has(prefix)) continue;
    // bg-gradient-to-r and bg-linear-to-br are direction utilities, not fills.
    if (/^bg-(gradient|linear|radial|conic)-/.test(base)) continue;
    const rest = parts.slice(1);
    // ring-offset-<token> resolves against the same palette, so strip the word.
    if (prefix === 'ring' && rest[0] === 'offset') rest.shift();
    // border-t / ring-x style side utilities carry no colour at all.
    while (rest.length && SIDES.has(rest[0])) rest.shift();
    if (rest.length === 0) continue;
    const suffix = rest.join('-').replace(/\/.*$/, '');
    if (!suffix || suffix.includes('[')) continue;
    if (/^\d/.test(suffix)) continue; // ring-2, border-0, shadow-2xl
    if (BUILTIN_SUFFIXES.has(suffix)) continue;
    if (defined.has(suffix)) continue;
    hits.push(base);
  }
  return hits;
};
describe('colour utilities resolve to real tokens', () => {
  it('finds the sources and tokens it exists to police', () => {
    expect(files.length).toBeGreaterThan(30);
    expect(defined.size).toBeGreaterThan(25);
  });

  it('rejects colour utilities with no matching --color-* token', () => {
    const offenders: string[] = [];
    for (const file of files) {
      const source = readFileSync(file, 'utf8');
      for (const value of classStrings(source)) {
        for (const hit of unknownColour(value)) {
          offenders.push(file.slice(srcDir.length).replace(/^[\\/]/, 'src/') + ' :: ' + hit);
        }
      }
    }
    expect(
      [...new Set(offenders)].sort().join('\n'),
      'invented colour utilities build green but render nothing'
    ).toBe('');
  });

  it('flags the exact utilities this guard was written for', () => {
    for (const bad of ['bg-field', 'text-text', 'text-status-healthy', 'text-status-unhealthy', 'border-status-unhealthy']) {
      expect(unknownColour('w-full ' + bad), bad + ' must be flagged').toContain(bad);
    }
  });

  it('does not flag real tokens or Tailwind builtins', () => {
    const ok = [
      'bg-canvas', 'bg-elevated', 'bg-surface', 'bg-scrim/60', 'text-ink',
      'text-ink-muted', 'text-critical', 'text-healthy', 'text-on-accent',
      'text-copper', 'border-border', 'border-border-strong', 'border-white/10',
      'bg-critical/10', 'ring-2', 'ring-ice', 'shadow-sm', 'shadow-2xl',
      'text-sm', 'text-[13px]', 'text-center', 'border-transparent',
      'border-t', 'divide-y', 'placeholder:text-ink-muted',
    ].join(' ');
    expect(unknownColour(ok)).toEqual([]);
  });
});