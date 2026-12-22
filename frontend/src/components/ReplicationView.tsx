import React, { useEffect, useState } from 'react';
import { RefreshCw, Plus, Play, Trash2, CheckCircle2, XCircle, Clock, ShieldCheck } from 'lucide-react';
import { api, formatBytes, formatRelativeTime } from '../api';
import type { HostSnapshot, ReplicationJob, Role } from '../types';

interface ReplicationViewProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

export const ReplicationView: React.FC<ReplicationViewProps> = ({ snapshots, userRole, onRefreshTasks }) => {
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const [subTab, setSubTab] = useState<'center' | 'replication'>('center');
  const [jobs, setJobs] = useState<ReplicationJob[]>([]);
  const [showNew, setShowNew] = useState(false);
  const [msg, setMsg] = useState('');

  // Unified Off-Host Backup & Restore Center state
  const [centerSummary, setCenterSummary] = useState({ virtual_machines: 0, containers: 0, oci_containers: 0, policies: 0, recent_runs: 0 });
  const [offHostPolicies, setOffHostPolicies] = useState<Array<{
    id: string; name: string; host_id: string; project: string; instance_name: string;
    workload_kind: string; target_type: string; target_path: string; interval_hours: number;
    retention_count: number; last_status: string; last_run_at?: string;
  }>>([]);
  const [offHostRuns, setOffHostRuns] = useState<Array<{
    id: string; policy_id: string; host_id: string; project: string; instance_name: string;
    workload_kind: string; artifact_path: string; sha256: string; size_bytes: number;
    status: string; message: string; created_at: string;
  }>>([]);
  const [newPol, setNewPol] = useState({
    name: '', host_id: snapshots[0]?.host.id || '', project: 'default', instance_name: '',
    workload_kind: 'container', target_type: 'local_dir', target_path: '/var/backups/incuscenter',
    interval_hours: 24, retention_count: 7,
  });

  const loadCenter = async () => {
    try {
      const res = await fetch('/api/v1/backups/center', { credentials: 'include' });
      const data = await res.json().catch(() => ({}));
      if (res.ok) {
        setCenterSummary(data.summary || { virtual_machines: 0, containers: 0, oci_containers: 0, policies: 0, recent_runs: 0 });
        setOffHostPolicies(data.policies || []);
        setOffHostRuns(data.runs || []);
      }
    } catch { /* ignore */ }
  };

  const [sourceHostId, setSourceHostId] = useState(snapshots[0]?.host.id || '');
  const [instanceName, setInstanceName] = useState('');
  const [targetHostId, setTargetHostId] = useState(snapshots[1]?.host.id || snapshots[0]?.host.id || '');
  const [targetName, setTargetName] = useState('');
  const [targetPool, setTargetPool] = useState('');
  const [intervalMinutes, setIntervalMinutes] = useState(1440);
  const [instanceOnly, setInstanceOnly] = useState(false);

  const loadJobs = async () => {
    try {
      const res = await api.listReplicationJobs();
      setJobs(res.jobs || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadJobs();
    void loadCenter();
  }, []);

  const srcSnap = snapshots.find((s) => s.host.id === sourceHostId) || snapshots[0];
  const dstSnap = snapshots.find((s) => s.host.id === targetHostId) || snapshots[0];
  const hostNameById = new Map(snapshots.map((s) => [s.host.id, s.host.name]));

  useEffect(() => {
    if (dstSnap && dstSnap.storage_pools.length > 0 && !dstSnap.storage_pools.some((p) => p.name === targetPool)) {
      setTargetPool(dstSnap.storage_pools[0].name);
    }
  }, [targetHostId, dstSnap]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
    try {
      await api.createReplicationJob({
        source_host_id: sourceHostId,
        source_project: 'default',
        instance_name: instanceName,
        target_host_id: targetHostId,
        target_project: 'default',
        target_name: targetName.trim() || `${instanceName}-replica`,
        target_pool: targetPool,
        interval_minutes: intervalMinutes,
        instance_only: instanceOnly,
        enabled: true,
      });
      setShowNew(false);
      setInstanceName('');
      setTargetName('');
      setMsg('Replication schedule created.');
      loadJobs();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create replication job');
    }
  };

  const handleRunNow = async (job: ReplicationJob) => {
    setMsg('');
    try {
      const res = await api.runReplicationJob(job.id);
      setMsg(`Replication "${job.name}" started (task ${res.task.id}). Track progress in Recent Tasks.`);
      onRefreshTasks();
      setTimeout(loadJobs, 2000);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to start replication');
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex items-center gap-2 border-b border-slate-200 pb-2">
        <button
          onClick={() => setSubTab('center')}
          className={`px-3 py-1.5 rounded-md text-xs font-semibold cursor-pointer ${subTab === 'center' ? 'bg-[#087363] text-white' : 'bg-white border border-slate-300 text-slate-700'}`}
        >
          Unified Backup & Restore Center (VMs / LXC / OCI)
        </button>
        <button
          onClick={() => setSubTab('replication')}
          className={`px-3 py-1.5 rounded-md text-xs font-semibold cursor-pointer ${subTab === 'replication' ? 'bg-[#087363] text-white' : 'bg-white border border-slate-300 text-slate-700'}`}
        >
          Replication Schedules ({jobs.length})
        </button>
      </div>

      {subTab === 'center' && (
        <div className="space-y-4">
          <div className="grid grid-cols-2 md:grid-cols-5 gap-3 text-xs">
            <div className="bg-white border border-slate-200 rounded-lg p-3"><div className="text-slate-500">VMs</div><div className="text-lg font-bold">{centerSummary.virtual_machines}</div></div>
            <div className="bg-white border border-slate-200 rounded-lg p-3"><div className="text-slate-500">LXC Containers</div><div className="text-lg font-bold">{centerSummary.containers}</div></div>
            <div className="bg-white border border-slate-200 rounded-lg p-3"><div className="text-slate-500">OCI Containers</div><div className="text-lg font-bold">{centerSummary.oci_containers}</div></div>
            <div className="bg-white border border-slate-200 rounded-lg p-3"><div className="text-slate-500">Off-Host Policies</div><div className="text-lg font-bold">{centerSummary.policies}</div></div>
            <div className="bg-white border border-slate-200 rounded-lg p-3"><div className="text-slate-500">Verified Runs</div><div className="text-lg font-bold">{centerSummary.recent_runs}</div></div>
          </div>

          {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 rounded-lg px-3 py-2 text-xs">{msg}</div>}

          {canOperate && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5 text-xs">
              <div className="font-bold text-slate-800">Create Scheduled Off-Host Backup Policy (Retention + SHA-256)</div>
              <div className="grid grid-cols-2 md:grid-cols-4 gap-2">
                <input placeholder="Policy name" value={newPol.name} onChange={(e) => setNewPol({ ...newPol, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300" />
                <select value={newPol.host_id} onChange={(e) => setNewPol({ ...newPol, host_id: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300">
                  {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
                </select>
                <select value={newPol.instance_name} onChange={(e) => {
                  const snap = snapshots.find((s) => s.host.id === newPol.host_id);
                  const inst = snap?.instances.find((i) => i.name === e.target.value);
                  const kind = inst?.workload_kind === 'oci' ? 'oci' : (inst?.type || 'container');
                  setNewPol({ ...newPol, instance_name: e.target.value, project: inst?.project || 'default', workload_kind: kind });
                }} className="px-2 py-1.5 rounded border border-slate-300">
                  <option value="">Select VM / LXC / OCI...</option>
                  {(snapshots.find((s) => s.host.id === newPol.host_id)?.instances || []).map((i) => (
                    <option key={`${i.project}/${i.name}`} value={i.name}>{i.name} ({i.workload_kind || i.type})</option>
                  ))}
                </select>
                <select value={newPol.target_type} onChange={(e) => setNewPol({ ...newPol, target_type: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300">
                  <option value="local_dir">Local Directory</option>
                  <option value="nfs_path">NFS Mount Path</option>
                  <option value="s3_compatible">S3-Compatible (planned)</option>
                </select>
                <input placeholder="Target path (/var/backups/incuscenter)" value={newPol.target_path} onChange={(e) => setNewPol({ ...newPol, target_path: e.target.value })} className="col-span-2 px-2 py-1.5 rounded border border-slate-300 font-mono" />
                <input type="number" min={1} value={newPol.retention_count} onChange={(e) => setNewPol({ ...newPol, retention_count: Number(e.target.value) || 7 })} placeholder="Retention count" className="px-2 py-1.5 rounded border border-slate-300" title="Number of archives to keep" />
                <button
                  disabled={!newPol.name || !newPol.instance_name}
                  onClick={async () => {
                    setMsg('');
                    const res = await fetch('/api/v1/backups/center/policies', {
                      method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(newPol),
                    });
                    const d = await res.json().catch(() => ({}));
                    if (!res.ok) { setMsg(d.error || `HTTP ${res.status}`); return; }
                    setMsg(`Created off-host backup policy "${newPol.name}".`);
                    setNewPol({ ...newPol, name: '' });
                    void loadCenter();
                  }}
                  className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer disabled:opacity-40"
                >
                  Add Backup Policy
                </button>
              </div>
            </div>
          )}

          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden text-xs">
            <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 font-bold text-slate-800">Off-Host Backup Policies ({offHostPolicies.length})</div>
            <table className="w-full">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-3 py-2">Policy</th>
                  <th className="text-left px-3 py-2">Workload</th>
                  <th className="text-left px-3 py-2">Target</th>
                  <th className="text-left px-3 py-2">Retention</th>
                  <th className="text-left px-3 py-2">Status</th>
                  <th className="text-right px-3 py-2">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {offHostPolicies.map((p) => (
                  <tr key={p.id}>
                    <td className="px-3 py-2 font-semibold">{p.name}</td>
                    <td className="px-3 py-2 font-mono">{p.instance_name} <span className="text-slate-400">({p.workload_kind})</span></td>
                    <td className="px-3 py-2 font-mono">{p.target_type}: {p.target_path}</td>
                    <td className="px-3 py-2">Keep {p.retention_count} · every {p.interval_hours}h</td>
                    <td className="px-3 py-2">{p.last_status}</td>
                    <td className="px-3 py-2 text-right space-x-1.5">
                      {canOperate && (
                        <>
                          <button onClick={async () => {
                            setMsg(`Running backup for ${p.instance_name}...`);
                            const res = await fetch(`/api/v1/backups/center/policies/${encodeURIComponent(p.id)}/run`, { method: 'POST', credentials: 'include' });
                            const d = await res.json().catch(() => ({}));
                            setMsg(res.ok ? `Archived ${p.instance_name} (${formatBytes(d.size_bytes || 0)}, SHA-256 verified).` : (d.error || `HTTP ${res.status}`));
                            void loadCenter();
                          }} className="px-2 py-1 rounded bg-slate-800 text-white font-semibold cursor-pointer">Run Now</button>
                          <button onClick={async () => {
                            await fetch(`/api/v1/backups/center/policies/${encodeURIComponent(p.id)}`, { method: 'DELETE', credentials: 'include' });
                            void loadCenter();
                          }} className="px-2 py-1 rounded border border-red-300 text-red-700 cursor-pointer">Delete</button>
                        </>
                      )}
                    </td>
                  </tr>
                ))}
                {offHostPolicies.length === 0 && <tr><td colSpan={6} className="px-3 py-4 text-center text-slate-400">No off-host backup policies configured yet.</td></tr>}
              </tbody>
            </table>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden text-xs">
            <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 font-bold text-slate-800">Backup Archives & One-Click Restore-as-Copy (`X-Incus-copy: true`)</div>
            <table className="w-full">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-3 py-2">Instance</th>
                  <th className="text-left px-3 py-2">Size</th>
                  <th className="text-left px-3 py-2">SHA-256</th>
                  <th className="text-left px-3 py-2">Status</th>
                  <th className="text-right px-3 py-2">Restore</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {offHostRuns.map((run) => (
                  <tr key={run.id}>
                    <td className="px-3 py-2 font-mono">{run.instance_name} <span className="text-slate-400">({run.workload_kind})</span></td>
                    <td className="px-3 py-2">{formatBytes(run.size_bytes)}</td>
                    <td className="px-3 py-2 font-mono text-[11px]">{run.sha256 ? `${run.sha256.slice(0, 14)}…` : '-'}</td>
                    <td className="px-3 py-2">{run.status}</td>
                    <td className="px-3 py-2 text-right">
                      {canOperate && run.status === 'success' && (
                        <button onClick={async () => {
                          const targetName = window.prompt(`Restore ${run.instance_name} as new copy (X-Incus-copy: true):`, `${run.instance_name}-restore`);
                          if (!targetName?.trim()) return;
                          setMsg(`Verifying SHA-256 & restoring ${targetName.trim()}...`);
                          const res = await fetch(`/api/v1/backups/center/runs/${encodeURIComponent(run.id)}/restore-copy`, {
                            method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/json' },
                            body: JSON.stringify({ target_name: targetName.trim() }),
                          });
                          const d = await res.json().catch(() => ({}));
                          setMsg(res.ok ? `Restored "${targetName.trim()}" as copy (SHA-256 verified).` : (d.error || `HTTP ${res.status}`));
                          onRefreshTasks();
                        }} className="px-2.5 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                          Restore as Copy
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
                {offHostRuns.length === 0 && <tr><td colSpan={5} className="px-3 py-4 text-center text-slate-400">No backup runs recorded yet.</td></tr>}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {subTab === 'replication' && (
      <>
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
            <RefreshCw className="w-5 h-5 text-teal-600" /> Scheduled Cross-Host Replication
          </h2>
          <p className="text-xs text-slate-500 mt-0.5">
            Automated incremental <code className="font-mono">--refresh</code> replication between Incus hosts via the
            IncusCenter SSH/mTLS relay (zero exposed ports).
          </p>
        </div>
        {canOperate && (
          <button
            onClick={() => setShowNew((v) => !v)}
            className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
          >
            <Plus className="w-4 h-4" /> New Replication Job
          </button>
        )}
      </div>

      {msg && <div className="text-xs bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2.5 rounded-lg">{msg}</div>}

      {showNew && canOperate && (
        <form onSubmit={handleCreate} className="bg-white border border-teal-200 rounded-lg p-4 space-y-3 text-xs shadow-sm">
          <h3 className="font-bold text-slate-900 text-sm">Schedule Incremental Replication</h3>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Source Host</label>
              <select
                value={sourceHostId}
                onChange={(e) => {
                  setSourceHostId(e.target.value);
                  setInstanceName('');
                }}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>
                    {s.host.name}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Source Workload</label>
              <select
                required
                value={instanceName}
                onChange={(e) => {
                  setInstanceName(e.target.value);
                  if (!targetName) setTargetName(`${e.target.value}-replica`);
                }}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                <option value="">Select instance...</option>
                {(srcSnap?.instances || []).map((i) => (
                  <option key={i.name} value={i.name}>
                    {i.name} ({i.workload_kind})
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Target Host</label>
              <select
                value={targetHostId}
                onChange={(e) => setTargetHostId(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>
                    {s.host.name}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Replica Name on Target</label>
              <input
                required
                value={targetName}
                onChange={(e) => setTargetName(e.target.value)}
                placeholder="app-db-replica"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Target Storage Pool</label>
              <select
                value={targetPool}
                onChange={(e) => setTargetPool(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                {(dstSnap?.storage_pools || []).map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name} ({p.driver})
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Schedule Interval</label>
              <select
                value={intervalMinutes}
                onChange={(e) => setIntervalMinutes(Number(e.target.value))}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                <option value={60}>Every 1 hour</option>
                <option value={360}>Every 6 hours</option>
                <option value={720}>Every 12 hours</option>
                <option value={1440}>Daily (24 hours)</option>
                <option value={10080}>Weekly (7 days)</option>
              </select>
            </div>
          </div>

          <div className="flex items-center justify-between pt-2">
            <label className="inline-flex items-center gap-2 cursor-pointer text-slate-700 font-medium">
              <input type="checkbox" checked={instanceOnly} onChange={(e) => setInstanceOnly(e.target.checked)} />
              Skip snapshots (instance only)
            </label>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={() => setShowNew(false)}
                className="px-3 py-1.5 rounded border border-slate-300 bg-white font-semibold cursor-pointer"
              >
                Cancel
              </button>
              <button
                type="submit"
                className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                Save Schedule
              </button>
            </div>
          </div>
        </form>
      )}

      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <table className="w-full text-xs">
          <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
            <tr>
              <th className="text-left px-4 py-2.5">Replication Pair</th>
              <th className="text-left px-4 py-2.5">Interval</th>
              <th className="text-left px-4 py-2.5">Last Sync</th>
              <th className="text-left px-4 py-2.5">Status</th>
              <th className="text-left px-4 py-2.5">Last Transfer</th>
              {canOperate && <th className="text-right px-4 py-2.5">Actions</th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {jobs.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-4 py-8 text-center text-slate-400">
                  <ShieldCheck className="w-6 h-6 mx-auto mb-1 text-slate-300" />
                  No scheduled replication jobs yet. Click <strong>New Replication Job</strong> to set up automated
                  off-host replicas.
                </td>
              </tr>
            ) : (
              jobs.map((j) => (
                <tr key={j.id} className="hover:bg-slate-50">
                  <td className="px-4 py-2.5">
                    <div className="font-semibold text-slate-900">
                      {hostNameById.get(j.source_host_id) || j.source_host_id} /{' '}
                      <span className="font-mono text-teal-700">{j.instance_name}</span>
                    </div>
                    <div className="text-[11px] text-slate-500">
                      → {hostNameById.get(j.target_host_id) || j.target_host_id} /{' '}
                      <span className="font-mono">{j.target_name}</span> ({j.target_pool || 'default'})
                    </div>
                  </td>
                  <td className="px-4 py-2.5 text-slate-700">
                    <span className="inline-flex items-center gap-1">
                      <Clock className="w-3.5 h-3.5 text-slate-400" />
                      {j.interval_minutes >= 1440
                        ? `${Math.round(j.interval_minutes / 1440)}d`
                        : `${Math.round(j.interval_minutes / 60)}h`}
                    </span>
                  </td>
                  <td className="px-4 py-2.5 text-slate-500">{formatRelativeTime(j.last_run_at)}</td>
                  <td className="px-4 py-2.5">
                    {j.last_status === 'succeeded' ? (
                      <span className="inline-flex items-center gap-1 text-emerald-700 font-semibold">
                        <CheckCircle2 className="w-3.5 h-3.5" /> Synced
                      </span>
                    ) : j.last_status === 'failed' ? (
                      <span className="inline-flex items-center gap-1 text-red-700 font-semibold" title={j.last_error}>
                        <XCircle className="w-3.5 h-3.5" /> Failed
                      </span>
                    ) : (
                      <span className="text-slate-500 font-medium">{j.last_status}</span>
                    )}
                    {j.last_error && <div className="text-[10px] text-red-600 truncate max-w-xs">{j.last_error}</div>}
                  </td>
                  <td className="px-4 py-2.5 tabular-nums text-slate-700">
                    {j.last_bytes > 0 ? formatBytes(j.last_bytes) : '—'}
                  </td>
                  {canOperate && (
                    <td className="px-4 py-2.5 text-right whitespace-nowrap">
                      <button
                        onClick={() => handleRunNow(j)}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-800 font-semibold mr-1.5 cursor-pointer"
                        title="Run incremental replication now"
                      >
                        <Play className="w-3 h-3" /> Run Now
                      </button>
                      <button
                        onClick={async () => {
                          if (window.confirm(`Delete replication job "${j.name}"? (Existing replica on target is kept.)`)) {
                            await api.deleteReplicationJob(j.id);
                            loadJobs();
                          }
                        }}
                        className="p-1 text-red-600 hover:text-red-800 cursor-pointer"
                        title="Delete schedule"
                      >
                        <Trash2 className="w-4 h-4" />
                      </button>
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
      </>
      )}
    </div>
  );
};
