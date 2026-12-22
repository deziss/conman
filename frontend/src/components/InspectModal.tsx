import { Fragment } from 'react';
import { Dialog, Transition } from '@headlessui/react';
import { XMarkIcon, CodeBracketIcon } from '@heroicons/react/24/solid';

interface InspectModalProps {
  isOpen: boolean;
  onClose: () => void;
  title: string;
  data: any;
}

export const InspectModal = ({ isOpen, onClose, title, data }: InspectModalProps) => {
  return (
    <Transition.Root show={isOpen} as={Fragment}>
      <Dialog as="div" className="relative z-50" onClose={onClose}>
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

        <div className="fixed inset-0 z-10 overflow-y-auto w-screen">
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
              <Dialog.Panel className="relative transform overflow-hidden rounded-lg text-left shadow-xl transition-all sm:my-8 sm:w-full sm:max-w-4xl h-[80vh] flex flex-col">
                <div className="h-full flex flex-col p-0 rounded-ui bg-surface border border-border/50 shadow-2xl overflow-hidden">
                    <div className="flex items-center justify-between px-6 py-4 border-b border-border bg-elevated/50">
                        <Dialog.Title as="h3" className="text-xl font-bold leading-6 text-ink flex items-center">
                            <CodeBracketIcon className="w-5 h-5 mr-2 text-ice" />
                            {title}
                        </Dialog.Title>
                        <button
                            type="button"
                            aria-label="Close"
                            className="text-ink-muted p-1 rounded-lg hover:bg-elevated dark:hover:bg-surface/5 transition-colors"
                            onClick={onClose}
                        >
                            <XMarkIcon className="w-6 h-6" aria-hidden="true" />
                        </button>
                    </div>
                    
                    <div className="flex-1 overflow-auto p-6 bg-canvas text-ink font-mono text-xs leading-relaxed">
                        <pre className="whitespace-pre-wrap break-all">
                            {JSON.stringify(data, null, 2)}
                        </pre>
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
