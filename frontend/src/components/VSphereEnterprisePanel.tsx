import React, { useEffect, useState } from 'react';
import { RefreshCw, ShieldCheck, HardDrive, Layers, Play, CheckCircle2, AlertTriangle, Cpu, Trash2, Plus, Wrench } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(opts?.headers || {}) },
    ...opts,
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : {};
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const VSphereEnterprisePanel: React.FC<Props> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [sub, setSub] = useState<'vlcm' | 'profiles' | 'spbm' | 'drs' | 'vmotion'>('vlcm');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  // vLCM state
  const [vlcmHostId, setVlcmHostId] = useState(snapshots[0]?.host.id || '');
  const [vlcmStrategy, setVlcmStrategy] = useState<'rolling_maintenance' | 'incusos_update' | 'package_upgrade'>('incusos_update');
  const [vlcmChannel, setVlcmChannel] = useState('stable');
  const [vlcmPreflight, setVlcmPreflight] = useState<{ ready: boolean; blockers?: string[]; members?: Array<{ server_name: string; status: string; can_evacuate: boolean; reason: string; is_incus_os?: boolean; os_version?: string }> } | null>(null);
  const [vlcmRuns, setVlcmRuns] = useState<Array<{ id: string; cluster_host_id: string; strategy: string; current_member: string; current_step: string; status: string; dry_run: boolean; created_at: string; logs: Array<{ ts: string; member: string; step: string; status: string; message: string }> }>>([]);

  // Host Profiles state
  const [profiles, setProfiles] = useState<Array<{ id: string; name: string; description: string; desired_incus_config: Record<string, string>; required_networks: string[]; required_storage_pools: string[]; required_profiles: string[]; attached_host_ids: string[] }>>([]);
  const [profileCompliance, setProfileCompliance] = useState<Array<{ profile_id: string; host_id: string; compliant: boolean; drift_items: Array<{ category: string; key: string; expected: string; actual: string; fixable: boolean }> }>>([]);
  const [hpName, setHpName] = useState('');
  const [hpCfgKey, setHpCfgKey] = useState('images.auto_update_interval');
  const [hpCfgVal, setHpCfgVal] = useState('6');
  const [hpReqPool, setHpReqPool] = useState('local');
  const [hpReqNet, setHpReqNet] = useState('incusbr0');

  // SPBM state
  const [spbmPolicies, setSpbmPolicies] = useState<Array<{ id: string; name: string; tier: string; required_drivers: string[]; min_free_gb: number; max_iops_read: number; max_iops_write: number; require_encryption: boolean; require_replication: boolean; enforced: boolean }>>([]);
  const [spbmBindings, setSpbmBindings] = useState<Array<{ host_id: string; project: string; instance_name: string; policy_name: string; pool_name: string; pool_driver: string; compliant: boolean; violations: string[] }>>([]);
  const [spName, setSpName] = useState('');
  const [spTier, setSpTier] = useState('gold-nvme');
  const [spDrivers, setSpDrivers] = useState('zfs,ceph');
  const [spMinFree, setSpMinFree] = useState(10);
  const [spIops, setSpIops] = useState(2000);
  const [spEnforced, setSpEnforced] = useState(true);

  // Continuous DRS state
  const [drsCfg, setDrsCfg] = useState({
    enabled: false,
    automation_level: 'partially_automated',
    interval_minutes: 15,
    migration_mode: 'auto',
    imbalance_threshold_pct: 15,
    max_migrations_per_cycle: 2,
    cooldown_minutes: 30,
    respect_ha_admission: true,
    last_summary: '',
  });
  const [drsHistory, setDrsHistory] = useState<Array<{ id: string; trigger_source: string; automation_level: string; proposals_count: number; executed_count: number; skipped_count: number; created_at: string }>>([]);

  // Live vMotion & EVC Guardrails state
  const [vmSrcHost, setVmSrcHost] = useState(snapshots[0]?.host.id || '');
  const [vmDstHost, setVmDstHost] = useState(snapshots[1]?.host.id || snapshots[0]?.host.id || '');
  const [vmName, setVmName] = useState('');
  const [vmEnableStateful, setVmEnableStateful] = useState(false);
  const [vmGuard, setVmGuard] = useState({
    max_concurrent_per_host: 2,
    require_encrypted_transport: true,
    cpu_baseline_mode: 'warn',
    evc_cpu_model: 'x86-64-v3',
  });

  const loadAll = async () => {
    try {
      const [lr, hp, sp, sc, dc, dh, vg] = await Promise.all([
        reqJSON<{ runs: typeof vlcmRuns }>('/api/v1/ops/lifecycle/runs'),
        reqJSON<{ profiles: typeof profiles; compliance: typeof profileCompliance }>('/api/v1/ops/host-profiles'),
        reqJSON<{ policies: typeof spbmPolicies }>('/api/v1/ops/storage-policies'),
        reqJSON<{ bindings: typeof spbmBindings }>('/api/v1/ops/storage-policies/compliance'),
        reqJSON<{ config: typeof drsCfg }>('/api/v1/ops/drs/scheduler'),
        reqJSON<{ history: typeof drsHistory }>('/api/v1/ops/drs/history'),
        reqJSON<{ guardrails: typeof vmGuard }>('/api/v1/ops/vmotion/guardrails'),
      ]);
      setVlcmRuns(lr.runs || []);
      setProfiles(hp.profiles || []);
      setProfileCompliance(hp.compliance || []);
      setSpbmPolicies(sp.policies || []);
      setSpbmBindings(sc.bindings || []);
      if (dc.config) setDrsCfg(dc.config);
      setDrsHistory(dh.history || []);
      if (vg.guardrails) setVmGuard(vg.guardrails);
    } catch {
      /* ignore initial load errors */
    }
  };

  useEffect(() => {
    loadAll();
  }, [sub]);

  const notify = (okMsg: string) => {
    setErr('');
    setMsg(okMsg);
  };
  const fail = (e: unknown) => {
    setMsg('');
    setErr(e instanceof Error ? e.message : String(e));
  };

  const runPreflight = async () => {
    try {
      const res = await reqJSON<NonNullable<typeof vlcmPreflight>>('/api/v1/ops/lifecycle/preflight', {
        method: 'POST',
        body: JSON.stringify({ cluster_host_id: vlcmHostId }),
      });
      setVlcmPreflight(res);
      notify(res.ready ? 'Preflight passed — cluster is ready for orchestrated rolling upgrade.' : `Preflight found ${res.blockers?.length || 0} blocker(s).`);
    } catch (e) {
      fail(e);
    }
  };

  const startRollingUpgrade = async (dryRun: boolean) => {
    try {
      await reqJSON('/api/v1/ops/lifecycle/runs', {
        method: 'POST',
        body: JSON.stringify({ cluster_host_id: vlcmHostId, strategy: vlcmStrategy, target_channel: vlcmChannel, dry_run: dryRun }),
      });
      notify(dryRun ? 'Dry-run rolling upgrade plan generated.' : 'Orchestrated rolling cluster upgrade started.');
      loadAll();
      onRefreshTasks();
    } catch (e) {
      fail(e);
    }
  };

  const createHostProfile = async () => {
    if (!hpName.trim()) return;
    try {
      await reqJSON('/api/v1/ops/host-profiles', {
        method: 'POST',
        body: JSON.stringify({
          name: hpName.trim(),
          desired_incus_config: hpCfgKey.trim() ? { [hpCfgKey.trim()]: hpCfgVal.trim() } : {},
          required_storage_pools: hpReqPool.trim() ? [hpReqPool.trim()] : [],
          required_networks: hpReqNet.trim() ? [hpReqNet.trim()] : [],
          required_profiles: ['default'],
          attached_host_ids: snapshots.map((s) => s.host.id),
        }),
      });
      setHpName('');
      notify('Host Profile created.');
      loadAll();
    } catch (e) {
      fail(e);
    }
  };

  const createSPBM = async () => {
    if (!spName.trim()) return;
    try {
      await reqJSON('/api/v1/ops/storage-policies', {
        method: 'POST',
        body: JSON.stringify({
          name: spName.trim(),
          tier: spTier,
          required_drivers: spDrivers.split(',').map((s) => s.trim()).filter(Boolean),
          min_free_gb: spMinFree,
          max_iops_read: spIops,
          max_iops_write: spIops,
          enforced: spEnforced,
        }),
      });
      setSpName('');
      notify('Storage Policy (SPBM) created.');
      loadAll();
    } catch (e) {
      fail(e);
    }
  };

  const saveDRSScheduler = async () => {
    try {
      await reqJSON('/api/v1/ops/drs/scheduler', { method: 'PUT', body: JSON.stringify(drsCfg) });
      notify('Continuous DRS Scheduler configuration saved.');
      loadAll();
    } catch (e) {
      fail(e);
    }
  };

  const tickDRS = async () => {
    try {
      const res = await reqJSON<{ run: { proposals_count: number; executed_count: number; skipped_count: number } }>('/api/v1/ops/drs/scheduler/tick', { method: 'POST', body: '{}' });
      notify(`DRS evaluation finished: ${res.run.proposals_count} proposal(s), ${res.run.executed_count} executed, ${res.run.skipped_count} skipped.`);
      loadAll();
    } catch (e) {
      fail(e);
    }
  };

  const triggerLiveVMotion = async (dryRun: boolean) => {
    if (!vmName.trim()) return;
    try {
      const res = await reqJSON<{ ready?: boolean; blocker?: string; target_member?: string }>('/api/v1/migrations/live-vmotion', {
        method: 'POST',
        body: JSON.stringify({
          source_host_id: vmSrcHost,
          target_host_id: vmDstHost,
          project: 'default',
          instance_name: vmName.trim(),
          enable_stateful: vmEnableStateful,
          dry_run: dryRun,
        }),
      });
      if (dryRun) {
        notify(res.ready ? `Live vMotion preflight READY for ${vmName} -> ${res.target_member}.` : `Blocked: ${res.blocker}`);
      } else {
        notify(`Live vMotion started for ${vmName} -> ${res.target_member}.`);
        onRefreshTasks();
      }
    } catch (e) {
      fail(e);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center gap-2 border-b border-slate-200 pb-2">
        {[
          { id: 'vlcm', label: 'vLCM Rolling Upgrades', icon: RefreshCw },
          { id: 'profiles', label: 'Host Profiles & Drift', icon: ShieldCheck },
          { id: 'spbm', label: 'Storage Policies (SPBM)', icon: HardDrive },
          { id: 'drs', label: 'Continuous DRS', icon: Cpu },
          { id: 'vmotion', label: 'Live vMotion', icon: Layers },
        ].map(({ id, label, icon: Icon }) => (
          <button
            key={id}
            onClick={() => setSub(id as typeof sub)}
            className={`px-3 py-1.5 rounded text-xs font-medium flex items-center gap-1.5 ${
              sub === id ? 'bg-teal-600 text-white' : 'bg-slate-100 text-slate-700 hover:bg-slate-200'
            }`}
          >
            <Icon className="w-3.5 h-3.5" /> {label}
          </button>
        ))}
      </div>

      {msg && <div className="p-2.5 rounded bg-emerald-50 border border-emerald-200 text-emerald-800 text-xs">{msg}</div>}
      {err && <div className="p-2.5 rounded bg-rose-50 border border-rose-200 text-rose-800 text-xs">{err}</div>}

      {sub === 'vlcm' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900">vSphere Lifecycle Manager (vLCM) — Orchestrated Rolling Cluster Upgrades</h3>
          <p className="text-xs text-slate-500">Sequentially checks N+1 Admission Control, evacuates each member, applies IncusOS or host updates, verifies Online quorum, and restores before moving to the next node.</p>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
            <select value={vlcmHostId} onChange={(e) => setVlcmHostId(e.target.value)} className="border border-slate-300 rounded px-2 py-1.5 text-xs">
              {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
            </select>
            <select value={vlcmStrategy} onChange={(e) => setVlcmStrategy(e.target.value as typeof vlcmStrategy)} className="border border-slate-300 rounded px-2 py-1.5 text-xs">
              <option value="incusos_update">IncusOS /os/1.0 Rolling Update</option>
              <option value="rolling_maintenance">Rolling Maintenance Wave</option>
              <option value="package_upgrade">Linux Package Upgrade Wave</option>
            </select>
            <input value={vlcmChannel} onChange={(e) => setVlcmChannel(e.target.value)} placeholder="Channel (stable)" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
            <div className="flex gap-1.5">
              <button disabled={!canOperate} onClick={runPreflight} className="px-2.5 py-1.5 bg-slate-800 text-white rounded text-xs font-medium">Preflight</button>
              <button disabled={!isAdmin} onClick={() => startRollingUpgrade(true)} className="px-2.5 py-1.5 bg-amber-600 text-white rounded text-xs font-medium">Dry-Run</button>
              <button disabled={!isAdmin} onClick={() => startRollingUpgrade(false)} className="px-2.5 py-1.5 bg-teal-600 text-white rounded text-xs font-medium flex items-center gap-1"><Play className="w-3 h-3" /> Run</button>
            </div>
          </div>
          {vlcmPreflight && (
            <div className="p-3 rounded bg-slate-50 border border-slate-200 text-xs space-y-1">
              <div className="font-semibold">{vlcmPreflight.ready ? 'Cluster Preflight: READY' : 'Cluster Preflight: BLOCKED'}</div>
              {(vlcmPreflight.blockers || []).map((b, i) => <div key={i} className="text-rose-700">• {b}</div>)}
              {(vlcmPreflight.members || []).map((m) => (
                <div key={m.server_name} className="flex items-center justify-between border-t border-slate-200 pt-1">
                  <span>{m.server_name} ({m.status}){m.is_incus_os ? ` · IncusOS ${m.os_version}` : ''}</span>
                  <span className={m.can_evacuate ? 'text-emerald-700 font-medium' : 'text-rose-700 font-medium'}>{m.can_evacuate ? 'N+1 OK' : m.reason}</span>
                </div>
              ))}
            </div>
          )}
          <div className="space-y-1.5">
            {vlcmRuns.map((r) => (
              <div key={r.id} className="p-2.5 border border-slate-200 rounded text-xs flex items-center justify-between">
                <div>
                  <span className="font-semibold">{r.id}</span> · {r.strategy} {r.dry_run ? '(dry-run)' : ''} · step: <span className="font-mono">{r.current_step}</span>
                </div>
                <span className={`px-2 py-0.5 rounded font-medium ${r.status === 'completed' ? 'bg-emerald-100 text-emerald-800' : r.status === 'failed' ? 'bg-rose-100 text-rose-800' : 'bg-amber-100 text-amber-800'}`}>{r.status}</span>
              </div>
            ))}
          </div>
        </div>
      )}

      {sub === 'profiles' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900">Host Profiles — Desired Configuration, Drift Detection & Auto-Remediation</h3>
          {isAdmin && (
            <div className="grid grid-cols-1 md:grid-cols-6 gap-2">
              <input value={hpName} onChange={(e) => setHpName(e.target.value)} placeholder="Profile name" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input value={hpCfgKey} onChange={(e) => setHpCfgKey(e.target.value)} placeholder="Incus /1.0 key" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input value={hpCfgVal} onChange={(e) => setHpCfgVal(e.target.value)} placeholder="Desired value" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input value={hpReqPool} onChange={(e) => setHpReqPool(e.target.value)} placeholder="Required pool" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input value={hpReqNet} onChange={(e) => setHpReqNet(e.target.value)} placeholder="Required network" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <button onClick={createHostProfile} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-medium flex items-center justify-center gap-1"><Plus className="w-3.5 h-3.5" /> Create</button>
            </div>
          )}
          <div className="space-y-2">
            {profiles.map((p) => {
              const comps = profileCompliance.filter((c) => c.profile_id === p.id);
              return (
                <div key={p.id} className="p-3 border border-slate-200 rounded text-xs space-y-2">
                  <div className="flex items-center justify-between">
                    <div>
                      <span className="font-semibold text-slate-900">{p.name}</span>
                      <span className="text-slate-500 ml-2">keys: {Object.keys(p.desired_incus_config).join(', ') || 'none'}</span>
                    </div>
                    <div className="flex gap-1.5">
                      <button disabled={!canOperate} onClick={async () => { try { await reqJSON(`/api/v1/ops/host-profiles/${p.id}/check`, { method: 'POST', body: '{}' }); notify(`Checked drift for "${p.name}".`); loadAll(); } catch (e) { fail(e); } }} className="px-2 py-1 bg-slate-800 text-white rounded">Check Drift</button>
                      {isAdmin && <button onClick={async () => { try { await reqJSON(`/api/v1/ops/host-profiles/${p.id}/remediate`, { method: 'POST', body: '{}' }); notify(`Remediated "${p.name}".`); loadAll(); } catch (e) { fail(e); } }} className="px-2 py-1 bg-teal-600 text-white rounded flex items-center gap-1"><Wrench className="w-3 h-3" /> Remediate</button>}
                      {isAdmin && <button onClick={async () => { await reqJSON(`/api/v1/ops/host-profiles/${p.id}`, { method: 'DELETE' }); loadAll(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>}
                    </div>
                  </div>
                  {comps.map((c) => (
                    <div key={c.host_id} className="flex items-center justify-between bg-slate-50 px-2 py-1 rounded">
                      <span>{c.host_id}</span>
                      <span className={c.compliant ? 'text-emerald-700 font-medium flex items-center gap-1' : 'text-amber-700 font-medium flex items-center gap-1'}>
                        {c.compliant ? <><CheckCircle2 className="w-3.5 h-3.5" /> Compliant</> : <><AlertTriangle className="w-3.5 h-3.5" /> {c.drift_items.length} drift item(s)</>}
                      </span>
                    </div>
                  ))}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {sub === 'spbm' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900">Storage Policy Based Management (SPBM) — Per-VM Storage Tiers & I/O QoS</h3>
          {isAdmin && (
            <div className="grid grid-cols-1 md:grid-cols-6 gap-2">
              <input value={spName} onChange={(e) => setSpName(e.target.value)} placeholder="Policy name" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <select value={spTier} onChange={(e) => setSpTier(e.target.value)} className="border border-slate-300 rounded px-2 py-1.5 text-xs">
                <option value="gold-nvme">gold-nvme</option>
                <option value="silver-zfs">silver-zfs</option>
                <option value="replicated-ceph">replicated-ceph</option>
                <option value="bronze-hdd">bronze-hdd</option>
              </select>
              <input value={spDrivers} onChange={(e) => setSpDrivers(e.target.value)} placeholder="Drivers (zfs,ceph)" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input type="number" value={spMinFree} onChange={(e) => setSpMinFree(Number(e.target.value))} placeholder="Min Free GiB" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <input type="number" value={spIops} onChange={(e) => setSpIops(Number(e.target.value))} placeholder="Max IOPS" className="border border-slate-300 rounded px-2 py-1.5 text-xs" />
              <button onClick={createSPBM} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-medium">Add Policy</button>
            </div>
          )}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
            {spbmPolicies.map((p) => (
              <div key={p.id} className="p-2.5 border border-slate-200 rounded text-xs flex items-center justify-between">
                <div>
                  <span className="font-semibold">{p.name}</span> ({p.tier}) · drivers: {p.required_drivers.join(', ') || 'any'} · minFree: {p.min_free_gb} GiB · IOPS: {p.max_iops_read || '∞'}
                </div>
                {isAdmin && <button onClick={async () => { await reqJSON(`/api/v1/ops/storage-policies/${p.id}`, { method: 'DELETE' }); loadAll(); }} className="text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>}
              </div>
            ))}
          </div>
          {spbmBindings.length > 0 && (
            <div className="space-y-1 pt-2 border-t border-slate-200">
              <div className="text-xs font-semibold text-slate-700">Instance Storage Compliance</div>
              {spbmBindings.map((b) => (
                <div key={`${b.host_id}/${b.project}/${b.instance_name}`} className="text-xs flex items-center justify-between bg-slate-50 px-2.5 py-1.5 rounded">
                  <span>{b.instance_name} ({b.pool_name}/{b.pool_driver}) → {b.policy_name}</span>
                  <span className={b.compliant ? 'text-emerald-700 font-medium' : 'text-rose-700 font-medium'}>{b.compliant ? 'Compliant' : b.violations.join('; ')}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {sub === 'drs' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900">Continuous Background DRS Scheduler</h3>
          <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-xs">
            <label className="flex items-center gap-2"><input type="checkbox" checked={drsCfg.enabled} onChange={(e) => setDrsCfg({ ...drsCfg, enabled: e.target.checked })} /> Enabled</label>
            <select value={drsCfg.automation_level} onChange={(e) => setDrsCfg({ ...drsCfg, automation_level: e.target.value })} className="border border-slate-300 rounded px-2 py-1.5">
              <option value="manual">Manual</option>
              <option value="partially_automated">Partially Automated</option>
              <option value="fully_automated">Fully Automated</option>
            </select>
            <select value={drsCfg.migration_mode} onChange={(e) => setDrsCfg({ ...drsCfg, migration_mode: e.target.value })} className="border border-slate-300 rounded px-2 py-1.5">
              <option value="auto">Auto (Live if stateful)</option>
              <option value="live">Live Only</option>
              <option value="cold">Cold</option>
            </select>
            <label className="flex items-center gap-2"><input type="checkbox" checked={drsCfg.respect_ha_admission} onChange={(e) => setDrsCfg({ ...drsCfg, respect_ha_admission: e.target.checked })} /> Respect N+1 HA</label>
          </div>
          <div className="flex gap-2">
            {isAdmin && <button onClick={saveDRSScheduler} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-medium">Save Scheduler</button>}
            {canOperate && <button onClick={tickDRS} className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-medium">Run Cycle Now</button>}
          </div>
          <div className="space-y-1">
            {drsHistory.map((h) => (
              <div key={h.id} className="p-2 border border-slate-200 rounded text-xs flex justify-between">
                <span>{h.id} · {h.trigger_source} ({h.automation_level})</span>
                <span>{h.proposals_count} proposals · {h.executed_count} executed · {h.skipped_count} skipped</span>
              </div>
            ))}
          </div>
        </div>
      )}

      {sub === 'vmotion' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Live vMotion — Stateful Live QEMU VM Migration</h3>
            <div className="grid grid-cols-1 md:grid-cols-4 gap-2 text-xs">
              <select value={vmSrcHost} onChange={(e) => setVmSrcHost(e.target.value)} className="border border-slate-300 rounded px-2 py-1.5">
                {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>From: {s.host.name}</option>)}
              </select>
              <select value={vmDstHost} onChange={(e) => setVmDstHost(e.target.value)} className="border border-slate-300 rounded px-2 py-1.5">
                {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>To: {s.host.name}</option>)}
              </select>
              <input value={vmName} onChange={(e) => setVmName(e.target.value)} placeholder="VM name" className="border border-slate-300 rounded px-2 py-1.5" />
              <label className="flex items-center gap-1.5"><input type="checkbox" checked={vmEnableStateful} onChange={(e) => setVmEnableStateful(e.target.checked)} /> Auto-enable stateful</label>
            </div>
            <div className="flex gap-2">
              <button disabled={!canOperate} onClick={() => triggerLiveVMotion(true)} className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-medium">Preflight Check</button>
              <button disabled={!canOperate} onClick={() => triggerLiveVMotion(false)} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-medium">Execute Live vMotion</button>
            </div>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">vMotion Operational Guardrails & EVC CPU Baseline</h3>
            <p className="text-xs text-slate-500">Enforce encrypted TLS/SSH migration transport, per-host concurrency limits, and EVC-equivalent QEMU CPU baselines (<code className="font-mono">raw.qemu: -cpu ...</code>) for mixed-generation x86_64 clusters.</p>
            <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-xs">
              <div>
                <label className="block text-[11px] text-slate-500 mb-0.5">Max Concurrent / Host</label>
                <input type="number" min={1} max={16} value={vmGuard.max_concurrent_per_host} onChange={(e) => setVmGuard({ ...vmGuard, max_concurrent_per_host: Number(e.target.value) })} className="w-full border border-slate-300 rounded px-2 py-1.5" />
              </div>
              <div>
                <label className="block text-[11px] text-slate-500 mb-0.5">EVC CPU Baseline Check</label>
                <select value={vmGuard.cpu_baseline_mode} onChange={(e) => setVmGuard({ ...vmGuard, cpu_baseline_mode: e.target.value })} className="w-full border border-slate-300 rounded px-2 py-1.5">
                  <option value="off">Off</option>
                  <option value="warn">Warn on CPU mismatch</option>
                  <option value="enforce">Enforce EVC baseline</option>
                </select>
              </div>
              <div>
                <label className="block text-[11px] text-slate-500 mb-0.5">EVC QEMU CPU Model</label>
                <select value={vmGuard.evc_cpu_model} onChange={(e) => setVmGuard({ ...vmGuard, evc_cpu_model: e.target.value })} className="w-full border border-slate-300 rounded px-2 py-1.5">
                  <option value="x86-64-v2-AES">x86-64-v2-AES (Broadest x86)</option>
                  <option value="x86-64-v3">x86-64-v3 (AVX2 / Recommended)</option>
                  <option value="x86-64-v4">x86-64-v4 (AVX-512)</option>
                  <option value="qemu64">qemu64 (Universal)</option>
                </select>
              </div>
              <label className="flex items-center gap-1.5 pt-4">
                <input type="checkbox" checked={vmGuard.require_encrypted_transport} onChange={(e) => setVmGuard({ ...vmGuard, require_encrypted_transport: e.target.checked })} />
                Require TLS/SSH transport
              </label>
            </div>
            <div className="flex gap-2">
              {isAdmin && (
                <button
                  onClick={async () => {
                    try {
                      await reqJSON('/api/v1/ops/vmotion/guardrails', { method: 'PUT', body: JSON.stringify(vmGuard) });
                      notify('vMotion guardrails & EVC baseline saved.');
                    } catch (e) { fail(e); }
                  }}
                  className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-medium"
                >
                  Save Guardrails
                </button>
              )}
              {canOperate && (
                <button
                  onClick={async () => {
                    try {
                      const res = await reqJSON<{ profile?: string; target?: string; raw_qemu: string }>('/api/v1/ops/vmotion/evc-apply', {
                        method: 'POST',
                        body: JSON.stringify({ host_id: vmSrcHost, instance_name: vmName.trim(), evc_cpu_model: vmGuard.evc_cpu_model }),
                      });
                      notify(`Applied EVC baseline (${res.raw_qemu}) to ${res.target || res.profile}.`);
                    } catch (e) { fail(e); }
                  }}
                  className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-medium"
                >
                  Apply EVC Baseline {vmName.trim() ? `to ${vmName.trim()}` : 'Profile'}
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
