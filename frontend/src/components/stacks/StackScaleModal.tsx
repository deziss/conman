import React, { useCallback, useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { XMarkIcon, ArrowPathIcon, ExclamationTriangleIcon } from '@heroicons/react/24/solid';
import toast from 'react-hot-toast';
import clsx from 'clsx';
import api, { getApiErrorMessage } from '../../services/api';
import { useHostCapability } from '../../lib/containerActions';

/**
 * Per-service replica control for a compose stack on an agent.
 *
 * Replica counts are derived from the host's containers: a container belongs to
 * a service when its compose project label is the stack and its service label is
 * the service. A service scaled to zero has no containers left, so it cannot be
 * listed here; it reappears on the next scale up.
 */

export const SCALE_MAX_REPLICAS = 100;

interface ContainerLabels {
    labels?: Record<string, string>;
}

interface ScaleStackModalProps {
    isOpen: boolean;
    onClose: () => void;
    hostId: string;
    stackName: string;
    onScaled?: () => void;
}

/** Count containers per compose service for one stack. */
export const countServiceReplicas = (containers: ContainerLabels[], stackName: string): Record<string, number> => {
    const counts: Record<string, number> = {};
    for (const c of containers) {
        const project = c.labels?.['com.docker.compose.project'];
        const service = c.labels?.['com.docker.compose.service'];
        if (project !== stackName || !service) continue;
        counts[service] = (counts[service] ?? 0) + 1;
    }
    return counts;
};

/** Validate a replica draft. Returns the number, or a message for the user. */
export const parseReplicas = (raw: string): { value: number } | { error: string } => {
    const trimmed = raw.trim();
    if (trimmed === '') return { error: 'Enter a number of replicas.' };
    if (!/^\d+$/.test(trimmed)) return { error: 'Replicas must be a whole number.' };
    const value = Number(trimmed);
    if (value > SCALE_MAX_REPLICAS) return { error: `At most ${SCALE_MAX_REPLICAS} replicas.` };
    return { value };
};

export const StackScaleModal: React.FC<ScaleStackModalProps> = ({ isOpen, onClose, hostId, stackName, onScaled }) => {
    const cap = useHostCapability(hostId, 'compose.scale');

    const [counts, setCounts] = useState<Record<string, number>>({});
    const [drafts, setDrafts] = useState<Record<string, string>>({});
    const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
    const [loading, setLoading] = useState(false);
    const [loadError, setLoadError] = useState<string | null>(null);
    const [busyService, setBusyService] = useState<string | null>(null);

    const loadCounts = useCallback(async () => {
        setLoading(true);
        setLoadError(null);
        try {
            const { data } = await api.get<ContainerLabels[]>(`/agents/${hostId}/containers`);
            const next = countServiceReplicas(Array.isArray(data) ? data : [], stackName);
            setCounts(next);
            setDrafts(Object.fromEntries(Object.entries(next).map(([svc, n]) => [svc, String(n)])));
        } catch (err) {
            setLoadError(getApiErrorMessage(err, 'Failed to load the stack containers.'));
        } finally {
            setLoading(false);
        }
    }, [hostId, stackName]);

    useEffect(() => {
        if (!isOpen) return;
        setRowErrors({});
        loadCounts();
    }, [isOpen, loadCounts]);

    useEffect(() => {
        if (!isOpen) return;
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape' && busyService === null) onClose();
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [isOpen, busyService, onClose]);

    if (!isOpen) return null;

    const services = Object.keys(counts).sort();

    const apply = async (service: string) => {
        const parsed = parseReplicas(drafts[service] ?? '');
        if ('error' in parsed) {
            setRowErrors(prev => ({ ...prev, [service]: parsed.error }));
            return;
        }
        setBusyService(service);
        setRowErrors(prev => {
            const next = { ...prev };
            delete next[service];
            return next;
        });
        try {
            const { data } = await api.post<{ service: string; replicas: number }>(
                `/agents/${hostId}/stacks/${encodeURIComponent(stackName)}/scale`,
                { service, replicas: parsed.value },
            );
            const replicas = typeof data?.replicas === 'number' ? data.replicas : parsed.value;
            toast.success(`${stackName}/${service} scaled to ${replicas}`);
            setDrafts(prev => ({ ...prev, [service]: String(replicas) }));
            onScaled?.();
            await loadCounts();
        } catch (err) {
            setRowErrors(prev => ({ ...prev, [service]: getApiErrorMessage(err, 'Scale failed.') }));
        } finally {
            setBusyService(null);
        }
    };

    return createPortal(
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" role="presentation">
            <div role="dialog" aria-modal="true" aria-labelledby="scale-stack-title" className="w-full max-w-lg rounded-2xl bg-surface border border-border shadow-xl">
                <div className="flex items-center justify-between p-4 border-b border-border">
                    <h2 id="scale-stack-title" className="text-sm font-semibold text-ink">
                        Scale services in {stackName}
                    </h2>
                    <button
                        type="button"
                        onClick={onClose}
                        disabled={busyService !== null}
                        aria-label="Close"
                        className="p-1 text-ink-muted hover:text-ink rounded-md disabled:opacity-40"
                    >
                        <XMarkIcon className="w-5 h-5" />
                    </button>
                </div>

                <div className="p-4 space-y-3">
                    {!cap.supported && (
                        <div className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                            <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" />
                            <span>{cap.reason ?? "Scaling is not supported by this host's runtime."}</span>
                        </div>
                    )}

                    {loading && services.length === 0 && (
                        <p className="text-xs text-ink-muted">Loading services...</p>
                    )}
                    {loadError && (
                        <p className="text-xs text-critical" role="alert">{loadError}</p>
                    )}
                    {!loading && !loadError && services.length === 0 && (
                        <p className="text-xs text-ink-muted">No running services found for this stack.</p>
                    )}

                    {services.map(service => {
                        const draft = drafts[service] ?? '';
                        const current = counts[service] ?? 0;
                        const busy = busyService === service;
                        const rowError = rowErrors[service];
                        const unchanged = draft.trim() === String(current);
                        return (
                            <div key={service} className="flex flex-col gap-1.5">
                                <div className="flex items-center gap-3">
                                    <span className="flex-1 min-w-0 truncate font-mono text-sm text-ink">{service}</span>
                                    <span className="text-xs text-ink-muted whitespace-nowrap">
                                        {current} {current === 1 ? 'replica' : 'replicas'}
                                    </span>
                                    <label className="sr-only" htmlFor={`scale-${service}`}>Replicas for {service}</label>
                                    <input
                                        id={`scale-${service}`}
                                        type="number"
                                        inputMode="numeric"
                                        min={0}
                                        max={SCALE_MAX_REPLICAS}
                                        step={1}
                                        value={draft}
                                        disabled={!cap.supported || busy}
                                        onChange={e => setDrafts(prev => ({ ...prev, [service]: e.target.value }))}
                                        className="w-20 rounded-md border border-border bg-canvas px-2 py-1 text-sm text-ink disabled:opacity-50"
                                    />
                                    <button
                                        type="button"
                                        onClick={() => apply(service)}
                                        disabled={!cap.supported || busy || unchanged}
                                        title={cap.supported ? undefined : cap.reason}
                                        className={clsx(
                                            'inline-flex items-center gap-1.5 px-3 py-1 rounded-md text-xs font-semibold',
                                            'bg-copper hover:bg-copper-strong text-copper-on disabled:opacity-50',
                                        )}
                                    >
                                        {busy && <ArrowPathIcon className="w-3.5 h-3.5 animate-spin" />}
                                        <span>Apply</span>
                                    </button>
                                </div>
                                {rowError && (
                                    <p className="text-xs text-critical" role="alert">{rowError}</p>
                                )}
                            </div>
                        );
                    })}
                </div>
            </div>
        </div>,
        document.body,
    );
};
