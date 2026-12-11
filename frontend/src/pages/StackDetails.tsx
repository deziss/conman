import { useState, useEffect, useRef } from 'react';
import { useParams, useNavigate } from 'react-router-dom';
import api from '../services/api';
import { useHostCapability } from '../lib/containerActions';
import toast from 'react-hot-toast';
import { CubeIcon, ArrowLeftIcon, StopIcon, ArrowPathIcon } from '@heroicons/react/24/solid';
import { ClipboardDocumentIcon, CheckIcon, BoltIcon } from '@heroicons/react/24/outline';
import {
    buildStackUpdatePayload,
    isEnvAvailable,
    mergeStackEnvironment,
    type Stack,
    type StackEnvironmentState
} from '../utils/stackEnv';

export const StackDetails = () => {
    const { id } = useParams();
    // Stack actions run on the current host; the capability check falls back to it.
    const composeCap = useHostCapability(null, 'compose.apply');
    const navigate = useNavigate();
    const [stack, setStack] = useState<Stack | null>(null);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<string | null>(null);
    const [activeTab, setActiveTab] = useState<'containers' | 'config' | 'gitops'>('containers');
    const [copied, setCopied] = useState(false);
    const [triggering, setTriggering] = useState(false);
    
    // Edit State
    const [editCompose, setEditCompose] = useState('');
    const [editEnv, setEditEnv] = useState('');
    // null => the .env could not be read (no stacks_secrets:read, or a failed request)
    const [envState, setEnvState] = useState<StackEnvironmentState>(null);
    const [saving, setSaving] = useState(false);
    const envAvailable = isEnvAvailable(envState);

    // Refs so the 5s poll (which closes over the initial render) sees current values,
    // and so it can never clobber in-flight saves or the user's unsaved edits.
    const savingRef = useRef(false);
    const dirtyRef = useRef(false);
    // Generation guard: only the newest fetch may apply its response (poll race protection)
    const fetchGenRef = useRef(0);

    const fetchStack = async () => {
        const gen = ++fetchGenRef.current;
        const currentId = id;
        try {
            const stackResponse = await api.get(`/stacks/${currentId}`);
            let envContent: StackEnvironmentState = null;
            try {
                const environmentResponse = await api.get(`/stacks/${currentId}/environment`);
                const raw = environmentResponse.data?.env_content;
                // A missing key means we did not really read the file; keep it unavailable.
                if (typeof raw === 'string') envContent = raw;
            } catch (environmentError) {
                console.warn('Failed to load stack environment', environmentError);
            }
            const data = mergeStackEnvironment(
                stackResponse.data,
                envContent
            );
            if (gen !== fetchGenRef.current) return;
            // Ignore late responses that no longer match the route
            if (data?.ID != null && String(data.ID) !== String(currentId)) return;
            setStack(data);
            setEnvState(envContent);
            setError(null);
            // Only seed the editors when the user has nothing in flight and no unsaved edits
            if (!savingRef.current && !dirtyRef.current) {
                setEditCompose(data.ComposeContent);
                if (isEnvAvailable(envContent)) setEditEnv(envContent);
            }
        } catch (error) {
            console.error('Failed to load stack details', error);
            if (gen !== fetchGenRef.current) return;
            setError('Failed to load stack details. Check your connection and try again.');
        } finally {
            if (gen === fetchGenRef.current) setLoading(false);
        }
    };

    useEffect(() => {
        dirtyRef.current = false;
        setError(null);
        fetchStack();
        const interval = setInterval(fetchStack, 5000);
        return () => clearInterval(interval);
    }, [id]);

    const handleSave = async () => {
        if (!composeCap.supported) {
          toast.error(composeCap.reason ?? "Stack updates are not supported by this host");
          return;
        }
        savingRef.current = true;
        setSaving(true);
        try {
            await api.put(`/stacks/${id}`, buildStackUpdatePayload({
                name: stack?.Name, // Name doesn't change
                composeContent: editCompose,
                envText: editEnv,
                envAvailable
            }));
            toast.success('Configuration saved. Redeploying...');
            dirtyRef.current = false;
            fetchStack();
        } catch {
            toast.error('Failed to save configuration');
        } finally {
            savingRef.current = false;
            setSaving(false);
        }
    };
    
    const handleTriggerWebhook = async () => {
        if (!composeCap.supported) {
          toast.error(composeCap.reason ?? "Stack deployment is not supported by this host");
          return;
        }
        setTriggering(true);
        try {
            await api.post(`/stacks/${id}/webhook`);
            toast.success('Deployment triggered successfully via webhook!');
            fetchStack();
        } catch {
            toast.error('Failed to trigger webhook deployment');
        } finally {
            setTriggering(false);
        }
    };

    const copyWebhookUrl = (url: string) => {
        navigator.clipboard.writeText(url);
        setCopied(true);
        toast.success('Webhook URL copied to clipboard');
        setTimeout(() => setCopied(false), 2500);
    };

    const handleStop = async () => {
        if (!composeCap.supported) {
          toast.error(composeCap.reason ?? "Stack actions are not supported by this host");
          return;
        }
        try {
            await api.post(`/stacks/${id}/stop`);
            toast.success('Stopping stack...');
            fetchStack();
        } catch {
            toast.error('Failed to stop stack');
        }
    };

    if (loading) return <div className="p-6 text-center text-ink-muted">Loading...</div>;
    if (error && !stack) return (
        <div className="p-6">
            <div className="max-w-md mx-auto mt-10 text-center rounded-2xl border border-critical/30 bg-critical/5 p-8 space-y-4">
                <p className="text-sm text-critical font-medium">{error}</p>
                <button
                    onClick={() => { setError(null); setLoading(true); fetchStack(); }}
                    className="inline-flex items-center gap-2 px-4 py-2 bg-copper hover:bg-copper-strong text-copper-on rounded-lg text-sm font-medium transition-colors"
                >
                    <ArrowPathIcon className="w-4 h-4" /> Retry
                </button>
            </div>
        </div>
    );
    if (!stack) return <div className="p-6 text-center text-ink-muted">Stack not found</div>;

    return (
        <div className="p-6 space-y-6 animate-fade-in">
            {/* Header */}
            <div className="flex items-center gap-4">
                <button onClick={() => navigate('/stacks')} className="p-2 hover:bg-elevated dark:hover:bg-surface/5 rounded-full text-ink-muted">
                    <ArrowLeftIcon className="w-5 h-5" />
                </button>
                <div>
                     <h1 className="text-2xl font-bold text-ink flex items-center gap-2">
                        <CubeIcon className="w-8 h-8 text-info" />
                        {stack.Name}
                    </h1>
                     <div className="flex items-center gap-2 mt-1">
                        <span className={`px-2 py-0.5 rounded-full text-xs font-bold uppercase tracking-wide ${
                            stack.Status === 'active' ? 'bg-healthy/10 text-healthy dark:bg-healthy/20 dark:text-healthy' :
                            stack.Status === 'deploying' || stack.Status === 'updating' ? 'bg-info/10 text-info dark:bg-info/20 dark:text-info animate-pulse' :
                            stack.Status === 'error' ? 'bg-critical/10 text-critical dark:bg-critical/20 dark:text-critical' :
                            'bg-elevated text-ink-muted'
                        }`}>
                            {stack.Status}
                        </span>
                        <span className="text-xs text-ink-muted">Created {new Date(stack.CreatedAt).toLocaleString()}</span>
                    </div>
                </div>
                <div className="ml-auto flex items-center gap-2">
                     <button 
                        onClick={handleTriggerWebhook}
                        disabled={triggering || stack.Status === 'deploying' || stack.Status === 'updating' || !composeCap.supported}
                        className="flex items-center gap-2 px-3.5 py-1.5 bg-copper hover:bg-copper-strong text-copper-on rounded-lg transition-colors text-sm font-medium shadow-sm disabled:opacity-50"
                        title="Trigger Instant Zero-Downtime Redeploy"
                     >
                        <ArrowPathIcon className={`w-4 h-4 ${triggering ? 'animate-spin' : ''}`} />
                        <span>{triggering ? 'Triggering...' : 'Redeploy'}</span>
                    </button>
                     <button onClick={handleStop} disabled={!composeCap.supported} title={composeCap.supported ? undefined : composeCap.reason} className="flex items-center gap-2 px-3 py-1.5 bg-critical/10 text-critical dark:bg-critical/10 dark:text-critical hover:bg-critical/20 rounded-lg transition-colors text-sm font-medium">
                        <StopIcon className="w-4 h-4" /> Stop
                    </button>
                </div>
            </div>
            
            {error && stack && (
                <div className="bg-critical/10 border border-critical/30 p-3 rounded-lg flex items-center justify-between gap-3 text-sm text-critical">
                    <span>{error} Showing last known state.</span>
                    <button
                        onClick={() => { setError(null); fetchStack(); }}
                        className="shrink-0 inline-flex items-center gap-1.5 px-3 py-1 rounded-lg bg-critical/20 hover:bg-critical/30 font-medium transition-colors"
                    >
                        <ArrowPathIcon className="w-3.5 h-3.5" /> Retry
                    </button>
                </div>
            )}

            {stack.Message && (
                 <div className="bg-elevated dark:bg-black/20 p-3 rounded-lg border border-border dark:border-white/5 font-mono text-sm text-ink-muted">
                    {stack.Message}
                </div>
            )}

            {/* Tabs */}
            <div className="flex border-b border-border">
                <button 
                    onClick={() => setActiveTab('containers')}
                    className={`px-4 py-2 text-sm font-medium border-b-2 transition-colors ${activeTab === 'containers' ? 'border-ice text-ice' : 'border-transparent text-ink-muted hover:text-ink'}`}
                >
                    Containers ({stack.containers?.length || 0})
                </button>
                <button 
                    onClick={() => setActiveTab('config')}
                    className={`px-4 py-2 text-sm font-medium border-b-2 transition-colors ${activeTab === 'config' ? 'border-ice text-ice' : 'border-transparent text-ink-muted hover:text-ink'}`}
                >
                    Configuration
                </button>
                <button 
                    onClick={() => setActiveTab('gitops')}
                    className={`flex items-center gap-1.5 px-4 py-2 text-sm font-medium border-b-2 transition-colors ${activeTab === 'gitops' ? 'border-ice text-ice' : 'border-transparent text-ink-muted hover:text-ink'}`}
                >
                    <BoltIcon className="w-4 h-4 text-warning" />
                    <span>GitOps & Webhook</span>
                </button>
            </div>

            {/* Content */}
            {activeTab === 'containers' && (
                <div className="bg-surface border border-border rounded-xl overflow-hidden shadow-sm">
                    <table className="w-full text-left text-sm">
                        <thead className="bg-elevated dark:bg-surface/5 border-b border-border">
                            <tr>
                                <th className="px-6 py-3 font-semibold text-ink">Service</th>
                                <th className="px-6 py-3 font-semibold text-ink">Container Name</th>
                                <th className="px-6 py-3 font-semibold text-ink">State</th>
                                <th className="px-6 py-3 font-semibold text-ink">Ports</th>
                            </tr>
                        </thead>
                        <tbody className="divide-y divide-border dark:divide-white/5">
                            {stack.containers?.map((c) => (
                                <tr key={c.Name} className="hover:bg-elevated dark:hover:bg-surface/5 transition-colors">
                                    <td className="px-6 py-3 font-medium text-ink">{c.Service}</td>
                                    <td className="px-6 py-3 text-ink-muted font-mono text-xs">{c.Name}</td>
                                    <td className="px-6 py-3">
                                        <span className={`px-2 py-0.5 rounded-full text-xs font-bold uppercase ${c.State === 'running' ? 'bg-healthy/10 text-healthy dark:bg-healthy/20 dark:text-healthy' : 'bg-elevated text-ink-muted'}`}>
                                            {c.State}
                                        </span>
                                    </td>
                                    <td className="px-6 py-3 text-ink-muted text-xs">
                                        {c.Publishers?.map(p => (
                                            <div key={p.PublishedPort}>{p.PublishedPort}:{p.TargetPort}/{p.Protocol}</div>
                                        ))}
                                    </td>
                                </tr>
                            ))}
                            {(!stack.containers || stack.containers.length === 0) && (
                                <tr>
                                    <td colSpan={4} className="px-6 py-8 text-center text-ink-muted">
                                        No active containers found.
                                    </td>
                                </tr>
                            )}
                        </tbody>
                    </table>
                </div>
            )}

            {activeTab === 'config' && (
                <div className="grid grid-cols-1 lg:grid-cols-2 gap-6 h-[600px]">
                    <div className="flex flex-col space-y-2">
                        <label className="text-sm font-medium text-ink flex justify-between items-center">
                            docker-compose.yml
                            <span className="text-xs text-ink-muted">YAML</span>
                        </label>
                        <textarea 
                            value={editCompose}
                            onChange={e => { dirtyRef.current = true; setEditCompose(e.target.value); }}
                            className="flex-1 w-full bg-canvas text-ink font-mono text-xs p-4 rounded-xl border border-border outline-none focus:ring-2 focus:ring-ice resize-none leading-relaxed"
                            spellCheck={false}
                        />
                    </div>
                     <div className="flex flex-col space-y-2">
                        <label className="text-sm font-medium text-ink flex justify-between items-center">
                            .env
                            <span className="text-xs text-ink-muted">KEY=VALUE</span>
                        </label>
                        <textarea 
                            value={editEnv}
                            onChange={e => { dirtyRef.current = true; setEditEnv(e.target.value); }}
                            disabled={!envAvailable}
                            placeholder={envAvailable ? '' : 'Environment unavailable'}
                            aria-label=".env content"
                            className={`flex-1 w-full font-mono text-xs p-4 rounded-xl border outline-none focus:ring-2 focus:ring-ice resize-none leading-relaxed ${
                                envAvailable
                                    ? 'bg-canvas text-ink border-border'
                                    : 'bg-elevated/50 text-ink-muted border-border/60 cursor-not-allowed'
                            }`}
                            spellCheck={false}
                        />
                        {!envAvailable && (
                            <p className="text-xs text-warning" role="note">
                                You don&apos;t have permission to view or edit this stack&apos;s <code className="font-mono">.env</code>
                                {' '}(requires the <code className="font-mono">stacks_secrets:read</code> permission). Saving will keep the
                                existing <code className="font-mono">.env</code> exactly as it is.
                            </p>
                        )}
                        <div className="pt-4 flex justify-end">
                            <button 
                                onClick={handleSave} 
                                disabled={saving || !composeCap.supported}
                                className={`flex items-center gap-2 px-6 py-2 bg-copper hover:bg-copper-strong text-copper-on rounded-lg font-medium shadow-lg shadow-copper/30 transition-all ${saving ? 'opacity-50 cursor-not-allowed' : ''}`}
                            >
                                {saving ? 'Deploying...' : 'Save & Redeploy'}
                            </button>
                        </div>
                    </div>
                </div>
            )}

            {activeTab === 'gitops' && (
                <div className="space-y-6">
                    <div className="bg-surface border border-border rounded-2xl p-6 shadow-sm">
                        <div className="flex items-center justify-between mb-4 flex-wrap gap-4">
                            <div>
                                <h3 className="text-lg font-bold text-ink flex items-center gap-2">
                                    <BoltIcon className="w-5 h-5 text-warning" />
                                    Continuous Deployment Webhook
                                </h3>
                                <p className="text-xs text-ink-muted mt-1">
                                    Trigger automated zero-downtime stack redeployments from GitHub Actions, GitLab CI, or Webhook notifications.
                                </p>
                            </div>
                            <button
                                onClick={handleTriggerWebhook}
                                disabled={triggering || stack.Status === 'deploying' || stack.Status === 'updating' || !composeCap.supported}
                                className="inline-flex items-center gap-2 px-4 py-2 text-xs font-semibold text-copper-on bg-copper hover:bg-copper-strong rounded-xl transition-all shadow-md shadow-copper/20 disabled:opacity-50"
                            >
                                <ArrowPathIcon className={`w-4 h-4 ${triggering ? 'animate-spin' : ''}`} />
                                <span>Test Webhook Trigger</span>
                            </button>
                        </div>

                        <div className="space-y-2 mt-4">
                            <label className="text-xs font-bold uppercase tracking-wider text-ink-muted">
                                Webhook Endpoint URL
                            </label>
                            <div className="flex items-center gap-2">
                                <div className="flex-1 px-4 py-2.5 bg-elevated/80 border border-border rounded-xl font-mono text-xs text-info truncate select-all">
                                    {`${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`}
                                </div>
                                <button
                                    onClick={() => copyWebhookUrl(`${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`)}
                                    className="inline-flex items-center gap-1.5 px-4 py-2.5 text-xs font-medium text-ink bg-elevated dark:bg-surface/5 hover:bg-border dark:hover:bg-surface/10 rounded-xl transition-colors border border-border"
                                >
                                    {copied ? (
                                        <>
                                            <CheckIcon className="w-4 h-4 text-healthy" />
                                            <span>Copied!</span>
                                        </>
                                    ) : (
                                        <>
                                            <ClipboardDocumentIcon className="w-4 h-4" />
                                            <span>Copy URL</span>
                                        </>
                                    )}
                                </button>
                            </div>
                            <p className="text-[11px] text-ink-muted mt-1">
                                An unauthenticated POST request to this endpoint will instantly trigger <code className="font-mono text-ink">docker compose up -d</code>.
                            </p>
                        </div>
                    </div>

                    <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
                        {/* cURL Example */}
                        <div className="bg-surface border border-border rounded-2xl p-6 shadow-sm flex flex-col justify-between">
                            <div>
                                <h4 className="text-sm font-bold text-ink mb-1">Trigger via cURL / CLI</h4>
                                <p className="text-xs text-ink-muted mb-3">Execute anytime from your terminal or custom deployment script.</p>
                                <div className="p-3 bg-canvas text-healthy font-mono text-xs rounded-xl overflow-x-auto border border-border leading-relaxed">
                                    curl -X POST {`${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`}
                                </div>
                            </div>
                            <div className="mt-4 pt-3 border-t border-border dark:border-white/5 flex justify-end">
                                <button
                                    onClick={() => copyWebhookUrl(`curl -X POST ${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`)}
                                    className="text-xs text-ice hover:underline flex items-center gap-1"
                                >
                                    <ClipboardDocumentIcon className="w-3.5 h-3.5" />
                                    Copy cURL command
                                </button>
                            </div>
                        </div>

                        {/* GitHub Actions Workflow Example */}
                        <div className="bg-surface border border-border rounded-2xl p-6 shadow-sm flex flex-col justify-between">
                            <div>
                                <h4 className="text-sm font-bold text-ink mb-1">GitHub Actions Step</h4>
                                <p className="text-xs text-ink-muted mb-3">Add to your CI pipeline on merge to main.</p>
                                <div className="p-3 bg-canvas text-info font-mono text-[11px] rounded-xl overflow-x-auto border border-border leading-relaxed">
{`- name: Trigger Conman Deploy
  run: |
    curl -X POST ${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`}
                                </div>
                            </div>
                            <div className="mt-4 pt-3 border-t border-border dark:border-white/5 flex justify-end">
                                <button
                                    onClick={() => copyWebhookUrl(`- name: Trigger Conman Deploy
  run: |
    curl -X POST ${window.location.origin}/api/v1/webhooks/stacks/${stack.ID}`)}
                                    className="text-xs text-ice hover:underline flex items-center gap-1"
                                >
                                    <ClipboardDocumentIcon className="w-3.5 h-3.5" />
                                    Copy YAML snippet
                                </button>
                            </div>
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
};

