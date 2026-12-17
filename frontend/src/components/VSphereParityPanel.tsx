import React, { useEffect, useState } from 'react';
import { ShieldCheck, Sliders, GitCompare, Plus, Trash2, CheckCircle2, AlertTriangle, Play } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    ...opts,
  });
  const text = await res.text();
  let data: any = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: text };
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const VSphereParityPanel: React.FC<Props> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [notice, setNotice] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  // 1. Native Incus cluster.rebalance.* & Live DRS
  const [rebHostId, setRebHostId] = useState(snapshots[0]?.host.id || '');
  const [rebCfg, setRebCfg] = useState({ interval: '0', threshold: '20', batch: '1', cooldown: '6H' });
  const [drsMode, setDrsMode] = useState<'auto' | 'live' | 'cold'>('auto');
  const [drsOut, setDrsOut] = useState<any | null>(null);

  // 2. N+1 HA Admission Control
  const [admission, setAdmission] = useState<any | null>(null);
  const [admCfg, setAdmCfg] = useState({
    reserved_host_failures: 1,
    cpu_reserve_pct: 15,
    ram_reserve_pct: 15,
    enforce_on_create: false,
    enforce_on_evacuate: true,
  });

  // 3. Affinity / Anti-Affinity Rules
  const [rules, setRules] = useState<any[]>([]);
  const [ruleName, setRuleName] = useState('');
  const [ruleKind, setRuleKind] = useState<'vm_anti_affinity' | 'vm_affinity' | 'host_affinity' | 'host_anti_affinity'>('vm_anti_affinity');
  const [ruleInstances, setRuleInstances] = useState('');
  const [ruleHosts, setRuleHosts] = useState<string[]>([]);
  const [ruleEnforced, setRuleEnforced] = useState(true);

  const flash = (ok: boolean, text: string) => setNotice({ ok, text });

  const loadAll = async () => {
    try {
      const [aRes, rRes] = await Promise.all([
        reqJSON<any>('/api/v1/ha/admission-control'),
        reqJSON<{ rules: any[] }>('/api/v1/ops/placement-affinity'),
      ]);
      setAdmission(aRes);
      if (aRes.config) setAdmCfg(aRes.config);
      setRules(rRes.rules || []);
      if (rebHostId) {
        const cRes = await reqJSON<any>(`/api/v1/hosts/${encodeURIComponent(rebHostId)}/cluster/rebalance-config`);
        if (cRes.rebalance) {
          setRebCfg({
            interval: cRes.rebalance['cluster.rebalance.interval'] || '0',
            threshold: cRes.rebalance['cluster.rebalance.threshold'] || '20',
            batch: cRes.rebalance['cluster.rebalance.batch'] || '1',
            cooldown: cRes.rebalance['cluster.rebalance.cooldown'] || '10m',
          });
        }
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadAll();
  }, [rebHostId]);

  return (
    <div className="space-y-4">
      {notice && (
        <div className={`p-3 rounded-lg border text-xs flex items-center gap-2 ${notice.ok ? 'bg-emerald-50 border-emerald-200 text-emerald-800' : 'bg-rose-50 border-rose-200 text-rose-800'}`}>
          {notice.ok ? <CheckCircle2 className="w-4 h-4 shrink-0" /> : <AlertTriangle className="w-4 h-4 shrink-0" />}
          <span>{notice.text}</span>
        </div>
      )}

      {/* 1. NATIVE INCUS LIVE DRS & REBALANCE */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Sliders className="w-4 h-4 text-teal-600" /> Native Incus Cluster Rebalance (cluster.rebalance.*)
          </h3>
          <p className="text-xs text-slate-500">
            Configure Incus&apos;s built-in automatic live cluster rebalancing daemon directly on the cluster (/1.0 config).
          </p>
          <select value={rebHostId} onChange={(e) => setRebHostId(e.target.value)} className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs">
            {snapshots.map((s) => (
              <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
            ))}
          </select>
          <div className="grid grid-cols-2 gap-2 text-xs">
            <div>
              <label className="text-[11px] text-slate-500">Interval (minutes, 0=off)</label>
              <input value={rebCfg.interval} onChange={(e) => setRebCfg({ ...rebCfg, interval: e.target.value })} className="w-full border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
            </div>
            <div>
              <label className="text-[11px] text-slate-500">Imbalance Threshold (%)</label>
              <input value={rebCfg.threshold} onChange={(e) => setRebCfg({ ...rebCfg, threshold: e.target.value })} className="w-full border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
            </div>
            <div>
              <label className="text-[11px] text-slate-500">Batch Size</label>
              <input value={rebCfg.batch} onChange={(e) => setRebCfg({ ...rebCfg, batch: e.target.value })} className="w-full border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
            </div>
            <div>
              <label className="text-[11px] text-slate-500">Cooldown (e.g. 6H or 5M)</label>
              <input value={rebCfg.cooldown} onChange={(e) => setRebCfg({ ...rebCfg, cooldown: e.target.value })} className="w-full border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
            </div>
          </div>
          {isAdmin && (
            <button
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  await reqJSON(`/api/v1/hosts/${encodeURIComponent(rebHostId)}/cluster/rebalance-config`, {
                    method: 'PUT',
                    body: JSON.stringify(rebCfg),
                  });
                  flash(true, 'Updated native Incus cluster.rebalance.* configuration.');
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
            >
              Save Cluster Rebalance Config
            </button>
          )}
        </div>

        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <GitCompare className="w-4 h-4 text-teal-600" /> Policy-Aware DRS Rebalance (Live / Auto / Cold)
          </h3>
          <p className="text-xs text-slate-500">
            Consults Affinity &amp; Anti-Affinity rules before picking a move. Dry-Run and Execute always select the exact same workload and mode.
          </p>
          <select value={drsMode} onChange={(e) => setDrsMode(e.target.value as any)} className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs">
            <option value="auto">Auto (Live for stateful VMs, Cold otherwise)</option>
            <option value="live">Live Only (Stateful VMs only — zero downtime)</option>
            <option value="cold">Cold Migration (Explicit brief stop)</option>
          </select>
          <div className="flex gap-2">
            <button
              disabled={busy || !canOperate}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await reqJSON<any>('/api/v1/ops/drs/rebalance', { method: 'POST', body: JSON.stringify({ dry_run: true, mode: drsMode }) });
                  setDrsOut(res);
                  flash(true, `DRS dry-run (${drsMode}): ${res.proposals?.length || 0} proposal(s), ${res.skipped?.length || 0} skipped by policy.`);
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-semibold"
            >
              Simulate (Dry Run)
            </button>
            <button
              disabled={busy || !canOperate}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await reqJSON<any>('/api/v1/ops/drs/rebalance', { method: 'POST', body: JSON.stringify({ dry_run: false, mode: drsMode }) });
                  setDrsOut(res);
                  flash(true, `Executed ${res.proposals?.length || 0} DRS move(s) in ${drsMode} mode.`);
                  onRefreshTasks();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
            >
              <Play className="w-3.5 h-3.5 inline mr-1" />Execute Rebalance
            </button>
          </div>
          {drsOut && (
            <pre className="bg-slate-900 text-slate-100 rounded p-2.5 text-[11px] overflow-x-auto max-h-40">{JSON.stringify(drsOut, null, 2)}</pre>
          )}
        </div>
      </div>

      {/* 2. N+1 HA ADMISSION CONTROL SIMULATION */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <ShieldCheck className="w-4 h-4 text-teal-600" /> N+1 HA Admission Control &amp; Host Failure Simulation
            </h3>
            <p className="text-xs text-slate-500">
              Simulates losing each online host and verifies whether surviving peers have enough reserve vCPU &amp; RAM to absorb all running workloads.
            </p>
          </div>
          {admission && (
            <span className={`px-2.5 py-1 rounded text-xs font-bold ${admission.compliant ? 'bg-emerald-100 text-emerald-800' : 'bg-rose-100 text-rose-800'}`}>
              {admission.compliant ? 'N+1 COMPLIANT' : 'N+1 VIOLATION'} · Worst-case: {admission.worst_case_host || 'N/A'}
            </span>
          )}
        </div>

        {isAdmin && (
          <div className="flex flex-wrap items-center gap-4 p-3 rounded bg-slate-50 border border-slate-200 text-xs">
            <label className="flex items-center gap-1.5">
              CPU Reserve %
              <input type="number" min={0} max={80} value={admCfg.cpu_reserve_pct} onChange={(e) => setAdmCfg({ ...admCfg, cpu_reserve_pct: Number(e.target.value) })} className="w-16 border border-slate-200 rounded px-1.5 py-1" />
            </label>
            <label className="flex items-center gap-1.5">
              RAM Reserve %
              <input type="number" min={0} max={80} value={admCfg.ram_reserve_pct} onChange={(e) => setAdmCfg({ ...admCfg, ram_reserve_pct: Number(e.target.value) })} className="w-16 border border-slate-200 rounded px-1.5 py-1" />
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={admCfg.enforce_on_evacuate} onChange={(e) => setAdmCfg({ ...admCfg, enforce_on_evacuate: e.target.checked })} />
              Block Maintenance Evacuate on Insufficient Reserve
            </label>
            <label className="flex items-center gap-1.5">
              <input type="checkbox" checked={admCfg.enforce_on_create} onChange={(e) => setAdmCfg({ ...admCfg, enforce_on_create: e.target.checked })} />
              Block New Workload Create on Insufficient N+1 Reserve
            </label>
            <button
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  await reqJSON('/api/v1/ha/admission-control/config', { method: 'PUT', body: JSON.stringify(admCfg) });
                  flash(true, 'Saved HA Admission Control policy.');
                  loadAll();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1 bg-teal-600 text-white rounded text-xs font-semibold"
            >
              Save Policy
            </button>
          </div>
        )}

        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="text-left text-slate-500 border-b border-slate-200">
              <tr><th className="py-1.5">Simulated Lost Host</th><th>Running</th><th>Load to Absorb</th><th>Survivor Free Capacity</th><th>Result</th><th>Details</th></tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {(admission?.simulations || []).map((s: any) => (
                <tr key={s.host_id}>
                  <td className="py-1.5 font-semibold">{s.host_name}</td>
                  <td>{s.running_workloads}</td>
                  <td>{s.required_vcpus} vCPU · {s.required_ram_gib} GiB</td>
                  <td>{s.survivor_free_vcpus} vCPU · {s.survivor_free_ram_gib} GiB</td>
                  <td className={s.can_evacuate ? 'text-emerald-600 font-bold' : 'text-rose-600 font-bold'}>{s.can_evacuate ? 'PASS' : 'BLOCKED'}</td>
                  <td className="text-slate-500">{s.reason}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      {/* 3. AFFINITY & ANTI-AFFINITY RULES */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <h3 className="text-sm font-bold text-slate-900">Affinity &amp; Anti-Affinity Rules (Enforced on Create, Migrate &amp; DRS)</h3>
        {isAdmin && (
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2 text-xs">
            <input value={ruleName} onChange={(e) => setRuleName(e.target.value)} placeholder="Rule name (e.g. Separate DB Replicas)" className="border border-slate-200 rounded px-2 py-1.5" />
            <select value={ruleKind} onChange={(e) => setRuleKind(e.target.value as any)} className="border border-slate-200 rounded px-2 py-1.5">
              <option value="vm_anti_affinity">VM Anti-Affinity (Separate Hosts)</option>
              <option value="vm_affinity">VM Affinity (Same Host)</option>
              <option value="host_affinity">Host Affinity (Must Run On)</option>
              <option value="host_anti_affinity">Host Anti-Affinity (Forbidden Hosts)</option>
            </select>
            <input value={ruleInstances} onChange={(e) => setRuleInstances(e.target.value)} placeholder="Instances (comma-separated, e.g. db-1, db-2)" className="border border-slate-200 rounded px-2 py-1.5 font-mono" />
            <div className="flex items-center gap-2">
              <label className="flex items-center gap-1"><input type="checkbox" checked={ruleEnforced} onChange={(e) => setRuleEnforced(e.target.checked)} />Enforced</label>
              <button
                disabled={busy || !ruleName.trim() || !ruleInstances.trim()}
                onClick={async () => {
                  setBusy(true);
                  const instList = ruleInstances.split(',').map((s) => s.trim()).filter(Boolean);
                  try {
                    await reqJSON('/api/v1/ops/placement-affinity', {
                      method: 'POST',
                      body: JSON.stringify({ name: ruleName, kind: ruleKind, instances: instList, host_ids: ruleHosts, enforced: ruleEnforced }),
                    });
                    setRuleName('');
                    setRuleInstances('');
                    flash(true, 'Affinity rule created and active.');
                    loadAll();
                  } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                }}
                className="px-3 py-1.5 bg-teal-600 text-white rounded font-semibold"
              >
                <Plus className="w-3.5 h-3.5 inline mr-1" />Add
              </button>
            </div>
            {(ruleKind === 'host_affinity' || ruleKind === 'host_anti_affinity') && (
              <div className="md:col-span-4 flex flex-wrap gap-2 pt-1">
                {snapshots.map((s) => (
                  <label key={s.host.id} className="flex items-center gap-1.5 px-2 py-1 rounded border border-slate-200 bg-slate-50">
                    <input
                      type="checkbox"
                      checked={ruleHosts.includes(s.host.id)}
                      onChange={(e) =>
                        setRuleHosts((prev) => (e.target.checked ? [...prev, s.host.id] : prev.filter((x) => x !== s.host.id)))
                      }
                    />
                    {s.host.name}
                  </label>
                ))}
              </div>
            )}
          </div>
        )}
        <div className="space-y-1.5">
          {rules.length === 0 ? (
            <p className="text-xs text-slate-500">No affinity rules configured yet.</p>
          ) : (
            rules.map((r) => (
              <div key={r.id} className="p-2.5 rounded border border-slate-200 text-xs flex items-center justify-between gap-2">
                <div>
                  <div className="font-semibold">
                    {r.name} <span className="font-mono text-[11px] text-slate-500">[{r.kind}]</span> {r.enforced ? '· ENFORCED' : '· Advisory'}
                  </div>
                  <div className="text-slate-600">Instances: {r.instances?.join(', ')}{r.host_ids?.length ? ` · Hosts: ${r.host_ids.join(', ')}` : ''}</div>
                  {r.violations?.length > 0 && (
                    <div className="text-rose-600 font-semibold mt-0.5">Violations: {r.violations.join('; ')}</div>
                  )}
                </div>
                {isAdmin && (
                  <button onClick={async () => { await reqJSON(`/api/v1/ops/placement-affinity/${r.id}`, { method: 'DELETE' }); loadAll(); }} className="p-1 text-rose-600">
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
};
