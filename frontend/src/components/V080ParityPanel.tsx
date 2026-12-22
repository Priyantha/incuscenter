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
  const [selectedHost, setSelectedHost] = useState(host);
  const [haTargetMember, setHaTargetMember] = useState('');
  const [haFencingConfirmed, setHaFencingConfirmed] = useState(false);
  const [haExecute, setHaExecute] = useState(false);
  const [maintTarget, setMaintTarget] = useState('');
  const [maintExecute, setMaintExecute] = useState(false);
  const [drsInstance, setDrsInstance] = useState('');
  const [drsExecute, setDrsExecute] = useState(false);
  const [autoOutput, setAutoOutput] = useState('');
  const [schedulers, setSchedulers] = useState<Array<{
    id: string; name: string; kind: string; host_id: string; interval_minutes: number;
    maintenance_window: string; max_failures: number; consecutive_failures: number;
    circuit_open: boolean; last_status: string; last_message: string;
  }>>([]);
  const [newSched, setNewSched] = useState({ name: '', kind: 'compute_drs', alias: '', interval_minutes: 60, maintenance_window: '02:00-05:00', max_failures: 3, fencing_confirmed: false });

  const resolveRootDriver = (snap: HostSnapshot | undefined, inst: NonNullable<HostSnapshot['instances']>[number]): string => {
    const rootPool = inst.expanded_devices?.root?.pool || inst.devices?.root?.pool || '';
    const pool = (snap?.storage_pools || []).find((p) => p.name === rootPool);
    return pool?.driver || 'unknown';
  };

  const load = async () => {
    try {
      const r = await reqJSON<{ folders: Array<{ id: string; name: string; location: string }> }>('/api/v1/inventory/folders');
      setFolders(r.folders || []);
      const s = await reqJSON<{ schedulers: typeof schedulers }>('/api/v1/ops/schedulers');
      setSchedulers(s.schedulers || []);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Load failed');
    }
  };
  useEffect(() => { void load(); }, []);

  return (
    <div className="space-y-4 text-sm">
      <p className="text-slate-600 dark:text-slate-300">
        HA restart, Maintenance migration, and Compute DRS default to dry-run planning (executed: false). Opt-in autonomous execution enforces shared storage, fencing confirmation, per-host locks, and cooldowns.
      </p>
      {err && <div className="text-red-700">{err}</div>}
      {msg && <div className="text-emerald-700">{msg}</div>}

      {canOperate && (
        <section className="rounded border border-slate-200 dark:border-slate-700 p-3 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="font-bold">Autonomous HA, Maintenance & Compute DRS (Opt-in)</h3>
            <select value={selectedHost} onChange={(e) => setSelectedHost(e.target.value)} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent text-xs">
              {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
            </select>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3 text-xs">
            <div className="rounded border border-slate-200 dark:border-slate-700 p-2.5 space-y-2">
              <div className="font-semibold">HA Restart (Shared Storage Only)</div>
              <input value={haTargetMember} onChange={(e) => setHaTargetMember(e.target.value)} placeholder="Target member (optional)" className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
              <label className="flex items-center gap-1.5">
                <input type="checkbox" checked={haFencingConfirmed} onChange={(e) => setHaFencingConfirmed(e.target.checked)} /> Fencing confirmed (Redfish/power-off)
              </label>
              <label className="flex items-center gap-1.5">
                <input type="checkbox" checked={haExecute} onChange={(e) => setHaExecute(e.target.checked)} /> Execute autonomously
              </label>
              <button
                className="w-full px-2.5 py-1 rounded bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900 cursor-pointer"
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    const snap = snapshots.find((s) => s.host.id === selectedHost);
                    const instances = (snap?.instances || []).map((i) => ({ name: i.name, driver: resolveRootDriver(snap, i), project: i.project || 'default' }));
                    const r = await reqJSON<Record<string, unknown>>('/api/v1/ops/ha/restart-plan', {
                      method: 'POST',
                      body: JSON.stringify({
                        failed_host_id: snap?.host.name || 'node1',
                        host_id: selectedHost,
                        target_member: haTargetMember.trim(),
                        execute: haExecute,
                        fencing_confirmed: haFencingConfirmed,
                        instances,
                      }),
                    });
                    setAutoOutput(JSON.stringify(r, null, 2));
                    setMsg(haExecute ? 'HA restart executed.' : 'HA restart plan computed (dry-run).');
                  } catch (ex) { setErr(ex instanceof Error ? ex.message : 'HA restart failed'); }
                }}
              >
                {haExecute ? 'Execute HA Restart' : 'Plan HA Restart'}
              </button>
            </div>

            <div className="rounded border border-slate-200 dark:border-slate-700 p-2.5 space-y-2">
              <div className="font-semibold">Maintenance Live Migration</div>
              <input value={maintTarget} onChange={(e) => setMaintTarget(e.target.value)} placeholder="Target cluster member" className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
              <label className="flex items-center gap-1.5">
                <input type="checkbox" checked={maintExecute} onChange={(e) => setMaintExecute(e.target.checked)} /> Execute live moves
              </label>
              <button
                className="w-full px-2.5 py-1 rounded bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900 cursor-pointer"
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    const snap = snapshots.find((s) => s.host.id === selectedHost);
                    const instances = (snap?.instances || []).filter((i) => i.status === 'Running').map((i) => ({ name: i.name, driver: resolveRootDriver(snap, i), project: i.project || 'default' }));
                    const r = await reqJSON<Record<string, unknown>>('/api/v1/ops/maintenance/plan', {
                      method: 'POST',
                      body: JSON.stringify({
                        host_id: selectedHost,
                        member: snap?.host.name || 'node1',
                        target_member: maintTarget.trim(),
                        execute: maintExecute,
                        instances,
                      }),
                    });
                    setAutoOutput(JSON.stringify(r, null, 2));
                    setMsg(maintExecute ? 'Maintenance migrations executed.' : 'Maintenance plan computed (dry-run).');
                  } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Maintenance plan failed'); }
                }}
              >
                {maintExecute ? 'Execute Maintenance Moves' : 'Plan Maintenance'}
              </button>
            </div>

            <div className="rounded border border-slate-200 dark:border-slate-700 p-2.5 space-y-2">
              <div className="font-semibold">Compute DRS (Cooldown-Gated)</div>
              <input value={drsInstance} onChange={(e) => setDrsInstance(e.target.value)} placeholder="Instance name to migrate" className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
              <label className="flex items-center gap-1.5">
                <input type="checkbox" checked={drsExecute} onChange={(e) => setDrsExecute(e.target.checked)} /> Execute 1 move (15m cooldown)
              </label>
              <button
                className="w-full px-2.5 py-1 rounded bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900 cursor-pointer"
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    const r = await reqJSON<Record<string, unknown>>('/api/v1/ops/compute-drs/tick', {
                      method: 'POST',
                      body: JSON.stringify({
                        host_id: selectedHost,
                        instance_name: drsInstance.trim(),
                        execute: drsExecute,
                        cooldown_sec: 900,
                      }),
                    });
                    setAutoOutput(JSON.stringify(r, null, 2));
                    setMsg(drsExecute ? 'Compute DRS move executed.' : 'Compute DRS tick evaluated (dry-run).');
                  } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Compute DRS failed'); }
                }}
              >
                {drsExecute ? 'Execute Compute DRS' : 'Evaluate Compute DRS'}
              </button>
            </div>
          </div>
          {autoOutput && <pre className="p-2 rounded bg-slate-950 text-emerald-300 text-[11px] max-h-40 overflow-auto">{autoOutput}</pre>}
        </section>
      )}

      {/* Opt-In Background Schedulers (Maintenance Windows & Circuit Breakers) */}
      <section className="rounded border border-slate-200 dark:border-slate-700 p-3 space-y-2.5 text-xs">
        <h3 className="font-bold">Opt-In Background Schedulers (Maintenance Windows & Circuit Breakers)</h3>
        {canOperate && (
          <div className="grid grid-cols-2 md:grid-cols-6 gap-2">
            <input placeholder="Schedule name" value={newSched.name} onChange={(e) => setNewSched({ ...newSched, name: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
            <select value={newSched.kind} onChange={(e) => setNewSched({ ...newSched, kind: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent">
              <option value="compute_drs">compute_drs</option>
              <option value="ha_restart">ha_restart</option>
              <option value="image_sync">image_sync</option>
            </select>
            <input placeholder="Window UTC (02:00-05:00)" value={newSched.maintenance_window} onChange={(e) => setNewSched({ ...newSched, maintenance_window: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent font-mono" />
            <input type="number" min={1} value={newSched.interval_minutes} onChange={(e) => setNewSched({ ...newSched, interval_minutes: Number(e.target.value) || 60 })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" title="Interval (minutes)" />
            <input placeholder="Image alias (for image_sync)" value={newSched.alias} onChange={(e) => setNewSched({ ...newSched, alias: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-600 bg-transparent" />
            <button
              disabled={!newSched.name || !selectedHost}
              onClick={async () => {
                setErr(''); setMsg('');
                try {
                  const targetIDs = snapshots.filter((s) => s.host.id !== selectedHost).map((s) => s.host.id);
                  await reqJSON('/api/v1/ops/schedulers', {
                    method: 'POST',
                    body: JSON.stringify({ ...newSched, host_id: selectedHost, target_host_ids: targetIDs }),
                  });
                  setNewSched({ ...newSched, name: '' });
                  setMsg('Background scheduler created.');
                  await load();
                } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Create failed'); }
              }}
              className="px-3 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
            >
              Add Schedule
            </button>
          </div>
        )}
        <div className="space-y-1">
          {schedulers.map((sc) => (
            <div key={sc.id} className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5 rounded bg-slate-50 dark:bg-slate-800">
              <span>
                <strong>{sc.name}</strong> · <span className="font-mono">{sc.kind}</span> · every {sc.interval_minutes}m
                {sc.maintenance_window ? ` · window ${sc.maintenance_window} UTC` : ' · always'}
                {' · '}status: <strong>{sc.circuit_open ? 'CIRCUIT OPEN' : sc.last_status}</strong>
                {sc.last_message ? ` (${sc.last_message})` : ''}
              </span>
              {canOperate && (
                <span className="space-x-1.5">
                  <button onClick={async () => {
                    setErr(''); setMsg('');
                    try {
                      const r = await reqJSON<{ status: string; message: string }>(`/api/v1/ops/schedulers/${encodeURIComponent(sc.id)}/run?force=true`, { method: 'POST' });
                      setMsg(`${sc.name}: ${r.status} — ${r.message}`);
                      await load();
                    } catch (ex) { setErr(ex instanceof Error ? ex.message : 'Run failed'); await load(); }
                  }} className="px-2 py-0.5 rounded bg-slate-800 text-white cursor-pointer">Run</button>
                  {sc.circuit_open && (
                    <button onClick={async () => {
                      await reqJSON(`/api/v1/ops/schedulers/${encodeURIComponent(sc.id)}/reset-circuit`, { method: 'POST' });
                      setMsg(`Circuit reset for ${sc.name}.`);
                      await load();
                    }} className="px-2 py-0.5 rounded bg-amber-600 text-white cursor-pointer">Reset Circuit</button>
                  )}
                  <button onClick={async () => {
                    await reqJSON(`/api/v1/ops/schedulers/${encodeURIComponent(sc.id)}`, { method: 'DELETE' });
                    await load();
                  }} className="px-2 py-0.5 rounded border border-red-300 text-red-700 cursor-pointer">Delete</button>
                </span>
              )}
            </div>
          ))}
          {schedulers.length === 0 && <div className="text-slate-400">No background schedulers configured.</div>}
        </div>
      </section>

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
        <p className="text-slate-500">Hours times the default rate card. Simple rate-card estimator.</p>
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
