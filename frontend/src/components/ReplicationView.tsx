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
  const [jobs, setJobs] = useState<ReplicationJob[]>([]);
  const [showNew, setShowNew] = useState(false);
  const [msg, setMsg] = useState('');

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
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
            <RefreshCw className="w-5 h-5 text-teal-600" /> Scheduled Cross-Host Replication (BK03 / BK04)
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
    </div>
  );
};
