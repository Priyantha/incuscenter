import React, { useEffect, useState } from 'react';
import { Key, Plus, Trash2, Copy, Check } from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import type { Role } from '../types';

export const APITokensPanel: React.FC = () => {
  const [tokens, setTokens] = useState<Awaited<ReturnType<typeof api.listAPITokens>>['tokens']>([]);
  const [name, setName] = useState('');
  const [role, setRole] = useState<Role>('operator');
  const [days, setDays] = useState(90);
  const [createdToken, setCreatedToken] = useState('');
  const [copied, setCopied] = useState(false);
  const [msg, setMsg] = useState('');

  const load = async () => {
    try {
      const res = await api.listAPITokens();
      setTokens(res.tokens || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
    setCreatedToken('');
    try {
      const res = await api.createAPIToken({ name: name.trim(), role: role as 'admin' | 'operator' | 'viewer', expires_in_days: days });
      setCreatedToken(res.token);
      setName('');
      load();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create API token');
    }
  };

  return (
    <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
      <div>
        <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
          <Key className="w-4 h-4 text-teal-600" /> Personal &amp; Automation API Tokens
        </h3>
        <p className="text-slate-500">
          Issue scoped Bearer tokens (<code className="font-mono">Authorization: Bearer ic_...</code>) for CI/CD pipelines, Terraform, or Ansible scripts.
        </p>
      </div>

      {msg && <div className="text-red-700 bg-red-50 border border-red-200 px-3 py-1.5 rounded">{msg}</div>}

      {createdToken && (
        <div className="bg-emerald-50 border border-emerald-300 rounded-md p-3 space-y-1.5">
          <div className="font-bold text-emerald-900">
            Copy this token now — it will not be shown again:
          </div>
          <div className="flex items-center gap-2">
            <code className="flex-1 bg-white border border-emerald-200 px-2.5 py-1.5 rounded font-mono text-emerald-950 break-all">
              {createdToken}
            </code>
            <button
              type="button"
              onClick={() => {
                navigator.clipboard.writeText(createdToken);
                setCopied(true);
                setTimeout(() => setCopied(false), 2000);
              }}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded bg-emerald-700 hover:bg-emerald-800 text-white font-semibold cursor-pointer"
            >
              {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
              {copied ? 'Copied' : 'Copy'}
            </button>
          </div>
        </div>
      )}

      <form onSubmit={handleCreate} className="grid grid-cols-1 md:grid-cols-4 gap-2.5 items-end">
        <div>
          <label className="block font-semibold text-slate-600 mb-1">Token Name</label>
          <input
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="gitlab-ci-deploy"
            className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
          />
        </div>
        <div>
          <label className="block font-semibold text-slate-600 mb-1">Role Scope</label>
          <select
            value={role}
            onChange={(e) => setRole(e.target.value as Role)}
            className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
          >
            <option value="viewer">Viewer (Read-Only)</option>
            <option value="operator">Operator (Lifecycle &amp; Deploy)</option>
            <option value="admin">Admin (Full Control)</option>
          </select>
        </div>
        <div>
          <label className="block font-semibold text-slate-600 mb-1">Expires in (days, 0 = never)</label>
          <input
            type="number"
            min={0}
            max={3650}
            value={days}
            onChange={(e) => setDays(Number(e.target.value))}
            className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
          />
        </div>
        <button
          type="submit"
          className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
        >
          <Plus className="w-3.5 h-3.5" /> Generate Token
        </button>
      </form>

      <div className="border border-slate-200 rounded divide-y divide-slate-100">
        {tokens.length === 0 ? (
          <div className="px-3 py-4 text-center text-slate-400">No active API tokens.</div>
        ) : (
          tokens.map((t) => (
            <div key={t.id} className="px-3 py-2 flex items-center justify-between gap-3">
              <div>
                <div className="font-semibold text-slate-900">
                  {t.name}{' '}
                  <span className="font-mono text-[11px] text-slate-500 ml-1">{t.prefix}••••••••</span>
                  <span className="ml-2 px-1.5 py-0.5 rounded bg-slate-100 text-slate-700 uppercase text-[10px] font-semibold">
                    {t.role}
                  </span>
                </div>
                <div className="text-[11px] text-slate-400">
                  Owner: {t.username} · Last used: {t.last_used_at ? formatRelativeTime(t.last_used_at) : 'Never'}
                  {t.expires_at ? ` · Expires ${new Date(t.expires_at).toLocaleDateString()}` : ' · Never expires'}
                </div>
              </div>
              <button
                type="button"
                onClick={async () => {
                  if (window.confirm(`Revoke API token "${t.name}" immediately?`)) {
                    await api.revokeAPIToken(t.id);
                    load();
                  }
                }}
                className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                title="Revoke token"
              >
                <Trash2 className="w-3.5 h-3.5" />
              </button>
            </div>
          ))
        )}
      </div>
    </div>
  );
};
