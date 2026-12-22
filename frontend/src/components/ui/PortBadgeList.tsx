import React, { useState, useRef } from 'react';
import { createPortal } from 'react-dom';
import { parseContainerPorts, groupPortRanges, type FormattedPort, type PortRangeGroup } from '../../utils/ports';
import { ArrowTopRightOnSquareIcon, ClipboardDocumentIcon, CheckIcon, MagnifyingGlassIcon } from '@heroicons/react/24/outline';
import { clsx } from 'clsx';
import { toast } from 'react-hot-toast';
import { safeExternalUrl } from '../../lib/url';
import { useDialogA11y } from './useDialogA11y';

interface PortBadgeListProps {
  ports: any;
  host?: any;
  maxVisible?: number;
  className?: string;
  isCompact?: boolean;
}

interface ActiveModalState {
  title: string;
  subtitle?: string;
  ports: FormattedPort[];
}

export const PortBadgeList: React.FC<PortBadgeListProps> = ({
  ports,
  host,
  maxVisible = 2,
  className,
  isCompact = false,
}) => {
  const parsedPorts: FormattedPort[] = parseContainerPorts(ports, host);
  const groups: PortRangeGroup[] = groupPortRanges(parsedPorts);

  const [activeModalInfo, setActiveModalInfo] = useState<ActiveModalState | null>(null);
  const [searchTerm, setSearchTerm] = useState('');
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // Portals escape the React tree's focus order, so a hand-rolled modal like
  // this one needs the same plumbing <Dialog> would give it for free: trap Tab,
  // Escape to dismiss, move focus in on open and back out on close. The hook
  // also locks background scrolling, which this overlay previously did not.
  const modalRef = useRef<HTMLDivElement>(null);
  const closeModal = () => setActiveModalInfo(null);
  useDialogA11y({
    open: !!activeModalInfo,
    containerRef: modalRef,
    onClose: closeModal,
    closeOnOutsideClick: true,
  });

  if (groups.length === 0) {
    return <span className="text-ink-muted font-mono text-xs">-</span>;
  }

  const handleCopy = (text: string, id: string) => {
    navigator.clipboard.writeText(text);
    setCopiedId(id);
    toast.success('Copied to clipboard');
    setTimeout(() => setCopiedId(null), 2000);
  };

  const visibleGroups = groups.slice(0, maxVisible);
  const remainingGroups = groups.slice(maxVisible);
  const totalHiddenPorts = remainingGroups.reduce((acc, g) => acc + g.count, 0);

  // Filtered ports inside active modal
  const filteredModalPorts = activeModalInfo
    ? activeModalInfo.ports.filter((p) => {
        if (!searchTerm) return true;
        const q = searchTerm.toLowerCase();
        return (
          p.display.toLowerCase().includes(q) ||
          String(p.publicPort || '').includes(q) ||
          String(p.privatePort || '').includes(q) ||
          (p.type || '').toLowerCase().includes(q)
        );
      })
    : [];

  return (
    <div className={clsx('flex flex-wrap items-center gap-1.5', className)}>
      {visibleGroups.map((group) => {
        // Range badge (e.g. 41000-41008 (9))
        if (group.isRange) {
          return (
            <button
              key={group.id}
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                setSearchTerm('');
                setActiveModalInfo({
                  title: `Port Range: ${group.display}`,
                  subtitle: `${group.count} consecutive ports (${group.type.toUpperCase()})`,
                  ports: group.ports,
                });
              }}
              className={clsx(
                'inline-flex items-center gap-1 rounded font-mono font-medium transition-colors cursor-pointer select-none',
                'bg-info/10 text-info border border-info/30 hover:bg-info/25 dark:hover:bg-info/20 active:scale-95',
                isCompact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
              )}
              title={`Click to view all ${group.count} ports in range ${group.display}`}
            >
              <span>{group.display}</span>
              <span className="px-1 py-0.2 rounded-full text-[9px] font-bold bg-info/10 dark:bg-info/20 text-info">
                {group.count}
              </span>
            </button>
          );
        }

        // Single port - Clean native badge without any intrusive popup
        const port = group.ports[0];
        // The URL is built from host/IP-derived data, so it must be validated
        // before it can become an href; an unsafe value falls back to the plain
        // (non-clickable) badge below.
        const portUrl = safeExternalUrl(port.url ?? '');
        if (portUrl) {
          return (
            <a
              key={group.id}
              href={portUrl}
              target="_blank"
              rel="noopener noreferrer"
              className={clsx(
                'inline-flex items-center gap-1 rounded font-mono font-medium transition-colors select-text',
                'bg-info/10 text-info border border-info/30 hover:bg-info/25 dark:hover:bg-info/20 hover:text-info/85',
                isCompact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
              )}
              title={`Open ${portUrl}`}
              onClick={(e) => e.stopPropagation()}
            >
              <span>{port.display}</span>
              <ArrowTopRightOnSquareIcon className={isCompact ? 'w-2.5 h-2.5 text-info' : 'w-3 h-3 text-info'} />
            </a>
          );
        }

        // Unmapped single port (e.g. 5073/tcp)
        return (
          <span
            key={group.id}
            className={clsx(
              'inline-block rounded font-mono bg-elevated text-ink-muted border border-border select-text',
              isCompact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
            )}
          >
            {port.display}
          </span>
        );
      })}

      {/* Overflow Badge (+N more) */}
      {remainingGroups.length > 0 && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            setSearchTerm('');
            setActiveModalInfo({
              title: `All Exposed Ports (${parsedPorts.length} total)`,
              subtitle: `${groups.length} port mappings for this container`,
              ports: parsedPorts,
            });
          }}
          className={clsx(
            'inline-flex items-center gap-1 rounded font-mono font-semibold transition-all cursor-pointer active:scale-95',
            'bg-elevated/90 text-ink border border-border hover:bg-ice/10 hover:border-ice/30',
            isCompact ? 'px-1.5 py-0.5 text-[10px]' : 'px-2 py-0.5 text-[11px]'
          )}
          title={`Click to view all ${parsedPorts.length} ports`}
        >
          <span>+{totalHiddenPorts} more</span>
        </button>
      )}

      {/* Professional Centered Modal: Never blocks table rows or covers adjacent ports */}
      {activeModalInfo && typeof document !== 'undefined' && createPortal(
        <div className="fixed inset-0 z-[100] flex items-center justify-center p-4 bg-scrim/60 backdrop-blur-sm animate-fade-in">
          <div
            ref={modalRef}
            role="dialog"
            aria-modal="true"
            aria-labelledby="port-modal-title"
            tabIndex={-1}
            className="bg-surface border border-border rounded-ui shadow-2xl w-full max-w-md max-h-[80vh] flex flex-col overflow-hidden animate-scale-up focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ice"
          >
            {/* Header */}
            <div className="p-4 border-b border-border flex items-center justify-between">
              <div>
                <h3 id="port-modal-title" className="text-sm font-bold text-ink">
                  {activeModalInfo.title}
                </h3>
                {activeModalInfo.subtitle && (
                  <p className="text-xs text-ink-muted mt-0.5">
                    {activeModalInfo.subtitle}
                  </p>
                )}
              </div>
              <button
                type="button"
                onClick={() => setActiveModalInfo(null)}
                className="text-ink-muted hover:text-ink p-1 rounded-md text-sm transition-colors"
                title="Close (Esc)"
              >
                ✕
              </button>
            </div>

            {/* Filter and Copy Bar */}
            <div className="px-4 py-2.5 bg-elevated/80 border-b border-border flex items-center justify-between gap-2">
              <div className="relative flex-1">
                <MagnifyingGlassIcon className="w-3.5 h-3.5 absolute left-2.5 top-2 text-ink-muted" />
                <input
                  type="text"
                  placeholder="Search port or protocol..."
                  value={searchTerm}
                  onChange={(e) => setSearchTerm(e.target.value)}
                  className="w-full text-xs pl-8 pr-2 py-1 rounded-lg border border-border bg-elevated text-ink placeholder:text-ink-muted/60 focus:outline-none focus:ring-2 focus:ring-ice"
                  autoFocus
                />
              </div>
              <button
                type="button"
                onClick={() => handleCopy(activeModalInfo.ports.map((p) => p.display).join(', '), 'all')}
                className="inline-flex items-center gap-1 px-2.5 py-1 text-xs font-semibold rounded-md bg-elevated border border-border text-ink hover:bg-border transition-colors shrink-0 shadow-sm"
              >
                {copiedId === 'all' ? <CheckIcon className="w-3.5 h-3.5 text-healthy" /> : <ClipboardDocumentIcon className="w-3.5 h-3.5" />}
                <span>{copiedId === 'all' ? 'Copied' : 'Copy All'}</span>
              </button>
            </div>

            {/* Ports List */}
            <div className="p-3 overflow-y-auto flex-1 space-y-1.5 select-text">
              {filteredModalPorts.map((p, idx) => {
                const portUrl = safeExternalUrl(p.url ?? '');
                return (
                <div
                  key={idx}
                  className="flex items-center justify-between gap-2 p-2 rounded-lg bg-elevated/60 border border-border/60 text-xs font-mono select-text hover:border-border dark:hover:border-border transition-colors"
                >
                  <div className="flex items-center gap-2 select-text truncate">
                    <span className="px-1.5 py-0.5 rounded text-[10px] font-bold uppercase bg-elevated text-ink shrink-0">
                      {p.type || 'tcp'}
                    </span>
                    <span className="font-semibold text-ink select-text">
                      {p.display}
                    </span>
                  </div>

                  <div className="flex items-center gap-1.5 shrink-0">
                    {portUrl && (
                      <a
                        href={portUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="inline-flex items-center gap-1 text-[11px] font-sans font-semibold text-ice hover:underline px-2 py-0.5 rounded hover:bg-ice/10 dark:hover:bg-ice/10"
                      >
                        <span>Open</span>
                        <ArrowTopRightOnSquareIcon className="w-3 h-3" />
                      </a>
                    )}
                    <button
                      type="button"
                      onClick={() => handleCopy(p.display, `${p.display}-${idx}`)}
                      className="text-[11px] px-2 py-0.5 rounded bg-elevated/70 hover:bg-elevated dark:hover:bg-elevated text-ink transition-colors font-sans"
                      title="Copy port"
                    >
                      {copiedId === `${p.display}-${idx}` ? '✓' : 'Copy'}
                    </button>
                  </div>
                </div>
                );
              })}

              {filteredModalPorts.length === 0 && (
                <div className="text-center py-8 text-xs text-ink-muted">
                  No ports matching "{searchTerm}"
                </div>
              )}
            </div>

            {/* Footer */}
            <div className="p-3 border-t border-border flex justify-between items-center bg-elevated/50">
              <span className="text-[11px] font-mono text-ink-muted">
                {filteredModalPorts.length} of {activeModalInfo.ports.length} ports
              </span>
              <button
                type="button"
                onClick={() => setActiveModalInfo(null)}
                className="px-3 py-1 rounded-lg text-xs font-semibold bg-elevated hover:bg-border text-ink transition-colors"
              >
                Close
              </button>
            </div>
          </div>
        </div>,
        document.body
      )}
    </div>
  );
};
