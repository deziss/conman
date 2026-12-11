import { isConmanSystemImage } from '../utils/systemProtection';
import { safeExternalUrl } from '../lib/url';
import React, { useEffect, useState, useMemo } from 'react';
import { useParams, useNavigate } from 'react-router-dom';
import api, { getApiErrorMessage } from '../services/api';
import { useHost } from '../contexts/HostContext';
import { useSettings } from '../contexts/SettingsContext';
import {
    CubeIcon,
    ArrowLeftIcon,
    TrashIcon,
    ClockIcon,
    HashtagIcon,
    CommandLineIcon,
    ServerIcon,
    CpuChipIcon,
    TagIcon,
    InformationCircleIcon,
    ShieldCheckIcon,
    ShieldExclamationIcon,
    ExclamationTriangleIcon,
    ArrowPathIcon,
    MagnifyingGlassIcon,
    ArrowTopRightOnSquareIcon,
    ChevronDownIcon,
    ChevronUpIcon,
    CheckCircleIcon,
    FunnelIcon
} from '@heroicons/react/24/outline';
import toast from 'react-hot-toast';
import { useHostCapability } from '../lib/containerActions';
import clsx from 'clsx';
import { ConfirmModal } from '../components/ui/ConfirmModal';

interface VulnerabilityItem {
    id?: string;
    vulnerability_id?: string;
    package?: string;
    pkg_name?: string;
    installed_version: string;
    fixed_version: string;
    severity: string;
    title: string;
    description: string;
    primary_url: string;
    score?: number;
}

interface VulnerabilityReport {
    id: number;
    created_at: string;
    updated_at: string;
    image_id: string;
    image_tag: string;
    scan_status: string;
    scanner: string;
    critical_count: number;
    high_count: number;
    medium_count: number;
    low_count: number;
    total_count: number;
    vulnerabilities: VulnerabilityItem[];
    error_message?: string;
}

// Reusable Glass Card Component
const GlassCard = ({ children, className }: { children: React.ReactNode; className?: string }) => (
    <div className={clsx(
        "bg-surface/70 dark:bg-surface/5 backdrop-blur-lg border border-border rounded-xl overflow-hidden shadow-xl",
        className
    )}>
        {children}
    </div>
);

// Info Item Component
const InfoItem = ({ icon: Icon, label, value, subValue }: { icon: any, label: string, value: string, subValue?: string }) => (
    <div className="flex items-start space-x-3 p-4 rounded-lg bg-elevated dark:bg-black/20 border border-border dark:border-white/5">
        <div className="p-2 rounded-full bg-warning/10 text-warning">
            <Icon className="w-5 h-5" />
        </div>
        <div className="min-w-0 flex-1">
            <p className="text-xs font-medium text-ink-muted uppercase tracking-wider">{label}</p>
            <p className="text-sm font-semibold text-ink mt-0.5 truncate" title={value}>{value}</p>
            {subValue && <p className="text-xs text-ink-muted mt-1">{subValue}</p>}
        </div>
    </div>
);

// Badge Component
const Badge = ({ children, className }: { children: React.ReactNode, className?: string }) => (
    <span className={clsx(
        "px-2.5 py-0.5 rounded-full text-xs font-medium border",
        className || "bg-elevated text-ink border-border"
    )}>
        {children}
    </span>
);

export const ImageDetailsPage = () => {
    const { id } = useParams();
    const navigate = useNavigate();
    const { currentHost } = useHost();
    const scanCap = useHostCapability(currentHost?.id, 'image.scan');
    const removeCap = useHostCapability(currentHost?.id, 'image.remove');
    const { trivySecurityEnabled, trivySeverityThreshold, updateSettings } = useSettings();
    const [image, setImage] = useState<any>(null);
    const [loading, setLoading] = useState(true);
    const [fetchError, setFetchError] = useState<string | null>(null);
    const [showConfirm, setShowConfirm] = useState(false);
    const [isRemoving, setIsRemoving] = useState(false);

    // Security Scanner State
    const [scanReport, setScanReport] = useState<VulnerabilityReport | null>(null);
    const [isScanning, setIsScanning] = useState(false);
    const [loadingReport, setLoadingReport] = useState(false);
    const [severityFilter, setSeverityFilter] = useState<'ALL' | 'CRITICAL' | 'HIGH' | 'MEDIUM' | 'LOW'>(
        () => trivySeverityThreshold || 'ALL'
    );
    const [searchQuery, setSearchQuery] = useState('');
    const [expandedCves, setExpandedCves] = useState<Record<string, boolean>>({});

    useEffect(() => {
        const fetchImage = async () => {
            if (!id) {
                // Nothing to ask; without this the early return skips the
                // `finally` and the page spins forever.
                setLoading(false);
                return;
            }
            setLoading(true);
            setFetchError(null);
            try {
                let res;
                try {
                    if (currentHost?.id) {
                        res = await api.get(`/agents/${currentHost.id}/images/${encodeURIComponent(id)}`);
                    } else {
                        res = await api.get(`/docker/images/${encodeURIComponent(id)}`);
                    }
                } catch (err: any) {
                    // A 501 is the agent saying the action is unsupported; the legacy /docker route is not a fallback for that.
                    if (err?.isUnsupported) throw err;
                    res = await api.get(`/docker/images/${encodeURIComponent(id)}`);
                }
                setImage(res.data);

                // Check for existing vulnerability report only if Trivy scanning is enabled
                if (trivySecurityEnabled) {
                    const primaryTag = res.data.RepoTags && res.data.RepoTags.length > 0 ? res.data.RepoTags[0] : '';
                    fetchVulnerabilityReport(id, primaryTag);
                }
            } catch (error: any) {
                console.error("Failed to fetch image details", error);
                const msg = error.response?.data?.error || error.message || "Failed to load image details";
                setFetchError(msg);
                toast.error(`Failed to load image details: ${msg}`);
            } finally {
                setLoading(false);
            }
        };
        fetchImage();
    }, [id, currentHost, trivySecurityEnabled]);

    const fetchVulnerabilityReport = async (imageId: string, imageTag?: string) => {
        setLoadingReport(true);
        try {
            let res;
            try {
                if (currentHost?.id) {
                    res = await api.get(`/agents/${currentHost.id}/images/${encodeURIComponent(imageId)}/vulnerabilities`, {
                        params: imageTag ? { image: imageTag } : undefined
                    });
                } else {
                    res = await api.get(`/docker/images/${encodeURIComponent(imageId)}/vulnerabilities`, {
                        params: imageTag ? { image: imageTag } : undefined
                    });
                }
            } catch (err: any) {
                if (err?.isUnsupported) throw err;
                res = await api.get(`/docker/images/${encodeURIComponent(imageId)}/vulnerabilities`, {
                    params: imageTag ? { image: imageTag } : undefined
                });
            }
            setScanReport(res.data);
        } catch (error: any) {
            // If 404, simply no scan has been run yet
            if (error.response?.status !== 404) {
                console.warn("Failed to check vulnerability report:", error);
            }
        } finally {
            setLoadingReport(false);
        }
    };

    const handleTriggerScan = async (force = false) => {
        if (!image || !id) return;
        if (!trivySecurityEnabled) {
            updateSettings({ trivySecurityEnabled: true });
            toast.success("Enabled Trivy Security Scanner in Settings");
        }
        if (!scanCap.supported) {
            toast.error(scanCap.reason ?? 'Vulnerability scanning is not supported by this host');
            return;
        }
        setIsScanning(true);
        const primaryTag = image.RepoTags && image.RepoTags.length > 0 ? image.RepoTags[0] : id;
        
        try {
            const url = currentHost?.id 
                ? `/agents/${currentHost.id}/images/${encodeURIComponent(id)}/scan`
                : `/docker/images/${encodeURIComponent(id)}/scan`;
            
            let data;
            try {
                const res = await api.post(url, null, {
                    params: { image: primaryTag, force: force ? 'true' : 'false' },
                    timeout: 120000 // Trivy scan can take a bit on first run
                });
                data = res.data;
            } catch (e: any) {
                if (e?.isUnsupported) throw e;
                const res = await api.post(`/docker/images/${encodeURIComponent(id)}/scan`, null, {
                    params: { image: primaryTag, force: force ? 'true' : 'false' },
                    timeout: 120000
                });
                data = res.data;
            }
            setScanReport(data);
            if (data.total_count === 0) {
                toast.success("Security scan clean! Zero vulnerabilities found.");
            } else {
                toast.success(`Scan complete: ${data.total_count} vulnerabilities detected (${data.critical_count} critical)`);
            }
        } catch (error: any) {
            const msg = getApiErrorMessage(error, "Scan failed");
            toast.error(`Security scan failed: ${msg}`);
        } finally {
            setIsScanning(false);
        }
    };

    const toggleCveExpansion = (cveId: string) => {
        setExpandedCves(prev => ({ ...prev, [cveId]: !prev[cveId] }));
    };

    const handleRemove = () => {
        setShowConfirm(true);
    };

    const executeRemove = async () => {
        if (!id) return;
        if (!removeCap.supported) {
            toast.error(removeCap.reason ?? 'Image removal is not supported by this host');
            setShowConfirm(false);
            return;
        }
        setIsRemoving(true);
        try {
            if (currentHost?.id) {
                await api.delete(`/agents/${currentHost.id}/images/${encodeURIComponent(id)}`);
            } else {
                await api.delete(`/docker/images/${encodeURIComponent(id)}`);
            }
            toast.success("Image removed successfully");
            navigate('/images');
        } catch (error: any) {
            toast.error(error.response?.data?.error || "Failed to remove image");
        } finally {
            setIsRemoving(false);
            setShowConfirm(false);
        }
    };

    const formatSize = (bytes: number) => {
        if (bytes === 0) return '0 B';
        const k = 1024;
        const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.floor(Math.log(bytes) / Math.log(k));
        return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i];
    };

    // Filtered vulnerabilities
    const filteredVulnerabilities = useMemo(() => {
        if (!scanReport?.vulnerabilities) return [];
        return scanReport.vulnerabilities.filter(vuln => {
            if (severityFilter !== 'ALL' && vuln.severity.toUpperCase() !== severityFilter) {
                return false;
            }
            if (searchQuery.trim()) {
                const q = searchQuery.toLowerCase();
                const cveId = vuln.vulnerability_id || vuln.id || '';
                const pkgName = vuln.pkg_name || vuln.package || '';
                const matchId = cveId.toLowerCase().includes(q);
                const matchPkg = pkgName.toLowerCase().includes(q);
                const matchTitle = (vuln.title || '').toLowerCase().includes(q);
                if (!matchId && !matchPkg && !matchTitle) return false;
            }
            return true;
        });
    }, [scanReport, severityFilter, searchQuery]);

    if (loading) {
        return (
            <div className="flex flex-col items-center justify-center min-h-[350px] text-ink-muted gap-3">
                <div className="w-8 h-8 border-2 border-ice/20 border-t-ice rounded-full animate-spin" />
                <span className="text-sm animate-pulse">Loading image specifications and security profile...</span>
            </div>
        );
    }

    if (fetchError && !image) {
        return (
            <div className="p-8 max-w-xl mx-auto text-center space-y-4 my-12">
                <div className="p-4 rounded-2xl bg-critical/10 text-critical w-16 h-16 mx-auto flex items-center justify-center ring-1 ring-critical/20">
                    <ExclamationTriangleIcon className="w-8 h-8" />
                </div>
                <h2 className="text-xl font-bold text-ink">Failed to Load Image Details</h2>
                <p className="text-sm text-ink-muted leading-relaxed">{fetchError}</p>
                <div className="flex items-center justify-center gap-3 pt-2">
                    <button
                        onClick={() => navigate('/images')}
                        className="px-4 py-2 bg-elevated hover:bg-border rounded-xl text-sm font-medium text-ink transition-colors"
                    >
                        Back to Images
                    </button>
                    <button
                        onClick={() => window.location.reload()}
                        className="px-4 py-2 bg-copper hover:bg-copper-strong text-on-accent rounded-xl text-sm font-medium shadow-md shadow-copper/20 transition-all"
                    >
                        Retry Request
                    </button>
                </div>
            </div>
        );
    }

    if (!image) return null;

    // Derived Data
    const repoTags = image.RepoTags || [];
    const primaryTag = repoTags.length > 0 ? repoTags[0] : '<none>:<none>';
    const shortId = image.Id.replace('sha256:', '').substring(0, 12);
    const createdDate = new Date(image.Created).toLocaleString();
    const envVars = image.Config?.Env || [];
    const [repo, tag] = primaryTag.includes(':') ? primaryTag.split(':') : [primaryTag, 'latest'];

    const getSeverityBadgeClass = (severity: string) => {
        switch (severity.toUpperCase()) {
            case 'CRITICAL':
                return 'bg-critical/10 text-critical border-critical/30';
            case 'HIGH':
                return 'bg-warning/10 text-warning border-warning/30';
            case 'MEDIUM':
                return 'bg-warning/10 text-warning border-warning/30';
            case 'LOW':
                return 'bg-ice/10 text-ice border-ice/30';
            default:
                return 'bg-elevated/10 text-ink-muted border-border/30';
        }
    };

    return (
        <div className="max-w-7xl mx-auto space-y-6 pb-20">
            {/* Navigation & Actions */}
            <div className="flex items-center justify-between">
                <button 
                    onClick={() => navigate('/images')}
                    className="flex items-center text-ink-muted hover:text-ink transition-colors"
                >
                    <ArrowLeftIcon className="w-5 h-5 mr-2" />
                    Back to Images
                </button>
                <div className="flex items-center space-x-3">
                     <span className="text-xs text-ink-muted font-mono">{image.Id.substring(0, 19)}...</span>
                     <button
                        onClick={() => handleTriggerScan(true)}
                        disabled={isScanning || !scanCap.supported}
                        className={clsx(
                            "flex items-center space-x-2 px-3 py-1.5 rounded-lg text-sm font-medium transition-all shadow-sm border",
                            isScanning
                                ? "bg-ice/20 text-ice border-ice/30 cursor-wait"
                                : "bg-ice hover:bg-ice-strong text-on-accent border-ice/30 hover:shadow-ice/20"
                        )}
                     >
                        <ArrowPathIcon className={clsx("w-4 h-4", isScanning && "animate-spin")} />
                        <span>{isScanning ? "Scanning Trivy..." : scanReport ? "Re-scan Security" : "Scan Vulnerabilities"}</span>
                     </button>
                     <button 
                        onClick={handleRemove}
                        disabled={isConmanSystemImage(image.RepoTags, image.Id) || !removeCap.supported}
                        className={clsx(
                            "flex items-center space-x-2 px-3 py-1.5 rounded-lg text-sm font-medium transition-colors border",
                            isConmanSystemImage(image.RepoTags, image.Id)
                                ? "bg-elevated dark:bg-surface/5 text-ink-muted border-border dark:border-white/5 cursor-not-allowed"
                                : "bg-critical/10 text-critical border-critical/30 dark:border-critical/20 hover:bg-critical/20"
                        )}
                        title={isConmanSystemImage(image.RepoTags, image.Id) ? "Protected system image" : "Remove Image"}
                     >
                        <TrashIcon className="w-4 h-4" />
                        <span>Remove</span>
                     </button>
                </div>
            </div>

            {/* Hero Header */}
            <div className="relative overflow-hidden rounded-2xl bg-gradient-to-r from-warning/10 via-warning/5 to-critical/10 p-8 border border-warning/20 dark:border-warning/10 backdrop-blur-xl">
                 <div className="flex flex-col md:flex-row items-start md:items-center justify-between gap-6 relative z-10">
                    <div className="flex items-center space-x-5">
                        <div className="p-4 rounded-xl bg-warning text-on-accent shadow-lg shadow-warning/30">
                            <CubeIcon className="w-10 h-10" />
                        </div>
                        <div>
                            <div className="flex items-center space-x-3">
                                <h1 className="text-2xl font-bold text-ink font-mono tracking-tight">
                                    {repo}
                                </h1>
                                <Badge className="bg-warning/10 text-warning border-warning/30 dark:border-warning/20">
                                    {tag}
                                </Badge>
                                {scanReport && (
                                    <Badge className={clsx(
                                        scanReport.critical_count > 0 
                                            ? "bg-critical/10 text-critical border-critical/30"
                                            : scanReport.high_count > 0
                                                ? "bg-warning/10 text-warning border-warning/30"
                                                : "bg-healthy/10 text-healthy border-healthy/30"
                                    )}>
                                        {scanReport.critical_count > 0 
                                            ? `${scanReport.critical_count} Critical CVEs`
                                            : scanReport.total_count > 0 
                                                ? `${scanReport.total_count} CVEs`
                                                : "Zero CVEs"}
                                    </Badge>
                                )}
                            </div>
                            <div className="flex items-center space-x-4 mt-2 text-sm text-ink-muted">
                                <span>ID: <code className="text-ink">{shortId}</code></span>
                                <span>•</span>
                                <span>Size: {formatSize(image.Size)}</span>
                                <span>•</span>
                                <span>Created: {createdDate}</span>
                            </div>
                        </div>
                    </div>
                 </div>
            </div>

            {/* VULNERABILITY SECURITY SCANNER CARD */}
            <GlassCard className="p-6 border-ice/20">
                <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-4 pb-6 border-b border-border">
                    <div className="flex items-center space-x-3">
                        <div className="p-2 rounded-xl bg-ice/10 text-ice">
                            <ShieldCheckIcon className="w-6 h-6" />
                        </div>
                        <div>
                            <div className="flex items-center space-x-2">
                                <h3 className="text-lg font-semibold text-ink">Security Vulnerability Scan</h3>
                                <span className="text-[10px] uppercase font-bold tracking-wider px-2 py-0.5 rounded bg-ice/10 text-ice border border-ice/20">
                                    Trivy Core
                                </span>
                            </div>
                            <p className="text-xs text-ink-muted mt-0.5">
                                Automated CVE vulnerability discovery across OS packages and application dependencies
                            </p>
                        </div>
                    </div>

                    <div className="flex items-center space-x-3">
                        {scanReport && (
                            <div className="text-right mr-2 hidden sm:block">
                                <p className="text-[11px] text-ink-muted uppercase tracking-wider">Last Scanned</p>
                                <p className="text-xs font-medium text-ink">
                                    {new Date(scanReport.updated_at).toLocaleString()}
                                </p>
                            </div>
                        )}
                        <button
                            onClick={() => handleTriggerScan(true)}
                            disabled={isScanning || !scanCap.supported}
                            className={clsx(
                                "flex items-center space-x-2 px-3.5 py-2 rounded-lg text-sm font-medium transition-all shadow-sm border",
                                isScanning
                                    ? "bg-elevated dark:bg-surface/5 text-ink-muted border-border cursor-wait"
                                    : "bg-copper hover:bg-copper-strong text-on-accent border-transparent hover:shadow-copper/25"
                            )}
                        >
                            <ArrowPathIcon className={clsx("w-4 h-4", isScanning && "animate-spin")} />
                            <span>{isScanning ? "Scanning with Trivy..." : scanReport ? "Run Re-Scan" : "Scan Image Now"}</span>
                        </button>
                    </div>
                </div>

                {/* Body State: Scanning In Progress */}
                {isScanning && (
                    <div className="py-12 flex flex-col items-center justify-center text-center">
                        <div className="relative">
                            <div className="w-16 h-16 rounded-full border-4 border-ice/20 border-t-ice animate-spin" />
                            <ShieldCheckIcon className="w-8 h-8 text-ice absolute top-1/2 left-1/2 -translate-x-1/2 -translate-y-1/2" />
                        </div>
                        <h4 className="text-base font-medium text-ink mt-4">Analyzing Image Layers & CVE Signatures</h4>
                        <p className="text-sm text-ink-muted mt-1 max-w-md">
                            Running Trivy scanner against container filesystem and matching installed binaries with the Aqua Security vulnerability database.
                        </p>
                    </div>
                )}

                {/* Body State: Trivy Disabled in Settings */}
                {!isScanning && !trivySecurityEnabled && (
                    <div className="py-10 flex flex-col items-center justify-center text-center px-4">
                        <div className="p-4 rounded-2xl bg-elevated dark:bg-surface/5 text-ink-muted mb-4 ring-1 ring-border dark:ring-white/10">
                            <ShieldCheckIcon className="w-10 h-10 text-ink-muted" />
                        </div>
                        <h4 className="text-base font-semibold text-ink">Trivy Security Scanning is Disabled</h4>
                        <p className="text-sm text-ink-muted mt-1.5 max-w-lg mb-6 leading-relaxed">
                            Image vulnerability analysis is turned off by default to minimize host memory and network overhead. You can enable it in Settings or activate it now to inspect CVEs for this image.
                        </p>
                        <div className="flex items-center gap-3">
                            <button
                                onClick={() => handleTriggerScan(false)}
                                className="flex items-center space-x-2 px-4 py-2.5 rounded-xl text-sm font-medium bg-copper hover:bg-copper-strong text-on-accent transition-all shadow-lg shadow-copper/20"
                            >
                                <ShieldCheckIcon className="w-4 h-4" />
                                <span>Enable & Run Scan</span>
                            </button>
                            <button
                                onClick={() => navigate('/settings')}
                                className="px-4 py-2.5 rounded-xl text-sm font-medium bg-elevated dark:bg-surface/5 hover:bg-border dark:hover:bg-surface/10 text-ink transition-colors border border-border"
                            >
                                Configure in Settings
                            </button>
                        </div>
                    </div>
                )}

                {/* Body State: Reading an existing report. Distinct from
                    "No Security Scan Found": this is a GET that can take a while
                    on a large image, and while it runs none of the other body
                    states render, which left the whole panel blank — indistinguishable
                    from a scanner that is switched off. */}
                {!isScanning && trivySecurityEnabled && !scanReport && loadingReport && (
                    <div className="py-12 flex flex-col items-center justify-center text-center" role="status">
                        <div className="w-12 h-12 rounded-full border-4 border-ice/20 border-t-ice animate-spin" />
                        <h4 className="text-base font-medium text-ink mt-4">Loading Security Report</h4>
                        <p className="text-sm text-ink-muted mt-1 max-w-md">
                            Reading the stored Trivy results for this image.
                        </p>
                    </div>
                )}

                {/* Body State: No Scan Report Yet (When enabled) */}
                {!isScanning && trivySecurityEnabled && !scanReport && !loadingReport && (
                    <div className="py-10 flex flex-col items-center justify-center text-center">
                        <div className="p-4 rounded-full bg-elevated dark:bg-surface/5 text-ink-muted mb-4">
                            <ShieldExclamationIcon className="w-10 h-10" />
                        </div>
                        <h4 className="text-base font-semibold text-ink">No Security Scan Found</h4>
                        <p className="text-sm text-ink-muted mt-1 max-w-md mb-6">
                            This image hasn't been scanned for security vulnerabilities yet. Trigger a Trivy scan to audit CVEs, package versions, and security advisories.
                        </p>
                        <button
                            onClick={() => handleTriggerScan(false)}
                            className="flex items-center space-x-2 px-4 py-2 rounded-lg text-sm font-medium bg-copper hover:bg-copper-strong text-on-accent transition-all shadow-md hover:shadow-copper/25"
                        >
                            <ShieldCheckIcon className="w-5 h-5" />
                            <span>Run Initial Security Scan</span>
                        </button>
                    </div>
                )}

                {/* Body State: Report Loaded */}
                {!isScanning && scanReport && (
                    <div className="space-y-6 pt-6">
                        {/* Summary Metrics Bar */}
                        <div className="grid grid-cols-2 sm:grid-cols-5 gap-3">
                            <div 
                                onClick={() => setSeverityFilter('CRITICAL')}
                                className={clsx(
                                    "p-4 rounded-xl border cursor-pointer transition-all flex flex-col justify-between",
                                    severityFilter === 'CRITICAL' 
                                        ? "bg-critical/15 border-critical shadow-md shadow-critical/10" 
                                        : "bg-elevated/50 dark:bg-black/20 border-border dark:border-white/5 hover:border-critical/50"
                                )}
                            >
                                <span className="text-xs font-bold uppercase tracking-wider text-critical">Critical</span>
                                <span className="text-2xl font-bold font-mono text-ink mt-2">{scanReport.critical_count}</span>
                            </div>

                            <div 
                                onClick={() => setSeverityFilter('HIGH')}
                                className={clsx(
                                    "p-4 rounded-xl border cursor-pointer transition-all flex flex-col justify-between",
                                    severityFilter === 'HIGH' 
                                        ? "bg-warning/15 border-warning shadow-md shadow-warning/30" 
                                        : "bg-elevated/50 dark:bg-black/20 border-border dark:border-white/5 hover:border-warning/50"
                                )}
                            >
                                <span className="text-xs font-bold uppercase tracking-wider text-warning">High</span>
                                <span className="text-2xl font-bold font-mono text-ink mt-2">{scanReport.high_count}</span>
                            </div>

                            <div 
                                onClick={() => setSeverityFilter('MEDIUM')}
                                className={clsx(
                                    "p-4 rounded-xl border cursor-pointer transition-all flex flex-col justify-between",
                                    severityFilter === 'MEDIUM' 
                                        ? "bg-warning/15 border-warning shadow-md shadow-warning/10" 
                                        : "bg-elevated/50 dark:bg-black/20 border-border dark:border-white/5 hover:border-warning/50"
                                )}
                            >
                                <span className="text-xs font-bold uppercase tracking-wider text-warning">Medium</span>
                                <span className="text-2xl font-bold font-mono text-ink mt-2">{scanReport.medium_count}</span>
                            </div>

                            <div 
                                onClick={() => setSeverityFilter('LOW')}
                                className={clsx(
                                    "p-4 rounded-xl border cursor-pointer transition-all flex flex-col justify-between",
                                    severityFilter === 'LOW' 
                                        ? "bg-ice/15 border-ice shadow-md shadow-ice/10" 
                                        : "bg-elevated/50 dark:bg-black/20 border-border dark:border-white/5 hover:border-ice/50"
                                )}
                            >
                                <span className="text-xs font-bold uppercase tracking-wider text-ice">Low</span>
                                <span className="text-2xl font-bold font-mono text-ink mt-2">{scanReport.low_count}</span>
                            </div>

                            <div 
                                onClick={() => setSeverityFilter('ALL')}
                                className={clsx(
                                    "p-4 rounded-xl border cursor-pointer transition-all flex flex-col justify-between col-span-2 sm:col-span-1",
                                    severityFilter === 'ALL' 
                                        ? "bg-info/15 border-info shadow-md shadow-info/10" 
                                        : "bg-elevated/50 dark:bg-black/20 border-border dark:border-white/5 hover:border-info/50"
                                )}
                            >
                                <span className="text-xs font-bold uppercase tracking-wider text-info">Total CVEs</span>
                                <span className="text-2xl font-bold font-mono text-ink mt-2">{scanReport.total_count}</span>
                            </div>
                        </div>

                        {/* Search and Filters */}
                        <div className="flex flex-col sm:flex-row items-stretch sm:items-center justify-between gap-3">
                            <div className="relative flex-1">
                                <MagnifyingGlassIcon className="w-4 h-4 text-ink-muted absolute left-3.5 top-1/2 -translate-y-1/2" />
                                <input
                                    type="text"
                                    placeholder="Search CVE ID, package name, or vulnerability title..."
                                    value={searchQuery}
                                    onChange={(e) => setSearchQuery(e.target.value)}
                                    className="w-full pl-10 pr-4 py-2 text-sm rounded-lg bg-elevated dark:bg-black/20 border border-border text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                                />
                            </div>

                            <div className="flex items-center space-x-2">
                                <FunnelIcon className="w-4 h-4 text-ink-muted" />
                                <span className="text-xs text-ink-muted">Filter:</span>
                                <div className="flex flex-wrap gap-1">
                                    {(['ALL', 'CRITICAL', 'HIGH', 'MEDIUM', 'LOW'] as const).map(sev => (
                                        <button
                                            key={sev}
                                            onClick={() => setSeverityFilter(sev)}
                                            className={clsx(
                                                "px-2.5 py-1 text-xs font-medium rounded-md transition-all",
                                                severityFilter === sev
                                                    ? "bg-ice text-on-accent shadow-sm"
                                                    : "bg-elevated dark:bg-surface/5 text-ink-muted hover:bg-border dark:hover:bg-surface/10"
                                            )}
                                        >
                                            {sev}
                                        </button>
                                    ))}
                                </div>
                            </div>
                        </div>

                        {/* Zero Vulnerabilities Clean State */}
                        {scanReport.total_count === 0 && (
                            <div className="py-8 flex flex-col items-center justify-center text-center rounded-xl bg-healthy/5 border border-healthy/20">
                                <CheckCircleIcon className="w-12 h-12 text-healthy mb-2" />
                                <h4 className="text-base font-semibold text-ink">Zero Vulnerabilities Detected</h4>
                                <p className="text-sm text-ink-muted mt-1 max-w-md">
                                    Trivy inspected this container image and found no known CVEs. Image is clean and hardened.
                                </p>
                            </div>
                        )}

                        {/* Vulnerability Items List */}
                        {scanReport.total_count > 0 && filteredVulnerabilities.length === 0 && (
                            <div className="py-8 text-center text-sm text-ink-muted italic">
                                No vulnerabilities match your current filter and search query.
                            </div>
                        )}

                        {filteredVulnerabilities.length > 0 && (
                            <div className="space-y-3">
                                {filteredVulnerabilities.map((vuln) => {
                                    const cveId = vuln.vulnerability_id || vuln.id || '';
                                    const pkgName = vuln.pkg_name || vuln.package || '';
                                    const isExpanded = expandedCves[cveId];
                                    // Advisory URLs come from scanner output (untrusted): only allow http(s).
                                    const primaryUrl = vuln.primary_url ? safeExternalUrl(vuln.primary_url) : undefined;
                                    return (
                                        <div
                                            key={cveId + pkgName}
                                            className="rounded-xl border border-border bg-elevated/50 dark:bg-black/20 overflow-hidden transition-all hover:border-border-strong dark:hover:border-white/20"
                                        >
                                            <div
                                                onClick={() => toggleCveExpansion(cveId)}
                                                className="p-4 flex flex-col md:flex-row items-start md:items-center justify-between gap-3 cursor-pointer select-none"
                                            >
                                                <div className="flex items-center space-x-3 min-w-0">
                                                    <span className={clsx(
                                                        "px-2.5 py-0.5 rounded text-xs font-bold uppercase tracking-wider border",
                                                        getSeverityBadgeClass(vuln.severity)
                                                    )}>
                                                        {vuln.severity}
                                                    </span>

                                                    <span className="font-mono text-sm font-semibold text-ink">
                                                        {cveId}
                                                    </span>

                                                    <span className="text-sm text-ink-muted font-mono truncate">
                                                        <span className="font-semibold text-ink">{pkgName}</span>
                                                        <span className="text-ink-muted ml-1.5 text-xs">v{vuln.installed_version}</span>
                                                    </span>
                                                </div>

                                                <div className="flex items-center space-x-4 ml-auto md:ml-0">
                                                    {vuln.fixed_version && (
                                                        <span className="text-xs text-healthy font-mono bg-healthy/10 px-2 py-0.5 rounded border border-healthy/20">
                                                            Fix: {vuln.fixed_version}
                                                        </span>
                                                    )}

                                                    {primaryUrl && (
                                                        <a
                                                            href={primaryUrl}
                                                            target="_blank"
                                                            rel="noopener noreferrer"
                                                            onClick={(e) => e.stopPropagation()}
                                                            className="text-ice rounded-md p-1 hover:bg-ice/10 transition-colors"
                                                            title="Open CVE Advisory"
                                                        >
                                                            <ArrowTopRightOnSquareIcon className="w-4 h-4" />
                                                        </a>
                                                    )}

                                                    <button className="text-ink-muted hover:text-ink">
                                                        {isExpanded ? (
                                                            <ChevronUpIcon className="w-4 h-4" />
                                                        ) : (
                                                            <ChevronDownIcon className="w-4 h-4" />
                                                        )}
                                                    </button>
                                                </div>
                                            </div>

                                            {/* Expandable Advisory & Description */}
                                            {isExpanded && (
                                                <div className="px-4 pb-4 pt-2 border-t border-border/50 dark:border-white/5 space-y-2 bg-surface/40 dark:bg-surface/[0.02]">
                                                    {vuln.title && (
                                                        <p className="text-xs font-semibold text-ink">
                                                            {vuln.title}
                                                        </p>
                                                    )}
                                                    {vuln.description && (
                                                        <p className="text-xs text-ink-muted leading-relaxed">
                                                            {vuln.description}
                                                        </p>
                                                    )}
                                                    {primaryUrl && (
                                                        <div className="pt-1">
                                                            <a
                                                                href={primaryUrl}
                                                                target="_blank"
                                                                rel="noopener noreferrer"
                                                                className="inline-flex items-center text-xs text-ice hover:underline font-mono"
                                                            >
                                                                <span>{primaryUrl}</span>
                                                                <ArrowTopRightOnSquareIcon className="w-3 h-3 ml-1" />
                                                            </a>
                                                        </div>
                                                    )}
                                                </div>
                                            )}
                                        </div>
                                    );
                                })}
                            </div>
                        )}
                    </div>
                )}
            </GlassCard>

            {/* Info Grid */}
            <GlassCard className="p-6">
                 <div className="flex items-center space-x-2 mb-6">
                    <InformationCircleIcon className="w-5 h-5 text-warning" />
                    <h3 className="text-lg font-medium text-ink">Image Details</h3>
                 </div>
                 
                 <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
                    <InfoItem icon={HashtagIcon} label="Full ID" value={image.Id.replace('sha256:', '')} />
                    <InfoItem icon={ServerIcon} label="Size" value={formatSize(image.Size)} subValue={`${image.Size.toLocaleString()} bytes`} />
                    <InfoItem icon={ClockIcon} label="Created" value={createdDate} />
                    <InfoItem icon={CpuChipIcon} label="Architecture" value={image.Architecture} />
                    <InfoItem icon={CommandLineIcon} label="OS" value={image.Os} />
                    <InfoItem icon={InformationCircleIcon} label="Docker Version" value={image.DockerVersion || 'N/A'} />
                 </div>
            </GlassCard>

             {/* Tags Section */}
             {repoTags.length > 0 && (
                <GlassCard className="p-6">
                    <div className="flex items-center space-x-2 mb-6">
                        <TagIcon className="w-5 h-5 text-copper" />
                        <h3 className="text-lg font-medium text-ink">Tags</h3>
                        <span className="text-xs bg-elevated dark:bg-surface/10 text-ink-muted px-2 py-0.5 rounded-full">{repoTags.length}</span>
                    </div>
                    <div className="flex flex-wrap gap-2">
                        {repoTags.map((t: string) => (
                            <span key={t} className="px-3 py-1.5 rounded-md bg-elevated text-ink border border-border font-mono text-sm">
                                {t}
                            </span>
                        ))}
                    </div>
                </GlassCard>
            )}

            {/* Config / Working Dir */}
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
                <GlassCard className="p-6">
                     <div className="flex items-center space-x-2 mb-6">
                        <CommandLineIcon className="w-5 h-5 text-info" />
                        <h3 className="text-lg font-medium text-ink">Container Config</h3>
                    </div>
                    <div className="space-y-4">
                        <div className="flex justify-between p-3 rounded bg-elevated dark:bg-black/20 border border-border dark:border-white/5">
                            <span className="text-ink-muted text-sm">Working Dir</span>
                            <span className="text-ink font-mono text-sm">{image.Config?.WorkingDir || '/'}</span>
                        </div>
                        <div className="flex justify-between p-3 rounded bg-elevated dark:bg-black/20 border border-border dark:border-white/5">
                            <span className="text-ink-muted text-sm">User</span>
                            <span className="text-ink font-mono text-sm">{image.Config?.User || 'root (default)'}</span>
                        </div>
                         <div className="flex justify-between p-3 rounded bg-elevated dark:bg-black/20 border border-border dark:border-white/5">
                            <span className="text-ink-muted text-sm">Entrypoint</span>
                            <span className="text-ink font-mono text-sm truncate max-w-[200px]" title={String(image.Config?.Entrypoint)}>
                                {image.Config?.Entrypoint ? JSON.stringify(image.Config.Entrypoint) : 'null'}
                            </span>
                        </div>
                         <div className="flex justify-between p-3 rounded bg-elevated dark:bg-black/20 border border-border dark:border-white/5">
                            <span className="text-ink-muted text-sm">Cmd</span>
                            <span className="text-ink font-mono text-sm truncate max-w-[200px]" title={String(image.Config?.Cmd)}>
                                {image.Config?.Cmd ? JSON.stringify(image.Config.Cmd) : 'null'}
                            </span>
                        </div>
                    </div>
                </GlassCard>

                 {/* Exposed Ports */}
                 <GlassCard className="p-6">
                     <div className="flex items-center space-x-2 mb-6">
                        <ServerIcon className="w-5 h-5 text-healthy" />
                        <h3 className="text-lg font-medium text-ink">Exposed Ports</h3>
                    </div>
                    {image.Config?.ExposedPorts ? (
                        <div className="flex flex-wrap gap-2">
                             {Object.keys(image.Config.ExposedPorts).map(port => (
                                <Badge key={port} className="bg-healthy/10 text-healthy border-healthy/30 dark:border-healthy/20 px-3 py-1">
                                    {port}
                                </Badge>
                             ))}
                        </div>
                    ) : (
                        <p className="text-ink-muted text-sm italic">No exposed ports defined.</p>
                    )}
                </GlassCard>
            </div>

            {/* Environment Variables */}
            <GlassCard className="p-6">
                <div className="flex items-center space-x-2 mb-6">
                    <CubeIcon className="w-5 h-5 text-copper" />
                    <h3 className="text-lg font-medium text-ink">Environment Variables</h3>
                </div>
                {envVars.length > 0 ? (
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
                        {envVars.map((env: string, i: number) => {
                            const [key, ...rest] = env.split('=');
                            const val = rest.join('=');
                            return (
                                <div key={i} className="flex flex-col p-3 rounded bg-elevated dark:bg-black/20 border border-border dark:border-white/5 overflow-hidden">
                                    <span className="text-xs text-ink-muted font-mono mb-1">{key}</span>
                                    <span className="text-sm text-ink font-mono truncate" title={val}>{val}</span>
                                </div>
                            );
                        })}
                    </div>
                ) : (
                    <p className="text-ink-muted text-sm italic">No environment variables defined.</p>
                )}
            </GlassCard>

            <ConfirmModal
                isOpen={showConfirm}
                onClose={() => setShowConfirm(false)}
                onConfirm={executeRemove}
                title="Remove Image"
                message="Are you sure? This image will be permanently deleted."
                confirmText="Remove"
                loadingText="Removing..."
                isLoading={isRemoving}
                isDestructive
            />
        </div>
    );
};
