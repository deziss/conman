import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import {
  FOLD_KNOB_BUTTON,
  FOLD_KNOB_FRAME,
  FOLD_KNOB_SIZE_PX,
  ICON_SLOT,
  MENU_ITEM,
  MENU_PANEL,
  META_ROW,
  NAV_ROW,
  RAIL_WIDTH_REM,
  EXPANDED_WIDTH_REM,
  foldKnobBoxStyle,
  railLabelClass,
  sidebarWidthVars,
  HOST_SEARCH_THRESHOLD,
  MENU_FIELD,
  MENU_FIELD_STICKY,
  MENU_PANEL_PADDING,
  filterHosts,
} from './sidebar';

/**
 * The fold has to move one number and nothing else. These assert the contract
 * that keeps it smooth, which is easy to undo by accident: adding a
 * `w-0`/`hidden`/`px-2` toggle to a row re-introduces the mid-animation reflow.
 */
describe('sidebar rail geometry', () => {
  it('publishes the width as one custom property on the layout root', () => {
    expect(sidebarWidthVars(true)).toEqual({ '--sidebar-width': `${RAIL_WIDTH_REM}rem` });
    expect(sidebarWidthVars(false)).toEqual({ '--sidebar-width': `${EXPANDED_WIDTH_REM}rem` });
  });

  it('fits the 40px icon box, its gutter and the scrollbar channel in the rail', () => {
    // 40px icon slot + 12px left gutter + ~20px of slack.
    expect(RAIL_WIDTH_REM * 16).toBeGreaterThanOrEqual(72);
    expect(EXPANDED_WIDTH_REM).toBeGreaterThan(RAIL_WIDTH_REM);
  });

  it('animates only opacity and transform on labels, never layout', () => {
    const folded = railLabelClass(true).split(' ');
    const open = railLabelClass(false).split(' ');
    const onlyInFolded = folded.filter((c) => !open.includes(c));
    const onlyInOpen = open.filter((c) => !folded.includes(c));
    expect([...onlyInFolded, ...onlyInOpen].sort()).toEqual([
      '-translate-x-1',
      'opacity-0',
      'opacity-100',
      'translate-x-0',
    ]);
    for (const cls of [...folded, ...open]) {
      expect(cls).not.toMatch(/^(hidden|w-0|overflow-visible|block|inline-flex)$/);
    }
  });

  it('keeps label cropping non-destructive so text never reflows the row', () => {
    for (const cls of [railLabelClass(true), railLabelClass(false)]) {
      expect(cls).toContain('min-w-0');
      expect(cls).toContain('overflow-hidden');
      expect(cls).toContain('whitespace-nowrap');
      expect(cls).toContain('flex-1');
    }
  });

  it('shares one row and icon-box recipe between both modes', () => {
    // `NAV_ROW`/`ICON_SLOT` contain no variant-conditional metrics.
    expect(NAV_ROW).not.toMatch(/(lg|md|sm):|dark:|group-/);
    expect(NAV_ROW).toContain('h-11');
    expect(ICON_SLOT).toContain('h-10');
    expect(ICON_SLOT).toContain('w-10');
    expect(ICON_SLOT).toContain('shrink-0');
  });

  it('does not toggle row metrics on the collapsed flag in Sidebar.tsx', () => {
    const source = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    const offenders: string[] = [];
    source.split('\n').forEach((line, i) => {
      // e.g. isCollapsed ? 'justify-center px-2' : 'px-4'
      const m = line.match(/isCollapsed\s*\?\s*'([^']*)'\s*:\s*'([^']*)'/);
      if (!m) return;
      // The host popover is allowed to resize and change anchoring: it is a
      // floating panel that flips from below the trigger to the rail's right
      // edge, not a row inside the rail.
      if (line.includes('left-full')) return;
      const metrics = /(?:^|\s)(?:p[lxysbtre]?-|m[lxysbtre]?-|h-|w-|justify-|items-|flex-|hidden|space-)/;
      if (metrics.test(m[1]) || metrics.test(m[2])) {
        offenders.push(`Sidebar.tsx:${i + 1}  ${line.trim().slice(0, 110)}`);
      }
    });
    expect(offenders).toEqual([]);
  });

  it('keeps the footer on the nav row recipe instead of a narrower one', () => {
    // The old footer rows used their own 36px height and a 24px leading box with
    // `ROW_PAD`, which put their icons at x=27.5 when every other rail row lands
    // at x=35.5, and their labels inherited the button's `text-align: center`.
    const source = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    expect(source).not.toContain('FooterRow');
    const menu = source.slice(source.indexOf('const AccountMenu = ({'));
    expect(menu.slice(0, menu.indexOf('const MENU_ICON'))).toContain('NAV_ROW');
    // A <button>'s UA `text-align: center` inherits into label spans, so anything
    // with text inside the rail states its alignment.
    expect(MENU_ITEM).toContain('text-left');
    expect(META_ROW).toContain('text-left');
  });

  it('keeps the fold knob centred on the border and out of the clip', () => {
    // `absolute` would be clipped by the aside's `overflow-y: auto`, so the knob
    // that straddles the border has to be `fixed` and derive x from the width
    // token instead of being placed by flow.
    expect(FOLD_KNOB_FRAME).toContain('fixed');
    expect(FOLD_KNOB_FRAME).toMatch(/z-\[55\]/);
    expect(String(foldKnobBoxStyle.left)).toContain('var(--sidebar-width)');
    expect(String(foldKnobBoxStyle.left)).toContain(`${FOLD_KNOB_SIZE_PX / 2}px`);
    // Round, opaque, and it fills its box (the tooltip wrapper is a grid child).
    expect(FOLD_KNOB_BUTTON).toContain('rounded-full');
    expect(FOLD_KNOB_BUTTON).toContain('bg-elevated');
    expect(FOLD_KNOB_BUTTON).toContain('h-full');
  });

  it('paints menu panels above the positioned nav rows', () => {
    // Nav rows are `position: relative` (active indicator), so an unpositioned
    // popover that comes earlier in the DOM is painted underneath them.
    expect(MENU_PANEL).toMatch(/(?:^|\s)z-\d+/);
  });

  it('mounts one fold control that states its own state', () => {
    const source = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    // The full-width "Collapse" row is gone; the control is the knob only.
    expect(source).not.toContain('FoldButton');
    expect(source).toContain('FoldKnob');
    // Icon flips with the state rather than the row's metrics, which the metric
    // guard above already forbids.
    const knob = source.slice(source.indexOf('const FoldKnob'));
    expect(knob).toContain('aria-controls="sidebar-nav"');
    expect(knob).toContain('aria-expanded');
    expect(knob).toMatch(/isCollapsed \? \(\s*<ChevronDoubleRightIcon/);
    // The wordmark links home, so the rail no longer needs a second fold target.
    expect(source).toMatch(/aria-label="Conman dashboard"/);
  });

  it('renders the wordmark as the two-tone brand lockup', () => {
    const sidebar = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    // The wordmark lives in one place so every surface gets the same lockup.
    expect(sidebar).toContain('<BrandWordmark');

    const logo = readFileSync(resolve(__dirname, '../components/ConmanLogo.tsx'), 'utf8');
    // `CON` in ice and `MAN` in copper - the same pairing the cube mark uses.
    expect(logo).toMatch(/text-ice">CON<\/span>/);
    expect(logo).toMatch(/text-copper">MAN<\/span>/);
    // Split colouring must not double-read for screen readers.
    expect(logo).toMatch(/aria-hidden="true">[\s\S]*?CON[\s\S]*?<\/span>\s*<span className="sr-only">Conman/);
  });

  it('files the activity log under Parameters, not Manage', () => {
    const source = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    const params = source.slice(source.indexOf("title: 'Parameters'"), source.indexOf("title: 'System'"));
    const manage = source.slice(source.indexOf("title: 'Manage'"), source.indexOf("title: 'Parameters'"));
    expect(params).toContain("to: '/activities'");
    expect(manage).not.toContain("to: '/activities'");
  });

  it('gives menu rows a rounded hover that clears the panel edge by one step', () => {
    // A square highlight hugging the glyphs reads as a text-selection artifact.
    // Rounding the row only looks right if the panel leaves a gutter around it.
    expect(MENU_ITEM).toMatch(/\srounded-md\s|\srounded-md$/);
    expect(MENU_PANEL_PADDING).toMatch(/^p-\d+$/);
    expect(MENU_PANEL).toContain(MENU_PANEL_PADDING);
  });

  it('sticks the agent search field above a long list', () => {
    // Sticky needs a stacking context below the popover's z-30 but above the rows.
    expect(MENU_FIELD_STICKY).toMatch(/\bsticky\b.*\btop-0\b.*\bz-10\b/);
    // its own background, else rows scroll visibly underneath the rule
    expect(MENU_FIELD_STICKY).toContain('bg-surface');
    expect(MENU_FIELD_STICKY).toMatch(/\bborder-b\b/);
    expect(MENU_FIELD).toMatch(/\bpl-7\b/); // room for the leading icon
  });

  it('filters agents by name or hostname, case- and whitespace-insensitively', () => {
    const hosts = [
      { name: 'Production Box', hostname: 'prod-01.internal' },
      { name: 'staging', hostname: '10.0.0.7' },
      { name: 'Edge Cache', hostname: undefined },
    ];
    expect(filterHosts(hosts, '')).toEqual(hosts);
    expect(filterHosts(hosts, '   ')).toEqual(hosts);
    expect(filterHosts(hosts, 'PROD').map((h) => h.name)).toEqual(['Production Box']);
    expect(filterHosts(hosts, '10.0.0.7').map((h) => h.name)).toEqual(['staging']);
    expect(filterHosts(hosts, 'edge')).toEqual([hosts[2]]);
    expect(filterHosts(hosts, 'nope')).toEqual([]);
  });

  it('keeps the search field available for any fleet size', () => {
    // The field must not be hidden on small fleets — users expect to find it.
    // The threshold only switches the placeholder to the counted form.
    expect(HOST_SEARCH_THRESHOLD).toBeGreaterThanOrEqual(3);
    expect(HOST_SEARCH_THRESHOLD).toBeLessThanOrEqual(10);
  });

  it('wires the agent search into the host list, and only there needed', () => {
    const source = readFileSync(resolve(__dirname, '../components/Sidebar.tsx'), 'utf8');
    const hostList = source.slice(source.indexOf('const HostList ='));
    expect(hostList).toContain('filterHosts(hosts, query)');
    expect(hostList).toContain('HOST_SEARCH_THRESHOLD');
    expect(hostList).toContain('aria-label="Search agents"');
    expect(hostList).toContain('MENU_FIELD_STICKY');
    // no field when the fleet fits a glance, and a named empty state when it does not
    expect(hostList).toMatch(/showSearch && \(/);
    expect(hostList).toContain('No agent matches');
  });

  it('hides the rail scrollbar while collapsed', () => {
    const css = readFileSync(resolve(__dirname, '../index.css'), 'utf8');
    expect(css).toMatch(
      /\.sidebar-nav\[data-collapsed='true'\]\s*\{[^}]*scrollbar-width:\s*none/,
    );
    expect(css).toMatch(
      /\.sidebar-nav\[data-collapsed='true'\]::-webkit-scrollbar\s*\{[^}]*width:\s*0/,
    );
  });
});
