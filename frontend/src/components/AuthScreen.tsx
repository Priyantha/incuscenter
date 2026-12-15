import React, { useState } from 'react';
import { Shield, Server, Lock, AlertCircle } from 'lucide-react';
import { api } from '../api';
import type { User } from '../types';

interface AuthScreenProps {
  setupRequired: boolean;
  oidcEnabled?: boolean;
  oidcProviderName?: string;
  onAuthenticated: (user: User) => void;
}

export const AuthScreen: React.FC<AuthScreenProps> = ({
  setupRequired,
  oidcEnabled,
  oidcProviderName,
  onAuthenticated,
}) => {
  const [username, setUsername] = useState(setupRequired ? 'admin' : '');
  const [displayName, setDisplayName] = useState('Administrator');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const res = setupRequired
        ? await api.setup(username, displayName, password)
        : await api.login(username, password);
      onAuthenticated(res.user);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Authentication failed');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="min-h-screen bg-[#0c1d2a] flex items-center justify-center p-4">
      <div className="w-full max-w-md bg-white rounded-xl shadow-2xl overflow-hidden border border-slate-200">
        <div className="bg-[#12354a] px-6 py-6 text-white border-b-4 border-teal-500">
          <div className="flex items-center gap-3">
            <div className="p-2.5 bg-teal-500/20 rounded-lg border border-teal-400/30">
              <Server className="w-6 h-6 text-teal-300" />
            </div>
            <div>
              <div className="text-[11px] uppercase tracking-[0.14em] text-teal-300 font-semibold">
                Multi-Host Control Plane
              </div>
              <h1 className="text-xl font-bold tracking-tight">IncusCenter</h1>
            </div>
          </div>
          <p className="text-xs text-slate-300 mt-3">
            {setupRequired
              ? 'Create the initial Administrator account to secure your IncusCenter server.'
              : 'Sign in with your IncusCenter account to manage hosts, containers, and VMs.'}
          </p>
        </div>

        <form onSubmit={handleSubmit} className="p-6 space-y-4">
          {error && (
            <div className="flex items-center gap-2 p-3 text-sm text-red-700 bg-red-50 border border-red-200 rounded-lg">
              <AlertCircle className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          <div>
            <label className="block text-xs font-semibold text-slate-700 uppercase tracking-wide mb-1">
              Username
            </label>
            <input
              type="text"
              required
              autoFocus
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              placeholder="admin"
              className="w-full px-3 py-2 text-sm border border-slate-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-teal-500"
            />
          </div>

          {setupRequired && (
            <div>
              <label className="block text-xs font-semibold text-slate-700 uppercase tracking-wide mb-1">
                Display Name
              </label>
              <input
                type="text"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                placeholder="Infrastructure Admin"
                className="w-full px-3 py-2 text-sm border border-slate-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-teal-500"
              />
            </div>
          )}

          <div>
            <label className="block text-xs font-semibold text-slate-700 uppercase tracking-wide mb-1">
              Password
            </label>
            <div className="relative">
              <input
                type="password"
                required
                minLength={setupRequired ? 8 : 1}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={setupRequired ? 'Minimum 8 characters' : '••••••••'}
                className="w-full px-3 py-2 pr-9 text-sm border border-slate-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-teal-500"
              />
              <Lock className="w-4 h-4 text-slate-400 absolute right-3 top-2.5" />
            </div>
          </div>

          <button
            type="submit"
            disabled={busy}
            className="w-full py-2.5 px-4 bg-[#087363] hover:bg-[#065d51] disabled:opacity-50 text-white text-sm font-semibold rounded-lg transition flex items-center justify-center gap-2 cursor-pointer"
          >
            <Shield className="w-4 h-4" />
            {busy ? 'Authenticating...' : setupRequired ? 'Create Admin & Continue' : 'Sign In'}
          </button>

          {!setupRequired && oidcEnabled && (
            <a
              href="/api/v1/auth/oidc/login"
              className="w-full py-2.5 px-4 border border-slate-300 bg-slate-50 hover:bg-slate-100 text-slate-800 text-sm font-semibold rounded-lg transition flex items-center justify-center gap-2"
            >
              <Lock className="w-4 h-4 text-teal-700" />
              Sign in with {oidcProviderName || 'SSO (OIDC)'}
            </a>
          )}

          <div className="pt-2 text-[11px] text-slate-500 flex items-center justify-between border-t border-slate-100">
            <span>Argon2id + HttpOnly Sessions</span>
            <span>RBAC: Admin / Operator / Viewer</span>
          </div>
        </form>
      </div>
    </div>
  );
};
