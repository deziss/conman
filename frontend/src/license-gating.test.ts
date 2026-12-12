/**
 * Guard for the paid-only affordances added around volume_sizes,
 * file_download and live_tuning.
 *
 * FileBrowser and the Volumes page have behavioural tests (they render fine
 * under jsdom with mocked contexts). ContainerDetails pulls in xterm, raw
 * WebSockets and the router, so its gate — the Live Resource Tuning button —
 * is pinned here instead, in the same source-inspection style as
 * accent-hover.test.ts: the button must consult `hasFeature('live_tuning')`
 * and be disabled without it. The same test keeps the feature vocabulary in
 * the frontend aligned with the backend's AllFeatureCodes, which is the only
 * protection against a key drifting out of sync between the two sides.
 */
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

const src = (rel: string) => readFileSync(resolve(process.cwd(), 'src', rel), 'utf8');

describe('live_tuning gate on the Resource Limits card', () => {
  const page = src('pages/ContainerDetails.tsx');

  it('derives the tuning affordance from the live_tuning entitlement', () => {
    expect(page).toMatch(/hasFeature\(\s*'live_tuning'\s*\)/);
    // The button must be disabled (not merely styled) without the entitlement.
    // It is also disabled by the runtime capability, so both live in tuneBlocked.
    expect(page).toMatch(/const tuneBlocked = !liveTuningEntitled\b/);
    expect(page).toMatch(/disabled=\{tuneBlocked\}/);
  });

  it('still opens the tuning modal when entitled', () => {
    expect(page).toMatch(/onClick=\{\(\) => setIsTuningModalOpen\(true\)\}/);
  });
});

describe('feature vocabulary stays in sync with the backend', () => {
  const licenseTypes = src('types/license.ts');
  // The backend sources of truth, read from the sibling Go/JSON files.
  const goModels = readFileSync(
    resolve(process.cwd(), '..', 'backend', 'internal', 'models', 'license.go'),
    'utf8',
  );

  const between = (text: string, start: string, end: string) =>
    text.slice(text.indexOf(start), text.indexOf(end, text.indexOf(start)));

  const quoted = (block: string) => [...block.matchAll(/"([a-z_]+)"|'([a-z_]+)'/g)].map((m) => m[1] ?? m[2]);

  it('frontend ALL_FEATURES covers every backend feature code', () => {
    const backendCodes = quoted(between(goModels, 'var AllFeatureCodes = []string{', '\n}'));
    const frontend = quoted(between(licenseTypes, 'export const ALL_FEATURES = [', '\n]'));
    for (const code of backendCodes) {
      expect(frontend, `frontend ALL_FEATURES is missing ${code}`).toContain(code);
      expect(licenseTypes, `FEATURE_LABELS is missing a label for ${code}`).toContain(`${code}:`);
    }
  });

  it('community defaults exclude the three paid capability codes', () => {
    // DefaultFeatures default branch == Community.
    const community = between(goModels, 'default:\n\t\treturn []string{', '}');
    for (const paid of ['volume_sizes', 'file_download', 'live_tuning']) {
      expect(community, `community must not grant ${paid}`).not.toContain(paid);
    }
  });
});
