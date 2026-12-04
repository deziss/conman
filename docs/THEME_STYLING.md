---
description: ConMan design tokens ("Tactical Ice & Copper") and how to style new UI
---

# Theme & Styling

All colour in the dashboard comes from **tokens** in
[frontend/src/tokens.css](../frontend/src/tokens.css). You pick a *role*
("primary text", "danger", "focus ring"); the stylesheet decides the hex for the
active theme.

**Do not write palette classes.** `text-slate-400`, `bg-cyan-500`,
`bg-white dark:bg-slate-900` and friends are gone from the app, and every rule
below exists because one of them was once load-bearing and wrong.

## The two accents, and what each one means

| Accent | Where it goes |
| --- | --- |
| **Copper** `--brand-accent` | Primary CTAs, active nav indicator, destructive-confirm emphasis, wordmark |
| **Glacial Ice** `--accent-secondary` | Focus rings, command-palette selection, inline links, telemetry sparklines, secondary buttons, active filter chips |

Everything else is **semantic status** (`healthy` / `warning` / `critical` /
`info`) or **runtime identity** (`containerd` / `podman` / `docker`). Status and
runtime colours are never used for actions, and accents are never used for
status. Indigo (`info`) is informational only — it is not a button colour.

If you find yourself reaching for `bg-info` on a button, you want `bg-copper`.

## Utilities you get for free

`@theme inline` in `tokens.css` publishes each token as a Tailwind utility:

| Token | Utilities |
| --- | --- |
| `--bg-canvas` | `bg-canvas`, `text-canvas`, `border-canvas` |
| `--bg-surface` | `bg-surface` … |
| `--bg-elevated` | `bg-elevated` … |
| `--bg-body` | `bg-body` (the app background) |
| `--bg-scrim` | `bg-scrim/60` (modal backdrops) |
| `--border-subtle` | `border-border`, `divide-border` |
| `--border-strong` | `border-border-strong` (visible input outlines) |
| `--text-primary` | `text-ink` |
| `--text-secondary` | `text-ink-muted` |
| `--text-on-accent` | `text-on-accent` (label on any saturated fill) |
| `--brand-accent` | `bg-copper`, `text-copper`, `border-copper` |
| `--brand-accent-strong` | `hover:bg-copper-strong` |
| `--brand-accent-text` | `text-copper-on` |
| `--accent-secondary` | `bg-ice`, `text-ice`, `ring-ice` |
| `--accent-secondary-muted` | `bg-ice-muted` |
| `--status-healthy` | `bg-healthy`, `text-healthy`, … |
| `--status-warning` | `bg-warning`, … |
| `--status-critical` | `bg-critical`, … |
| `--status-info` / `-strong` | `bg-info`, `text-info`, … |
| `--runtime-containerd` | `text-runtime-containerd`, `bg-runtime-containerd` |
| `--runtime-podman` | `…-runtime-podman` |
| `--runtime-docker` | `…-runtime-docker` |
| `--ui-radius` | `rounded-ui` |

Any of them accept an opacity modifier: `bg-critical/10`, `border-ice/30`.

**Theme is a `dark` / `light` class on `<html>`.**
[themeBootstrap.ts](../frontend/src/lib/themeBootstrap.ts) resolves it (stored
choice → OS preference → dark) and `main.tsx` applies it before React renders;
[ThemeContext.tsx](../frontend/src/contexts/ThemeContext.tsx) uses the same
module, so the priority order exists once. `:root` carries the dark values, so a
document that has not been themed yet can only ever render dark, never
white-on-white. Do not move the theme write back into a `useEffect` — that
repaints light users' first frame dark — and do not replace the module with an
inline `<script>` in `index.html`, which a CSP without `unsafe-inline` would
block. There is no `data-mode` attribute and no stylesheet-level
`prefers-color-scheme` query; the user picks.

## Recipes

Shared class recipes live in
[frontend/src/lib/ui.ts](../frontend/src/lib/ui.ts). Use them instead of
retyping a button:

```tsx
import { clsx } from 'clsx';
import { buttonVariants, controlBase, focusRing, navItem, inlineLink, sectionLabel } from '../lib/ui';

<button className={buttonVariants({ variant: 'primary' })}>Deploy</button>
<button className={buttonVariants({ variant: 'danger', size: 'sm' })}>Delete</button>
<input className={controlBase} />
<NavLink className={({ isActive }) => clsx(navItem(isActive), 'px-4')} />
<button className={clsx(inlineLink, 'text-xs')}>Help</button>
<p className={sectionLabel}>Parameters</p>
```

`navItem` draws the 2px copper left bar on the active item; there is exactly one
active-nav style in the app now, and it used to be eight.

## Colours in JavaScript

Terminal themes and chart strokes cannot take Tailwind classes. Read the live
token instead of hardcoding, via
[frontend/src/lib/theme.ts](../frontend/src/lib/theme.ts):

```tsx
import { token, terminalTheme, useChartColors } from '../lib/theme';

const term = new XTerm({ theme: terminalTheme() });   // follows .dark/.light
const { cpu, memory } = useChartColors();            // re-renders on theme change
<Area stroke={cpu} fill={cpu} />
```

`token('--brand-accent', '#e08e5a')` resolves any custom property; always pass a
fallback, because `getComputedStyle` returns `''` if the property is missing.

Note that many consumers can use the variable directly and skip the JS —
`stroke="var(--border-subtle)"` works inside SVG and Recharts props.

## Rules this codebase follows

- **Never `text-white` on a fill.** Use `text-on-accent` for labels on saturated
  backgrounds and `text-ink` for text on surfaces. White is invisible on the
  light canvas, and white-on-bright-fill measures 1.7–3.0:1 in dark mode.
- **Never `dark:` a token.** Tokens already switch themes, so
  `bg-surface dark:bg-slate-900` is redundant, and `dark:` variants sort *after*
  base utilities — a leftover `dark:bg-slate-800` silently overrides
  `bg-surface`. A `dark:` modifier on a token is only legitimate when it changes
  the *alpha*, e.g. `bg-critical/10 dark:bg-critical/20`.
- **A hover must differ from the base state — in both themes.** `bg-ice hover:bg-ice`
  is dead feedback; step to `hover:bg-ice-strong`. There are `-strong` variants for
  copper, ice and info; for the rest use an alpha step (`hover:bg-critical/85`).
  The subtler failure is writing the hover only for one theme: `text-ink-muted
  dark:hover:text-ink` leaves light mode completely static, because a bare
  `hover:` sorts *after* `dark:` and a `dark:hover:` has no effect in light mode.
  Express the hover once, un-prefixed, unless the two themes genuinely need
  different steps.
- **Focus is never removed.** `focus:outline-none` with no replacement is an a11y
  failure. `focusRing` / `controlBase` give a consistent ice ring, and
  `index.css` sets a global `:focus-visible` outline as a safety net.
- **Modal backdrops use `bg-scrim/60`**, which stays near-black in both modes on
  purpose — a light scrim would read as a highlight instead of a dim.
- **No web fonts.** The product's positioning is zero outbound calls; an
  air-gapped dashboard must not depend on fonts.googleapis.com. Use the token
  font stacks (`font-mono` resolves to `ui-monospace, …`).
- **Don't add a `tailwind.config.js` theme.** This project is Tailwind v4
  CSS-first; the config file is inert unless you add `@config`, which we do not
  want.

## The guard

[frontend/src/tokens.test.ts](../frontend/src/tokens.test.ts) parses
`tokens.css` and asserts WCAG contrast for every text/fill pair (≥ 4.5:1),
non-text UI (≥ 3:1), hue separation ≥ 15° between accents/status/runtime badges,
that both themes define the same tokens, and that `@theme inline` maps all of
them. It runs in `npm run test`.

That suite exists because a hand-written palette spec shipped with four colours
that failed: a light-mode copper that could not carry a white label (4.04:1), a
light `--status-healthy` at 3.60:1, and `--status-info` at `#38bdf8`, which is
5.4° and 1.10:1 from Glacial Ice — two names for one colour. Re-run the tests
after touching any hex.

```powershell
cd frontend
npx vitest run src/tokens   # token contracts
npx vite build              # then grep dist CSS if a utility looks missing
```

If a class is missing from the build output, the usual cause is a token name in
JSX that has no `@theme inline` entry — the build succeeds silently.
