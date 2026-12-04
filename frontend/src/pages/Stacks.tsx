import { useState, useEffect, useMemo, useRef } from 'react';
import api from '../services/api';
import toast from 'react-hot-toast';
import { 
    PlusIcon, 
    PlayIcon, 
    ArrowPathIcon, 
    TrashIcon, 
    DocumentTextIcon, 
    Squares2X2Icon, 
    TableCellsIcon,
    MagnifyingGlassIcon,
    ClipboardDocumentIcon,
    CheckIcon,
    FolderIcon,
    ArrowDownTrayIcon,
    ArrowUpTrayIcon,
    AdjustmentsHorizontalIcon
} from '@heroicons/react/24/solid';
import { useHost } from '../contexts/HostContext';
import { ConfirmModal } from '../components/ui/ConfirmModal';
import { useLicense } from '../contexts/LicenseContext';
import { UpgradePrompt } from '../components/ui/UpgradePrompt';
import { useSettings } from '../contexts/SettingsContext';
import { GlassCard } from '../components/ui/GlassCard';
import { StackConfigEditorModal } from '../components/stacks/StackConfigEditorModal';
import { ImportStackModal } from '../components/stacks/ImportStackModal';
import { ExportStackModal } from '../components/stacks/ExportStackModal';
import clsx from 'clsx';

interface Stack {
    Name: string;
    Status: string;
    Services: number;
    ConfigFiles: string;
}

// Stack status helpers (statuses arrive lowercase from the backend, normalize defensively)
const normalizeStackStatus = (status: string) => (status || '').toLowerCase();
const canStartStack = (status: string) => ['exited', 'stopped', 'partial', 'error'].includes(normalizeStackStatus(status));
const canRestartStack = (status: string) => normalizeStackStatus(status) === 'active';
const isTransientStackStatus = (status: string) => ['deploying', 'updating', 'stopping'].includes(normalizeStackStatus(status));

export const Stacks = () => {
    const { hasFeature } = useLicense();
    // License gate is evaluated only in returned JSX (below every hook) so hook
    // order stays stable when the license resolves asynchronously.
    const gateOpen = !hasFeature('stacks');

    const { currentHost } = useHost();
    const { density } = useSettings();
    const isCompactDensity = density === 'compact';

    const [stacks, setStacks] = useState<Stack[]>([]);
    const [loading, setLoading] = useState(true);
    const [isModalOpen, setIsModalOpen] = useState(false);
    const [editingStackName, setEditingStackName] = useState<string | null>(null);
    const [isImportOpen, setIsImportOpen] = useState(false);
    const [exportingStackName, setExportingStackName] = useState<string | null>(null);
    
    // View mode: 'grid' | 'table'
    const [viewMode, setViewMode] = useState<'grid' | 'table'>(() => {
        const saved = localStorage.getItem('conman_stacks_view_mode');
        return (saved === 'table' || saved === 'grid') ? saved : 'grid';
    });

    const handleViewModeChange = (mode: 'grid' | 'table') => {
        setViewMode(mode);
        localStorage.setItem('conman_stacks_view_mode', mode);
    };

    // Filter & Search
    const [searchQuery, setSearchQuery] = useState('');
    const [statusFilter, setStatusFilter] = useState<'all' | 'active' | 'partial' | 'exited'>('all');
    const [copiedPath, setCopiedPath] = useState<string | null>(null);
    // Actions are keyed per stack so concurrent actions don't clobber each other's spinners
    const [actionLoading, setActionLoading] = useState<Record<string, string>>({});
    const beginAction = (name: string, action: string) =>
        setActionLoading(prev => ({ ...prev, [name]: action }));
    const endAction = (name: string) =>
        setActionLoading(prev => {
            if (!(name in prev)) return prev;
            const next = { ...prev };
            delete next[name];
            return next;
        });

    // Generation guard: only the newest fetch may apply its response (poll race protection)
    const fetchGenRef = useRef(0);

    // Form State for new stack
    const [newName, setNewName] = useState('');
    const [newCompose, setNewCompose] = useState('version: "3.8"\nservices:\n  web:\n    image: nginx:alpine\n    ports:\n      - "8080:80"');
    const [newEnv, setNewEnv] = useState('');

    const fetchStacks = async () => {
        if (!currentHost) {
            setLoading(false);
            return;
        }
        const gen = ++fetchGenRef.current;
        try {
            const { data } = await api.get(`/agents/${currentHost.id}/stacks`);
            if (gen !== fetchGenRef.current) return;
            setStacks(data || []);
            setLoading(false);
        } catch (error) {
            console.error("Fetch stacks failed", error);
            if (gen !== fetchGenRef.current) return;
            setLoading(false);
        }
    };

    useEffect(() => {
        if (gateOpen) return;
        fetchStacks();
        const interval = setInterval(fetchStacks, 10000);
        return () => clearInterval(interval);
    }, [currentHost, gateOpen]);

    const handleCopyPath = (path: string, e: React.MouseEvent) => {
        e.stopPropagation();
        navigator.clipboard.writeText(path);
        setCopiedPath(path);
        toast.success('Path copied to clipboard');
        setTimeout(() => setCopiedPath(null), 2000);
    };

    const handleCreate = async () => {
        if (!newName) return toast.error('Name is required');
        if (!currentHost) return;
        try {
            await api.post(`/agents/${currentHost.id}/stacks`, {
                name: newName,
                compose_content: newCompose,
                env_content: newEnv
            });
            toast.success('Stack deploying...');
            setIsModalOpen(false);
            setNewName('');
            fetchStacks();
        } catch (error: any) {
            toast.error(`Failed to create stack: ${error.response?.data || error.message}`);
        }
    };

    const [confirmDelete, setConfirmDelete] = useState<{ isOpen: boolean; id: string }>({ isOpen: false, id: '' });
    const [isDeleting, setIsDeleting] = useState(false);

    const handleDelete = (name: string) => {
        setConfirmDelete({ isOpen: true, id: name });
    };

    const executeDelete = async () => {
        if (!currentHost) return;
        setIsDeleting(true);
        try {
            await api.delete(`/agents/${currentHost.id}/stacks/${encodeURIComponent(confirmDelete.id)}`);
            toast.success('Stack removed');
            await fetchStacks();
            setConfirmDelete({ isOpen: false, id: '' });
        } catch (error: any) {
            // Re-throw so ConfirmModal stays open with the error surfaced inline
            const msg = `Failed to delete stack: ${error.response?.data || error.message}`;
            toast.error(msg);
            throw new Error(msg);
        } finally {
            setIsDeleting(false);
        }
    };

    const handleUp = async (name: string) => {
        if (!currentHost) return;
        beginAction(name, 'up');
        try {
            await api.post(`/agents/${currentHost.id}/stacks/${encodeURIComponent(name)}/up`);
            toast.success(`Starting stack ${name}...`);
            fetchStacks();
        } catch (error: any) {
            toast.error(`Failed to start stack: ${error.response?.data || error.message}`);
        } finally {
            endAction(name);
        }
    };

    const handleRestart = async (name: string) => {
        if (!currentHost) return;
        beginAction(name, 'restart');
        try {
            await api.post(`/agents/${currentHost.id}/stacks/${encodeURIComponent(name)}/restart`);
            toast.success(`Restarting stack ${name}...`);
            fetchStacks();
        } catch (error: any) {
            toast.error(`Failed to restart stack: ${error.response?.data || error.message}`);
        } finally {
            endAction(name);
        }
    };

    // Filter logic
    const filteredStacks = useMemo(() => {
        return stacks.filter(stack => {
            const matchesSearch = !searchQuery || 
                stack.Name.toLowerCase().includes(searchQuery.toLowerCase()) ||
                (stack.ConfigFiles && stack.ConfigFiles.toLowerCase().includes(searchQuery.toLowerCase()));
            
            const normalizedStatus = (stack.Status || '').toLowerCase();
            const matchesStatus = statusFilter === 'all' 
                || (statusFilter === 'active' && normalizedStatus === 'active')
                || (statusFilter === 'partial' && normalizedStatus === 'partial')
                || (statusFilter === 'exited' && (normalizedStatus === 'exited' || normalizedStatus === 'stopped'));

            return matchesSearch && matchesStatus;
        });
    }, [stacks, searchQuery, statusFilter]);

    // Status pill renderer
    const renderStatusBadge = (status: string, compact = false) => {
        const s = normalizeStackStatus(status);
        const isAct = s === 'active';
        const isPart = s === 'partial';
        const isExit = s === 'exited' || s === 'stopped';
        const isError = s === 'error';
        const isBusy = isTransientStackStatus(status);

        return (
            <span className={clsx(
                "inline-flex items-center gap-1.5 rounded-full font-bold uppercase tracking-wider shrink-0",
                compact ? "px-2 py-0.5 text-[9px]" : "px-2.5 py-0.5 text-[10px]",
                isAct && "bg-healthy/10 text-healthy border border-healthy/30",
                isPart && "bg-warning/10 text-warning border border-warning/30",
                isExit && "bg-elevated/10 text-ink-muted border border-border/30",
                isError && "bg-critical/10 text-critical border border-critical/30",
                isBusy && "bg-warning/10 text-warning border border-warning/30",
                !isAct && !isPart && !isExit && !isError && !isBusy && "bg-ice/10 text-ice border border-ice/30"
            )}>
                <span className={clsx(
                    "rounded-full shrink-0",
                    compact ? "w-1.5 h-1.5" : "w-2 h-2",
                    isAct && "bg-healthy animate-pulse",
                    isPart && "bg-warning",
                    isExit && "bg-elevated",
                    isError && "bg-critical",
                    isBusy && "bg-warning animate-pulse",
                    !isAct && !isPart && !isExit && !isError && !isBusy && "bg-ice"
                )} />
                <span>{status}</span>
            </span>
        );
    };

    if (gateOpen) {
        return <UpgradePrompt feature="Stack Management" requiredTier="pro" />;
    }

    return (
        <div className="p-4 sm:p-6 space-y-4 sm:space-y-5 animate-fade-in">
            {/* Header */}
            <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
                <div className="flex items-center gap-3">
                    <div className="p-2 rounded-xl bg-info/10 text-info border border-info/20">
                        <DocumentTextIcon className="w-6 h-6" />
                    </div>
                    <div>
                        <h1 className="text-xl sm:text-2xl font-bold text-ink flex items-center gap-2">
                            Compose Stacks
                            <span className="text-xs font-mono font-medium px-2 py-0.5 rounded-full bg-elevated text-ink-muted border border-border">
                                {stacks.length}
                            </span>
                        </h1>
                        <p className="text-xs text-ink-muted">
                            Multi-container applications and Compose stacks
                        </p>
                    </div>
                </div>

                <div className="flex items-center gap-2 sm:gap-3 flex-wrap">
                    {currentHost && (
                        <span className="inline-flex items-center text-xs px-2.5 py-1.5 rounded-lg bg-elevated/80 text-ink-muted border border-border/60 font-mono">
                            Host: {currentHost.name}
                        </span>
                    )}
                    <button
                        onClick={() => currentHost && setIsImportOpen(true)}
                        disabled={!currentHost}
                        title={currentHost ? 'Import a stack from a zip, folder or git repository' : 'Select a host first'}
                        className="inline-flex items-center gap-1.5 bg-elevated hover:bg-border text-ink text-xs sm:text-sm font-semibold px-3.5 py-1.5 rounded-lg transition-colors border border-border disabled:opacity-50 disabled:cursor-not-allowed"
                    >
                        <ArrowUpTrayIcon className="w-4 h-4" />
                        <span>Import</span>
                    </button>
                    <button
                        onClick={() => setIsModalOpen(true)}
                        className="inline-flex items-center gap-1.5 bg-copper hover:bg-copper-strong text-copper-on text-xs sm:text-sm font-semibold px-3.5 py-1.5 rounded-lg transition-colors shadow-md shadow-copper/20"
                    >
                        <PlusIcon className="w-4 h-4" />
                        <span>New Stack</span>
                    </button>
                </div>
            </div>

            {/* Filter Bar & View Toggle */}
            <div className="flex flex-col md:flex-row md:items-center justify-between gap-3 bg-surface/40 p-2.5 rounded-xl border border-border/80 backdrop-blur-md">
                {/* Search & Status Filters */}
                <div className="flex flex-wrap items-center gap-2 flex-1">
                    <div className="relative min-w-[200px] flex-1 max-w-sm">
                        <MagnifyingGlassIcon className="w-4 h-4 absolute left-3 top-2.5 text-ink-muted" />
                        <input
                            type="text"
                            placeholder="Filter stacks or paths..."
                            value={searchQuery}
                            onChange={(e) => setSearchQuery(e.target.value)}
                            className="w-full text-xs pl-9 pr-3 py-1.5 rounded-lg border border-border bg-elevated/80 text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                        />
                    </div>

                    <div className="flex items-center gap-1 bg-elevated p-0.5 rounded-lg border border-border text-xs">
                        {(['all', 'active', 'partial', 'exited'] as const).map(tab => (
                            <button
                                key={tab}
                                onClick={() => setStatusFilter(tab)}
                                className={clsx(
                                    "px-2.5 py-1 rounded-md capitalize font-medium transition-all text-xs",
                                    statusFilter === tab
                                        ? "bg-surface text-ink shadow-sm"
                                        : "text-ink-muted hover:text-ink"
                                )}
                            >
                                {tab}
                            </button>
                        ))}
                    </div>
                </div>

                {/* View Mode Toggle */}
                <div className="flex items-center self-end md:self-auto bg-elevated p-0.5 rounded-lg border border-border">
                    <button
                        onClick={() => handleViewModeChange('grid')}
                        className={clsx(
                            "p-1.5 rounded-md text-xs font-medium transition-all flex items-center gap-1.5",
                            viewMode === 'grid'
                                ? "bg-surface text-ink shadow-sm"
                                : "text-ink-muted hover:text-ink"
                        )}
                        title="Compact Grid View"
                    >
                        <Squares2X2Icon className="w-4 h-4" />
                        <span className="hidden sm:inline">Grid</span>
                    </button>
                    <button
                        onClick={() => handleViewModeChange('table')}
                        className={clsx(
                            "p-1.5 rounded-md text-xs font-medium transition-all flex items-center gap-1.5",
                            viewMode === 'table'
                                ? "bg-surface text-ink shadow-sm"
                                : "text-ink-muted hover:text-ink"
                        )}
                        title="List / Table View"
                    >
                        <TableCellsIcon className="w-4 h-4" />
                        <span className="hidden sm:inline">List</span>
                    </button>
                </div>
            </div>

            {/* Content Area */}
            {loading ? (
                <div className="text-center py-20 text-ink-muted flex flex-col items-center justify-center gap-2">
                    <ArrowPathIcon className="w-6 h-6 animate-spin text-info" />
                    <span className="text-sm">Loading stacks...</span>
                </div>
            ) : filteredStacks.length === 0 ? (
                <div className="text-center py-16 bg-surface/40 rounded-2xl border-2 border-dashed border-border">
                    <DocumentTextIcon className="w-10 h-10 mx-auto text-ink-muted mb-2 opacity-60" />
                    <h3 className="text-base font-semibold text-ink">
                        {stacks.length === 0 ? 'No Stacks Found' : 'No Matching Stacks'}
                    </h3>
                    <p className="text-xs text-ink-muted mt-1 max-w-sm mx-auto">
                        {stacks.length === 0 
                            ? 'Create or deploy a Docker Compose stack to manage multi-container services.' 
                            : 'Try adjusting your search query or status filter.'}
                    </p>
                </div>
            ) : viewMode === 'grid' ? (
                /* Compact Grid View */
                <div className={clsx(
                    "grid gap-3.5",
                    isCompactDensity 
                        ? "grid-cols-1 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4" 
                        : "grid-cols-1 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
                )}>
                    {filteredStacks.map(stack => {
                        const runningAction = actionLoading[stack.Name];
                        const isActionRunning = runningAction !== undefined || isTransientStackStatus(stack.Status);
                        const shortPath = stack.ConfigFiles ? stack.ConfigFiles.split('/').pop() || stack.ConfigFiles : '';

                        return (
                            <div 
                                key={stack.Name} 
                                className={clsx(
                                    "group bg-surface/90 border border-border/90 hover:border-info/40 dark:hover:border-info/40 rounded-xl transition-all shadow-sm hover:shadow-md flex flex-col justify-between",
                                    isCompactDensity ? "p-3.5" : "p-4"
                                )}
                            >
                                <div className="space-y-2.5">
                                    {/* Top Row: Name + Services count + Status */}
                                    <div className="flex items-start justify-between gap-2">
                                        <div className="min-w-0 flex-1">
                                            <div className="flex items-center gap-1.5">
                                                <h3 className="font-bold text-sm sm:text-base text-ink truncate" title={stack.Name}>
                                                    {stack.Name}
                                                </h3>
                                                <span className="text-[10px] font-mono font-semibold px-1.5 py-0.2 rounded bg-elevated text-ink-muted border border-border/60 shrink-0">
                                                    {stack.Services} svc
                                                </span>
                                            </div>
                                        </div>
                                        {renderStatusBadge(stack.Status, true)}
                                    </div>

                                    {/* Config Path Snippet */}
                                    {stack.ConfigFiles && (
                                        <div 
                                            onClick={(e) => handleCopyPath(stack.ConfigFiles, e)}
                                            className="flex items-center justify-between gap-1.5 px-2 py-1 rounded-md bg-elevated/60 border border-border/70 text-[11px] font-mono text-ink-muted hover:bg-elevated dark:hover:bg-elevated transition-colors cursor-pointer group/path"
                                            title={`Click to copy: ${stack.ConfigFiles}`}
                                        >
                                            <div className="flex items-center gap-1 min-w-0">
                                                <FolderIcon className="w-3.5 h-3.5 text-ink-muted group-hover/path:text-info shrink-0" />
                                                <span className="truncate">{shortPath}</span>
                                            </div>
                                            <span className="text-[10px] text-ink-muted shrink-0 font-sans group-hover/path:text-info font-medium">
                                                {copiedPath === stack.ConfigFiles ? (
                                                    <span className="text-healthy font-semibold flex items-center gap-0.5">
                                                        <CheckIcon className="w-3 h-3" /> Copied
                                                    </span>
                                                ) : (
                                                    <ClipboardDocumentIcon className="w-3 h-3 opacity-60 group-hover/path:opacity-100" />
                                                )}
                                            </span>
                                        </div>
                                    )}
                                </div>

                                {/* Bottom Row: Actions */}
                                <div className="flex items-center justify-between pt-2.5 mt-2.5 border-t border-border/80">
                                    <span className="text-[10px] font-mono text-ink-muted uppercase tracking-wider">
                                        Compose Stack
                                    </span>
                                    <div className="flex items-center gap-1">
                                        {canStartStack(stack.Status) && (
                                            <button 
                                                onClick={() => handleUp(stack.Name)} 
                                                disabled={isActionRunning}
                                                title="Start (Compose Up)" 
                                                className="p-1.5 text-ink-muted hover:text-healthy/85 hover:bg-healthy/10 dark:hover:bg-healthy/10 rounded-md transition-colors disabled:opacity-40 disabled:hover:text-ink-muted disabled:hover:bg-transparent"
                                            >
                                                {runningAction === 'up' ? (
                                                    <ArrowPathIcon className="w-4 h-4 animate-spin text-healthy" />
                                                ) : (
                                                    <PlayIcon className="w-4 h-4" />
                                                )}
                                            </button>
                                        )}
                                        {canRestartStack(stack.Status) && (
                                            <button 
                                                onClick={() => handleRestart(stack.Name)} 
                                                disabled={isActionRunning}
                                                title="Restart Stack" 
                                                className="p-1.5 text-ink-muted hover:bg-ice-strong hover:bg-ice/10 dark:hover:bg-ice/10 rounded-md transition-colors disabled:opacity-40 disabled:hover:text-ink-muted disabled:hover:bg-transparent"
                                            >
                                                {runningAction === 'restart' ? (
                                                    <ArrowPathIcon className="w-4 h-4 animate-spin text-ice" />
                                                ) : (
                                                    <ArrowPathIcon className="w-4 h-4" />
                                                )}
                                            </button>
                                        )}
                                        <button 
                                            onClick={() => setEditingStackName(stack.Name)} 
                                            title="Live Reconfigure (.env & Compose)" 
                                            className="p-1.5 text-ink-muted hover:text-info/85 hover:bg-info/10 dark:hover:bg-info/10 rounded-md transition-colors"
                                        >
                                            <AdjustmentsHorizontalIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={() => setExportingStackName(stack.Name)} 
                                            title="Export (zip download or git push)" 
                                            className="p-1.5 text-ink-muted hover:bg-copper-strong hover:bg-copper/10 dark:hover:bg-copper/10 rounded-md transition-colors"
                                        >
                                            <ArrowDownTrayIcon className="w-4 h-4" />
                                        </button>
                                        <button 
                                            onClick={() => handleDelete(stack.Name)} 
                                            title="Remove (Compose Down)" 
                                            className="p-1.5 text-ink-muted hover:text-critical/85 hover:bg-critical/10 dark:hover:bg-critical/10 rounded-md transition-colors"
                                        >
                                            <TrashIcon className="w-4 h-4" />
                                        </button>
                                    </div>
                                </div>
                            </div>
                        );
                    })}
                </div>
            ) : (
                /* List / Table View */
                <GlassCard className="p-0 overflow-hidden border border-border">
                    <div className="overflow-x-auto">
                        <table className="w-full text-left border-collapse">
                            <thead>
                                <tr className="border-b border-border bg-elevated/70 text-[11px] font-bold text-ink-muted uppercase tracking-wider">
                                    <th className={clsx("px-4 py-2.5", isCompactDensity && "py-2")}>Status</th>
                                    <th className={clsx("px-4 py-2.5", isCompactDensity && "py-2")}>Stack Name</th>
                                    <th className={clsx("px-4 py-2.5", isCompactDensity && "py-2")}>Services</th>
                                    <th className={clsx("px-4 py-2.5", isCompactDensity && "py-2")}>Config Path</th>
                                    <th className={clsx("px-4 py-2.5 text-right", isCompactDensity && "py-2")}>Actions</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y divide-border/60 text-xs">
                                {filteredStacks.map(stack => {
                                    const runningAction = actionLoading[stack.Name];
                                    const isActionRunning = runningAction !== undefined || isTransientStackStatus(stack.Status);
                                    return (
                                        <tr 
                                            key={stack.Name}
                                            className="hover:bg-elevated/80 dark:hover:bg-elevated/40 transition-colors group"
                                        >
                                            {/* Status */}
                                            <td className="px-4 py-2.5 whitespace-nowrap">
                                                {renderStatusBadge(stack.Status, true)}
                                            </td>

                                            {/* Name */}
                                            <td className="px-4 py-2.5 whitespace-nowrap">
                                                <div className="flex items-center gap-2">
                                                    <DocumentTextIcon className="w-4 h-4 text-info shrink-0" />
                                                    <span className="font-semibold text-ink">
                                                        {stack.Name}
                                                    </span>
                                                </div>
                                            </td>

                                            {/* Services */}
                                            <td className="px-4 py-2.5 whitespace-nowrap">
                                                <span className="font-mono text-xs font-semibold px-2 py-0.5 rounded bg-elevated text-ink border border-border">
                                                    {stack.Services} services
                                                </span>
                                            </td>

                                            {/* Config Path */}
                                            <td className="px-4 py-2.5">
                                                {stack.ConfigFiles ? (
                                                    <button 
                                                        type="button"
                                                        onClick={(e) => handleCopyPath(stack.ConfigFiles, e)}
                                                        className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-elevated/60 border border-border/60 font-mono text-[11px] text-ink-muted hover:text-ink max-w-md truncate text-left"
                                                        title={`Click to copy: ${stack.ConfigFiles}`}
                                                    >
                                                        <FolderIcon className="w-3 h-3 text-ink-muted shrink-0" />
                                                        <span className="truncate">{stack.ConfigFiles}</span>
                                                        {copiedPath === stack.ConfigFiles ? (
                                                            <CheckIcon className="w-3 h-3 text-healthy shrink-0" />
                                                        ) : (
                                                            <ClipboardDocumentIcon className="w-3 h-3 opacity-40 hover:opacity-100 shrink-0" />
                                                        )}
                                                    </button>
                                                ) : (
                                                    <span className="text-ink-muted font-mono text-[11px]">-</span>
                                                )}
                                            </td>

                                            {/* Actions */}
                                            <td className="px-4 py-2.5 text-right whitespace-nowrap">
                                                <div className="flex items-center justify-end gap-1">
                                                    {canStartStack(stack.Status) && (
                                                        <button 
                                                            onClick={() => handleUp(stack.Name)} 
                                                            disabled={isActionRunning}
                                                            title="Start (Compose Up)" 
                                                            className="p-1.5 text-ink-muted hover:text-healthy/85 hover:bg-healthy/10 dark:hover:bg-healthy/10 rounded-md transition-colors disabled:opacity-40 disabled:hover:text-ink-muted disabled:hover:bg-transparent"
                                                        >
                                                            {runningAction === 'up' ? (
                                                                <ArrowPathIcon className="w-3.5 h-3.5 animate-spin text-healthy" />
                                                            ) : (
                                                                <PlayIcon className="w-3.5 h-3.5" />
                                                            )}
                                                        </button>
                                                    )}
                                                    {canRestartStack(stack.Status) && (
                                                        <button 
                                                            onClick={() => handleRestart(stack.Name)} 
                                                            disabled={isActionRunning}
                                                            title="Restart Stack" 
                                                            className="p-1.5 text-ink-muted hover:bg-ice-strong hover:bg-ice/10 dark:hover:bg-ice/10 rounded-md transition-colors disabled:opacity-40 disabled:hover:text-ink-muted disabled:hover:bg-transparent"
                                                        >
                                                            {runningAction === 'restart' ? (
                                                                <ArrowPathIcon className="w-3.5 h-3.5 animate-spin text-ice" />
                                                            ) : (
                                                                <ArrowPathIcon className="w-3.5 h-3.5" />
                                                            )}
                                                        </button>
                                                    )}
                                                    <button 
                                                        onClick={() => setEditingStackName(stack.Name)} 
                                                        title="Live Reconfigure (.env & Compose)" 
                                                        className="p-1.5 text-ink-muted hover:text-info/85 hover:bg-info/10 dark:hover:bg-info/10 rounded-md transition-colors"
                                                    >
                                                        <AdjustmentsHorizontalIcon className="w-3.5 h-3.5" />
                                                    </button>
                                                    <button 
                                                        onClick={() => setExportingStackName(stack.Name)} 
                                                        title="Export (zip download or git push)" 
                                                        className="p-1.5 text-ink-muted hover:bg-copper-strong hover:bg-copper/10 dark:hover:bg-copper/10 rounded-md transition-colors"
                                                    >
                                                        <ArrowDownTrayIcon className="w-3.5 h-3.5" />
                                                    </button>
                                                    <button 
                                                        onClick={() => handleDelete(stack.Name)} 
                                                        title="Remove (Compose Down)" 
                                                        className="p-1.5 text-ink-muted hover:text-critical/85 hover:bg-critical/10 dark:hover:bg-critical/10 rounded-md transition-colors"
                                                    >
                                                        <TrashIcon className="w-3.5 h-3.5" />
                                                    </button>
                                                </div>
                                            </td>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </table>
                    </div>
                </GlassCard>
            )}

            {/* Modal for New Stack */}
            {isModalOpen && (
                <div className="fixed inset-0 z-50 flex items-center justify-center p-4 bg-scrim/60 backdrop-blur-sm animate-fade-in">
                    <div className="bg-surface rounded-2xl w-full max-w-4xl shadow-2xl border border-border flex flex-col max-h-[90vh]">
                        <div className="p-5 border-b border-border flex justify-between items-center">
                            <div className="flex items-center gap-2.5">
                                <DocumentTextIcon className="w-5 h-5 text-info" />
                                <h2 className="text-lg font-bold text-ink">Deploy New Stack</h2>
                            </div>
                            <button 
                                onClick={() => setIsModalOpen(false)} 
                                className="text-ink-muted hover:text-ink text-sm p-1 rounded-md"
                            >
                                ✕
                            </button>
                        </div>
                        <div className="p-5 overflow-y-auto flex-1 space-y-4">
                            <div>
                                <label className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1">
                                    Stack Name
                                </label>
                                <input 
                                    type="text" 
                                    value={newName} 
                                    onChange={e => setNewName(e.target.value)}
                                    className="w-full bg-elevated/80 border border-border rounded-lg px-3.5 py-2 text-sm text-ink outline-none focus:ring-2 focus:ring-ice font-mono"
                                    placeholder="my-app"
                                />
                            </div>
                            <div className="grid grid-cols-1 md:grid-cols-2 gap-4 h-full min-h-[360px]">
                                <div className="flex flex-col">
                                    <label className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1">
                                        docker-compose.yml
                                    </label>
                                    <textarea 
                                        value={newCompose} 
                                        onChange={e => setNewCompose(e.target.value)}
                                        className="flex-1 w-full bg-canvas text-ink font-mono text-xs rounded-lg p-3.5 outline-none focus:ring-2 focus:ring-ice resize-none border border-border leading-relaxed"
                                    />
                                </div>
                                <div className="flex flex-col">
                                    <label className="block text-xs font-semibold text-ink uppercase tracking-wider mb-1">
                                        .env (Environment Variables)
                                    </label>
                                    <textarea 
                                        value={newEnv} 
                                        onChange={e => setNewEnv(e.target.value)}
                                        className="flex-1 w-full bg-canvas text-ink font-mono text-xs rounded-lg p-3.5 outline-none focus:ring-2 focus:ring-ice resize-none border border-border leading-relaxed"
                                        placeholder="PORT=8080&#10;NODE_ENV=production"
                                    />
                                </div>
                            </div>
                        </div>
                        <div className="p-4 border-t border-border flex justify-end gap-2.5">
                            <button 
                                onClick={() => setIsModalOpen(false)} 
                                className="px-4 py-2 text-xs font-medium text-ink-muted hover:bg-elevated dark:hover:bg-elevated rounded-lg transition-colors"
                            >
                                Cancel
                            </button>
                            <button 
                                onClick={handleCreate} 
                                className="px-5 py-2 bg-copper hover:bg-copper-strong text-copper-on rounded-lg text-xs font-semibold shadow-md shadow-copper/20 transition-all"
                            >
                                Deploy Stack
                            </button>
                        </div>
                    </div>
                </div>
            )}

            {/* Confirm Delete Modal */}
            <ConfirmModal
                isOpen={confirmDelete.isOpen}
                onClose={() => { if (!isDeleting) setConfirmDelete({ isOpen: false, id: '' }); }}
                onConfirm={executeDelete}
                title="Remove Stack"
                message="This will run compose down, removing all containers and networks for this stack."
                confirmText="Remove Stack"
                isDestructive
                isLoading={isDeleting}
                loadingText="Removing Stack..."
            />

            {/* Live Stack & Environment Studio Modal */}
            {editingStackName && currentHost && (
                <StackConfigEditorModal
                    isOpen={!!editingStackName}
                    hostId={currentHost.id}
                    stackName={editingStackName}
                    onClose={() => setEditingStackName(null)}
                    onReconciled={fetchStacks}
                />
            )}

            {/* Import: zip archive, on-host folder, or git repository */}
            {isImportOpen && currentHost && (
                <ImportStackModal
                    isOpen={isImportOpen}
                    hostId={currentHost.id}
                    onClose={() => setIsImportOpen(false)}
                    onImported={fetchStacks}
                />
            )}

            {/* Export: zip download or push to a git remote */}
            {exportingStackName && currentHost && (
                <ExportStackModal
                    isOpen={!!exportingStackName}
                    hostId={currentHost.id}
                    stackName={exportingStackName}
                    onClose={() => setExportingStackName(null)}
                />
            )}
        </div>
    );
};
