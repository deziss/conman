import { useEffect, useId, useState } from 'react';
import type { FormEvent } from 'react';
import { useNavigate, Link } from 'react-router-dom';
import {
  EyeIcon,
  EyeSlashIcon,
  ArrowPathIcon,
  ExclamationCircleIcon,
  ArrowLeftIcon,
  MoonIcon,
  SunIcon,
} from '@heroicons/react/24/outline';
import api from '../services/api';
import { useAuth } from '../contexts/AuthContext';
import { useTheme } from '../contexts/ThemeContext';
import { ConmanLogo } from '../components/ConmanLogo';
import { formatTitle } from '../lib/usePageTitle';

/**
 * Sign-in screen. The previous version was a bare card on an empty canvas with
 * unassociated labels, autoComplete="off" (which blocks password managers), no
 * submit state, no announced errors and no hint of what system you were
 * addressing. Split into a product-context panel plus a real, labelled form.
 */
export const Login = () => {
  const navigate = useNavigate();
  const { login } = useAuth();
  const { theme, toggleTheme } = useTheme();

  // useId gives a stable id pair so each label is genuinely associated with its
  // input instead of sitting next to it as loose text for assistive tech.
  const uid = useId();
  const emailId = uid + '-email';
  const passwordId = uid + '-password';
  const formErrorId = uid + '-form-error';

  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [touched, setTouched] = useState(false);

  useEffect(() => {
    document.title = formatTitle('Sign in');
  }, []);

  // Client-side checks only gate the request; the server stays authoritative.
  const emailInvalid = touched && email.trim().length === 0;
  const passwordInvalid = touched && password.length === 0;
  const passwordDescribedBy =
    [passwordInvalid ? passwordId + '-error' : null, error ? formErrorId : null]
      .filter(Boolean)
      .join(' ') || undefined;

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submitting) return;
    setTouched(true);
    setError(null);

    if (email.trim().length === 0 || password.length === 0) {
      setError('Enter both your email and password to sign in.');
      return;
    }

    setSubmitting(true);
    try {
      const { data } = await api.post('/auth/login', { username: email, password });
      if (!data?.access_token) throw new Error('missing access token');
      login(data.access_token, { email });
      navigate('/', { replace: true });
    } catch {
      // Deliberately generic. The response must not reveal whether the account
      // exists, and a raw axios message would dump internals on screen.
      setError('Those credentials were not accepted. Check your email and password.');
      setSubmitting(false);
    }
  };

  const fieldClass = (invalid: boolean) =>
    'mt-1.5 w-full rounded-ui border bg-elevated px-3 py-2 text-[13px] text-ink placeholder:text-ink-muted transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ice disabled:opacity-60 ' +
    (invalid ? 'border-critical' : 'border-border-strong');

  return (
    <div className="min-h-screen bg-canvas lg:grid lg:grid-cols-[1.05fr_1fr]">
      <a
        href="#login-form"
        className="sr-only focus:not-sr-only focus:absolute focus:left-4 focus:top-4 focus:z-50 focus:rounded-ui focus:bg-elevated focus:px-3 focus:py-2 focus:text-ink"
      >
        Skip to sign in
      </a>

      {/* Product context. A signed-out visitor previously saw a bare box on an
          empty canvas with no indication of what system they were addressing. */}
      <aside className="hidden border-r border-border lg:flex lg:flex-col lg:justify-between lg:p-12">
        <ConmanLogo size="md" showText />
        <div className="max-w-md">
          <h1 className="text-3xl font-semibold leading-[1.15] tracking-tight text-ink">
            One console for every containerd host you run.
          </h1>
          <p className="mt-4 text-[13px] leading-relaxed text-ink">
            Live inventory, resource pressure, namespaces, images, networks, volumes,
            stacks, logs and exec across the whole fleet. No Docker daemon in the path.
          </p>
          <dl className="num mt-8 grid grid-cols-2 gap-x-8 gap-y-4 border-t border-border pt-6 text-[11px] uppercase tracking-[0.12em]">
            {[
              ['Inventory', 'containers, images, volumes'],
              ['Namespaces', 'CRI-aware, per host'],
              ['Operations', 'logs, exec, stacks'],
              ['Audit', 'who changed what'],
            ].map(([term, detail]) => (
              <div key={term}>
                <dt className="text-copper">{term}</dt>
                <dd className="mt-1 normal-case tracking-normal text-ink-muted">{detail}</dd>
              </div>
            ))}
          </dl>
        </div>
        <Link
          to="/"
          className="inline-flex w-fit items-center gap-1.5 text-[12px] text-ink-muted transition-colors hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
        >
          <ArrowLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
          Back to overview
        </Link>
      </aside>

      <main className="flex min-h-screen flex-col px-4 py-6 sm:px-8">
        <div className="flex items-center justify-between lg:justify-end">
          <div className="lg:hidden">
            <ConmanLogo size="sm" showText />
          </div>
          <button
            type="button"
            onClick={toggleTheme}
            className="rounded-ui border border-border p-1.5 text-ink-muted transition-colors hover:bg-elevated hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
          >
            {theme === 'dark' ? (
              <SunIcon className="h-4 w-4" aria-hidden="true" />
            ) : (
              <MoonIcon className="h-4 w-4" aria-hidden="true" />
            )}
            <span className="sr-only">
              Switch to {theme === 'dark' ? 'light' : 'dark'} theme
            </span>
          </button>
        </div>

        <div className="flex flex-1 items-center justify-center py-10">
          <div className="w-full max-w-sm">
            <h2 className="page-title">Sign in</h2>
            <p className="mt-1.5 text-[13px] text-ink">
              Use your operator account to reach the console.
            </p>

            {/* autoComplete="on" lets a password manager fill and persist the
                account; the previous "off" blocked that for every operator. */}
            <form
              id="login-form"
              onSubmit={handleSubmit}
              className="mt-7 space-y-4"
              autoComplete="on"
              noValidate
            >
              <div>
                <label htmlFor={emailId} className="block text-[12px] font-medium text-ink">
                  Email
                </label>
                <input
                  id={emailId}
                  name="email"
                  type="email"
                  autoComplete="username"
                  autoFocus
                  spellCheck={false}
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  onBlur={() => setTouched(true)}
                  disabled={submitting}
                  aria-invalid={emailInvalid || undefined}
                  aria-describedby={emailInvalid ? emailId + '-error' : undefined}
                  className={fieldClass(emailInvalid)}
                />
                {emailInvalid && (
                  <p id={emailId + '-error'} className="mt-1.5 text-[11.5px] text-critical">
                    Email is required.
                  </p>
                )}
              </div>

              <div>
                <div className="flex items-baseline justify-between">
                  <label htmlFor={passwordId} className="block text-[12px] font-medium text-ink">
                    Password
                  </label>
                  <button
                    type="button"
                    onClick={() => setShowPassword((v) => !v)}
                    className="inline-flex items-center gap-1 text-[11.5px] text-ink-muted transition-colors hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice"
                  >
                    {showPassword ? (
                      <EyeSlashIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    ) : (
                      <EyeIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                    {showPassword ? 'Hide' : 'Show'}
                  </button>
                </div>
                <input
                  id={passwordId}
                  name="password"
                  type={showPassword ? 'text' : 'password'}
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  onBlur={() => setTouched(true)}
                  disabled={submitting}
                  aria-invalid={passwordInvalid || undefined}
                  aria-describedby={passwordDescribedBy}
                  className={fieldClass(passwordInvalid)}
                />
                {passwordInvalid && (
                  <p id={passwordId + '-error'} className="mt-1.5 text-[11.5px] text-critical">
                    Password is required.
                  </p>
                )}
              </div>

              {/* Announced when it appears, and referenced by the password field
                  so the reason is attached to the form, not only painted on it. */}
              <div aria-live="polite" role="status">
                {error && (
                  <div
                    id={formErrorId}
                    className="flex items-start gap-2 rounded-ui border border-critical/50 bg-elevated px-3 py-2 text-[12px] text-critical"
                  >
                    <ExclamationCircleIcon
                      className="mt-0.5 h-3.5 w-3.5 shrink-0"
                      aria-hidden="true"
                    />
                    <span>{error}</span>
                  </div>
                )}
              </div>

              <button
                type="submit"
                disabled={submitting}
                className="flex w-full items-center justify-center gap-2 rounded-ui bg-copper px-4 py-2 text-[13px] font-medium text-on-accent transition-[filter] hover:brightness-110 focus:outline-none focus-visible:ring-2 focus-visible:ring-ice disabled:cursor-not-allowed disabled:opacity-70"
              >
                {submitting && (
                  <ArrowPathIcon
                    className="h-3.5 w-3.5 animate-spin"
                    aria-hidden="true"
                  />
                )}
                {submitting ? 'Signing in' : 'Sign in'}
              </button>
            </form>

            <Link
              to="/"
              className="mt-6 inline-flex items-center gap-1.5 text-[12px] text-ink-muted transition-colors hover:text-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ice lg:hidden"
            >
              <ArrowLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
              Back to overview
            </Link>
          </div>
        </div>
      </main>
    </div>
  );
};

export default Login;