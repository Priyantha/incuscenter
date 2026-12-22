import React, { useEffect, useState } from 'react';
import { Cpu, Network, Wrench, FileSearch, Copy, Shield, Lock, RefreshCw, CheckCircle2, XCircle, Upload } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(opts?.headers || {}) },
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error((data as { error?: string }).error || `HTTP ${res.status}`);
  return data as T;
}

interface CapsResponse {
  host_id: string;
  server_version: string;
  supported_count: number;
  total_extensions: number;
  extensions: Record<string, boolean>;
  incus_os_metrics?: Record<string, number> | null;
}

/** Rendered inside HostDetail -> Summary tab */
export const HostCapabilitiesAndAdminSection: React.FC<{ hostId: string; userRole: Role }> = ({ hostId, userRole }) => {
  const isAdmin = userRole === 'admin';
  const [caps, setCaps] = useState<CapsResponse | null>(null);
  const [lokiForm, setLokiForm] = useState({ name: 'loki01', address: 'https://loki.example.com', tenant: 'incus', types: 'lifecycle,logging' });
  const [debugLocks, setDebugLocks] = useState('');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const loadCaps = async () => {
    setErr('');
    try {
      const r = await reqJSON<CapsResponse>(`/api/v1/hosts/${encodeURIComponent(hostId)}/capabilities/7.8`);
      setCaps(r);
    } catch (e) {
      setCaps(null);
      setErr(e instanceof Error ? e.message : 'Failed to load host capabilities');
    }
  };

  useEffect(() => {
    void loadCaps();
  }, [hostId]);

  return (
    <div className="space-y-4">
      {msg && <div className="text-xs bg-emerald-50 border border-emerald-200 text-emerald-900 px-3 py-2 rounded">{msg}</div>}
      {err && <div className="text-xs bg-red-50 border border-red-200 text-red-900 px-3 py-2 rounded">{err}</div>}

      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
        <div className="flex items-center justify-between gap-2">
          <h4 className="text-xs font-bold text-slate-800 dark:text-slate-200 flex items-center gap-1.5">
            <Cpu className="w-3.5 h-3.5 text-teal-600" />
            Host API Capabilities {caps ? `— Incus ${caps.server_version || 'unknown'} (${caps.supported_count}/${caps.total_extensions} extensions)` : ''}
          </h4>
          <button onClick={() => void loadCaps()} className="inline-flex items-center gap-1 px-2 py-1 text-xs rounded border border-slate-300 dark:border-slate-700 cursor-pointer">
            <RefreshCw className="w-3 h-3" /> Refresh
          </button>
        </div>
        {caps && (
          <>
            <div className="flex flex-wrap gap-1.5">
              {Object.entries(caps.extensions).map(([ext, ok]) => (
                <span key={ext} className={`inline-flex items-center gap-1 px-2 py-0.5 rounded text-[11px] font-mono border ${ok ? 'bg-emerald-50 border-emerald-200 text-emerald-800' : 'bg-slate-50 border-slate-200 text-slate-500'}`}>
                  {ok ? <CheckCircle2 className="w-3 h-3 text-emerald-600" /> : <XCircle className="w-3 h-3 text-slate-400" />}
                  {ext}
                </span>
              ))}
            </div>
            {caps.incus_os_metrics && Object.keys(caps.incus_os_metrics).length > 0 && (
              <div className="border-t border-slate-200 dark:border-slate-800 pt-2">
                <div className="text-[11px] font-bold text-slate-600 mb-1">IncusOS Native Metrics (`incusos_*`)</div>
                <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-[11px] font-mono">
                  {Object.entries(caps.incus_os_metrics).slice(0, 12).map(([k, v]) => (
                    <div key={k} className="px-2 py-1 rounded bg-slate-50 dark:bg-slate-800 truncate" title={`${k} = ${v}`}>
                      {k}: <strong>{v}</strong>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </>
        )}
      </div>

      {isAdmin && (
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3 text-xs">
          <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
            <Shield className="w-3.5 h-3.5 text-teal-600" /> Multi-Tenant Loki Logging & Daemon Diagnostics
          </h4>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
            <input placeholder="Target name" value={lokiForm.name} onChange={(e) => setLokiForm({ ...lokiForm, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
            <input placeholder="Loki URL" value={lokiForm.address} onChange={(e) => setLokiForm({ ...lokiForm, address: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
            <input placeholder="Tenant ID (X-Scope-OrgID)" value={lokiForm.tenant} onChange={(e) => setLokiForm({ ...lokiForm, tenant: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
            <button
              onClick={async () => {
                setErr(''); setMsg('');
                try {
                  await reqJSON(`/api/v1/hosts/${encodeURIComponent(hostId)}/logging/loki`, { method: 'POST', body: JSON.stringify(lokiForm) });
                  setMsg(`Saved Loki target "${lokiForm.name}" with tenant "${lokiForm.tenant}".`);
                } catch (e) { setErr(e instanceof Error ? e.message : 'Loki config failed'); }
              }}
              className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer"
            >
              Save Loki Target
            </button>
          </div>
          <div className="border-t border-slate-200 dark:border-slate-800 pt-2.5 space-y-2">
            <button
              onClick={async () => {
                setErr('');
                try {
                  const r = await reqJSON<{ locks: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/debug/locks`);
                  setDebugLocks(r.locks || '(no active locks)');
                } catch (e) { setErr(e instanceof Error ? e.message : 'Debug locks failed'); }
              }}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 dark:border-slate-700 font-semibold cursor-pointer"
            >
              <Lock className="w-3.5 h-3.5" /> Inspect Daemon Locks (`/internal/debug/locks`)
            </button>
            {debugLocks && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] max-h-32 overflow-auto">{debugLocks}</pre>}
          </div>
        </div>
      )}
    </div>
  );
};

/** Rendered inside HostDetail -> Networks tab */
export const HostRoutedNetworkSection: React.FC<{ hostId: string; canOperate: boolean; onCreated: () => void }> = ({ hostId, canOperate, onCreated }) => {
  const [form, setForm] = useState({ name: '', ipv4_subnets: '203.0.113.0/24', ipv6_subnets: '', parent: '', vlan: '', description: '' });
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (!canOperate) return null;
  return (
    <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
      <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
        <Network className="w-3.5 h-3.5 text-teal-600" /> Create Managed Routed Network (Standalone & Cluster-Wide)
      </h4>
      {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
      {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
      <div className="grid grid-cols-2 md:grid-cols-6 gap-2">
        <input placeholder="Name (e.g. routed0)" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="ipv4.subnets" value={form.ipv4_subnets} onChange={(e) => setForm({ ...form, ipv4_subnets: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <input placeholder="ipv6.subnets (opt)" value={form.ipv6_subnets} onChange={(e) => setForm({ ...form, ipv6_subnets: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <input placeholder="Parent NIC (opt)" value={form.parent} onChange={(e) => setForm({ ...form, parent: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="VLAN ID (opt)" value={form.vlan} onChange={(e) => setForm({ ...form, vlan: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <button
          disabled={!form.name}
          onClick={async () => {
            setErr(''); setMsg('');
            try {
              await reqJSON(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/routed`, { method: 'POST', body: JSON.stringify(form) });
              setMsg(`Managed routed network "${form.name}" created.`);
              setForm({ ...form, name: '' });
              onCreated();
            } catch (e) { setErr(e instanceof Error ? e.message : 'Failed'); }
          }}
          className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
        >
          Create Routed
        </button>
      </div>
    </div>
  );
};

/** Rendered inside HostDetail -> Storage tab */
export const HostVolumeFileToolsSection: React.FC<{ hostId: string; defaultPool: string; canOperate: boolean }> = ({ hostId, defaultPool, canOperate }) => {
  const [form, setForm] = useState({ pool: defaultPool || 'default', volume: '', path: '/data/config', target_volume: '', target_path: '/data/config.bak', recursive: false, preserve_symlinks: true });
  const [infoRes, setInfoRes] = useState<Record<string, unknown> | null>(null);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (!canOperate) return null;
  return (
    <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
      <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
        <Copy className="w-3.5 h-3.5 text-teal-600" /> Custom Volume File Inspector & Recursive Copy
      </h4>
      {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
      {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
      <div className="grid grid-cols-2 md:grid-cols-6 gap-2">
        <input placeholder="Pool" value={form.pool} onChange={(e) => setForm({ ...form, pool: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="Source volume" value={form.volume} onChange={(e) => setForm({ ...form, volume: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="Source path" value={form.path} onChange={(e) => setForm({ ...form, path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <input placeholder="Target volume" value={form.target_volume} onChange={(e) => setForm({ ...form, target_volume: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="Target path" value={form.target_path} onChange={(e) => setForm({ ...form, target_path: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <div className="flex gap-1.5">
          <button
            disabled={!form.volume}
            onClick={async () => {
              setErr('');
              try {
                const r = await reqJSON<Record<string, unknown>>(`/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(form.pool)}/volumes/custom/${encodeURIComponent(form.volume)}/files/info?path=${encodeURIComponent(form.path)}`);
                setInfoRes(r);
              } catch (e) { setInfoRes(null); setErr(e instanceof Error ? e.message : 'File info failed'); }
            }}
            className="flex-1 px-2 py-1 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
          >
            Info
          </button>
          <button
            disabled={!form.volume || !form.target_volume}
            onClick={async () => {
              setErr(''); setMsg('');
              try {
                const r = await reqJSON<{ bytes: number; entries?: number; recursive?: boolean }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(form.pool)}/volumes/custom/${encodeURIComponent(form.volume)}/files/copy`, {
                  method: 'POST',
                  body: JSON.stringify({
                    source_path: form.path, target_pool: form.pool, target_volume: form.target_volume, target_path: form.target_path,
                    recursive: form.recursive, preserve_symlinks: form.preserve_symlinks,
                  }),
                });
                setMsg(r.recursive
                  ? `Copied ${r.entries || 0} entries (${r.bytes} bytes) recursively to ${form.target_volume}:${form.target_path}.`
                  : `Copied ${r.bytes} bytes to ${form.target_volume}:${form.target_path}.`);
              } catch (e) { setErr(e instanceof Error ? e.message : 'Volume copy failed'); }
            }}
            className="flex-1 px-2 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
          >
            Copy
          </button>
        </div>
      </div>
      <div className="flex items-center gap-4 text-[11px] text-slate-600">
        <label className="flex items-center gap-1.5"><input type="checkbox" checked={form.recursive} onChange={(e) => setForm({ ...form, recursive: e.target.checked })} /> Recursive (-r)</label>
        <label className="flex items-center gap-1.5"><input type="checkbox" checked={form.preserve_symlinks} onChange={(e) => setForm({ ...form, preserve_symlinks: e.target.checked })} /> Preserve symlinks</label>
      </div>
      {infoRes && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{JSON.stringify(infoRes, null, 2)}</pre>}
    </div>
  );
};

/** Rendered inside HostDetail -> Images tab */
export const HostImageLibrarySyncSection: React.FC<{ hostId: string; allSnapshots: HostSnapshot[]; canOperate: boolean; onUploaded: () => void }> = ({ hostId, allSnapshots, canOperate, onUploaded }) => {
  const [uploadForm, setUploadForm] = useState({ alias: '', alias_description: '', public: false });
  const [imgFile, setImgFile] = useState<File | null>(null);
  const [syncForm, setSyncForm] = useState({ alias: '', fingerprint: '', target_host_ids: [] as string[], public: false });
  const [drift, setDrift] = useState<Array<{ alias: string; fingerprint: string; hosts: Array<{ host_id: string; host_name: string; status: string }> }>>([]);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (!canOperate) return null;
  return (
    <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5">
        <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
          <Upload className="w-3.5 h-3.5 text-teal-600" /> Upload Image with Alias Description
        </h4>
        {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
        {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
        <div className="grid grid-cols-2 gap-2">
          <input placeholder="Alias (e.g. ubuntu-gold)" value={uploadForm.alias} onChange={(e) => setUploadForm({ ...uploadForm, alias: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
          <input placeholder="Alias description" value={uploadForm.alias_description} onChange={(e) => setUploadForm({ ...uploadForm, alias_description: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
          <input type="file" onChange={(e) => setImgFile(e.target.files?.[0] || null)} className="text-[11px]" />
          <button
            disabled={!imgFile}
            onClick={async () => {
              if (!imgFile) return;
              setErr(''); setMsg('');
              try {
                const q = new URLSearchParams();
                if (uploadForm.alias) q.set('alias', uploadForm.alias);
                if (uploadForm.alias_description) q.set('alias_description', uploadForm.alias_description);
                if (uploadForm.public) q.set('public', 'true');
                const res = await fetch(`/api/v1/hosts/${encodeURIComponent(hostId)}/images/upload?${q.toString()}`, {
                  method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/octet-stream' }, body: imgFile,
                });
                const d = await res.json().catch(() => ({}));
                if (!res.ok) throw new Error(d.error || `HTTP ${res.status}`);
                setMsg(`Uploaded image with alias "${uploadForm.alias || '(none)'}".`);
                onUploaded();
              } catch (e) { setErr(e instanceof Error ? e.message : 'Upload failed'); }
            }}
            className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
          >
            Upload Image
          </button>
        </div>
      </div>

      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5">
        <h4 className="font-bold text-slate-900 dark:text-slate-100">Content Library Multi-Host Sync & Drift</h4>
        <div className="grid grid-cols-2 gap-2">
          <input placeholder="Registered alias (e.g. ubuntu-gold)" value={syncForm.alias} onChange={(e) => setSyncForm({ ...syncForm, alias: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
          <input placeholder="Fingerprint (optional)" value={syncForm.fingerprint} onChange={(e) => setSyncForm({ ...syncForm, fingerprint: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        </div>
        <div className="flex flex-wrap gap-2">
          {allSnapshots.filter((s) => s.host.id !== hostId).map((s) => (
            <label key={s.host.id} className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-slate-300 dark:border-slate-700 text-[11px]">
              <input
                type="checkbox"
                checked={syncForm.target_host_ids.includes(s.host.id)}
                onChange={(e) => {
                  const next = e.target.checked
                    ? [...syncForm.target_host_ids, s.host.id]
                    : syncForm.target_host_ids.filter((id) => id !== s.host.id);
                  setSyncForm({ ...syncForm, target_host_ids: next });
                }}
              />
              {s.host.name}
            </label>
          ))}
        </div>
        <div className="flex flex-wrap gap-2">
          <button
            disabled={(!syncForm.alias && !syncForm.fingerprint) || syncForm.target_host_ids.length === 0}
            onClick={async () => {
              setErr(''); setMsg('');
              try {
                const r = await reqJSON<{ bytes: number; results: Array<{ host_id: string }> }>('/api/v1/images/library/sync', {
                  method: 'POST',
                  body: JSON.stringify({
                    alias: syncForm.alias.trim(), fingerprint: syncForm.fingerprint.trim(),
                    source_host_id: hostId, target_host_ids: syncForm.target_host_ids, public: syncForm.public,
                  }),
                });
                setMsg(`Synced golden image (${r.bytes} bytes) to ${r.results.length} host(s).`);
              } catch (e) { setErr(e instanceof Error ? e.message : 'Sync failed'); }
            }}
            className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
          >
            Sync to Selected Hosts
          </button>
          <button
            onClick={async () => {
              setErr('');
              try {
                const r = await reqJSON<{ aliases: typeof drift }>('/api/v1/images/library/status');
                setDrift(r.aliases || []);
              } catch (e) { setErr(e instanceof Error ? e.message : 'Drift check failed'); }
            }}
            className="px-3 py-1.5 rounded border border-slate-300 dark:border-slate-700 font-semibold cursor-pointer"
          >
            Check Sync Drift
          </button>
        </div>
        {drift.length > 0 && (
          <div className="space-y-1 text-[11px]">
            {drift.map((a) => (
              <div key={a.alias} className="px-2 py-1 rounded bg-slate-50 dark:bg-slate-800 flex flex-wrap items-center gap-2">
                <strong className="font-mono">{a.alias}</strong>
                {(a.hosts || []).map((h) => (
                  <span key={h.host_id} className={`px-1.5 py-0.5 rounded font-mono ${h.status === 'synced' ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>
                    {h.host_name}: {h.status}
                  </span>
                ))}
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};

/** Rendered inside HostDetail -> Projects tab */
export const HostProjectRestrictionsSection: React.FC<{ hostId: string; userRole: Role }> = ({ hostId, userRole }) => {
  const [form, setForm] = useState({ project: '', restricted_migrations_servers: '', restricted_networks_peers: '' });
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (userRole !== 'admin') return null;
  return (
    <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
      <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
        <Shield className="w-3.5 h-3.5 text-teal-600" /> Project Migration & Network Peering Restrictions (`PATCH`)
      </h4>
      {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
      {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
      <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
        <input placeholder="Project name" value={form.project} onChange={(e) => setForm({ ...form, project: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="restricted.migrations.servers" value={form.restricted_migrations_servers} onChange={(e) => setForm({ ...form, restricted_migrations_servers: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <input placeholder="restricted.networks.peers" value={form.restricted_networks_peers} onChange={(e) => setForm({ ...form, restricted_networks_peers: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <button
          disabled={!form.project}
          onClick={async () => {
            setErr(''); setMsg('');
            try {
              await reqJSON(`/api/v1/hosts/${encodeURIComponent(hostId)}/projects/${encodeURIComponent(form.project)}/restrictions-78`, {
                method: 'PATCH',
                body: JSON.stringify({
                  restricted_migrations_servers: form.restricted_migrations_servers,
                  restricted_networks_peers: form.restricted_networks_peers,
                }),
              });
              setMsg(`Updated project restrictions on "${form.project}" (existing keys preserved).`);
            } catch (e) { setErr(e instanceof Error ? e.message : 'Update failed'); }
          }}
          className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
        >
          Apply Restrictions
        </button>
      </div>
    </div>
  );
};

/** Rendered inside InstanceDetail -> Files tab */
export const InstanceFileTransferSection: React.FC<{ hostId: string; project: string; instanceName: string; canOperate: boolean }> = ({ hostId, project, instanceName, canOperate }) => {
  const [infoPath, setInfoPath] = useState('/etc/hosts');
  const [infoRes, setInfoRes] = useState<Record<string, unknown> | null>(null);
  const [copyForm, setCopyForm] = useState({ source_path: '/etc/hosts', target_instance: '', target_path: '/tmp/hosts.copy', recursive: false, preserve_symlinks: true });
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (!canOperate) return null;
  return (
    <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3 text-xs mt-4">
      <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
        <FileSearch className="w-3.5 h-3.5 text-teal-600" /> File Metadata (`HEAD`) & Cross-Instance Recursive Copy
      </h4>
      {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
      {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
      <div className="flex gap-2">
        <input value={infoPath} onChange={(e) => setInfoPath(e.target.value)} placeholder="/etc/hosts" className="flex-1 px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <button
          onClick={async () => {
            setErr('');
            try {
              const r = await reqJSON<Record<string, unknown>>(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/files/info?project=${encodeURIComponent(project)}&path=${encodeURIComponent(infoPath)}`);
              setInfoRes(r);
            } catch (e) { setInfoRes(null); setErr(e instanceof Error ? e.message : 'File info failed'); }
          }}
          className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer"
        >
          Inspect Metadata
        </button>
      </div>
      {infoRes && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{JSON.stringify(infoRes, null, 2)}</pre>}
      <div className="border-t border-slate-200 dark:border-slate-800 pt-2.5 grid grid-cols-1 md:grid-cols-4 gap-2">
        <input placeholder="Source path" value={copyForm.source_path} onChange={(e) => setCopyForm({ ...copyForm, source_path: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <input placeholder="Target instance" value={copyForm.target_instance} onChange={(e) => setCopyForm({ ...copyForm, target_instance: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
        <input placeholder="Target path" value={copyForm.target_path} onChange={(e) => setCopyForm({ ...copyForm, target_path: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
        <button
          disabled={!copyForm.target_instance}
          onClick={async () => {
            setErr(''); setMsg('');
            try {
              const r = await reqJSON<{ bytes: number; entries?: number; recursive?: boolean }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/files/copy`, {
                method: 'POST',
                body: JSON.stringify({
                  source_project: project, source_path: copyForm.source_path,
                  target_host_id: hostId, target_project: project, target_instance: copyForm.target_instance, target_path: copyForm.target_path,
                  recursive: copyForm.recursive, preserve_symlinks: copyForm.preserve_symlinks,
                }),
              });
              setMsg(r.recursive
                ? `Copied ${r.entries || 0} entries (${r.bytes} bytes) recursively to ${copyForm.target_instance}:${copyForm.target_path}.`
                : `Copied ${r.bytes} bytes to ${copyForm.target_instance}:${copyForm.target_path}.`);
            } catch (e) { setErr(e instanceof Error ? e.message : 'Copy failed'); }
          }}
          className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
        >
          <Copy className="w-3.5 h-3.5" /> Copy to Instance
        </button>
      </div>
      <div className="flex items-center gap-4 text-[11px] text-slate-600">
        <label className="flex items-center gap-1.5"><input type="checkbox" checked={copyForm.recursive} onChange={(e) => setCopyForm({ ...copyForm, recursive: e.target.checked })} /> Recursive (-r)</label>
        <label className="flex items-center gap-1.5"><input type="checkbox" checked={copyForm.preserve_symlinks} onChange={(e) => setCopyForm({ ...copyForm, preserve_symlinks: e.target.checked })} /> Preserve symlinks</label>
      </div>
    </div>
  );
};

/** Rendered inside InstanceDetail -> Configure tab */
export const InstanceRepairSection: React.FC<{ hostId: string; project: string; instanceName: string; canOperate: boolean }> = ({ hostId, project, instanceName, canOperate }) => {
  const [action, setAction] = useState('discard-bitmaps');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  if (!canOperate) return null;
  return (
    <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2.5 text-xs">
      <h4 className="font-bold text-slate-900 dark:text-slate-100 flex items-center gap-1.5">
        <Wrench className="w-3.5 h-3.5 text-amber-600" /> Low-Level Instance Repair
      </h4>
      {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-2.5 py-1.5 rounded">{msg}</div>}
      {err && <div className="bg-red-50 border border-red-200 text-red-900 px-2.5 py-1.5 rounded">{err}</div>}
      <div className="flex flex-wrap gap-2">
        <select value={action} onChange={(e) => setAction(e.target.value)} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
          <option value="discard-bitmaps">discard-bitmaps (clear QEMU dirty bitmaps)</option>
          <option value="rebuild-config-volume">rebuild-config-volume</option>
          <option value="rebuild-nvram">rebuild-nvram</option>
        </select>
        <button
          onClick={async () => {
            setErr(''); setMsg('');
            try {
              await reqJSON(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/repair`, {
                method: 'POST',
                body: JSON.stringify({ project, action }),
              });
              setMsg(`Repair "${action}" completed on ${instanceName}.`);
            } catch (e) { setErr(e instanceof Error ? e.message : 'Repair failed'); }
          }}
          className="px-3 py-1.5 rounded bg-amber-600 text-white font-semibold cursor-pointer"
        >
          Run Repair
        </button>
      </div>
    </div>
  );
};
