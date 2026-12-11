import { useEffect, useRef, useState, useCallback } from 'react';
import { Terminal as XTerm } from 'xterm';
import { FitAddon } from 'xterm-addon-fit';
import 'xterm/css/xterm.css';
import { 
  CommandLineIcon, 
  ArrowPathIcon, 
  TrashIcon, 
  InformationCircleIcon 
} from '@heroicons/react/24/outline';
import clsx from 'clsx';
import { useTheme } from '../contexts/ThemeContext';
import { terminalTheme } from '../lib/theme';
import { controlBase, focusRing } from '../lib/ui';
import { useHostCapability } from '../lib/containerActions';

interface TerminalProps {
  containerId: string;
  agentId?: string;
}

export const Terminal = ({ containerId, agentId }: TerminalProps) => {
  const terminalRef = useRef<HTMLDivElement>(null);
  const xtermRef = useRef<XTerm | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const socketRef = useRef<WebSocket | null>(null);

  const [selectedShell, setSelectedShell] = useState<string>('auto');
  const [status, setStatus] = useState<'connecting' | 'connected' | 'closed'>('connecting');
  const [isScratchContainer, setIsScratchContainer] = useState(false);
  const [reconnectKey, setReconnectKey] = useState(0);
  // Exec needs the container.exec capability; show the agent's reason instead of opening a socket that would error.
  const execCap = useHostCapability(agentId, 'container.exec');
  const execReason = execCap.supported ? undefined : (execCap.reason ?? 'Shell access is not supported by this host');
  const { theme } = useTheme();

  const handleReconnect = useCallback(() => {
    setIsScratchContainer(false);
    setReconnectKey(prev => prev + 1);
  }, []);

  const handleClear = useCallback(() => {
    if (xtermRef.current) {
      xtermRef.current.clear();
    }
  }, []);

  useEffect(() => {
    if (!terminalRef.current) return;

    setStatus('connecting');
    setIsScratchContainer(false);

    // Initialize Xterm instance
    const term = new XTerm({
      theme: terminalTheme(),
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 13,
      lineHeight: 1.3,
      cursorBlink: true,
      cursorStyle: 'block',
      convertEol: true,
    });

    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);

    term.open(terminalRef.current);
    fitAddon.fit();
    xtermRef.current = term;
    fitAddonRef.current = fitAddon;

    // Connect to WebSocket
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const token = localStorage.getItem('token');
    
    if (!agentId) {
      term.write('\r\n\x1b[31mError: No host selected. Please select a host from the sidebar.\x1b[0m\r\n');
      setStatus('closed');
      // Dispose this terminal on the early-return path; otherwise it leaks and a
      // second instance is opened when agentId later arrives.
      return () => {
        xtermRef.current = null;
        fitAddonRef.current = null;
        term.dispose();
      };
    }

    if (execReason) {
      term.write(`\r\n\x1b[33m${execReason}\x1b[0m\r\n`);
      setStatus('closed');
      return () => {
        xtermRef.current = null;
        fitAddonRef.current = null;
        term.dispose();
      };
    }

    const shellParam = selectedShell !== 'auto' ? `&shell=${encodeURIComponent(selectedShell)}` : '';
    const wsUrl = `${protocol}//${window.location.host}/api/v1/agents/${agentId}/containers/${containerId}/exec?token=${token}${shellParam}`;
    
    const socket = new WebSocket(wsUrl);
    socketRef.current = socket;

    socket.onopen = () => {
      setStatus('connected');
      fitAddon.fit();
      socket.send(JSON.stringify({
        type: 'resize',
        rows: term.rows,
        cols: term.cols
      }));
    };

    socket.onmessage = (event) => {
      if (typeof event.data === 'string') {
        // Detect scratch container error text
        if (
          event.data.includes('No Shell Found in Container') ||
          event.data.includes('stat /bin/sh: no such file or directory') ||
          event.data.includes('executable file not found in $PATH')
        ) {
          setIsScratchContainer(true);
        }
        term.write(event.data);
      } else {
        const reader = new FileReader();
        reader.onload = () => {
          const text = reader.result as string;
          if (
            text.includes('No Shell Found in Container') ||
            text.includes('stat /bin/sh: no such file or directory') ||
            text.includes('executable file not found in $PATH')
          ) {
            setIsScratchContainer(true);
          }
          term.write(text);
        };
        reader.readAsText(event.data);
      }
    };

    socket.onclose = () => {
      setStatus('closed');
      term.write('\r\n\x1b[90m[Process finished / Connection closed]\x1b[0m\r\n');
    };

    socket.onerror = () => {
      setStatus('closed');
    };

    term.onData(data => {
      if (socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({
          type: 'input',
          data: data
        }));
      }
    });

    term.onResize(size => {
      if (socket.readyState === WebSocket.OPEN) {
        socket.send(JSON.stringify({
          type: 'resize',
          rows: size.rows,
          cols: size.cols
        }));
      }
    });

    const handleResize = () => {
      try {
        fitAddon.fit();
      } catch (e) {
        // ignore layout resize during unmount
      }
    };
    window.addEventListener('resize', handleResize);

    return () => {
      window.removeEventListener('resize', handleResize);
      // Detach handlers before closing so no event writes into a disposed terminal
      socket.onmessage = null;
      socket.onclose = null;
      socket.onerror = null;
      socket.close();
      socketRef.current = null;
      term.dispose();
    };
  }, [containerId, agentId, selectedShell, reconnectKey, execReason]);

  // Re-skin the terminal when the app theme changes. Kept out of the connect
  // effect on purpose — that one would tear down the live shell session.
  useEffect(() => {
    if (!xtermRef.current) return;
    xtermRef.current.options.theme = terminalTheme();
  }, [theme]);

  return (
    <div className="flex flex-col h-full w-full rounded-ui overflow-hidden border border-border bg-canvas shadow-lg">
      {/* Terminal Header Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 bg-surface border-b border-border text-xs select-none">
        <div className="flex items-center space-x-3">
          <div className="flex items-center space-x-1.5">
            <span className={clsx(
              "w-2.5 h-2.5 rounded-full transition-colors",
              status === 'connected' && "bg-healthy",
              status === 'connecting' && "bg-warning animate-pulse",
              status === 'closed' && "bg-critical/70"
            )} />
            <span className="font-mono text-ink font-medium capitalize">
              {status === 'connected' ? 'Interactive' : status}
            </span>
          </div>

          {/* Shell Dropdown */}
          <div className="flex items-center space-x-1.5 pl-3 border-l border-border">
            <CommandLineIcon className="w-3.5 h-3.5 text-ice" />
            <select
              value={selectedShell}
              onChange={(e) => setSelectedShell(e.target.value)}
              className={clsx(controlBase, focusRing, 'rounded-md px-2 py-1 text-xs font-mono cursor-pointer')}
            >
              <option value="auto">Auto-Detect (sh/bash)</option>
              <option value="/bin/sh">/bin/sh</option>
              <option value="/bin/bash">/bin/bash</option>
              <option value="/bin/ash">/bin/ash (Alpine)</option>
              <option value="sh">sh ($PATH)</option>
              <option value="bash">bash ($PATH)</option>
            </select>
          </div>
        </div>

        {/* Action Buttons */}
        <div className="flex items-center space-x-2">
          <button
            onClick={handleClear}
            className="flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-elevated hover:bg-border text-ink-muted hover:text-ink transition-colors cursor-pointer"
            title="Clear terminal buffer"
          >
            <TrashIcon className="w-3.5 h-3.5 text-ink-muted" />
            <span>Clear</span>
          </button>
          <button
            onClick={handleReconnect}
            className="flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-ice-muted hover:bg-ice/25 text-ice border border-ice/30 transition-colors cursor-pointer"
            title="Reconnect terminal session"
          >
            <ArrowPathIcon className={clsx("w-3.5 h-3.5", status === 'connecting' && "animate-spin")} />
            <span>Reconnect</span>
          </button>
        </div>
      </div>

      {/* Scratch / Distroless Notice Banner */}
      {isScratchContainer && (
        <div className="p-3 bg-warning/10 border-b border-warning/30 flex items-start gap-3 text-xs text-warning">
          <InformationCircleIcon className="w-5 h-5 text-warning shrink-0 mt-0.5" />
          <div className="space-y-1 font-sans">
            <p className="font-semibold text-warning">
              Scratch / Distroless Container Detected
            </p>
            <p className="text-ink leading-relaxed">
              This container is built from a minimal scratch or distroless base image (such as Dozzle, Traefik, or a pure Go/Rust binary) that does not include an internal shell binary (<code className="bg-warning/20 px-1 py-0.5 rounded-md text-[11px] font-mono text-warning">/bin/sh</code> or <code className="bg-warning/20 px-1 py-0.5 rounded-md text-[11px] font-mono text-warning">/bin/bash</code>). Interactive terminal sessions cannot be started for images without an installed shell.
            </p>
          </div>
        </div>
      )}

      {/* Terminal Viewport */}
      <div className="flex-1 w-full p-2 bg-canvas overflow-hidden min-h-[420px]">
        <div ref={terminalRef} className="h-full w-full" />
      </div>
    </div>
  );
};
