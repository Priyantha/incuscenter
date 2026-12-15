import React, { useEffect, useMemo, useState } from 'react';
import {
  ArrowRightLeft,
  CheckCircle2,
  AlertTriangle,
  XCircle,
  Loader2,
  X,
  Server,
  ShieldCheck,
  Network as NetworkIcon,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import type {
  HostSnapshot,
  Instance,
  MigrationMode,
  MigrationPreflightResult,
  MigrationRequest,
} from '../types';

interface MigrateModalProps {
  sourceSnapshot: HostSnapshot;
  allSnapshots: HostSnapshot[];
  instance: Instance;
  onClose: () => void;
  onStarted: (taskId: string) => void;
}

export const MigrateModal: React.FC<MigrateModalProps> = ({
  sourceSnapshot,
  allSnapshots,
  instance,
  onClose,
  onStarted,
}) => {
  const isClustered = Boolean(
    sourceSnapshot.server_info?.environment?.server_clustered &&
      (sourceSnapshot.cluster_members?.length ?? 0) > 1
  );

  // Pick a sensible initial target host: another host if available, otherwise the same host (cluster or local clone)
  const initialTargetHost = useMemo(() => {
    if (isClustered) return sourceSnapshot;
    const other = allSnapshots.find((s) => s.host.id !== sourceSnapshot.host.id && s.host.status === 'online');
    return other || allSnapshots.find((s) => s.host.id !== sourceSnapshot.host.id) || sourceSnapshot;
  }, [allSnapshots, sourceSnapshot, isClustered]);

  const [targetHostId, setTargetHostId] = useState(initialTargetHost.host.id);
  const [targetMember, setTargetMember] = useState('');
  const [targetProject, setTargetProject] = useState(instance.project || 'default');
  const [targetName, setTargetName] = useState(
    initialTargetHost.host.id === sourceSnapshot.host.id && !isClustered ? `${instance.name}-copy` : instance.name
  );
  const [targetPool, setTargetPool] = useState(initialTargetHost.storage_pools[0]?.name || '');
  const [targetNetwork, setTargetNetwork] = useState('');
  const [mode, setMode] = useState<MigrationMode>(
    instance.type === 'virtual-machine' && instance.status === 'Running' ? 'live' : 'warm'
  );
  const [deleteSource, setDeleteSource] = useState(false); // Default safe: Copy/Clone first
  const [instanceOnly, setInstanceOnly] = useState(false);
  const [startTarget, setStartTarget] = useState(instance.status === 'Running');
  const [migrateCustomVolumes, setMigrateCustomVolumes] = useState(true);
  const [bwLimitMBps, setBwLimitMBps] = useState(0);

  const [preflight, setPreflight] = useState<MigrationPreflightResult | null>(null);
  const [checking, setChecking] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const targetSnapshot = useMemo(
    () => allSnapshots.find((s) => s.host.id === targetHostId) || sourceSnapshot,
    [allSnapshots, targetHostId, sourceSnapshot]
  );

  const targetClusterMembers = useMemo(() => {
    if (!targetSnapshot.server_info?.environment?.server_clustered) return [];
    return (targetSnapshot.cluster_members || []).filter(
      (m) => !(targetHostId === sourceSnapshot.host.id && m.server_name === instance.location)
    );
  }, [targetSnapshot, targetHostId, sourceSnapshot.host.id, instance.location]);

  // Update pool/member defaults whenever target host changes
  useEffect(() => {
    const pools = targetSnapshot.storage_pools || [];
    if (pools.length > 0 && !pools.some((p) => p.name === targetPool)) {
      setTargetPool(pools[0].name);
    }
    if (targetClusterMembers.length > 0) {
      setTargetMember((prev) =>
        targetClusterMembers.some((m) => m.server_name === prev) ? prev : targetClusterMembers[0].server_name
      );
    } else {
      setTargetMember('');
    }
    if (targetHostId === sourceSnapshot.host.id && targetClusterMembers.length === 0 && targetName === instance.name) {
      setTargetName(`${instance.name}-copy`);
    } else if (targetHostId !== sourceSnapshot.host.id && targetName === `${instance.name}-copy`) {
      setTargetName(instance.name);
    }
  }, [targetHostId, targetSnapshot]);

  const buildRequest = (): MigrationRequest => ({
    source_host_id: sourceSnapshot.host.id,
    source_project: instance.project || 'default',
    instance_name: instance.name,
    target_host_id: targetHostId,
    target_member: targetMember || undefined,
    target_project: targetProject || 'default',
    target_name: targetName.trim() || instance.name,
    target_pool: targetPool,
    target_network: targetNetwork || undefined,
    mode,
    delete_source: deleteSource,
    instance_only: instanceOnly,
    start_target: startTarget,
    migrate_custom_volumes: migrateCustomVolumes,
    bandwidth_limit_mbps: bwLimitMBps > 0 ? bwLimitMBps : undefined,
  });

  // Auto-run pre-flight checks whenever parameters change
  useEffect(() => {
    let cancelled = false;
    const timer = setTimeout(async () => {
      setChecking(true);
      setError('');
      try {
        const res = await api.migrationPreflight(buildRequest());
        if (!cancelled) setPreflight(res);
      } catch (err) {
        if (!cancelled) {
          setPreflight(null);
          setError(err instanceof Error ? err.message : 'Pre-flight check failed');
        }
      } finally {
        if (!cancelled) setChecking(false);
      }
    }, 200);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [
    targetHostId,
    targetMember,
    targetProject,
    targetName,
    targetPool,
    targetNetwork,
    mode,
    deleteSource,
    instanceOnly,
    startTarget,
    migrateCustomVolumes,
  ]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!preflight?.ready) return;
    setSubmitting(true);
    setError('');
    try {
      const res = await api.migrationExecute(buildRequest());
      onStarted(res.task.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to start migration');
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 bg-slate-900/50 backdrop-blur-[1px] flex items-center justify-center p-4">
      <div className="bg-white rounded-xl shadow-2xl border border-slate-200 w-full max-w-2xl max-h-[90vh] flex flex-col overflow-hidden">
        {/* Header */}
        <div className="px-5 py-4 border-b border-slate-200 flex items-center justify-between bg-slate-50">
          <div>
            <h3 className="text-base font-bold text-slate-900 flex items-center gap-2">
              <ArrowRightLeft className="w-4 h-4 text-teal-600" />
              Migrate Workload (vMotion) — <span className="font-mono text-teal-800">{instance.name}</span>
            </h3>
            <p className="text-xs text-slate-500 mt-0.5">
              Source: <span className="font-semibold text-slate-700">{sourceSnapshot.host.name}</span>
              {instance.location && instance.location !== 'none' ? ` (${instance.location})` : ''} ·{' '}
              {instance.workload_kind.toUpperCase()} · {instance.status}
            </p>
          </div>
          <button
            onClick={onClose}
            className="p-1 text-slate-400 hover:text-slate-700 rounded cursor-pointer"
            title="Close"
          >
            <X className="w-5 h-5" />
          </button>
        </div>

        {/* Body */}
        <form onSubmit={handleSubmit} className="p-5 space-y-4 overflow-y-auto text-xs">
          {/* Transport path badge */}
          {preflight && (
            <div
              className={`rounded-lg px-3.5 py-2.5 border flex items-center justify-between gap-2 ${
                preflight.transport_path === 'cluster_native'
                  ? 'bg-indigo-50 border-indigo-200 text-indigo-900'
                  : 'bg-teal-50 border-teal-200 text-teal-900'
              }`}
            >
              <div className="flex items-center gap-2 font-semibold">
                <ShieldCheck className="w-4 h-4 shrink-0" />
                {preflight.transport_path === 'cluster_native'
                  ? 'Native Incus Cluster Migration'
                  : 'IncusCenter SSH/mTLS WebSocket Relay (Zero Exposed Ports)'}
              </div>
              {preflight.storage_method && (
                <span className="font-mono text-[11px] px-2 py-0.5 rounded bg-white/80 border border-current/20">
                  {preflight.storage_method}
                </span>
              )}
            </div>
          )}

          {/* Target Host & Member */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1 flex items-center gap-1">
                <Server className="w-3.5 h-3.5 text-slate-400" /> Target Host / Cluster
              </label>
              <select
                value={targetHostId}
                onChange={(e) => setTargetHostId(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white text-slate-800"
              >
                {allSnapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>
                    {s.host.name}
                    {s.server_info?.environment?.server_clustered ? ' [Cluster]' : ''}
                    {s.host.id === sourceSnapshot.host.id ? ' (current)' : ''} — {s.host.status}
                  </option>
                ))}
              </select>
            </div>

            {targetClusterMembers.length > 0 ? (
              <div>
                <label className="block font-semibold text-slate-700 mb-1">Target Cluster Member</label>
                <select
                  value={targetMember}
                  onChange={(e) => setTargetMember(e.target.value)}
                  className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white text-slate-800"
                >
                  {targetClusterMembers.map((m) => (
                    <option key={m.server_name} value={m.server_name}>
                      {m.server_name} ({m.status})
                    </option>
                  ))}
                </select>
              </div>
            ) : (
              <div>
                <label className="block font-semibold text-slate-700 mb-1">Target Instance Name</label>
                <input
                  value={targetName}
                  onChange={(e) => setTargetName(e.target.value)}
                  required
                  className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono text-slate-800"
                />
              </div>
            )}
          </div>

          {/* Storage Pool, Project (MI08) & Network mapping */}
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Target Project (MI08)</label>
              <select
                value={targetProject}
                onChange={(e) => setTargetProject(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white text-slate-800 font-mono"
              >
                {(targetSnapshot.projects?.length ? targetSnapshot.projects : [{ name: 'default' }]).map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Target Storage Pool</label>
              <select
                value={targetPool}
                onChange={(e) => setTargetPool(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white text-slate-800"
              >
                {(targetSnapshot.storage_pools || []).map((p) => {
                  const free =
                    p.space_total_bytes && p.space_used_bytes !== null
                      ? formatBytes(p.space_total_bytes - p.space_used_bytes)
                      : 'unknown free';
                  return (
                    <option key={p.name} value={p.name}>
                      {p.name} ({p.driver}) — {free} free
                    </option>
                  );
                })}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1 flex items-center gap-1">
                <NetworkIcon className="w-3.5 h-3.5 text-slate-400" /> Target Network (eth0 override, optional)
              </label>
              <select
                value={targetNetwork}
                onChange={(e) => setTargetNetwork(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white text-slate-800"
              >
                <option value="">Keep source network config / profile default</option>
                {(targetSnapshot.networks || []).map((n) => (
                  <option key={n.name} value={n.name}>
                    {n.name} ({n.type}
                    {n.config?.['ipv4.address'] ? ` · ${n.config['ipv4.address']}` : ''})
                  </option>
                ))}
              </select>
            </div>
          </div>

          {/* Migration Mode */}
          <div>
            <label className="block font-semibold text-slate-700 mb-1.5">Migration Strategy</label>
            <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
              {[
                {
                  id: 'warm' as MigrationMode,
                  title: 'Warm Migration',
                  sub: 'Pre-copy while running → brief stop → delta sync (~2–10s downtime). Best for containers.',
                },
                {
                  id: 'live' as MigrationMode,
                  title: 'Live Migration (vMotion)',
                  sub: 'Zero-downtime QEMU live RAM + disk cutover for VMs (requires migration.stateful=true).',
                },
                {
                  id: 'cold' as MigrationMode,
                  title: 'Cold Transfer / Clone',
                  sub: 'Single-pass copy or stop-move-start. Simplest and works for all workloads.',
                },
              ].map((opt) => (
                <button
                  type="button"
                  key={opt.id}
                  onClick={() => setMode(opt.id)}
                  className={`text-left p-2.5 rounded-lg border transition cursor-pointer ${
                    mode === opt.id
                      ? 'border-teal-600 bg-teal-50/70 ring-1 ring-teal-600'
                      : 'border-slate-200 hover:border-slate-300 bg-white'
                  }`}
                >
                  <div className="font-bold text-slate-900">{opt.title}</div>
                  <div className="text-[11px] text-slate-600 mt-0.5 leading-snug">{opt.sub}</div>
                </button>
              ))}
            </div>
          </div>

          {/* Options */}
          <div className="flex flex-wrap items-center gap-5 bg-slate-50 border border-slate-200 rounded-lg px-3.5 py-2.5">
            {preflight?.transport_path !== 'cluster_native' && (
              <>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                  <input
                    type="checkbox"
                    checked={migrateCustomVolumes}
                    onChange={(e) => setMigrateCustomVolumes(e.target.checked)}
                  />
                  Migrate attached custom volumes (MI09)
                </label>
              </>
            )}
            {preflight?.transport_path !== 'cluster_native' && (
              <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                <input
                  type="checkbox"
                  checked={deleteSource}
                  onChange={(e) => setDeleteSource(e.target.checked)}
                  className="rounded border-slate-300"
                />
                Move (delete source after verified cutover)
              </label>
            )}
            <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
              <input
                type="checkbox"
                checked={startTarget}
                onChange={(e) => setStartTarget(e.target.checked)}
                className="rounded border-slate-300"
              />
              Start workload on target
            </label>
            <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
              <input
                type="checkbox"
                checked={instanceOnly}
                onChange={(e) => setInstanceOnly(e.target.checked)}
                className="rounded border-slate-300"
              />
              Skip snapshots (instance only)
            </label>
            <label className="inline-flex items-center gap-1.5 font-medium text-slate-800">
              <span>Throttle (MB/s, MI10):</span>
              <input
                type="number"
                min={0}
                max={2000}
                value={bwLimitMBps}
                onChange={(e) => setBwLimitMBps(Number(e.target.value))}
                className="w-20 px-2 py-0.5 border border-slate-300 rounded bg-white font-mono"
                title="0 = unlimited"
              />
            </label>
          </div>

          {/* Pre-flight Checks */}
          <div className="border border-slate-200 rounded-lg overflow-hidden">
            <div className="bg-slate-50 px-3.5 py-2 border-b border-slate-200 flex items-center justify-between">
              <span className="font-bold text-slate-700">Pre-flight Verification</span>
              {checking && (
                <span className="inline-flex items-center gap-1 text-slate-500">
                  <Loader2 className="w-3.5 h-3.5 animate-spin" /> Checking...
                </span>
              )}
            </div>
            <div className="divide-y divide-slate-100">
              {error && (
                <div className="p-3 bg-red-50 text-red-800 flex items-start gap-2">
                  <XCircle className="w-4 h-4 shrink-0 mt-0.5" />
                  <span>{error}</span>
                </div>
              )}
              {preflight?.checks.map((c) => (
                <div key={`${c.code}-${c.title}`} className="px-3.5 py-2 flex items-start gap-2.5">
                  {c.status === 'ok' ? (
                    <CheckCircle2 className="w-4 h-4 text-emerald-600 shrink-0 mt-0.5" />
                  ) : c.status === 'warn' ? (
                    <AlertTriangle className="w-4 h-4 text-amber-500 shrink-0 mt-0.5" />
                  ) : (
                    <XCircle className="w-4 h-4 text-red-600 shrink-0 mt-0.5" />
                  )}
                  <div>
                    <span className="font-semibold text-slate-800">{c.title}:</span>{' '}
                    <span className="text-slate-600">{c.message}</span>
                  </div>
                </div>
              ))}
            </div>
          </div>

          {/* Footer actions */}
          <div className="flex items-center justify-end gap-2 pt-2 border-t border-slate-200">
            <button
              type="button"
              onClick={onClose}
              className="px-3.5 py-2 rounded-md border border-slate-300 bg-white hover:bg-slate-50 text-slate-700 font-semibold cursor-pointer"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={checking || submitting || !preflight?.ready}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-md bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
            >
              {submitting ? <Loader2 className="w-4 h-4 animate-spin" /> : <ArrowRightLeft className="w-4 h-4" />}
              {deleteSource || preflight?.transport_path === 'cluster_native' ? 'Start Migration' : 'Start Copy / Clone'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
