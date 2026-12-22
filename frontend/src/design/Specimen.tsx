import { useMemo, useState } from 'react';
import {
  DEMO_CONTAINERS,
  DEMO_HOSTS,
  DEMO_LOGS,
  DEMO_SERIES,
  STATE_LABEL,
  demoTotals,
  formatMb,
  formatUptime,
  type ContainerState,
} from './fixtures';

/**
 * The specimen: one representative slice of Conman (header, KPI strip, the
 * containers grid, a chart, logs, and every non-happy-path state) expressed
 * purely in `--dl-*` tokens.
 *
 * Deliberately uses no Tailwind colour utilities and no app tokens, so what you
 * see is entirely the direction's doing. The same JSX renders for all four
 * directions — differences on screen are design decisions, not markup.
 */

const NAV = [
  { key: 'dashboard', label: 'Dashboard', count: null },
  { key: 'hosts', label: 'Hosts', count: DEMO_HOSTS.length },
  { key: 'containers', label: 'Containers', count: DEMO_CONTAINERS.length },
  { key: 'stacks', label: 'Stacks', count: 4 },
  { key: 'images', label: 'Images', count: 22 },
  { key: 'volumes', label: 'Volumes', count: 10 },
  { key: 'networks', label: 'Networks', count: 6 },
  { key: 'scans', label: 'Vulnerabilities', count: 3 },
] as const;

type NavKey = (typeof NAV)[number]['key'];

const STATE_ORDER: ContainerState[] = ['running', 'restarting', 'unhealthy', 'paused', 'exited', 'stopped'];

function tone(pct: number): 'ok' | 'warn' | 'crit' {
  if (pct >= 85) return 'crit';
  if (pct >= 65) return 'warn';
  return 'ok';
}

/** Inline SVG sparkline — no chart library, so it inherits tokens exactly. */
function Spark({
  data,
  color,
  width = 120,
  height = 30,
}: {
  data: readonly number[];
  color: string;
  width?: number;
  height?: number;
}) {
  const max = Math.max(...data, 1);
  const step = width / (data.length - 1);
  const pts = data.map((v, i) => `${(i * step).toFixed(1)},${(height - (v / max) * (height - 2) - 1).toFixed(1)}`);
  return (
    <svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} aria-hidden="true" focusable="false">
      <polygon points={`0,${height} ${pts.join(' ')} ${width},${height}`} fill={color} opacity="0.14" />
      <polyline points={pts.join(' ')} fill="none" stroke={color} strokeWidth="1.5" strokeLinejoin="round" />
    </svg>
  );
}

/** Radial gauge. Shown with a numeric readout so it is never colour-only. */
function Gauge({ value, label }: { value: number; label: string }) {
  const r = 15;
  const c = 2 * Math.PI * r;
  const t = tone(value);
  const stroke =
    t === 'crit' ? 'var(--status-critical)' : t === 'warn' ? 'var(--status-warning)' : 'var(--status-healthy)';
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
      <svg width="38" height="38" viewBox="0 0 38 38" aria-hidden="true" focusable="false">
        <circle cx="19" cy="19" r={r} fill="none" stroke="var(--dl-line)" strokeWidth="3.5" />
        <circle
          cx="19"
          cy="19"
          r={r}
          fill="none"
          stroke={stroke}
          strokeWidth="3.5"
          strokeLinecap="round"
          strokeDasharray={`${(value / 100) * c} ${c}`}
          transform="rotate(-90 19 19)"
        />
        <text
          x="19"
          y="19"
          textAnchor="middle"
          dominantBaseline="central"
          fontSize="11"
          fontFamily="var(--dl-font-mono)"
          fill="var(--dl-ink)"
        >
          {Math.round(value)}
        </text>
      </svg>
      <div style={{ display: 'flex', flexDirection: 'column', lineHeight: 1.25 }}>
        <span className="dl-label">{label}</span>
        <span
          style={{
            fontFamily: 'var(--dl-font-mono)',
            fontSize: '0.75rem',
            color: 'var(--dl-ink-muted)',
            fontVariantNumeric: 'tabular-nums',
          }}
        >
          {value.toFixed(0)}%
        </span>
      </div>
    </div>
  );
}

function Meter({ pct, caption }: { pct: number; caption: string }) {
  const t = tone(pct);
  return (
    <div className="dl-meter" data-tone={t === 'ok' ? undefined : t} title={`${caption} — ${pct.toFixed(0)}%`}>
      <span className="dl-meter-track">
        <span className="dl-meter-fill" style={{ width: `${Math.min(100, pct)}%` }} />
      </span>
      <span className="dl-meter-value">{pct.toFixed(0)}%</span>
    </div>
  );
}

function StatusChip({ state }: { state: ContainerState }) {
  return (
    <span className={`dl-chip dl-chip--${state}`}>
      <span className={`dl-dot dl-dot--${state}${state === 'restarting' ? ' dl-dot--pulsing' : ''}`} aria-hidden="true" />
      {STATE_LABEL[state]}
    </span>
  );
}

/**
 * Row actions. Note the deliberate contrast with the shipped UI: three visible
 * actions plus an overflow menu, every one of them named. Nine anonymous icons
 * per row is the single biggest "amateur" tell in the current design.
 */
function RowActions({ system }: { system: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <span style={{ display: 'inline-flex', gap: '0.25rem', justifyContent: 'flex-end' }}>
      <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button" title={system ? 'Managed by Conman' : 'Restart'} disabled={system}>
        Restart
      </button>
      <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button" title="Open console">
        Console
      </button>
      <span style={{ position: 'relative' }}>
        <button
          className="dl-btn dl-btn--sm dl-btn--icon dl-btn--ghost"
          type="button"
          aria-label="More actions"
          aria-haspopup="menu"
          aria-expanded={open}
          onClick={() => setOpen((v) => !v)}
          onBlur={() => window.setTimeout(() => setOpen(false), 120)}
        >
          ⋯
        </button>
        {open && (
          <div
            role="menu"
            className="dl-card"
            style={{
              position: 'absolute',
              right: 0,
              top: '100%',
              zIndex: 20,
              padding: '0.25rem',
              display: 'flex',
              flexDirection: 'column',
              minWidth: '11rem',
              background: 'var(--dl-elev)',
            }}
          >
            {['View details', 'Follow logs', 'Inspect JSON', 'Exec terminal', 'Pause', 'Duplicate', 'Rename', 'Remove'].map(
              (item, i) => (
                <button
                  key={item}
                  role="menuitem"
                  type="button"
                  className="dl-btn dl-btn--sm dl-btn--ghost"
                  style={{ justifyContent: 'flex-start', color: i === 7 ? 'var(--status-critical)' : undefined }}
                  onMouseDown={(e) => e.preventDefault()}
                >
                  {item}
                </button>
              ),
            )}
          </div>
        )}
      </span>
    </span>
  );
}

export function Specimen() {
  const [nav, setNav] = useState<NavKey>('containers');
  const [filter, setFilter] = useState<'all' | 'running' | 'problem'>('all');
  const [dense, setDense] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set(['4d5e6f708192']));
  const totals = demoTotals();

  const rows = useMemo(() => {
    const list =
      filter === 'all'
        ? DEMO_CONTAINERS
        : filter === 'running'
          ? DEMO_CONTAINERS.filter((c) => c.state === 'running')
          : DEMO_CONTAINERS.filter(
              (c) => c.state === 'unhealthy' || c.state === 'restarting' || c.state === 'exited' || c.restarts > 0,
            );
    return [...list].sort((a, b) => STATE_ORDER.indexOf(a.state) - STATE_ORDER.indexOf(b.state));
  }, [filter]);

  const toggle = (id: string) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  const allChecked = rows.length > 0 && rows.every((r) => selected.has(r.id));

  return (
    <div className="dl-surface" style={{ display: 'grid', gridTemplateColumns: '11.5rem 1fr', minHeight: '100%' }}>
      {/* ---------------- sidebar ---------------- */}
      <aside
        style={{
          borderRight: '1px solid var(--dl-line)',
          padding: 'var(--dl-gap)',
          display: 'flex',
          flexDirection: 'column',
          gap: '0.75rem',
          background: 'var(--dl-sunken)',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
          <span
            style={{
              width: '1.5rem',
              height: '1.5rem',
              borderRadius: 'var(--dl-radius-sm)',
              background: 'var(--dl-accent)',
              display: 'grid',
              placeItems: 'center',
              color: 'var(--dl-accent-ink)',
              fontWeight: 700,
              fontSize: '0.75rem',
            }}
          >
            C
          </span>
          <span className="dl-h2" style={{ letterSpacing: '0.04em' }}>
            CONMAN
          </span>
        </div>

        <div className="dl-field">
          <button className="dl-btn dl-btn--sm" type="button" style={{ justifyContent: 'space-between' }}>
            <span style={{ display: 'inline-flex', alignItems: 'center', gap: '0.375rem', minWidth: 0 }}>
              <span className="dl-dot dl-dot--running" aria-hidden="true" />
              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>Containerd Agent</span>
            </span>
            <span style={{ color: 'var(--dl-ink-faint)' }}>⇄</span>
          </button>
        </div>

        <nav className="dl-nav" aria-label="Sections">
          {NAV.map((item) => (
            <button
              key={item.key}
              className="dl-nav-item"
              type="button"
              aria-current={nav === item.key ? 'page' : undefined}
              onClick={() => setNav(item.key)}
            >
              {item.label}
              {item.count !== null && <span className="dl-nav-count">{item.count}</span>}
            </button>
          ))}
        </nav>

        <div style={{ marginTop: 'auto', display: 'flex', flexDirection: 'column', gap: '0.5rem' }}>
          <div className="dl-label">Fleet health</div>
          <div style={{ display: 'flex', alignItems: 'baseline', gap: '0.375rem' }}>
            <span className="dl-kpi-value" style={{ fontSize: '1.5rem' }}>
              {totals.running}
              <span className="dl-kpi-unit">/{totals.total}</span>
            </span>
          </div>
          <Meter pct={(totals.running / totals.total) * 100} caption="containers running" />
          {totals.unhealthy > 0 && (
            <span className="dl-chip dl-chip--unhealthy" style={{ alignSelf: 'flex-start' }}>
              {totals.unhealthy} need attention
            </span>
          )}
        </div>
      </aside>

      {/* ---------------- main ---------------- */}
      <div className="dl-panel" style={{ minWidth: 0 }}>
        {/* page header */}
        <header style={{ display: 'flex', flexWrap: 'wrap', gap: '0.75rem', alignItems: 'flex-end', justifyContent: 'space-between' }}>
          <div style={{ minWidth: 0 }}>
            <nav className="dl-label" aria-label="Breadcrumb" style={{ marginBottom: '0.25rem', letterSpacing: '0.04em' }}>
              Containerd Agent <span aria-hidden="true">/</span>{' '}
              <span style={{ color: 'var(--dl-ink-muted)' }}>Containers</span>
            </nav>
            <h1 className="dl-h1">Containers</h1>
            <p style={{ fontSize: '0.8125rem', color: 'var(--dl-ink-muted)', marginTop: '0.25rem' }}>
              {totals.running} running · {totals.stacks} stacks ·{' '}
              <span className="dl-mono">{formatMb(DEMO_CONTAINERS.reduce((s, c) => s + c.memMb, 0))}</span> used
            </p>
          </div>
          <div style={{ display: 'flex', gap: '0.375rem', alignItems: 'center', flexWrap: 'wrap' }}>
            <span className="dl-chip dl-chip--neutral" title="Data polled every 15 seconds">
              <span className="dl-dot dl-dot--running dl-dot--pulsing" aria-hidden="true" />
              live · 4s ago
            </span>
            <button className="dl-btn dl-btn--sm" type="button">
              Prune
            </button>
            <button className="dl-btn dl-btn--sm dl-btn--primary" type="button">
              Deploy stack
            </button>
          </div>
        </header>

        {/* problem banner: the highest-priority thing on the page leads */}
        {totals.unhealthy > 0 && (
          <div
            className="dl-card"
            style={{
              display: 'flex',
              gap: '0.75rem',
              alignItems: 'center',
              borderColor: 'color-mix(in oklab, var(--status-critical) 45%, transparent)',
              background: 'color-mix(in oklab, var(--status-critical) 9%, transparent)',
            }}
          >
            <span className="dl-dot dl-dot--unhealthy" style={{ width: '0.625rem', height: '0.625rem' }} aria-hidden="true" />
            <div style={{ minWidth: 0, flex: 1 }}>
              <div style={{ fontSize: '0.8125rem', fontWeight: 600 }}>
                {totals.unhealthy} workloads failing · {totals.restarts} restarts in 24h
              </div>
              <div style={{ fontSize: '0.75rem', color: 'var(--dl-ink-muted)' }}>
                meet-admin-api has restarted 27 times — exit code 1, last 12s ago
              </div>
            </div>
            <button className="dl-btn dl-btn--sm" type="button">
              Review
            </button>
          </div>
        )}

        {/* KPI strip */}
        <section className="dl-card dl-card--flush" aria-label="Key metrics">
          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(9.5rem, 1fr))',
              gap: '1px',
              background: 'var(--dl-line)',
            }}
          >
            {[
              { label: 'Running', value: String(totals.running), unit: `/ ${totals.total}`, series: DEMO_SERIES.cpu, color: 'var(--status-healthy)' },
              { label: 'CPU', value: '36', unit: '%', series: DEMO_SERIES.cpu, color: 'var(--dl-secondary)' },
              { label: 'Memory', value: '8.9', unit: 'GB', series: DEMO_SERIES.mem, color: 'var(--dl-accent)' },
              { label: 'Net recv', value: '2.1', unit: 'MB/s', series: DEMO_SERIES.netRx, color: 'var(--status-info)' },
              { label: 'Restarting', value: String(totals.unhealthy), unit: '', series: DEMO_SERIES.diskRead, color: 'var(--status-warning)' },
            ].map((kpi) => (
              <div key={kpi.label} style={{ padding: 'var(--dl-pad-y) var(--dl-pad-x)', background: 'var(--dl-surface)' }}>
                <div className="dl-kpi">
                  <span className="dl-label">{kpi.label}</span>
                  <span className="dl-kpi-value">
                    {kpi.value}
                    {kpi.unit && <span className="dl-kpi-unit">{kpi.unit}</span>}
                  </span>
                  <Spark data={kpi.series} color={kpi.color} height={22} width={110} />
                </div>
              </div>
            ))}
          </div>
        </section>

        {/* toolbar */}
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem', alignItems: 'center' }}>
          <div className="dl-seg" role="group" aria-label="Filter containers">
            {(
              [
                ['all', 'All'],
                ['running', 'Running'],
                ['problem', 'Needs attention'],
              ] as const
            ).map(([key, label]) => (
              <button key={key} type="button" aria-pressed={filter === key} onClick={() => setFilter(key)}>
                {label}
              </button>
            ))}
          </div>
          <label className="dl-field" style={{ flex: '1 1 12rem', flexDirection: 'row', alignItems: 'center' }}>
            <span className="dl-label" style={{ flex: 'none' }}>
              Filter
            </span>
            <input className="dl-input" style={{ flex: 1 }} type="search" placeholder="name, image or stack…" />
          </label>
          <label className="dl-field" style={{ flexDirection: 'row', alignItems: 'center', gap: '0.375rem' }}>
            <span className="dl-label">Group</span>
            <select className="dl-input" defaultValue="stack">
              <option value="none">None</option>
              <option value="stack">Stack</option>
              <option value="state">State</option>
            </select>
          </label>
          <button
            className="dl-btn dl-btn--sm"
            type="button"
            aria-pressed={dense}
            onClick={() => setDense((v) => !v)}
            title="Toggle row density"
            style={dense ? { borderColor: 'var(--dl-accent)', color: 'var(--dl-accent)' } : undefined}
          >
            Compact
          </button>
        </div>

        {/* selection bar appears only when there is a selection */}
        {selected.size > 0 && (
          <div
            className="dl-card"
            style={{
              display: 'flex',
              gap: '0.5rem',
              alignItems: 'center',
              padding: 'calc(var(--dl-pad-y) * 0.7) var(--dl-pad-x)',
              borderColor: 'color-mix(in oklab, var(--dl-accent) 40%, transparent)',
            }}
          >
            <span style={{ fontSize: '0.8125rem', fontWeight: 600 }}>{selected.size} selected</span>
            <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button">
              Start
            </button>
            <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button">
              Restart
            </button>
            <button className="dl-btn dl-btn--sm dl-btn--danger" type="button">
              Remove
            </button>
            <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button" style={{ marginLeft: 'auto' }}>
              Clear
            </button>
          </div>
        )}

        {/* the grid */}
        <section className="dl-card dl-card--flush" aria-label="Containers">
          <div style={{ ['--dl-row-h' as string]: dense ? '1.75rem' : undefined }}>
            <div style={{ maxHeight: '22rem' }} className="dl-table-wrap">
              <table className="dl-table">
                <thead>
                  <tr>
                    <th style={{ width: '2rem' }}>
                      <input
                        type="checkbox"
                        aria-label="Select all containers"
                        checked={allChecked}
                        onChange={() =>
                          setSelected(allChecked ? new Set() : new Set(rows.map((r) => r.id)))
                        }
                      />
                    </th>
                    <th>Name</th>
                    <th>State</th>
                    <th>Stack</th>
                    <th style={{ textAlign: 'right' }}>Uptime</th>
                    <th style={{ textAlign: 'right' }}>CPU</th>
                    <th style={{ width: '8.5rem' }}>Memory</th>
                    <th style={{ textAlign: 'right' }}>Restarts</th>
                    <th style={{ textAlign: 'right' }}>Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((c) => {
                    const memPct = c.memLimitMb ? (c.memMb / c.memLimitMb) * 100 : 0;
                    return (
                      <tr key={c.id} data-selected={selected.has(c.id)}>
                        <td>
                          <input
                            type="checkbox"
                            aria-label={`Select ${c.name}`}
                            checked={selected.has(c.id)}
                            onChange={() => toggle(c.id)}
                          />
                        </td>
                        <td>
                          <div className="dl-id">{c.name}</div>
                          {!dense && <div className="dl-sub">{c.image}</div>}
                        </td>
                        <td>
                          <StatusChip state={c.state} />
                        </td>
                        <td>
                          {c.stack ? <span className="dl-chip dl-chip--neutral">{c.stack}</span> : <span style={{ color: 'var(--dl-ink-faint)' }}>—</span>}
                        </td>
                        <td className="dl-num">{formatUptime(c.uptime)}</td>
                        <td className="dl-num">{c.cpu ? `${c.cpu.toFixed(1)}%` : '—'}</td>
                        <td>
                          {c.memLimitMb ? (
                            <Meter pct={memPct} caption={`${formatMb(c.memMb)} of ${formatMb(c.memLimitMb)}`} />
                          ) : (
                            <span className="dl-num">{c.memMb ? formatMb(c.memMb) : '—'}</span>
                          )}
                        </td>
                        <td className="dl-num" style={c.restarts > 5 ? { color: 'var(--status-warning)' } : undefined}>
                          {c.restarts || '—'}
                        </td>
                        <td style={{ textAlign: 'right' }}>
                          <RowActions system={c.system} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              padding: 'var(--dl-pad-y) var(--dl-pad-x)',
              borderTop: '1px solid var(--dl-line)',
              fontSize: '0.75rem',
              color: 'var(--dl-ink-faint)',
            }}
          >
            <span>
              {rows.length} of {DEMO_CONTAINERS.length}
            </span>
            <span style={{ display: 'inline-flex', gap: '0.5rem', alignItems: 'center' }}>
              <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button">
                Previous
              </button>
              <span className="dl-mono">1 / 3</span>
              <button className="dl-btn dl-btn--sm dl-btn--ghost" type="button">
                Next
              </button>
            </span>
          </div>
        </section>

        {/* host strip + chart + logs */}
        <section style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(19rem, 1fr))', gap: 'var(--dl-gap)' }}>
          <div className="dl-card">
            <div className="dl-card-head">
              <div>
                <div className="dl-card-title">Hosts</div>
                <div className="dl-card-sub">3 agents · 1 unreachable</div>
              </div>
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '0.75rem' }}>
              {DEMO_HOSTS.map((h) => (
                <div
                  key={h.hostname}
                  style={{
                    display: 'flex',
                    gap: '0.75rem',
                    alignItems: 'center',
                    flexWrap: 'wrap',
                    padding: 'calc(var(--dl-pad-y) * 0.7) 0',
                    borderTop: '1px solid var(--dl-line)',
                    opacity: h.online ? 1 : 0.62,
                  }}
                >
                  <span className={`dl-dot ${h.online ? 'dl-dot--running' : 'dl-dot--stopped'}`} aria-hidden="true" />
                  <div style={{ minWidth: '7rem', flex: '1 1 7rem' }}>
                    <div style={{ fontSize: '0.8125rem', fontWeight: 600 }}>{h.name}</div>
                    <div className="dl-sub">{h.hostname}</div>
                  </div>
                  <span className="dl-chip dl-chip--accent">{h.runtime}</span>
                  <div style={{ display: 'flex', gap: '0.875rem', flexWrap: 'wrap' }}>
                    <Gauge value={h.cpuPct} label="CPU" />
                    <Gauge value={(h.memUsedGb / h.memTotalGb) * 100} label="MEM" />
                  </div>
                  <span style={{ fontSize: '0.6875rem', color: 'var(--dl-ink-faint)' }}>
                    {h.containersRunning}/{h.containersTotal} containers · {h.lastSeen}
                  </span>
                </div>
              ))}
            </div>
          </div>

          <div className="dl-card">
            <div className="dl-card-head">
              <div>
                <div className="dl-card-title">Host CPU</div>
                <div className="dl-card-sub">last 6 hours · 5m rollups</div>
              </div>
              <div className="dl-seg" role="group" aria-label="Time range">
                {['1h', '6h', '24h', '7d'].map((r, i) => (
                  <button key={r} type="button" aria-pressed={i === 2}>
                    {r}
                  </button>
                ))}
              </div>
            </div>
            <Spark data={DEMO_SERIES.cpu} color="var(--dl-secondary)" width={520} height={92} />
            <dl className="dl-kv" style={{ marginTop: '0.75rem' }}>
              <dt>current</dt>
              <dd>36%</dd>
              <dt>p95 (6h)</dt>
              <dd>62%</dd>
              <dt>cores</dt>
              <dd>12</dd>
            </dl>
          </div>

          <div className="dl-card dl-card--flush">
            <div className="dl-card-head" style={{ padding: 'var(--dl-pad-y) var(--dl-pad-x) 0' }}>
              <div>
                <div className="dl-card-title">Logs</div>
                <div className="dl-card-sub">meet-admin · follow</div>
              </div>
              <span className="dl-chip dl-chip--running">
                <span className="dl-dot dl-dot--running dl-dot--pulsing" aria-hidden="true" />
                streaming
              </span>
            </div>
            <div className="dl-log" style={{ margin: 'var(--dl-pad-y) var(--dl-pad-x) var(--dl-pad-x)', maxHeight: '11rem' }}>
              {DEMO_LOGS.map((l, i) => (
                <span key={i} className="dl-log-line" data-level={l.level}>
                  <span className="dl-log-ts">{l.ts}</span> <span className="dl-log-level">{l.level.toUpperCase().padEnd(5)}</span>
                  <span style={{ color: 'var(--dl-ink-faint)' }}>[{l.source}]</span> {l.msg}
                </span>
              ))}
            </div>
          </div>
        </section>

        {/* non-happy-path states, which is where designs usually fall apart */}
        <section style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(14rem, 1fr))', gap: 'var(--dl-gap)' }}>
          <div className="dl-card">
            <div className="dl-card-title" style={{ marginBottom: '0.5rem' }}>
              Loading
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '0.5rem' }}>
              <div className="dl-skel" style={{ width: '60%' }} />
              <div className="dl-skel" />
              <div className="dl-skel" style={{ width: '80%' }} />
              <div className="dl-skel" style={{ width: '45%' }} />
            </div>
          </div>

          <div className="dl-card">
            <div className="dl-card-title" style={{ marginBottom: '0.5rem' }}>
              Empty
            </div>
            <div className="dl-state" style={{ padding: '1rem 0' }}>
              <span className="dl-state-icon" aria-hidden="true">
                ▤
              </span>
              <span className="dl-state-title">No volumes on this host</span>
              <span className="dl-state-body">
                Volumes appear here once a container mounts one. Nothing to clean up yet.
              </span>
              <button className="dl-btn dl-btn--sm" type="button">
                Create volume
              </button>
            </div>
          </div>

          <div className="dl-card">
            <div className="dl-card-title" style={{ marginBottom: '0.5rem' }}>
              Partial failure
            </div>
            <div className="dl-state" style={{ padding: '1rem 0' }}>
              <span
                className="dl-state-icon"
                aria-hidden="true"
                style={{ color: 'var(--status-warning)', borderColor: 'color-mix(in oklab, var(--status-warning) 45%, transparent)' }}
              >
                !
              </span>
              <span className="dl-state-title">2 of 3 hosts reachable</span>
              <span className="dl-state-body">build-03.ashburn has not reported for 14m. Showing partial results.</span>
              <button className="dl-btn dl-btn--sm" type="button">
                Retry
              </button>
            </div>
          </div>
        </section>
      </div>
    </div>
  );
}
