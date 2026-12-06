import React, { useEffect, useState } from 'react';
import { ArrowPathIcon, DocumentTextIcon, ExclamationTriangleIcon } from '@heroicons/react/24/solid';
import api from '../../services/api';
import toast from 'react-hot-toast';
import { StackFilesEditor } from './StackFilesEditor';
import {
    buildStackFilesPayload,
    validateStackDrafts,
    type StackFileDraft,
    type StackFilePayloadEntry,
} from './stackFiles';

/**
 * "Deploy New Stack": compose + .env + any extra config file the stack needs.
 *
 * Extracted from pages/Stacks.tsx. The compose/.env pair is what ConMan could
 * always write, which meant a stack that bind mounts nginx.conf or a certs/
 * directory could not be created from the UI at all - the operator had to ssh
 * in and drop the file by hand, then watch Compose fail on a missing path.
 * Extra files ride along in the same request so the deploy is one transaction.
 */

interface DeployStackModalProps {
    isOpen: boolean;
    onClose: () => void;
    hostId: string;
    /** Refreshes the caller's stack list once the deploy is accepted. */
    onCreated?: () => void;
}

interface CreateStackBody {
    name: string;
    compose_content: string;
    env_content: string;
    extra_files?: StackFilePayloadEntry[];
    remove_files?: string[];
}

const DEFAULT_COMPOSE =
    'version: "3.8"\nservices:\n  web:\n    image: nginx:alpine\n    ports:\n      - "8080:80"';

/** A `volumes:` entry that bind mounts a path from the stack directory. */
const BIND_MOUNT_LINE = /^\s*-\s+["']?\.\//m;

/** Mirrors the agent's error surface: plain-text body first, then the message. */
const errorText = (err: unknown): string => {
    const data = (err as { response?: { data?: unknown } })?.response?.data;
    if (typeof data === 'string' && data.trim()) return data.trim();
    if (data && typeof data === 'object') {
        const msg = (data as { error?: unknown }).error;
        if (msg) return String(msg);
    }
    return (err as { message?: string })?.message || 'The request failed';
};

export const DeployStackModal: React.FC<DeployStackModalProps> = ({
    isOpen,
    onClose,
    hostId,
    onCreated,
}) => {
    const [name, setName] = useState('');
    const [compose, setCompose] = useState(DEFAULT_COMPOSE);
    const [env, setEnv] = useState('');
    const [files, setFiles] = useState<StackFileDraft[]>([]);
    const [submitting, setSubmitting] = useState(false);

    // Every open starts from a clean slate. Before this only the name was
    // cleared, so a cancelled deploy left its compose file, .env and files
    // behind, and the next "New Stack" quietly shipped them to a different app.
    useEffect(() => {
        if (!isOpen) return;
        setName('');
        setCompose(DEFAULT_COMPOSE);
        setEnv('');
        setFiles([]);
        setSubmitting(false);
    }, [isOpen]);

    if (!isOpen) return null;

    const handleCreate = async () => {
        if (!name) return toast.error('Name is required');
        if (!hostId) return;

        // Checked here rather than per row so a bad path stops the deploy
        // instead of being silently dropped by the payload builder.
        const filesError = validateStackDrafts(files);
        if (filesError) return toast.error(filesError);

        setSubmitting(true);
        try {
            const body: CreateStackBody = {
                name,
                compose_content: compose,
                env_content: env,
            };
            // Keys stay absent when there is nothing to send: an empty
            // `extra_files` on the agent reads as "remove everything else".
            const filesPayload = buildStackFilesPayload(files);
            if (filesPayload.extra_files || filesPayload.remove_files) {
                Object.assign(body, filesPayload);
            }

            await api.post(`/agents/${hostId}/stacks`, body);
            toast.success('Stack deploying...');
            onClose();
            onCreated?.();
        } catch (error) {
            toast.error(`Failed to create stack: ${errorText(error)}`);
        } finally {
            setSubmitting(false);
        }
    };

    // The exact mistake this feature exists to prevent: a compose file that
    // mounts ./something while nothing supplies that file. Warn, never block -
    // the path may legitimately be a host directory or a volume the operator
    // is about to create elsewhere.
    const missingBindSource = BIND_MOUNT_LINE.test(compose) && files.length === 0;

    return (
        <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-scrim/60 backdrop-blur-sm animate-fade-in">
            <div className="bg-surface rounded-2xl w-full max-w-4xl shadow-2xl border border-border flex flex-col max-h-[90vh]">
                <div className="p-5 border-b border-border flex justify-between items-center">
                    <div className="flex items-center gap-2.5">
                        <DocumentTextIcon className="w-5 h-5 text-info" />
                        <h2 className="text-lg font-bold text-ink">Deploy New Stack</h2>
                    </div>
                    <button
                        onClick={() => { if (!submitting) onClose(); }}
                        disabled={submitting}
                        aria-label={submitting ? 'Close (disabled while deploying)' : 'Close'}
                        title={submitting ? 'Wait for the deploy to finish or fail' : undefined}
                        className="text-ink-muted hover:text-ink text-sm p-1 rounded-md disabled:opacity-40 disabled:cursor-not-allowed"
                    >
                        ✕
                    </button>
                </div>
                <div className="p-5 overflow-y-auto flex-1 space-y-4">
                    <div>
                        <label
                            htmlFor="deploy-stack-name"
                            className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1"
                        >
                            Stack Name
                        </label>
                        <input
                            id="deploy-stack-name"
                            type="text"
                            value={name}
                            onChange={e => setName(e.target.value)}
                            className="w-full bg-elevated/80 border border-border rounded-lg px-3.5 py-2 text-sm text-ink outline-none focus:ring-2 focus:ring-ice font-mono"
                            placeholder="my-app"
                        />
                    </div>
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-4 h-full min-h-[360px]">
                        <div className="flex flex-col">
                            <label
                                htmlFor="deploy-stack-compose"
                                className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1"
                            >
                                docker-compose.yml
                            </label>
                            <textarea
                                id="deploy-stack-compose"
                                value={compose}
                                onChange={e => setCompose(e.target.value)}
                                spellCheck={false}
                                className="flex-1 w-full bg-canvas text-ink font-mono text-xs rounded-lg p-3.5 outline-none focus:ring-2 focus:ring-ice resize-none border border-border leading-relaxed"
                            />
                        </div>
                        <div className="flex flex-col">
                            <label
                                htmlFor="deploy-stack-env"
                                className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1"
                            >
                                .env (Environment Variables)
                            </label>
                            <textarea
                                id="deploy-stack-env"
                                value={env}
                                onChange={e => setEnv(e.target.value)}
                                spellCheck={false}
                                className="flex-1 w-full bg-canvas text-ink font-mono text-xs rounded-lg p-3.5 outline-none focus:ring-2 focus:ring-ice resize-none border border-border leading-relaxed"
                                placeholder={'PORT=8080\nNODE_ENV=production'}
                            />
                        </div>
                    </div>

                    <div>
                        <span className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1">
                            Configuration files
                        </span>
                        <p className="text-xs text-ink-muted mb-2">
                            Anything else the stack needs on disk besides{' '}
                            <code className="font-mono">docker-compose.yml</code> and{' '}
                            <code className="font-mono">.env</code>. These paths are what a bind
                            mount under <code className="font-mono">./</code> resolves to, so{' '}
                            <code className="font-mono">./nginx/nginx.conf</code> below needs a file
                            named <code className="font-mono">nginx/nginx.conf</code> here.
                        </p>
                        {/* No capability probe: nothing is deployed yet, so the
                            editor's `supported` default applies and the fields
                            are always editable. */}
                        <StackFilesEditor drafts={files} onChange={setFiles} />

                        {missingBindSource && (
                            <div className="mt-2 flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning">
                                <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" />
                                <span>
                                    This compose file bind mounts a path from the stack directory,
                                    but no configuration files are listed. Unless that path is a
                                    host directory or a volume, Compose will create it as an empty
                                    directory and the container will start without its config - add
                                    the mounted file above first.
                                </span>
                            </div>
                        )}
                    </div>
                </div>
                <div className="p-4 border-t border-border flex justify-end gap-2.5">
                    <button
                        onClick={onClose}
                        disabled={submitting}
                        className="px-4 py-2 text-xs font-medium text-ink-muted hover:bg-elevated dark:hover:bg-elevated rounded-lg transition-colors disabled:opacity-50"
                    >
                        Cancel
                    </button>
                    <button
                        onClick={handleCreate}
                        disabled={submitting}
                        className="px-5 py-2 bg-copper hover:bg-copper-strong text-copper-on rounded-lg text-xs font-semibold shadow-md shadow-copper/20 transition-all disabled:opacity-60 inline-flex items-center gap-2"
                    >
                        {submitting && <ArrowPathIcon className="w-3.5 h-3.5 animate-spin" />}
                        {submitting ? 'Deploying…' : 'Deploy Stack'}
                    </button>
                </div>
            </div>
        </div>
    );
};
