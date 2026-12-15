import { useState } from 'react';
import { ConfirmModal } from './ui/ConfirmModal';
import { CubeIcon } from '@heroicons/react/24/outline';
import toast from 'react-hot-toast';
import type { Host } from '../types/host';
import {
    canOfferContainerdInstall,
    streamContainerdSetup,
    type InstallProgress,
} from '../lib/containerdInstall';

/**
 * One-click containerd bootstrap for a host whose agent is running on bare
 * metal without a container runtime.
 *
 * Renders nothing unless the agent itself reports `can_install`, which is
 * fail-closed: unknown, container, already-installed, unsupported and
 * non-elevated hosts all render nothing.
 */
export const ContainerdInstallPanel = ({
    host,
    onInstalled,
}: {
    host: Host;
    onInstalled?: () => void | Promise<void>;
}) => {
    const [confirm, setConfirm] = useState(false);
    const [running, setRunning] = useState(false);
    const [lines, setLines] = useState<InstallProgress[]>([]);

    const status = host.host_info?.runtime_install;
    if (!canOfferContainerdInstall(status)) return null;

    const append = (line: InstallProgress) => setLines((prev) => [...prev, line]);

    const execute = async () => {
        setRunning(true);
        setLines([]);
        // Keep the dialog open for the whole run: the stream is the feedback.
        let failure: string | null = null;
        try {
            await streamContainerdSetup(host.id, append);
            toast.success(`containerd installed on ${host.name}`);
            await onInstalled?.();
        } catch (error: unknown) {
            const msg = error instanceof Error && error.message ? error.message : 'containerd install failed';
            failure = msg;
            append({ stage: 'setup', status: 'error', message: msg });
            toast.error(msg);
        } finally {
            setRunning(false);
        }
        if (failure) throw new Error(failure);
    };

    return (
        <div className="p-4 border-b border-border dark:border-white/5">
            <div className="flex items-center justify-between gap-4">
                <div>
                    <h4 className="text-sm font-semibold text-ink">Runtime</h4>
                    <p className="text-xs text-ink-muted mt-1">
                        This host is bare metal and has no containerd yet.
                        {status?.reason ? ` ${status.reason}` : ''}
                    </p>
                </div>
                <button
                    onClick={() => setConfirm(true)}
                    disabled={running}
                    className="shrink-0 inline-flex h-8 items-center gap-2 bg-copper hover:bg-copper-strong disabled:opacity-50 text-copper-on text-xs font-medium px-3.5 rounded-lg transition-colors"
                >
                    <CubeIcon className="w-4 h-4" />
                    Install containerd
                </button>
            </div>

            {lines.length > 0 && (
                <div className="mt-3 max-h-64 overflow-y-auto rounded border border-border dark:border-white/5 bg-elevated/50 p-3 font-mono text-xs space-y-1">
                    {lines.map((line, i) => (
                        <div
                            key={i}
                            className={
                                line.status === 'error'
                                    ? 'text-critical'
                                    : line.status === 'done'
                                        ? 'text-healthy'
                                        : 'text-ink-muted'
                            }
                        >
                            <span className="opacity-60">[{line.stage}]</span> {line.message}
                        </div>
                    ))}
                    {running && <div className="text-ink-muted animate-pulse">working...</div>}
                </div>
            )}

            <ConfirmModal
                isOpen={confirm}
                onClose={() => { if (!running) setConfirm(false); }}
                onConfirm={execute}
                title="Install containerd"
                message={`Install containerd on ${host.name}? The archive is downloaded from the official containerd GitHub releases and its SHA-256 checksum is verified before anything is written. This registers a system service and changes the machine PATH, so the agent needs administrator/root rights. On Windows the Windows Containers / Hyper-V feature may need enabling, which requires a reboot — conman never reboots a host for you.`}
                confirmText="Install"
                isDestructive={true}
                isLoading={running}
                loadingText="Installing..."
            />
        </div>
    );
};
