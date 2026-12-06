import React, { useState } from 'react';
import {
    DocumentPlusIcon,
    FolderPlusIcon,
    TrashIcon,
    PencilSquareIcon,
    ExclamationTriangleIcon,
    ArrowPathIcon,
    FolderIcon,
} from '@heroicons/react/24/solid';
import clsx from 'clsx';
import {
    byteLength,
    isDraftDirty,
    newDirDraft,
    newFileDraft,
    normalizeStackPath,
    validateStackPath,
    type StackFileDraft,
} from './stackFiles';

interface StackFilesEditorProps {
    drafts: StackFileDraft[];
    onChange: (next: StackFileDraft[]) => void;
    /**
     * Fetches the content of a file that exists on the agent. Only needed when
     * editing a deployed stack; the deploy dialog has nothing to fetch from.
     */
    onLoad?: (path: string) => Promise<{ content: string; binary?: boolean }>;
    /**
     * When false the agent predates this feature: the list is read-only and says
     * why, rather than collecting input that would be silently dropped.
     */
    supported?: boolean;
    /** Read-only when a stack's files cannot be read (e.g. not mounted). */
    readOnly?: boolean;
}

const formatBytes = (n: number): string => {
    if (n < 1024) return `${n} B`;
    if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / (1024 * 1024)).toFixed(1)} MB`;
};

/**
 * Editable list of a stack's configuration files and directories.
 *
 * Deliberately presentational: it owns no request logic, so the deploy dialog
 * (nothing on disk yet) and the live config editor (files already deployed) can
 * share it with their own fetch/save behaviour.
 */
export const StackFilesEditor: React.FC<StackFilesEditorProps> = ({
    drafts,
    onChange,
    onLoad,
    supported = true,
    readOnly = false,
}) => {
    const [openIndex, setOpenIndex] = useState<number | null>(null);
    const [loadingPath, setLoadingPath] = useState<string | null>(null);
    const [loadError, setLoadError] = useState<string | null>(null);

    const disabled = !supported || readOnly;

    const update = (index: number, patch: Partial<StackFileDraft>) => {
        onChange(drafts.map((d, i) => (i === index ? { ...d, ...patch } : d)));
    };

    const addFile = () => {
        onChange([...drafts, newFileDraft('')]);
        setOpenIndex(drafts.length);
    };

    const addDir = () => onChange([...drafts, newDirDraft('')]);

    const remove = (index: number) => {
        const target = drafts[index];
        // Something already deployed stays in the list, struck through, until
        // save: dropping it here would lose the path the engine must delete.
        if (target.exists) {
            update(index, { markedForRemoval: true });
            return;
        }
        onChange(drafts.filter((_, i) => i !== index));
        setOpenIndex(null);
    };

    const openFile = async (index: number) => {
        const draft = drafts[index];
        if (draft.loaded || !onLoad) {
            setOpenIndex(openIndex === index ? null : index);
            return;
        }
        setOpenIndex(index);
        setLoadingPath(draft.path);
        setLoadError(null);
        try {
            const { content, binary } = await onLoad(draft.path);
            update(index, { content, original: content, loaded: true, binary });
        } catch (err: any) {
            setLoadError(
                err?.response?.data?.error || err?.message || `Could not read ${draft.path}`
            );
        } finally {
            setLoadingPath(null);
        }
    };

    return (
        <div className="space-y-3">
            {!supported && (
                <div className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning">
                    <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" />
                    <span>
                        This agent does not report custom stack files, so they cannot be edited
                        here. Update the agent to manage files beyond{' '}
                        <code className="font-mono">docker-compose.yml</code> and{' '}
                        <code className="font-mono">.env</code>.
                    </span>
                </div>
            )}

            {drafts.length === 0 ? (
                <p className="rounded-lg border border-dashed border-border px-3 py-4 text-xs text-ink-muted">
                    No extra files. Compose stacks usually need one for{' '}
                    <code className="font-mono">nginx.conf</code>, certificate bundles or database
                    seed scripts referenced by a bind mount.
                </p>
            ) : (
                <ul className="divide-y divide-border overflow-hidden rounded-lg border border-border">
                    {drafts.map((draft, index) => {
                        const pathError = validateStackPath(draft.path, draft.dir);
                        const dirty = isDraftDirty(draft);
                        const isOpen = openIndex === index;
                        // A brand new entry is named inline so the user is not
                        // clicking twice to create it; a deployed file is renamed
                        // only from the expanded view, where its content is visible.
                        const showInlinePath = !draft.exists && !draft.markedForRemoval;
                        const renamed =
                            draft.exists &&
                            !!draft.originalPath &&
                            normalizeStackPath(draft.path) !== draft.originalPath;
                        return (
                            <li
                                key={`${draft.originalPath || draft.path || 'new'}-${index}`}
                                className={clsx('text-xs', draft.markedForRemoval && 'opacity-60')}
                            >
                                <div className="flex items-center gap-2 px-3 py-2 transition-colors hover:bg-elevated/40">
                                    {draft.dir ? (
                                        <FolderIcon className="h-3.5 w-3.5 shrink-0 text-ice" />
                                    ) : (
                                        <PencilSquareIcon className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
                                    )}

                                    {showInlinePath ? (
                                        <input
                                            type="text"
                                            value={draft.path}
                                            onChange={e => update(index, { path: e.target.value })}
                                            disabled={disabled}
                                            placeholder={draft.dir ? 'certs' : 'nginx/nginx.conf'}
                                            aria-label={draft.dir ? 'Directory path' : 'File path'}
                                            className="min-w-0 flex-1 rounded-md border border-border bg-elevated/60 px-2 py-1 font-mono text-[11px] text-ink outline-none focus:ring-2 focus:ring-ice disabled:opacity-60"
                                        />
                                    ) : (
                                        <button
                                            type="button"
                                            onClick={() => !draft.dir && openFile(index)}
                                            disabled={draft.dir || !!draft.markedForRemoval}
                                            className="flex min-w-0 flex-1 items-center gap-2 text-left disabled:cursor-default"
                                        >
                                            <span
                                                className={clsx(
                                                    'truncate font-mono text-ink',
                                                    draft.markedForRemoval && 'line-through'
                                                )}
                                            >
                                                {draft.path}
                                            </span>
                                            {renamed && (
                                                <span className="shrink-0 rounded border border-warning/30 bg-warning/10 px-1.5 py-0.5 text-[10px] font-semibold text-warning">
                                                    renamed
                                                </span>
                                            )}
                                        </button>
                                    )}

                                    {dirty && !draft.markedForRemoval && (
                                        <span
                                            title="Unsaved changes"
                                            className="h-1.5 w-1.5 shrink-0 rounded-full bg-warning"
                                        />
                                    )}
                                    {!draft.exists && !draft.markedForRemoval && (
                                        <span className="shrink-0 rounded border border-ice/30 bg-ice/10 px-1.5 py-0.5 text-[10px] font-semibold text-ice">
                                            new
                                        </span>
                                    )}
                                    {draft.markedForRemoval && (
                                        <span className="shrink-0 rounded border border-critical/30 bg-critical/10 px-1.5 py-0.5 text-[10px] font-semibold text-critical">
                                            removed on save
                                        </span>
                                    )}
                                    {!draft.dir && draft.loaded && !draft.markedForRemoval && (
                                        <span className="ml-auto shrink-0 tabular-nums text-ink-muted">
                                            {formatBytes(byteLength(draft.content))}
                                        </span>
                                    )}

                                    {draft.markedForRemoval ? (
                                        <button
                                            type="button"
                                            onClick={() => update(index, { markedForRemoval: false })}
                                            className="shrink-0 rounded px-2 py-1 text-[11px] font-medium text-ice transition-colors hover:bg-ice/10"
                                        >
                                            Undo
                                        </button>
                                    ) : (
                                        <button
                                            type="button"
                                            onClick={() => remove(index)}
                                            disabled={disabled}
                                            title={draft.exists ? 'Remove on save' : 'Discard'}
                                            className="shrink-0 rounded p-1.5 text-ink-muted transition-colors hover:bg-critical/10 hover:text-critical disabled:opacity-40"
                                        >
                                            <TrashIcon className="h-3.5 w-3.5" />
                                        </button>
                                    )}
                                </div>

                                {pathError && !draft.markedForRemoval && (
                                    <p className="px-3 pb-2 text-[11px] text-critical">{pathError}</p>
                                )}
                                {renamed && !draft.markedForRemoval && (
                                    <p className="px-3 pb-2 text-[11px] text-ink-muted">
                                        Saving replaces <code className="font-mono">{draft.originalPath}</code>{' '}
                                        with <code className="font-mono">{draft.path}</code>. Update any bind
                                        mount that still points at the old path.
                                    </p>
                                )}

                                {isOpen && !draft.dir && !draft.markedForRemoval && (
                                    <div className="space-y-1.5 px-3 pb-3">
                                        {draft.exists && (
                                            <input
                                                type="text"
                                                value={draft.path}
                                                onChange={e => update(index, { path: e.target.value })}
                                                disabled={disabled || !draft.loaded}
                                                aria-label="File path"
                                                title={
                                                    draft.loaded
                                                        ? 'Edit to rename'
                                                        : 'Open the file to rename it'
                                                }
                                                className="w-full rounded-md border border-border bg-elevated/60 px-2.5 py-1.5 font-mono text-[11px] text-ink outline-none focus:ring-2 focus:ring-ice disabled:opacity-60"
                                            />
                                        )}
                                        {draft.binary ? (
                                            <p className="rounded-lg border border-border bg-canvas px-3 py-2 text-[11px] text-ink-muted">
                                                This file is not valid UTF-8 text, so editing it here
                                                would corrupt it. Remove it and add a new file, or
                                                export and re-import the stack.
                                            </p>
                                        ) : loadingPath === draft.path ? (
                                            <p className="flex items-center gap-2 px-1 py-3 text-[11px] text-ink-muted">
                                                <ArrowPathIcon className="h-3.5 w-3.5 animate-spin" />
                                                Reading {draft.path}...
                                            </p>
                                        ) : (
                                            <textarea
                                                value={draft.content}
                                                onChange={e =>
                                                    update(index, {
                                                        content: e.target.value,
                                                        loaded: true,
                                                    })
                                                }
                                                disabled={disabled}
                                                spellCheck={false}
                                                rows={10}
                                                placeholder="file contents"
                                                className="w-full resize-y rounded-lg border border-border bg-canvas p-3 font-mono text-[11px] leading-relaxed text-ink outline-none focus:ring-2 focus:ring-ice disabled:opacity-60"
                                            />
                                        )}
                                        {loadError && (
                                            <p className="text-[11px] text-critical">{loadError}</p>
                                        )}
                                    </div>
                                )}
                            </li>
                        );
                    })}
                </ul>
            )}

            {!disabled && (
                <div className="flex flex-wrap items-center gap-2">
                    <button
                        type="button"
                        onClick={addFile}
                        className="inline-flex items-center gap-1.5 rounded-lg border border-border px-2.5 py-1.5 text-[11px] font-medium text-ink-muted transition-colors hover:bg-elevated hover:text-ink"
                    >
                        <DocumentPlusIcon className="h-3.5 w-3.5" />
                        Add file
                    </button>
                    <button
                        type="button"
                        onClick={addDir}
                        className="inline-flex items-center gap-1.5 rounded-lg border border-border px-2.5 py-1.5 text-[11px] font-medium text-ink-muted transition-colors hover:bg-elevated hover:text-ink"
                    >
                        <FolderPlusIcon className="h-3.5 w-3.5" />
                        Add directory
                    </button>
                    <p className="text-[11px] text-ink-muted">
                        Paths are relative to the stack directory, so a bind mount of{' '}
                        <code className="font-mono">./nginx/nginx.conf</code> resolves to{' '}
                        <code className="font-mono">nginx/nginx.conf</code> here.
                    </p>
                </div>
            )}
        </div>
    );
};
