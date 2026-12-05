import { describe, expect, it } from 'vitest';
import { readFileSync, readdirSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { blockTargetIce, inlineTarget, inlineTargetIce } from './ui';

const SRC = resolve(__dirname, '..');

function tsxFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) return tsxFiles(p);
    return p.endsWith('.tsx') || p.endsWith('.ts') ? [p] : [];
  });
}

describe('hover system', () => {
  it('gives every hoverable inline target padding and the small radius', () => {
    for (const recipe of [inlineTarget, inlineTargetIce, blockTargetIce]) {
      expect(recipe).toMatch(/\brounded-md\b/);
      expect(recipe).toMatch(/\bpx-1\.5\b/);
      expect(recipe).toMatch(/(?:^|\s)-mx-1\.5\b/); // padding without shifting the text
      expect(recipe).toMatch(/\bpy-0\.5\b/);
    }
  });

  it('tints inline hovers at one alpha, never the ad-hoc ones', () => {
    // A handful of files had /12, /10 and /25 for the same interaction, which is
    // the main reason hovers looked unmanaged side by side.
    const offenders: string[] = [];
    for (const file of tsxFiles(SRC)) {
      const src = readFileSync(file, 'utf8');
      // The stray alpha was twelve percent; /25 is kept only on filled buttons (a
      // base tint that deepens), which do not have the bare-inline problem here.
      const body = src.replace(/^\/\*\*?[\s\S]*?\*\//gm, ''); // ignore docs prose
      if (/(?:^|[\s'"`])hover:bg-(?:ice|copper)\/12(?:\b)/.test(body)) offenders.push(file);
    }
    expect(offenders).toEqual([]);
  });
});
