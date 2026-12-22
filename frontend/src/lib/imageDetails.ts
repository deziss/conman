/**
 * Shapes and helpers for the image detail route.
 *
 * The route links from the Images list, so it must resolve for any id that list
 * produced. The per-image inspect endpoint is not implemented by the agent, so
 * the page recovers the image from the collection endpoint instead of showing an
 * error wall for a click the product itself offered.
 */

/**
 * A row from `GET /agents/{agentId}/images` (or the legacy `/docker/images`).
 * Real shape verified against the running API: id, created, size, virtual_size,
 * repo_tags, repo_digests, containers, status, update_available.
 */
export interface ImageListRow {
    id?: string;
    created?: string | number;
    size?: number;
    virtual_size?: number;
    repo_tags?: string[];
    repo_digests?: string[];
    containers?: string[];
    architecture?: string;
    os?: string;
    [key: string]: unknown;
}

/**
 * Maps a list row onto the inspect-style shape the page renders. Fields the list
 * genuinely does not carry are left undefined so the UI can say "unavailable"
 * rather than invent a value.
 */
export function normaliseImageRow(row: ImageListRow) {
    return {
        Id: row.id ?? '',
        RepoTags: Array.isArray(row.repo_tags) ? row.repo_tags : [],
        RepoDigests: Array.isArray(row.repo_digests) ? row.repo_digests : [],
        Size: typeof row.size === 'number' ? row.size : 0,
        VirtualSize: typeof row.virtual_size === 'number' ? row.virtual_size : undefined,
        Created: row.created ?? undefined,
        Architecture: row.architecture || undefined,
        Os: row.os || undefined,
        // Marks a normalised list row, which has fewer fields than a real
        // inspect document.
        __fromList: true,
    };
}

/** True when a list row is the image the route asks for, in any id spelling. */
export function imageRowMatchesId(row: ImageListRow, id: string): boolean {
    const want = id.startsWith('sha256:') ? id.slice(7) : id;
    const candidates = [
        row.id,
        ...(Array.isArray(row.repo_digests) ? row.repo_digests : []),
        ...(Array.isArray(row.repo_tags) ? row.repo_tags : []),
    ];
    return candidates.some(
        (c) => typeof c === 'string' && (c === id || c === want || c.replace(/^sha256:/, '') === want)
    );
}