import React, { useEffect, useState } from 'react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
}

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

export const V080ParityPanel: React.FC<Props> = ({ snapshots, userRole }) => {
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const host = snapshots[0]?.host.id || '';
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [folders, setFolders] = useState<Array<{ id: string; name: string; location: string }>>([]);
  const [folderName, setFolderName] = useState('');
  const [quote, setQuote] = useState('');

  const load = async () => {
    try {
      const r = await reqJSON<{ folders: Array<{ id: string; name: string; location: string }> }>('/api/v1/inventory/folders');
      setFolders(r.folders || []);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Load failed');
    }
  };
  useEffect(() => { void load(); }, []);

  return (
    <div className="space-y-4 text-sm">
      <p className="text-slate-600 dark:text-slate-300">
        v0.8 keeps the limits visible: folders are a grouping, HA restart is refused on local disks, L4 is the Incus OVN load balancer, and the L7 renderer is still not a proxy.
      </p>
      {err && <div className="text-red-700">{err}</div>}
      {msg && <div className="text-emerald-700">{msg}</div>}

      <section className="rounded border border-slate-200 dark:border-slate-700 p-3 space-y-2">
        <h3 className="font-bold">Inventory folders</h3>
        <ul className="text-slate-600">{folders.map((f) => <li key={f.id}>{f.name} {f.location && <span className="text-slate-400">· {f.location}</span>}</li>)}</ul>
        {canOperate && (
          <form className="flex gap-2" onSubmit={async (e) => {
            e.preventDefault(); setErr('');
            try {
              await reqJSON('/api/v1/inventory/folders', { method: 'POST', body: JSON.stringify({ name: folderName }) });
              setFolderName(''); setMsg('Folder created.'); await load();
            } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Create failed'); }
          }}>
            <input value={folderName} onChange={(e) => setFolderName(e.target.value)} placeholder="Folder name" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
            <button className="px-3 py-1 rounded bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900 cursor-pointer" type="submit">Add</button>
          </form>
        )}
      </section>

      <section className="rounded border border-slate-200 dark:border-slate-700 p-3 space-y-2">
        <h3 className="font-bold">Chargeback quote</h3>
        <p className="text-slate-500">Hours times the default rate card. Not a VCF cost engine.</p>
        {canOperate && (
          <button className="px-3 py-1 rounded border border-slate-300 dark:border-slate-600 cursor-pointer" onClick={async () => {
            setErr('');
            try {
              const r = await reqJSON<{ total_cents: number; currency: string; hours: number }>('/api/v1/ops/chargeback/quote', {
                method: 'POST', body: JSON.stringify({ vcpu: 2, memory_mb: 4096, disk_gb: 40, hours: 24 }),
              });
              setQuote(`${r.hours}h · ${(r.total_cents / 100).toFixed(2)} ${r.currency}`);
            } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Quote failed'); }
          }}>Quote 2 vCPU / 4 GiB / 40 GB for 24h</button>
        )}
        {quote && <div className="font-mono">{quote}</div>}
        <p className="text-slate-400">Host hint: {host || 'none selected'}</p>
      </section>
    </div>
  );
};
