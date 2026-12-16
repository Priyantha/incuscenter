import React, { useEffect, useState } from 'react';
import { Shield, X, KeyRound, Copy, Check, RefreshCw, AlertCircle } from 'lucide-react';
import QRCode from 'qrcode';
import { api } from '../api';

interface TotpSettingsModalProps {
  username: string;
  onClose: () => void;
  onStatusChanged?: (enabled: boolean) => void;
}

export const TotpSettingsModal: React.FC<TotpSettingsModalProps> = ({ username, onClose, onStatusChanged }) => {
  const [loading, setLoading] = useState(true);
  const [enabled, setEnabled] = useState(false);
  const [remainingCodes, setRemainingCodes] = useState(0);
  const [requireLocal, setRequireLocal] = useState(false);
  const [error, setError] = useState('');
  const [msg, setMsg] = useState('');

  // Enrollment flow
  const [enrollToken, setEnrollToken] = useState('');
  const [enrollSecret, setEnrollSecret] = useState('');
  const [enrollUri, setEnrollUri] = useState('');
  const [qrUrl, setQrUrl] = useState('');
  const [verifyCode, setVerifyCode] = useState('');

  // Recovery codes display
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([]);
  const [copied, setCopied] = useState(false);

  // Disable / Regenerate inputs
  const [actionCode, setActionCode] = useState('');
  const [disablePassword, setDisablePassword] = useState('');
  const [busy, setBusy] = useState(false);

  const loadStatus = async () => {
    setLoading(true);
    try {
      const res = await api.totpStatus();
      setEnabled(res.totp_enabled);
      setRemainingCodes(res.recovery_codes_remaining);
      setRequireLocal(res.require_totp_local);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load 2FA status');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadStatus();
  }, []);

  useEffect(() => {
    if (!enrollUri) {
      setQrUrl('');
      return;
    }
    QRCode.toDataURL(enrollUri, { width: 200, margin: 1 })
      .then(setQrUrl)
      .catch(() => setQrUrl(''));
  }, [enrollUri]);

  const startEnroll = async () => {
    setError('');
    setMsg('');
    setBusy(true);
    try {
      const res = await api.totpEnrollStart();
      setEnrollToken(res.challenge_token);
      setEnrollSecret(res.secret);
      setEnrollUri(res.otpauth_uri);
      setVerifyCode('');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to start 2FA enrollment');
    } finally {
      setBusy(false);
    }
  };

  const confirmEnroll = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const res = await api.totpEnrollConfirm(enrollToken, verifyCode);
      setEnabled(true);
      setRecoveryCodes(res.recovery_codes);
      setRemainingCodes(res.recovery_codes.length);
      setEnrollToken('');
      setEnrollSecret('');
      setEnrollUri('');
      setMsg('Two-Factor Authentication enabled! Save your recovery codes below.');
      onStatusChanged?.(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Verification failed');
    } finally {
      setBusy(false);
    }
  };

  const handleDisable = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setMsg('');
    setBusy(true);
    try {
      await api.totpDisable({ code: actionCode || undefined, password: disablePassword || undefined });
      setEnabled(false);
      setRecoveryCodes([]);
      setActionCode('');
      setDisablePassword('');
      setMsg('Two-Factor Authentication has been disabled.');
      onStatusChanged?.(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to disable 2FA');
    } finally {
      setBusy(false);
    }
  };

  const handleRegenerate = async () => {
    if (!actionCode.trim()) {
      setError('Enter a current 6-digit authenticator code first.');
      return;
    }
    setError('');
    setMsg('');
    setBusy(true);
    try {
      const res = await api.totpRegenerateRecovery(actionCode);
      setRecoveryCodes(res.recovery_codes);
      setRemainingCodes(res.recovery_codes.length);
      setActionCode('');
      setMsg('Generated 8 new single-use recovery codes (old codes invalidated).');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to regenerate recovery codes');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 bg-black/60 flex items-center justify-center p-4">
      <div className="w-full max-w-lg bg-white border border-slate-200 rounded-xl shadow-2xl overflow-hidden">
        <div className="px-5 py-3.5 bg-[#0f2537] text-white flex items-center justify-between">
          <div className="flex items-center gap-2 font-semibold text-sm">
            <Shield className="w-4 h-4 text-teal-400" />
            Two-Factor Authentication (2FA) — {username}
          </div>
          <button onClick={onClose} className="p-1 text-slate-300 hover:text-white rounded cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 space-y-4 max-h-[80vh] overflow-y-auto text-xs">
          {error && (
            <div className="flex items-center gap-2 p-2.5 bg-red-50 border border-red-200 text-red-700 rounded-lg">
              <AlertCircle className="w-4 h-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}
          {msg && (
            <div className="p-2.5 bg-emerald-50 border border-emerald-200 text-emerald-800 rounded-lg">{msg}</div>
          )}

          {loading ? (
            <div className="py-8 text-center text-slate-500">Loading 2FA status...</div>
          ) : (
            <>
              <div className="flex items-center justify-between p-3 bg-slate-50 border border-slate-200 rounded-lg">
                <div>
                  <div className="font-semibold text-slate-800">TOTP Authenticator Status</div>
                  <div className="text-slate-500 mt-0.5">
                    {enabled
                      ? `Enabled · ${remainingCodes} unused recovery code${remainingCodes === 1 ? '' : 's'} remaining`
                      : 'Not configured — protect your account with any TOTP app (Google Authenticator, Authy, 1Password, Bitwarden).'}
                  </div>
                </div>
                <span
                  className={`px-2.5 py-1 rounded-full font-semibold ${
                    enabled ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                  }`}
                >
                  {enabled ? 'Enabled' : 'Disabled'}
                </span>
              </div>

              {recoveryCodes.length > 0 && (
                <div className="space-y-2 p-3 bg-amber-50 border border-amber-200 rounded-lg">
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-amber-900">Single-Use Recovery Codes (shown once)</span>
                    <button
                      type="button"
                      onClick={() => {
                        navigator.clipboard.writeText(recoveryCodes.join('\n')).catch(() => {});
                        setCopied(true);
                        setTimeout(() => setCopied(false), 2000);
                      }}
                      className="px-2 py-1 bg-white border border-amber-300 rounded text-amber-900 flex items-center gap-1 cursor-pointer"
                    >
                      {copied ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                      {copied ? 'Copied' : 'Copy'}
                    </button>
                  </div>
                  <div className="grid grid-cols-2 gap-1.5 font-mono">
                    {recoveryCodes.map((c) => (
                      <div key={c} className="px-2 py-1 bg-white border border-amber-200 rounded text-center text-slate-800">
                        {c}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {!enabled && !enrollToken && (
                <button
                  type="button"
                  disabled={busy}
                  onClick={startEnroll}
                  className="w-full py-2.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded-lg flex items-center justify-center gap-2 cursor-pointer"
                >
                  <KeyRound className="w-4 h-4" /> Set Up Authenticator App
                </button>
              )}

              {!enabled && enrollToken && (
                <form onSubmit={confirmEnroll} className="space-y-3 border border-slate-200 rounded-lg p-4">
                  <div className="text-center space-y-2">
                    <div className="font-semibold text-slate-800">1. Scan QR Code with your Authenticator App</div>
                    {qrUrl && (
                      <div className="inline-block p-2 bg-white border border-slate-200 rounded-lg">
                        <img src={qrUrl} alt="TOTP QR Code" className="w-44 h-44" />
                      </div>
                    )}
                    <div className="text-left bg-slate-50 border border-slate-200 rounded p-2">
                      <div className="text-[10px] uppercase font-semibold text-slate-500">Manual Base32 Secret</div>
                      <div className="font-mono text-slate-800 break-all select-all">{enrollSecret}</div>
                    </div>
                  </div>
                  <div>
                    <label className="block font-semibold text-slate-700 mb-1">2. Enter 6-Digit Code to Verify</label>
                    <input
                      type="text"
                      required
                      value={verifyCode}
                      onChange={(e) => setVerifyCode(e.target.value)}
                      placeholder="123456"
                      className="w-full px-3 py-2 font-mono border border-slate-300 rounded-lg"
                    />
                  </div>
                  <div className="flex gap-2">
                    <button
                      type="button"
                      onClick={() => {
                        setEnrollToken('');
                        setEnrollSecret('');
                        setEnrollUri('');
                      }}
                      className="px-3 py-2 bg-slate-100 text-slate-700 rounded-lg cursor-pointer"
                    >
                      Cancel
                    </button>
                    <button
                      type="submit"
                      disabled={busy}
                      className="flex-1 py-2 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded-lg cursor-pointer"
                    >
                      Verify & Activate 2FA
                    </button>
                  </div>
                </form>
              )}

              {enabled && (
                <form onSubmit={handleDisable} className="space-y-3 border border-slate-200 rounded-lg p-4">
                  <div className="font-semibold text-slate-800">Manage Active 2FA</div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-1">Authenticator Code</label>
                      <input
                        type="text"
                        value={actionCode}
                        onChange={(e) => setActionCode(e.target.value)}
                        placeholder="6-digit code"
                        className="w-full px-2.5 py-1.5 font-mono border border-slate-300 rounded"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-1">Or Current Password (to disable)</label>
                      <input
                        type="password"
                        value={disablePassword}
                        onChange={(e) => setDisablePassword(e.target.value)}
                        placeholder="••••••••"
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                      />
                    </div>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    <button
                      type="button"
                      disabled={busy}
                      onClick={handleRegenerate}
                      className="px-3 py-1.5 bg-slate-100 hover:bg-slate-200 text-slate-800 font-semibold rounded flex items-center gap-1.5 cursor-pointer"
                    >
                      <RefreshCw className="w-3.5 h-3.5" /> Regenerate Recovery Codes
                    </button>
                    <button
                      type="submit"
                      disabled={busy}
                      className="px-3 py-1.5 bg-red-50 hover:bg-red-100 text-red-700 border border-red-200 font-semibold rounded cursor-pointer"
                    >
                      Disable 2FA
                    </button>
                  </div>
                  {requireLocal && (
                    <div className="text-[11px] text-amber-700">
                      Note: Administrator policy currently requires 2FA for local accounts.
                    </div>
                  )}
                </form>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
};
