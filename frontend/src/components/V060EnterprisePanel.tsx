import React, { useEffect, useState } from 'react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks?: () => void;
}

async function reqJSON(method: string, url: string, body?: unknown) {
  const res = await fetch(url, {
    method,
    headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'include',
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

export function V060EnterprisePanel({ snapshots, userRole, onRefreshTasks }: Props) {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [subtab, setSubtab] = useState<'svmotion' | 'ha' | 'rpools' | 'sdrs'>('svmotion');
  const [msg, setMsg] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);

  // --- 1. Live Storage vMotion state ---
  const [svHost, setSvHost] = useState(snapshots[0]?.host.id || '');
  const [svInst, setSvInst] = useState('');
  const [svTargetPool, setSvTargetPool] = useState('');
  const [svMember, setSvMember] = useState('');
  const [svPreflight, setSvPreflight] = useState<any>(null);

  // --- 2. Control-Plane HA state ---
  const [haStatus, setHaStatus] = useState<any>(null);

  // --- 3. Resource Pools state ---
  const [rpools, setRpools] = useState<any[]>([]);
  const [rpName, setRpName] = useState('');
  const [rpParent, setRpParent] = useState('');
  const [rpCPURes, setRpCPURes] = useState(0);
  const [rpCPULim, setRpCPULim] = useState(0);
  const [rpCPUShares, setRpCPUShares] = useState(1000);
  const [rpMemRes, setRpMemRes] = useState(0);
  const [rpMemLim, setRpMemLim] = useState(0);
  const [rpAssignPool, setRpAssignPool] = useState('');
  const [rpAssignHost, setRpAssignHost] = useState(snapshots[0]?.host.id || '');
  const [rpAssignInst, setRpAssignInst] = useState('');
  const [rpApplyLimits, setRpApplyLimits] = useState(true);

  // --- 4. Storage DRS state ---
  const [sdrsCfg, setSdrsCfg] = useState<any>({
    enabled: false,
    automation_level: 'partially_automated',
    interval_minutes: 30,
    space_threshold_pct: 80,
    imbalance_threshold_pct: 15,
    io_latency_threshold_iops: 500,
    min_iops_gain_absolute: 50,
    min_iops_gain_pct: 5,
    max_migrations_per_cycle: 2,
    cooldown_minutes: 60,
    respect_spbm: true,
  });
  const [sdrsHistory, setSdrsHistory] = useState<any[]>([]);
  const [evHost, setEvHost] = useState(snapshots[0]?.host.id || '');
  const [evSrcPool, setEvSrcPool] = useState('');
  const [evDstPool, setEvDstPool] = useState('');
  const [evPlan, setEvPlan] = useState<any>(null);

  const selectedSvSnap = snapshots.find((s) => s.host.id === svHost);
  const selectedInstance = selectedSvSnap?.instances?.find(i => (i.project || 'default') + '/' + i.name === svInst);
  const svLive = selectedInstance?.status.toLowerCase() === 'running';
  const members = (selectedSvSnap?.cluster_members || []).filter(m => m.status.toLowerCase() === 'online' && m.server_name !== selectedInstance?.location);
  const svBlocked = !selectedInstance || (svLive
    ? selectedInstance.type !== 'virtual-machine' || !selectedInstance.location || !members.some(m => m.server_name === svMember)
    : selectedInstance.status.toLowerCase() !== 'stopped');
  const selectedEvSnap = snapshots.find((s) => s.host.id === evHost);
  const selectedRpSnap = snapshots.find((s) => s.host.id === rpAssignHost);

  const loadAll = async () => {
    try {
      const [haRes, rpRes, sdrsRes, sdrsHist] = await Promise.all([
        reqJSON('GET', '/api/v1/ops/control-plane-ha'),
        reqJSON('GET', '/api/v1/ops/resource-pools'),
        reqJSON('GET', '/api/v1/ops/storage-drs/config'),
        reqJSON('GET', '/api/v1/ops/storage-drs/history'),
      ]);
      setHaStatus(haRes);
      setRpools(rpRes.pools || []);
      if (sdrsRes.config) setSdrsCfg(sdrsRes.config);
      setSdrsHistory(sdrsHist.history || []);
    } catch (e: any) {
      setMsg({ kind: 'err', text: e.message });
    }
  };

  useEffect(() => {
    void loadAll();
  }, []);

  const runStorageVMotion = async (dryRun: boolean) => {
    setMsg(null);
    try {
      const res = await reqJSON('POST', '/api/v1/migrations/storage-vmotion', {
        host_id: svHost,
        instance_name: selectedInstance?.name,
        project: selectedInstance?.project || 'default',
        target_cluster_member: svLive ? svMember : '',
        target_pool: svTargetPool,
        live: svLive,
        dry_run: dryRun,
      });
      if (dryRun) {
        setSvPreflight(res);
      } else {
        setMsg({ kind: 'ok', text: `Storage migration started for ${svInst} -> ${svTargetPool}.` });
        onRefreshTasks?.();
      }
    } catch (e: any) {
      setMsg({ kind: 'err', text: e.message });
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-200 dark:border-slate-700 pb-3">
        <div className="flex flex-wrap gap-2">
          {[
            { id: 'svmotion', label: 'Live Storage Migration' },
            { id: 'ha', label: 'Control-Plane HA' },
            { id: 'rpools', label: 'Resource Pools' },
            { id: 'sdrs', label: 'Advanced Storage DRS' },
          ].map((t) => (
            <button
              key={t.id}
              onClick={() => setSubtab(t.id as any)}
              className={`px-3 py-1.5 rounded text-xs font-semibold transition ${
                subtab === t.id
                  ? 'bg-emerald-600 text-white'
                  : 'bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200 hover:bg-slate-200 dark:hover:bg-slate-700'
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
        <button
          onClick={() => void loadAll()}
          className="px-2.5 py-1 rounded text-xs bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200 hover:bg-slate-200 dark:hover:bg-slate-700"
        >
          Refresh
        </button>
      </div>

      {msg && (
        <div
          className={`p-3 rounded text-xs font-medium ${
            msg.kind === 'ok'
              ? 'bg-emerald-50 dark:bg-emerald-950/50 text-emerald-800 dark:text-emerald-200 border border-emerald-200 dark:border-emerald-800'
              : 'bg-rose-50 dark:bg-rose-950/50 text-rose-800 dark:text-rose-200 border border-rose-200 dark:border-rose-800'
          }`}
        >
          {msg.text}
        </div>
      )}

      {/* 1. LIVE STORAGE VMOTION */}
      {subtab === 'svmotion' && (
        <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-4">
          <div>
            <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">Live Storage Migration (Storage Pool Move)</h3>
            <p className="text-xs text-slate-500 dark:text-slate-400">
              Live pool changes require a stateful VM and a different online member. Stop containers or same-host workloads before moving storage.
            </p>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-3">
            <select
              value={svHost}
              onChange={(e) => { setSvHost(e.target.value); setSvInst(''); setSvMember(''); setSvTargetPool(''); setSvPreflight(null); }}
              className="px-2.5 py-1.5 text-xs rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100"
            >
              <option value="">Select host...</option>
              {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
            </select>
            <select
              value={svInst}
              onChange={(e) => { setSvInst(e.target.value); setSvMember(''); setSvPreflight(null); }}
              className="px-2.5 py-1.5 text-xs rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100"
            >
              <option value="">Select instance...</option>
              {(selectedSvSnap?.instances || []).map((i) => <option key={i.project + '/' + i.name} value={(i.project || 'default') + '/' + i.name}>{i.project || 'default'} / {i.name} ({i.status})</option>)}
            </select>
            <select
              value={svTargetPool}
              onChange={(e) => { setSvTargetPool(e.target.value); setSvPreflight(null); }}
              className="px-2.5 py-1.5 text-xs rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100"
            >
              <option value="">Target storage pool...</option>
              {(selectedSvSnap?.storage_pools || []).map((p) => <option key={p.name} value={p.name}>{p.name} ({p.driver})</option>)}
            </select>
            <label className="text-xs text-slate-700 dark:text-slate-300">
              {svLive && selectedInstance?.type === 'virtual-machine' ? (
                <select aria-label="Destination member" value={svMember} onChange={(e) => { setSvMember(e.target.value); setSvPreflight(null); }} className="w-full rounded border p-1.5 dark:bg-slate-800">
                  <option value="">Live move to another member…</option>
                  {members.map(m => <option key={m.server_name} value={m.server_name}>{m.server_name}</option>)}
                </select>
              ) : selectedInstance && (svBlocked ? 'Stop the instance before moving it.' : 'Offline move on current member')}
            </label>
          </div>
          {canOperate && (
            <div className="flex gap-2">
              <button
                onClick={() => void runStorageVMotion(true)}
                disabled={!svHost || svBlocked || !svTargetPool}
                className="px-3 py-1.5 rounded text-xs font-semibold bg-slate-200 dark:bg-slate-700 text-slate-800 dark:text-slate-100 disabled:opacity-50"
              >
                Run Preflight Check
              </button>
              <button
                onClick={() => void runStorageVMotion(false)}
                disabled={!svHost || svBlocked || !svTargetPool}
                className="px-3 py-1.5 rounded text-xs font-semibold bg-emerald-600 hover:bg-emerald-700 text-white disabled:opacity-50"
              >
                Execute Storage Migration
              </button>
            </div>
          )}
          {svPreflight && (
            <div className={`p-3 rounded text-xs border ${svPreflight.ready ? 'bg-emerald-50 dark:bg-emerald-950/40 border-emerald-300 dark:border-emerald-800' : 'bg-amber-50 dark:bg-amber-950/40 border-amber-300 dark:border-amber-800'}`}>
              <div className="font-semibold text-slate-900 dark:text-slate-100">
                Preflight: {svPreflight.ready ? 'READY' : 'BLOCKED'} ({svPreflight.source_pool || '?'} → {svPreflight.target_pool})
              </div>
              {svPreflight.blocker && <div className="text-rose-700 dark:text-rose-300 mt-1">{svPreflight.blocker}</div>}
              {svPreflight.ready && (
                <div className="text-slate-600 dark:text-slate-300 mt-1">
                  Driver: {svPreflight.target_driver} · Free: {(svPreflight.free_gb || 0).toFixed(1)} GiB · Concurrency: {svPreflight.active_migrations}/{svPreflight.concurrency_limit}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* 2. CONTROL-PLANE HA */}
      {subtab === 'ha' && haStatus && (
        <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">IncusCenter Control-Plane High Availability (Active / Standby)</h3>
              <p className="text-xs text-slate-500 dark:text-slate-400">
                Database-backed leader election with monotonic fencing epochs. Load-balancer readiness probe: <code className="px-1 py-0.5 rounded bg-slate-100 dark:bg-slate-800">GET /api/v1/health/ha</code> (200 on leader, 503 on standby).
              </p>
            </div>
            <span className={`px-2.5 py-1 rounded text-xs font-bold uppercase ${haStatus.is_leader ? 'bg-emerald-600 text-white' : 'bg-amber-500 text-white'}`}>
              {haStatus.role}{haStatus.mode !== 'standalone' && ` · Epoch ${haStatus.lease_epoch || 0}`}
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-3 text-xs">
            <div className="p-3 rounded bg-slate-50 dark:bg-slate-800/70">
              <div className="text-slate-500 dark:text-slate-400">Local Node ID</div>
              <div className="font-mono font-semibold text-slate-900 dark:text-slate-100 mt-0.5">{haStatus.node_id}</div>
            </div>
            <div className="p-3 rounded bg-slate-50 dark:bg-slate-800/70">
              <div className="text-slate-500 dark:text-slate-400">Database Backend</div>
              <div className="font-semibold text-slate-900 dark:text-slate-100 mt-0.5">
                {haStatus.db_driver} ({haStatus.multi_node_capable ? 'Multi-node HA ready' : 'Standalone'})
              </div>
            </div>
            <div className="p-3 rounded bg-slate-50 dark:bg-slate-800/70">
              <div className="text-slate-500 dark:text-slate-400">Active Leader</div>
              <div className="font-mono font-semibold text-slate-900 dark:text-slate-100 mt-0.5">{haStatus.lease?.holder_id || haStatus.node_id}</div>
            </div>
            <div className="p-3 rounded bg-slate-50 dark:bg-slate-800/70">
              <div className="text-slate-500 dark:text-slate-400">Lease TTL</div>
              <div className="font-semibold text-slate-900 dark:text-slate-100 mt-0.5">{haStatus.mode === 'standalone' ? '—' : `${haStatus.lease_ttl_seconds}s`}</div>
            </div>
          </div>
          {isAdmin && haStatus.mode !== 'standalone' && (
            <div className="flex gap-2">
              <button
                onClick={async () => {
                  try {
                    await reqJSON('POST', '/api/v1/ops/control-plane-ha/step-down');
                    setMsg({ kind: 'ok', text: 'Leader lease yielded cleanly; standby node can now take over.' });
                    void loadAll();
                  } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                }}
                className="px-3 py-1.5 rounded text-xs font-semibold bg-amber-600 hover:bg-amber-700 text-white"
              >
                Planned Step-Down
              </button>
              <button
                onClick={async () => {
                  try {
                    await reqJSON('POST', '/api/v1/ops/control-plane-ha/acquire');
                    setMsg({ kind: 'ok', text: 'Attempted leader lease acquisition.' });
                    void loadAll();
                  } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                }}
                className="px-3 py-1.5 rounded text-xs font-semibold bg-emerald-600 hover:bg-emerald-700 text-white"
              >
                Acquire / Renew Lease
              </button>
            </div>
          )}
          <div className="overflow-x-auto">
            <table className="w-full text-xs text-left">
              <thead className="border-b border-slate-200 dark:border-slate-700 text-slate-500 dark:text-slate-400">
                <tr>
                  <th className="py-1.5 pr-3">Node ID</th>
                  <th className="py-1.5 pr-3">Hostname</th>
                  <th className="py-1.5 pr-3">Role</th>
                  <th className="py-1.5 pr-3">Version</th>
                  <th className="py-1.5">Status</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 dark:divide-slate-800">
                {(haStatus.peers || []).map((p: any) => (
                  <tr key={p.node_id}>
                    <td className="py-1.5 pr-3 font-mono text-slate-900 dark:text-slate-100">{p.node_id}{p.self ? ' (self)' : ''}</td>
                    <td className="py-1.5 pr-3 text-slate-700 dark:text-slate-300">{p.hostname}</td>
                    <td className="py-1.5 pr-3 uppercase font-semibold">{p.role}</td>
                    <td className="py-1.5 pr-3 font-mono">{p.version}</td>
                    <td className="py-1.5">{p.online ? <span className="text-emerald-600 dark:text-emerald-400 font-semibold">Online</span> : <span className="text-rose-500">Stale</span>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* 3. RESOURCE POOLS */}
      {subtab === 'rpools' && (
        <div className="space-y-4">
          {isAdmin && (
            <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-3">
              <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">Create Hierarchical Resource Pool</h3>
              <div className="grid grid-cols-2 md:grid-cols-4 gap-2 text-xs">
                <input value={rpName} onChange={(e) => setRpName(e.target.value)} placeholder="Pool name (e.g. prod-web)" className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
                <select value={rpParent} onChange={(e) => setRpParent(e.target.value)} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                  <option value="">Top-level (no parent)</option>
                  {rpools.map((p) => <option key={p.id} value={p.id}>Parent: {p.name}</option>)}
                </select>
                <input type="number" min={0} value={rpCPURes} onChange={(e) => setRpCPURes(Number(e.target.value))} placeholder="CPU Res (vCPU)" className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
                <input type="number" min={0} value={rpCPULim} onChange={(e) => setRpCPULim(Number(e.target.value))} placeholder="CPU Limit (0=unlim)" className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
                <select value={rpCPUShares} onChange={(e) => setRpCPUShares(Number(e.target.value))} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                  <option value={500}>Shares: Low (500)</option>
                  <option value={1000}>Shares: Normal (1000)</option>
                  <option value={2000}>Shares: High (2000)</option>
                  <option value={4000}>Shares: Critical (4000)</option>
                </select>
                <input type="number" min={0} value={rpMemRes} onChange={(e) => setRpMemRes(Number(e.target.value))} placeholder="RAM Res (MiB)" className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
                <input type="number" min={0} value={rpMemLim} onChange={(e) => setRpMemLim(Number(e.target.value))} placeholder="RAM Limit MiB (0=unlim)" className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
                <button
                  onClick={async () => {
                    try {
                      await reqJSON('POST', '/api/v1/ops/resource-pools', {
                        name: rpName, parent_id: rpParent, cpu_reservation: rpCPURes, cpu_limit: rpCPULim,
                        cpu_shares: rpCPUShares, memory_reservation_mb: rpMemRes, memory_limit_mb: rpMemLim,
                      });
                      setRpName(''); setMsg({ kind: 'ok', text: 'Resource pool created.' }); void loadAll();
                    } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                  }}
                  disabled={!rpName}
                  className="px-3 py-1.5 rounded font-semibold bg-emerald-600 hover:bg-emerald-700 text-white disabled:opacity-50"
                >
                  Create Pool
                </button>
              </div>
            </div>
          )}

          {canOperate && rpools.length > 0 && (
            <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-3">
              <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">Assign Workload to Resource Pool</h3>
              <div className="grid grid-cols-1 md:grid-cols-5 gap-2 text-xs items-center">
                <select value={rpAssignPool} onChange={(e) => setRpAssignPool(e.target.value)} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                  <option value="">Select pool...</option>
                  {rpools.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
                </select>
                <select value={rpAssignHost} onChange={(e) => { setRpAssignHost(e.target.value); setRpAssignInst(''); }} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                  <option value="">Select host...</option>
                  {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
                </select>
                <select value={rpAssignInst} onChange={(e) => setRpAssignInst(e.target.value)} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                  <option value="">Select instance...</option>
                  {(selectedRpSnap?.instances || []).map((i) => <option key={i.name} value={i.name}>{i.name}</option>)}
                </select>
                <label className="flex items-center gap-1.5 text-slate-700 dark:text-slate-300">
                  <input type="checkbox" checked={rpApplyLimits} onChange={(e) => setRpApplyLimits(e.target.checked)} />
                  Apply Incus CPU priority
                </label>
                <button
                  onClick={async () => {
                    try {
                      await reqJSON('POST', `/api/v1/ops/resource-pools/${rpAssignPool}/members`, {
                        host_id: rpAssignHost, instance_name: rpAssignInst, apply_limits: rpApplyLimits,
                      });
                      setMsg({ kind: 'ok', text: `Assigned ${rpAssignInst} to resource pool.` }); void loadAll();
                    } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                  }}
                  disabled={!rpAssignPool || !rpAssignHost || !rpAssignInst}
                  className="px-3 py-1.5 rounded font-semibold bg-emerald-600 hover:bg-emerald-700 text-white disabled:opacity-50"
                >
                  Assign
                </button>
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            {rpools.map((p) => (
              <div key={p.id} className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-2 text-xs">
                <div className="flex items-center justify-between">
                  <div className="font-semibold text-slate-900 dark:text-slate-100">
                    {p.parent_id ? '↳ ' : ''}{p.name}
                  </div>
                  <div className="flex items-center gap-2">
                    <span className={`px-2 py-0.5 rounded font-semibold ${p.compliant ? 'bg-emerald-100 dark:bg-emerald-900/50 text-emerald-800 dark:text-emerald-200' : 'bg-rose-100 dark:bg-rose-900/50 text-rose-800 dark:text-rose-200'}`}>
                      {p.compliant ? 'Compliant' : 'Over Limit'}
                    </span>
                    {isAdmin && (
                      <button
                        onClick={async () => {
                          try { await reqJSON('DELETE', `/api/v1/ops/resource-pools/${p.id}`); void loadAll(); } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                        }}
                        className="text-rose-600 hover:underline"
                      >
                        Delete
                      </button>
                    )}
                  </div>
                </div>
                <div className="text-slate-600 dark:text-slate-300">
                  CPU: {p.used_vcpus} / {p.cpu_limit || '∞'} vCPU (Res: {p.cpu_reservation}, Shares: {p.cpu_shares}) · RAM: {p.used_memory_mb} / {p.memory_limit_mb || '∞'} MiB · Members: {p.member_count}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* 4. ADVANCED STORAGE DRS */}
      {subtab === 'sdrs' && (
        <div className="space-y-4">
          <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-3 text-xs">
            <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">Continuous Storage DRS Policy (Space + I/O Pressure)</h3>
            <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
              <label className="flex items-center gap-2 text-slate-700 dark:text-slate-300">
                <input type="checkbox" checked={!!sdrsCfg.enabled} onChange={(e) => setSdrsCfg({ ...sdrsCfg, enabled: e.target.checked })} />
                Enable Scheduler
              </label>
              <select value={sdrsCfg.automation_level} onChange={(e) => setSdrsCfg({ ...sdrsCfg, automation_level: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                <option value="manual">Manual</option>
                <option value="partially_automated">Partially Automated</option>
                <option value="fully_automated">Fully Automated</option>
              </select>
              <div>
                <div className="text-slate-500 mb-0.5">Space threshold and destination ceiling (%)</div>
                <input type="number" value={sdrsCfg.space_threshold_pct} onChange={(e) => setSdrsCfg({ ...sdrsCfg, space_threshold_pct: Number(e.target.value) })} className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
              </div>
              <div>
                <div className="text-slate-500 mb-0.5">I/O Pressure Threshold (IOPS)</div>
                <input type="number" value={sdrsCfg.io_latency_threshold_iops} onChange={(e) => setSdrsCfg({ ...sdrsCfg, io_latency_threshold_iops: Number(e.target.value) })} className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
              </div>
              <div>
                <div className="text-slate-500 mb-0.5">Minimum gain (IOPS)</div>
                <input aria-label="Minimum gain (IOPS)" type="number" min="0" step="any" value={sdrsCfg.min_iops_gain_absolute} onChange={(e) => setSdrsCfg({ ...sdrsCfg, min_iops_gain_absolute: Number(e.target.value) })} className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
              </div>
              <div>
                <div className="text-slate-500 mb-0.5">Minimum gain (% of IOPS gap)</div>
                <input aria-label="Minimum gain (% of IOPS gap)" type="number" min="0" step="any" max="100" value={sdrsCfg.min_iops_gain_pct} onChange={(e) => setSdrsCfg({ ...sdrsCfg, min_iops_gain_pct: Number(e.target.value) })} className="w-full px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100" />
              </div>
              <p className="col-span-full text-xs text-slate-500 dark:text-slate-400">I/O balancing requires both minimum gains. Set either to zero to disable that threshold.</p>
            </div>
            <div className="flex gap-2">
              {isAdmin && (
                <button
                  onClick={async () => {
                    try { await reqJSON('PUT', '/api/v1/ops/storage-drs/config', sdrsCfg); setMsg({ kind: 'ok', text: 'Storage DRS config saved.' }); void loadAll(); } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                  }}
                  className="px-3 py-1.5 rounded font-semibold bg-emerald-600 hover:bg-emerald-700 text-white"
                >
                  Save Config
                </button>
              )}
              {canOperate && (
                <button
                  onClick={async () => {
                    try {
                      const res = await reqJSON('POST', '/api/v1/ops/storage-drs/tick');
                      setMsg({ kind: 'ok', text: `Storage DRS cycle finished: ${res.run?.proposals_count || 0} proposal(s), ${res.run?.executed_count || 0} executed.` });
                      void loadAll();
                    } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                  }}
                  className="px-3 py-1.5 rounded font-semibold bg-slate-200 dark:bg-slate-700 text-slate-900 dark:text-slate-100"
                >
                  Run Storage DRS Cycle Now
                </button>
              )}
            </div>
          </div>

          <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 space-y-3 text-xs">
            <h3 className="text-sm font-semibold text-slate-900 dark:text-slate-100">Storage Pool Maintenance Evacuation</h3>
            <p>Running stateful VMs move to another online member. Stopped workloads stay on their member. Stop containers first. Execution recalculates the plan.</p>
            <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
              <select value={evHost} onChange={(e) => { setEvHost(e.target.value); setEvSrcPool(''); setEvDstPool(''); setEvPlan(null); }} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                <option value="">Select host...</option>
                {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
              </select>
              <select value={evSrcPool} onChange={(e) => { setEvSrcPool(e.target.value); setEvDstPool(''); setEvPlan(null); }} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                <option value="">Pool to evacuate...</option>
                {(selectedEvSnap?.storage_pools || []).map((p) => <option key={p.name} value={p.name}>{p.name}</option>)}
              </select>
              <select value={evDstPool} onChange={(e) => { setEvDstPool(e.target.value); setEvPlan(null); }} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-white dark:bg-slate-800 text-slate-900 dark:text-slate-100">
                <option value="">Auto-select target pool</option>
                {(selectedEvSnap?.storage_pools || []).filter((p) => p.name !== evSrcPool).map((p) => <option key={p.name} value={p.name}>{p.name}</option>)}
              </select>
              {canOperate && (
                <div className="flex gap-2">
                  <button
                    onClick={async () => {
                      try {
                        const res = await reqJSON('POST', '/api/v1/ops/storage-drs/evacuate-pool', { host_id: evHost, source_pool: evSrcPool, target_pool: evDstPool, dry_run: true });
                        setEvPlan(res);
                      } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                    }}
                    disabled={!evHost || !evSrcPool}
                    className="px-2.5 py-1.5 rounded font-semibold bg-slate-200 dark:bg-slate-700 text-slate-900 dark:text-slate-100 disabled:opacity-50"
                  >
                    Dry-Run
                  </button>
                  <button
                    onClick={async () => {
                      try {
                        const res = await reqJSON('POST', '/api/v1/ops/storage-drs/evacuate-pool', { host_id: evHost, source_pool: evSrcPool, target_pool: evDstPool, dry_run: false });
                        setEvPlan(res);
                        setMsg({ kind: 'ok', text: `Evacuation task ${res.task.id} started for ${res.total} workload(s).` });
                      } catch (e: any) { setMsg({ kind: 'err', text: e.message }); }
                    }}
                    disabled={!evHost || !evSrcPool}
                    className="px-2.5 py-1.5 rounded font-semibold bg-amber-600 hover:bg-amber-700 text-white disabled:opacity-50"
                  >
                    Evacuate
                  </button>
                </div>
              )}
            </div>
            {evPlan && (
              <div className="p-2.5 rounded bg-slate-50 dark:bg-slate-800/70 text-slate-700 dark:text-slate-200">
                Target pool: <strong>{evPlan.target_pool}</strong> · Workloads: {(evPlan.workloads || []).length}
                {evPlan.workloads?.map((item: any) => <p key={item.project + '/' + item.instance_name} className="mt-1">
                  {item.project}/{item.instance_name} — {item.error || `${item.live ? 'Live' : 'Offline'} → ${item.target_cluster_member || 'current member'} · ${(item.required_bytes / 2 ** 30).toFixed(2)} GiB`}
                </p>)}
              </div>
            )}
          </div>

          {sdrsHistory.length > 0 && (
            <div className="rounded-lg border border-slate-200 dark:border-slate-700 bg-white dark:bg-slate-900 p-4 text-xs">
              <h4 className="font-semibold text-slate-900 dark:text-slate-100 mb-2">Recent Storage DRS Runs</h4>
              <div className="space-y-1">
                {sdrsHistory.slice(0, 8).map((h) => (
                  <details key={h.id} className="py-1 border-b border-slate-100 dark:border-slate-800">
                    <summary className="cursor-pointer">
                    <span className="font-mono">{h.id} ({h.trigger_source} · {h.automation_level})</span>
                    <span>{h.proposals_count} proposals · {h.executed_count} executed · {h.skipped_count} skipped</span>
                    </summary>
                    {(h.details?.actions || []).map((a: any, i: number) => (
                      <div key={i} className="my-2 rounded bg-slate-50 p-2 dark:bg-slate-800">
                        <strong>{a.project}/{a.instance_name} · {a.status}</strong>
                        <div>{a.source_member || a.host_id}/{a.source_pool} → {a.target_cluster_member || a.host_id}/{a.target_pool || '—'}</div>
                        <div>{a.reason}</div>
                        {a.required_bytes > 0 && a.score != null && (
                          <div className="mt-1 tabular-nums">
                            Target {a.target_pct.toFixed(1)}% → {a.projected_target_pct.toFixed(1)}% · {(a.required_bytes / 2 ** 30).toFixed(2)} GiB ·
                            Projected gap reduction {a.gap_reduction_pct_points.toFixed(2)} pp / {a.gap_reduction_iops.toFixed(2)} IOPS {a.minimum_gain_iops != null && `(minimum ${a.minimum_gain_iops.toFixed(2)})`} ·
                            Score {a.score.toFixed(4)} per GiB
                          </div>
                        )}
                      </div>
                    ))}
                    {(h.details?.realized || []).map((r: any, i: number) => (
                      <div key={`realized-${i}`} className="my-2 rounded bg-slate-50 p-2 dark:bg-slate-800 tabular-nums">
                        <strong>{r.project}/{r.instance_name} · measured result</strong>
                        {r.status !== 'measured' ? <div>{r.reason}</div> : (
                          <div>
                            Expected {r.expected_iops_gain.toFixed(1)} IOPS · absolute gap {r.absolute_gap_before.toFixed(1)} → {r.absolute_gap_after.toFixed(1)} ({r.absolute_gain_iops.toFixed(1)}) ·
                            relative {(r.relative_gap_before * 100).toFixed(1)}% → {(r.relative_gap_after * 100).toFixed(1)}% ·
                            total IOPS {r.total_iops_before.toFixed(1)} → {r.total_iops_after.toFixed(1)} ({r.total_iops_change.toFixed(1)})
                          </div>
                        )}
                      </div>
                    ))}
                  </details>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
