import React, { useEffect, useState } from 'react';
import { Plug, Plus, Trash2, RefreshCw, Cpu, HardDrive, Layers, AlertTriangle } from 'lucide-react';
import { api } from '../api';
import { RedfishAdvancedPanel } from './RedfishAdvancedPanel';
import { FederationPanel } from './FederationPanel';
import type { HostSnapshot, Role } from '../types';

interface IntegrationsViewProps {
  snapshots: HostSnapshot[];
  userRole: Role;
}

export const IntegrationsView: React.FC<IntegrationsViewProps> = ({ snapshots, userRole }) => {
  const isAdmin = userRole === 'admin';
  const [items, setItems] = useState<Awaited<ReturnType<typeof api.listIntegrations>>['integrations']>([]);
  const [showAdd, setShowAdd] = useState(false);
  const [kind, setKind] = useState<'redfish' | 'kubernetes' | 'truenas' | 'linstor' | 'ceph'>('redfish');
  const [name, setName] = useState('');
  const [endpointURL, setEndpointURL] = useState('');
  const [hostId, setHostId] = useState('');
  const [username, setUsername] = useState('');
  const [secret, setSecret] = useState('');
  const [tlsSkip, setTlsSkip] = useState(false);
  const [msg, setMsg] = useState('');

  const [liveData, setLiveData] = useState<Record<string, { ok: boolean; data?: Record<string, unknown>; err?: string }>>({});
  const [queryingId, setQueryingId] = useState<string | null>(null);

  const load = async () => {
    try {
      const r = await api.listIntegrations();
      setItems(r.integrations || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleQuery = async (id: string) => {
    setQueryingId(id);
    try {
      const res = await api.queryIntegration(id);
      setLiveData((p) => ({ ...p, [id]: { ok: true, data: res.telemetry } }));
    } catch (err) {
      setLiveData((p) => ({ ...p, [id]: { ok: false, err: err instanceof Error ? err.message : 'Query failed' } }));
    } finally {
      setQueryingId(null);
    }
  };

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
            <Plug className="w-5 h-5 text-teal-600" /> Enterprise Integration Modules
          </h2>
          <p className="text-xs text-slate-500 mt-0.5">
            Optional, standards-compliant adapters for DMTF Redfish BMC sensors &amp; power, Kubernetes
            clusters, TrueNAS SCALE API v2.0, and LINSTOR Controller REST API. All credentials
            are AES-256-GCM encrypted in the vault.
          </p>
        </div>
        {isAdmin && (
          <button
            onClick={() => setShowAdd((v) => !v)}
            className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
          >
            <Plus className="w-4 h-4" /> Add Integration
          </button>
        )}
      </div>

      {msg && <div className="text-xs bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {showAdd && isAdmin && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            try {
              await api.createIntegration({
                kind,
                name: name.trim(),
                endpoint_url: endpointURL.trim(),
                host_id: hostId || undefined,
                username: username.trim() || undefined,
                secret: secret.trim() || undefined,
                tls_skip_verify: tlsSkip,
              });
              setName('');
              setEndpointURL('');
              setUsername('');
              setSecret('');
              setShowAdd(false);
              setMsg('Enterprise integration registered.');
              load();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to create integration');
            }
          }}
          className="bg-white border border-teal-200 rounded-lg p-4 space-y-3 text-xs shadow-sm"
        >
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Adapter Protocol</label>
              <select
                value={kind}
                onChange={(e) => setKind(e.target.value as typeof kind)}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="redfish">DMTF Redfish BMC</option>
                <option value="kubernetes">Kubernetes REST API</option>
                <option value="truenas">TrueNAS SCALE REST API v2.0</option>
                <option value="linstor">LINSTOR Controller REST API v1</option>
                <option value="ceph">Ceph Manager Dashboard REST API</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Display Name</label>
              <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. incus01-bmc or prod-k8s" className="w-full px-2.5 py-1.5 border border-slate-300 rounded" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Endpoint URL</label>
              <input
                required
                value={endpointURL}
                onChange={(e) => setEndpointURL(e.target.value)}
                placeholder={
                  kind === 'redfish'
                    ? 'https://10.0.0.10'
                    : kind === 'kubernetes'
                    ? 'https://10.10.0.100:6443'
                    : kind === 'truenas'
                    ? 'https://nas01.internal'
                    : 'http://linstor.internal:3370'
                }
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Username (Redfish / Basic Auth)</label>
              <input value={username} onChange={(e) => setUsername(e.target.value)} placeholder="Optional for Bearer tokens" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Password / Bearer Token / API Key</label>
              <input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} placeholder="Encrypted in vault" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Linked Incus Host (optional)</label>
              <select value={hostId} onChange={(e) => setHostId(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                <option value="">None (standalone)</option>
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                ))}
              </select>
            </div>
          </div>
          <div className="flex items-center justify-between pt-1">
            <label className="inline-flex items-center gap-2 cursor-pointer text-slate-700">
              <input type="checkbox" checked={tlsSkip} onChange={(e) => setTlsSkip(e.target.checked)} />
              Skip TLS certificate verification (for self-signed BMC/lab endpoints)
            </label>
            <div className="flex gap-2">
              <button type="button" onClick={() => setShowAdd(false)} className="px-3 py-1.5 rounded border border-slate-300 cursor-pointer">Cancel</button>
              <button type="submit" className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">Save Integration</button>
            </div>
          </div>
        </form>
      )}

      {items.length === 0 ? (
        <div className="bg-white border border-slate-200 rounded-lg p-8 text-center text-xs text-slate-500 space-y-2">
          <Plug className="w-7 h-7 text-slate-300 mx-auto" />
          <div className="font-semibold text-slate-700">No optional enterprise integrations configured yet</div>
          <p className="max-w-lg mx-auto">
            Click <strong>Add Integration</strong> whenever you want to connect a Redfish BMC, Kubernetes cluster,
            TrueNAS SCALE appliance, or LINSTOR storage controller.
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {items.map((item) => {
            const live = liveData[item.id];
            const Icon = item.kind === 'redfish' ? Cpu : item.kind === 'kubernetes' ? Layers : HardDrive;
            return (
              <div key={item.id} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
                <div className="flex items-start justify-between">
                  <div>
                    <div className="font-bold text-slate-900 text-sm flex items-center gap-1.5">
                      <Icon className="w-4 h-4 text-teal-600" /> {item.name}
                      <span className="text-[10px] uppercase px-1.5 py-0.5 rounded bg-slate-100 text-slate-700 font-semibold">
                        {item.kind}
                      </span>
                    </div>
                    <div className="font-mono text-slate-500 mt-0.5">{item.endpoint_url}</div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      onClick={() => handleQuery(item.id)}
                      disabled={queryingId === item.id}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
                    >
                      <RefreshCw className={`w-3 h-3 ${queryingId === item.id ? 'animate-spin' : ''}`} /> Query Live
                    </button>
                    {isAdmin && (
                      <button
                        onClick={async () => {
                          if (window.confirm(`Remove integration "${item.name}"?`)) {
                            await api.deleteIntegration(item.id);
                            load();
                          }
                        }}
                        className="p-1 text-red-600 hover:text-red-800 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>

                {isAdmin && item.kind === 'redfish' && (
                  <div className="flex flex-wrap items-center gap-1.5 pt-1 border-t border-slate-100">
                    <span className="text-[11px] font-semibold text-slate-500 mr-1">BMC Power:</span>
                    {(
                      [
                        { action: 'On', label: 'Power On', cls: 'border-emerald-300 bg-emerald-50 text-emerald-800 hover:bg-emerald-100' },
                        { action: 'GracefulRestart', label: 'Graceful Reboot', cls: 'border-amber-300 bg-amber-50 text-amber-800 hover:bg-amber-100' },
                        { action: 'ForceRestart', label: 'Force Reset', cls: 'border-orange-300 bg-orange-50 text-orange-800 hover:bg-orange-100' },
                        { action: 'GracefulShutdown', label: 'Shutdown', cls: 'border-red-300 bg-red-50 text-red-800 hover:bg-red-100' },
                        { action: 'ForceOff', label: 'Force Off', cls: 'border-red-400 bg-red-100 text-red-900 hover:bg-red-200' },
                      ] as const
                    ).map((btn) => (
                      <button
                        key={btn.action}
                        onClick={async () => {
                          if (!window.confirm(`Send Redfish BMC "${btn.label}" (${btn.action}) to "${item.name}"?`)) return;
                          try {
                            await api.redfishPowerAction(item.id, btn.action);
                            setMsg(`Redfish power command "${btn.action}" sent to ${item.name}.`);
                          } catch (err) {
                            setMsg(err instanceof Error ? err.message : 'Redfish power action failed');
                          }
                        }}
                        className={`px-2 py-0.5 rounded border text-[11px] font-semibold cursor-pointer ${btn.cls}`}
                      >
                        {btn.label}
                      </button>
                    ))}
                  </div>
                )}

                {item.kind === 'redfish' && (
                  <RedfishAdvancedPanel
                    integrationId={item.id}
                    integrationName={item.name}
                    isAdmin={isAdmin}
                    onMessage={setMsg}
                  />
                )}

                {live && !live.ok && (
                  <div className="p-2.5 rounded bg-red-50 border border-red-200 text-red-800 flex items-start gap-2">
                    <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
                    <span className="break-all">{live.err}</span>
                  </div>
                )}

                {live && live.ok && live.data && (
                  <pre className="p-3 rounded bg-slate-900 text-teal-200 font-mono text-[11px] overflow-auto max-h-56">
                    {JSON.stringify(live.data, null, 2)}
                  </pre>
                )}
              </div>
            );
          })}
        </div>
      )}
      {isAdmin && <FederationPanel />}
    </div>
  );
};
