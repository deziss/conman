import React, { useEffect, useMemo, useState } from 'react';
import { createPortal } from 'react-dom';
import {
    XMarkIcon,
    ArrowDownTrayIcon,
    ArrowUpTrayIcon,
    ArrowPathIcon,
    ExclamationTriangleIcon,
    KeyIcon,
    CheckCircleIcon,
} from '@heroicons/react/24/solid';
import api, { STACK_OP_TIMEOUT } from '../../services/api';
import toast from 'react-hot-toast';
import clsx from 'clsx';

/**
 * Export a managed stack: download as a zip, or push the tree to a git remote.
 *
 * The environment is the whole reason this modal exists. An export is something
 * people email, commit and attach to tickets, so secrets are off by default and
 * turning them on takes a second, explicit confirmation with the affected
 * variable names listed - guessing which ones would leak is worse than showing.
 */

interface ExportSummary {
    files: string[];
    total_bytes: number;
    env_included: boolean;
    env_keys?: string[];
}

interface ExportStackModalProps {
    isOpen: boolean;
    onClose: () => void;
    hostId: string;
    stackName: string;
}

type EnvPolicy = 'exclude' | 'names' | 'include';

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

const ENV_OPTIONS: { id: EnvPolicy; label: string; detail: string }[] = [
    { id: 'exclude', label: 'No environment', detail: 'Ship the definitions only. Safest for sharing.' },
    { id: 'names', label: 'Names only', detail: 'Include .env.example with the keys and empty values.' },
    { id: 'include', label: 'Include real values', detail: 'Copy .env verbatim. Anything here leaves this host.' },
];

export const ExportStackModal: React.FC<ExportStackModalProps> = ({ isOpen, onClose, hostId, stackName }) => {
    const [tab, setTab] = useState<'archive' | 'git'>('archive');
    const [env, setEnv] = useState<EnvPolicy>('exclude');
    const [confirmSecrets, setConfirmSecrets] = useState(false);
    const [summary, setSummary] = useState<ExportSummary | null>(null);
    const [loading, setLoading] = useState(false);
    const [downloading, setDownloading] = useState(false);
    const [pushing, setPushing] = useState(false);
    const [errorMsg, setErrorMsg] = useState<string | null>(null);
    const [pushedCommit, setPushedCommit] = useState<string | null>(null);
    const [pushStatus, setPushStatus] = useState<'pushed' | 'unchanged' | null>(null);

    const [url, setUrl] = useState('');
    const [ref, setRef] = useState('main');
    const [message, setMessage] = useState('');
    const [force, setForce] = useState(false);
    const [gitIncludeEnv, setGitIncludeEnv] = useState(false);
    const [username, setUsername] = useState('');
    const [password, setPassword] = useState('');
    const [privateKey, setPrivateKey] = useState('');
    const [passphrase, setPassphrase] = useState('');
    const [author, setAuthor] = useState('');
    const [email, setEmail] = useState('');

    // Downloads buffer to a blob, so the browser shows nothing until the last
    // byte arrives; the agent does not send Content-Length for a streamed zip,
    // so only the accumulated size is honest here.
    const [downloadBytes, setDownloadBytes] = useState<number | null>(null);

    const busy = loading || downloading || pushing;
    const secretsSelected = env === 'include' || gitIncludeEnv;

    useEffect(() => {
        if (!isOpen) return;
        setPushedCommit(null);
        setErrorMsg(null);
    }, [isOpen]);

    useEffect(() => {
        if (!isOpen) {
            setSummary(null);
            setPassword('');
            setPrivateKey('');
            setPassphrase('');
        }
    }, [isOpen]);

    useEffect(() => {
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && isOpen && !busy) onClose();
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [isOpen, busy, onClose]);

    useEffect(() => {
        if (!isOpen || !hostId || !stackName) return;
        let cancelled = false;
        setLoading(true);
        api
            .get<ExportSummary>(`/agents/${hostId}/stacks/${encodeURIComponent(stackName)}/export/summary`, { params: { env } })
            .then(({ data }) => {
                if (!cancelled) setSummary(data);
            })
            .catch(err => {
                if (!cancelled) setErrorMsg(errorText(err));
            })
            .finally(() => {
                if (!cancelled) setLoading(false);
            });
        return () => {
            cancelled = true;
        };
    }, [isOpen, hostId, stackName, env]);

    const canDownload = env !== 'include' || confirmSecrets;
    const canPush = !gitIncludeEnv || confirmSecrets;

    const handleDownload = async () => {
        setDownloading(true);
        setErrorMsg(null);
        setDownloadBytes(0);
        try {
            const res = await api.get(`/agents/${hostId}/stacks/${encodeURIComponent(stackName)}/export/archive`, {
                params: { env },
                responseType: 'blob',
                timeout: STACK_OP_TIMEOUT,
                onDownloadProgress: (e) => {
                    // A zero-length event means the response just started; keep it
                    // as "preparing" with no bytes rather than showing "0 B".
                    if (e.loaded) setDownloadBytes(e.loaded);
                },
            });
            const blob = new Blob([res.data], { type: 'application/zip' });
            const href = URL.createObjectURL(blob);
            const a = document.createElement('a');
            a.href = href;
            a.download = `${stackName}.zip`;
            document.body.appendChild(a);
            a.click();
            a.remove();
            URL.revokeObjectURL(href);
            toast.success(`Downloaded ${stackName}.zip`);
        } catch (err: any) {
            setErrorMsg(errorText(err));
        } finally {
            setDownloading(false);
            setDownloadBytes(null);
        }
    };

    const handlePush = async () => {
        if (!url.trim()) {
            setErrorMsg('Enter the repository URL to push to.');
            return;
        }
        setPushing(true);
        setErrorMsg(null);
        setPushedCommit(null);
        try {
            const body: Record<string, unknown> = {
                name: stackName,
                url: url.trim(),
                ref: ref.trim() || 'main',
                message: message.trim() || undefined,
                force,
                include_env: gitIncludeEnv,
            };
            if (username.trim()) body.username = username.trim();
            if (password) body.password = password;
            if (privateKey.trim()) {
                body.private_key = privateKey;
                if (passphrase) body.passphrase = passphrase;
            }
            // Blank means "use the agent's default". Sending empty strings would
            // replace that default with an unusable ` <>` identity.
            if (author.trim()) body.author = author.trim();
            if (email.trim()) body.email = email.trim();
            const { data } = await api.post(`/agents/${hostId}/stacks/${encodeURIComponent(stackName)}/export/git`, body, { timeout: STACK_OP_TIMEOUT });
            const status: 'pushed' | 'unchanged' = data.status === 'unchanged' ? 'unchanged' : 'pushed';
            setPushStatus(status);
            setPushedCommit(data.commit || '');
            toast.success(status === 'unchanged' ? 'The remote already has this version' : 'Pushed to the remote');
        } catch (err: any) {
            setErrorMsg(errorText(err));
        } finally {
            setPushing(false);
        }
    };

    const envKeys = useMemo(() => summary?.env_keys ?? [], [summary]);

    if (!isOpen) return null;

    return createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center p-3 sm:p-6 bg-scrim/60 backdrop-blur-md">
            <div className="bg-canvas border border-border/80 rounded-2xl shadow-2xl w-full max-w-3xl max-h-[92vh] flex flex-col overflow-hidden text-ink">
                <div className="flex items-center justify-between px-6 py-4 border-b border-border bg-canvas/40">
                    <div className="flex items-center space-x-3">
                        <div className="p-2 bg-info/10 border border-info/20 rounded-xl text-info">
                            <ArrowDownTrayIcon className="w-6 h-6" />
                        </div>
                        <div>
                            <h2 className="text-lg font-bold tracking-tight text-ink">Export {stackName}</h2>
                            <p className="text-xs text-ink-muted mt-0.5">
                                {loading ? 'Inspecting the stack…' : `${summary?.files?.length ?? 0} files · ${formatBytes(summary?.total_bytes ?? 0)}`}
                            </p>
                        </div>
                    </div>
                    <button
                        type="button"
                        onClick={onClose}
                        disabled={busy}
                        className="p-1.5 text-ink-muted hover:text-ink rounded-lg hover:bg-elevated transition-colors disabled:opacity-40"
                    >
                        <XMarkIcon className="w-5 h-5" />
                    </button>
                </div>

                <div className="px-6 pt-4">
                    <div className="flex items-center gap-1 bg-canvas/60 p-1 rounded-xl border border-border">
                        {([
                            { id: 'archive', label: 'Download zip', icon: ArrowDownTrayIcon },
                            { id: 'git', label: 'Push to git', icon: ArrowUpTrayIcon },
                        ] as const).map(t => (
                            <button
                                key={t.id}
                                type="button"
                                onClick={() => setTab(t.id)}
                                className={clsx(
                                    'flex items-center gap-2 px-3 py-2 rounded-lg text-xs font-semibold transition-all flex-1 justify-center',
                                    tab === t.id ? 'bg-elevated text-ink shadow-sm' : 'text-ink-muted hover:text-ink',
                                )}
                            >
                                <t.icon className="w-4 h-4" />
                                {t.label}
                            </button>
                        ))}
                    </div>
                </div>

                <div className="flex-1 overflow-y-auto px-6 py-4 space-y-4">
                    <div>
                        <div className="text-xs font-semibold text-ink-muted mb-2">Environment</div>
                        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
                            {ENV_OPTIONS.map(o => {
                                const active = (tab === 'archive' ? env : gitIncludeEnv ? 'include' : 'exclude') === o.id;
                                return (
                                    <button
                                        key={o.id}
                                        type="button"
                                        onClick={() => (tab === 'archive' ? setEnv(o.id) : setGitIncludeEnv(o.id === 'include'))}
                                        className={clsx(
                                            'text-left p-3 rounded-xl border transition-colors',
                                            active
                                                ? 'border-ice/60 bg-ice/10'
                                                : 'border-border bg-canvas/40 hover:border-border-strong',
                                        )}
                                    >
                                        <div className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                                            {o.id === 'include' && <KeyIcon className="w-3.5 h-3.5 text-warning" />}
                                            {o.label}
                                        </div>
                                        <div className="text-[11px] text-ink-muted mt-1 leading-snug">{o.detail}</div>
                                    </button>
                                );
                            })}
                        </div>

                        {secretsSelected && envKeys.length > 0 && (
                            <div className="mt-2 p-3 rounded-xl bg-warning/10 border border-warning/20">
                                <div className="flex items-center gap-2 text-xs font-semibold text-warning">
                                    <ExclamationTriangleIcon className="w-4 h-4" />
                                    This exports real secret values for:
                                </div>
                                <div className="flex flex-wrap gap-1 mt-2">
                                    {envKeys.map(k => (
                                        <span key={k} className="px-1.5 py-0.5 rounded text-[10px] font-mono bg-warning/10 text-warning border border-warning/20">
                                            {k}
                                        </span>
                                    ))}
                                </div>
                                <label className="flex items-center gap-2 mt-2.5 text-xs text-warning cursor-pointer">
                                    <input
                                        type="checkbox"
                                        checked={confirmSecrets}
                                        onChange={e => setConfirmSecrets(e.target.checked)}
                                        className="rounded border-border bg-canvas text-warning focus:ring-ice"
                                    />
                                    I understand these values leave this host
                                </label>
                            </div>
                        )}
                    </div>

                    {summary && summary.files?.length > 0 && (
                        <div>
                            <div className="text-xs font-semibold text-ink-muted mb-2">Files</div>
                            <div className="max-h-36 overflow-y-auto rounded-xl border border-border bg-canvas/40 p-3 space-y-0.5">
                                {summary.files.map(f => (
                                    <div key={f} className="text-[11px] font-mono text-ink-muted truncate">{f}</div>
                                ))}
                            </div>
                        </div>
                    )}

                    {tab === 'git' && (
                        <div className="space-y-3">
                            <label className="block">
                                <span className="text-xs font-semibold text-ink-muted">Repository URL</span>
                                <input
                                    value={url}
                                    onChange={e => setUrl(e.target.value)}
                                    placeholder="https://github.com/acme/conman-stacks.git"
                                    className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink font-mono placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                />
                            </label>
                            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                                <label className="block">
                                    <span className="text-xs font-semibold text-ink-muted">Branch</span>
                                    <input
                                        value={ref}
                                        onChange={e => setRef(e.target.value)}
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink font-mono placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                </label>
                                <label className="block sm:col-span-2">
                                    <span className="text-xs font-semibold text-ink-muted">Commit message</span>
                                    <input
                                        value={message}
                                        onChange={e => setMessage(e.target.value)}
                                        placeholder={`Update ${stackName} from ConMan`}
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                </label>
                            </div>

                            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                                <label className="block">
                                    <span className="text-xs font-semibold text-ink-muted">Commit author name</span>
                                    <input
                                        value={author}
                                        onChange={e => setAuthor(e.target.value)}
                                        placeholder="ConMan (agent default)"
                                        autoComplete="off"
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink font-mono placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                </label>
                                <label className="block">
                                    <span className="text-xs font-semibold text-ink-muted">Commit author email</span>
                                    <input
                                        value={email}
                                        onChange={e => setEmail(e.target.value)}
                                        placeholder="conman@localhost"
                                        autoComplete="off"
                                        className="mt-1 w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink font-mono placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                </label>
                            </div>
                            <p className="text-[11px] text-ink-muted">
                                Both are optional. Left blank, the commit is authored by the agent default
                                <span className="font-mono"> ConMan &lt;conman@localhost&gt;</span>.
                            </p>

                            <details className="rounded-xl border border-border bg-canvas/40">
                                <summary className="px-3 py-2 text-xs font-semibold text-ink-muted cursor-pointer select-none">
                                    Credentials (optional, used once and never stored)
                                </summary>
                                <div className="px-3 pb-3 space-y-2">
                                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                                        <input
                                            value={username}
                                            onChange={e => setUsername(e.target.value)}
                                            placeholder="username"
                                            autoComplete="off"
                                            className="text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                        />
                                        <input
                                            type="password"
                                            value={password}
                                            onChange={e => setPassword(e.target.value)}
                                            placeholder="token or password"
                                            autoComplete="new-password"
                                            className="text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                        />
                                    </div>
                                    <textarea
                                        value={privateKey}
                                        onChange={e => setPrivateKey(e.target.value)}
                                        placeholder="-----BEGIN OPENSSH PRIVATE KEY----- (ssh remotes)"
                                        rows={3}
                                        spellCheck={false}
                                        className="w-full text-[11px] px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink font-mono placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                    <input
                                        type="password"
                                        value={passphrase}
                                        onChange={e => setPassphrase(e.target.value)}
                                        placeholder="key passphrase (if encrypted)"
                                        autoComplete="new-password"
                                        className="w-full text-xs px-3 py-2 rounded-lg border border-border bg-canvas/60 text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                                    />
                                </div>
                            </details>

                            <label className="flex items-center gap-2 text-xs text-ink-muted cursor-pointer">
                                <input
                                    type="checkbox"
                                    checked={force}
                                    onChange={e => setForce(e.target.checked)}
                                    className="rounded border-border bg-canvas text-critical focus:ring-ice"
                                />
                                Force push (discards commits on the remote branch)
                            </label>

                            {pushedCommit !== null && (
                                <div className="flex items-center gap-2 p-3 rounded-xl bg-healthy/10 border border-healthy/20 text-xs text-healthy">
                                    <CheckCircleIcon className="w-4 h-4 shrink-0" />
                                    {pushStatus === 'unchanged'
                                        ? 'Nothing to publish — the remote branch already matches this stack.'
                                        : pushedCommit
                                            ? <>Pushed commit <span className="font-mono">{pushedCommit.slice(0, 10)}</span></>
                                            : 'Pushed successfully'}
                                </div>
                            )}
                        </div>
                    )}

                    {errorMsg && (
                        <div className="flex items-start gap-2 p-3 rounded-xl bg-critical/10 border border-critical/20 text-xs text-critical">
                            <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" />
                            <span className="break-all whitespace-pre-wrap">{errorMsg}</span>
                        </div>
                    )}
                </div>

                <div className="px-6 py-4 border-t border-border bg-canvas/40 flex items-center justify-between gap-3">
                    {tab === 'archive' && downloading ? (
                        <div className="min-w-0">
                            <p className="text-[11px] text-ice font-semibold">
                                Preparing {stackName}.zip…
                                {downloadBytes !== null && downloadBytes > 0 && (
                                    <span className="font-mono"> · {formatBytes(downloadBytes)} received</span>
                                )}
                            </p>
                            {/* Length is unknown for a streamed zip, so the bar shows
                                activity rather than a fabricated percentage. */}
                            <div className="mt-1.5 h-1 w-40 rounded-full bg-ice-muted overflow-hidden" aria-hidden="true">
                                <div className="h-full w-1/3 rounded-full bg-ice animate-pulse" />
                            </div>
                        </div>
                    ) : (
                        <p className="text-[11px] text-ink-muted">
                            {tab === 'git'
                                ? 'The remote keeps its history; one commit is added on top.'
                                : 'The archive never contains secrets unless you opted in above.'}
                        </p>
                    )}
                    <button
                        type="button"
                        onClick={tab === 'archive' ? handleDownload : handlePush}
                        disabled={busy || (tab === 'archive' ? !canDownload : !canPush)}
                        title={
                            (tab === 'archive' ? !canDownload : !canPush)
                                ? 'Confirm the secret export first'
                                : undefined
                        }
                        className="inline-flex items-center gap-2 px-4 py-2 rounded-lg bg-copper hover:bg-copper-strong disabled:opacity-40 disabled:cursor-not-allowed text-on-accent text-sm font-semibold transition-colors"
                    >
                        {busy ? <ArrowPathIcon className="w-4 h-4 animate-spin" /> : tab === 'archive' ? <ArrowDownTrayIcon className="w-4 h-4" /> : <ArrowUpTrayIcon className="w-4 h-4" />}
                        {tab === 'archive' ? (downloading ? 'Preparing…' : 'Download zip') : pushing ? 'Pushing…' : 'Push to git'}
                    </button>
                </div>
            </div>
        </div>,
        document.body,
    );
};

export default ExportStackModal;
