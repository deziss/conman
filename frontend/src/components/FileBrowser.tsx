import React, { useState, useEffect, useRef } from 'react';
import { 
    FolderIcon, 
    DocumentIcon, 
    ArrowUturnLeftIcon, 
    HomeIcon,
    ArrowDownTrayIcon,
    ArrowUpTrayIcon,
    ArrowPathIcon
} from '@heroicons/react/24/solid';
import api from '../services/api';
import { useHostCapability } from '../lib/containerActions';
import { clsx } from 'clsx';
import { toast } from 'react-hot-toast';
import { useHost } from '../contexts/HostContext';
import { useLicense } from '../contexts/LicenseContext';
import { formatFileSize } from '../utils/format';

interface FileEntry {
    name: string;
    size: number;
    mode: string;
    mod_time: string;
    is_dir: boolean;
}

interface FileBrowserProps {
    containerId: string;
    agentId?: string;
}

export const FileBrowser = ({ containerId, agentId }: FileBrowserProps) => {
    const [createPath, setPath] = useState('/');
    const [files, setFiles] = useState<FileEntry[]>([]);
    // True initially: the first listing is fetched on mount, and starting false
    // made the very first paint render "Directory is empty" for a frame before
    // the real listing arrived.
    const [loading, setLoading] = useState(true);
    const [uploading, setUploading] = useState(false);
    // Downloads go through a plain navigation (see getDownloadUrl), which the
    // browser gives no progress hook for. A large volume file can sit on a
    // spinner for a while, and without one the click looks ignored, so people
    // click it again and again.
    const [downloading, setDownloading] = useState<string | null>(null);
    const [isDragOver, setIsDragOver] = useState(false);
    const fileInputRef = useRef<HTMLInputElement>(null);
    const { currentHost } = useHost();
    // File downloads are a paid entitlement (`file_download`); the route is
    // licence-gated server-side, so Community users get no button at all.
    const { hasFeature } = useLicense();
    const canDownload = hasFeature('file_download');

    // Allow prop override, otherwise use context
    const targetAgentId = agentId || currentHost?.id;

    // Listing needs files.read, uploads need files.write. Show the agent's reason instead of failing requests.
    const readCap = useHostCapability(targetAgentId, 'container.files.read');
    const writeCap = useHostCapability(targetAgentId, 'container.files.write');
    const readReason = readCap.supported ? undefined : (readCap.reason ?? 'File access is not supported by this host');

    const fetchFiles = async (currentPath: string) => {
        if (readReason) {
            setFiles([]);
            return;
        }
        setLoading(true);
        try {
            const endpoint = targetAgentId 
                ? `/agents/${targetAgentId}/containers/${containerId}/files`
                : `/containers/${containerId}/files`;

            const { data } = await api.get(endpoint, {
                params: { path: currentPath }
            });
            if (Array.isArray(data)) {
                setFiles(data.filter(f => f && f.name && !f.name.includes('executable file not found') && !f.name.includes('OCI runtime')));
            } else {
                setFiles([]);
            }
        } catch (error) {
            console.error("Failed to list files", error);
            toast.error("Failed to list files");
        } finally {
            setLoading(false);
        }
    };

    useEffect(() => {
        fetchFiles(createPath);
    }, [containerId, createPath, targetAgentId, readReason]);

    const handleNavigate = (entry: FileEntry) => {
        if (entry.is_dir) {
            const newPath = createPath === '/' 
                ? `/${entry.name}` 
                : `${createPath}/${entry.name}`;
            setPath(newPath);
        } else {
            toast('File preview not implemented yet', { icon: 'ℹ️' });
        }
    };

    const handleUp = () => {
        if (createPath === '/') return;
        const parentPath = createPath.substring(0, createPath.lastIndexOf('/')) || '/';
        setPath(parentPath);
    };

    const uploadFile = async (file: File) => {
        if (!file) return;
        if (!writeCap.supported) {
            toast.error(writeCap.reason ?? 'Uploads are not supported by this host');
            return;
        }
        setUploading(true);
        const toastId = toast.loading(`Uploading ${file.name}...`);
        try {
            const formData = new FormData();
            formData.append('file', file);

            const uploadUrl = targetAgentId
                ? `/agents/${targetAgentId}/containers/${containerId}/files/upload`
                : `/containers/${containerId}/files/upload`;

            await api.post(uploadUrl, formData, {
                params: { path: createPath, filename: file.name },
                headers: {
                    'Content-Type': 'multipart/form-data',
                }
            });

            toast.success(`Successfully uploaded ${file.name}`, { id: toastId });
            await fetchFiles(createPath);
        } catch (error: any) {
            console.error("Failed to upload file", error);
            const msg = error?.response?.data?.error || error?.response?.data?.message || error.message || 'Upload failed';
            toast.error(`Upload error: ${msg}`, { id: toastId });
        } finally {
            setUploading(false);
            if (fileInputRef.current) {
                fileInputRef.current.value = '';
            }
        }
    };

    const handleFileInputChange = (e: React.ChangeEvent<HTMLInputElement>) => {
        const file = e.target.files?.[0];
        if (file) {
            uploadFile(file);
        }
    };

    const handleDrop = (e: React.DragEvent<HTMLDivElement>) => {
        e.preventDefault();
        setIsDragOver(false);
        const file = e.dataTransfer.files?.[0];
        if (file) {
            uploadFile(file);
        }
    };

    const handleDragOver = (e: React.DragEvent<HTMLDivElement>) => {
        e.preventDefault();
        setIsDragOver(true);
    };

    const handleDragLeave = (e: React.DragEvent<HTMLDivElement>) => {
        e.preventDefault();
        setIsDragOver(false);
    };

    /**
     * Kicks off a download by navigating to the file route.
     *
     * Deliberately not a fetch(): the browser's own download manager streams
     * arbitrarily large files, survives a slow agent, and gives the user a
     * progress UI in the toolbar, none of which a blob does without holding the
     * whole file in memory. The cost is that navigation reports nothing back, so
     * "started" is the last truthful state we have and the indicator is cleared
     * on a timer rather than on completion.
     */
    const startDownload = (fileName: string) => {
        if (downloading) return;
        setDownloading(fileName);
        toast(`Downloading ${fileName} — watch your browser's downloads`, { icon: '⬇️' });
        window.setTimeout(() => setDownloading(current => (current === fileName ? null : current)), 2500);
        window.location.href = getDownloadUrl(fileName);
    };

    const getDownloadUrl = (fileName: string) => {
        const filePath = createPath === '/' ? `/${fileName}` : `${createPath}/${fileName}`;
        const base = api.defaults.baseURL || '';
        return targetAgentId
            ? `${base}/agents/${targetAgentId}/containers/${containerId}/files/download?path=${encodeURIComponent(filePath)}`
            : `${base}/containers/${containerId}/files/download?path=${encodeURIComponent(filePath)}`;
    };

    return (
        <div 
            className="h-full flex flex-col bg-surface relative"
            onDragOver={handleDragOver}
            onDragLeave={handleDragLeave}
            onDrop={handleDrop}
        >
            {/* Hidden file input */}
            <input 
                type="file" 
                ref={fileInputRef} 
                onChange={handleFileInputChange} 
                className="hidden" 
            />

            {/* Breadcrumb / Navigation Bar */}
            <div className="flex items-center space-x-2 p-4 bg-elevated/50 border-b border-border dark:border-white/5">
                <button 
                    onClick={() => setPath('/')}
                    className="p-1.5 hover:bg-elevated dark:hover:bg-surface/10 rounded-lg text-ink-muted transition-colors"
                    title="Go Home"
                >
                    <HomeIcon className="w-5 h-5" />
                </button>
                <button 
                    onClick={handleUp}
                    disabled={createPath === '/'}
                    className="p-1.5 hover:bg-elevated dark:hover:bg-surface/10 rounded-lg text-ink-muted transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
                    title="Go Up"
                >
                    <ArrowUturnLeftIcon className="w-5 h-5" />
                </button>
                <div className="px-3 py-1.5 bg-elevated rounded-lg text-sm font-mono text-ink-muted flex-1 truncate border border-border dark:border-white/5">
                    {createPath}
                </div>
                <button 
                    onClick={() => fetchFiles(createPath)}
                    disabled={loading}
                    className="p-1.5 hover:bg-elevated dark:hover:bg-surface/10 rounded-lg text-ink-muted transition-colors disabled:opacity-50"
                    title="Refresh Directory"
                >
                    <ArrowPathIcon className={clsx("w-5 h-5", loading && "animate-spin")} />
                </button>
                <button
                    onClick={() => fileInputRef.current?.click()}
                    disabled={uploading || !writeCap.supported}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold text-copper-on bg-copper hover:bg-copper-strong rounded-lg transition-colors shadow-sm disabled:opacity-50"
                    title={writeCap.supported ? "Upload file to container" : writeCap.reason}
                >
                    <ArrowUpTrayIcon className="w-4 h-4" />
                    <span>{uploading ? 'Uploading...' : 'Upload'}</span>
                </button>
            </div>

            {readReason && (
                <div className="px-4 py-3 text-sm text-warning bg-warning/10 border-b border-warning/30">
                    {readReason}
                </div>
            )}

            {/* Drag & drop overlay indicator */}
            {isDragOver && (
                <div className="absolute inset-0 z-20 bg-info/20 backdrop-blur-xs border-2 border-dashed border-info flex flex-col items-center justify-center pointer-events-none">
                    <ArrowUpTrayIcon className="w-12 h-12 text-info mb-2 animate-bounce" />
                    <p className="text-base font-semibold text-ink">Drop file to upload to {createPath}</p>
                </div>
            )}

            {/* File List */}
            <div className="flex-1 overflow-auto p-4">
                {loading ? (
                    // Skeleton with the same column rhythm as the real rows: the
                    // header is already painted, so a bare "Loading files..."
                    // centred under it reads like a broken panel rather than a
                    // slow directory listing.
                    <div className="grid grid-cols-1 gap-2 animate-pulse" role="status" aria-label="Loading files">
                        <div className="grid grid-cols-12 gap-4 px-4 py-2 text-xs font-semibold text-ink-muted border-b border-border dark:border-white/5 uppercase tracking-wider">
                            <div className="col-span-5">Name</div>
                            <div className="col-span-1 text-right">Size</div>
                            <div className="col-span-2 text-center">Permissions</div>
                            <div className="col-span-2 text-right">Modified</div>
                            <div className="col-span-2 text-right">Actions</div>
                        </div>
                        {Array.from({ length: 6 }).map((_, i) => (
                            <div key={i} className="grid grid-cols-12 gap-4 px-4 py-3 items-center">
                                <div className="col-span-5 h-4 rounded bg-elevated" />
                                <div className="col-span-1 h-4 rounded bg-elevated/70" />
                                <div className="col-span-2 h-4 rounded bg-elevated/70" />
                                <div className="col-span-2 h-4 rounded bg-elevated/70" />
                                <div className="col-span-2 h-4 rounded bg-elevated/70" />
                            </div>
                        ))}
                        <span className="sr-only">Loading files…</span>
                    </div>
                ) : (
                    <div className="grid grid-cols-1 gap-2">
                         {/* Header */}
                         <div className="grid grid-cols-12 gap-4 px-4 py-2 text-xs font-semibold text-ink-muted border-b border-border dark:border-white/5 uppercase tracking-wider">
                             <div className="col-span-5">Name</div>
                             <div className="col-span-1 text-right">Size</div>
                             <div className="col-span-2 text-center">Permissions</div>
                             <div className="col-span-2 text-right">Modified</div>
                             <div className="col-span-2 text-right">Actions</div>
                         </div>

                        {files.length === 0 && (
                            <div className="text-center text-ink-muted mt-10 p-10 bg-elevated/30 rounded-lg border border-border dark:border-white/5 border-dashed">
                                Directory is empty. Drag and drop a file or click Upload to add files.
                            </div>
                        )}

                        {files.map((file, i) => (
                            <div 
                                key={i}
                                onClick={() => handleNavigate(file)}
                                className={clsx(
                                    "grid grid-cols-12 gap-4 px-4 py-3 rounded-lg items-center transition-colors cursor-pointer border border-transparent",
                                    "hover:bg-elevated hover:border-border dark:hover:border-white/5",
                                    file.is_dir ? "text-ink font-medium" : "text-ink-muted"
                                )}
                            >
                                <div className="col-span-5 flex items-center space-x-3 overflow-hidden">
                                    {file.is_dir ? (
                                        <FolderIcon className="w-5 h-5 text-warning flex-shrink-0" />
                                    ) : (
                                        <DocumentIcon className="w-5 h-5 text-ink-muted flex-shrink-0" />
                                    )}
                                    <span className="truncate font-mono text-sm">{file.name}</span>
                                </div>
                                <div className="col-span-1 text-right font-mono text-xs text-ink-muted">
                                    {file.is_dir ? '-' : formatFileSize(file.size)}
                                </div>
                                <div className="col-span-2 text-center font-mono text-xs text-ink-muted truncate">
                                    {file.mode}
                                </div>
                                <div className="col-span-2 text-right text-xs text-ink-muted truncate">
                                    {file.mod_time || '-'}
                                </div>
                                <div className="col-span-2 flex justify-end">
                                    {!file.is_dir && canDownload && (
                                        <button
                                            onClick={(e) => {
                                                e.stopPropagation();
                                                startDownload(file.name);
                                            }}
                                            disabled={downloading === file.name}
                                            className="inline-flex items-center gap-1.5 px-2.5 py-1 text-xs text-ink-muted hover:text-info/85 dark:hover:text-info/85 bg-elevated/50 hover:bg-elevated dark:hover:bg-surface/10 border border-border dark:border-white/5 rounded-md transition-colors disabled:opacity-60 disabled:cursor-wait"
                                            title="Download"
                                        >
                                            <ArrowDownTrayIcon className={clsx('w-3.5 h-3.5', downloading === file.name && 'animate-pulse')} />
                                            <span>{downloading === file.name ? 'Starting…' : 'Download'}</span>
                                        </button>
                                    )}
                                </div>
                            </div>
                        ))}
                    </div>
                )}
            </div>
        </div>
    );
};
