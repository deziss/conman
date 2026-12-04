import React, { Fragment, useState } from 'react';
import { Dialog, Transition } from '@headlessui/react';
import { 
    XMarkIcon, 
    LifebuoyIcon, 
    ClipboardDocumentCheckIcon, 
    ClipboardDocumentIcon,
    ArrowTopRightOnSquareIcon,
    ServerStackIcon
} from '@heroicons/react/24/outline';
import { APP_CONFIG } from '../../constants/app';
import { useHost } from '../../contexts/HostContext';
import { useLicense } from '../../contexts/LicenseContext';
import { toast } from 'react-hot-toast';

interface SupportModalProps {
    isOpen: boolean;
    onClose: () => void;
}

export const SupportModal: React.FC<SupportModalProps> = ({ isOpen, onClose }) => {
    const { currentHost, hosts } = useHost();
    const { license } = useLicense();
    const [copied, setCopied] = useState(false);

    const diagnostics = {
        app_version: APP_CONFIG.VERSION,
        build: APP_CONFIG.BUILD,
        license_tier: license?.tier || 'community',
        current_host: currentHost?.name || 'Local Host',
        current_host_id: currentHost?.id || 'default',
        host_count: hosts.length,
        docker_version: currentHost?.host_info?.docker_version || 'Docker 27+',
        os: currentHost?.host_info?.os || navigator.platform,
        browser: navigator.userAgent,
        timestamp: new Date().toISOString(),
    };

    const handleCopyDiagnostics = () => {
        const text = '```json\n' + JSON.stringify(diagnostics, null, 2) + '\n```';
        navigator.clipboard.writeText(text);
        setCopied(true);
        toast.success('System diagnostics copied to clipboard!');
        setTimeout(() => setCopied(false), 3000);
    };

    return (
        <Transition appear show={isOpen} as={Fragment}>
            <Dialog as="div" className="relative z-50" onClose={onClose}>
                <Transition.Child
                    as={Fragment}
                    enter="ease-out duration-200"
                    enterFrom="opacity-0"
                    enterTo="opacity-100"
                    leave="ease-in duration-150"
                    leaveFrom="opacity-100"
                    leaveTo="opacity-0"
                >
                    <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm" />
                </Transition.Child>

                <div className="fixed inset-0 overflow-y-auto">
                    <div className="flex min-h-full items-center justify-center p-4">
                        <Transition.Child
                            as={Fragment}
                            enter="ease-out duration-200"
                            enterFrom="opacity-0 scale-95"
                            enterTo="opacity-100 scale-100"
                            leave="ease-in duration-150"
                            leaveFrom="opacity-100 scale-100"
                            leaveTo="opacity-0 scale-95"
                        >
                            <Dialog.Panel className="w-full max-w-xl transform overflow-hidden rounded-2xl bg-surface p-6 border border-border shadow-2xl transition-all">
                                <div className="flex items-center justify-between pb-4 border-b border-border">
                                    <div className="flex items-center gap-2.5">
                                        <div className="p-2 rounded-xl bg-copper/10 text-copper">
                                            <LifebuoyIcon className="w-5 h-5" />
                                        </div>
                                        <div>
                                            <Dialog.Title as="h3" className="text-base font-semibold text-ink">
                                                Support & System Diagnostics
                                            </Dialog.Title>
                                            <p className="text-xs text-ink-muted">
                                                Get help, report issues, and view environment telemetry
                                            </p>
                                        </div>
                                    </div>
                                    <button
                                        onClick={onClose}
                                        className="p-1.5 text-ink-muted hover:text-ink rounded-lg"
                                    >
                                        <XMarkIcon className="w-5 h-5" />
                                    </button>
                                </div>

                                {/* Quick Links */}
                                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 my-4">
                                    <a
                                        href={APP_CONFIG.SUPPORT_URL}
                                        target="_blank"
                                        rel="noreferrer"
                                        className="flex items-center justify-between p-3 rounded-xl bg-elevated/40 hover:bg-elevated dark:hover:bg-elevated border border-border dark:border-white/5 transition-all group"
                                    >
                                        <div>
                                            <p className="text-xs font-semibold text-ink">GitHub Issue Tracker</p>
                                            <p className="text-[11px] text-ink-muted">Report a bug or crash</p>
                                        </div>
                                        <ArrowTopRightOnSquareIcon className="w-4 h-4 text-ink-muted group-hover:bg-copper-strong transition-colors" />
                                    </a>

                                    <a
                                        href={APP_CONFIG.COMMUNITY_URL}
                                        target="_blank"
                                        rel="noreferrer"
                                        className="flex items-center justify-between p-3 rounded-xl bg-elevated/40 hover:bg-elevated dark:hover:bg-elevated border border-border dark:border-white/5 transition-all group"
                                    >
                                        <div>
                                            <p className="text-xs font-semibold text-ink">Community Discussions</p>
                                            <p className="text-[11px] text-ink-muted">Ask questions & share ideas</p>
                                        </div>
                                        <ArrowTopRightOnSquareIcon className="w-4 h-4 text-ink-muted group-hover:bg-copper-strong transition-colors" />
                                    </a>
                                </div>

                                {/* System Diagnostics Box */}
                                <div className="space-y-2 mt-4">
                                    <div className="flex items-center justify-between">
                                        <div className="flex items-center gap-1.5 text-xs font-semibold text-ink">
                                            <ServerStackIcon className="w-4 h-4 text-ice" />
                                            <span>Telemetry Diagnostics</span>
                                        </div>
                                        <button
                                            onClick={handleCopyDiagnostics}
                                            className="inline-flex items-center gap-1 text-[11px] font-medium text-copper hover:underline"
                                        >
                                            {copied ? (
                                                <>
                                                    <ClipboardDocumentCheckIcon className="w-3.5 h-3.5 text-healthy" />
                                                    <span className="text-healthy font-semibold">Copied!</span>
                                                </>
                                            ) : (
                                                <>
                                                    <ClipboardDocumentIcon className="w-3.5 h-3.5" />
                                                    <span>Copy for Bug Report</span>
                                                </>
                                            )}
                                        </button>
                                    </div>

                                    <div className="bg-canvas rounded-xl p-3 text-[11px] font-mono text-ink-muted border border-border max-h-48 overflow-y-auto space-y-1">
                                        <p><span className="text-ice">App Version:</span> {diagnostics.app_version} ({diagnostics.build})</p>
                                        <p><span className="text-ice">License Tier:</span> {diagnostics.license_tier}</p>
                                        <p><span className="text-ice">Host Node:</span> {diagnostics.current_host} ({diagnostics.current_host_id})</p>
                                        <p><span className="text-ice">Docker Runtime:</span> {diagnostics.docker_version}</p>
                                        <p><span className="text-ice">OS / Platform:</span> {diagnostics.os}</p>
                                        <p><span className="text-ice">Total Hosts:</span> {diagnostics.host_count}</p>
                                    </div>
                                    <p className="text-[11px] text-ink-muted">
                                        Attaching these diagnostics helps the engineering team triage host issues faster.
                                    </p>
                                </div>

                                <div className="mt-6 pt-4 border-t border-border flex justify-end gap-2">
                                    <button
                                        onClick={onClose}
                                        className="px-4 py-2 text-xs font-medium text-ink hover:bg-elevated dark:hover:bg-elevated rounded-xl transition-colors"
                                    >
                                        Close
                                    </button>
                                </div>
                            </Dialog.Panel>
                        </Transition.Child>
                    </div>
                </div>
            </Dialog>
        </Transition>
    );
};
