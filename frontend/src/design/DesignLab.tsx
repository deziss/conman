import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { Link } from 'react-router-dom';
import './directions.css';
import { Specimen } from './Specimen';

/**
 * Design Lab — `/design-lab`
 *
 * Four complete candidate design systems for Conman, rendered from one shared
 * specimen so the only variable is the design itself.
 *
 * This route is a tool, not a product surface: it exists so the choice of the
 * shipped design is evidence-based, and so the reasoning survives in code next
 * to the thing it describes. It is intentionally not linked from the sidebar.
 */

type DirectionId = 'a' | 'b' | 'c' | 'd';
type Mode = 'dark' | 'light';

interface Direction {
  id: DirectionId;
  name: string;
  tagline: string;
  model: string;
  density: string;
  accent: string;
  type: string;
  scores: {
    legibility: number;
    density: number;
    hierarchy: number;
    a11y: number;
    distinctiveness: number;
    maintainability: number;
  };
  strengths: string[];
  risks: string[];
  swatch: [string, string, string];
}

const DIRECTIONS: Direction[] = [
  {
    id: 'a',
    name: 'Tactical Ice & Copper',
    tagline: 'The current design — glass panels, large display titles, wide copper accents.',
    model: 'Frosted glass (backdrop-blur) over a dark canvas, 2xl radii, coloured glows',
    density: 'Comfortable–loose: 48px rows, 24px card padding, 42px page titles',
    accent: 'Copper + ice spent decoratively as well as semantically',
    type: 'Display face at 42px for page titles (never actually loaded), mono for data',
    scores: { legibility: 3, density: 2, hierarchy: 3, a11y: 3, distinctiveness: 5, maintainability: 2 },
    strengths: [
      'Genuinely distinctive — nobody mistakes it for a Bootstrap admin panel',
      'Token layer underneath is excellent: WCAG ratios computed, hue spacing justified',
      'Strong sense of identity, which most self-hosted tooling lacks entirely',
    ],
    risks: [
      'backdrop-filter on every panel costs frames while scrolling a large fleet',
      'Text on translucent surfaces over gradients drops below AA in places',
      'Copper reads as decoration, so it stops signalling "this is the action"',
      'Loose density fits ~11 containers per screen on a 1080p monitor',
      'Display font is referenced but never loaded — the identity is theoretical',
    ],
    swatch: ['#f0925f', '#38c8de', '#0a0f14'],
  },
  {
    id: 'b',
    name: 'Instrument',
    tagline: 'Border-first and dense. Colour is rationed to state; chrome disappears.',
    model: 'Opaque two-step surface ramp + hairline borders, no blur, no glow, 6px radii',
    density: 'High: 36px rows, 12px padding, 13px data text, 28px compact mode',
    accent: 'One blue for primary action + active nav only. Everything else is state colour',
    type: 'UI sans throughout, mono for every number, page title cut to 18px',
    scores: { legibility: 5, density: 5, hierarchy: 4, a11y: 5, distinctiveness: 3, maintainability: 5 },
    strengths: [
      'Highest contrast floor — opaque surfaces make AA trivially verifiable',
      '~18 containers per screen, which is what a fleet operator actually wants',
      'Accent means "do this", state colour means "look here": no ambiguity',
      'Cheapest to maintain: no blur, no glow, no per-surface exceptions',
      'Survives screenshots, print and Windows High Contrast unchanged',
    ],
    risks: [
      'Plainest of the four at a glance; needs typography and spacing to carry polish',
      'Dense defaults need a comfortable mode for touch and small laptops',
    ],
    swatch: ['#4c9dfd', '#98a4b5', '#0b0e13'],
  },
  {
    id: 'c',
    name: 'Signal Depth',
    tagline: 'Ambient elevation and a graded canvas. The most "designed" feel.',
    model: 'Layered shadows + inset top highlight, soft radial canvas wash, 12px radii',
    density: 'Comfortable: 44px rows, 16px padding',
    accent: 'Violet held to a narrow band, teal as a quiet secondary',
    type: 'Tight 22px semibold headings, tracking switched off',
    scores: { legibility: 4, density: 3, hierarchy: 4, a11y: 4, distinctiveness: 4, maintainability: 3 },
    strengths: [
      'Best perceived quality for screenshots and demos',
      'Shadow-led depth separates surfaces without hard borders',
      'Violet/teal pairing is colourblind-safer than red/green defaults',
    ],
    risks: [
      'Radial canvas wash sits under text and erodes contrast non-uniformly',
      'Violet reads as "AI product" — the wrong signal for infrastructure tooling',
      'Shadows vanish in light mode unless doubled with borders, doubling the work',
    ],
    swatch: ['#a78bfa', '#5eead4', '#09090b'],
  },
  {
    id: 'd',
    name: 'Ledger',
    tagline: 'Monospace everywhere, 28px rows, zero chrome. Pure scanning speed.',
    model: 'Rules only — flat fills, no shadows, 4px radii',
    density: 'Maximum: 28px rows, 8px padding, 12px mono data',
    accent: 'Single teal, only on primary action and selection',
    type: 'Mono for UI as well as data — columns align perfectly, prose suffers',
    scores: { legibility: 3, density: 5, hierarchy: 3, a11y: 3, distinctiveness: 4, maintainability: 4 },
    strengths: [
      'Most rows per screen, and perfect column alignment for numbers',
      'Feels like a tool built by the people who operate it',
    ],
    risks: [
      'Monospace UI text is measurably slower to read for prose and error copy',
      'Hostile on small screens — the 12px mono floor leaves nothing to shrink',
      'Reads as unfinished to anyone outside the ops team',
    ],
    swatch: ['#2dd4bf', '#8ea3b8', '#0c0d0f'],
  },
];

const SCORE_KEYS = [
  ['legibility', 'Legibility'],
  ['density', 'Data density'],
  ['hierarchy', 'Hierarchy'],
  ['a11y', 'Accessibility'],
  ['distinctiveness', 'Distinctiveness'],
  ['maintainability', 'Maintainability'],
] as const;

/**
 * Weights encode what this product is for. Conman is glanced at under pressure
 * by one operator across many hosts, so being read correctly beats looking
 * interesting. Distinctiveness is deliberately the smallest factor because
 * direction A already proves it can be had without buying legibility.
 */
const WEIGHTS: Record<keyof Direction['scores'], number> = {
  legibility: 0.24,
  density: 0.22,
  hierarchy: 0.18,
  a11y: 0.18,
  maintainability: 0.1,
  distinctiveness: 0.08,
};

function scoreOf(d: Direction): number {
  const total = SCORE_KEYS.reduce((sum, [key]) => sum + d.scores[key] * WEIGHTS[key], 0);
  return Math.round(total * 20);
}

const WINNER: DirectionId = 'b';

function ScoreCard({ highlight }: { highlight?: DirectionId }) {
  const ranked = useMemo(() => [...DIRECTIONS].sort((x, y) => scoreOf(y) - scoreOf(x)), []);
  return (
    <div className="glass rounded-2xl p-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="text-base font-semibold text-ink">Evaluation</h3>
        <p className="text-xs text-ink-muted/70">
          weights — legibility 24% · density 22% · hierarchy 18% · a11y 18% · maintainability 10% · distinctiveness 8%
        </p>
      </div>
      <div className="mt-3 overflow-x-auto">
        <table className="w-full min-w-[44rem] text-left text-xs">
          <thead>
            <tr className="text-ink-muted/70">
              <th className="py-1 pr-3 font-medium">Direction</th>
              {SCORE_KEYS.map(([, label]) => (
                <th key={label} className="py-1 pr-3 text-right font-medium whitespace-nowrap">
                  {label}
                </th>
              ))}
              <th className="py-1 text-right font-medium">Score</th>
            </tr>
          </thead>
          <tbody className="font-mono">
            {ranked.map((d) => (
              <tr key={d.id} className="border-t border-border/60">
                <td className="py-1.5 pr-3 font-sans">
                  <span className="inline-flex items-center gap-1.5">
                    <span className="inline-block size-2.5 rounded-full" style={{ background: d.swatch[0] }} aria-hidden="true" />
                    <span className="text-ink">{d.name}</span>
                    {d.id === WINNER && <span className="text-copper">← selected</span>}
                    {highlight === d.id && d.id !== WINNER && <span className="text-ink-muted/70">← viewing</span>}
                  </span>
                </td>
                {SCORE_KEYS.map(([key]) => (
                  <td key={key} className="py-1.5 pr-3 text-right text-ink-muted">
                    {d.scores[key]}
                  </td>
                ))}
                <td className="py-1.5 text-right font-semibold text-ink">{scoreOf(d)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="mt-3 text-xs text-ink-muted">
        <strong className="text-ink">Decision:</strong> ship{' '}
        <strong>{DIRECTIONS.find((d) => d.id === WINNER)!.name}</strong> as the base system, and keep the two things A is
        uniquely good at — copper as the single brand accent, and monospace numerals in data cells. That buys
        Instrument&apos;s legibility and density without throwing away the identity that makes Conman look like Conman.
      </p>
    </div>
  );
}

interface ContrastRow {
  label: string;
  ratio: number;
  need: number;
  pass: boolean;
}

interface Audit {
  contrast: ContrastRow[];
  worst: number;
  failures: number;
  rowHeight: number;
  rowsInView: number;
}

/**
 * Measured evidence, taken from the live DOM of the frames on screen.
 *
 * The scores above are judgement; these are facts. Both are shown because
 * judgement is what selects a direction and measurement is what stops you
 * fooling yourself. Contrast is computed against the *effective* background by
 * compositing translucent layers, since comparing text against a glass surface's
 * own rgba value (instead of what is behind it) is how most tools report a pass
 * the eye disagrees with.
 */
/**
 * `key` must change whenever the frame changes (direction, mode, compare). It is
 * not read inside `measure`, so it is not a `useCallback` dependency — it sits on
 * the effect below, which is what actually has to re-run when the frame changes.
 */
function useAudit(ref: RefObject<HTMLElement | null>, key: string) {
  const [audit, setAudit] = useState<Audit | null>(null);

  const measure = useCallback(() => {
    const root = ref.current;
    if (!root) return;

    const toRGB = (c: string): number[] => (c.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
    const relLum = (p: number[]) => {
      const [r, g, b] = p.map((v) => v / 255).map((v) => (v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4)));
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const bgOf = (el: Element): number[] => {
      let n: Element | null = el;
      const stack: { p: number[]; a: number }[] = [];
      while (n) {
        const c = getComputedStyle(n).backgroundColor;
        const p = toRGB(c);
        if (p.length >= 3) {
          const all = (c.match(/[\d.]+/g) ?? []).map(Number);
          const a = all.length >= 4 ? all[3] : 1;
          if (a >= 0.999) return p;
          if (a > 0) stack.push({ p, a });
        }
        n = n.parentElement;
      }
      if (!stack.length) return [255, 255, 255];
      const base = stack.length > 1 ? stack[1].p : [255, 255, 255];
      return stack[0].p.map((v, i) => Math.round(v * stack[0].a + base[i] * (1 - stack[0].a)));
    };
    const ratioOf = (el: Element): number => {
      const fg = toRGB(getComputedStyle(el).color);
      if (fg.length < 3) return 0;
      const L1 = relLum(fg);
      const L2 = relLum(bgOf(el));
      const hi = Math.max(L1, L2);
      const lo = Math.min(L1, L2);
      return Number(((hi + 0.05) / (lo + 0.05)).toFixed(2));
    };

    const probes: [string, string][] = [
      ['primary cell', '.dl-id'],
      ['sub text', '.dl-sub'],
      ['table header', '.dl-table thead th'],
      ['nav item', '.dl-nav-item'],
      ['running chip', '.dl-chip--running'],
      ['warning chip', '.dl-chip--restarting'],
      ['critical chip', '.dl-chip--unhealthy'],
      ['button', '.dl-btn'],
      ['empty-state copy', '.dl-state-body'],
    ];
    const contrast: ContrastRow[] = [];
    for (const [label, sel] of probes) {
      const el = root.querySelector(sel);
      if (!el) continue;
      const cs = getComputedStyle(el);
      const px = Number.parseFloat(cs.fontSize);
      const bold = Number.parseFloat(cs.fontWeight) >= 700;
      // WCAG 2.2 SC 1.4.3: 4.5:1 for body text, 3:1 for >=24px, or >=18.66px bold.
      const need = px >= 24 || (px >= 18.66 && bold) ? 3 : 4.5;
      const ratio = ratioOf(el);
      contrast.push({ label, ratio, need, pass: ratio >= need });
    }

    const rows = Array.from(root.querySelectorAll('.dl-table tbody tr'));
    const wrap = root.querySelector<HTMLElement>('.dl-table-wrap');
    const rowH = rows[0]?.getBoundingClientRect().height ?? 0;

    setAudit({
      contrast,
      worst: contrast.length ? Math.min(...contrast.map((c) => c.ratio)) : Infinity,
      failures: contrast.filter((c) => !c.pass).length,
      rowHeight: Number(rowH.toFixed(1)),
      rowsInView: wrap && rowH ? Math.floor(wrap.clientHeight / rowH) : 0,
    });
  }, [ref]);

  useEffect(() => {
    measure();
    // Styles land a frame later than the attribute change they respond to.
    const t = window.setTimeout(measure, 350);
    return () => window.clearTimeout(t);
  }, [measure, key]);

  return { audit, measure };
}

function AuditPanel({ audit }: { audit: Audit | null }) {
  if (!audit) return null;
  const ok = audit.failures === 0;
  return (
    <div className="glass rounded-2xl p-4">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="text-base font-semibold text-ink">Measured on this frame</h3>
        <p className="text-xs text-ink-muted/70">
          {audit.rowHeight}px rows · {audit.rowsInView} rows in the grid viewport · worst contrast{' '}
          {Number.isFinite(audit.worst) ? audit.worst.toFixed(2) : '—'}:1
        </p>
      </div>
      <p className={`mt-1 text-xs font-medium ${ok ? 'text-healthy' : 'text-critical'}`}>
        {ok
          ? 'All sampled text clears WCAG 2.2 AA (1.4.3) against its composited background.'
          : `${audit.failures} sampled element(s) below AA — see the flagged rows.`}
      </p>
      <div className="mt-3 grid gap-x-6 gap-y-1 sm:grid-cols-2 lg:grid-cols-3">
        {audit.contrast.map((c) => (
          <div key={c.label} className="flex items-baseline justify-between gap-2 border-b border-border/40 py-0.5 font-mono text-[11px]">
            <span className={c.pass ? 'text-ink-muted' : 'text-critical'}>{c.label}</span>
            <span className={c.pass ? 'text-ink' : 'font-semibold text-critical'}>
              {c.ratio.toFixed(2)}
              <span className="text-ink-muted/60">/{c.need}</span>
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}

function DirectionMeta({ d }: { d: Direction }) {
  return (
    <div className="grid gap-1 text-xs text-ink-muted">
      <p>
        <span className="text-ink-muted/70">surface:</span> {d.model}
      </p>
      <p>
        <span className="text-ink-muted/70">density:</span> {d.density}
      </p>
      <p>
        <span className="text-ink-muted/70">accent:</span> {d.accent}
      </p>
      <p>
        <span className="text-ink-muted/70">type:</span> {d.type}
      </p>
    </div>
  );
}

/** One sealed direction scope. */
function Frame({ id, mode, tall }: { id: DirectionId; mode: Mode; tall?: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  const { audit } = useAudit(ref, `${id}-${mode}`);
  return (
    <div className="overflow-hidden rounded-xl border border-border/70">
      <div
        ref={ref}
        className="dl-root"
        data-dir={id}
        data-mode={mode}
        style={tall ? undefined : { maxHeight: '46rem', overflow: 'auto' }}
      >
        <Specimen />
      </div>
      {!tall && audit && (
        <div className="border-t border-border/70 bg-surface px-3 py-2">
          <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-ink-muted">
            <span className="font-mono text-ink">
              {audit.rowHeight}px rows · {audit.rowsInView} visible
            </span>
            <span className={audit.failures === 0 ? 'text-healthy' : 'text-critical'}>
              {audit.failures === 0
                ? `WCAG AA clear · worst ${Number.isFinite(audit.worst) ? audit.worst.toFixed(2) : '—'}:1`
                : `${audit.failures} below AA`}
            </span>
          </p>
        </div>
      )}
      {/* The full per-element breakdown only in the single view — in compare
          mode it would double the chrome and drown the visual comparison. */}
      {tall && (
        <div className="border-t border-border/70 p-3">
          <AuditPanel audit={audit} />
        </div>
      )}
    </div>
  );
}

export default function DesignLab() {
  const [single, setSingle] = useState<DirectionId>(WINNER);
  const [mode, setMode] = useState<Mode>('dark');
  const [compare, setCompare] = useState(false);
  const [right, setRight] = useState<DirectionId>('a');
  const [showMeta, setShowMeta] = useState(true);

  const active = DIRECTIONS.find((d) => d.id === single)!;
  const rightOption = DIRECTIONS.find((d) => d.id === right) ?? DIRECTIONS[0];

  // Keyboard: 1–4 pick a direction, D toggles theme, C toggles compare.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && /^(input|textarea|select)$/i.test(target.tagName)) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const idx = ['1', '2', '3', '4'].indexOf(e.key);
      if (idx >= 0) {
        setSingle(DIRECTIONS[idx].id);
        setCompare(false);
      } else if (e.key.toLowerCase() === 'd') {
        setMode((m) => (m === 'dark' ? 'light' : 'dark'));
      } else if (e.key.toLowerCase() === 'c') {
        setCompare((v) => !v);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  return (
    // h-dvh, not h-full: this route is a sibling of the dashboard layout, and
    // <body> is overflow-hidden with an auto-height ancestor chain, so a
    // percentage height resolves to auto and the page gets clipped instead of
    // scrolling. Binding to the viewport makes scrolling independent of layout.
    <div className="h-dvh overflow-y-auto thin-scroll">
      <div className="mx-auto w-full max-w-[110rem] px-4 py-6">
        <header className="mb-4 flex flex-wrap items-end justify-between gap-3">
          <div>
            <h1 className="text-2xl font-bold text-ink">Design Lab</h1>
            <p className="text-sm text-ink-muted">
              Four candidate design systems, one shared specimen. Switch, compare, decide on evidence.
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex rounded-lg border border-border/70 bg-surface p-0.5" role="group" aria-label="Direction">
              {DIRECTIONS.map((d, i) => (
                <button
                  key={d.id}
                  type="button"
                  onClick={() => {
                    setSingle(d.id);
                    setCompare(false);
                  }}
                  aria-pressed={!compare && single === d.id}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium transition ${
                    !compare && single === d.id ? 'bg-elevated text-ink' : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  <span className="font-mono opacity-60">{i + 1}</span> {d.name}
                </button>
              ))}
              <button
                type="button"
                onClick={() => setCompare((v) => !v)}
                aria-pressed={compare}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition ${
                  compare ? 'bg-copper text-copper-on' : 'text-ink-muted hover:text-ink'
                }`}
              >
                A/B
              </button>
            </div>
            <div className="flex rounded-lg border border-border/70 bg-surface p-0.5" role="group" aria-label="Colour scheme">
              {(['dark', 'light'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  onClick={() => setMode(m)}
                  aria-pressed={mode === m}
                  className={`rounded-md px-2.5 py-1 text-xs font-medium capitalize transition ${
                    mode === m ? 'bg-elevated text-ink' : 'text-ink-muted hover:text-ink'
                  }`}
                >
                  {m}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={() => setShowMeta((v) => !v)}
              aria-pressed={showMeta}
              className="rounded-lg border border-border/70 bg-surface px-2.5 py-1.5 text-xs font-medium text-ink-muted hover:text-ink"
            >
              {showMeta ? 'Hide' : 'Show'} notes
            </button>
            <Link
              to="/"
              className="rounded-lg border border-border/70 bg-surface px-2.5 py-1.5 text-xs font-medium text-ink-muted hover:text-ink"
            >
              Back to app
            </Link>
          </div>
        </header>

        {showMeta && !compare && (
          <div className="mb-4 grid gap-3 lg:grid-cols-2">
            <div className="glass rounded-2xl p-4">
              <h3 className="text-base font-semibold text-ink">{active.name}</h3>
              <p className="mt-0.5 text-xs text-ink-muted">{active.tagline}</p>
              <div className="mt-2">
                <DirectionMeta d={active} />
              </div>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <div>
                  <h4 className="text-xs font-semibold text-healthy">Strengths</h4>
                  <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-ink-muted">
                    {active.strengths.map((s) => (
                      <li key={s}>{s}</li>
                    ))}
                  </ul>
                </div>
                <div>
                  <h4 className="text-xs font-semibold text-warning">Risks</h4>
                  <ul className="mt-1 list-disc space-y-1 pl-4 text-xs text-ink-muted">
                    {active.risks.map((r) => (
                      <li key={r}>{r}</li>
                    ))}
                  </ul>
                </div>
              </div>
            </div>
            <ScoreCard highlight={single} />
          </div>
        )}

        {showMeta && compare && (
          <div className="mb-4 grid gap-3 lg:grid-cols-[minmax(0,1fr)_auto] lg:items-start">
            <ScoreCard />
            <label className="flex items-center gap-2 text-xs text-ink-muted">
              compare {active.name} with
              <select
                value={right}
                onChange={(e) => setRight(e.target.value as DirectionId)}
                className="rounded-md border border-border/70 bg-surface px-2 py-1 text-xs text-ink"
              >
                {DIRECTIONS.filter((d) => d.id !== single).map((d) => (
                  <option key={d.id} value={d.id}>
                    {d.name}
                  </option>
                ))}
              </select>
            </label>
          </div>
        )}

        {compare ? (
          <div className="grid gap-4 xl:grid-cols-2">
            <div>
              <p className="mb-1.5 text-xs font-semibold text-ink">{active.name}</p>
              <Frame id={single} mode={mode} />
            </div>
            <div>
              <p className="mb-1.5 text-xs font-semibold text-ink">{rightOption.name}</p>
              <Frame id={rightOption.id} mode={mode} />
            </div>
          </div>
        ) : (
          <Frame id={single} mode={mode} tall />
        )}

        <footer className="mt-6 grid gap-3 lg:grid-cols-3">
          <div className="glass rounded-2xl p-4 text-xs text-ink-muted">
            <h3 className="text-sm font-semibold text-ink">Fixed in every direction</h3>
            <ul className="mt-2 list-disc space-y-1 pl-4">
              <li>Uptime shows real durations; “running” is no longer duplicated across two columns</li>
              <li>Row actions grouped three-visible + overflow, so the destructive one stops sharing a hit-area with the safe ones</li>
              <li>Sticky headers, right-aligned numerics, tabular figures</li>
              <li>Status encoded by colour <em>and</em> shape, so it survives greyscale and colourblindness</li>
              <li>Empty, loading and partial-failure states are designed rather than absent</li>
              <li>One focus-visible ring system for keyboard users</li>
              <li>The problem state leads the page; metrics follow</li>
            </ul>
          </div>
          <div className="glass rounded-2xl p-4 text-xs text-ink-muted">
            <h3 className="text-sm font-semibold text-ink">How to read this page</h3>
            <p className="mt-2">
              Each frame is a sealed token scope (<code className="font-mono">[data-dir]</code>), so the four systems
              cannot leak into each other or into the app. The JSX inside every frame is identical — only{' '}
              <code className="font-mono">--dl-*</code> tokens change. If two frames differ in layout, that is a bug in
              the lab, not a design decision.
            </p>
            <p className="mt-2">
              Shortcuts: <kbd className="font-mono">1</kbd>–<kbd className="font-mono">4</kbd> direction,{' '}
              <kbd className="font-mono">D</kbd> theme, <kbd className="font-mono">C</kbd> compare.
            </p>
          </div>
          <div className="glass rounded-2xl p-4 text-xs text-ink-muted">
            <h3 className="text-sm font-semibold text-ink">Measured against the live app</h3>
            <ul className="mt-2 list-disc space-y-1 pl-4">
              <li>
                <strong className="text-critical">Real bug:</strong> the containers grid&apos;s <em>Uptime</em> column
                renders the literal string “running” instead of a duration — a header with no data behind it, next to a
                State column already saying “running”.
              </li>
              <li>48px rows and 11 columns mean 6–7 containers per viewport plus a horizontal scrollbar</li>
              <li>
                No <code className="font-mono">@font-face</code> or webfont link exists anywhere, yet
                tailwind.config.js names Space Grotesk and JetBrains Mono — so the display type in the design doc is
                theoretical and titles render in the browser default
              </li>
              <li>tailwind.config.js is inert under Tailwind v4&apos;s CSS-first theme and is a parse error in eslint</li>
              <li>
                Everything else is in better shape than it looks: an automated sweep of every visible text node found
                <strong> zero</strong> WCAG AA contrast failures in either theme, and every row action button already
                carries an aria-label
              </li>
            </ul>
          </div>
        </footer>
      </div>
    </div>
  );
}
