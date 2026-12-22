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
| **Copper** `--brand-accent` | Primary CTAs, active nav indicator, destructive-confirm emphasis, the trailing **MAN** of the wordmark |
| **Glacial Ice** `--accent-secondary` | Focus rings, command-palette selection, inline links, telemetry sparklines, secondary buttons, active filter chips, the leading **CON** of the wordmark |

The wordmark is two-tone on purpose — ice `CON` + copper `MAN` — the same pairing
the cube mark already uses, so text and icon read as one lockup. It lives in one
place, [`BrandWordmark`](../frontend/src/components/ConmanLogo.tsx); never
hand-roll the split elsewhere. Both halves clear AA in each theme (≥5:1 light,
≥7:1 dark) at the sizes the app renders, and the split letters are `aria-hidden`
with an `sr-only` "Conman" so it is announced once, not as "CONMAN" plus a word.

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

## Loading states

Every page fetches something. What it paints while that request is in flight is a
design decision, and getting it wrong is worse than ugly — it is a false report
about the fleet. The rules:

**Never paint a value you have not got.** A counter initialised to `0` and
updated later reports "0 OOM kills" about a fleet that may have several. A list
initialised to `[]` and rendered through an empty-state reports "No networks
found" while the request is still on the wire, and "Container not found" while
the host list that resolves the id is still loading. Placeholder the value, or
withhold the empty state — `useHost().loading` exists precisely so a page can
tell "the fleet is empty" apart from "the fleet is unknown".

**First load and refresh are different.** Nothing on screen yet earns a skeleton
(`LoadingState`, or `SkeletonRow` inside a table). Rows already present must
survive a refresh: wrap the table in `BusyTable` and let the Refresh button spin.
Replacing a table with grey boxes for the duration of a re-read destroys the row
the operator was reading, which is why the refresh used to be a no-op — people
dared not press it.

**One indicator per request, not per cell.** A `GET /system/df` fills the size of
24 volumes. Twenty-four spinners imply twenty-four requests and make the table
look broken; the indicator belongs on the column header. While a value is
pending, draw `—` (pending), never `N/A` (unavailable) — the two read the same
and the wrong one invites a reload that starts another expensive scan.

**Distinguish "pending" from "unavailable" from "empty".** They are three
different sentences and operators act on each differently.

```tsx
import { SkeletonBar, SkeletonRow, BusyTable } from '../components/ui/Skeleton';

<SkeletonBar label="Loading OOM kill count" className="h-7 w-12" />   // announced
<SkeletonBar className="h-4 w-24" />                                   // decorative
<BusyTable busy={refreshing} label="Loading volumes...">{table}</BusyTable>
```

`SkeletonBar` announces itself (`role="status"`) when given a `label`, and is
`aria-hidden` without one, so a screen reader hears "Loading OOM kill count"
rather than a wall of shimmering divs. `BusyTable` sets `aria-busy` and adds a
`sr-only` live region; it deliberately does not hide its children.

The shimmer is `animate-shimmer` in `index.css`, and the travelling indeterminate
bar in `BusyTable` is `animate-track-indeterminate`. They are not
interchangeable: `animate-shimmer` paints a `::after` gradient over a
`position: relative` box, so putting it on a child bar produces something that
never moves.

**A request in flight must not outlive the modal.** `✕`, Escape and backdrop
click are all disabled while a deploy, registration or save is running. Dismissing
a modal mid-write abandons an operation the operator cannot see the result of.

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
- **Focus is never removed, and focus is always ice.** `focus:outline-none` with no
  replacement is an a11y failure, and it is easy to commit one by accident: the
  safety-net outline in `index.css` is written as
  `:where(a, button, input, select, textarea, [tabindex]):focus-visible`, and
  `:where()` contributes *zero specificity*, so any single `focus:outline-none`
  utility on that element beats it. Eighty-six of them were sitting in the
  codebase. If a control carries `focus:outline-none` it must also carry
  `focus-visible:ring-2 focus-visible:ring-ice`. The exception is Headless UI
  containers it renders that are not themselves focusable (`Tab.Panel`,
  `Menu.Items`, `Listbox.Options`) — focus lands on their children instead.
- **Status colours are never a focus ring.** `focus:ring-critical` makes "this
  field is selected" read as "this field is broken"; it is the one place the
  secondary accent is mandatory. Red/green/amber focus rings were the most
  common violation in this repo. `focus.test.ts` enforces both rules.
- **Modal backdrops use `bg-scrim/60`**, which stays near-black in both modes on
  purpose — a light scrim would read as a highlight instead of a dim.
- **No web fonts.** The product's positioning is zero outbound calls; an
  air-gapped dashboard must not depend on fonts.googleapis.com. Use the token
  font stacks (`font-mono` resolves to `ui-monospace, …`).
- **Don't add a `tailwind.config.js` theme.** This project is Tailwind v4
  CSS-first; the config file is inert unless you add `@config`, which we do not
  want.
- **A "gradient" must actually be a gradient, and its hover must move.**
  `from-info to-info` is a flat fill in gradient clothing, and
  `from-ice to-info hover:from-ice hover:to-info` is dead hover feedback. Both
  survive review precisely because they are invisible in a screenshot, so
  [frontend/src/gradients.test.ts](../frontend/src/gradients.test.ts) fails on
  them. If you want one colour, write `bg-warning`, not a two-stop gradient.
- **A sticky table header is opaque.** `sticky top-0` rows scroll *underneath*
  the header, so `bg-elevated/90` lets a line of cell text bleed through the
  column labels. `backdrop-blur` cannot rescue it either — the backdrop is a
  moving table, not a static surface. Write `bg-elevated`, full stop. Five
  headers shipped translucent before this was pinned down.
- **Sortable headers are keyboard-operable and announce their state.** A `<th>`
  with an `onClick` is unreachable from the keyboard. Pair the click with
  `tabIndex={0}` plus Enter/Space, and set `aria-sort` to `ascending`,
  `descending`, or `none` — `none` is the correct value for "sortable, currently
  unsorted", so declare it on every sortable column, not just the active one. If
  the column cycles asc → desc → off, a bare "sorted" announcement is wrong;
  only these three values can express it.
- **Every page has exactly one `<h1>`, and it is the page title.** The title
  element carries `.page-title`; the section heading underneath it is an `h2`.
  Most list pages shipped an `h2` for the title, so the page had no first
  heading at all and a screen-reader user got "heading level 2" as the top of
  the document. Keep identity values *out* of the heading: `<h1>{name}{status}</h1>`
  announces "meet-admin-rabbitmqrunning" as one run-on word, so the status badge
  belongs in a sibling element, not inside the `h1`.
- **A count badge inside a heading gets a spoken label.** A bare `{n}` inside the
  `h1` is announced as part of the title, so "Containers" becomes "Containers12".
  Render the number twice: an `.sr-only` phrase that says what is being counted
  (`{n} total`) and the visual chip marked `aria-hidden="true"`.
- **A page's title is set by its route, not by the page.**
  [frontend/src/lib/usePageTitle.ts](../frontend/src/lib/usePageTitle.ts) maps
  the location to a document title and `DashboardLayout` calls it, so all
  authenticated routes are covered and none can forget to clean up. `Landing`
  and `Login` render outside the layout, so they call `formatTitle()` directly.
  Do not assign `document.title` from a page component.
- **A utility class must exist as a token.** Tailwind v4 generates a class only
  if a matching `--color-*` exists in `@theme inline`, so a plausible-looking
  invention like `bg-field`, `text-text` or `text-status-healthy` compiles and
  renders *nothing*. The build stays green and the element silently inherits.
  Check `tokens.css` before using a colour utility, and remember the real names:
  `text-ink` (not `text-text`), `bg-elevated` (not `bg-field`), `text-critical`
  / `text-healthy` (not `text-status-*`), `text-on-accent` (not `text-canvas`).
- **Forms use real semantics, not painted ones.** `<label>` needs `htmlFor`
  pointing at the input's `id` — a `<label>` merely placed above a field gives
  assistive tech an unnamed control, which is exactly what the sign-in form
  shipped with. Use `useId()` for the pairing. Error text is referenced by
  `aria-describedby` and marked with `aria-invalid`; submission state goes in an
  `aria-live` region. Never write `autoComplete="off"` on a login form: it blocks
  password managers, which is the opposite of what a security product should do.
- **Gradients obey the dual-accent rule like any other fill.** A primary CTA is
  copper however it is painted: `bg-copper hover:bg-copper-strong`, never
  `bg-gradient-to-r from-ice to-info`. Keep gradients where the second colour
  carries meaning: the wordmark and brand chip run ice to copper because they
  *are* the two accents, progress bars and shimmer skeletons use ice/info
  because they are telemetry, and `from-warning to-critical` means escalation.
  Anything else should be a solid token fill.

## The guard

[frontend/src/gradients.test.ts](../frontend/src/gradients.test.ts) sweeps every
`className` literal in `src` for the two gradient artefacts described above.

[frontend/src/focus.test.ts](../frontend/src/focus.test.ts) does the same for
focus: it pairs each `focus:outline-none` with the JSX element it is applied to
and fails if a focusable one has no ring, and fails if any focus ring or border
is a colour other than ice.

[frontend/src/tokens.test.ts](../frontend/src/tokens.test.ts) parses
`tokens.css` and asserts WCAG contrast for every text/fill pair (≥ 4.5:1),
non-text UI (≥ 3:1), hue separation ≥ 15° between accents/status/runtime badges,
that both themes define the same tokens, and that `@theme inline` maps all of
them. It runs in `npm run test`.

[frontend/src/lib/density.test.ts](../frontend/src/lib/density.test.ts) exists
because the Compact Density switch was a silent no-op. It asserts that
`html.density-compact` rules reach the table *and* `main`, that the stylesheet
contains no selector matching nothing in the tree (three did: `.glass-card`,
`.compact-table-cell`, `.compact-dense-py` — invented class names that no
component ever rendered), and that no ungated `!important` leaks into
comfortable mode. When you add a preference, add its selector here; a setting
whose CSS never applies is worse than no setting, because the operator has
already been told it is on.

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
