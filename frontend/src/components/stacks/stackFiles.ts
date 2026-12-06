/**
 * Shared logic for editing a stack's non-compose files (nginx.conf, cert
 * bundles, SQL seeds).
 *
 * The rules here mirror the agent's validation in
 * `agent/internal/stack/safepath.go`. They are NOT a security boundary - the
 * agent re-checks every path and can only ever write inside the stack
 * directory. They exist so a typo is reported while typing instead of after a
 * round trip that fails and rolls the deploy back.
 */

/**
 * A file or directory in the editor's working set.
 *
 * Three facts are tracked separately, and collapsing them is the bug this
 * comment exists to prevent:
 *
 *   exists  - the agent has this path on disk right now
 *   loaded  - we have fetched its content
 *   content - the editor buffer
 *
 * A file can exist without being loaded (the inventory lists it, nobody opened
 * it). Saving must not write such a file: it would rewrite identical bytes,
 * bump the mtime, and make Compose recreate a container that nothing changed.
 */
export interface StackFileDraft {
    /** Slash-separated path relative to the stack directory. */
    path: string;
    /** True for a directory entry (created empty). */
    dir: boolean;
    content: string;
    /** Content as the agent has it; only meaningful when `loaded`. */
    original: string;
    exists: boolean;
    loaded: boolean;
    markedForRemoval: boolean;
    /** True for a file the agent reported as binary and cannot be edited as text. */
    binary?: boolean;
    /**
     * The path this draft had on the agent, when it exists. Editing `path`
     * against it is a rename, which the engine expresses as remove-old +
     * write-new; without the original the old copy would survive as a ghost.
     */
    originalPath?: string;
}

export interface StackFileInventoryEntry {
    path: string;
    dir?: boolean;
    size?: number;
    mode?: string;
    modified_at?: string;
}

/**
 * Top-level paths the stack engine owns. Each has its own field in the payload
 * or is agent bookkeeping, so editing one through the generic list would
 * silently fight with the write that owns it. Nested copies are legitimate data
 * (`nginx/conf.d/docker-compose.yml` is just a file), hence the exact match on
 * the whole path rather than the base name.
 */
const RESERVED_PATHS = new Set([
    'docker-compose.yml',
    'docker-compose.yaml',
    'compose.yml',
    'compose.yaml',
    '.env',
    '.conman.spec.json',
    '.conman.import.json',
]);

/** Directory segments that must never be part of a stack definition. */
const JUNK_SEGMENTS = new Set([
    '.git',
    'node_modules',
    '__pycache__',
    '.venv',
    'venv',
    '.idea',
    '.vscode',
    '.next',
    '.terraform',
    '.pytest_cache',
    '.mypy_cache',
    '.ruff_cache',
]);

/** Mirrors MaxArchiveFileBytes / MaxArchiveTotalBytes / MaxArchiveEntries. */
export const MAX_FILE_BYTES = 8 * 1024 * 1024;
export const MAX_TOTAL_BYTES = 64 * 1024 * 1024;
export const MAX_FILE_COUNT = 2000;

/** Byte length as the agent counts it, not UTF-16 units. */
export const byteLength = (s: string): number =>
    typeof TextEncoder !== 'undefined' ? new TextEncoder().encode(s).length : s.length;

/** Normalises to the slash form the agent stores, or '' when unusable. */
export const normalizeStackPath = (raw: string): string =>
    raw
        .trim()
        .replace(/\\/g, '/')
        .split('/')
        .filter(s => s.length > 0 && s !== '.')
        .join('/');

/**
 * Validates a path the way the agent does. Returns an error string, or null
 * when the path is acceptable.
 */
export function validateStackPath(raw: string, dir: boolean): string | null {
    const path = raw.trim();
    if (!path) return 'Path is required';
    if (path.includes('\0')) return 'Path contains a null character';

    // A backslash is a separator on Windows and a literal on Unix. Rejecting it
    // everywhere is the one reading that cannot be tricked by a path crafted
    // for the other platform, so normalising it away here would be wrong.
    if (path.includes('\\')) return 'Use / as the path separator';
    if (path.startsWith('/')) return 'Path must be relative to the stack directory';
    if (/^[a-zA-Z]:/.test(path)) return 'Drive-qualified paths are not allowed';

    const segments = path.split('/').filter(s => s.length > 0 && s !== '.');
    if (segments.length === 0) return 'Path has no usable segments';
    if (segments.some(s => s === '..')) return 'Parent traversal (..) is not allowed';
    if (segments.some(s => JUNK_SEGMENTS.has(s.toLowerCase()))) {
        return 'That directory is excluded from stack definitions';
    }

    const whole = segments.join('/');
    if (RESERVED_PATHS.has(whole)) return `${whole} has its own editor tab`;
    const base = segments[segments.length - 1];
    if (/\.(bak|tmp)$/i.test(base)) {
        return 'Backup and temporary files are managed by the agent';
    }
    if (!dir && !base.includes('.') && segments.length === 1) {
        // Not fatal for Compose, but a file with no extension and no directory
        // is nearly always a directory the user meant to create instead.
        return null;
    }
    return null;
}

/** True when an inventory entry is editable through the file list. */
export function isEditableEntry(entry: StackFileInventoryEntry): boolean {
    return validateStackPath(entry.path, !!entry.dir) === null;
}

export interface StackFilePayloadEntry {
    path: string;
    dir?: true;
    content?: string;
    mode?: string;
}

export interface StackFilesPayload {
    extra_files?: StackFilePayloadEntry[];
    remove_files?: string[];
}

/**
 * Builds the wire payload from the drafts.
 *
 * Files that exist and were never opened are deliberately absent, as are files
 * whose content is unchanged - see the StackFileDraft note about mtimes. A
 * rename is expressed the only way the engine needs it: remove the old path and
 * write the new one with the current content.
 */
export function buildStackFilesPayload(drafts: StackFileDraft[]): StackFilesPayload {
    const extra: StackFilePayloadEntry[] = [];
    const remove: string[] = [];

    for (const d of drafts) {
        const path = normalizeStackPath(d.path);
        if (d.markedForRemoval) {
            if (d.exists) remove.push(path);
            continue;
        }
        const renamed = d.exists && !!d.originalPath && d.originalPath !== path;
        if (renamed) remove.push(d.originalPath as string);

        if (d.dir) {
            if (!d.exists) extra.push({ path, dir: true });
            continue;
        }
        if (d.exists && !renamed && (!d.loaded || d.content === d.original)) continue;
        extra.push({ path, content: d.content });
    }

    const payload: StackFilesPayload = {};
    if (extra.length) payload.extra_files = extra;
    if (remove.length) payload.remove_files = remove;
    return payload;
}

/** True when the draft differs from what the agent has. */
export const isDraftDirty = (d: StackFileDraft): boolean => {
    if (d.markedForRemoval) return d.exists;
    if (d.dir) return !d.exists;
    if (!d.exists) return true;
    if (d.originalPath && d.originalPath !== normalizeStackPath(d.path)) return true;
    return d.loaded && d.content !== d.original;
};

/** Client-side limit check; returns an error string or null. */
export function validateStackDrafts(drafts: StackFileDraft[]): string | null {
    const live = drafts.filter(d => !d.markedForRemoval);
    if (live.length > MAX_FILE_COUNT) {
        return `At most ${MAX_FILE_COUNT} files per stack`;
    }
    let total = 0;
    const seen = new Set<string>();
    for (const d of live) {
        const err = validateStackPath(d.path, d.dir);
        if (err) return `${d.path || '(empty path)'}: ${err}`;
        const key = normalizeStackPath(d.path).toLowerCase();
        if (seen.has(key)) return `${d.path}: listed twice`;
        seen.add(key);
        if (!d.dir) {
            const size = byteLength(d.content);
            if (size > MAX_FILE_BYTES) {
                return `${d.path}: larger than ${MAX_FILE_BYTES / (1024 * 1024)} MiB`;
            }
            total += size;
        }
    }
    if (total > MAX_TOTAL_BYTES) {
        return `Configuration files total more than ${MAX_TOTAL_BYTES / (1024 * 1024)} MiB`;
    }
    return null;
}

/** Builds drafts from the agent's inventory (contents are fetched lazily). */
export function draftsFromInventory(entries: StackFileInventoryEntry[]): StackFileDraft[] {
    return entries
        .filter(isEditableEntry)
        .map(e => ({
            path: normalizeStackPath(e.path),
            dir: !!e.dir,
            content: '',
            original: '',
            exists: true,
            loaded: false,
            markedForRemoval: false,
            originalPath: normalizeStackPath(e.path),
        }));
}

/** New, unsaved draft for the "add file" affordance. */
export const newFileDraft = (path = ''): StackFileDraft => ({
    path,
    dir: false,
    content: '',
    original: '',
    exists: false,
    loaded: true,
    markedForRemoval: false,
});

export const newDirDraft = (path = ''): StackFileDraft => ({
    path,
    dir: true,
    content: '',
    original: '',
    exists: false,
    loaded: true,
    markedForRemoval: false,
});
