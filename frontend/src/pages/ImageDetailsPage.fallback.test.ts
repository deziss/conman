import { describe, it, expect } from 'vitest';
import { imageRowMatchesId, normaliseImageRow, type ImageListRow } from '../lib/imageDetails';

/**
 * The Images list links to /images/:id, so that route has to resolve for any id
 * the list itself produced. The agent does not implement a per-image inspect
 * endpoint, so the page recovers the image from the collection endpoint. These
 * tests pin the matching and mapping that make that recovery correct.
 *
 * Shapes below are copied from the live API (GET /api/v1/agents/{id}/images):
 * id / created / size / virtual_size / repo_tags / repo_digests / containers.
 */
const ROW: ImageListRow = {
  id: 'sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc',
  created: '2024-06-11T09:12:33Z',
  size: 8416147,
  virtual_size: 8416147,
  repo_tags: ['docker.io/library/alpine:3.20'],
  repo_digests: [
    'docker.io/library/alpine@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc',
  ],
  containers: [],
  status: 'available',
  update_available: false,
};

describe('imageRowMatchesId', () => {
  it('matches the full id exactly as the list returns it', () => {
    expect(imageRowMatchesId(ROW, ROW.id as string)).toBe(true);
  });

  it('matches the bare digest without the sha256: prefix', () => {
    expect(
      imageRowMatchesId(ROW, 'd9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc')
    ).toBe(true);
  });

  it('matches an image referenced by one of its repo digests', () => {
    // containerd reports the same object under its digest reference, and the
    // Images list can link with either spelling.
    expect(imageRowMatchesId(ROW, ROW.repo_digests![0])).toBe(true);
  });

  it('does not match a different image by prefix accident', () => {
    // A startsWith() match would wrongly claim this row for another digest that
    // merely shares the first characters.
    expect(imageRowMatchesId(ROW, 'sha256:d9e853e87e55526f6b2917ffff')).toBe(false);
  });

  it('tolerates a row with missing optional fields', () => {
    expect(imageRowMatchesId({}, 'sha256:abc')).toBe(false);
    expect(imageRowMatchesId({ id: undefined }, 'sha256:abc')).toBe(false);
  });
});

describe('normaliseImageRow', () => {
  it('maps the list row onto the inspect-shaped fields the page renders', () => {
    const out = normaliseImageRow(ROW);
    expect(out.Id).toBe(ROW.id);
    expect(out.RepoTags).toEqual(['docker.io/library/alpine:3.20']);
    expect(out.Size).toBe(8416147);
    expect(out.Created).toBe('2024-06-11T09:12:33Z');
  });

  it('marks the result so the UI can say when a field is genuinely unavailable', () => {
    expect(normaliseImageRow(ROW).__fromList).toBe(true);
  });

  it('leaves architecture and OS undefined rather than inventing them', () => {
    // The list endpoint does not carry these; fabricating "amd64"/"linux" would
    // show the operator something the node never reported.
    const out = normaliseImageRow({ id: 'sha256:abc' });
    expect(out.Architecture).toBeUndefined();
    expect(out.Os).toBeUndefined();
  });

  it('coerces a missing size to 0 so formatSize cannot render NaN', () => {
    expect(normaliseImageRow({ id: 'sha256:abc' }).Size).toBe(0);
  });

  it('defaults tag and digest lists to empty arrays', () => {
    const out = normaliseImageRow({ id: 'sha256:abc', repo_tags: undefined });
    expect(out.RepoTags).toEqual([]);
    expect(out.RepoDigests).toEqual([]);
  });
});