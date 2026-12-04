import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import {
    XMarkIcon,
    ArrowPathIcon,
    ArchiveBoxIcon,
    FolderIcon,
    CircleStackIcon,
    ExclamationTriangleIcon,
    CheckCircleIcon,
    ArrowRightIcon,
} from '@heroicons/react/24/solid';
import api from '../../services/api';
import toast from 'react-hot-toast';
import clsx from 'clsx';

/**
 * Two-step import: preview, then deploy.
 *
 * Every comparable product deploys the moment you submit, so a wrong compose
 * file is discovered by a failed deploy. Here the first call only extracts and
 * validates, and the second one writes. The preview is what the operator
 * confirms.
 */

export interface ImportFile {
    path: string;
    size: number;
}

export interface ImportPreview {
    source_kind: string;
    suggested_name: string;
    root_prefix?: string;
    compose_candidates: string[];
    base_file?: string;
    env_file?: string;
    env_example_file?: string;
    files: ImportFile[];
    total_bytes: number;
    services?: string[];
    warnings: string[];
    refused?: string[];
    ref?: string;
    commit?: string;
}

interface PreviewResponse {
    import_id: string;
    preview: ImportPreview;
    expires_in: number;
}

interface CommitResponse {
    status: string;
    stack: {
        name: string;
        directory: string;
        env_included: boolean;
        files?: string[];
        outside_source_root?: string[];
    };
    warning?: string;
}

interface ImportStackModalProps {
    isOpen: boolean;
    onClose: () => void;
    hostId: string;
    onImported?: () => void;
}

type SourceTab = 'archive' | 'directory' | 'git';

const formatBytes = (n: number) => {
    if (!n) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    let value = n;
    let i = 0;
    while (value >= 1024 && i < units.length - 1) {
        value /= 1024;
        i += 1;
    }
    return `${value.toFixed(value >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
};

const errorText = (err: any) => {
    const data = err?.response?.data;
    if (typeof data === 'string') return data.trim();
    if (data?.error) return String(data.error);
    return err?.message || 'The request failed';
};

const TABS: { id: SourceTab; label: string; icon: React.FC<{ className?: string }>; hint: string }[] = [
    { id: 'archive', label: 'Zip archive', icon: ArchiveBoxIcon, hint: 'Upload a .zip containing docker-compose.yml' },
    { id: 'directory', label: 'Folder on host', icon: FolderIcon, hint: 'A directory already present on the target host' },
    { id: 'git', label: 'Git repository', icon: CircleStackIcon, hint: 'Clone a repository or a subdirectory of one' },
];

export const ImportStackModal: React.FC<ImportStackModalProps> = ({ isOpen, onClose, hostId, onImported }) => {
    const [tab, setTab] = useState<SourceTab>('archive');
    const [previewing, setPreviewing] = useState(false);
    const [committing, setCommitting] = useState(false);
    const [errorMsg, setErrorMsg] = useState<string | null>(null);
    const [result, setResult] = useState<CommitResponse | null>(null);

    const [file, setFile] = useState<File | null>(null);
    const [directory, setDirectory] = useState('');
    const [url, setUrl] = useState('');
    const [ref, setRef] = useState('');
    const [subdir, setSubdir] = useState('');

    const [username, setUsername] = useState('');
    const [password, setPassword] = useState('');
    const [privateKey, setPrivateKey] = useState('');
    const [passphrase, setPassphrase] = useState('');

    const [importId, setImportId] = useState<string | null>(null);
    const [preview, setPreview] = useState<ImportPreview | null>(null);

    const [name, setName] = useState('');
    const [composeFile, setComposeFile] = useState('');
    const [includeEnv, setIncludeEnv] = useState(false);
    const [replace, setReplace] = useState(false);

    const dragCounter = useRef(0);
    const fileInput = useRef<HTMLInputElement>(null);

    const busy = previewing || committing;

    const resetPreview = useCallback(() => {
        setImportId(null);
        setPreview(null);
        setErrorMsg(null);
        setResult(null);
    }, []);

    // Switching source invalidates a preview built from a different one.
    useEffect(() => {
        resetPreview();
    }, [tab, resetPreview]);

    useEffect(() => {
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && isOpen && !busy) onClose();
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [isOpen, busy, onClose]);

    const applyPreview = (data: PreviewResponse) => {
        setImportId(data.import_id);
        setPreview(data.preview);
        setName(data.preview.suggested_name || '');
        setComposeFile(data.preview.base_file || '');
        setErrorMsg(null);
    };

    const runPreview = async () => {
        setPreviewing(true);
        resetPreview();
        try {
            if (tab === 'archive') {
                if (!file) {
                    setErrorMsg('Choose a .zip archive first.');
                    return;
                }
                const form = new FormData();
                form.append('file', file, file.name);
                const params = new URLSearchParams();
                if (name.trim()) params.set('name', name.trim());
                const { data } = await api.post(
                    `/agents/${hostId}/stacks/import/archive?${params.toString()}`,
                    form,
                    { headers: { 'Content-Type': 'multipart/form-data' } },
                );
                applyPreview(data);
            } else if (tab === 'directory') {
                if (!directory.trim()) {
                    setErrorMsg('Enter an absolute path on the target host.');
                    return;
                }
                const { data } = await api.post(`/agents/${hostId}/stacks/import/directory`, {
                    directory: directory.trim(),
                    name: name.trim() || undefined,
                });
                applyPreview(data);
            } else {
                if (!url.trim()) {
                    setErrorMsg('Enter a repository URL.');
                    return;
                }
                const body: Record<string, unknown> = {
                    url: url.trim(),
                    ref: ref.trim() || undefined,
                    subdir: subdir.trim() || undefined,
                    name: name.trim() || undefined,
                };
                if (username.trim()) body.username = username.trim();
                if (password) body.password = password;
                if (privateKey.trim()) {
                    body.private_key = privateKey;
                    if (passphrase) body.passphrase = passphrase;
                }
                const { data } = await api.post(`/agents/${hostId}/stacks/import/git`, body, { timeout: 180000 });
                applyPreview(data);
            }
        } catch (err: any) {
            setErrorMsg(errorText(err));
        } finally {
            setPreviewing(false);
        }
    };

    const runCommit = async () => {
        if (!importId) return;
        setCommitting(true);
        setErrorMsg(null);
        try {
            const { data } = await api.post(`/agents/${hostId}/stacks/import/commit`, {
                import_id: importId,
                name: name.trim() || undefined,
                compose_file: composeFile || undefined,
                include_env: includeEnv,
                replace,
            });
            setResult(data);
            toast.success(`Imported ${data.stack?.name ?? name}`);
            onImported?.();
        } catch (err: any) {
            const msg = errorText(err);
            setErrorMsg(msg);
            // A 409 means the name is taken; offering replace in place beats
            // making the operator start the whole preview again.
            if (err?.response?.status === 409) setReplace(true);
        } finally {
            setCommitting(false);
        }
    };

    const totalFiles = preview?.files?.length ?? 0;
    const canPreview = useMemo(() => {
        if (busy) return false;
        if (tab === 'archive') return !!file;
        if (tab === 'directory') return !!directory.trim();
        return !!url.trim();
    }, [tab, file, directory, url, busy]);

    if (!isOpen) return null;

    return createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center p-3 sm:p-6 bg-slate-950/80 backdrop-blur-md">
            <div className="bg-slate-900 border border-slate-700/80 rounded-2xl shadow-2xl w-full max-w-4xl max-h-[92vh] flex flex-col overflow-hidden text-slate-100">
                <div className="flex items-center justify-between px-6 py-4 border-b border-slate-800 bg-slate-950/40">
                    <div className="flex items-center space-x-3">
                        <div className="p-2 bg-indigo-500/10 border border-indigo-500/20 rounded-xl text-indigo-400">
                            <ArchiveBoxIcon className="w-6 h-6" />
                        </div>
                        <div>
                            <h2 className="text-lg font-bold tracking-tight text-white">Import a stack</h2>
                            <p className="text-xs text-slate-400 mt-0.5">
                                Preview what a source contains before anything is written or deployed
                            </p>
                        </div>
                    </div>
                    <button
                        type="button"
                        onClick={onClose}
                        disabled={busy}
                        className="p-1.5 text-slate-400 hover:text-white rounded-lg hover:bg-slate-800 transition-colors disabled:opacity-40"
                    >
                        <XMarkIcon className="w-5 h-5" />
                    </button>
                </div>

                {result ? (
                    <div className="flex-1 overflow-y-auto px-6 py-6 space-y-4">
                        <div className="flex items-start gap-3 p-4 rounded-xl bg-emerald-500/10 border border-emerald-500/20">
                            <CheckCircleIcon className="w-6 h-6 text-emerald-400 shrink-0 mt-0.5" />
                            <div className="min-w-0">
                                <div className="font-semibold text-emerald-300">{result.stack.name} is imported</div>
                                <div className="text-xs text-slate-400 mt-1 font-mono break-all">{result.stack.directory}</div>
                            </div>
                        </div>
                        {result.warning && (
                            <div className="flex items-start gap-3 p-4 rounded-xl bg-amber-500/10 border border-amber-500/20">
                                <ExclamationTriangleIcon className="w-5 h-5 text-amber-400 shrink-0 mt-0.5" />
                                <div className="text-xs text-amber-200">{result.warning}</div>
                            </div>
                        )}
                        <p className="text-xs text-slate-400">
                            {result.stack.env_included
                                ? 'The environment file was imported. Review it before deploying.'
                                : 'No environment was imported — set the variables the stack needs before deploying.'}
                        </p>
                        <div className="flex justify-end">
                            <button
                                type="button"
                                onClick={onClose}
                                className="px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-sm font-semibold transition-colors"
                            >
                                Done
                            </button>
                        </div>
                    </div>
                ) : (
                    <>
                        <div className="px-6 pt-4">
                            <div className="flex items-center gap-1 bg-slate-950/60 p-1 rounded-xl border border-slate-800">
                                {TABS.map(t => (
                                    <button
                                        key={t.id}
                                        type="button"
                                        disabled={busy}
                                        onClick={() => setTab(t.id)}
                                        className={clsx(
                                            'flex items-center gap-2 px-3 py-2 rounded-lg text-xs font-semibold transition-all flex-1 justify-center',
                                            tab === t.id
                                                ? 'bg-slate-800 text-white shadow-sm'
                                                : 'text-slate-400 hover:text-slate-200',
                                        )}
                                    >
                                        <t.icon className="w-4 h-4" />
                                        {t.label}
                                    </button>
                                ))}
                            </div>
                            <p className="text-[11px] text-slate-500 mt-2">{TABS.find(t => t.id === tab)?.hint}</p>
                        </div>

                        <div className="flex-1 overflow-y-auto px-6 py-4 space-y-4">
                            {tab === 'archive' && (
                                <div
                                    onDragEnter={e => {
                                        e.preventDefault();
                                        dragCounter.current += 1;
                                    }}
                                    onDragLeave={e => {
                                        e.preventDefault();
                                        dragCounter.current -= 1;
                                    }}
                                    onDragOver={e => e.preventDefault()}
                                    onDrop={e => {
                                        e.preventDefault();
                                        dragCounter.current = 0;
                                        const dropped = e.dataTransfer.files?.[0];
                                        if (dropped) setFile(dropped);
                                    }}
                                    onClick={() => fileInput.current?.click()}
                                    className="border-2 border-dashed border-slate-700 hover:border-indigo-500/60 rounded-xl p-8 text-center cursor-pointer transition-colors"
                                >
                                    <input
                                        ref={fileInput}
                                        type="file"
                                        accept=".zip,application/zip"
                                        className="hidden"
                                        onChange={e => setFile(e.target.files?.[0] ?? null)}
                                    />
                                    <ArchiveBoxIcon className="w-8 h-8 mx-auto text-slate-500" />
                                    <div className="mt-2 text-sm text-slate-300">
                                        {file ? file.name : 'Drop a .zip here or click to browse'}
                                    </div>
                                    <div className="text-[11px] text-slate-500 mt-1">
                                        {file ? formatBytes(file.size) : 'Must contain a compose file at any level'}
                                    </div>
                                </div>
                            )}

                            {tab === 'directory' && (
                                <label className="block">
                                    <span className="text-xs font-semibold text-slate-300">Directory on {hostId}</span>
                                    <input
                                        value={directory}
                                        onChange={e => setDirectory(e.target.value)}
                                        placeholder="/opt/stacks/my-app"
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                    />
                                    <span className="block text-[11px] text-slate-500 mt-1.5">
                                        Only paths inside the host&apos;s configured import roots are readable.
                                    </span>
                                </label>
                            )}

                            {tab === 'git' && (
                                <div className="space-y-3">
                                    <label className="block">
                                        <span className="text-xs font-semibold text-slate-300">Repository URL</span>
                                        <input
                                            value={url}
                                            onChange={e => setUrl(e.target.value)}
                                            placeholder="https://github.com/acme/stack.git"
                                            className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                        />
                                    </label>
                                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                                        <label className="block">
                                            <span className="text-xs font-semibold text-slate-300">Branch or tag</span>
                                            <input
                                                value={ref}
                                                onChange={e => setRef(e.target.value)}
                                                placeholder="main (default branch)"
                                                className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                            />
                                        </label>
                                        <label className="block">
                                            <span className="text-xs font-semibold text-slate-300">Subdirectory</span>
                                            <input
                                                value={subdir}
                                                onChange={e => setSubdir(e.target.value)}
                                                placeholder="deploy (optional)"
                                                className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                            />
                                        </label>
                                    </div>
                                    <details className="rounded-xl border border-slate-800 bg-slate-950/40">
                                        <summary className="px-3 py-2 text-xs font-semibold text-slate-300 cursor-pointer select-none">
                                            Credentials (optional, used once and never stored)
                                        </summary>
                                        <div className="px-3 pb-3 space-y-2">
                                            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                                                <input
                                                    value={username}
                                                    onChange={e => setUsername(e.target.value)}
                                                    placeholder="username"
                                                    autoComplete="off"
                                                    className="text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                                />
                                                <input
                                                    type="password"
                                                    value={password}
                                                    onChange={e => setPassword(e.target.value)}
                                                    placeholder="token or password"
                                                    autoComplete="new-password"
                                                    className="text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                                />
                                            </div>
                                            <textarea
                                                value={privateKey}
                                                onChange={e => setPrivateKey(e.target.value)}
                                                placeholder="-----BEGIN OPENSSH PRIVATE KEY----- (ssh remotes)"
                                                rows={3}
                                                spellCheck={false}
                                                className="w-full text-[11px] px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                            />
                                            <input
                                                type="password"
                                                value={passphrase}
                                                onChange={e => setPassphrase(e.target.value)}
                                                placeholder="key passphrase (if encrypted)"
                                                autoComplete="new-password"
                                                className="w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                            />
                                        </div>
                                    </details>
                                </div>
                            )}

                            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                                <label className="block">
                                    <span className="text-xs font-semibold text-slate-300">Stack name</span>
                                    <input
                                        value={name}
                                        onChange={e => setName(e.target.value)}
                                        placeholder="derived from the source"
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 font-mono placeholder-slate-600 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                    />
                                </label>
                                {preview && preview.compose_candidates.length > 1 && (
                                    <label className="block">
                                        <span className="text-xs font-semibold text-slate-300">Compose file</span>
                                        <select
                                            value={composeFile}
                                            onChange={e => setComposeFile(e.target.value)}
                                            className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-slate-700 bg-slate-950/60 text-slate-100 focus:outline-none focus:ring-1 focus:ring-indigo-500"
                                        >
                                            {preview.compose_candidates.map(c => (
                                                <option key={c} value={c}>{c}</option>
                                            ))}
                                        </select>
                                    </label>
                                )}
                            </div>

                            {!preview && (
                                <button
                                    type="button"
                                    onClick={runPreview}
                                    disabled={!canPreview}
                                    className="w-full inline-flex items-center justify-center gap-2 px-4 py-2.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 disabled:cursor-not-allowed text-white text-sm font-semibold transition-colors"
                                >
                                    {previewing ? <ArrowPathIcon className="w-4 h-4 animate-spin" /> : <ArrowRightIcon className="w-4 h-4" />}
                                    {previewing ? 'Inspecting…' : 'Preview import'}
                                </button>
                            )}

                            {errorMsg && (
                                <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-500/10 border border-rose-500/20 text-xs text-rose-300">
                                    <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" />
                                    <span className="break-all whitespace-pre-wrap">{errorMsg}</span>
                                </div>
                            )}

                            {preview && (
                                <div className="rounded-xl border border-slate-800 bg-slate-950/40 divide-y divide-slate-800">
                                    <div className="px-4 py-3 flex flex-wrap items-center gap-x-6 gap-y-2 text-xs">
                                        <div>
                                            <div className="text-slate-500">Name</div>
                                            <div className="font-mono text-slate-200">{preview.suggested_name}</div>
                                        </div>
                                        <div>
                                            <div className="text-slate-500">Base file</div>
                                            <div className="font-mono text-slate-200 break-all">{preview.base_file}</div>
                                        </div>
                                        <div>
                                            <div className="text-slate-500">Files</div>
                                            <div className="text-slate-200">{totalFiles} · {formatBytes(preview.total_bytes)}</div>
                                        </div>
                                        {preview.commit && (
                                            <div>
                                                <div className="text-slate-500">Commit</div>
                                                <div className="font-mono text-slate-200">{preview.commit.slice(0, 10)}</div>
                                            </div>
                                        )}
                                    </div>

                                    {preview.services && preview.services.length > 0 && (
                                        <div className="px-4 py-3">
                                            <div className="text-[11px] text-slate-500 mb-1.5">Services</div>
                                            <div className="flex flex-wrap gap-1.5">
                                                {preview.services.map(s => (
                                                    <span key={s} className="px-2 py-0.5 rounded-md text-[11px] font-mono bg-slate-800 text-slate-300 border border-slate-700">
                                                        {s}
                                                    </span>
                                                ))}
                                            </div>
                                        </div>
                                    )}

                                    <div className="px-4 py-3">
                                        <div className="text-[11px] text-slate-500 mb-1.5">Files</div>
                                        <div className="max-h-40 overflow-y-auto space-y-0.5">
                                            {preview.files.map(f => (
                                                <div key={f.path} className="flex items-center justify-between gap-3 text-[11px] font-mono">
                                                    <span className="text-slate-300 truncate">{f.path}</span>
                                                    <span className="text-slate-600 shrink-0">{formatBytes(f.size)}</span>
                                                </div>
                                            ))}
                                        </div>
                                    </div>

                                    {(preview.warnings?.length > 0 || preview.refused?.length) && (
                                        <div className="px-4 py-3 space-y-1.5">
                                            {preview.warnings?.map((w, i) => (
                                                <div key={`w${i}`} className="flex items-start gap-2 text-[11px] text-amber-300">
                                                    <ExclamationTriangleIcon className="w-3.5 h-3.5 shrink-0 mt-0.5" />
                                                    <span>{w}</span>
                                                </div>
                                            ))}
                                            {preview.refused?.map((w, i) => (
                                                <div key={`r${i}`} className="flex items-start gap-2 text-[11px] text-slate-500">
                                                    <ExclamationTriangleIcon className="w-3.5 h-3.5 shrink-0 mt-0.5" />
                                                    <span className="break-all">{w}</span>
                                                </div>
                                            ))}
                                        </div>
                                    )}

                                    <div className="px-4 py-3 flex flex-wrap items-center gap-4">
                                        <label className="flex items-center gap-2 text-xs text-slate-300 cursor-pointer">
                                            <input
                                                type="checkbox"
                                                checked={includeEnv}
                                                onChange={e => setIncludeEnv(e.target.checked)}
                                                className="rounded border-slate-600 bg-slate-950 text-indigo-500 focus:ring-indigo-500"
                                            />
                                            Import the .env found in the source
                                        </label>
                                        <label className="flex items-center gap-2 text-xs text-slate-300 cursor-pointer">
                                            <input
                                                type="checkbox"
                                                checked={replace}
                                                onChange={e => setReplace(e.target.checked)}
                                                className="rounded border-slate-600 bg-slate-950 text-indigo-500 focus:ring-indigo-500"
                                            />
                                            Replace an existing stack with this name
                                        </label>
                                    </div>
                                </div>
                            )}
                        </div>

                        <div className="px-6 py-4 border-t border-slate-800 bg-slate-950/40 flex items-center justify-between gap-3">
                            <p className="text-[11px] text-slate-500">
                                Nothing is deployed by importing — start the stack from the list when you are ready.
                            </p>
                            <div className="flex items-center gap-2 shrink-0">
                                {preview && (
                                    <button
                                        type="button"
                                        onClick={resetPreview}
                                        disabled={busy}
                                        className="px-3 py-2 rounded-lg text-xs font-semibold text-slate-300 hover:text-white hover:bg-slate-800 transition-colors disabled:opacity-40"
                                    >
                                        Choose another source
                                    </button>
                                )}
                                {preview ? (
                                    <button
                                        type="button"
                                        onClick={runCommit}
                                        disabled={busy}
                                        className="inline-flex items-center gap-2 px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white text-sm font-semibold transition-colors"
                                    >
                                        {committing && <ArrowPathIcon className="w-4 h-4 animate-spin" />}
                                        {committing ? 'Importing…' : 'Import stack'}
                                    </button>
                                ) : (
                                    <button
                                        type="button"
                                        onClick={runPreview}
                                        disabled={!canPreview}
                                        className="inline-flex items-center gap-2 px-4 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 disabled:cursor-not-allowed text-white text-sm font-semibold transition-colors"
                                    >
                                        {previewing && <ArrowPathIcon className="w-4 h-4 animate-spin" />}
                                        {previewing ? 'Inspecting…' : 'Preview import'}
                                    </button>
                                )}
                            </div>
                        </div>
                    </>
                )}
            </div>
        </div>,
        document.body,
    );
};

export default ImportStackModal;
