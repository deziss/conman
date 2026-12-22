import { useEffect, useRef, useState, useCallback } from 'react';
import { Terminal as XTerm } from 'xterm';
import { terminalTheme } from '../lib/theme';
import { detectLogLevel, type LogLevel } from '../utils/logParser';
import { useHostCapability } from '../lib/containerActions';
import { FitAddon } from 'xterm-addon-fit';
import { SearchAddon } from 'xterm-addon-search';
import { 
    MagnifyingGlassIcon, 
    ArrowDownTrayIcon, 
    PauseIcon, 
    PlayIcon, 
    TrashIcon,
    ChevronUpIcon,
    ChevronDownIcon,
    AdjustmentsHorizontalIcon,
    ClockIcon,
    Bars3BottomLeftIcon,
    TableCellsIcon,
    CommandLineIcon,
    ChevronDoubleDownIcon,
    ChevronDoubleUpIcon,
    ExclamationTriangleIcon,
    InformationCircleIcon,
    BugAntIcon,
    XCircleIcon
} from '@heroicons/react/24/solid';
import { toast } from 'react-hot-toast';
import { clsx } from 'clsx';
import 'xterm/css/xterm.css';
import { StructuredLogViewer } from './StructuredLogViewer';
import { useHost } from '../contexts/HostContext';
import { useTheme } from '../contexts/ThemeContext';

interface ContainerLogsProps {
  containerId: string;
  agentId?: string;
}

// Helper to format ISO strings
const formatTimestamp = (iso: string) => {
    try {
        const date = new Date(iso);
        return date.toISOString().replace('T', ' ').replace('Z', '');
    } catch (e) {
        return iso; 
    }
};

// ANSI Colors
/**
 * xterm 5.3 crash guard.
 *
 * `Viewport.syncScrollArea()` (xterm.js:817) queues a `requestAnimationFrame`
 * that reads `this._renderService.dimensions`, and `Terminal.dispose()` clears
 * the render service's renderer before that frame runs. Any output followed by
 * a cleanup in the same frame — which is exactly what React StrictMode's
 * mount → unmount → mount does — therefore dies with
 * `TypeError: Cannot read properties of undefined (reading 'dimensions')`.
 *
 * Pinning the last computed dimensions on the instance makes every reader that
 * still holds a reference tolerate the disposed state. Best-effort: if a future
 * xterm reshapes these internals the cast misses and behaviour is unchanged.
 */
type DimensionsHolder = { dimensions?: unknown } | undefined;

function stabilizeRenderService(term: XTerm): void {
    try {
        const core = (term as unknown as { _core?: { _renderService?: DimensionsHolder } })._core;
        const renderService = core?._renderService;
        if (!renderService) return;
        const proto = Object.getPrototypeOf(renderService) as object;
        const descriptor = Object.getOwnPropertyDescriptor(proto, 'dimensions');
        const originalGet = descriptor?.get as (() => unknown) | undefined;
        if (!originalGet) return;
        let last: unknown;
        try { last = originalGet.call(renderService); } catch { /* not opened yet */ }
        Object.defineProperty(renderService, 'dimensions', {
            configurable: true,
            get() {
                try {
                    const value = originalGet.call(renderService);
                    if (value) last = value;
                } catch { /* renderer was disposed */ }
                return last;
            },
        });
    } catch {
        // Never let a defensive patch be the thing that breaks the terminal.
    }
}

const ANSI = {
    RESET: '\x1b[0m',
    GREEN: '\x1b[32m',
    YELLOW: '\x1b[33m',
    RED: '\x1b[31m',
    BLUE: '\x1b[34m',
    CYAN: '\x1b[36m',
    GRAY: '\x1b[90m',
    BOLD: '\x1b[1m',
    MAGENTA: '\x1b[35m',
};

const getLevelColor = (level: LogLevel) => {
    switch (level) {
        case 'error': return ANSI.RED;
        case 'warn': return ANSI.YELLOW;
        case 'info': return ANSI.GREEN;
        case 'debug': return ANSI.BLUE;
        default: return ANSI.RESET;
    }
};

// Tail options
const TAIL_OPTIONS = [
    { value: '100', label: '100 lines' },
    { value: '500', label: '500 lines' },
    { value: '1000', label: '1K lines' },
    { value: '5000', label: '5K lines' },
    { value: '10000', label: '10K lines' },
    { value: 'all', label: 'All logs' },
];

// Time range options
const TIME_RANGES = [
    { value: '', label: 'No time filter' },
    { value: '5m', label: 'Last 5 min' },
    { value: '15m', label: 'Last 15 min' },
    { value: '1h', label: 'Last 1 hour' },
    { value: '6h', label: 'Last 6 hours' },
    { value: '24h', label: 'Last 24 hours' },
];

export const ContainerLogs = (props: ContainerLogsProps) => {
  const { currentHost, hosts } = useHost();
  const { theme } = useTheme();
  const effectiveAgentId = props.agentId || currentHost?.id || (hosts.length > 0 ? hosts[0].id : '') || localStorage.getItem('currentHostId') || '';
  const { containerId } = props;
  // Log streaming needs container.logs; connectLogs reads the reason through a ref because it is memoised with [].
  const logsCap = useHostCapability(effectiveAgentId, 'container.logs');
  const logsReason = logsCap.supported ? undefined : (logsCap.reason ?? 'Log streaming is not supported by this host');
  const logsReasonRef = useRef<string | undefined>(undefined);
  logsReasonRef.current = logsReason;

  const terminalRef = useRef<HTMLDivElement>(null);
  const xtermRef = useRef<XTerm | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const searchAddonRef = useRef<SearchAddon | null>(null);
  const socketRef = useRef<WebSocket | null>(null);
  
  // State
  const [isPlaying, setIsPlaying] = useState(true);
  const isPlayingRef = useRef(true);
  const [searchTerm, setSearchTerm] = useState('');
  const [grepTerm, setGrepTerm] = useState('');
  const grepTermRef = useRef('');
  const levelFiltersRef = useRef<Record<string, boolean>>({ error: true, warn: true, info: true, debug: true, unknown: true });
  const showTimestampsRef = useRef(true);
  const termReadyRef = useRef(false);
  
  // Options
  const [showTimestamps, setShowTimestamps] = useState(true);
  const [dedup, setDedup] = useState(false);
  const [viewMode, setViewMode] = useState<'raw' | 'table'>('raw');
  
  // Grafana-style controls
  const [tailCount, setTailCount] = useState('1000');
  const [timeRange, setTimeRange] = useState('');
  const [levelFilters, setLevelFilters] = useState<Record<LogLevel, boolean>>({
      error: true,
      warn: true,
      info: true,
      debug: true,
      unknown: true,
  });

  // Buffers
  const logBufferRef = useRef<string[]>([]);
  const [filteredLogs, setFilteredLogs] = useState<string[]>([]);
  const [totalLines, setTotalLines] = useState(0);
  const [visibleLines, setVisibleLines] = useState(0);
  const processedBufferRef = useRef<Set<string>>(new Set()); 
  
  // Level counts
  const [levelCounts, setLevelCounts] = useState<Record<LogLevel, number>>({
      error: 0, warn: 0, info: 0, debug: 0, unknown: 0
  });

  const dedupRef = useRef(false);
  const viewModeRef = useRef<'raw' | 'table'>('raw');

  // Toggle level filter
  const toggleLevel = (level: LogLevel) => {
      setLevelFilters(prev => {
          const next = { ...prev, [level]: !prev[level] };
          levelFiltersRef.current = next;
          reRenderLogs(next);
          return next;
      });
  };

  const reRenderLogs = (overrideLevelFilters?: Record<string, boolean>) => {
      if (!xtermRef.current) return;

      const term = xtermRef.current;
      term.clear();
      processedBufferRef.current.clear();

      const filters = overrideLevelFilters ?? levelFiltersRef.current;
      const buffer = logBufferRef.current;
      let renderedCount = 0;
      const counts: Record<LogLevel, number> = { error: 0, warn: 0, info: 0, debug: 0, unknown: 0 };

      for (const rawLine of buffer) {
          if (!rawLine.trim()) continue;

          let message = rawLine;
          const match = rawLine.match(/^(\d{4}-\d{2}-\d{2}T\S+) ([\s\S]*)/);
          if (match) message = match[2];

          const level = detectLogLevel(message);
          counts[level]++;

          if (!filters[level]) continue;
          if (grepTermRef.current && !rawLine.toLowerCase().includes(grepTermRef.current.toLowerCase())) continue;
          if (dedupRef.current) {
              const content = rawLine.substring(31);
              if (processedBufferRef.current.has(content)) continue;
              processedBufferRef.current.add(content);
          }

          let outputLine = '';
          if (showTimestampsRef.current && match) {
              outputLine += `${ANSI.GRAY}${formatTimestamp(match[1])}${ANSI.RESET} `;
          }
          outputLine += `${getLevelColor(level)}${message}${ANSI.RESET}`;
          term.writeln(outputLine);
          renderedCount++;
      }

      setTotalLines(buffer.length);
      setVisibleLines(renderedCount);
      setLevelCounts(counts);

      if (viewModeRef.current === 'table') {
          setFilteredLogs(buffer.filter(rawLine => {
              if (!rawLine.trim()) return false;
              let message = rawLine;
              const match = rawLine.match(/^(\d{4}-\d{2}-\d{2}T\S+) ([\s\S]*)/);
              if (match) message = match[2];
              const level = detectLogLevel(message);
              if (!filters[level]) return false;
              if (grepTermRef.current && !rawLine.toLowerCase().includes(grepTermRef.current.toLowerCase())) return false;
              return true;
          }));
      }
  };

  const [wsStatus, setWsStatus] = useState<'connecting' | 'connected' | 'closed' | 'error'>('connecting');
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const connectParamsRef = useRef({ containerId, tailCount, timeRange, agentId: effectiveAgentId });

  useEffect(() => {
    connectParamsRef.current = { containerId, tailCount, timeRange, agentId: effectiveAgentId };
  }, [containerId, tailCount, timeRange, effectiveAgentId]);

  const connectLogs = useCallback(() => {
    if (!termReadyRef.current) return;

    const { containerId: cid, tailCount: tail, timeRange: tr, agentId: aid } = connectParamsRef.current;
    if (!aid || !cid) return;

    if (reconnectTimerRef.current) {
      clearTimeout(reconnectTimerRef.current);
      reconnectTimerRef.current = null;
    }

    if (socketRef.current && socketRef.current.readyState !== WebSocket.CLOSED) {
      socketRef.current.onclose = null;
      socketRef.current.close();
    }

    if (logsReasonRef.current) {
      xtermRef.current?.writeln(`${ANSI.RED}--- ${logsReasonRef.current} ---${ANSI.RESET}`);
      setWsStatus('error');
      return;
    }

    setWsStatus('connecting');

    const wsProtocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const token = localStorage.getItem('token') || '';

    const params = new URLSearchParams({ token, tail });
    if (tr) params.set('since', tr);

    const wsUrl = `${wsProtocol}//${window.location.host}/api/v1/agents/${aid}/containers/${cid}/logs?${params}`;
    let socket: WebSocket;

    try {
      socket = new WebSocket(wsUrl);
    } catch (err) {
      xtermRef.current?.writeln(`${ANSI.RED}--- Failed to open WebSocket: ${err} ---${ANSI.RESET}`);
      setWsStatus('error');
      return;
    }

    socketRef.current = socket;

    socket.onopen = () => {
      setWsStatus('connected');
      fitAddonRef.current?.fit();
      xtermRef.current?.clear();
      logBufferRef.current = [];
      setTotalLines(0);
      setVisibleLines(0);
      xtermRef.current?.writeln(`${ANSI.GREEN}--- Connected (tail=${tail}${tr ? `, since=${tr}` : ''}) ---${ANSI.RESET}`);
    };

    socket.onmessage = (event) => {
      if (!xtermRef.current) return;

      const handleData = (data: string) => {
        const lines = data.split('\n');
        for (const line of lines) {
          if (line) logBufferRef.current.push(line);
        }
        if (logBufferRef.current.length > 50000) {
          logBufferRef.current = logBufferRef.current.slice(-50000);
        }

        if (isPlayingRef.current) {
          for (const rawLine of lines) {
            if (!rawLine.trim()) continue;

            let message = rawLine;
            const match = rawLine.match(/^(\d{4}-\d{2}-\d{2}T\S+) ([\s\S]*)/);
            if (match) message = match[2];

            const level = detectLogLevel(message);
            if (!levelFiltersRef.current[level]) continue;
            if (grepTermRef.current && !rawLine.toLowerCase().includes(grepTermRef.current.toLowerCase())) continue;

            let outputLine = '';
            if (showTimestampsRef.current && match) {
              outputLine += `${ANSI.GRAY}${formatTimestamp(match[1])}${ANSI.RESET} `;
            }
            outputLine += `${getLevelColor(level)}${message}${ANSI.RESET}`;
            xtermRef.current?.writeln(outputLine);
          }
          setTotalLines(logBufferRef.current.length);
        }
      };

      if (typeof event.data === 'string') {
        handleData(event.data);
      } else {
        const reader = new FileReader();
        reader.onload = () => handleData(reader.result as string);
        reader.readAsText(event.data);
      }
    };

    socket.onerror = () => {
      setWsStatus('error');
    };

    socket.onclose = (ev) => {
      setWsStatus('closed');
      if (!termReadyRef.current) return;
      const msg = ev.wasClean ? `closed (${ev.code})` : `lost (${ev.code})`;
      xtermRef.current?.writeln(`\r\n${ANSI.YELLOW}--- Stream ${msg}, reconnecting in 3s... ---${ANSI.RESET}`);
      reconnectTimerRef.current = setTimeout(() => {
        if (termReadyRef.current) connectLogs();
      }, 3000);
    };
  }, []);

  // Update theme dynamically
  useEffect(() => {
    if (!xtermRef.current) return;
    xtermRef.current.options.theme = terminalTheme();
  }, [theme]);

  // Initialize XTerm
  useEffect(() => {
    const host = terminalRef.current;
    if (!host) return;

    // StrictMode runs this effect twice. A previous instance that is still on
    // its way out must never be written to from here.
    let disposed = false;

    const term = new XTerm({
      theme: terminalTheme(),
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      fontSize: 12,
      lineHeight: 1.4,
      cursorBlink: false,
      cursorStyle: 'bar',
      disableStdin: true,
      scrollback: 50000,
    });

    const fitAddon = new FitAddon();
    const searchAddon = new SearchAddon();
    
    term.loadAddon(fitAddon);
    term.loadAddon(searchAddon);

    term.open(host);
    xtermRef.current = term;
    fitAddonRef.current = fitAddon;
    searchAddonRef.current = searchAddon;
    termReadyRef.current = true;

    // `fit()` divides the host box by a measured cell size. On the very first
    // paint the host can still be 0x0 (the tab/panel is laid out a frame later),
    // and an early fit produces a bogus 1x1 grid. Fit now if there is geometry,
    // otherwise defer a frame; the ResizeObserver covers the rest.
    const fitWhenSized = () => {
      if (disposed) return;
      if (host.clientWidth > 0 && host.clientHeight > 0) {
        try { fitAddon.fit(); } catch { /* disposed between checks */ }
      } else {
        requestAnimationFrame(fitWhenSized);
      }
    };
    fitWhenSized();

    connectLogs();

    // A plain `window.resize` misses the case that matters most here: the log
    // panel changing size without the window doing anything (view switch,
    // sidebar collapse, the terminal's own host growing).
    const handleResize = () => fitWhenSized();
    const resizeObserver = typeof ResizeObserver !== 'undefined'
      ? new ResizeObserver(handleResize)
      : null;
    resizeObserver?.observe(host);
    window.addEventListener('resize', handleResize);

    return () => {
      disposed = true;
      termReadyRef.current = false;
      if (reconnectTimerRef.current) clearTimeout(reconnectTimerRef.current);
      if (socketRef.current) {
        socketRef.current.onclose = null;
        socketRef.current.onmessage = null;
        socketRef.current.onerror = null;
        socketRef.current.close();
        socketRef.current = null;
      }
      resizeObserver?.disconnect();
      window.removeEventListener('resize', handleResize);
      // Order matters: pin the dimensions *before* dispose so the render frame
      // xterm still has queued can read them safely.
      stabilizeRenderService(term);
      if (xtermRef.current === term) xtermRef.current = null;
      if (fitAddonRef.current === fitAddon) fitAddonRef.current = null;
      if (searchAddonRef.current === searchAddon) searchAddonRef.current = null;
      try { term.dispose(); } catch { /* xterm 5.3 dispose is not idempotent-safe */ }
    };
  }, [connectLogs]);

  // Initial connect + reconnect when params change or when agentId is resolved
  useEffect(() => {
    if (effectiveAgentId && termReadyRef.current) {
      connectLogs();
    }
  }, [connectLogs, containerId, tailCount, timeRange, effectiveAgentId]);

  // Periodic table update (only when in table mode)
  useEffect(() => {
      if (viewMode !== 'table') return;
      const interval = setInterval(() => reRenderLogs(), 1000);
      return () => clearInterval(interval);
  }, [viewMode]);

  const handleSearchNext = () => searchAddonRef.current?.findNext(searchTerm);
  const handleSearchPrev = () => searchAddonRef.current?.findPrevious(searchTerm);

  const handleClear = () => {
    xtermRef.current?.clear();
    logBufferRef.current = [];
    setFilteredLogs([]);
    setTotalLines(0);
    setVisibleLines(0);
    toast.success("Logs cleared");
  };

  const handleDownload = () => {
     if (!xtermRef.current) return;
     const blob = new Blob(logBufferRef.current.map(l => l + '\n'), { type: 'text/plain' });
     const url = URL.createObjectURL(blob);
     const a = document.createElement('a');
     a.href = url;
     a.download = `container-${containerId.substring(0, 8)}-logs.txt`;
     a.click();
     URL.revokeObjectURL(url);
     toast.success("Download started");
  };

  const scrollToBottom = () => {
      xtermRef.current?.scrollToBottom();
  };

  const scrollToTop = () => {
      xtermRef.current?.scrollToLine(0);
  };

  const togglePause = () => {
      const next = !isPlaying;
      setIsPlaying(next);
      isPlayingRef.current = next;
      if (next) {
          reRenderLogs();
      }
  };

  return (
    <div className="flex flex-col h-full bg-surface rounded-lg overflow-hidden border border-border shadow-xl">
      {/* Top Toolbar: Grafana-style controls */}
      <div className="flex flex-wrap items-center justify-between px-3 py-2 bg-surface border-b border-border gap-2">
         
         {/* Left: Tail & Time Selectors */}
         <div className="flex items-center space-x-2">
             {/* Tail Selector */}
             <select 
                 value={tailCount}
                 onChange={(e) => setTailCount(e.target.value)}
                 aria-label="Number of lines to fetch"
                 className="bg-elevated border border-border rounded text-xs text-ink px-2 py-1.5 focus:outline-none focus:ring-2 focus:ring-ice"
             >
                 {TAIL_OPTIONS.map(opt => (
                     <option key={opt.value} value={opt.value}>{opt.label}</option>
                 ))}
             </select>

             {/* Time Range */}
             <select 
                 value={timeRange}
                 onChange={(e) => setTimeRange(e.target.value)}
                 aria-label="Time range"
                 className="bg-elevated border border-border rounded text-xs text-ink px-2 py-1.5 focus:outline-none focus:ring-2 focus:ring-ice"
             >
                 {TIME_RANGES.map(opt => (
                     <option key={opt.value} value={opt.value}>{opt.label}</option>
                 ))}
             </select>
         </div>

         {/* Center: Level Filter Pills */}
         <div className="flex items-center space-x-1">
             <button 
                 onClick={() => toggleLevel('error')}
                 className={clsx(
                     "flex items-center space-x-1 px-2 py-1 rounded text-xs font-medium transition-all",
                     levelFilters.error 
                         ? "bg-critical/10 dark:bg-critical/20 text-critical border border-critical/30" 
                         : "bg-elevated text-ink-muted border border-border opacity-60"
                 )}
             >
                 <XCircleIcon className="w-3 h-3 text-critical" />
                 <span>ERR</span>
                 {levelCounts.error > 0 && <span className="ml-1 text-[10px] opacity-75">({levelCounts.error})</span>}
             </button>
             <button 
                 onClick={() => toggleLevel('warn')}
                 className={clsx(
                     "flex items-center space-x-1 px-2 py-1 rounded text-xs font-medium transition-all",
                     levelFilters.warn 
                         ? "bg-warning/10 dark:bg-warning/20 text-warning border border-warning/30" 
                         : "bg-elevated text-ink-muted border border-border opacity-60"
                 )}
             >
                 <ExclamationTriangleIcon className="w-3 h-3 text-warning" />
                 <span>WARN</span>
                 {levelCounts.warn > 0 && <span className="ml-1 text-[10px] opacity-75">({levelCounts.warn})</span>}
             </button>
             <button 
                 onClick={() => toggleLevel('info')}
                 className={clsx(
                     "flex items-center space-x-1 px-2 py-1 rounded text-xs font-medium transition-all",
                     levelFilters.info 
                         ? "bg-healthy/10 dark:bg-healthy/20 text-healthy border border-healthy/30" 
                         : "bg-elevated text-ink-muted border border-border opacity-60"
                 )}
             >
                 <InformationCircleIcon className="w-3 h-3 text-healthy" />
                 <span>INFO</span>
                 {levelCounts.info > 0 && <span className="ml-1 text-[10px] opacity-75">({levelCounts.info})</span>}
             </button>
             <button 
                 onClick={() => toggleLevel('debug')}
                 className={clsx(
                     "flex items-center space-x-1 px-2 py-1 rounded text-xs font-medium transition-all",
                     levelFilters.debug 
                         ? "bg-info/10 dark:bg-info/20 text-info border border-info/30" 
                         : "bg-elevated text-ink-muted border border-border opacity-60"
                 )}
             >
                 <BugAntIcon className="w-3 h-3 text-info" />
                 <span>DEBUG</span>
                 {levelCounts.debug > 0 && <span className="ml-1 text-[10px] opacity-75">({levelCounts.debug})</span>}
             </button>
         </div>

         {/* Right: Line count & Live indicator */}
         <div className="flex items-center space-x-3">
             <div className="text-xs text-ink-muted font-mono">
                 {visibleLines.toLocaleString()} / {totalLines.toLocaleString()} lines
             </div>
             {/* WebSocket status dot */}
             <span
                 role="status"
                 aria-live="polite"
                 title={`Log stream ${wsStatus}`}
                 aria-label={`Log stream ${wsStatus}`}
                 className="flex items-center gap-1 text-xs font-mono"
             >
                 <span className={`w-2 h-2 rounded-full ${
                     wsStatus === 'connected' ? 'bg-healthy' :
                     wsStatus === 'connecting' ? 'bg-warning animate-pulse' :
                     'bg-critical'
                 }`} />
             </span>
             <button
                 onClick={togglePause}
                 aria-label={isPlaying ? 'Pause log stream' : 'Resume log stream'}
                 aria-pressed={!isPlaying}
                 className={`flex items-center px-3 py-1.5 text-xs rounded transition-colors font-medium border ${
                     !isPlaying
                     ? 'bg-warning/10 dark:bg-warning/20 text-warning border-warning/30'
                     : 'bg-healthy/10 dark:bg-healthy/20 text-healthy border-healthy/30'
                 }`}
             >
                 {!isPlaying ? <PauseIcon className="w-3 h-3 mr-1.5" /> : <PlayIcon className="w-3 h-3 mr-1.5" />}
                 {isPlaying ? "Live" : "Paused"}
             </button>
         </div>
      </div>

      {/* Search/Filter Toolbar */}
      <div className="flex items-center justify-between px-3 py-2 bg-elevated/50 border-b border-border gap-3">
         <div className="flex items-center space-x-2 flex-1 max-w-2xl">
            {/* Filter (Grep) */}
            <div className="relative flex-1">
                 <AdjustmentsHorizontalIcon className="w-4 h-4 text-healthy absolute left-3 top-1/2 -translate-y-1/2" />
                 <input 
                    type="text" 
                    placeholder="Filter logs (grep)..." 
                    aria-label="Filter logs by text"
                    value={grepTerm}
                    onChange={(e) => { setGrepTerm(e.target.value); grepTermRef.current = e.target.value; reRenderLogs(); }}
                    className="w-full bg-elevated border border-border/50 rounded text-xs text-ink pl-9 pr-2 py-1.5 focus:outline-none focus:border-ice transition-colors placeholder:text-ink-muted dark:placeholder:text-ink-muted"
                 />
            </div>
            
            {/* Search (Find) */}
            <div className="relative flex-1">
                 <MagnifyingGlassIcon className="w-4 h-4 text-ink-muted absolute left-3 top-1/2 -translate-y-1/2" />
                 <input 
                    type="text" 
                    placeholder="Find in view..." 
                    aria-label="Find in current view"
                    value={searchTerm}
                    onChange={(e) => setSearchTerm(e.target.value)}
                    className="w-full bg-elevated border border-border/50 rounded text-xs text-ink pl-9 pr-2 py-1.5 focus:outline-none focus:border-ice transition-colors placeholder:text-ink-muted dark:placeholder:text-ink-muted"
                 />
            </div>
            <div className="flex space-x-1">
                <button onClick={handleSearchPrev} aria-label="Find previous match" title="Find previous match" className="p-1 hover:bg-elevated dark:hover:bg-elevated rounded text-ink-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"><ChevronUpIcon className="w-4 h-4" /></button>
                <button onClick={handleSearchNext} aria-label="Find next match" title="Find next match" className="p-1 hover:bg-elevated dark:hover:bg-elevated rounded text-ink-muted focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"><ChevronDownIcon className="w-4 h-4" /></button>
            </div>
         </div>

         {/* Actions */}
         <div className="flex items-center space-x-2">
            
            {/* View Toggle */}
            <div className="flex bg-elevated/70 rounded p-0.5 border border-border">
                <button
                    onClick={() => { viewModeRef.current = 'raw'; setViewMode('raw'); }}
                    aria-label="Terminal view"
                    aria-pressed={viewMode === 'raw'}
                    className={`p-1 rounded text-xs font-medium transition-all ${viewMode === 'raw' ? 'bg-surface text-ink shadow-sm' : 'text-ink-muted hover:text-ink'}`}
                    title="Terminal View"
                >
                    <CommandLineIcon className="w-4 h-4" />
                </button>
                <button
                    onClick={() => { viewModeRef.current = 'table'; setViewMode('table'); reRenderLogs(); }}
                    aria-label="Structured table view"
                    aria-pressed={viewMode === 'table'}
                    className={`p-1 rounded text-xs font-medium transition-all ${viewMode === 'table' ? 'bg-ice text-on-accent shadow-sm' : 'text-ink-muted hover:text-ink'}`}
                    title="Structured Table View"
                >
                    <TableCellsIcon className="w-4 h-4" />
                </button>
            </div>

            {/* Toggles */}
            <button
                onClick={() => { const next = !showTimestamps; setShowTimestamps(next); showTimestampsRef.current = next; reRenderLogs(); }}
                aria-label="Show timestamps"
                aria-pressed={showTimestamps}
                className={`p-1.5 rounded transition-colors border ${showTimestamps ? 'bg-ice/10 text-ice border-ice/30 dark:border-ice/20' : 'text-ink-muted border-transparent hover:text-ink'}`}
                title="Toggle Timestamps"
            >
                <ClockIcon className="w-4 h-4" />
            </button>

             <button
                onClick={() => { const next = !dedup; setDedup(next); dedupRef.current = next; reRenderLogs(); }}
                aria-label="Show only unique lines"
                aria-pressed={dedup}
                className={`p-1.5 rounded transition-colors border ${dedup ? 'bg-ice/10 text-ice border-ice/30 dark:border-ice/20' : 'text-ink-muted border-transparent hover:text-ink'}`}
                title="Toggle Deduplication (Unique)"
            >
                <Bars3BottomLeftIcon className="w-4 h-4" />
            </button>

            <div className="h-4 w-px bg-elevated" />

            {/* Scroll buttons */}
            <button 
                onClick={scrollToTop} 
                aria-label="Scroll to oldest log line"
                className="p-1.5 text-ink-muted hover:bg-elevated dark:hover:bg-ice/10 rounded transition-colors"
                title="Scroll to Top"
            >
                <ChevronDoubleUpIcon className="w-4 h-4" />
            </button>
            <button 
                onClick={scrollToBottom} 
                aria-label="Scroll to newest log line"
                className="p-1.5 text-ink-muted hover:bg-elevated dark:hover:bg-ice/10 rounded transition-colors"
                title="Scroll to Bottom"
            >
                <ChevronDoubleDownIcon className="w-4 h-4" />
            </button>

            {/* Clear button */}
            <button 
                onClick={handleClear} 
                aria-label="Clear log view"
                className="p-1.5 text-ink-muted hover:text-critical/85 dark:hover:text-critical/85 hover:bg-elevated dark:hover:bg-critical/10 rounded transition-colors"
                title="Clear View"
            >
                <TrashIcon className="w-4 h-4" />
            </button>

            {/* Download button */}
            <button 
                onClick={handleDownload} 
                aria-label="Download logs"
                className="p-1.5 text-ink-muted hover:text-info/85 dark:hover:text-info/85 hover:bg-elevated dark:hover:bg-info/10 rounded transition-colors"
                title="Download Logs"
            >
                <ArrowDownTrayIcon className="w-4 h-4" />
            </button>
         </div>
      </div>

      {/* Main Log Area */}
      <div className="flex-1 min-h-0 relative bg-canvas">
          {viewMode === 'raw' ? (
              <div
                  ref={terminalRef}
                  role="log"
                  aria-label="Container log output"
                  aria-busy={wsStatus === 'connecting'}
                  className="h-full w-full p-2"
                  style={{ minHeight: '300px' }}
              />
          ) : (
              <div className="h-full w-full overflow-hidden">
                  <StructuredLogViewer 
                      logs={filteredLogs} 
                      filter={grepTerm}
                      dedup={dedup}
                      showTimestamp={showTimestamps}
                  />
              </div>
          )}

          {/* Stream states. Rendered as an overlay so the terminal host keeps its
              measured size — swapping it out from under xterm is what desyncs the
              fit addon. */}
          {logsReason ? (
              <div className="absolute inset-0 z-10 flex items-center justify-center bg-canvas p-6">
                  <div className="max-w-md text-center">
                      <ExclamationTriangleIcon className="mx-auto h-8 w-8 text-warning" />
                      <p className="mt-3 text-sm font-medium text-ink">Log streaming is unavailable</p>
                      <p className="mt-1 text-xs text-ink-muted">{logsReason}</p>
                  </div>
              </div>
          ) : wsStatus === 'connecting' ? (
              <div className="absolute inset-x-0 top-0 z-10 border-b border-border bg-canvas px-4 py-2">
                  <p role="status" className="flex items-center gap-2 text-xs text-ink-muted">
                      <span className="h-2 w-2 animate-pulse rounded-full bg-warning" aria-hidden="true" />
                      Streaming logs…
                  </p>
              </div>
          ) : totalLines === 0 && wsStatus === 'connected' ? (
              <div className="pointer-events-none absolute inset-0 z-10 flex items-center justify-center p-6">
                  <div className="max-w-md text-center">
                      <p className="text-sm font-medium text-ink">No log output yet</p>
                      <p className="mt-1 text-xs text-ink-muted">
                          This container has not written anything to stdout or stderr in the selected window.
                      </p>
                  </div>
              </div>
          ) : wsStatus === 'error' || wsStatus === 'closed' ? (
              <div className="absolute inset-x-0 bottom-0 z-10 border-t border-border bg-canvas px-4 py-2">
                  <p role="status" className="flex items-center gap-2 text-xs text-critical">
                      <ExclamationTriangleIcon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                      {wsStatus === 'error'
                          ? 'Log stream failed. Retrying…'
                          : 'Log stream disconnected. Reconnecting…'}
                  </p>
              </div>
          ) : null}
      </div>
    </div>
  );
};

export default ContainerLogs;
