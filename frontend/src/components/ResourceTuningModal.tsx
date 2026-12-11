import { Fragment, useState, useEffect } from 'react';
import { Dialog, Transition } from '@headlessui/react';
import { CpuChipIcon, WrenchScrewdriverIcon, BoltIcon, XMarkIcon } from '@heroicons/react/24/outline';
import clsx from 'clsx';
import api from '../services/api';
import { useHostCapability } from '../lib/containerActions';
import { toast } from 'react-hot-toast';

interface ResourceTuningModalProps {
  isOpen: boolean;
  onClose: () => void;
  onSuccess: () => void;
  containerId: string;
  containerName: string;
  currentHostId?: string;
  currentHostConfig?: {
    Memory?: number;
    MemorySwap?: number;
    CpuQuota?: number;
    CpuPeriod?: number;
    CpuShares?: number;
    RestartPolicy?: {
      Name?: string;
    };
  };
}

export const ResourceTuningModal = ({
  isOpen,
  onClose,
  onSuccess,
  containerId,
  containerName,
  currentHostId,
  currentHostConfig,
}: ResourceTuningModalProps) => {
  // Memory in MB (0 = unlimited)
  const [memoryMB, setMemoryMB] = useState<number>(0);
  // Memory Swap in MB (-1 = unlimited, 0 = unset)
  const [memorySwapMB, setMemorySwapMB] = useState<number>(0);
  // CPU cores limit (0 = unlimited)
  const [cpuCores, setCpuCores] = useState<number>(0);
  // CPU Shares
  const [cpuShares, setCpuShares] = useState<number>(1024);
  // Restart Policy
  const [restartPolicy, setRestartPolicy] = useState<string>('unless-stopped');
  const [loading, setLoading] = useState<boolean>(false);
  // Live updates need container.update on this host; show the agent's reason instead of a failing submit.
  const updateCap = useHostCapability(currentHostId, 'container.update');
  const updateReason = updateCap.supported ? undefined : (updateCap.reason ?? 'Live resource updates are not supported by this host');

  // Sync with current container config when modal opens
  useEffect(() => {
    if (isOpen && currentHostConfig) {
      const memBytes = currentHostConfig.Memory || 0;
      setMemoryMB(memBytes > 0 ? Math.round(memBytes / (1024 * 1024)) : 0);

      const swapBytes = currentHostConfig.MemorySwap || 0;
      if (swapBytes === -1) {
        setMemorySwapMB(-1);
      } else if (swapBytes > 0) {
        setMemorySwapMB(Math.round(swapBytes / (1024 * 1024)));
      } else {
        setMemorySwapMB(0);
      }

      const quota = currentHostConfig.CpuQuota || 0;
      const period = currentHostConfig.CpuPeriod || 100000;
      if (quota > 0 && period > 0) {
        setCpuCores(parseFloat((quota / period).toFixed(2)));
      } else {
        setCpuCores(0);
      }

      setCpuShares(currentHostConfig.CpuShares || 1024);
      setRestartPolicy(currentHostConfig.RestartPolicy?.Name || 'unless-stopped');
    }
  }, [isOpen, currentHostConfig]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (updateReason) {
      toast.error(updateReason);
      return;
    }
    setLoading(true);
    const toastId = toast.loading('Applying live resource limits...');

    try {
      const payload: Record<string, any> = {
        memory: memoryMB > 0 ? memoryMB * 1024 * 1024 : 0,
        memory_swap: memorySwapMB === -1 ? -1 : memorySwapMB > 0 ? memorySwapMB * 1024 * 1024 : 0,
        cpu_shares: cpuShares > 0 ? cpuShares : 1024,
        restart_policy: restartPolicy,
      };

      if (cpuCores > 0) {
        payload.cpu_period = 100000;
        payload.cpu_quota = Math.round(cpuCores * 100000);
      } else {
        payload.cpu_period = 100000;
        payload.cpu_quota = 0; // unlimited
      }

      const endpoint = currentHostId
        ? `/agents/${currentHostId}/containers/${containerId}/update`
        : `/containers/${containerId}/update`;

      const response = await api.post(endpoint, payload);

      if (response.data?.warnings && response.data.warnings.length > 0) {
        toast(response.data.warnings.join(', '), { icon: '⚠️', id: toastId });
      } else {
        toast.success('Container resource limits updated live!', { id: toastId });
      }

      onSuccess();
      onClose();
    } catch (error: any) {
      console.error('Failed to update container resources', error);
      const msg = error?.response?.data?.message || error?.response?.data?.error || error.message || 'Update failed';
      toast.error(`Resource update failed: ${msg}`, { id: toastId });
    } finally {
      setLoading(false);
    }
  };

  return (
    <Transition.Root show={isOpen} as={Fragment}>
      <Dialog as="div" className="relative z-50" onClose={() => { if (!loading) onClose(); }}>
        <Transition.Child
          as={Fragment}
          enter="ease-out duration-300"
          enterFrom="opacity-0"
          enterTo="opacity-100"
          leave="ease-in duration-200"
          leaveFrom="opacity-100"
          leaveTo="opacity-0"
        >
          <div className="fixed inset-0 bg-scrim/60 backdrop-blur-sm transition-opacity" />
        </Transition.Child>

        <div className="fixed inset-0 z-10 overflow-y-auto">
          <div className="flex min-h-full items-end justify-center p-4 text-center sm:items-center sm:p-0">
            <Transition.Child
              as={Fragment}
              enter="ease-out duration-300"
              enterFrom="opacity-0 translate-y-4 sm:translate-y-0 sm:scale-95"
              enterTo="opacity-100 translate-y-0 sm:scale-100"
              leave="ease-in duration-200"
              leaveFrom="opacity-100 translate-y-0 sm:scale-100"
              leaveTo="opacity-0 translate-y-4 sm:translate-y-0 sm:scale-95"
            >
              <Dialog.Panel className="relative transform overflow-hidden rounded-2xl text-left shadow-2xl transition-all sm:my-8 sm:w-full sm:max-w-xl border border-border bg-surface">
                <form onSubmit={handleSubmit}>
                  {updateReason && (
                    <div className="mx-6 mt-4 rounded-lg border border-warning/30 bg-warning/10 px-4 py-3 text-sm text-warning">
                      {updateReason}
                    </div>
                  )}
                  {/* Header */}
                  <div className="p-6 pb-4 border-b border-border flex items-center justify-between">
                    <div className="flex items-center space-x-3">
                      <div className="p-2.5 bg-info/10 dark:bg-info/20 border border-info/30 rounded-xl">
                        <WrenchScrewdriverIcon className="w-6 h-6 text-info" />
                      </div>
                      <div>
                        <Dialog.Title as="h3" className="text-lg font-bold text-ink">
                          Live Resource Tuning
                        </Dialog.Title>
                        <p className="text-xs text-ink-muted">
                          Container: <span className="font-mono text-info font-semibold">{containerName}</span>
                        </p>
                      </div>
                    </div>
                    <button
                      type="button"
                      disabled={loading}
                      onClick={onClose}
                      className="p-1 rounded-lg text-ink-muted transition-colors"
                    >
                      <XMarkIcon className="w-5 h-5" />
                    </button>
                  </div>

                  {/* Body */}
                  <div className="p-6 space-y-6">
                    {/* Zero-Downtime Guarantee Callout */}
                    <div className="p-3.5 rounded-xl bg-healthy/10 border border-healthy/20 flex items-start space-x-3">
                      <BoltIcon className="w-5 h-5 text-healthy flex-shrink-0 mt-0.5" />
                      <div className="text-xs text-healthy leading-relaxed">
                        <strong>Zero-Downtime Cgroups Update:</strong> Changes apply instantly via <code className="font-mono bg-healthy/20 px-1 py-0.5 rounded">docker update</code> without stopping, terminating, or recreating the running container.
                      </div>
                    </div>

                    {/* Memory Limit */}
                    <div className="space-y-2">
                      <div className="flex justify-between items-center">
                        <label className="text-xs font-bold uppercase tracking-wider text-ink">
                          Memory Limit (RAM)
                        </label>
                        <span className="text-xs font-mono font-semibold text-info">
                          {memoryMB === 0 ? 'Unlimited' : `${memoryMB} MB (${(memoryMB / 1024).toFixed(2)} GB)`}
                        </span>
                      </div>
                      <div className="grid grid-cols-5 gap-2 mb-2">
                        {[0, 256, 512, 1024, 2048].map((mb) => (
                          <button
                            type="button"
                            key={mb}
                            onClick={() => setMemoryMB(mb)}
                            className={clsx(
                              "py-1.5 px-2 text-xs rounded-lg border font-mono transition-all",
                              memoryMB === mb
                                ? "bg-copper text-on-accent border-copper font-bold shadow-sm"
                                : "bg-elevated text-ink border-border hover:border-ice"
                            )}
                          >
                            {mb === 0 ? 'Unlimited' : `${mb}MB`}
                          </button>
                        ))}
                      </div>
                      <div className="flex items-center space-x-2">
                        <input
                          type="number"
                          min="0"
                          step="64"
                          value={memoryMB}
                          onChange={(e) => setMemoryMB(Math.max(0, parseInt(e.target.value) || 0))}
                          className="flex-1 px-3 py-2 bg-elevated border border-border rounded-xl text-sm font-mono text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                          placeholder="Enter custom RAM limit in MB (0 for unlimited)"
                        />
                        <span className="text-xs font-mono text-ink-muted">MB</span>
                      </div>
                    </div>

                    {/* CPU Limit */}
                    <div className="space-y-2">
                      <div className="flex justify-between items-center">
                        <label className="text-xs font-bold uppercase tracking-wider text-ink">
                          CPU Cores Allocation
                        </label>
                        <span className="text-xs font-mono font-semibold text-ice">
                          {cpuCores === 0 ? 'Unlimited' : `${cpuCores} Core${cpuCores > 1 ? 's' : ''}`}
                        </span>
                      </div>
                      <div className="grid grid-cols-5 gap-2 mb-2">
                        {[0, 0.5, 1, 2, 4].map((cores) => (
                          <button
                            type="button"
                            key={cores}
                            onClick={() => setCpuCores(cores)}
                            className={clsx(
                              "py-1.5 px-2 text-xs rounded-lg border font-mono transition-all",
                              cpuCores === cores
                                ? "bg-ice text-on-accent border-ice font-bold shadow-sm"
                                : "bg-elevated text-ink border-border hover:border-ice"
                            )}
                          >
                            {cores === 0 ? 'Unlimited' : `${cores} Core`}
                          </button>
                        ))}
                      </div>
                      <div className="flex items-center space-x-2">
                        <input
                          type="number"
                          min="0"
                          max="128"
                          step="0.1"
                          value={cpuCores}
                          onChange={(e) => setCpuCores(Math.max(0, parseFloat(e.target.value) || 0))}
                          className="flex-1 px-3 py-2 bg-elevated border border-border rounded-xl text-sm font-mono text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                          placeholder="CPU limit (e.g. 1.5, 0 = unlimited)"
                        />
                        <span className="text-xs font-mono text-ink-muted">Cores</span>
                      </div>
                    </div>

                    {/* CPU Shares & Restart Policy */}
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                      <div className="space-y-1.5">
                        <label className="text-xs font-bold uppercase tracking-wider text-ink">
                          CPU Relative Shares
                        </label>
                        <input
                          type="number"
                          min="2"
                          max="262144"
                          value={cpuShares}
                          onChange={(e) => setCpuShares(parseInt(e.target.value) || 1024)}
                          className="w-full px-3 py-2 bg-elevated border border-border rounded-xl text-sm font-mono text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                          placeholder="Default 1024"
                        />
                        <p className="text-[10px] text-ink-muted">Relative weight (2 - 262144, standard: 1024)</p>
                      </div>

                      <div className="space-y-1.5">
                        <label className="text-xs font-bold uppercase tracking-wider text-ink">
                          Restart Policy
                        </label>
                        <select
                          value={restartPolicy}
                          onChange={(e) => setRestartPolicy(e.target.value)}
                          className="w-full px-3 py-2 bg-elevated border border-border rounded-xl text-sm text-ink focus:outline-none focus:ring-2 focus:ring-ice"
                        >
                          <option value="unless-stopped">Unless Stopped</option>
                          <option value="always">Always</option>
                          <option value="on-failure">On Failure</option>
                          <option value="no">Never (No)</option>
                        </select>
                        <p className="text-[10px] text-ink-muted">How Docker restarts this container upon host boot/crash</p>
                      </div>
                    </div>
                  </div>

                  {/* Footer */}
                  <div className="p-6 pt-4 border-t border-border flex items-center justify-end space-x-3 bg-elevated/50">
                    <button
                      type="button"
                      disabled={loading}
                      onClick={onClose}
                      className="px-4 py-2 text-sm font-medium text-ink-muted hover:bg-elevated dark:hover:bg-elevated rounded-xl transition-colors"
                    >
                      Cancel
                    </button>
                    <button
                      type="submit"
                      disabled={loading || !!updateReason}
                      className="inline-flex items-center gap-2 px-5 py-2.5 text-sm font-semibold text-on-accent bg-copper hover:bg-copper-strong rounded-xl transition-all shadow-md shadow-copper/25 disabled:opacity-50"
                    >
                      {loading ? (
                        <div className="w-4 h-4 border-2 border-on-accent/40 border-t-on-accent rounded-full animate-spin" />
                      ) : (
                        <CpuChipIcon className="w-4 h-4" />
                      )}
                      <span>{loading ? 'Applying Changes...' : 'Apply Live Limits'}</span>
                    </button>
                  </div>
                </form>
              </Dialog.Panel>
            </Transition.Child>
          </div>
        </div>
      </Dialog>
    </Transition.Root>
  );
};
