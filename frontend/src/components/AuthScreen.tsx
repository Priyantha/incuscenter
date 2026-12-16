import React, { useEffect, useState } from 'react';
import { Shield, Server, Lock, AlertCircle, KeyRound, Copy, Check } from 'lucide-react';
import QRCode from 'qrcode';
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

  // TOTP 2FA state
  const [totpStep, setTotpStep] = useState<'none' | 'verify' | 'enroll' | 'recovery_display'>('none');
  const [challengeToken, setChallengeToken] = useState('');
  const [totpCode, setTotpCode] = useState('');
  const [enrollSecret, setEnrollSecret] = useState('');
  const [enrollUri, setEnrollUri] = useState('');
  const [qrDataUrl, setQrDataUrl] = useState('');
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([]);
  const [pendingUser, setPendingUser] = useState<User | null>(null);
  const [copiedCodes, setCopiedCodes] = useState(false);

  // Tenant invitation acceptance (?invite=<token>)
  const [inviteToken, setInviteToken] = useState<string>(() => {
    try {
      return new URLSearchParams(window.location.search).get('invite') || '';
    } catch {
      return '';
    }
  });
  const [inviteInfo, setInviteInfo] = useState<{ email: string; role: string; tenant_name: string } | null>(null);

  useEffect(() => {
    if (!inviteToken) return;
    api
      .previewInvite(inviteToken)
      .then((res) => {
        setInviteInfo(res);
        setUsername(res.email.split('@')[0] || '');
        setDisplayName(res.email.split('@')[0] || '');
      })
      .catch((err) => {
        setError(err instanceof Error ? err.message : 'Invitation link is invalid or expired');
        setInviteToken('');
      });
  }, [inviteToken]);

  useEffect(() => {
    if (!enrollUri) {
      setQrDataUrl('');
      return;
    }
    QRCode.toDataURL(enrollUri, { width: 200, margin: 1 })
      .then((url) => setQrDataUrl(url))
      .catch(() => setQrDataUrl(''));
  }, [enrollUri]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      if (inviteToken && inviteInfo) {
        const res = await api.acceptInvite(inviteToken, { username, display_name: displayName, password });
        window.history.replaceState({}, '', '/');
        onAuthenticated(res.user);
        return;
      }
      if (setupRequired) {
        const res = await api.setup(username, displayName, password);
        onAuthenticated(res.user);
        return;
      }
      const res = await api.login(username, password);
      if (res.totp_required && res.challenge_token) {
        setChallengeToken(res.challenge_token);
        setTotpCode('');
        setTotpStep('verify');
        return;
      }
      if (res.totp_enrollment_required && res.challenge_token) {
        setChallengeToken(res.challenge_token);
        setEnrollSecret(res.secret || '');
        setEnrollUri(res.otpauth_uri || '');
        setTotpCode('');
        setTotpStep('enroll');
        return;
      }
      if (res.user) {
        onAuthenticated(res.user);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Authentication failed');
    } finally {
      setBusy(false);
    }
  };

  const handleTotpSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const res = await api.loginTotp(challengeToken, totpCode);
      if (res.recovery_codes && res.recovery_codes.length > 0) {
        setRecoveryCodes(res.recovery_codes);
        setPendingUser(res.user);
        setTotpStep('recovery_display');
      } else {
        onAuthenticated(res.user);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Invalid verification code');
    } finally {
      setBusy(false);
    }
  };

  const copyRecoveryCodes = () => {
    navigator.clipboard.writeText(recoveryCodes.join('\n')).catch(() => {});
    setCopiedCodes(true);
    setTimeout(() => setCopiedCodes(false), 2000);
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
            {totpStep === 'verify'
              ? 'Enter the 6-digit code from your authenticator app or a single-use recovery code.'
              : totpStep === 'enroll'
                ? 'Two-Factor Authentication is required by administrator policy. Scan the QR code to continue.'
                : totpStep === 'recovery_display'
                  ? 'Save these single-use recovery codes in a safe place before continuing.'
                  : inviteInfo
                    ? `You have been invited to join ${inviteInfo.tenant_name} (${inviteInfo.email}) as ${inviteInfo.role.replace('_', ' ')}. Create your credentials below.`
                    : setupRequired
                      ? 'Create the initial Administrator account to secure your IncusCenter server.'
                      : 'Sign in with your IncusCenter account to manage hosts, containers, and VMs.'}
          </p>
        </div>

        {totpStep === 'recovery_display' ? (
          <div className="p-6 space-y-4">
            <div className="p-3 bg-amber-50 border border-amber-200 rounded-lg text-xs text-amber-900">
              <strong>Important:</strong> These recovery codes are shown only once. Each code can be used once if you lose access to your authenticator app.
            </div>
            <div className="grid grid-cols-2 gap-2 font-mono text-xs bg-slate-50 border border-slate-200 rounded-lg p-3">
              {recoveryCodes.map((c) => (
                <div key={c} className="px-2 py-1 bg-white border border-slate-200 rounded text-center text-slate-800">
                  {c}
                </div>
              ))}
            </div>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={copyRecoveryCodes}
                className="flex-1 py-2 px-3 bg-slate-100 hover:bg-slate-200 text-slate-800 text-xs font-semibold rounded-lg flex items-center justify-center gap-1.5 cursor-pointer"
              >
                {copiedCodes ? <Check className="w-4 h-4 text-emerald-600" /> : <Copy className="w-4 h-4" />}
                {copiedCodes ? 'Copied' : 'Copy Codes'}
              </button>
              <button
                type="button"
                onClick={() => pendingUser && onAuthenticated(pendingUser)}
                className="flex-1 py-2 px-3 bg-[#087363] hover:bg-[#065d51] text-white text-xs font-semibold rounded-lg cursor-pointer"
              >
                I Saved My Codes →
              </button>
            </div>
          </div>
        ) : totpStep === 'verify' || totpStep === 'enroll' ? (
          <form onSubmit={handleTotpSubmit} className="p-6 space-y-4">
            {error && (
              <div className="flex items-center gap-2 p-3 text-sm text-red-700 bg-red-50 border border-red-200 rounded-lg">
                <AlertCircle className="w-4 h-4 shrink-0" />
                <span>{error}</span>
              </div>
            )}

            {totpStep === 'enroll' && (
              <div className="space-y-3 text-center">
                {qrDataUrl && (
                  <div className="inline-block p-2 bg-white border border-slate-200 rounded-lg">
                    <img src={qrDataUrl} alt="TOTP QR Code" className="w-44 h-44" />
                  </div>
                )}
                <div className="text-left bg-slate-50 border border-slate-200 rounded-lg p-2.5">
                  <div className="text-[10px] uppercase font-semibold text-slate-500">Manual Base32 Secret</div>
                  <div className="font-mono text-xs text-slate-800 break-all select-all mt-0.5">{enrollSecret}</div>
                </div>
              </div>
            )}

            <div>
              <label className="block text-xs font-semibold text-slate-700 uppercase tracking-wide mb-1">
                {totpStep === 'enroll' ? '6-Digit Verification Code' : 'Authenticator or Recovery Code'}
              </label>
              <div className="relative">
                <input
                  type="text"
                  required
                  autoFocus
                  autoComplete="one-time-code"
                  value={totpCode}
                  onChange={(e) => setTotpCode(e.target.value)}
                  placeholder={totpStep === 'enroll' ? '123456' : '123456 or XXXX-XXXX'}
                  className="w-full px-3 py-2 pr-9 text-sm font-mono tracking-wider border border-slate-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-teal-500"
                />
                <KeyRound className="w-4 h-4 text-slate-400 absolute right-3 top-2.5" />
              </div>
            </div>

            <div className="flex gap-2">
              <button
                type="button"
                onClick={() => {
                  setTotpStep('none');
                  setError('');
                  setTotpCode('');
                }}
                className="px-3 py-2.5 text-xs font-semibold text-slate-700 bg-slate-100 hover:bg-slate-200 rounded-lg cursor-pointer"
              >
                Back
              </button>
              <button
                type="submit"
                disabled={busy}
                className="flex-1 py-2.5 px-4 bg-[#087363] hover:bg-[#065d51] disabled:opacity-60 text-white text-sm font-semibold rounded-lg transition-colors flex items-center justify-center gap-2 cursor-pointer"
              >
                <Shield className="w-4 h-4" />
                {busy ? 'Verifying...' : totpStep === 'enroll' ? 'Enable 2FA & Sign In' : 'Verify & Sign In'}
              </button>
            </div>
          </form>
        ) : (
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

            {(setupRequired || Boolean(inviteInfo)) && (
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
                  minLength={setupRequired || Boolean(inviteInfo) ? 8 : 1}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={setupRequired || Boolean(inviteInfo) ? 'Minimum 8 characters' : '••••••••'}
                  className="w-full px-3 py-2 pr-9 text-sm border border-slate-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-teal-500"
                />
                <Lock className="w-4 h-4 text-slate-400 absolute right-3 top-2.5" />
              </div>
            </div>

            <button
              type="submit"
              disabled={busy}
              className="w-full py-2.5 px-4 bg-[#087363] hover:bg-[#065d51] disabled:opacity-60 text-white text-sm font-semibold rounded-lg transition-colors flex items-center justify-center gap-2 cursor-pointer"
            >
              <Shield className="w-4 h-4" />
              {busy
                ? 'Authenticating...'
                : inviteInfo
                  ? 'Accept Invitation & Join Tenant'
                  : setupRequired
                    ? 'Create Admin Account'
                    : 'Sign In'}
            </button>

            {!setupRequired && oidcEnabled && (
              <div className="pt-3 border-t border-slate-200">
                <a
                  href="/api/v1/auth/oidc/login"
                  className="w-full py-2.5 px-4 bg-slate-100 hover:bg-slate-200 text-slate-800 text-sm font-semibold rounded-lg transition-colors flex items-center justify-center gap-2"
                >
                  <Shield className="w-4 h-4 text-teal-700" />
                  Sign in with {oidcProviderName || 'OIDC SSO'}
                </a>
              </div>
            )}
          </form>
        )}
      </div>
    </div>
  );
};
