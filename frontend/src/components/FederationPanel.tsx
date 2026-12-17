import React, { useEffect, useState } from 'react';
import { Globe, KeyRound, Copy, Check, Trash2, Send, RefreshCw, Save } from 'lucide-react';
import { api, formatRelativeTime } from '../api';

export const FederationPanel: React.FC = () => {
  const [msg, setMsg] = useState('');
  const [cfg, setCfg] = useState<{
    mode: 'standalone' | 'hub' | 'provider';
    node_id: string;
    node_name: string;
    public_url: string;
    region: string;
    hub_url: string;
    hub_public_key?: string;
    hub_fee_percent: number;
    public_key: string;
    has_registration_token: boolean;
  } | null>(null);
  const [manifest, setManifest] = useState<{
    region: string;
    host_count: number;
    total_vcpu: number;
    total_memory_gb: number;
    instance_count: number;
    catalog_plans: number;
    currency: string;
  } | null>(null);
  const [providers, setProviders] = useState<Awaited<ReturnType<typeof api.federationProviders>>['providers']>([]);
  const [newRegToken, setNewRegToken] = useState('');
  const [copiedTok, setCopiedTok] = useState(false);

  // Provider join form
  const [joinHubUrl, setJoinHubUrl] = useState('');
  const [joinToken, setJoinToken] = useState('');

  const loadAll = async () => {
    try {
      const [cRes, pRes] = await Promise.all([api.federationConfig(), api.federationProviders()]);
      setCfg(cRes.config);
      setManifest(cRes.manifest);
      setProviders(pRes.providers || []);
      if (!joinHubUrl && cRes.config.hub_url) setJoinHubUrl(cRes.config.hub_url);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to load federation config');
    }
  };

  useEffect(() => {
    loadAll();
  }, []);

  if (!cfg) return null;

  return (
    <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 pb-3">
        <div>
          <h2 className="text-sm font-bold text-slate-900 flex items-center gap-2">
            <Globe className="w-4 h-4 text-teal-600" /> Federation (Optional Hub / Provider Mode)
          </h2>
          <p className="text-[11px] text-slate-500">
            Connect independent IncusCenter deployments into a federated marketplace using Ed25519 keypairs and signed EdDSA JWT heartbeats.
          </p>
        </div>
        <button
          type="button"
          onClick={loadAll}
          className="px-2.5 py-1 border border-slate-300 rounded hover:bg-slate-50 flex items-center gap-1 cursor-pointer"
        >
          <RefreshCw className="w-3 h-3" /> Refresh
        </button>
      </div>

      {msg && <div className="p-2.5 bg-teal-50 border border-teal-200 text-teal-900 rounded">{msg}</div>}

      <form
        onSubmit={async (e) => {
          e.preventDefault();
          setMsg('');
          try {
            await api.saveFederationConfig({
              mode: cfg.mode,
              node_name: cfg.node_name,
              public_url: cfg.public_url,
              region: cfg.region,
              hub_url: cfg.hub_url,
              hub_fee_percent: cfg.hub_fee_percent,
            });
            setMsg(`Federation settings saved (mode: ${cfg.mode}).`);
            loadAll();
          } catch (err) {
            setMsg(err instanceof Error ? err.message : 'Failed to save federation config');
          }
        }}
        className="space-y-3"
      >
        <div className="grid grid-cols-1 sm:grid-cols-3 lg:grid-cols-6 gap-2">
          <div>
            <label className="block text-[10px] uppercase font-semibold text-slate-500 mb-0.5">Node Role</label>
            <select
              value={cfg.mode}
              onChange={(e) => setCfg({ ...cfg, mode: e.target.value as 'standalone' | 'hub' | 'provider' })}
              className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-semibold"
            >
              <option value="standalone">Standalone (Disabled)</option>
              <option value="hub">Federation Hub</option>
              <option value="provider">Federation Provider</option>
            </select>
          </div>
          <div>
            <label className="block text-[10px] uppercase font-semibold text-slate-500 mb-0.5">Node Name</label>
            <input
              type="text"
              value={cfg.node_name}
              onChange={(e) => setCfg({ ...cfg, node_name: e.target.value })}
              className="w-full px-2 py-1.5 border border-slate-300 rounded"
            />
          </div>
          <div>
            <label className="block text-[10px] uppercase font-semibold text-slate-500 mb-0.5">Region</label>
            <input
              type="text"
              value={cfg.region}
              onChange={(e) => setCfg({ ...cfg, region: e.target.value })}
              placeholder="nl-ams / eu-west"
              className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
            />
          </div>
          <div className="sm:col-span-2">
            <label className="block text-[10px] uppercase font-semibold text-slate-500 mb-0.5">Public Endpoint URL</label>
            <input
              type="url"
              value={cfg.public_url}
              onChange={(e) => setCfg({ ...cfg, public_url: e.target.value })}
              placeholder="https://incus-center.example.com"
              className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
            />
          </div>
          {cfg.mode === 'hub' && (
            <div>
              <label className="block text-[10px] uppercase font-semibold text-slate-500 mb-0.5">Hub Fee (%)</label>
              <input
                type="number"
                step="0.5"
                min={0}
                max={50}
                value={cfg.hub_fee_percent}
                onChange={(e) => setCfg({ ...cfg, hub_fee_percent: Number(e.target.value) })}
                className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 p-2.5 bg-slate-50 border border-slate-200 rounded text-[11px]">
          <div className="font-mono text-slate-600 truncate">
            <strong>Node ID:</strong> {cfg.node_id} · <strong>Ed25519 PubKey:</strong> {cfg.public_key.slice(0, 28)}...
          </div>
          <button
            type="submit"
            className="px-3 py-1 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded flex items-center gap-1 cursor-pointer"
          >
            <Save className="w-3.5 h-3.5" /> Save Federation Config
          </button>
        </div>
      </form>

      {cfg.mode === 'hub' && (
        <div className="space-y-3 pt-2 border-t border-slate-200">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="font-bold text-slate-800">Hub Registration Token &amp; Connected Providers ({providers.length})</div>
            <button
              type="button"
              onClick={async () => {
                const res = await api.rotateFederationToken();
                setNewRegToken(res.registration_token);
                setMsg('Generated new Hub registration token (shown once).');
              }}
              className="px-3 py-1.5 bg-slate-100 hover:bg-slate-200 text-slate-800 font-semibold rounded flex items-center gap-1.5 cursor-pointer"
            >
              <KeyRound className="w-3.5 h-3.5 text-teal-600" /> Rotate Registration Token
            </button>
          </div>

          {newRegToken && (
            <div className="p-2.5 bg-amber-50 border border-amber-200 rounded flex items-center justify-between gap-2">
              <span className="font-mono text-[11px] text-amber-900 break-all">{newRegToken}</span>
              <button
                type="button"
                onClick={() => {
                  navigator.clipboard.writeText(newRegToken).catch(() => {});
                  setCopiedTok(true);
                  setTimeout(() => setCopiedTok(false), 2000);
                }}
                className="px-2 py-1 bg-white border border-amber-300 rounded flex items-center gap-1 shrink-0 cursor-pointer"
              >
                {copiedTok ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                {copiedTok ? 'Copied' : 'Copy'}
              </button>
            </div>
          )}

          <table className="w-full text-xs border border-slate-200 rounded overflow-hidden">
            <thead className="bg-slate-50 text-slate-600">
              <tr>
                <th className="text-left px-3 py-2">Provider</th>
                <th className="text-left px-3 py-2">Region</th>
                <th className="text-left px-3 py-2">Capacity</th>
                <th className="text-left px-3 py-2">Status</th>
                <th className="text-left px-3 py-2">Last Heartbeat</th>
                <th className="text-right px-3 py-2">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {providers.map((p) => (
                <tr key={p.id}>
                  <td className="px-3 py-2 font-semibold text-slate-900">
                    {p.name} <div className="text-[10px] font-mono text-slate-400">{p.endpoint_url}</div>
                  </td>
                  <td className="px-3 py-2 font-mono">{p.region}</td>
                  <td className="px-3 py-2 font-mono text-slate-600">
                    {p.manifest.host_count} hosts · {p.manifest.total_vcpu} vCPU · {p.manifest.total_memory_gb} GiB · {p.manifest.instance_count} workloads
                  </td>
                  <td className="px-3 py-2">
                    <span
                      className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                        p.status === 'online' ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-700'
                      }`}
                    >
                      {p.status}
                    </span>
                  </td>
                  <td className="px-3 py-2 text-slate-500">{formatRelativeTime(p.last_heartbeat_at)}</td>
                  <td className="px-3 py-2 text-right">
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteFederationProvider(p.id);
                        loadAll();
                      }}
                      className="text-red-600 hover:text-red-800 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5 inline" />
                    </button>
                  </td>
                </tr>
              ))}
              {providers.length === 0 && (
                <tr>
                  <td colSpan={6} className="px-3 py-6 text-center text-slate-400">
                    No remote providers registered yet. Generate a registration token above to onboard providers.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      )}

      {cfg.mode === 'provider' && (
        <div className="space-y-3 pt-2 border-t border-slate-200">
          <div className="font-bold text-slate-800">Register with Federation Hub &amp; Send Heartbeats</div>
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.federationJoinHub(joinHubUrl, joinToken);
                setJoinToken('');
                setMsg('Successfully registered with Federation Hub!');
                loadAll();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Hub registration failed');
              }
            }}
            className="flex flex-wrap gap-2"
          >
            <input
              type="url"
              required
              value={joinHubUrl}
              onChange={(e) => setJoinHubUrl(e.target.value)}
              placeholder="Hub URL (https://hub.example.com)"
              className="flex-1 min-w-[220px] px-2.5 py-1.5 border border-slate-300 rounded font-mono"
            />
            <input
              type="password"
              required
              value={joinToken}
              onChange={(e) => setJoinToken(e.target.value)}
              placeholder="Hub Registration Token (icfed_...)"
              className="flex-1 min-w-[220px] px-2.5 py-1.5 border border-slate-300 rounded font-mono"
            />
            <button type="submit" className="px-3.5 py-1.5 bg-[#087363] text-white font-semibold rounded cursor-pointer">
              Join Hub
            </button>
            <button
              type="button"
              onClick={async () => {
                setMsg('');
                try {
                  await api.federationHeartbeatNow();
                  setMsg('Signed EdDSA JWT heartbeat delivered to Hub.');
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Heartbeat failed');
                }
              }}
              className="px-3 py-1.5 border border-teal-300 text-teal-800 font-semibold rounded flex items-center gap-1 cursor-pointer"
            >
              <Send className="w-3.5 h-3.5" /> Heartbeat Now
            </button>
          </form>
          {manifest && (
            <div className="text-[11px] text-slate-500 font-mono">
              Local Manifest: {manifest.host_count} hosts · {manifest.total_vcpu} vCPU · {manifest.total_memory_gb} GiB · {manifest.instance_count} workloads · {manifest.catalog_plans} catalog plans ({manifest.currency})
            </div>
          )}
        </div>
      )}
    </div>
  );
};
