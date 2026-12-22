import { useMemo, useRef, useState, type ComponentType, type ReactNode } from 'react';
import { clsx } from 'clsx';
import { NavLink } from 'react-router-dom';
import { Popover, PopoverButton, PopoverPanel } from '@headlessui/react';
import { useLicense } from '../contexts/LicenseContext';
import { TIER_LABELS, TIER_TEXT_COLOR } from '../types/license';
import { useTheme, type Theme } from '../contexts/ThemeContext';
import { useAuth, getInitials } from '../contexts/AuthContext';
import { useHost } from '../contexts/HostContext';
import { APP_CONFIG } from '../constants/app';
import { HelpModal } from './modals/HelpModal';
import { SupportModal } from './modals/SupportModal';
import { ContactModal } from './modals/ContactModal';
import { SubscriptionModal } from './modals/SubscriptionModal';
import { ConmanLogo, BrandWordmark } from './ConmanLogo';
import { RailTip } from './RailTip';
import { focusRing, sectionLabel } from '../lib/ui';
import {
  ACTIVE_INDICATOR,
  FOLD_KNOB_BUTTON,
  FOLD_KNOB_FRAME,
  foldKnobBoxStyle,
  filterHosts,
  HOST_SEARCH_THRESHOLD,
  hostFlyoutPlacement,
  ICON_SLOT,
  MENU_FIELD,
  MENU_FIELD_STICKY,
  MENU_PANEL,
  META_ROW,
  MENU_ITEM,
  NAV_ROW,
  RAIL_BLOCK,
  RAIL_PAD,
  FRAME_ROW_PAD,
  flyoutPlacement,
  railLabelClass,
  sidebarFrameClass,
} from '../lib/sidebar';
import {
  ArchiveBoxIcon,
  ArrowLeftOnRectangleIcon,
  ChartBarIcon,
  ChartBarSquareIcon,
  BoltIcon,
  ChevronDoubleLeftIcon,
  ChevronDoubleRightIcon,
  ChevronUpDownIcon,
  MagnifyingGlassIcon,
  CircleStackIcon,
  Cog6ToothIcon,
  EnvelopeIcon,
  HomeIcon,
  KeyIcon,
  LifebuoyIcon,
  LockClosedIcon,
  MoonIcon,
  PhotoIcon,
  QuestionMarkCircleIcon,
  ServerStackIcon,
  SignalIcon,
  SparklesIcon,
  Square3Stack3DIcon,
  SunIcon,
  UserIcon,
  RectangleStackIcon,
} from '@heroicons/react/24/outline';

type IconType = ComponentType<{ className?: string }>;

interface NavEntry {
  to: string;
  label: string;
  icon: IconType;
  /** Licence gate. A locked destination keeps its row and shows the lock. */
  feature?: string;
}

/* Stacks and Containers used to share Square3Stack3DIcon, which made the icon-only
   rail ambiguous. Stacks keep the stacked planes; Containers take the cylinder. */
const SECTIONS: { title: string; entries: NavEntry[] }[] = [
  {
    title: 'Manage',
    entries: [
      { to: '/stacks', label: 'Stacks', icon: Square3Stack3DIcon, feature: 'stacks' },
      { to: '/containers', label: 'Containers', icon: CircleStackIcon },
      { to: '/namespaces', label: 'Namespaces', icon: RectangleStackIcon, feature: 'workloads' },
      { to: '/images', label: 'Images', icon: PhotoIcon },
      { to: '/networks', label: 'Networks', icon: SignalIcon },
      { to: '/volumes', label: 'Volumes', icon: ArchiveBoxIcon },
      { to: '/reports', label: 'Reports', icon: ChartBarSquareIcon, feature: 'reports' },
    ],
  },
  {
    // Activity Log moved here from Manage: it is not a resource you operate on,
    // it is the record of what was operated on, which belongs with the config
    // section rather than in the middle of the Docker object list.
    title: 'Parameters',
    entries: [
      { to: '/hosts', label: 'Hosts', icon: ServerStackIcon },
      { to: '/users', label: 'Users', icon: UserIcon },
      { to: '/activities', label: 'Activity Log', icon: BoltIcon },
    ],
  },
  {
    title: 'System',
    entries: [
      { to: '/profile', label: 'Profile', icon: KeyIcon },
      { to: '/settings', label: 'Settings', icon: Cog6ToothIcon },
    ],
  },
];

/**
 * Sidebar.
 *
 * Two structural faults made the fold feel janky, and neither was a timing value:
 *
 *   1. Every row traded metrics when folding (`justify-center px-2` for `px-4`,
 *      `w-0` for `w-auto`, `hidden` for `flex`). None of those interpolate, so the
 *      list re-laid-out mid-animation and the motion read as a snap. Both modes now
 *      use the same row and icon-box classes (`NAV_ROW`, `ICON_SLOT`) and the only
 *      thing that animates is a label's opacity and x-shift: collapsing crops text
 *      instead of moving rows.
 *   2. The rail overflowed with no scroll rule anywhere, so the browser painted a
 *      native scrollbar on top of the icons. `.thin-scroll` plus the
 *      `.sidebar-nav[data-collapsed]` rule in index.css own that now.
 *
 * Width is not decided here at all: the layout root publishes `--sidebar-width`
 * (lib/sidebar.ts) and this frame and the main region both read it, which is what
 * keeps the two in lockstep.
 */
export const Sidebar = ({ isCollapsed, toggle }: { isCollapsed: boolean; toggle: () => void }) => {
  const { theme, toggleTheme } = useTheme();
  const [isHelpOpen, setIsHelpOpen] = useState(false);
  const [isSupportOpen, setIsSupportOpen] = useState(false);
  const [isContactOpen, setIsContactOpen] = useState(false);
  const [isSubscriptionOpen, setIsSubscriptionOpen] = useState(false);
  const { logout, user } = useAuth();
  const { license, hasFeature } = useLicense();

  return (
    <>
      <aside
        data-collapsed={isCollapsed}
        className={clsx(
          // Clipping frame: nothing in the rail paints outside it, and the auto
          // opt-out of `min-width: auto` is what stops a flex child from sizing
          // itself past 72px. The host flyout is `fixed`, so it is unaffected.
          'fixed top-0 left-0 z-50 flex h-screen flex-col overflow-y-auto border-r border-border bg-surface',
          sidebarFrameClass,
        )}
      >
        {/* The brand doubles as the home link, the way every app with a sidebar
            does it, so the fold knob can have the row it used to share with a
            "Collapse" entry. `end` on the NavLink so `/` does not stay lit while
            a section route is active. */}
        <NavLink
          to="/"
          aria-label="Conman dashboard"
          className={clsx(
            // No gap: the 40px mark box already carries its own slack, and the
            // wordmark has to start on the same x as every label below it.
            'flex h-14 shrink-0 items-center',
            RAIL_BLOCK,
            FRAME_ROW_PAD,
            focusRing,
          )}
        >
          <span className="grid h-10 w-10 shrink-0 place-items-center">
            <ConmanLogo size={28} />
          </span>
          {/* Folded, the wordmark has nowhere to go inside 71px, so it hides on
              the frame rather than being painted outside it: the icon keeps its
              own size and no half-lettering is left at the rail's edge. */}
          <span className={railLabelClass(isCollapsed)}>
            {/* Two-tone, matching the cube mark: ice `CON` + copper `MAN`. Both
                are brand tokens (tokens.css), which is what makes the split read
                as the logo rather than a broken render. */}
            <BrandWordmark className="text-lg" />
          </span>
        </NavLink>

        <FoldKnob isCollapsed={isCollapsed} toggle={toggle} />

        <HostSwitcher isCollapsed={isCollapsed} />

        <nav
          id="sidebar-nav"
          aria-label="Primary"
          data-collapsed={isCollapsed}
          className="sidebar-nav thin-scroll mt-1 min-h-0 flex-1 overflow-y-auto overflow-x-hidden px-2 pb-2"
        >
          <ul>
            <NavRow
              entry={{ to: '/', label: 'Dashboard', icon: HomeIcon }}
              isCollapsed={isCollapsed}
            />
            {/* Analytics sits with Dashboard rather than in Manage: both are
                read-only views of the host, not resources you operate on.
                Reports keeps ChartBarSquareIcon, so Analytics takes the plain
                bar chart to keep the icon-only rail unambiguous. */}
            <NavRow
              entry={{ to: '/analytics', label: 'Analytics', icon: ChartBarIcon }}
              isCollapsed={isCollapsed}
            />
          </ul>
          {SECTIONS.map((section) => (
            <div key={section.title}>
              <SectionHeader title={section.title} isCollapsed={isCollapsed} />
              <ul className="space-y-0.5">
                {section.entries.map((entry) => (
                  <NavRow
                    key={entry.to}
                    entry={entry}
                    isCollapsed={isCollapsed}
                    locked={Boolean(entry.feature) && !hasFeature(entry.feature as string)}
                  />
                ))}
              </ul>
            </div>
          ))}
        </nav>

        <div className={clsx('shrink-0 border-t border-border py-1.5', RAIL_BLOCK, RAIL_PAD)}>
          <AccountMenu
            isCollapsed={isCollapsed}
            name={user?.name || 'Data Admin'}
            email={user?.email || ''}
            initials={user ? getInitials(user.name) : 'U'}
            theme={theme}
            onToggleTheme={toggleTheme}
            onHelp={() => setIsHelpOpen(true)}
            onSupport={() => setIsSupportOpen(true)}
            onContact={() => setIsContactOpen(true)}
            onSignOut={logout}
          />

          {/* Version and plan on one quiet line, indented onto the label column
              so the footer keeps the sidebar's single text grid. Folded, the line
              is a label and fades with the rest: the rail's footer is the icon
              column only, and the plan keeps its page. */}
          {license && (
            <button
              type="button"
              onClick={() => setIsSubscriptionOpen(true)}
              // Folded the line fades to nothing, and a control you can tab to but
              // cannot see is worse than no control: it stays mounted so the fade
              // is smooth, and leaves the tab order and the a11y tree with it.
              tabIndex={isCollapsed ? -1 : 0}
              aria-hidden={isCollapsed}
              className={clsx(
                META_ROW,
                'mt-0.5 transition-colors duration-[120ms]',
                RAIL_BLOCK,
                railLabelClass(isCollapsed),
                // Full --text-secondary, not /70. At 10px this is the smallest
                // text in the app, and a 70% alpha on top of the muted colour put
                // it at 3.98:1 dark / 3.45:1 light — under AA. It is also the one
                // string a support conversation depends on ("what version are you
                // on?"), so it cannot be the faintest thing on screen.
                'text-ink-muted hover:text-ink',
                focusRing,
              )}
            >
              {/* 40px icon column minus the row's 6px gap, so the stamp starts on
                  the same x (55.5) as every nav label. */}
              <span aria-hidden className="w-[34px] shrink-0" />
              <span className="font-mono text-[10px] tracking-wider whitespace-nowrap">
                v{APP_CONFIG.VERSION}
              </span>
              <span aria-hidden className="text-[10px]">
                ·
              </span>
              <span
                className={clsx(
                  'truncate font-mono text-[10px] tracking-wider whitespace-nowrap uppercase',
                  TIER_TEXT_COLOR[license.tier],
                )}
              >
                {TIER_LABELS[license.tier]}
              </span>
              {license.tier !== 'enterprise' && (
                <SparklesIcon aria-hidden className="h-2.5 w-2.5 shrink-0 text-ice" />
              )}
            </button>
          )}
        </div>
      </aside>

      <HelpModal isOpen={isHelpOpen} onClose={() => setIsHelpOpen(false)} />
      <SupportModal isOpen={isSupportOpen} onClose={() => setIsSupportOpen(false)} />
      <ContactModal isOpen={isContactOpen} onClose={() => setIsContactOpen(false)} />
      <SubscriptionModal isOpen={isSubscriptionOpen} onClose={() => setIsSubscriptionOpen(false)} />
    </>
  );
};

/**
 * The fold control: a round knob that straddles the rail's right border, at the
 * x the cursor naturally stops at when you reach for the edge.
 *
 * It used to be a full-width "Collapse" row, which cost the footer's worth of
 * vertical space for one action and only read as a control when expanded. The
 * icon now states the state it will leave you in (double chevron pointing the way
 * the edge travels), so a 26px circle is enough, and it survives folding.
 *
 * The box is a `fixed` child of the aside — see lib/sidebar.ts for why absolute
 * positioning cannot cross the rail's clip — and it slides with the frame because
 * both read `--sidebar-width` off the layout root on the same 200ms clock.
 */
const FoldKnob = ({ isCollapsed, toggle }: { isCollapsed: boolean; toggle: () => void }) => (
  <div className={FOLD_KNOB_FRAME} style={foldKnobBoxStyle}>
    <RailTip
      label={`${isCollapsed ? 'Expand' : 'Collapse'} sidebar (${isApplePlatform() ? '⌘' : 'Ctrl '}B)`}
    >
      <button
        type="button"
        onClick={toggle}
        aria-expanded={!isCollapsed}
        aria-controls="sidebar-nav"
        aria-label={isCollapsed ? 'Expand sidebar' : 'Collapse sidebar'}
        className={clsx(FOLD_KNOB_BUTTON, focusRing)}
      >
        {isCollapsed ? (
          <ChevronDoubleRightIcon aria-hidden className="h-3.5 w-3.5" />
        ) : (
          <ChevronDoubleLeftIcon aria-hidden className="h-3.5 w-3.5" />
        )}
      </button>
    </RailTip>
  </div>
);

function isApplePlatform(): boolean {
  if (typeof navigator === 'undefined') return false;
  return /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
}

/* Constant height in both modes. The hairline that groups an icon-only rail fades
   in as the label fades out; previously the whole section row collapsed to `h-0`
   and an unrelated spacer div was inserted, which is what made the list jump. */
const SectionHeader = ({ title, isCollapsed }: { title: string; isCollapsed: boolean }) => (
  <div className="relative flex h-8 items-center px-2">
    <span
      aria-hidden
      className={clsx(
        'pointer-events-none absolute inset-x-[2px] top-1/2 -translate-y-1/2 h-px bg-border',
        'transition-opacity duration-[120ms] motion-reduce:transition-none',
        isCollapsed ? 'opacity-100' : 'opacity-0',
      )}
    />
    <p
      className={clsx(
        sectionLabel,
        'pointer-events-none relative text-[10px] tracking-[0.14em] whitespace-nowrap',
        railLabelClass(isCollapsed),
      )}
    >
      {title}
    </p>
  </div>
);

const NavRow = ({
  entry,
  isCollapsed,
  locked = false,
}: {
  entry: NavEntry;
  isCollapsed: boolean;
  locked?: boolean;
}) => {
  const Icon = entry.icon;
  return (
    <li>
      <RailTip label={entry.label} enabled={isCollapsed}>
        <NavLink
          to={entry.to}
          className={({ isActive }) =>
            clsx(
              NAV_ROW,
              focusRing,
              isActive
                ? 'bg-elevated text-ink'
                : 'text-ink-muted hover:bg-elevated/70 hover:text-ink',
            )
          }
        >
          {({ isActive }): ReactNode => (
            <>
              {/* A real element rather than a `before:` pseudo-class: the guard
                  tests read class strings, and the indicator has to be inspectable.
                  `aria-current="page"` comes from NavLink itself. */}
              {isActive && <span aria-hidden className={ACTIVE_INDICATOR} />}
              <span className={ICON_SLOT}>
                <Icon className="h-5 w-5" />
              </span>
              {/* Inside the clipped label box on purpose: outside it, the lock's
                  fixed 20px wrapper is painted past the rail's right edge. */}
              <span className={clsx(railLabelClass(isCollapsed), 'flex items-center gap-2')}>
                <span className="truncate">{entry.label}</span>
                {locked && !isCollapsed && (
                  <span className="ml-auto flex h-5 w-5 shrink-0 items-center justify-center">
                    <LockClosedIcon className="h-3.5 w-3.5 text-ink-muted" />
                    <span className="sr-only">Requires Pro plan</span>
                  </span>
                )}
              </span>
              {locked && isCollapsed && (
                // A 71px rail has no trailing space, so the lock rides the
                // icon's corner, which is where a rail shows a modifier.
                <span
                  aria-hidden
                  className="pointer-events-none absolute top-[10px] left-[38px] grid h-3.5 w-3.5 place-items-center rounded-full bg-surface ring-1 ring-border"
                >
                  <LockClosedIcon className="h-2.5 w-2.5 text-ink-muted" />
                </span>
              )}
            </>
          )}
        </NavLink>
      </RailTip>
    </li>
  );
};

/**
 * Footer: one account row, everything else behind it.
 *
 * The old footer stacked five always-visible text rows at 11px under a stretched
 * avatar block. It read as a second navigation, and each row re-implemented the row
 * geometry, so the icon column drifted off the one the nav uses (measured centre
 * 27.5px vs 35.5px) and the labels inherited the button's `text-align: center`.
 * Now the account is the trigger and the rest lives in a menu that reuses the
 * shared row and panel recipes; the theme switch that used to own a row is a
 * single menu item, and keeps a duplicate at /settings.
 */
const AccountMenu = ({
  isCollapsed,
  name,
  email,
  initials,
  theme,
  onToggleTheme,
  onHelp,
  onSupport,
  onContact,
  onSignOut,
}: {
  isCollapsed: boolean;
  name: string;
  email: string;
  initials: string;
  theme: Theme;
  onToggleTheme: () => void;
  onHelp: () => void;
  onSupport: () => void;
  onContact: () => void;
  onSignOut: () => void;
}) => {
  const triggerRef = useRef<HTMLButtonElement>(null);

  return (
    <Popover className={clsx('relative', RAIL_BLOCK)}>
      {({ open }) => {
        const rect = open ? triggerRef.current?.getBoundingClientRect() : undefined;
        const place = rect
          ? flyoutPlacement(
              rect,
              {
                anchor: isCollapsed ? 'side' : 'below',
                // Bottom of the rail: the panel has to grow upward or half of it
                // lands below the viewport.
                above: !isCollapsed,
                width: isCollapsed ? 224 : Math.max(rect.right - rect.left, 208),
                height: ACCOUNT_MENU_HEIGHT_PX,
              },
              { width: window.innerWidth, height: window.innerHeight },
            )
          : null;

        return (
          <>
            <RailTip label={name} enabled={isCollapsed}>
              <PopoverButton
                ref={triggerRef}
                aria-label="Account menu"
                className={clsx(
                  NAV_ROW,
                  'text-ink-muted hover:bg-elevated/70 hover:text-ink',
                  focusRing,
                )}
              >
                <span className={ICON_SLOT}>
                  <span
                    aria-hidden
                    className="grid h-6 w-6 shrink-0 place-items-center rounded-full bg-elevated font-mono text-[10px] font-semibold tracking-wider text-ink-muted uppercase"
                  >
                    {initials}
                  </span>
                </span>
                <span className={clsx(railLabelClass(isCollapsed), 'flex min-w-0 items-center')}>
                  <span className="min-w-0 flex-1 text-left">
                    <span className="block truncate text-[13px] leading-tight font-medium text-ink">
                      {name}
                    </span>
                    {email && (
                      <span className="block truncate text-[10px] leading-tight text-ink-muted">
                        {email}
                      </span>
                    )}
                  </span>
                  <ChevronUpDownIcon aria-hidden className="h-4 w-4 shrink-0 text-ink-muted" />
                </span>
              </PopoverButton>
            </RailTip>

            <PopoverPanel
              transition
              className={clsx(
                MENU_PANEL,
                place ? 'fixed' : 'absolute bottom-full left-2',
                'transition duration-[120ms] ease-out data-closed:opacity-0 motion-reduce:transition-none',
              )}
              style={place ? { top: place.top, left: place.left, width: place.width } : undefined}
            >
              {({ close }) => (
                <div role="menu" aria-label="Account" className="py-1">
                  <MenuLink to="/settings" icon={Cog6ToothIcon} close={close}>
                    Settings
                  </MenuLink>
                  <MenuButton
                    icon={theme === 'dark' ? SunIcon : MoonIcon}
                    onClick={() => {
                      onToggleTheme();
                      close();
                    }}
                  >
                    {theme === 'dark' ? 'Light theme' : 'Dark theme'}
                  </MenuButton>
                  <MenuDivider />
                  <MenuButton
                    icon={QuestionMarkCircleIcon}
                    onClick={() => {
                      onHelp();
                      close();
                    }}
                  >
                    Help &amp; shortcuts
                  </MenuButton>
                  <MenuButton
                    icon={LifebuoyIcon}
                    onClick={() => {
                      onSupport();
                      close();
                    }}
                  >
                    Support
                  </MenuButton>
                  <MenuButton
                    icon={EnvelopeIcon}
                    onClick={() => {
                      onContact();
                      close();
                    }}
                  >
                    Contact
                  </MenuButton>
                  <MenuDivider />
                  <MenuButton icon={ArrowLeftOnRectangleIcon} danger onClick={onSignOut}>
                    Sign out
                  </MenuButton>
                </div>
              )}
            </PopoverPanel>
          </>
        );
      }}
    </Popover>
  );
};

/** Rough panel height, only used to keep the flyout inside the viewport. */
const ACCOUNT_MENU_HEIGHT_PX = 236;

const MENU_ICON = 'h-4 w-4 shrink-0 opacity-70';

const MenuButton = ({
  icon: Icon,
  children,
  onClick,
  danger = false,
}: {
  icon: IconType;
  children: ReactNode;
  onClick: () => void;
  danger?: boolean;
}) => (
  <button
    type="button"
    role="menuitem"
    onClick={onClick}
    className={clsx(
      MENU_ITEM,
      'duration-[120ms]',
      danger && 'hover:bg-critical/10 hover:text-critical',
      focusRing,
    )}
  >
    <Icon className={MENU_ICON} />
    <span className="min-w-0 flex-1 truncate">{children}</span>
  </button>
);

const MenuLink = ({
  to,
  icon: Icon,
  close,
  children,
}: {
  to: string;
  icon: IconType;
  close: () => void;
  children: ReactNode;
}) => (
  <NavLink
    to={to}
    role="menuitem"
    onClick={close}
    className={({ isActive }) =>
      clsx(MENU_ITEM, 'duration-[120ms]', isActive && 'bg-elevated text-ink', focusRing)
    }
  >
    <Icon className={MENU_ICON} />
    <span className="min-w-0 flex-1 truncate">{children}</span>
  </NavLink>
);

const MenuDivider = () => <div className="my-1 h-px bg-border" />;

/**
 * Host switcher.
 *
 * Previously a hand-rolled `absolute` panel inside the scrolling `nav`, which the
 * rail clipped, and dead when folded because its click handler was gated on
 * `!isCollapsed`. Headless UI's Popover owns outside-click, Escape and focus here,
 * and the panel just changes edge: below the trigger when expanded, out to the right
 * of the rail when folded.
 */
const HostSwitcher = ({ isCollapsed }: { isCollapsed: boolean }) => {
  const { currentHost } = useHost();
  const title = currentHost?.name || 'Select host';
  const triggerRef = useRef<HTMLButtonElement>(null);

  return (
    <Popover className={clsx('relative shrink-0 pb-1', RAIL_BLOCK, RAIL_PAD)}>
      {({ open }) => {
        // Measured while open: folded, the panel is placed `fixed` against this
        // box so the clipping rail cannot cut the host list in half.
        const rect = open ? triggerRef.current?.getBoundingClientRect() : undefined;
        const place = rect
          ? hostFlyoutPlacement(rect, isCollapsed, {
              width: window.innerWidth,
              height: window.innerHeight,
            })
          : null;

        return (
          <>
            <RailTip label="Switch host" enabled={isCollapsed}>
              <PopoverButton
                ref={triggerRef}
                className={clsx(
                  NAV_ROW,
                  'text-ink-muted hover:bg-elevated/70 hover:text-ink',
                  focusRing,
                )}
              >
                <span className={ICON_SLOT}>
                  <ServerStackIcon className="h-5 w-5 text-ice" />
                </span>
                <span className={clsx(railLabelClass(isCollapsed), 'flex items-center gap-2')}>
                  <span className="min-w-0 flex-1 truncate text-left text-[13px] font-medium">
                    {title}
                  </span>
                  <ChevronUpDownIcon aria-hidden className="h-4 w-4 shrink-0 text-ink-muted" />
                </span>
              </PopoverButton>
            </RailTip>

            <PopoverPanel
              transition
              className={clsx(
                MENU_PANEL,
                place ? 'fixed' : 'absolute top-full left-2',
                'transition duration-[120ms] ease-out data-closed:opacity-0 motion-reduce:transition-none',
              )}
              style={place ? { top: place.top, left: place.left, width: place.width } : undefined}
            >
              {({ close }) => <HostList close={close} />}
            </PopoverPanel>
          </>
        );
      }}
    </Popover>
  );
};

const HostList = ({ close }: { close: () => void }) => {
  const { hosts, currentHost, setCurrentHost, loading: hostsLoading } = useHost();
  const [query, setQuery] = useState('');
  const visible = useMemo(() => filterHosts(hosts, query), [hosts, query]);
  // The field is always available; the counted placeholder kicks in once the
  // fleet outgrows a glance (HOST_SEARCH_THRESHOLD).
  const showSearch = hosts.length > 0;
  const placeholder =
    hosts.length >= HOST_SEARCH_THRESHOLD ? `Search ${hosts.length} agents` : 'Search agents';

  return (
    // A real `listbox` would need composite keyboard management (arrows + Home/End
    // over the options) that Headless UI's Popover doesn't provide. These are plain
    // buttons, so the honest semantics are a labelled group of buttons, with the
    // selected host marked by `aria-current`.
    <div role="group" aria-label="Switch agent">
      {showSearch && (
        <div className={MENU_FIELD_STICKY}>
          <div className="relative">
            <MagnifyingGlassIcon
              aria-hidden
              className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-ink-muted"
            />
            <input
              // Autofocus would fight Headless UI, which already moves focus into
              // the panel; `autoFocus` on a sticky field inside a scroll container
              // also scrolls the list on open.
              type="search"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder={placeholder}
              aria-label="Search agents"
              className={MENU_FIELD}
            />
          </div>
        </div>
      )}

      {/* One `<ul>` for the whole list: the field above it is not a list item, and
          a `role="listbox"` parent wants its options in a single run. */}
      <ul className="space-y-px px-1 pb-1">
        {hosts.length === 0 && hostsLoading && (
          // On a cold load this list is empty for a second or two while
          // GET /agents is in flight. Claiming "No hosts registered yet" in that
          // window tells a fresh user their fleet is missing.
          <li className="px-2 py-2 space-y-1.5 animate-pulse" role="status" aria-label="Loading agents">
            {Array.from({ length: 2 }).map((_, i) => (
              <div key={i} className="h-5 rounded bg-elevated" />
            ))}
            <span className="sr-only">Loading agents…</span>
          </li>
        )}
        {hosts.length === 0 && !hostsLoading && (
          <li className="px-2 py-2 text-[12px] text-ink-muted">No hosts registered yet</li>
        )}
        {showSearch && hosts.length > 0 && visible.length === 0 && (
          <li className="px-2 py-2 text-[12px] text-ink-muted">
            No agent matches &ldquo;{query.trim()}&rdquo;
          </li>
        )}
        {visible.map((host) => (
          <li key={host.id}>
            <button
              type="button"
              aria-current={currentHost?.id === host.id ? 'true' : undefined}
              onClick={() => {
                setCurrentHost(host);
                close();
              }}
              className={clsx(
                'flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[13px] transition-colors hover:bg-elevated',
                currentHost?.id === host.id ? 'text-ink' : 'text-ink-muted',
                focusRing,
              )}
            >
              <span className="min-w-0 flex-1 truncate">{host.name}</span>
              <span
                aria-hidden
                className={clsx(
                  'h-2 w-2 shrink-0 rounded-full',
                  host.status === 'healthy' ? 'bg-healthy' : 'bg-critical',
                )}
              />
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
};
