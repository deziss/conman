import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { describe, expect, it } from 'vitest';

// The version is written down in three places that nothing links together:
// VERSION (which the backend stamps into buildinfo, so /api/v1/version reports
// it), the npm manifests, and frontend/src/constants/app.ts (which the sidebar
// and the About panel print). A release bump that forgets the third one ships a
// dashboard that says "v1.5.0" next to an API that says "1.6.0", and the About
// page is precisely where a support request quotes from.
//
// These read the files on disk rather than importing them, so they check the
// committed source rather than whatever a bundler may substitute.

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = join(here, '..', '..');
const read = (...parts: string[]) => readFileSync(join(repoRoot, ...parts), 'utf8');

const version = read('VERSION').trim();

describe('release version is stated in one place', () => {
    it('VERSION holds a bare semantic version', () => {
        // The release workflow derives image tags from the git tag and the
        // packaging script takes a bare version, so a leading "v" in VERSION
        // would produce "vv1.6.0" filenames.
        expect(version).toMatch(/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/);
    });

    it('package manifests carry the same version', () => {
        const pkg = JSON.parse(read('frontend', 'package.json'));
        expect(pkg.version).toBe(version);

        // Only the top-level `version` and the `packages[""]` entry describe
        // this project; every other "version" key in the lockfile is a
        // dependency, and bumping one of those is how a lockfile gets corrupted.
        const lock = JSON.parse(read('frontend', 'package-lock.json'));
        expect(lock.version).toBe(version);
        expect(lock.packages[''].version).toBe(version);
    });

    it('frontend constants agree with VERSION', () => {
        const src = read('frontend', 'src', 'constants', 'app.ts');
        const field = (name: string) =>
            src.match(new RegExp(`${name}: '([^']*)'`))?.[1];

        expect(field('VERSION')).toBe(version);
        expect(field('BUILD')).toBe(`v${version}`);
        expect(field('FULL_VERSION')).toBe(`CONMAN v${version}`);
    });
});
