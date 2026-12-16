import React, { useEffect, useState } from 'react';
import { Globe, Plus, Trash2, Activity, CheckCircle2, AlertTriangle, XCircle, UploadCloud, RefreshCw } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot, Role } from '../types';

interface OCIHTTPRoutesPanelProps {
  snapshots: HostSnapshot[];
  userRole: Role;
}

export const OCIHTTPRoutesPanel: React.FC<OCIHTTPRoutesPanelProps> = ({ snapshots, userRole }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [msg, setMsg] = useState('');

  // HTTP Routes
  const [routes, setRoutes] = useState<Awaited<ReturnType<typeof api.listHTTPRoutes>>['routes']>([]);
  const [domain, setDomain] = useState('');
  const [hostId, setHostId] = useState(snapshots[0]?.host.id || '');
  const [instName, setInstName] = useState('');
  const [port, setPort] = useState(8080);
  const [enableTLS, setEnableTLS] = useState(true);
  const [cfgFormat, setCfgFormat] = useState<'caddy' | 'nginx' | 'traefik'>('caddy');
  const [generatedCfg, setGeneratedCfg] = useState('');

  // Deploy to proxy container
  const [proxyHostId, setProxyHostId] = useState(snapshots[0]?.host.id || '');
  const [proxyInst, setProxyInst] = useState('');
  const [proxyPath, setProxyPath] = useState('/etc/caddy/Caddyfile');
  const [reloadCmd, setReloadCmd] = useState('caddy reload --config /etc/caddy/Caddyfile');

  // Crash-Loop & Health Diagnostics
  const [diags, setDiags] = useState<Awaited<ReturnType<typeof api.ociHealthDiagnostics>>['diagnostics']>([]);

  const load = async () => {
    try {
      const [rRes, cRes, dRes] = await Promise.all([
        api.listHTTPRoutes(),
        api.generateHTTPRouteConfig(cfgFormat),
        api.ociHealthDiagnostics(),
      ]);
      setRoutes(rRes.routes || []);
      setGeneratedCfg(cRes.config || '');
      setDiags(dRes.diagnostics || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, [cfgFormat]);

  const selectedHost = snapshots.find((s) => s.host.id === hostId) || snapshots[0];
  const proxyHost = snapshots.find((s) => s.host.id === proxyHostId) || snapshots[0];

  return (
    <div className="space-y-5 text-xs">
      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {/* OCI Health & Crash-Loop Diagnostics */}
      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <div className="px-4 py-2.5 border-b border-slate-200 flex items-center justify-between">
          <div>
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Activity className="w-4 h-4 text-teal-600" /> OCI Container Health &amp; Crash-Loop Diagnostics ({diags.length})
            </h3>
            <p className="text-slate-500">
              Detects crash-loop risks (stopped with autostart, 0 active processes), failing HTTP readiness probes, and &gt;90% OOM memory pressure.
            </p>
          </div>
          <button
            onClick={load}
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
          >
            <RefreshCw className="w-3 h-3" /> Refresh
          </button>
        </div>
        <table className="w-full">
          <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
            <tr>
              <th className="text-left px-4 py-2">Container</th>
              <th className="text-left px-4 py-2">State / Procs</th>
              <th className="text-left px-4 py-2">Readiness</th>
              <th className="text-left px-4 py-2">Health Diagnosis</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {diags.length === 0 ? (
              <tr>
                <td colSpan={4} className="px-4 py-5 text-center text-slate-400">
                  No OCI containers found across managed hosts.
                </td>
              </tr>
            ) : (
              diags.map((d) => (
                <tr key={`${d.host_id}/${d.project}/${d.instance_name}`} className="hover:bg-slate-50">
                  <td className="px-4 py-2 font-mono font-semibold text-slate-900">
                    {d.host_name} / {d.instance_name}
                  </td>
                  <td className="px-4 py-2 font-mono text-slate-700">
                    {d.status} · {d.processes} proc(s)
                  </td>
                  <td className="px-4 py-2 font-mono text-slate-600">{d.probe_status}</td>
                  <td className="px-4 py-2">
                    {d.health === 'healthy' ? (
                      <span className="inline-flex items-center gap-1 text-emerald-700 font-semibold">
                        <CheckCircle2 className="w-3.5 h-3.5" /> Healthy
                      </span>
                    ) : d.health === 'degraded' ? (
                      <span className="inline-flex items-center gap-1 text-amber-800 font-semibold">
                        <AlertTriangle className="w-3.5 h-3.5" /> Degraded: {d.reasons.join(' · ')}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 text-red-700 font-semibold">
                        <XCircle className="w-3.5 h-3.5" /> Crash-Loop Risk: {d.reasons.join(' · ')}
                      </span>
                    )}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>

      {/* HTTP Reverse Proxy & TLS Routes */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
        <div>
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Globe className="w-4 h-4 text-teal-600" /> HTTP Reverse Proxy &amp; TLS Routing
          </h3>
          <p className="text-slate-500">
            Map domains to OCI/LXC workloads with automatic live IP resolution, generate Caddy / Nginx / Traefik configs, and push directly to a proxy container.
          </p>
        </div>

        {canOperate && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.createHTTPRoute({
                  domain: domain.trim(),
                  target_host_id: hostId || snapshots[0]?.host.id,
                  target_instance: instName.trim(),
                  target_port: port,
                  enable_tls: enableTLS,
                  proxy_type: cfgFormat,
                });
                setDomain('');
                setMsg('HTTP route added.');
                load();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Failed to create route');
              }
            }}
            className="grid grid-cols-1 md:grid-cols-6 gap-2 items-end"
          >
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-600 mb-1">Domain Name</label>
              <input
                required
                value={domain}
                onChange={(e) => setDomain(e.target.value)}
                placeholder="app.example.com"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Host</label>
              <select value={hostId} onChange={(e) => setHostId(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white">
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>
                    {s.host.name}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Backend Instance</label>
              <select required value={instName} onChange={(e) => setInstName(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-mono">
                <option value="">Select instance...</option>
                {(selectedHost?.instances || []).map((i) => (
                  <option key={i.name} value={i.name}>
                    {i.name}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Port &amp; TLS</label>
              <div className="flex items-center gap-2">
                <input
                  type="number"
                  min={1}
                  max={65535}
                  value={port}
                  onChange={(e) => setPort(Number(e.target.value))}
                  className="w-20 px-2 py-1.5 border border-slate-300 rounded font-mono"
                />
                <label className="inline-flex items-center gap-1 cursor-pointer">
                  <input type="checkbox" checked={enableTLS} onChange={(e) => setEnableTLS(e.target.checked)} />
                  TLS
                </label>
              </div>
            </div>
            <button
              type="submit"
              className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" /> Add Route
            </button>
          </form>
        )}

        <div className="border border-slate-200 rounded divide-y divide-slate-100">
          {routes.length === 0 ? (
            <div className="p-4 text-center text-slate-400">No HTTP reverse proxy routes configured yet.</div>
          ) : (
            routes.map((rt) => (
              <div key={rt.id} className="px-3 py-2 flex items-center justify-between">
                <div>
                  <span className="font-mono font-bold text-slate-900">
                    {rt.enable_tls ? 'https://' : 'http://'}
                    {rt.domain}
                  </span>{' '}
                  →{' '}
                  <span className="font-mono text-teal-800">
                    {rt.target_instance} ({rt.resolved_ip || 'no IP'}):{rt.target_port}
                  </span>
                </div>
                {canOperate && (
                  <button
                    onClick={async () => {
                      await api.deleteHTTPRoute(rt.id);
                      load();
                    }}
                    className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            ))
          )}
        </div>

        <div className="space-y-2 pt-2 border-t border-slate-200">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <span className="font-bold text-slate-800">Generated Proxy Configuration:</span>
              {(['caddy', 'nginx', 'traefik'] as const).map((fmt) => (
                <button
                  key={fmt}
                  type="button"
                  onClick={() => {
                    setCfgFormat(fmt);
                    if (fmt === 'caddy') {
                      setProxyPath('/etc/caddy/Caddyfile');
                      setReloadCmd('caddy reload --config /etc/caddy/Caddyfile');
                    } else if (fmt === 'nginx') {
                      setProxyPath('/etc/nginx/conf.d/incuscenter.conf');
                      setReloadCmd('nginx -t && nginx -s reload');
                    } else {
                      setProxyPath('/etc/traefik/dynamic/incuscenter.yml');
                      setReloadCmd('');
                    }
                  }}
                  className={`px-2.5 py-1 rounded font-semibold uppercase text-[11px] cursor-pointer ${
                    cfgFormat === fmt ? 'bg-slate-900 text-white' : 'bg-slate-100 text-slate-700 hover:bg-slate-200'
                  }`}
                >
                  {fmt}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={() => navigator.clipboard.writeText(generatedCfg)}
              className="px-2.5 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer"
            >
              Copy Config
            </button>
          </div>
          <pre className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] overflow-auto max-h-56">{generatedCfg}</pre>

          {isAdmin && (
            <div className="grid grid-cols-1 md:grid-cols-5 gap-2 items-end pt-2">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Proxy Host</label>
                <select value={proxyHostId} onChange={(e) => setProxyHostId(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white">
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>
                      {s.host.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Proxy Container</label>
                <select value={proxyInst} onChange={(e) => setProxyInst(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-mono">
                  <option value="">Select container...</option>
                  {(proxyHost?.instances || []).map((i) => (
                    <option key={i.name} value={i.name}>
                      {i.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Target File Path</label>
                <input value={proxyPath} onChange={(e) => setProxyPath(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Reload Command (opt)</label>
                <input value={reloadCmd} onChange={(e) => setReloadCmd(e.target.value)} className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <button
                type="button"
                disabled={!proxyInst}
                onClick={async () => {
                  setMsg('');
                  try {
                    const res = await api.deployHTTPRouteConfig({
                      format: cfgFormat,
                      proxy_host_id: proxyHostId || snapshots[0]?.host.id,
                      proxy_instance: proxyInst,
                      target_path: proxyPath.trim(),
                      reload_command: reloadCmd.trim(),
                    });
                    setMsg(`Deployed ${cfgFormat} config to ${proxyInst}:${res.path}.${res.reload_output ? ` (${res.reload_output})` : ''}`);
                  } catch (err) {
                    setMsg(err instanceof Error ? err.message : 'Deploy proxy config failed');
                  }
                }}
                className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-slate-800 hover:bg-slate-900 disabled:opacity-40 text-white font-semibold cursor-pointer"
              >
                <UploadCloud className="w-3.5 h-3.5" /> Push to Proxy
              </button>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};
