import {
  type ReactNode,
  useCallback,
  useContext,
  createContext,
  useEffect,
  useState,
} from 'react';
import { clsx } from 'clsx';
import { useLocation } from 'react-router-dom';
import { Sidebar } from '../components/Sidebar';
import { useLicense } from '../contexts/LicenseContext';
import { useRouteTitle } from '../lib/usePageTitle';
import { ExclamationTriangleIcon } from '@heroicons/react/24/solid';
import {
  COLLAPSED_STORAGE_KEY,
  COLLAPSE_BREAKPOINT_PX,
  mainInsetClass,
  sidebarWidthVars,
} from '../lib/sidebar';

interface SidebarContextType {
  isCollapsed: boolean;
  toggle: () => void;
  setIsCollapsed: (collapsed: boolean) => void;
}

const SidebarContext = createContext<SidebarContextType | undefined>(undefined);

export const useSidebar = () => {
  const context = useContext(SidebarContext);
  if (context === undefined) {
    throw new Error('useSidebar must be used within a SidebarProvider');
  }
  return context;
};

function persistCollapse(collapsed: boolean) {
  try {
    window.localStorage.setItem(COLLAPSED_STORAGE_KEY, String(collapsed));
  } catch {
    /* private mode / storage disabled: in-memory value still applies */
  }
}

/**
 * A stored choice beats the viewport: someone who folds the rail on a wide
 * screen has said what they want, and the old resize handler overwrote that on
 * every window change, which is why the rail re-opened by itself.
 */
function readInitialCollapse(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    const stored = window.localStorage.getItem(COLLAPSED_STORAGE_KEY);
    if (stored === 'true') return true;
    if (stored === 'false') return false;
  } catch {
    /* unreadable storage: fall through to the viewport */
  }
  return window.innerWidth < COLLAPSE_BREAKPOINT_PX;
}

export const DashboardLayout = ({ children }: { children: ReactNode }) => {
  const [isCollapsed, setCollapsedState] = useState<boolean>(readInitialCollapse);
  const { license } = useLicense();
  // One place keeps the tab label in step with the route for every page.
  useRouteTitle(useLocation().pathname);

  const setIsCollapsed = useCallback((collapsed: boolean) => {
    persistCollapse(collapsed);
    setCollapsedState(collapsed);
  }, []);

  const toggle = useCallback(() => {
    setCollapsedState((prev) => {
      persistCollapse(!prev);
      return !prev;
    });
  }, []);

  // ⌘/Ctrl+B folds and unfolds the rail, the chord people already know from
  // IDEs. Ignored while typing so it can't hijack a text field.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key.toLowerCase() !== 'b' || !(event.metaKey || event.ctrlKey)) return;
      const target = event.target as HTMLElement | null;
      if (target?.isContentEditable) return;
      const tag = target?.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
      event.preventDefault();
      toggle();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [toggle]);

  return (
    <SidebarContext.Provider value={{ isCollapsed, toggle, setIsCollapsed }}>
      <div className="flex h-screen overflow-hidden" style={sidebarWidthVars(isCollapsed)}>
        {/* Keyboard users land here first. Without it, reaching page content
            means tabbing through the whole rail on every navigation. */}
        <a
          href="#main-content"
          className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-50 focus:rounded-ui focus:bg-elevated focus:px-3 focus:py-2 focus:text-sm focus:text-ink focus:border focus:border-ice"
        >
          Skip to content
        </a>
        <Sidebar isCollapsed={isCollapsed} toggle={toggle} />
        <main
          id="main-content"
          tabIndex={-1}
          className={clsx(
            'thin-scroll relative h-full flex-1 overflow-y-auto p-4 sm:p-6 lg:p-8',
            mainInsetClass,
          )}
        >
          {/* Glow effect at top right */}
          <div className="pointer-events-none absolute top-0 right-0 -z-10 h-[500px] w-[500px] rounded-full bg-copper/10 blur-[100px]" />
          {license?.grace_period && (
            <div className="mb-6 flex items-center gap-3 rounded-ui border border-warning/30 bg-warning/10 p-3 text-sm text-warning">
              <ExclamationTriangleIcon className="h-5 w-5 shrink-0" />
              <span>
                License validation offline. Grace period active until{' '}
                {license.grace_period_end
                  ? new Date(license.grace_period_end).toLocaleString()
                  : 'unknown'}
                .
              </span>
            </div>
          )}
          {children}
        </main>
      </div>
    </SidebarContext.Provider>
  );
};
