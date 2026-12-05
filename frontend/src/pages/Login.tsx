import { useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useAuth } from '../contexts/AuthContext';
import api from '../services/api';
import { GlassCard } from '../components/ui/GlassCard';

export const Login = () => {
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const { login } = useAuth();
  const navigate = useNavigate();

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (submitting) return;
    setError('');
    setSubmitting(true);
    try {
      const { data } = await api.post('/auth/login', { username: email, password });
      login(data.access_token, { email });
      navigate('/');
    } catch (err: any) {
      // Use specific error if available (e.g. "Invalid credentials"), otherwise generic
      setError(err.response?.data?.error || err.message || 'Login failed');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="min-h-screen flex items-center justify-center bg-elevated bg-[radial-gradient(ellipse_at_top,_var(--tw-gradient-stops))] from-border via-border to-border dark:to-black transition-colors duration-300">
      <GlassCard className="w-full max-w-md p-8 bg-surface/80 border border-border shadow-2xl">
        {/* Same wordmark recipe as the sidebar: copper is the token the sheet
            assigns to the brand, and a gradient headline is not the brand. */}
        <h2 className="font-mono text-3xl font-bold text-center mb-6 tracking-tighter text-copper">
          CONMAN
        </h2>
        
        {error && (
          <div className="bg-critical/10 text-critical p-3 rounded-lg mb-4 text-sm text-center border border-critical/20">
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4" autoComplete="off">
          <div>
            <label className="block text-sm font-medium text-ink mb-1">Email</label>
            <input
              type="email"
              value={email}
              autoComplete="off"
              onChange={(e) => setEmail(e.target.value)}
              className="w-full bg-surface/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice/50 transition-all"
            />
          </div>
          <div>
            <label className="block text-sm font-medium text-ink mb-1">Password</label>
            <input
              type="password"
              value={password}
              autoComplete="new-password"
              onChange={(e) => setPassword(e.target.value)}
              className="w-full bg-surface/50 border border-border dark:border-white/10 rounded-lg px-4 py-2 text-ink placeholder:text-ink-muted focus:outline-none focus:ring-2 focus:ring-ice/50 transition-all"
            />
          </div>
          <button
            type="submit"
            disabled={submitting}
            className="w-full bg-copper hover:bg-copper-strong text-on-accent font-semibold py-2.5 rounded-lg hover:shadow-lg hover:shadow-copper/25 transition-all duration-300 disabled:opacity-60 disabled:cursor-not-allowed"
          >
            {submitting ? 'Signing In...' : 'Sign In'}
          </button>
        </form>
      </GlassCard>
    </div>
  );
};
