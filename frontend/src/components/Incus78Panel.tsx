import React, { useEffect, useState } from 'react';
import { Cpu, Network, Wrench, FileSearch, Copy, Shield, Lock, RefreshCw, CheckCircle2, XCircle } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
}

interface Caps78Response {
  host_id: string;
  server_version: string;
  supported_count: number;
  total_extensions: number;
  extensions: Record<string, boolean>;
  incus_os_metrics?: Record<string, number> | null;
}

async function req78<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(opts?.headers || {}) },
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const Incus78Panel: React.FC<Props> = ({ snapshots, userRole }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [hostId, setHostId] = useState(snapshots[0]?.host.id || '');
  const [caps, setCaps] = useState<Caps78Response | null>(null);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  // Routed network form
  const [routedForm, setRoutedForm] = useState({ name: '', ipv4_subnets: '203.0.113.0/24', ipv6_subnets: '', parent: '', vlan: '', vrf: '', description: '' });

  // Repair form
  const [repairForm, setRepairForm] = useState({ project: 'default', instance: '', action: 'discard-bitmaps' });

  // File info & copy forms
  const [fileInfoForm, setFileInfoForm] = useState({ project: 'default', instance: '', path: '/etc/hosts' });
  const [fileInfoResult, setFileInfoResult] = useState<Record<string, unknown> | null>(null);
  const [fileCopyForm, setFileCopyForm] = useState({ source_instance: '', source_path: '/etc/hosts', target_host_id: '', target_instance: '', target_path: '/tmp/hosts.copy', mode: '0644' });

  // Loki multi-tenant form (admin)
  const [lokiForm, setLokiForm] = useState({ name: 'loki01', address: 'https://loki.example.com', tenant: 'incus', types: 'lifecycle,logging' });

  // Restricted project 7.8 options (admin)
  const [projForm, setProjForm] = useState({ project: '', restricted_migrations_servers: '', restricted_networks_peers: '', description: '' });

  // Volume File Info & Copy (#6, #7) + Image Upload with Alias Description (#14)
  const [volFileForm, setVolFileForm] = useState({ pool: 'default', volume: '', path: '/data/config', target_volume: '', target_path: '/data/config.bak' });
  const [volFileResult, setVolFileResult] = useState<Record<string, unknown> | null>(null);
  const [imgUploadForm, setImgUploadForm] = useState({ alias: '', alias_description: '', public: false });
  const [imgFile, setImgFile] = useState<File | null>(null);

  // Debug locks (admin)
  const [debugLocks, setDebugLocks] = useState('');

  const selectedSnap = snapshots.find((s) => s.host.id === hostId) || snapshots[0];
  const hostInstances = selectedSnap?.instances || [];

  const loadCaps = async (targetHostId: string) => {
    if (!targetHostId) return;
    setErr('');
    try {
      const res = await req78<Caps78Response>(`/api/v1/hosts/${encodeURIComponent(targetHostId)}/capabilities/7.8`);
      setCaps(res);
    } catch (e) {
      setCaps(null);
      setErr(e instanceof Error ? e.message : 'Failed to load Incus 7.8 capabilities');
    }
  };

  useEffect(() => {
    if (hostId) loadCaps(hostId);
  }, [hostId]);

  return (
    <div className="space-y-4">
      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
            <Cpu className="w-4 h-4 text-teal-600" /> Incus 7.8 Day-1 Capabilities & Controls
          </h3>
          <p className="text-xs text-slate-500 mt-0.5">
            Live extension detection, managed routed networks, low-level VM repair, file info/copy, multi-tenant Loki, restricted project options, and daemon lock diagnostics.
          </p>
        </div>
        <div className="flex items-center gap-2 text-xs">
          <select value={hostId} onChange={(e) => setHostId(e.target.value)} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
            {snapshots.map((s) => (
              <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
            ))}
          </select>
          <button onClick={() => loadCaps(hostId)} className="flex items-center gap-1 px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">
            <RefreshCw className="w-3.5 h-3.5" /> Refresh
          </button>
        </div>
      </div>

      {msg && <div className="text-xs bg-emerald-50 dark:bg-emerald-950/50 border border-emerald-200 dark:border-emerald-800 text-emerald-900 dark:text-emerald-200 px-3 py-2 rounded">{msg}</div>}
      {err && <div className="text-xs bg-red-50 dark:bg-red-950/50 border border-red-200 dark:border-red-800 text-red-900 dark:text-red-200 px-3 py-2 rounded">{err}</div>}

      {/* Capabilities Matrix */}
      {caps && (
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
          <div className="flex items-center justify-between">
            <span className="text-xs font-bold text-slate-800 dark:text-slate-200">
              Incus {caps.server_version || 'unknown'} — {caps.supported_count}/{caps.total_extensions} Incus 7.8 API extensions active
            </span>
            <span className={`px-2 py-0.5 rounded text-[11px] font-bold ${caps.supported_count === caps.total_extensions ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>
              {caps.supported_count === caps.total_extensions ? 'Incus 7.8 Ready' : 'Partial / Older Incus'}
            </span>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {Object.entries(caps.extensions).map(([ext, ok]) => (
              <span key={ext} className={`inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-mono border ${ok ? 'bg-emerald-50 dark:bg-emerald-950/30 border-emerald-200 dark:border-emerald-800 text-emerald-800 dark:text-emerald-200' : 'bg-slate-50 dark:bg-slate-800 border-slate-200 dark:border-slate-700 text-slate-500'}`}>
                {ok ? <CheckCircle2 className="w-3 h-3 text-emerald-600" /> : <XCircle className="w-3 h-3 text-slate-400" />}
                {ext}
              </span>
            ))}
          </div>
          {caps.incus_os_metrics && Object.keys(caps.incus_os_metrics).length > 0 && (
            <div className="border-t border-slate-200 dark:border-slate-800 pt-2">
              <div className="text-[11px] font-bold text-slate-600 dark:text-slate-300 mb-1">IncusOS Native Metrics (`incusos_*` from /1.0/metrics)</div>
              <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-[11px] font-mono">
                {Object.entries(caps.incus_os_metrics).slice(0, 12).map(([k, v]) => (
                  <div key={k} className="px-2 py-1 rounded bg-slate-50 dark:bg-slate-800 truncate" title={`${k} = ${v}`}>
                    {k}: <strong>{v}</strong>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        {/* Managed Routed Network */}
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5">
          <h4 className="text-xs font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
            <Network className="w-3.5 h-3.5 text-teal-600" /> Managed Routed Network (`network_type_routed`)
          </h4>
          {canOperate ? (
            <div className="grid grid-cols-2 gap-2 text-xs">
              <input placeholder="Name (e.g. routed0)" value={routedForm.name} onChange={(e) => setRoutedForm({ ...routedForm, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="Parent interface (optional)" value={routedForm.parent} onChange={(e) => setRoutedForm({ ...routedForm, parent: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="ipv4.subnets (e.g. 203.0.113.0/24)" value={routedForm.ipv4_subnets} onChange={(e) => setRoutedForm({ ...routedForm, ipv4_subnets: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="ipv6.subnets (optional)" value={routedForm.ipv6_subnets} onChange={(e) => setRoutedForm({ ...routedForm, ipv6_subnets: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="VLAN ID (optional)" value={routedForm.vlan} onChange={(e) => setRoutedForm({ ...routedForm, vlan: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <button
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    await req78(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/routed`, { method: 'POST', body: JSON.stringify(routedForm) });
                    setMsg(`Managed routed network "${routedForm.name}" created.`);
                    setRoutedForm({ ...routedForm, name: '' });
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Failed'); }
                }}
                className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer"
              >
                Create Routed Network
              </button>
            </div>
          ) : (
            <div className="text-xs text-slate-400">Operator role required.</div>
          )}
        </div>

        {/* Low-level VM Repair */}
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5">
          <h4 className="text-xs font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
            <Wrench className="w-3.5 h-3.5 text-amber-600" /> Low-Level Instance Repair (`discard-bitmaps`)
          </h4>
          {canOperate ? (
            <div className="grid grid-cols-3 gap-2 text-xs">
              <select value={repairForm.instance} onChange={(e) => setRepairForm({ ...repairForm, instance: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                <option value="">Select instance...</option>
                {hostInstances.map((i) => <option key={i.name} value={i.name}>{i.name} ({i.status})</option>)}
              </select>
              <select value={repairForm.action} onChange={(e) => setRepairForm({ ...repairForm, action: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                <option value="discard-bitmaps">discard-bitmaps</option>
                <option value="rebuild-config-volume">rebuild-config-volume</option>
                <option value="rebuild-nvram">rebuild-nvram</option>
              </select>
              <button
                disabled={!repairForm.instance}
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    await req78(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(repairForm.instance)}/repair`, {
                      method: 'POST',
                      body: JSON.stringify({ project: repairForm.project, action: repairForm.action }),
                    });
                    setMsg(`Repair "${repairForm.action}" completed on ${repairForm.instance}.`);
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Repair failed'); }
                }}
                className="px-3 py-1.5 rounded bg-amber-600 text-white font-semibold cursor-pointer disabled:opacity-40"
              >
                Run Repair
              </button>
            </div>
          ) : (
            <div className="text-xs text-slate-400">Operator role required.</div>
          )}
        </div>

        {/* File Info (HEAD) & Cross-Instance File Copy */}
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5">
          <h4 className="text-xs font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
            <FileSearch className="w-3.5 h-3.5 text-teal-600" /> Instance File Info (`HEAD`) & Cross-Instance Copy
          </h4>
          {canOperate ? (
            <div className="space-y-2.5 text-xs">
              <div className="grid grid-cols-3 gap-2">
                <select value={fileInfoForm.instance} onChange={(e) => setFileInfoForm({ ...fileInfoForm, instance: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="">Instance...</option>
                  {hostInstances.map((i) => <option key={i.name} value={i.name}>{i.name}</option>)}
                </select>
                <input value={fileInfoForm.path} onChange={(e) => setFileInfoForm({ ...fileInfoForm, path: e.target.value })} placeholder="/etc/hosts" className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <button
                  disabled={!fileInfoForm.instance}
                  onClick={async () => {
                    setErr('');
                    try {
                      const r = await req78<Record<string, unknown>>(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(fileInfoForm.instance)}/files/info?project=${encodeURIComponent(fileInfoForm.project)}&path=${encodeURIComponent(fileInfoForm.path)}`);
                      setFileInfoResult(r);
                    } catch (e) { setFileInfoResult(null); setErr(e instanceof Error ? e.message : 'File info failed'); }
                  }}
                  className="px-2.5 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
                >
                  Inspect File
                </button>
              </div>
              {fileInfoResult && (
                <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{JSON.stringify(fileInfoResult, null, 2)}</pre>
              )}
              <div className="border-t border-slate-200 dark:border-slate-800 pt-2 grid grid-cols-2 gap-2">
                <input placeholder="Source instance" value={fileCopyForm.source_instance} onChange={(e) => setFileCopyForm({ ...fileCopyForm, source_instance: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Source path (/etc/hosts)" value={fileCopyForm.source_path} onChange={(e) => setFileCopyForm({ ...fileCopyForm, source_path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <input placeholder="Target instance" value={fileCopyForm.target_instance} onChange={(e) => setFileCopyForm({ ...fileCopyForm, target_instance: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Target path (/tmp/hosts)" value={fileCopyForm.target_path} onChange={(e) => setFileCopyForm({ ...fileCopyForm, target_path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <button
                  disabled={!fileCopyForm.source_instance || !fileCopyForm.target_instance}
                  onClick={async () => {
                    setErr(''); setMsg('');
                    try {
                      const r = await req78<{ bytes: number }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(fileCopyForm.source_instance)}/files/copy`, {
                        method: 'POST',
                        body: JSON.stringify({
                          source_path: fileCopyForm.source_path,
                          target_host_id: fileCopyForm.target_host_id || hostId,
                          target_instance: fileCopyForm.target_instance,
                          target_path: fileCopyForm.target_path,
                          mode: fileCopyForm.mode,
                        }),
                      });
                      setMsg(`Copied ${r.bytes} bytes to ${fileCopyForm.target_instance}:${fileCopyForm.target_path}.`);
                    } catch (e) { setErr(e instanceof Error ? e.message : 'File copy failed'); }
                  }}
                  className="col-span-2 flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
                >
                  <Copy className="w-3.5 h-3.5" /> Copy File Between Instances
                </button>
              </div>
            </div>
          ) : (
            <div className="text-xs text-slate-400">Operator role required.</div>
          )}
        </div>

        {/* Admin: Multi-Tenant Loki, Restricted Project 7.8 & Debug Locks */}
        {isAdmin && (
          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3 text-xs">
            <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
              <Shield className="w-3.5 h-3.5 text-teal-600" /> Admin: Loki Tenant, Restricted Projects & Debug Locks
            </h4>
            <div className="grid grid-cols-3 gap-2">
              <input placeholder="Target name" value={lokiForm.name} onChange={(e) => setLokiForm({ ...lokiForm, name: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="Loki URL" value={lokiForm.address} onChange={(e) => setLokiForm({ ...lokiForm, address: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="Tenant ID (X-Scope-OrgID)" value={lokiForm.tenant} onChange={(e) => setLokiForm({ ...lokiForm, tenant: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <button
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    await req78(`/api/v1/hosts/${encodeURIComponent(hostId)}/logging/loki`, { method: 'POST', body: JSON.stringify(lokiForm) });
                    setMsg(`Loki target "${lokiForm.name}" configured with tenant "${lokiForm.tenant}".`);
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Loki config failed'); }
                }}
                className="col-span-3 px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer"
              >
                Save Multi-Tenant Loki Target
              </button>
            </div>

            <div className="border-t border-slate-200 dark:border-slate-800 pt-2 grid grid-cols-3 gap-2">
              <input placeholder="Project name" value={projForm.project} onChange={(e) => setProjForm({ ...projForm, project: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="restricted.migrations.servers" value={projForm.restricted_migrations_servers} onChange={(e) => setProjForm({ ...projForm, restricted_migrations_servers: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="restricted.networks.peers" value={projForm.restricted_networks_peers} onChange={(e) => setProjForm({ ...projForm, restricted_networks_peers: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <button
                disabled={!projForm.project}
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    await req78(`/api/v1/hosts/${encodeURIComponent(hostId)}/projects/${encodeURIComponent(projForm.project)}/restrictions-78`, {
                      method: 'PATCH',
                      body: JSON.stringify({
                        restricted_migrations_servers: projForm.restricted_migrations_servers,
                        restricted_networks_peers: projForm.restricted_networks_peers,
                        ...(projForm.description.trim() ? { description: projForm.description.trim() } : {}),
                      }),
                    });
                    setMsg(`Updated Incus 7.8 project restrictions on "${projForm.project}".`);
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Project update failed'); }
                }}
                className="col-span-3 px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
              >
                Apply Project 7.8 Restrictions
              </button>
            </div>

            <div className="border-t border-slate-200 dark:border-slate-800 pt-2 space-y-2">
              <button
                onClick={async () => {
                  setErr('');
                  try {
                    const r = await req78<{ locks: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/debug/locks`);
                    setDebugLocks(r.locks || '(no active locks)');
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Debug locks failed'); }
                }}
                className="flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 dark:border-slate-700 font-semibold cursor-pointer"
              >
                <Lock className="w-3.5 h-3.5" /> Inspect Daemon Locks (`/internal/debug/locks`)
              </button>
              {debugLocks && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] max-h-32 overflow-auto">{debugLocks}</pre>}
            </div>
          </div>
        )}

        {/* Custom Volume File Info & Copy (#6 & #7) */}
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
          <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
            <Copy className="w-3.5 h-3.5 text-teal-600" /> Custom Volume File Info & Copy (Incus 7.8)
          </h4>
          {canOperate ? (
            <div className="space-y-2">
              <div className="grid grid-cols-3 gap-2">
                <input placeholder="Pool (default)" value={volFileForm.pool} onChange={(e) => setVolFileForm({ ...volFileForm, pool: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Source volume" value={volFileForm.volume} onChange={(e) => setVolFileForm({ ...volFileForm, volume: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Source path" value={volFileForm.path} onChange={(e) => setVolFileForm({ ...volFileForm, path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <input placeholder="Target volume" value={volFileForm.target_volume} onChange={(e) => setVolFileForm({ ...volFileForm, target_volume: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Target path" value={volFileForm.target_path} onChange={(e) => setVolFileForm({ ...volFileForm, target_path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <div className="flex gap-1.5">
                  <button
                    disabled={!volFileForm.volume}
                    onClick={async () => {
                      setErr('');
                      try {
                        const r = await req78<Record<string, unknown>>(`/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(volFileForm.pool)}/volumes/custom/${encodeURIComponent(volFileForm.volume)}/files/info?path=${encodeURIComponent(volFileForm.path)}`);
                        setVolFileResult(r);
                      } catch (e) { setVolFileResult(null); setErr(e instanceof Error ? e.message : 'Volume file info failed'); }
                    }}
                    className="flex-1 px-2 py-1 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
                  >
                    Info
                  </button>
                  <button
                    disabled={!volFileForm.volume || !volFileForm.target_volume}
                    onClick={async () => {
                      setErr(''); setMsg('');
                      try {
                        const r = await req78<{ bytes: number }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(volFileForm.pool)}/volumes/custom/${encodeURIComponent(volFileForm.volume)}/files/copy`, {
                          method: 'POST',
                          body: JSON.stringify({
                            source_path: volFileForm.path,
                            target_pool: volFileForm.pool,
                            target_volume: volFileForm.target_volume,
                            target_path: volFileForm.target_path,
                          }),
                        });
                        setMsg(`Copied ${r.bytes} bytes to volume ${volFileForm.target_volume}:${volFileForm.target_path}.`);
                      } catch (e) { setErr(e instanceof Error ? e.message : 'Volume file copy failed'); }
                    }}
                    className="flex-1 px-2 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
                  >
                    Copy
                  </button>
                </div>
              </div>
              {volFileResult && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{JSON.stringify(volFileResult, null, 2)}</pre>}
            </div>
          ) : (
            <div className="text-slate-400">Operator role required.</div>
          )}
        </div>

        {/* Image Upload with Alias Description (#14) */}
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
          <h4 className="font-bold text-slate-900 dark:text-slate-100">Image Upload with Alias Description (`image_import_alias_description`)</h4>
          {canOperate ? (
            <div className="grid grid-cols-2 gap-2">
              <input placeholder="Alias name (e.g. ubuntu-gold)" value={imgUploadForm.alias} onChange={(e) => setImgUploadForm({ ...imgUploadForm, alias: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input placeholder="Alias description" value={imgUploadForm.alias_description} onChange={(e) => setImgUploadForm({ ...imgUploadForm, alias_description: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <input type="file" onChange={(e) => setImgFile(e.target.files?.[0] || null)} className="text-[11px]" />
              <button
                disabled={!imgFile}
                onClick={async () => {
                  if (!imgFile) return;
                  setErr(''); setMsg('');
                  try {
                    const q = new URLSearchParams();
                    if (imgUploadForm.alias) q.set('alias', imgUploadForm.alias);
                    if (imgUploadForm.alias_description) q.set('alias_description', imgUploadForm.alias_description);
                    if (imgUploadForm.public) q.set('public', 'true');
                    const res = await fetch(`/api/v1/hosts/${encodeURIComponent(hostId)}/images/upload?${q.toString()}`, {
                      method: 'POST',
                      credentials: 'include',
                      headers: { 'Content-Type': 'application/octet-stream' },
                      body: imgFile,
                    });
                    const d = await res.json().catch(() => ({}));
                    if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`);
                    setMsg(`Uploaded image with alias "${imgUploadForm.alias || '(none)'}" and description.`);
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Image upload failed'); }
                }}
                className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
              >
                Upload Image
              </button>
            </div>
          ) : (
            <div className="text-slate-400">Operator role required.</div>
          )}
        </div>
      </div>
    </div>
  );
};
