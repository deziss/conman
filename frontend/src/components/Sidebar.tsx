import { ChevronUpDownIcon, ServerStackIcon } from '@heroicons/react/24/outline';
import { clsx } from 'clsx';
import { NavLink } from 'react-router-dom';
import { navItem, sectionLabel, controlBase, focusRing, quietAction } from '../lib/ui';
import { HomeIcon,
  BoltIcon, Square3Stack3DIcon, PhotoIcon, SignalIcon, ArchiveBoxIcon, Cog6ToothIcon, SunIcon, MoonIcon, ChevronLeftIcon, ChevronRightIcon, UserIcon, KeyIcon, QuestionMarkCircleIcon, LifebuoyIcon, LockClosedIcon } from '@heroicons/react/24/solid';
import { EnvelopeIcon } from '@heroicons/react/24/outline';
import { useLicense } from '../contexts/LicenseContext';
import { TIER_LABELS, TIER_COLORS } from '../types/license';
import { useTheme } from '../contexts/ThemeContext';
import { useAuth, getInitials } from '../contexts/AuthContext';
import { useHost } from '../contexts/HostContext';
import { ArrowLeftOnRectangleIcon } from '@heroicons/react/24/outline';
import { APP_CONFIG } from '../constants/app';
import { HelpModal } from './modals/HelpModal';
import { SupportModal } from './modals/SupportModal';
import { ContactModal } from './modals/ContactModal';
import { SubscriptionModal } from './modals/SubscriptionModal';
import { SparklesIcon } from '@heroicons/react/24/outline';
import { ConmanLogo } from './ConmanLogo';
import { useState, useRef, useEffect } from 'react';

interface SidebarProps {
  isCollapsed: boolean;
  toggle: () => void;
}

export const Sidebar = ({ isCollapsed, toggle }: SidebarProps) => {
  const { theme, toggleTheme } = useTheme();
  const [isHelpOpen, setIsHelpOpen] = useState(false);
  const [isSupportOpen, setIsSupportOpen] = useState(false);
  const [isContactOpen, setIsContactOpen] = useState(false);
  const [isSubscriptionOpen, setIsSubscriptionOpen] = useState(false);
  const { logout, user } = useAuth();
  const { hosts, currentHost, setCurrentHost } = useHost();
  const { license, hasFeature } = useLicense();
  const [hostDropdownOpen, setHostDropdownOpen] = useState(false);
  const dropdownRef = useRef<HTMLDivElement>(null);

  // Close dropdown when clicking outside
  useEffect(() => {
    const handleClickOutside = (e: MouseEvent) => {
      if (dropdownRef.current && !dropdownRef.current.contains(e.target as Node)) {
        setHostDropdownOpen(false);
      }
    };
    document.addEventListener('mousedown', handleClickOutside);
    return () => document.removeEventListener('mousedown', handleClickOutside);
  }, []);

  return (
    <>
    <div 
      className={`${
        isCollapsed ? 'w-20' : 'w-64'
      } flex-shrink-0 flex flex-col h-screen glass border-r border-r-border ml-0 rounded-r-none fixed left-0 top-0 z-50 transition-[width] duration-300 ease-in-out`}
    >
      <div className={`p-6 flex items-center ${isCollapsed ? 'justify-center flex-col gap-4' : 'justify-between'}`}>
         {/* Logo Section */}
         <div className={`flex items-center gap-2.5 transition-all duration-300 ${isCollapsed ? 'justify-center' : ''}`}>
            <ConmanLogo size={32} />
            {!isCollapsed && (
              <h1 className="font-bold font-mono tracking-tighter whitespace-nowrap flex items-center">
                <span className="text-ink text-2xl">CON</span>
                <span className="text-copper text-2xl">MAN</span>
              </h1>
            )}
         </div>
         


        <button
          onClick={toggle}
          className={`p-1.5 rounded-lg bg-black/5 dark:bg-surface/5 hover:bg-black/10 dark:hover:bg-surface/10 text-ink-muted transition-colors ${isCollapsed ? '' : ''}`}
        >
          {isCollapsed ? <ChevronRightIcon className="w-5 h-5" /> : <ChevronLeftIcon className="w-5 h-5" />}
        </button>
      </div>

      {/* Host Selector */}
      <div className="px-4 mb-2" ref={dropdownRef}>
        <div 
          onClick={() => !isCollapsed && setHostDropdownOpen(!hostDropdownOpen)}
          className={`relative flex items-center ${isCollapsed ? 'justify-center' : 'justify-between'} p-2 rounded-ui bg-ice-muted/60 border border-ice/25 cursor-pointer hover:bg-ice-muted transition-colors ${focusRing}`}
        >
          <div className="flex items-center space-x-2 min-w-0">
            <ServerStackIcon className="w-4 h-4 text-ice flex-shrink-0" />
            {!isCollapsed && (
              <span className="text-sm font-medium text-ink truncate">
                {currentHost?.name || 'Select Host'}
              </span>
            )}
          </div>
          {!isCollapsed && <ChevronUpDownIcon className="w-4 h-4 text-ink-muted flex-shrink-0" />}
        </div>

        {/* Dropdown */}
        {hostDropdownOpen && !isCollapsed && (
          <div className="absolute left-4 right-4 mt-1 bg-surface border border-border rounded-ui shadow-xl z-50 max-h-64 overflow-y-auto">
            {hosts.map(host => (
              <button
                key={host.id}
                onClick={() => { setCurrentHost(host); setHostDropdownOpen(false); }}
                className={clsx(
                  'w-full flex items-center justify-between px-3 py-2 text-sm rounded-md hover:bg-ice-muted transition-colors',
                  currentHost?.id === host.id ? 'bg-ice-muted text-ice' : 'text-ink',
                  focusRing,
                )}
              >
                <div className="flex items-center space-x-2">
                  <ServerStackIcon className="w-4 h-4" />
                  <span className="truncate">{host.name}</span>
                </div>
                <span className={`w-2 h-2 rounded-full ${host.status === 'healthy' ? 'bg-healthy' : 'bg-critical'}`} />
              </button>
            ))}
          </div>
        )}
      </div>

      <nav className="flex-1 px-4 space-y-2 mt-2 overflow-y-auto overflow-x-hidden">
              <NavLink
                to="/"
                title={isCollapsed ? "Dashboard" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <HomeIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Dashboard
                </span>
              </NavLink>

              <div className={`overflow-hidden transition-all duration-300 ${isCollapsed ? 'h-0 opacity-0' : 'h-8 opacity-100 pt-4 pb-2'}`}>
                 <p className={clsx(sectionLabel, "px-4 whitespace-nowrap")}>Manage</p>
              </div>
              {isCollapsed && <div className="h-4" />}

               <NavLink
                to="/stacks"
                title={isCollapsed ? "Stacks" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <Square3Stack3DIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Stacks
                </span>
                {!hasFeature('stacks') && !isCollapsed && (
                  <LockClosedIcon className="w-3.5 h-3.5 text-ink-muted ml-auto flex-shrink-0" title="Requires Pro plan" />
                )}
              </NavLink>

              <NavLink
                to="/containers"
                title={isCollapsed ? "Containers" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <Square3Stack3DIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Containers
                </span>
              </NavLink>

              <NavLink
                to="/images"
                title={isCollapsed ? "Images" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <PhotoIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Images
                </span>
              </NavLink>

              <NavLink
                to="/activities"
                title={isCollapsed ? "Activity Log" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <BoltIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Activity Log
                </span>
              </NavLink>

              <div className={`overflow-hidden transition-all duration-300 ${isCollapsed ? 'h-0 opacity-0' : 'h-8 opacity-100 pt-4 pb-2'}`}>
                 <p className={clsx(sectionLabel, "px-4 whitespace-nowrap")}>Parameters</p>
              </div>
              {isCollapsed && <div className="h-4" />}

              <NavLink
                to="/networks"
                title={isCollapsed ? "Networks" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <SignalIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Networks
                </span>
              </NavLink>

              <NavLink
                to="/volumes"
                title={isCollapsed ? "Volumes" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <ArchiveBoxIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Volumes
                </span>
              </NavLink>

               <div className={`overflow-hidden transition-all duration-300 ${isCollapsed ? 'h-0 opacity-0' : 'h-8 opacity-100 pt-4 pb-2'}`}>
                 <p className={clsx(sectionLabel, "px-4 whitespace-nowrap")}>System</p>
              </div>
              {isCollapsed && <div className="h-4" />}
              
              <NavLink
                to="/hosts"
                title={isCollapsed ? "Hosts" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <ServerStackIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Hosts
                </span>
              </NavLink>

              <NavLink
                to="/users"
                title={isCollapsed ? "Users" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <UserIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Users
                </span>
              </NavLink>
              
              <NavLink
                to="/profile"
                title={isCollapsed ? "Profile" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <KeyIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Profile
                </span>
              </NavLink>

               <NavLink
                to="/settings"
                title={isCollapsed ? "Settings" : ""}
                className={({ isActive }) =>
                  clsx(navItem(isActive), 'items-center', isCollapsed ? 'justify-center px-2' : 'px-4')
                }
              >
                <div className={`p-1 rounded-md bg-black/5 dark:bg-surface/5 group-hover:bg-black/10 dark:group-hover:bg-surface/10 transition-all duration-300 ${isCollapsed ? 'mr-0' : 'mr-3'}`}>
                    <Cog6ToothIcon className="w-5 h-5" />
                </div>
                <span className={`whitespace-nowrap overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0' : 'w-auto opacity-100'}`}>
                  Settings
                </span>
              </NavLink>
      </nav>

      <div className="p-4 border-t border-border dark:border-white/5 space-y-4 bg-elevated/50 dark:bg-black/20">
        
        {/* User Profile */}
        <div className={`flex items-center ${isCollapsed ? 'justify-center' : 'gap-3'} transition-all duration-300`}>
          <div className="relative group cursor-pointer">
            <div className="h-9 w-9 rounded-full bg-gradient-to-tr from-ice to-copper flex items-center justify-center text-sm font-bold text-on-accent shadow-lg shadow-copper/20 ring-2 ring-white ring-border">
              {user ? getInitials(user.name) : 'U'}
            </div>
            <div className="absolute inset-0 rounded-full bg-black/10 opacity-0 group-hover:opacity-100 transition-opacity" />
          </div>
          
          <div className={`overflow-hidden transition-all duration-300 ${isCollapsed ? 'w-0 opacity-0 hidden' : 'w-auto opacity-100 flex-1'}`}>
            <p className="text-sm font-semibold text-ink truncate leading-tight" title={user?.name || 'User'}>
              {user?.name || 'Data Admin'}
            </p>
            <p className="text-[11px] text-ink-muted font-medium truncate leading-tight mt-0.5" title={user?.email}>
              {user?.email || 'admin@example.com'}
            </p>
          </div>
        </div>

        {/* Actions (Theme & Logout) */}
        <div className={`grid ${isCollapsed ? 'grid-cols-1 gap-3' : 'grid-cols-2 gap-2'}`}>
          <button 
            onClick={toggleTheme}
            className={clsx(controlBase, 'justify-center gap-2 p-2 text-xs font-medium text-ink-muted hover:bg-ice-strong hover:border-ice/50')}
            title={theme === 'dark' ? 'Switch to Light Mode' : 'Switch to Dark Mode'}
          >
            {theme === 'dark' ? <SunIcon className="w-4 h-4" /> : <MoonIcon className="w-4 h-4" />}
            {!isCollapsed && <span>Theme</span>}
          </button>
          
          <button 
            onClick={logout}
            className={clsx(controlBase, 'justify-center gap-2 p-2 text-xs font-medium text-ink-muted hover:text-critical/85 hover:border-critical/50')}
            title="Logout"
          >
            <ArrowLeftOnRectangleIcon className="w-4 h-4" />
            {!isCollapsed && <span>Logout</span>}
          </button>
        </div>

        {/* Support Links & Version */}
        {!isCollapsed && (
          <div className="space-y-3 pt-2">
            <div className="flex items-center justify-between px-1">
               <button 
                 type="button" 
                 onClick={() => setIsHelpOpen(true)} 
                 className={quietAction} 
                 title="Help & Shortcuts"
               >
                 <QuestionMarkCircleIcon className="w-3 h-3" /> Help
               </button>
               <button 
                 type="button" 
                 onClick={() => setIsSupportOpen(true)} 
                 className={quietAction} 
                 title="Support & Diagnostics"
               >
                 <LifebuoyIcon className="w-3 h-3" /> Support
               </button>
               <button 
                 type="button" 
                 onClick={() => setIsContactOpen(true)} 
                 className={quietAction} 
                 title="Contact & Feedback"
               >
                 <EnvelopeIcon className="w-3 h-3" /> Contact
               </button>
            </div>
            
            <div className="flex items-center justify-center gap-2">
              <span className="text-[10px] uppercase font-bold text-ink-muted tracking-wider">
                {APP_CONFIG.FULL_VERSION}
              </span>
              {license && (
                <button
                  onClick={() => setIsSubscriptionOpen(true)}
                  className={`text-[10px] uppercase font-bold px-2 py-0.5 rounded-full border ${TIER_COLORS[license.tier]} hover:brightness-110 hover:scale-105 transition-all cursor-pointer flex items-center gap-1`}
                  title="Click to view subscription plans & benefits"
                >
                  <span>{TIER_LABELS[license.tier]}</span>
                  {license.tier !== 'enterprise' && <SparklesIcon className="w-2.5 h-2.5 text-ice" />}
                </button>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
      <HelpModal isOpen={isHelpOpen} onClose={() => setIsHelpOpen(false)} />
      <SupportModal isOpen={isSupportOpen} onClose={() => setIsSupportOpen(false)} />
      <ContactModal isOpen={isContactOpen} onClose={() => setIsContactOpen(false)} />
      <SubscriptionModal isOpen={isSubscriptionOpen} onClose={() => setIsSubscriptionOpen(false)} />
    </>
  );
};
