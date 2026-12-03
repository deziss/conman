import { Fragment, useEffect, useState } from 'react';
import { Dialog, Transition } from '@headlessui/react';
import { ExclamationTriangleIcon, InformationCircleIcon } from '@heroicons/react/24/outline';
import clsx from 'clsx';

interface ConfirmModalProps {
  isOpen: boolean;
  onClose: () => void;
  onConfirm: () => void | Promise<void>;
  title: string;
  message: string;
  confirmText?: string;
  loadingText?: string;
  cancelText?: string;
  isDestructive?: boolean;
  isLoading?: boolean;
}

export const ConfirmModal = ({
  isOpen,
  onClose,
  onConfirm,
  title,
  message,
  confirmText = 'Confirm',
  loadingText = 'Processing...',
  cancelText = 'Cancel',
  isDestructive = false,
  isLoading = false,
}: ConfirmModalProps) => {
  const [internalLoading, setInternalLoading] = useState(false);
  const [confirmError, setConfirmError] = useState<string | null>(null);
  const effectiveLoading = isLoading || internalLoading;

  // Reset the inline error whenever the dialog is (re)opened
  useEffect(() => {
    if (isOpen) setConfirmError(null);
  }, [isOpen]);

  const handleConfirm = async () => {
    setConfirmError(null);
    setInternalLoading(true);
    try {
      await onConfirm();
      // Success: close. Callers that track their own isOpen are unaffected (idempotent).
      onClose();
    } catch (err: any) {
      // Failure: keep the dialog open so the user sees the row is still there and why.
      setConfirmError(err?.message || err?.response?.data?.error || err?.response?.data || 'The action failed. Please try again.');
    } finally {
      setInternalLoading(false);
    }
  };

  return (
    <Transition.Root show={isOpen} as={Fragment}>
      <Dialog as="div" className="relative z-50" onClose={() => { if (!effectiveLoading) onClose(); }}>
        <Transition.Child
          as={Fragment}
          enter="ease-out duration-300"
          enterFrom="opacity-0"
          enterTo="opacity-100"
          leave="ease-in duration-200"
          leaveFrom="opacity-100"
          leaveTo="opacity-0"
        >
          <div className="fixed inset-0 bg-black/60 backdrop-blur-sm transition-opacity" />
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
              <Dialog.Panel className="relative transform overflow-hidden rounded-2xl text-left shadow-2xl transition-all sm:my-8 sm:w-full sm:max-w-lg border border-slate-200 dark:border-slate-700/60 bg-white dark:bg-slate-900">
                <div className="p-6">
                  <div className="sm:flex sm:items-start">
                    {isDestructive ? (
                      <div className="mx-auto flex h-12 w-12 flex-shrink-0 items-center justify-center rounded-2xl bg-rose-500/10 border border-rose-500/20 sm:mx-0 sm:h-11 sm:w-11">
                        <ExclamationTriangleIcon className="h-6 w-6 text-rose-500" aria-hidden="true" />
                      </div>
                    ) : (
                      <div className="mx-auto flex h-12 w-12 flex-shrink-0 items-center justify-center rounded-2xl bg-cyan-500/10 border border-cyan-500/20 sm:mx-0 sm:h-11 sm:w-11">
                        <InformationCircleIcon className="h-6 w-6 text-cyan-500" aria-hidden="true" />
                      </div>
                    )}
                    <div className={clsx("mt-3 text-center sm:mt-0 sm:text-left", "sm:ml-4")}>
                      <Dialog.Title as="h3" className="text-lg font-semibold text-slate-900 dark:text-slate-100">
                        {title}
                      </Dialog.Title>
                      <div className="mt-2">
                        <p className="text-sm text-slate-600 dark:text-slate-400 leading-relaxed">
                          {message}
                        </p>
                      </div>
                    </div>
                  </div>

                  {effectiveLoading && (
                    <div className="mt-4 p-3 rounded-xl bg-slate-50 dark:bg-slate-800/60 border border-slate-200 dark:border-slate-700/50 flex items-center space-x-3">
                      <div className="w-5 h-5 rounded-full border-2 border-slate-300 dark:border-slate-600 border-t-cyan-500 animate-spin flex-shrink-0" />
                      <div className="text-xs text-slate-600 dark:text-slate-300 font-medium">
                        Backend task running on agent host... Please wait.
                      </div>
                    </div>
                  )}

                  {confirmError && !effectiveLoading && (
                    <div
                      role="alert"
                      className="mt-4 p-3 rounded-xl bg-rose-500/10 border border-rose-500/30 flex items-start space-x-2 text-xs text-rose-600 dark:text-rose-400 font-medium"
                    >
                      <ExclamationTriangleIcon className="w-4 h-4 shrink-0 mt-0.5" aria-hidden="true" />
                      <span>{confirmError}</span>
                    </div>
                  )}

                  <div className="mt-6 sm:flex sm:flex-row-reverse gap-3">
                    <button
                      type="button"
                      disabled={effectiveLoading}
                      className={clsx(
                        "inline-flex w-full items-center justify-center rounded-xl px-4 py-2.5 text-sm font-semibold text-white shadow-sm sm:w-auto transition-all disabled:opacity-60 disabled:cursor-not-allowed",
                        isDestructive 
                          ? "bg-rose-600 hover:bg-rose-500 shadow-rose-500/20" 
                          : "bg-cyan-600 hover:bg-cyan-500 shadow-cyan-500/20"
                      )}
                      onClick={handleConfirm}
                    >
                      {effectiveLoading && (
                        <div className="w-4 h-4 border-2 border-white/40 border-t-white rounded-full animate-spin mr-2" />
                      )}
                      {effectiveLoading ? loadingText : confirmText}
                    </button>
                    <button
                      type="button"
                      disabled={effectiveLoading}
                      className="mt-3 inline-flex w-full justify-center rounded-xl bg-slate-100 dark:bg-white/5 px-4 py-2.5 text-sm font-semibold text-slate-700 dark:text-slate-300 shadow-sm ring-1 ring-inset ring-slate-300 dark:ring-white/10 hover:bg-slate-200 dark:hover:bg-white/10 sm:mt-0 sm:w-auto transition-all disabled:opacity-40 disabled:cursor-not-allowed"
                      onClick={onClose}
                    >
                      {cancelText}
                    </button>
                  </div>
                </div>
              </Dialog.Panel>
            </Transition.Child>
          </div>
        </div>
      </Dialog>
    </Transition.Root>
  );
};

export default ConfirmModal;
