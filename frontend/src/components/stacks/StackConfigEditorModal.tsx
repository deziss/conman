import React, { useState, useEffect, useMemo, useCallback } from 'react';
import { createPortal } from 'react-dom';
import { 
    XMarkIcon, 
    ArrowPathIcon, 
    DocumentTextIcon, 
    KeyIcon, 
    CheckCircleIcon,
    ExclamationTriangleIcon,
    ShieldCheckIcon,
    CommandLineIcon,
    FolderIcon
} from '@heroicons/react/24/solid';
import { EnvVariableTable, parseEnvToPairs } from './EnvVariableTable';
import { StackFilesEditor } from './StackFilesEditor';
import {
    buildStackFilesPayload,
    draftsFromInventory,
    isDraftDirty,
    validateStackDrafts,
    type StackFileDraft,
} from './stackFiles';
import api from '../../services/api';
import { useHostCapability } from '../../lib/containerActions';
import toast from 'react-hot-toast';
import clsx from 'clsx';

interface StackConfigEditorModalProps {
    isOpen: boolean;
    onClose: () => void;
    hostId: string;
    stackName: string;
    onReconciled?: () => void;
}

export const StackConfigEditorModal: React.FC<StackConfigEditorModalProps> = ({
    isOpen,
    onClose,
    hostId,
    stackName,
    onReconciled
}) => {
    const [activeTab, setActiveTab] = useState<'compose' | 'env' | 'diff' | 'files'>('env');
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const deployCap = useHostCapability(hostId, 'compose.apply');
    const [reconcileOutput, setReconcileOutput] = useState<string | null>(null);
    const [errorMsg, setErrorMsg] = useState<string | null>(null);

    // Original and edited content
    const [originalCompose, setOriginalCompose] = useState('');
    const [originalEnv, setOriginalEnv] = useState('');
    const [composeContent, setComposeContent] = useState('');
    const [envContent, setEnvContent] = useState('');
    const [targetService, setTargetService] = useState('');
    const [availableServices, setAvailableServices] = useState<string[]>([]);

    // Working set for the stack's non-compose files (nginx.conf, cert dirs, SQL
    // seeds). Seeded from the agent's inventory; contents arrive lazily.
    const [fileDrafts, setFileDrafts] = useState<StackFileDraft[]>([]);
    // False when the agent predates extra-file support. The tab still renders,
    // because a hidden tab reads as "this stack has no files".
    const [filesSupported, setFilesSupported] = useState(false);
    // "The config could not be read" is not the same as "there are no files", so
    // it gets its own flag instead of piggybacking on errorMsg, which a failed
    // reconcile sets too.
    const [configUnreadable, setConfigUnreadable] = useState(false);

    // Shared by the initial load and the reload after a reconcile: a rename or
    // removal changed what the agent has on disk, so local state cannot be
    // trusted to describe it.
    // `keepOutput` is set by the post-reconcile reload so the convergence log
    // the save just produced is not wiped by the refresh that follows it.
    const reloadConfig = useCallback(async (keepOutput = false) => {
        setLoading(true);
        setErrorMsg(null);
        if (!keepOutput) setReconcileOutput(null);
        try {
            const { data } = await api.get(`/agents/${hostId}/stacks/${stackName}/config`);
            const comp = data.compose_content || '';
            const env = data.env_content || '';
            setOriginalCompose(comp);
            setOriginalEnv(env);
            setComposeContent(comp);
            setEnvContent(env);

            // Extract services from compose YAML
            const svcMatches = [...comp.matchAll(/^\s{2}([a-zA-Z0-9_-]+):/gm)];
            const svcList = svcMatches.map(m => m[1]);
            setAvailableServices(svcList);

            setFilesSupported(!!data.capabilities?.extra_files);
            setFileDrafts(draftsFromInventory(data.files ?? []));
            setConfigUnreadable(false);
        } catch (err: any) {
            console.error('Failed to load stack configuration', err);
            // Nothing was read, so nothing about the file list is known. Clearing
            // it keeps the files tab from offering an editable list of a stack
            // whose contents could not be read.
            setFileDrafts([]);
            setFilesSupported(false);
            setConfigUnreadable(true);
            // The agent's message names the unreachable host directory and
            // how to fix it, so show it verbatim rather than wrapping it in
            // a second "failed to load" prefix.
            setErrorMsg(err.response?.data?.error || err.response?.data || err.message || 'Could not load stack configuration');
            toast.error('Could not load stack configuration');
        } finally {
            setLoading(false);
        }
    }, [hostId, stackName]);

    useEffect(() => {
        if (!isOpen || !hostId || !stackName) return;
        reloadConfig();
    }, [isOpen, hostId, stackName, reloadConfig]);

    // Lazy single-file read for the editor. A 403/404 rejects and the editor
    // surfaces it as a load error on that row.
    const loadStackFile = useCallback(async (path: string) => {
        const { data } = await api.get(
            `/agents/${hostId}/stacks/${stackName}/config/file`,
            { params: { path } }
        );
        return { content: data?.content ?? '', binary: !!data?.binary };
    }, [hostId, stackName]);

    // Handle Escape key
    useEffect(() => {
        const handleKeyDown = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && isOpen && !saving) {
                onClose();
            }
        };
        window.addEventListener('keydown', handleKeyDown);
        return () => window.removeEventListener('keydown', handleKeyDown);
    }, [isOpen, saving, onClose]);

    // Compute diff stats
    const diffSummary = useMemo(() => {
        const origPairs = parseEnvToPairs(originalEnv);
        const currPairs = parseEnvToPairs(envContent);

        const origMap = new Map(origPairs.map(p => [p.key, p.value]));
        const currMap = new Map(currPairs.map(p => [p.key, p.value]));

        const added: string[] = [];
        const modified: { key: string; from: string; to: string }[] = [];
        const removed: string[] = [];

        for (const [k, v] of currMap.entries()) {
            if (!origMap.has(k)) {
                added.push(k);
            } else if (origMap.get(k) !== v) {
                modified.push({ key: k, from: origMap.get(k) || '', to: v });
            }
        }

        for (const [k] of origMap.entries()) {
            if (!currMap.has(k)) {
                removed.push(k);
            }
        }

        const composeModified = originalCompose.trim() !== composeContent.trim();

        // Broken down so the review tab can name what is about to change; a
        // pending count with nothing to show under it would read as a bug.
        const filesRemoved = fileDrafts.filter(d => d.markedForRemoval && d.exists).length;
        const filesAdded = fileDrafts.filter(d => !d.markedForRemoval && !d.exists).length;
        const filesTouched = fileDrafts.filter(d => !d.markedForRemoval && d.exists && isDraftDirty(d)).length;
        const filesModified = filesRemoved + filesAdded + filesTouched;

        return {
            added,
            modified,
            removed,
            composeModified,
            filesAdded,
            filesTouched,
            filesRemoved,
            filesModified,
            hasChanges:
                added.length > 0 ||
                modified.length > 0 ||
                removed.length > 0 ||
                composeModified ||
                filesModified > 0
        };
    }, [originalEnv, envContent, originalCompose, composeContent, fileDrafts]);

    const handleSaveAndReconcile = async () => {
        if (!deployCap.supported) {
            toast.error(deployCap.reason ?? 'Stack updates are not supported by this host');
            return;
        }
        // Checked before anything is sent: a bad path would otherwise reach the
        // agent, fail there and roll a perfectly good deploy back.
        const filesError = validateStackDrafts(fileDrafts);
        if (filesError) {
            toast.error(filesError);
            return;
        }

        setSaving(true);
        setErrorMsg(null);
        setReconcileOutput(null);

        try {
            const filesPayload = buildStackFilesPayload(fileDrafts);
            const payload = {
                name: stackName,
                compose_content: composeContent,
                env_content: envContent,
                target_service: targetService || undefined,
                ...filesPayload,
            };

            const { data } = await api.post(`/agents/${hostId}/stacks/${stackName}/config`, payload);
            setReconcileOutput(data.output || 'Reconciliation succeeded smoothly.');
            setOriginalCompose(composeContent);
            setOriginalEnv(envContent);
            toast.success(`Stack ${stackName} converged & reconfigured successfully!`);

            if (onReconciled) {
                onReconciled();
            }

            // Files live in the same transaction as compose/.env, so a rename or
            // removal just changed what the agent has on disk. Re-read it rather
            // than trusting the working set, which no longer describes reality.
            await reloadConfig(true);
        } catch (err: any) {
            console.error('Reconciliation failed', err);
            const errResp = err.response?.data;
            const message = errResp?.error || errResp?.output || err.message;
            setErrorMsg(message);
            if (errResp?.result?.output) {
                setReconcileOutput(errResp.result.output);
            }
            // Nothing partial survives: the agent restores compose, .env and the
            // extra files it wrote, so the working set is still what is on disk.
            toast.error('Reconciliation failed. Configuration was safely rolled back.');
        } finally {
            setSaving(false);
        }
    };

    if (!isOpen) return null;

    return createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center p-3 sm:p-6 bg-scrim/60 backdrop-blur-md animate-in fade-in duration-200">
            <div 
                className="bg-canvas border border-border/80 rounded-2xl shadow-2xl w-full max-w-5xl h-[90vh] flex flex-col overflow-hidden text-ink"
                onClick={(e) => e.stopPropagation()}
            >
                {/* Modal Header */}
                <div className="flex items-center justify-between px-6 py-4 border-b border-border bg-canvas/40">
                    <div className="flex items-center space-x-3">
                        <div className="p-2 bg-info/10 border border-info/20 rounded-xl text-info">
                            <CommandLineIcon className="w-6 h-6" />
                        </div>
                        <div>
                            <div className="flex items-center space-x-2">
                                <h2 className="text-lg font-bold tracking-tight text-ink">{stackName}</h2>
                                <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-[11px] font-semibold bg-healthy/10 text-healthy border border-healthy/20">
                                    <span className="w-1.5 h-1.5 rounded-full bg-healthy animate-pulse" />
                                    Live Converged
                                </span>
                            </div>
                            <p className="text-xs text-ink-muted mt-0.5">
                                Modify live compose manifest and .env with automatic rolling convergence & backup rollback
                            </p>
                        </div>
                    </div>

                    <div className="flex items-center space-x-2">
                        <button
                            type="button"
                            onClick={onClose}
                            disabled={saving}
                            title={saving ? 'Wait for the save to finish' : undefined}
                            className="p-1.5 text-ink-muted hover:text-ink rounded-lg hover:bg-elevated transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
                        >
                            <XMarkIcon className="w-5 h-5" />
                        </button>
                    </div>
                </div>

                {/* Sub-Header Tabs & Selector */}
                <div className="flex flex-wrap items-center justify-between gap-3 px-6 py-2.5 border-b border-border/80 bg-canvas/90">
                    <div className="flex items-center space-x-1 bg-canvas/60 p-1 rounded-xl border border-border">
                        <button
                            type="button"
                            onClick={() => setActiveTab('env')}
                            className={clsx(
                                "flex items-center space-x-1.5 px-3 py-1.5 text-xs font-medium rounded-lg transition-all",
                                activeTab === 'env'
                                    ? "bg-copper text-on-accent shadow-md shadow-copper/30"
                                    : "text-ink-muted hover:text-ink hover:bg-elevated/60"
                            )}
                        >
                            <KeyIcon className="w-3.5 h-3.5" />
                            <span>Environment (.env)</span>
                            {diffSummary.added.length + diffSummary.modified.length + diffSummary.removed.length > 0 && (
                                <span className="ml-1 px-1.5 py-0.2 bg-info text-info rounded text-[10px] font-bold">
                                    {diffSummary.added.length + diffSummary.modified.length + diffSummary.removed.length}
                                </span>
                            )}
                        </button>

                        <button
                            type="button"
                            onClick={() => setActiveTab('compose')}
                            className={clsx(
                                "flex items-center space-x-1.5 px-3 py-1.5 text-xs font-medium rounded-lg transition-all",
                                activeTab === 'compose'
                                    ? "bg-copper text-on-accent shadow-md shadow-copper/30"
                                    : "text-ink-muted hover:text-ink hover:bg-elevated/60"
                            )}
                        >
                            <DocumentTextIcon className="w-3.5 h-3.5" />
                            <span>Compose Manifest</span>
                            {diffSummary.composeModified && (
                                <span className="ml-1 w-2 h-2 rounded-full bg-warning" />
                            )}
                        </button>

                        <button
                            type="button"
                            onClick={() => setActiveTab('diff')}
                            className={clsx(
                                "flex items-center space-x-1.5 px-3 py-1.5 text-xs font-medium rounded-lg transition-all",
                                activeTab === 'diff'
                                    ? "bg-copper text-on-accent shadow-md shadow-copper/30"
                                    : "text-ink-muted hover:text-ink hover:bg-elevated/60"
                            )}
                        >
                            <ShieldCheckIcon className="w-3.5 h-3.5" />
                            <span>Review Changes</span>
                            {diffSummary.hasChanges && (
                                <span className="ml-1 px-1.5 py-0.2 bg-healthy/20 text-healthy rounded text-[10px] font-bold">
                                    Pending
                                </span>
                            )}
                        </button>

                        <button
                            type="button"
                            onClick={() => setActiveTab('files')}
                            className={clsx(
                                "flex items-center space-x-1.5 px-3 py-1.5 text-xs font-medium rounded-lg transition-all",
                                activeTab === 'files'
                                    ? "bg-copper text-on-accent shadow-md shadow-copper/30"
                                    : "text-ink-muted hover:text-ink hover:bg-elevated/60"
                            )}
                        >
                            <FolderIcon className="w-3.5 h-3.5" />
                            <span>Stack Files</span>
                            {diffSummary.filesModified > 0 && (
                                <span className="ml-1 px-1.5 py-0.2 bg-info text-info rounded text-[10px] font-bold">
                                    {diffSummary.filesModified}
                                </span>
                            )}
                        </button>
                    </div>

                    {availableServices.length > 0 && (
                        <div className="flex items-center space-x-2 text-xs">
                            <span className="text-ink-muted">Target Service:</span>
                            <select
                                value={targetService}
                                onChange={(e) => setTargetService(e.target.value)}
                                className="bg-canvas/80 border border-border/80 text-ink text-xs rounded-lg px-2.5 py-1 focus:outline-none focus:border-ice"
                            >
                                <option value="">All Services (Full Stack)</option>
                                {availableServices.map(svc => (
                                    <option key={svc} value={svc}>{svc}</option>
                                ))}
                            </select>
                        </div>
                    )}
                </div>

                {/* Main Content Area */}
                <div className="flex-1 p-6 overflow-hidden min-h-0 bg-canvas/30">
                    {loading ? (
                        <div className="flex flex-col items-center justify-center h-full space-y-3">
                            <ArrowPathIcon className="w-8 h-8 text-info animate-spin" />
                            <p className="text-sm text-ink-muted">Reading stack state and configurations...</p>
                        </div>
                    ) : (
                        <div className="h-full flex flex-col">
                            {/* Without this the body renders an empty table, which
                                reads as "this stack has no variables" rather than
                                "the configuration could not be read". */}
                            {errorMsg && (
                                <div className="flex items-start gap-3 mb-4 p-4 rounded-xl bg-critical/10 border border-critical/25 text-critical text-sm">
                                    <ExclamationTriangleIcon className="w-5 h-5 shrink-0 mt-0.5" />
                                    <div className="min-w-0">
                                        <p className="font-semibold">Configuration unavailable</p>
                                        <p className="text-ink-muted mt-1 break-words">{errorMsg}</p>
                                        <p className="text-ink-muted mt-2">
                                            Saving is disabled until the current configuration can be read, so
                                            nothing here can be overwritten.
                                        </p>
                                    </div>
                                </div>
                            )}
                            {activeTab === 'env' && (
                                <EnvVariableTable
                                    envContent={envContent}
                                    onChange={setEnvContent}
                                    readOnly={saving || !!errorMsg}
                                />
                            )}

                            {activeTab === 'compose' && (
                                <div className="h-full flex flex-col rounded-xl overflow-hidden border border-border/80 bg-canvas/80">
                                    <div className="flex items-center justify-between px-4 py-2 bg-canvas border-b border-border text-xs text-ink-muted">
                                        <span className="font-mono font-medium text-ink-muted">docker-compose.yml</span>
                                        <span className="text-[11px] text-ink-muted">Persistent Host State</span>
                                    </div>
                                    <textarea
                                        value={composeContent}
                                        disabled={saving}
                                        onChange={(e) => setComposeContent(e.target.value)}
                                        rows={20}
                                        className="w-full flex-1 p-4 font-mono text-xs text-info bg-transparent focus:outline-none focus-visible:ring-2 focus-visible:ring-ice resize-none leading-relaxed selection:bg-ice/30"
                                        spellCheck={false}
                                    />
                                </div>
                            )}

                            {activeTab === 'files' && (
                                <div className="h-full overflow-y-auto pr-1">
                                    <p className="text-xs text-ink-muted mb-3">
                                        Everything the stack keeps on disk besides{' '}
                                        <code className="font-mono">docker-compose.yml</code> and{' '}
                                        <code className="font-mono">.env</code> - typically a{' '}
                                        <code className="font-mono">nginx.conf</code>, certificate
                                        bundles or seed scripts referenced by a bind mount. Writes
                                        join the same backup &amp; rollback transaction as the rest of
                                        the configuration, and removals only happen when you save.
                                    </p>
                                    {/* An unreadable config is not an empty file
                                        list; offering to edit one would invite
                                        writes against a stack nobody has read. */}
                                    {configUnreadable ? (
                                        <p className="rounded-lg border border-dashed border-border px-3 py-4 text-xs text-ink-muted">
                                            The configuration files could not be read because the
                                            stack configuration itself is unavailable. Restore access
                                            to <code className="font-mono">{stackName}</code>&apos;s
                                            directory on the host to list or edit them.
                                        </p>
                                    ) : (
                                        <StackFilesEditor
                                            drafts={fileDrafts}
                                            onChange={setFileDrafts}
                                            onLoad={loadStackFile}
                                            supported={filesSupported}
                                            readOnly={saving}
                                        />
                                    )}
                                </div>
                            )}

                            {activeTab === 'diff' && (
                                <div className="h-full overflow-y-auto space-y-4 pr-1">
                                    <div className="p-4 rounded-xl border border-border bg-canvas/60">
                                        <h3 className="text-sm font-semibold text-ink mb-3 flex items-center space-x-2">
                                            <ShieldCheckIcon className="w-4 h-4 text-healthy" />
                                            <span>Convergence Safety Guarantee</span>
                                        </h3>
                                        <p className="text-xs text-ink-muted leading-relaxed">
                                            Applying these changes will atomically write to host persistent storage (<code className="text-info">/var/lib/conman/stacks/{stackName}</code>) and execute declarative compose convergence. If docker compose reports a failure, the previous configuration is restored immediately from backup.
                                        </p>
                                    </div>

                                    {/* Diff Summary */}
                                    <div className="p-4 rounded-xl border border-border bg-canvas/60 space-y-3">
                                        <h4 className="text-xs font-bold text-ink-muted uppercase tracking-wider">Summary of Changes</h4>
                                        {!diffSummary.hasChanges ? (
                                            <p className="text-xs text-ink-muted italic">No configuration modifications detected.</p>
                                        ) : (
                                            <ul className="text-xs space-y-2">
                                                {diffSummary.composeModified && (
                                                    <li className="flex items-center space-x-2 text-warning">
                                                        <span className="font-mono font-bold">•</span>
                                                        <span>Manifest: <code>docker-compose.yml</code> was modified.</span>
                                                    </li>
                                                )}
                                                {diffSummary.added.map(k => (
                                                    <li key={k} className="flex items-center space-x-2 text-healthy font-mono">
                                                        <span>+</span>
                                                        <span>Added variable: <strong>{k}</strong></span>
                                                    </li>
                                                ))}
                                                {diffSummary.modified.map(m => (
                                                    <li key={m.key} className="flex items-center space-x-2 text-warning font-mono">
                                                        <span>~</span>
                                                        <span>Modified variable: <strong>{m.key}</strong></span>
                                                    </li>
                                                ))}
                                                {diffSummary.removed.map(k => (
                                                    <li key={k} className="flex items-center space-x-2 text-critical font-mono">
                                                        <span>-</span>
                                                        <span>Removed variable: <strong>{k}</strong></span>
                                                    </li>
                                                ))}
                                                {diffSummary.filesAdded > 0 && (
                                                    <li className="flex items-center space-x-2 text-healthy font-mono">
                                                        <span>+</span>
                                                        <span>
                                                            New configuration files:{' '}
                                                            <code>
                                                                {fileDrafts
                                                                    .filter(d => !d.markedForRemoval && !d.exists)
                                                                    .map(d => d.path || '(untitled)')
                                                                    .join(', ')}
                                                            </code>
                                                        </span>
                                                    </li>
                                                )}
                                                {diffSummary.filesTouched > 0 && (
                                                    <li className="flex items-center space-x-2 text-warning font-mono">
                                                        <span>~</span>
                                                        <span>
                                                            Modified configuration files:{' '}
                                                            <code>
                                                                {fileDrafts
                                                                    .filter(
                                                                        d =>
                                                                            !d.markedForRemoval &&
                                                                            d.exists &&
                                                                            isDraftDirty(d)
                                                                    )
                                                                    .map(d => d.path)
                                                                    .join(', ')}
                                                            </code>
                                                        </span>
                                                    </li>
                                                )}
                                                {diffSummary.filesRemoved > 0 && (
                                                    <li className="flex items-center space-x-2 text-critical font-mono">
                                                        <span>-</span>
                                                        <span>
                                                            Removed configuration files:{' '}
                                                            <code>
                                                                {fileDrafts
                                                                    .filter(d => d.markedForRemoval && d.exists)
                                                                    .map(d => d.path)
                                                                    .join(', ')}
                                                            </code>
                                                        </span>
                                                    </li>
                                                )}
                                            </ul>
                                        )}
                                    </div>

                                    {reconcileOutput && (
                                        <div className="p-4 rounded-xl border border-border bg-canvas font-mono text-xs text-ink-muted">
                                            <div className="text-[11px] font-bold text-ink-muted uppercase tracking-wider mb-2">Convergence Engine Logs</div>
                                            <pre className="whitespace-pre-wrap leading-relaxed max-h-48 overflow-y-auto">{reconcileOutput}</pre>
                                        </div>
                                    )}

                                    {errorMsg && (
                                        <div className="p-4 rounded-xl border border-critical/30 bg-critical/10 text-critical text-xs">
                                            <div className="flex items-center space-x-2 font-bold mb-1">
                                                <ExclamationTriangleIcon className="w-4 h-4 text-critical" />
                                                <span>Error during reconfiguration</span>
                                            </div>
                                            <pre className="whitespace-pre-wrap font-mono mt-2">{errorMsg}</pre>
                                        </div>
                                    )}
                                </div>
                            )}
                        </div>
                    )}
                </div>

                {/* Footer Controls */}
                <div className="flex items-center justify-between px-6 py-4 border-t border-border bg-canvas/40">
                    <div className="flex items-center space-x-2 text-xs text-ink-muted">
                        <CheckCircleIcon className="w-4 h-4 text-healthy" />
                        <span>Persists across <code className="text-ink-muted">docker restart</code> & host reboots</span>
                    </div>

                    <div className="flex items-center space-x-3">
                        <button
                            type="button"
                            onClick={onClose}
                            disabled={saving}
                            className="px-4 py-2 text-xs font-semibold text-ink-muted hover:text-ink bg-elevated hover:bg-border rounded-xl transition-colors"
                        >
                            Cancel
                        </button>

                        <button
                            type="button"
                            onClick={handleSaveAndReconcile}
                            disabled={saving || loading || !diffSummary.hasChanges || !deployCap.supported}
                            className={clsx(
                                "flex items-center space-x-2 px-5 py-2 text-xs font-bold rounded-xl transition-all shadow-lg",
                                !diffSummary.hasChanges || saving
                                    ? "bg-elevated text-ink-muted cursor-not-allowed"
                                    : "bg-copper hover:bg-copper-strong text-copper-on shadow-copper/30 hover:scale-[1.02] active:scale-[0.98]"
                            )}
                        >
                            {saving ? (
                                <>
                                    <ArrowPathIcon className="w-4 h-4 animate-spin text-copper-on" />
                                    <span>Converging Stack...</span>
                                </>
                            ) : (
                                <>
                                    <ShieldCheckIcon className="w-4 h-4" />
                                    <span>Save & Live Reconcile</span>
                                </>
                            )}
                        </button>
                    </div>
                </div>
            </div>
        </div>,
        document.body
    );
};
