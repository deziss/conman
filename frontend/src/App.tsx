import { BrowserRouter, Routes, Route, Navigate, useLocation } from 'react-router-dom';
import { Suspense } from 'react';
import { lazyRetry } from './utils/lazyRetry';
import { DashboardLayout } from './layouts/DashboardLayout';
import { AuthProvider, useAuth } from './contexts/AuthContext';
import { HostProvider } from './contexts/HostContext';
import { LicenseProvider } from './contexts/LicenseContext';
import { MotionConfig } from 'framer-motion';
import { SettingsProvider, useSettings } from './contexts/SettingsContext';
import { ThemeProvider } from './contexts/ThemeContext';
import { CacheProvider } from './contexts/CacheContext';
import { TaskProvider } from './contexts/TaskContext';
import { TaskToastDrawer } from './components/ui/TaskToastDrawer';
import { Loading } from './components/ui/Loading';
import { Toaster } from 'react-hot-toast';
import type { ReactNode } from 'react';

// Lazy Page Imports
const Login = lazyRetry(() => import('./pages/Login').then(m => ({ default: m.Login })));
const Dashboard = lazyRetry(() => import('./pages/Dashboard').then(m => ({ default: m.Dashboard })));
const Containers = lazyRetry(() => import('./pages/Containers').then(m => ({ default: m.Containers })));
const ContainerDetails = lazyRetry(() => import('./pages/ContainerDetails').then(m => ({ default: m.ContainerDetails })));
const ContainerLogsPage = lazyRetry(() => import('./pages/ContainerLogsPage').then(m => ({ default: m.ContainerLogsPage })));
const Images = lazyRetry(() => import('./pages/Images').then(m => ({ default: m.Images })));
const ImageDetailsPage = lazyRetry(() => import('./pages/ImageDetailsPage').then(m => ({ default: m.ImageDetailsPage })));
const Networks = lazyRetry(() => import('./pages/Networks').then(m => ({ default: m.Networks })));
const NetworkDetailsPage = lazyRetry(() => import('./pages/NetworkDetailsPage').then(m => ({ default: m.NetworkDetailsPage })));
const Volumes = lazyRetry(() => import('./pages/Volumes').then(m => ({ default: m.Volumes })));
const Hosts = lazyRetry(() => import('./pages/Hosts').then(m => ({ default: m.Hosts })));
const HostDetails = lazyRetry(() => import('./pages/HostDetails').then(m => ({ default: m.HostDetails })));
const Users = lazyRetry(() => import('./pages/Users').then(m => ({ default: m.Users })));
const Profile = lazyRetry(() => import('./pages/Profile').then(m => ({ default: m.Profile })));
const Settings = lazyRetry(() => import('./pages/Settings').then(m => ({ default: m.Settings })));
const Stacks = lazyRetry(() => import('./pages/Stacks').then(m => ({ default: m.Stacks })));
const Activities = lazyRetry(() => import('./pages/Activities').then(m => ({ default: m.Activities })));
const Namespaces = lazyRetry(() => import('./pages/Namespaces').then(m => ({ default: m.Namespaces })));
const NamespaceDetails = lazyRetry(() => import('./pages/NamespaceDetails').then(m => ({ default: m.NamespaceDetails })));
const Reports = lazyRetry(() => import('./pages/Reports').then(m => ({ default: m.Reports })));
const Analytics = lazyRetry(() => import('./pages/Analytics').then(m => ({ default: m.Analytics })));
const NotFound = lazyRetry(() => import('./pages/NotFound').then(m => ({ default: m.NotFound })));
const Landing = lazyRetry(() => import('./pages/Landing').then(m => ({ default: m.Landing })));
// Design comparison lab. The `import.meta.env.DEV` guard is static at build
// time, so in a production bundle the branch — and with it the dynamic import —
// is eliminated and the lab never reaches a customer's host. It is also never
// linked from the sidebar, so it cannot be mistaken for a product page.
const DesignLab = import.meta.env.DEV ? lazyRetry(() => import('./design/DesignLab')) : null;

const ProtectedRoute = ({ children }: { children: ReactNode }) => {
  const { isAuthenticated, loading } = useAuth();
  // Returning null here gave a blank white document on every hard refresh until
  // the stored JWT was parsed. Same <Loading /> the lazy routes already use, so
  // the app has one loading look instead of two.
  if (loading) return <Loading />;
  return isAuthenticated ? <>{children}</> : <Navigate to="/login" />;
};

/**
 * The root path serves two audiences, so it cannot sit inside <ProtectedRoute>
 * wholesale: a signed-out visitor needs somewhere to land that explains the
 * product (there was nothing - `/` bounced straight to a bare login form),
 * while a signed-in operator wants the dashboard with no extra click. Auth
 * state must settle first, otherwise the visitor is briefly redirected.
 */
/**
 * The signed-in application shell: guard, then providers, then the chrome, then
 * the inner routes. Extracted so the root path can render it for an operator
 * who arrives at `/` directly; a bare <Dashboard/> there would render without
 * the sidebar, host provider or license context.
 */
const ProtectedShell = () => (
  <ProtectedRoute>
    <LicenseProvider>
      <HostProvider>
        <DashboardLayout>
          <Suspense fallback={<Loading />}>
            <Routes>
              <Route path="/" element={<Dashboard />} />
              {/* Operators type /dashboard out of habit; send them home rather
                  than to a 404 for the page they meant. */}
              <Route path="/dashboard" element={<Navigate to="/" replace />} />
              <Route path="/containers" element={<Containers />} />
              <Route path="/containers/:id" element={<ContainerDetails />} />
              <Route path="/containers/:id/logs" element={<ContainerLogsPage />} />
              <Route path="/hosts/:agentId/containers/:id" element={<ContainerDetails />} />
              <Route path="/images" element={<Images />} />
              <Route path="/images/:id" element={<ImageDetailsPage />} />
              <Route path="/networks" element={<Networks />} />
              <Route path="/networks/:id" element={<NetworkDetailsPage />} />
              <Route path="/volumes" element={<Volumes />} />
              <Route path="/namespaces" element={<Namespaces />} />
              <Route path="/namespaces/view" element={<NamespaceDetails />} />
              <Route path="/stacks" element={<Stacks />} />
              <Route path="/activities" element={<Activities />} />
              <Route path="/reports" element={<Reports />} />
              <Route path="/analytics" element={<Analytics />} />
              <Route path="/hosts" element={<Hosts />} />
              <Route path="/hosts/:id" element={<HostDetails />} />
              <Route path="/users" element={<Users />} />
              <Route path="/profile" element={<Profile />} />
              <Route path="/settings" element={<Settings />} />
              <Route path="*" element={<NotFound />} />
            </Routes>
          </Suspense>
        </DashboardLayout>
      </HostProvider>
    </LicenseProvider>
  </ProtectedRoute>
);

const RootRoute = () => {
  const { isAuthenticated, loading } = useAuth();
  const { pathname } = useLocation();
  // Auth state must settle before deciding, or a signed-in operator would be
  // shown the public page for a moment and a visitor would be bounced.
  if (loading) return <Loading />;
  // Only `/` is public. Every other path renders the shell, whose own guard
  // redirects an anonymous visitor to /login exactly as before.
  if (!isAuthenticated && pathname === '/') return <Landing />;
  return <ProtectedShell />;
};

const GlobalSettingsMotionWrapper = ({ children }: { children: ReactNode }) => {
  const { animationEnabled } = useSettings();
  return (
    <MotionConfig reducedMotion={animationEnabled ? "never" : "always"}>
      {children}
    </MotionConfig>
  );
};

function App() {
  return (
    <ThemeProvider>
      <SettingsProvider>
        <GlobalSettingsMotionWrapper>
          <CacheProvider>
            <AuthProvider>
              <BrowserRouter>
                <TaskProvider>
                <Toaster 
                  position="top-right" 
                  toastOptions={{
                    duration: 4000,
                    style: {
                      borderRadius: '12px',
                      fontSize: '13px',
                    },
                    className: '!bg-canvas !text-ink dark:!border !border-border shadow-xl'
                  }}
                />
                <TaskToastDrawer />
                <Suspense fallback={<Loading />}>
                  <Routes>
                    <Route path="/login" element={<Login />} />
                    {DesignLab && <Route path="/design-lab" element={<DesignLab />} />}
                    <Route path="/*" element={<RootRoute />} />
                  </Routes>
                </Suspense>
              </TaskProvider>
            </BrowserRouter>
          </AuthProvider>
        </CacheProvider>
      </GlobalSettingsMotionWrapper>
    </SettingsProvider>
  </ThemeProvider>
);
}

export default App;
