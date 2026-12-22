import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useParams } from 'react-router-dom';
import toast from 'react-hot-toast';
import clsx from 'clsx';
import {
    ArrowLeftIcon,
    ArrowPathIcon,
    CheckIcon,
    ClipboardDocumentIcon,
    CubeIcon,
    ShieldCheckIcon,
    TrashIcon,
} from '@heroicons/react/24/outline';
import api, { getApiErrorMessage } from '../services/api';
import { useHost } from '../contexts/HostContext';
import { useSettings } from '../contexts/SettingsContext';
import { useHostCapability } from '../lib/containerActions';
import { isConmanSystemImage } from '../utils/systemProtection';
import { safeExternalUrl } from '../lib/url';
import { buttonVariants, focusRing, sectionLabel } from '../lib/ui';
import { formatFileSize } from '../utils/format';
import { LoadingState } from '../components/ui/LoadingState';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import {
    imageRowMatchesId,
    normaliseImageRow,
    type ImageListRow,
} from '../lib/imageDetails';

/**
 * What the runtime actually publishes for one image.
 *
 * `GET /agents/{id}/images/{imageId}` proxies the agent inspect and returns a
 * Docker-shaped document, but in a containerd deployment only Id / RepoTags /
 * RepoDigests / Size come back non-empty: Architecture, Os and Config are empty,
 * GraphDriver.Data is null and RootFS is `{}`. So every field below is optional and
 * anything we cannot prove exists is reported as unavailable rather than rendered as
 * a blank cell or an invented value.
 */
interface ImageInspect {
    Id?: string;
    RepoTags?: string[] | null;
    RepoDigests?: string[] | null;
    Size?: number;
    VirtualSize?: number;
    Created?: number | string;
    Architecture?: string;
    Os?: string;
}

interface ContainerRow {
    id: string;
    name?: string;
    image?: string;
    image_id?: string;
    state?: string;
}

interface VulnerabilityItem {
    id?: string;
    vulnerability_id?: string;
    package?: string;
    pkg_name?: string;
    installed_version?: string;
    fixed_version?: string;
    severity?: string;
    title?: string;
    primary_url?: string;
}

interface VulnerabilityReport {
    scan_status?: string;
    critical_count?: number;
    high_count?: number;
    medium_count?: number;
    low_count?: number;
    total_count?: number;
    vulnerabilities?: VulnerabilityItem[];
    error_message?: string;
}

type SeverityFilter = 'ALL' | 'CRITICAL' | 'HIGH' | 'MEDIUM' | 'LOW';

const SEVERITIES = ['CRITICAL', 'HIGH', 'MEDIUM', 'LOW'] as const;
const SEVERITY_FILTERS: SeverityFilter[] = ['ALL', ...SEVERITIES];
const GO_ZERO_TIME = '0001-01-01T00:00:00';

/**
 * The inventory publishes `created` in Unix *seconds* (`CreatedAt.Unix()` in
 * agent/internal/runtime/containerd_inventory.go) while an inspect can return
 * milliseconds or an RFC3339 string. Same rule as utils/containerMapper.ts: small
 * numbers are seconds. A Go zero time or a 0 is "unknown", never 1970.
 */
const toDate = (value: unknown): Date | null => {
    if (typeof value === 'number') {
        if (!Number.isFinite(value) || value <= 0) return null;
        const date = new Date(value > 1e11 ? value : value * 1000);
        return Number.isNaN(date.getTime()) ? null : date;
    }
    if (typeof value === 'string' && value.trim()) {
        if (value.startsWith(GO_ZERO_TIME)) return null;
        const date = new Date(value);
        return Number.isNaN(date.getTime()) || date.getTime() <= 0 ? null : date;
    }
    return null;
};

const text = (value: unknown): string | null => {
    if (typeof value !== 'string') return null;
    const trimmed = value.trim();
    return trimmed ? trimmed : null;
};

const digestBody = (id: string): string => (id.startsWith('sha256:') ? id.slice(7) : id);

/** Splits `repo[:port]/name:tag` on the tag colon only. */
const splitReference = (reference: string): { repo: string; tag: string | null } => {
    const slash = reference.lastIndexOf('/');
    const colon = reference.lastIndexOf(':');
    if (colon > slash) return { repo: reference.slice(0, colon), tag: reference.slice(colon + 1) };
    return { repo: reference, tag: null };
};

/**
 * Clipboard without an unhandled rejection. `navigator.clipboard.writeText` rejects
 * with NotAllowedError whenever the document is not focused — which this page used to
 * surface as a console error — so failures fall back to a hidden textarea.
 */
const copyToClipboard = async (value: string): Promise<boolean> => {
    try {
        if (navigator.clipboard?.writeText) {
            await navigator.clipboard.writeText(value);
            return true;
        }
    } catch {
        /* the document may not be focused; use the legacy path below */
    }
    try {
        const scratch = document.createElement('textarea');
        scratch.value = value;
        scratch.setAttribute('readonly', '');
        scratch.style.position = 'fixed';
        scratch.style.top = '0';
        scratch.style.opacity = '0';
        document.body.appendChild(scratch);
        scratch.select();
        const copied = document.execCommand('copy');
        document.body.removeChild(scratch);
        return copied;
    } catch {
        return false;
    }
};

const Panel = ({
    title,
    titleId,
    description,
    action,
    children,
}: {
    title: string;
    titleId: string;
    description?: string;
    action?: React.ReactNode;
    children: React.ReactNode;
}) => (
    <section aria-labelledby={titleId} className="bg-surface border border-border rounded-ui p-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0">
                <h2 id={titleId} className={sectionLabel}>
                    {title}
                </h2>
                {description && <p className="text-xs text-ink-muted mt-1">{description}</p>}
            </div>
            {action}
        </div>
        <div className="mt-3">{children}</div>
    </section>
);

const Field = ({ label, children }: { label: string; children: React.ReactNode }) => (
    <div className="min-w-0">
        <dt className={sectionLabel}>{label}</dt>
        <dd className="mt-1 text-sm text-ink break-words">{children}</dd>
    </div>
);

/**
 * One colour per meaning. HIGH and MEDIUM deliberately differ: sharing `warning` made
 * one token carry two severities.
 */
const severityClasses = (severity: string): string => {
    switch (severity.toUpperCase()) {
        case 'CRITICAL':
            return 'bg-critical/10 text-critical border-critical/30';
        case 'HIGH':
            return 'bg-warning/10 text-warning border-warning/30';
        case 'MEDIUM':
            return 'bg-info/10 text-info border-info/30';
        case 'LOW':
            return 'bg-ice/10 text-ice border-ice/30';
        default:
            return 'bg-elevated text-ink-muted border-border';
    }
};

const countOf = (report: VulnerabilityReport, severity: string): number => {
    const value = (report as Record<string, unknown>)[`${severity.toLowerCase()}_count`];
    return typeof value === 'number' ? value : 0;
};

export const ImageDetailsPage = () => {
    const { id = '' } = useParams<{ id: string }>();
    const navigate = useNavigate();
    const { currentHost } = useHost();
    const { trivySecurityEnabled, updateSettings } = useSettings();
    const agentId = currentHost?.id ?? null;

    const [detail, setDetail] = useState<ImageInspect | null>(null);
    const [listRow, setListRow] = useState<ImageListRow | null>(null);
    const [containers, setContainers] = useState<ContainerRow[]>([]);
    const [scanReport, setScanReport] = useState<VulnerabilityReport | null>(null);
    const [scanMessage, setScanMessage] = useState<string | null>(null);
    const [loading, setLoading] = useState(true);
    const [refreshing, setRefreshing] = useState(false);
    const [fetchError, setFetchError] = useState<string | null>(null);
    const [notFound, setNotFound] = useState(false);
    const [isScanning, setIsScanning] = useState(false);
    const [removeOpen, setRemoveOpen] = useState(false);
    const [removing, setRemoving] = useState(false);
    const [severityFilter, setSeverityFilter] = useState<SeverityFilter>('ALL');
    const [searchQuery, setSearchQuery] = useState('');
    const [copiedKey, setCopiedKey] = useState<string | null>(null);
    const copyTimer = useRef<number | null>(null);

    const scanCap = useHostCapability(agentId, 'image.scan');
    const removeCap = useHostCapability(agentId, 'image.remove');

    useEffect(
        () => () => {
            if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
        },
        [],
    );

    const copyValue = useCallback(async (key: string, value: string, label: string) => {
        const copied = await copyToClipboard(value);
        if (!copied) {
            toast.error(`Could not copy the ${label}. Select it and copy it manually.`);
            return;
        }
        setCopiedKey(key);
        if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
        copyTimer.current = window.setTimeout(() => setCopiedKey(null), 2000);
    }, []);

    /**
     * Detail comes from the per-image inspect. The collection endpoint is a
     * supplementary source (it carries nothing the inspect lacks except a fallback
     * row when the inspect 404s) and never silently masks a hard failure.
     */
    const load = useCallback(
        async (mode: 'initial' | 'refresh') => {
            if (!agentId) {
                setLoading(false);
                setRefreshing(false);
                setDetail(null);
                setListRow(null);
                setFetchError(
                    'No host is selected. Image details are read from one containerd agent, so choose a host first.',
                );
                return;
            }
            if (mode === 'initial') setLoading(true);
            else setRefreshing(true);
            setFetchError(null);
            setNotFound(false);

            const encoded = encodeURIComponent(id);
            let inspect: ImageInspect | null = null;
            let failure: string | null = null;

            try {
                const res = await api.get(`/agents/${agentId}/images/${encoded}`);
                if (res.data && typeof res.data === 'object') inspect = res.data as ImageInspect;
            } catch (err) {
                const status = (err as { response?: { status?: number } })?.response?.status;
                if (status !== 404) {
                    failure = getApiErrorMessage(
                        err,
                        'The host could not return details for this image.',
                    );
                }
            }

            let row: ImageListRow | null = null;
            if (!failure) {
                try {
                    const res = await api.get(`/agents/${agentId}/images`);
                    const rows: ImageListRow[] = Array.isArray(res.data) ? res.data : [];
                    row = rows.find((candidate) => imageRowMatchesId(candidate, id)) ?? null;
                } catch {
                    row = null;
                }
            }

            if (failure) {
                setLoading(false);
                setRefreshing(false);
                setFetchError(failure);
                return;
            }

            if (!inspect && !row) {
                setLoading(false);
                setRefreshing(false);
                setDetail(null);
                setListRow(null);
                setNotFound(true);
                return;
            }

            setDetail(inspect);
            setListRow(row);

            try {
                const res = await api.get(`/agents/${agentId}/containers`);
                setContainers(Array.isArray(res.data) ? (res.data as ContainerRow[]) : []);
            } catch {
                setContainers([]);
            }

            setLoading(false);
            setRefreshing(false);
        },
        [agentId, id],
    );

    useEffect(() => {
        void load('initial');
    }, [load]);

    const image = useMemo<ImageInspect | null>(() => {
        if (detail) return detail;
        return listRow ? (normaliseImageRow(listRow) as ImageInspect) : null;
    }, [detail, listRow]);

    const loadVulnerabilities = useCallback(async () => {
        if (!agentId) return;
        try {
            const res = await api.get(
                `/agents/${agentId}/images/${encodeURIComponent(id)}/vulnerabilities`,
            );
            const report = res.data as VulnerabilityReport | null;
            if (report && (report.vulnerabilities || report.scan_status)) {
                setScanReport(report);
                setScanMessage(null);
                return;
            }
            setScanReport(null);
            setScanMessage('The scanner returned no report for this image.');
        } catch (err) {
            setScanReport(null);
            setScanMessage(
                getApiErrorMessage(
                    err,
                    'This runtime does not publish vulnerability reports for images, so no scan data exists.',
                ),
            );
        }
    }, [agentId, id]);

    useEffect(() => {
        if (!trivySecurityEnabled || !image) return;
        void loadVulnerabilities();
    }, [trivySecurityEnabled, image, loadVulnerabilities]);

    const handleTriggerScan = useCallback(async () => {
        if (!agentId) return;
        setIsScanning(true);
        setScanMessage(null);
        try {
            await api.post(`/agents/${agentId}/images/${encodeURIComponent(id)}/scan?force=true`);
            await loadVulnerabilities();
        } catch (err) {
            setScanReport(null);
            setScanMessage(
                getApiErrorMessage(
                    err,
                    'This runtime does not implement image scanning, so a scan could not be started.',
                ),
            );
        } finally {
            setIsScanning(false);
        }
    }, [agentId, id, loadVulnerabilities]);

    const handleRemove = useCallback(async () => {
        if (!agentId) return;
        setRemoving(true);
        try {
            await api.delete(`/agents/${agentId}/images/${encodeURIComponent(id)}`);
            toast.success('Image removal requested.');
            setRemoveOpen(false);
            navigate('/images');
        } catch (err) {
            toast.error(getApiErrorMessage(err, 'Failed to remove the image.'));
        } finally {
            setRemoving(false);
        }
    }, [agentId, id, navigate]);

    const idValue = text(image?.Id);
    const sizeValue =
        typeof detail?.Size === 'number' && detail.Size > 0
            ? detail.Size
            : typeof listRow?.size === 'number' && listRow.size > 0
                ? listRow.size
                : null;
    const createdDate = toDate(detail?.Created) ?? toDate(listRow?.created);

    const repoTags = useMemo(() => {
        const fromDetail = (detail?.RepoTags ?? []).filter((tag): tag is string => Boolean(tag));
        if (fromDetail.length) return fromDetail;
        return (listRow?.repo_tags ?? []).filter((tag): tag is string => Boolean(tag));
    }, [detail, listRow]);

    const repoDigests = useMemo(() => {
        const fromDetail = (detail?.RepoDigests ?? []).filter((d): d is string => Boolean(d));
        if (fromDetail.length) return fromDetail;
        return (listRow?.repo_digests ?? []).filter((d): d is string => Boolean(d));
    }, [detail, listRow]);

    const primaryTag = repoTags[0] ?? null;
    const { repo: repoName, tag: tagName } = splitReference(primaryTag ?? id);
    const statusText = typeof listRow?.status === 'string' ? (listRow.status as string) : null;

    const usingContainers = useMemo(() => {
        if (!image) return [];
        const imageId = text(image.Id);
        const tags = new Set(repoTags);
        return containers.filter((container) => {
            if (imageId && container.image_id) {
                const candidate = digestBody(container.image_id);
                if (candidate === digestBody(imageId)) return true;
            }
            return Boolean(container.image && tags.has(container.image));
        });
    }, [containers, image, repoTags]);

    const filteredVulnerabilities = useMemo(() => {
        const items = scanReport?.vulnerabilities ?? [];
        const query = searchQuery.trim().toLowerCase();
        return items.filter((vuln) => {
            if (
                severityFilter !== 'ALL' &&
                (vuln.severity ?? '').toUpperCase() !== severityFilter
            ) {
                return false;
            }
            if (!query) return true;
            const cveId = (vuln.vulnerability_id || vuln.id || '').toLowerCase();
            const pkg = (vuln.pkg_name || vuln.package || '').toLowerCase();
            const title = (vuln.title || '').toLowerCase();
            return cveId.includes(query) || pkg.includes(query) || title.includes(query);
        });
    }, [scanReport, severityFilter, searchQuery]);

    const copyButton = (key: string, value: string, label: string) => (
        <button
            type="button"
            aria-label={`Copy ${label}`}
            title={`Copy ${label}`}
            onClick={() => void copyValue(key, value, label)}
            className={clsx(
                buttonVariants({ variant: 'ghost', size: 'sm' }),
                'shrink-0 text-ink-muted hover:text-ink',
            )}
        >
            {copiedKey === key ? (
                <CheckIcon className="w-4 h-4 text-healthy" aria-hidden="true" />
            ) : (
                <ClipboardDocumentIcon className="w-4 h-4" aria-hidden="true" />
            )}
        </button>
    );

    if (loading) {
        return (
            <div className="max-w-7xl mx-auto">
                <LoadingState
                    type="images"
                    title="Loading image details"
                    description="Reading the image inspect and the host image inventory."
                />
            </div>
        );
    }

    if (fetchError && !image) {
        return (
            <div className="max-w-3xl mx-auto space-y-4 py-12">
                <h1 className="page-title text-ink">Image details unavailable</h1>
                <div
                    role="alert"
                    className="bg-surface border border-critical/30 rounded-ui p-5 space-y-4"
                >
                    <p className="text-sm text-ink">
                        Conman could not load{' '}
                        <span className="font-mono break-all">{id}</span> from{' '}
                        <span className="font-mono">{agentId ?? 'any host'}</span>.
                    </p>
                    <p className="text-sm text-ink-muted break-words">{fetchError}</p>
                    <div className="flex flex-wrap gap-3">
                        <button
                            type="button"
                            onClick={() => void load('initial')}
                            className={buttonVariants({ variant: 'primary', size: 'sm' })}
                        >
                            <ArrowPathIcon className="w-4 h-4 mr-2" aria-hidden="true" />
                            Try again
                        </button>
                        <button
                            type="button"
                            onClick={() => navigate('/images')}
                            className={buttonVariants({ variant: 'secondary', size: 'sm' })}
                        >
                            Back to images
                        </button>
                    </div>
                </div>
            </div>
        );
    }

    if (notFound || !image) {
        return (
            <div className="max-w-3xl mx-auto space-y-4 py-12">
                <h1 className="page-title text-ink">Image not found</h1>
                <div className="bg-surface border border-border rounded-ui p-5 space-y-4">
                    <p className="text-sm text-ink-muted break-all">
                        No image named <span className="font-mono text-ink">{id}</span> exists on{' '}
                        <span className="font-mono">{agentId ?? 'any host'}</span>. It may have been
                        removed, or it lives on a different host.
                    </p>
                    <div className="flex flex-wrap gap-3">
                        <button
                            type="button"
                            onClick={() => void load('initial')}
                            className={buttonVariants({ variant: 'secondary', size: 'sm' })}
                        >
                            <ArrowPathIcon className="w-4 h-4 mr-2" aria-hidden="true" />
                            Check again
                        </button>
                        <button
                            type="button"
                            onClick={() => navigate('/images')}
                            className={buttonVariants({ variant: 'primary', size: 'sm' })}
                        >
                            Back to images
                        </button>
                    </div>
                </div>
            </div>
        );
    }

    const isSystemImage = isConmanSystemImage(repoTags, idValue ?? '');
    const referenceCount = repoTags.length + repoDigests.length;

    return (
        <div className="max-w-7xl mx-auto space-y-4 pb-16">
            <div className="flex flex-wrap items-center justify-between gap-3">
                <button
                    type="button"
                    onClick={() => navigate('/images')}
                    className={clsx(
                        buttonVariants({ variant: 'ghost', size: 'sm' }),
                        'text-ink-muted hover:text-ink',
                    )}
                >
                    <ArrowLeftIcon className="w-4 h-4 mr-2" aria-hidden="true" />
                    Back to images
                </button>
                <div className="flex flex-wrap items-center gap-2">
                    <button
                        type="button"
                        onClick={() => void load('refresh')}
                        aria-busy={refreshing || undefined}
                        className={buttonVariants({ variant: 'secondary', size: 'sm' })}
                    >
                        <ArrowPathIcon
                            className={clsx('w-4 h-4 mr-2', refreshing && 'animate-spin')}
                            aria-hidden="true"
                        />
                        Refresh
                    </button>
                    <button
                        type="button"
                        onClick={() => void handleTriggerScan()}
                        disabled={isScanning || !scanCap.supported}
                        title={
                            scanCap.supported
                                ? 'Scan this image for vulnerabilities'
                                : (scanCap.reason ?? 'Scanning unavailable')
                        }
                        className={buttonVariants({ variant: 'secondary', size: 'sm' })}
                    >
                        <ShieldCheckIcon
                            className={clsx('w-4 h-4 mr-2', isScanning && 'animate-pulse')}
                            aria-hidden="true"
                        />
                        {isScanning ? 'Scanning' : scanReport ? 'Re-scan' : 'Scan'}
                    </button>
                    <button
                        type="button"
                        onClick={() => setRemoveOpen(true)}
                        disabled={isSystemImage || !removeCap.supported}
                        title={
                            isSystemImage
                                ? 'Protected Conman system image'
                                : (removeCap.reason ?? 'Remove this image')
                        }
                        className={buttonVariants({ variant: 'danger', size: 'sm' })}
                    >
                        <TrashIcon className="w-4 h-4 mr-2" aria-hidden="true" />
                        Remove
                    </button>
                </div>
            </div>

            <header className="bg-surface border border-border rounded-ui p-5">
                <div className="flex items-start gap-4 min-w-0">
                    <span className="p-2 rounded-ui bg-elevated text-ice shrink-0">
                        <CubeIcon className="w-6 h-6" aria-hidden="true" />
                    </span>
                    <div className="min-w-0">
                        <div className="flex flex-wrap items-center gap-2">
                            <h1 className="page-title font-mono text-ink break-all">{repoName}</h1>
                            {tagName && (
                                <span className="px-2 py-0.5 rounded-ui border border-border bg-elevated text-xs font-medium text-ink num">
                                    {tagName}
                                </span>
                            )}
                            {!primaryTag && (
                                <span className="text-xs text-ink-muted">no repository tag</span>
                            )}
                            {listRow && !detail && (
                                <span className="text-xs text-ink-muted">
                                    from the image inventory
                                </span>
                            )}
                        </div>
                        <p className="mt-2 text-xs text-ink-muted">
                            Host <span className="font-mono text-ink">{agentId}</span>
                            {statusText && (
                                <>
                                    {' · '}
                                    <span className="num">{statusText}</span>
                                </>
                            )}
                        </p>
                    </div>
                </div>
            </header>

            <Panel
                title="Image summary"
                titleId="section-summary"
                description="Only fields this runtime actually reports are listed."
            >
                <dl className="grid grid-cols-1 md:grid-cols-2 gap-x-6 gap-y-3">
                    <Field label="Digest">
                        {idValue ? (
                            <div className="flex items-start gap-2">
                                <code className="flex-1 font-mono text-xs num break-all">
                                    {idValue}
                                </code>
                                {copyButton('id', idValue, 'image digest')}
                            </div>
                        ) : (
                            <span className="text-ink-muted">Not reported by this runtime</span>
                        )}
                    </Field>
                    <Field label="Size">
                        {sizeValue !== null ? (
                            <span className="num">
                                {formatFileSize(sizeValue)}
                                <span className="text-ink-muted">
                                    {' '}
                                    ({sizeValue.toLocaleString('en-US')} bytes)
                                </span>
                            </span>
                        ) : (
                            <span className="text-ink-muted">Not reported by this runtime</span>
                        )}
                    </Field>
                    <Field label="Created">
                        {createdDate ? (
                            <span className="num">{createdDate.toLocaleString()}</span>
                        ) : (
                            <span className="text-ink-muted">
                                Not reported by this runtime — the agent publishes no image creation
                                time.
                            </span>
                        )}
                    </Field>
                    <Field label="Containers using this image">
                        <span className="num">{usingContainers.length}</span>
                        {usingContainers.length > 0 && (
                            <a
                                href="#section-containers"
                                className={clsx(focusRing, 'ml-2 rounded-ui text-xs text-ice hover:text-ice-strong')}
                            >
                                View
                            </a>
                        )}
                    </Field>
                </dl>
            </Panel>

            <Panel
                title="Repository references"
                titleId="section-references"
                description="Tags and digests this image is known by on this host."
            >
                {referenceCount === 0 ? (
                    <p className="text-sm text-ink-muted">
                        This image carries no repository tags or digests, so it is addressable only by
                        digest (a dangling image).
                    </p>
                ) : (
                    <table className="w-full text-sm">
                        <caption className="pb-2 text-left text-xs text-ink-muted">
                            Every reference that resolves to this image.
                        </caption>
                        <thead>
                            <tr className="bg-elevated">
                                <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                    Kind
                                </th>
                                <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                    Reference
                                </th>
                                <th scope="col" className="px-2 py-2">
                                    <span className="sr-only">Copy reference</span>
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {repoTags.map((tag) => (
                                <tr key={`tag-${tag}`} className="border-t border-border">
                                    <th
                                        scope="row"
                                        className="px-2 py-2 text-left text-xs font-medium text-ink-muted"
                                    >
                                        Tag
                                    </th>
                                    <td className="px-2 py-2 font-mono text-xs break-all">{tag}</td>
                                    <td className="px-2 py-2 text-right">
                                        {copyButton(`tag-${tag}`, tag, 'repository tag')}
                                    </td>
                                </tr>
                            ))}
                            {repoDigests.map((reference) => (
                                <tr key={`digest-${reference}`} className="border-t border-border">
                                    <th
                                        scope="row"
                                        className="px-2 py-2 text-left text-xs font-medium text-ink-muted"
                                    >
                                        Digest
                                    </th>
                                    <td className="px-2 py-2 font-mono text-xs break-all">
                                        {reference}
                                    </td>
                                    <td className="px-2 py-2 text-right">
                                        {copyButton(`digest-${reference}`, reference, 'repository digest')}
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                )}
            </Panel>

            <Panel
                title="Containers using this image"
                titleId="section-containers"
                description="Derived from the host container list."
            >
                {usingContainers.length === 0 ? (
                    <p className="text-sm text-ink-muted">
                        No container on this host references this image, so it can be removed without
                        affecting a running workload.
                    </p>
                ) : (
                    <table className="w-full text-sm">
                        <caption className="pb-2 text-left text-xs text-ink-muted">
                            Containers whose image resolves to this image.
                        </caption>
                        <thead>
                            <tr className="bg-elevated">
                                <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                    Container
                                </th>
                                <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                    State
                                </th>
                                <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                    Image reference
                                </th>
                            </tr>
                        </thead>
                        <tbody>
                            {usingContainers.map((container) => (
                                <tr key={container.id} className="border-t border-border">
                                    <th scope="row" className="px-2 py-2 text-left font-normal">
                                        <button
                                            type="button"
                                            onClick={() =>
                                                navigate(`/containers/${encodeURIComponent(container.id)}`)
                                            }
                                            className={clsx(
                                                focusRing,
                                                'rounded-ui text-ice hover:text-ice-strong',
                                            )}
                                        >
                                            {text(container.name) ?? container.id}
                                        </button>
                                    </th>
                                    <td className="px-2 py-2 text-ink-muted">
                                        {text(container.state) ?? '—'}
                                    </td>
                                    <td className="px-2 py-2 font-mono text-xs text-ink-muted break-all">
                                        {text(container.image) ?? '—'}
                                    </td>
                                </tr>
                            ))}
                        </tbody>
                    </table>
                )}
            </Panel>

            <Panel
                title="Vulnerabilities"
                titleId="section-vulnerabilities"
                description="Trivy reports are optional; this runtime may not implement them."
                action={
                    trivySecurityEnabled ? undefined : (
                        <button
                            type="button"
                            onClick={() => {
                                updateSettings({ trivySecurityEnabled: true });
                                toast('Vulnerability reporting enabled.');
                            }}
                            className={buttonVariants({ variant: 'secondary', size: 'sm' })}
                        >
                            Enable reporting
                        </button>
                    )
                }
            >
                {!trivySecurityEnabled ? (
                    <p className="text-sm text-ink-muted">
                        Vulnerability reporting is disabled in settings, so Conman is not querying a
                        scanner for this image.
                    </p>
                ) : scanMessage ? (
                    <p role="status" className="text-sm text-ink-muted break-words">
                        {scanMessage}
                    </p>
                ) : !scanReport ? (
                    <p role="status" className="text-sm text-ink-muted">
                        {isScanning
                            ? 'Scan requested. Waiting for a report'
                            : 'No scan report is available for this image yet.'}
                    </p>
                ) : (
                    <div className="space-y-3">
                        <div
                            role="status"
                            aria-live="polite"
                            className="flex flex-wrap items-center gap-2 text-xs"
                        >
                            {SEVERITIES.map((severity) => (
                                <span
                                    key={severity}
                                    className={clsx(
                                        'num rounded-ui border px-2 py-0.5',
                                        severityClasses(severity),
                                    )}
                                >
                                    {severity.charAt(0) + severity.slice(1).toLowerCase()}{' '}
                                    {countOf(scanReport, severity)}
                                </span>
                            ))}
                            <span className="num rounded-ui border border-border bg-elevated px-2 py-0.5 text-ink">
                                Total {scanReport.total_count ?? 0}
                            </span>
                        </div>

                        <div className="flex flex-wrap items-center gap-2">
                            <div
                                role="group"
                                aria-label="Filter vulnerabilities by severity"
                                className="flex flex-wrap items-center gap-1"
                            >
                                {SEVERITY_FILTERS.map((severity) => (
                                    <button
                                        key={severity}
                                        type="button"
                                        aria-pressed={severityFilter === severity}
                                        onClick={() => setSeverityFilter(severity)}
                                        className={clsx(
                                            buttonVariants({ variant: 'ghost', size: 'sm' }),
                                            'border border-border',
                                            severityFilter === severity
                                                ? 'bg-elevated text-ink'
                                                : 'text-ink-muted hover:text-ink',
                                        )}
                                    >
                                        {severity}
                                    </button>
                                ))}
                            </div>
                            <label className="ml-auto flex items-center gap-2">
                                <span className={sectionLabel}>Search</span>
                                <input
                                    type="search"
                                    value={searchQuery}
                                    onChange={(event) => setSearchQuery(event.target.value)}
                                    placeholder="CVE or package"
                                    className={clsx(
                                        focusRing,
                                        'rounded-ui w-44 border border-border bg-elevated px-2 py-1 text-sm text-ink',
                                    )}
                                />
                            </label>
                        </div>

                        {filteredVulnerabilities.length === 0 ? (
                            <p className="text-sm text-ink-muted">
                                No findings match the current filter.
                            </p>
                        ) : (
                            <table className="w-full text-sm">
                                <caption className="pb-2 text-left text-xs text-ink-muted">
                                    Findings reported for this image.
                                </caption>
                                <thead>
                                    <tr className="bg-elevated">
                                        <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                            Severity
                                        </th>
                                        <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                            Advisory
                                        </th>
                                        <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                            Package
                                        </th>
                                        <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                            Installed
                                        </th>
                                        <th scope="col" className={clsx(sectionLabel, 'px-2 py-2 text-left')}>
                                            Fixed in
                                        </th>
                                    </tr>
                                </thead>
                                <tbody>
                                    {filteredVulnerabilities.map((vuln, index) => {
                                        const cveId =
                                            text(vuln.vulnerability_id) ?? text(vuln.id) ?? '—';
                                        const advisoryUrl = safeExternalUrl(vuln.primary_url ?? '');
                                        const rowKey = `${cveId}-${vuln.pkg_name ?? 'pkg'}-${index}`;
                                        return (
                                            <tr key={rowKey} className="border-t border-border align-top">
                                                <td className="px-2 py-2">
                                                    <span
                                                        className={clsx(
                                                            'rounded-ui border px-2 py-0.5 text-xs',
                                                            severityClasses(vuln.severity ?? ''),
                                                        )}
                                                    >
                                                        {text(vuln.severity) ?? 'Unknown'}
                                                    </span>
                                                </td>
                                                <td className="px-2 py-2">
                                                    {advisoryUrl ? (
                                                        <a
                                                            href={advisoryUrl}
                                                            target="_blank"
                                                            rel="noreferrer noopener"
                                                            className={clsx(
                                                                focusRing,
                                                                'rounded-ui text-ice hover:text-ice-strong',
                                                            )}
                                                        >
                                                            <span className="font-mono text-xs">
                                                                {cveId}
                                                            </span>
                                                            <span className="sr-only">
                                                                {' '}
                                                                (opens the advisory in a new tab)
                                                            </span>
                                                        </a>
                                                    ) : (
                                                        <span className="font-mono text-xs">{cveId}</span>
                                                    )}
                                                    {text(vuln.title) && (
                                                        <p className="mt-1 text-xs text-ink-muted">
                                                            {vuln.title}
                                                        </p>
                                                    )}
                                                </td>
                                                <td className="px-2 py-2 font-mono text-xs">
                                                    {text(vuln.pkg_name) ?? text(vuln.package) ?? '—'}
                                                </td>
                                                <td className="num px-2 py-2 font-mono text-xs">
                                                    {text(vuln.installed_version) ?? '—'}
                                                </td>
                                                <td className="num px-2 py-2 font-mono text-xs">
                                                    {text(vuln.fixed_version) ?? 'None available'}
                                                </td>
                                            </tr>
                                        );
                                    })}
                                </tbody>
                            </table>
                        )}
                    </div>
                )}
            </Panel>

            <Panel
                title="Not reported by this runtime"
                titleId="section-unavailable"
                description="The containerd inventory publishes id, tags, digests and size only."
            >
                <ul className="grid grid-cols-1 gap-x-6 gap-y-2 text-sm text-ink-muted md:grid-cols-2">
                    <li>
                        <span className="text-ink">Architecture</span> and{' '}
                        <span className="text-ink">operating system</span> — the inspect returns empty
                        strings for both.
                    </li>
                    <li>
                        <span className="text-ink">Configuration</span> (entrypoint, command,
                        environment, labels) — the inspect returns a null config.
                    </li>
                    <li>
                        <span className="text-ink">Layers and root filesystem</span> — no graph driver
                        data is published.
                    </li>
                    <li>
                        <span className="text-ink">Parent image, author and build version</span> — not
                        tracked by containerd.
                    </li>
                </ul>
            </Panel>

            <ConfirmModal
                isOpen={removeOpen}
                onClose={() => setRemoveOpen(false)}
                onConfirm={handleRemove}
                title="Remove image"
                message={`Remove ${primaryTag ?? id} from ${agentId}? Containers still using it will not be able to restart.`}
                confirmText="Remove image"
                loadingText="Removing"
                isDestructive
                isLoading={removing}
            />
        </div>
    );
};

export default ImageDetailsPage;
