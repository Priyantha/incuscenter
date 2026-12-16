import React, { useEffect, useState } from 'react';
import { Camera, RotateCcw, Trash2, AlertTriangle, RefreshCw, Plus, Clock, Save } from 'lucide-react';
import { api, formatBytes } from '../api';
import type { Instance, Role, Snapshot } from '../types';

interface SnapshotsTabProps {
  hostId: string;
  instance: Instance;
  userRole: Role;
  onRefresh: () => void;
}

export const SnapshotsTab: React.FC<SnapshotsTabProps> = ({ hostId, instance, userRole, onRefresh }) => {
  const [snapshots, setSnapshots] = useState<Snapshot[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [snapName, setSnapName] = useState('');
  const [expiresDays, setExpiresDays] = useState(7);
  const [stateful, setStateful] = useState(false);
  const [msg, setMsg] = useState<{ type: 'ok' | 'err'; text: string } | null>(null);
  const [schedCron, setSchedCron] = useState(
    instance.config['snapshots.schedule'] ?? instance.expanded_config['snapshots.schedule'] ?? ''
  );
  const [schedExpiry, setSchedExpiry] = useState(
    instance.config['snapshots.expiry'] ?? instance.expanded_config['snapshots.expiry'] ?? '14d'
  );
  const [schedPattern, setSchedPattern] = useState(
    instance.config['snapshots.pattern'] ?? instance.expanded_config['snapshots.pattern'] ?? 'snap-%d'
  );
  const [fsFreeze, setFsFreeze] = useState(true);
  const [preScript, setPreScript] = useState('');
  const [postScript, setPostScript] = useState('');
  const [hookMsg, setHookMsg] = useState('');

  const handleSaveSchedule = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setMsg(null);
    try {
      const cfg: Record<string, string> = {};
      const unset: string[] = [];
      if (schedCron.trim()) cfg['snapshots.schedule'] = schedCron.trim();
      else unset.push('snapshots.schedule');
      if (schedExpiry.trim()) cfg['snapshots.expiry'] = schedExpiry.trim();
      else unset.push('snapshots.expiry');
      if (schedPattern.trim()) cfg['snapshots.pattern'] = schedPattern.trim();
      else unset.push('snapshots.pattern');

      await api.updateInstanceConfig(hostId, instance.name, instance.project, {
        config: cfg,
        unset_keys: unset,
        etag: instance.etag,
      });
      setMsg({ type: 'ok', text: 'Automatic snapshot schedule saved.' });
      onRefresh();
    } catch (err) {
      setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Failed to save schedule' });
    } finally {
      setBusy(false);
    }
  };

  const canOperate = userRole === 'admin' || userRole === 'operator';
  const attachedVolumes = Object.entries(instance.expanded_devices ?? {}).filter(
    ([k, d]) => d.type === 'disk' && k !== 'root'
  );

  const load = async () => {
    setLoading(true);
    try {
      const res = await api.listSnapshots(hostId, instance.name, instance.project);
      setSnapshots(res.snapshots || []);
    } catch (err) {
      setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Failed to load snapshots' });
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
    api
      .getSnapshotHooks(hostId, instance.name, instance.project)
      .then((res) => {
        if (res.hooks) {
          setFsFreeze(res.hooks.fs_freeze);
          setPreScript(res.hooks.pre_script || '');
          setPostScript(res.hooks.post_script || '');
        }
      })
      .catch(() => {});
  }, [hostId, instance.name, instance.project]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setMsg(null);
    try {
      const res = await api.createSnapshot(hostId, instance.name, instance.project, snapName, stateful, expiresDays);
      setSnapName('');
      setMsg({ type: 'ok', text: `Snapshot "${res.snapshot}" created.` });
      await load();
      onRefresh();
    } catch (err) {
      setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Create snapshot failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleRestore = async (snap: Snapshot) => {
    const volWarn =
      attachedVolumes.length > 0
        ? `\n\nNote: Independent custom volumes (${attachedVolumes.map(([, d]) => d.source).join(', ')}) will NOT be rolled back by this instance snapshot.`
        : '';
    if (!window.confirm(`Restore ${instance.name} to snapshot "${snap.name}"?${volWarn}`)) return;
    setBusy(true);
    setMsg(null);
    try {
      await api.restoreSnapshot(hostId, instance.name, instance.project, snap.name, snap.stateful);
      setMsg({ type: 'ok', text: `Restored "${instance.name}" to snapshot "${snap.name}".` });
      onRefresh();
    } catch (err) {
      setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Restore failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (snap: Snapshot) => {
    if (!window.confirm(`Delete snapshot "${snap.name}"?`)) return;
    setBusy(true);
    setMsg(null);
    try {
      await api.deleteSnapshot(hostId, instance.name, instance.project, snap.name);
      setMsg({ type: 'ok', text: `Deleted snapshot "${snap.name}".` });
      await load();
      onRefresh();
    } catch (err) {
      setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Delete failed' });
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-4">
      {/* Independent custom volume scope warning (SN04, SN08, IC08) */}
      {attachedVolumes.length > 0 && (
        <div className="p-3 bg-amber-50 border border-amber-200 rounded-lg text-xs text-amber-900 flex items-start gap-2">
          <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5 text-amber-600" />
          <div>
            <strong>Snapshot Scope Notice:</strong> Instance snapshots cover the{' '}
            <strong>root disk</strong> only. Independent custom ZFS volumes attached to this workload (
            <span className="font-mono">{attachedVolumes.map(([, d]) => d.source).join(', ')}</span>) have their own
            lifecycle and are <strong>not</strong> rolled back when restoring an instance snapshot.
          </div>
        </div>
      )}

      {msg && (
        <div
          className={`p-3 rounded text-xs border ${
            msg.type === 'ok'
              ? 'bg-emerald-50 border-emerald-200 text-emerald-800'
              : 'bg-red-50 border-red-200 text-red-800'
          }`}
        >
          {msg.text}
        </div>
      )}

      {canOperate && (
        <form onSubmit={handleCreate} className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-end gap-3">
          <div className="flex-1 min-w-44">
            <label className="block text-xs font-semibold text-slate-600 mb-1">Snapshot Name (optional)</label>
            <input
              value={snapName}
              onChange={(e) => setSnapName(e.target.value)}
              placeholder="e.g. pre-upgrade-20261214"
              className="w-full px-3 py-1.5 text-xs border border-slate-300 rounded-md"
            />
          </div>
          <div className="w-32">
            <label className="block text-xs font-semibold text-slate-600 mb-1">Expiry (days)</label>
            <input
              type="number"
              min={0}
              max={365}
              value={expiresDays}
              onChange={(e) => setExpiresDays(Number(e.target.value))}
              className="w-full px-3 py-1.5 text-xs border border-slate-300 rounded-md"
            />
          </div>
          {instance.workload_kind === 'vm' && (
            <label className="flex items-center gap-1.5 text-xs font-medium text-slate-700 pb-1.5 cursor-pointer">
              <input type="checkbox" checked={stateful} onChange={(e) => setStateful(e.target.checked)} />
              Stateful (include RAM)
            </label>
          )}
          <button
            type="submit"
            disabled={busy}
            className="inline-flex items-center gap-1.5 px-4 py-1.5 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> Take Snapshot
          </button>
        </form>
      )}

      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <div className="px-4 py-2.5 border-b border-slate-200 flex items-center justify-between">
          <div className="text-sm font-bold text-slate-800 flex items-center gap-2">
            <Camera className="w-4 h-4 text-teal-600" /> Snapshot Timeline ({snapshots.length})
          </div>
          <button onClick={load} className="text-xs text-teal-700 hover:underline flex items-center gap-1 cursor-pointer">
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} /> Refresh
          </button>
        </div>

        <table className="w-full text-xs">
          <thead className="bg-slate-50 text-slate-600">
            <tr>
              <th className="text-left px-4 py-2">Snapshot</th>
              <th className="text-left px-4 py-2">Created</th>
              <th className="text-left px-4 py-2">Expires</th>
              <th className="text-left px-4 py-2">Mode</th>
              <th className="text-left px-4 py-2">Size</th>
              {canOperate && <th className="text-right px-4 py-2">Actions</th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {snapshots.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-4 py-8 text-center text-slate-400">
                  No snapshots exist for this instance yet.
                </td>
              </tr>
            ) : (
              snapshots.map((s) => (
                <tr key={s.name} className="hover:bg-slate-50">
                  <td className="px-4 py-2.5 font-mono font-semibold text-slate-900">{s.name}</td>
                  <td className="px-4 py-2.5 text-slate-600">{new Date(s.created_at).toLocaleString()}</td>
                  <td className="px-4 py-2.5 text-slate-500">
                    {s.expires_at ? new Date(s.expires_at).toLocaleDateString() : 'Never'}
                  </td>
                  <td className="px-4 py-2.5">
                    <span className="px-1.5 py-0.5 rounded bg-slate-100 text-slate-700 font-medium">
                      {s.stateful ? 'Stateful' : 'Disk-only'}
                    </span>
                  </td>
                  <td className="px-4 py-2.5 text-slate-600">{s.size_bytes > 0 ? formatBytes(s.size_bytes) : '—'}</td>
                  {canOperate && (
                    <td className="px-4 py-2.5 text-right space-x-2">
                      <button
                        disabled={busy}
                        onClick={async () => {
                          const targetName = window.prompt(
                            `Create a new instance cloned from snapshot "${s.name}":`,
                            `${instance.name}-${s.name.replace(/[^a-zA-Z0-9-]/g, '-')}`
                          );
                          if (!targetName?.trim()) return;
                          setBusy(true);
                          setMsg(null);
                          try {
                            await api.cloneFromSnapshot(hostId, instance.name, s.name, instance.project, {
                              target_name: targetName.trim(),
                            });
                            setMsg({ type: 'ok', text: `Cloning "${instance.name}/${s.name}" into new instance "${targetName.trim()}" (see Recent Tasks).` });
                          } catch (err) {
                            setMsg({ type: 'err', text: err instanceof Error ? err.message : 'Clone from snapshot failed' });
                          } finally {
                            setBusy(false);
                          }
                        }}
                        className="inline-flex items-center gap-1 px-2 py-1 text-[11px] font-semibold rounded border border-indigo-300 bg-indigo-50 text-indigo-800 hover:bg-indigo-100 cursor-pointer"
                        title="Create a new instance from this snapshot"
                      >
                        Clone
                      </button>
                      <button
                        disabled={busy}
                        onClick={() => handleRestore(s)}
                        className="inline-flex items-center gap-1 px-2 py-1 text-[11px] font-semibold rounded border border-teal-300 bg-teal-50 text-teal-800 hover:bg-teal-100 cursor-pointer"
                      >
                        <RotateCcw className="w-3 h-3" /> Restore
                      </button>
                      <button
                        disabled={busy}
                        onClick={() => handleDelete(s)}
                        className="inline-flex items-center gap-1 px-2 py-1 text-[11px] font-semibold rounded border border-red-200 bg-red-50 text-red-700 hover:bg-red-100 cursor-pointer"
                      >
                        <Trash2 className="w-3 h-3" /> Delete
                      </button>
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
      {canOperate && (
        <form onSubmit={handleSaveSchedule} className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5 text-xs">
          <div className="font-bold text-slate-800 flex items-center gap-1.5">
            <Clock className="w-4 h-4 text-teal-600" /> Automatic Snapshot Schedule & Retention
          </div>
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2.5 items-end">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Schedule (`snapshots.schedule`)</label>
              <input
                value={schedCron}
                onChange={(e) => setSchedCron(e.target.value)}
                placeholder="@daily or 0 3 * * * (empty = off)"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Retention (`snapshots.expiry`)</label>
              <input
                value={schedExpiry}
                onChange={(e) => setSchedExpiry(e.target.value)}
                placeholder="14d"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Naming Pattern</label>
              <input
                value={schedPattern}
                onChange={(e) => setSchedPattern(e.target.value)}
                placeholder="snap-%d"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <button
              type="submit"
              disabled={busy}
              className="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
            >
              <Save className="w-3.5 h-3.5" /> Save Schedule
            </button>
          </div>
        </form>
      )}

      {canOperate && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h4 className="text-sm font-bold text-slate-800">Guest-Consistent Snapshot Hooks</h4>
              <p className="text-slate-500">
                Quiesce filesystems (<code className="font-mono">sync &amp;&amp; fsfreeze</code>) and run custom pre/post database flush scripts automatically around snapshots.
              </p>
            </div>
            <button
              type="button"
              disabled={busy}
              onClick={async () => {
                setHookMsg('');
                try {
                  const res = await api.createConsistentSnapshot(hostId, instance.name, instance.project, '', stateful);
                  setHookMsg(`Consistent snapshot "${res.snapshot}" created. ${(res.hook_log || []).join(' · ')}`);
                  load();
                } catch (err) {
                  setHookMsg(err instanceof Error ? err.message : 'Consistent snapshot failed');
                }
              }}
              className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Take Consistent Snapshot Now
            </button>
          </div>
          {hookMsg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3 py-1.5 rounded">{hookMsg}</div>}
          <label className="inline-flex items-center gap-2 font-semibold text-slate-700 cursor-pointer">
            <input type="checkbox" checked={fsFreeze} onChange={(e) => setFsFreeze(e.target.checked)} />
            Sync &amp; Freeze Guest Filesystem (<code className="font-mono">fsfreeze</code>) during snapshot
          </label>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Pre-Snapshot Guest Script (optional)</label>
              <input
                value={preScript}
                onChange={(e) => setPreScript(e.target.value)}
                placeholder="e.g. pg_ctl ... or mysql -e 'FLUSH TABLES WITH READ LOCK'"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Post-Snapshot Guest Script (optional)</label>
              <input
                value={postScript}
                onChange={(e) => setPostScript(e.target.value)}
                placeholder="e.g. cleanup / unfreeze hook"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
          </div>
          <button
            type="button"
            onClick={async () => {
              await api.saveSnapshotHooks(hostId, instance.name, instance.project, {
                fs_freeze: fsFreeze,
                pre_script: preScript,
                post_script: postScript,
              });
              setHookMsg('Guest consistency hooks saved.');
            }}
            className="px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
          >
            Save Hooks
          </button>
        </div>
      )}
    </div>
  );
};
