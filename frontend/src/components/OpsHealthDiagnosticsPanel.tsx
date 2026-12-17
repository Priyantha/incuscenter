import React, { useEffect, useState } from 'react';
import { HardDrive, RefreshCw, Download, CheckCircle2, AlertTriangle, Plus, Trash2, Sliders } from 'lucide-react';
import { api, formatBytes } from '../api';
import type { HostSnapshot } from '../types';

interface OpsHealthDiagnosticsPanelProps {
  snapshots: HostSnapshot[];
  isAdmin: boolean;
}

export const OpsHealthDiagnosticsPanel: React.FC<OpsHealthDiagnosticsPanelProps> = ({ snapshots, isAdmin }) => {
  const [groups, setGroups] = useState<Array<{
    id: string;
    name: string;
    description: string;
    required_driver: string;
    min_free_pct: number;
    members: Array<{ host_id: string; pool_name: string }>;
    total_bytes: number;
    used_bytes: number;
    compliant: boolean;
    violations: string[];
  }>>([]);
  const [gName, setGName] = useState('');
  const [gDriver, setGDriver] = useState('');
  const [gMinFree, setGMinFree] = useState(15);
  const [selectedPools, setSelectedPools] = useState<string[]>([]);

  const [updateInfo, setUpdateInfo] = useState<{
    current_version: string;
    latest_version: string;
    is_dev_build?: boolean;
    update_available: boolean;
    release_url?: string;
    error?: string;
  } | null>(null);
  const [retentionDays, setRetentionDays] = useState('7');
  const [settingsMsg, setSettingsMsg] = useState('');

  const loadAll = async () => {
    const [pgRes, upRes] = await Promise.all([
      api.listStoragePoolGroups().catch(() => ({ groups: [] })),
      api.updatePlannerCheck().catch(() => null),
    ]);
    setGroups(pgRes.groups || []);
    setUpdateInfo(upRes);
    if (isAdmin) {
      api
        .getAppSettings()
        .then((r) => {
          if (r.settings?.metric_retention_days) setRetentionDays(r.settings.metric_retention_days);
        })
        .catch(() => {});
    }
  };

  useEffect(() => {
    loadAll();
  }, []);

  const allPoolChoices = snapshots.flatMap((s) =>
    s.storage_pools.map((p) => ({
      key: `${s.host.id}|${p.name}`,
      label: `${s.host.name} / ${p.name} (${p.driver})`,
      host_id: s.host.id,
      pool_name: p.name,
    }))
  );

  return (
    <div className="space-y-4 text-xs">
      {/* Datastoreclusters & Storage Policy Compliance */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div>
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <HardDrive className="w-4 h-4 text-teal-600" /> Storage Pool Clusters &amp; Policy Compliance
          </h3>
          <p className="text-slate-500">
            Group storage pools across hosts into logical datastore clusters with driver and free-space compliance policies.
          </p>
        </div>

        {isAdmin && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (!gName.trim()) return;
              const members = selectedPools.map((k) => {
                const [host_id, pool_name] = k.split('|');
                return { host_id, pool_name };
              });
              await api.createStoragePoolGroup({
                name: gName.trim(),
                required_driver: gDriver.trim() || undefined,
                min_free_pct: gMinFree,
                members,
              });
              setGName('');
              setSelectedPools([]);
              loadAll();
            }}
            className="space-y-2 p-3 bg-slate-50 border border-slate-200 rounded-lg"
          >
            <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
              <input
                required
                placeholder="Cluster name (e.g. NVMe-Prod)"
                value={gName}
                onChange={(e) => setGName(e.target.value)}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              />
              <select
                value={gDriver}
                onChange={(e) => setGDriver(e.target.value)}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="">Any storage driver</option>
                <option value="zfs">Require ZFS</option>
                <option value="btrfs">Require Btrfs</option>
                <option value="ceph">Require Ceph</option>
                <option value="lvm">Require LVM</option>
                <option value="dir">Require Dir / NFS</option>
              </select>
              <input
                type="number"
                min={5}
                max={80}
                value={gMinFree}
                onChange={(e) => setGMinFree(Number(e.target.value))}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                title="Minimum free capacity percentage"
              />
              <button
                type="submit"
                className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" /> Create Pool Cluster
              </button>
            </div>
            <div className="flex flex-wrap gap-2 pt-1">
              {allPoolChoices.map((pc) => {
                const checked = selectedPools.includes(pc.key);
                return (
                  <label
                    key={pc.key}
                    className={`inline-flex items-center gap-1.5 px-2 py-1 rounded border cursor-pointer ${
                      checked ? 'bg-teal-50 border-teal-400 text-teal-900' : 'bg-white border-slate-200 text-slate-700'
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={(e) =>
                        setSelectedPools((prev) =>
                          e.target.checked ? [...prev, pc.key] : prev.filter((x) => x !== pc.key)
                        )
                      }
                    />
                    <span className="font-mono text-[11px]">{pc.label}</span>
                  </label>
                );
              })}
            </div>
          </form>
        )}

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
          {groups.length === 0 ? (
            <div className="text-slate-400">No storage pool clusters defined yet.</div>
          ) : (
            groups.map((g) => (
              <div key={g.id} className="border border-slate-200 rounded-lg p-3 space-y-1.5">
                <div className="flex items-center justify-between">
                  <div className="font-bold text-slate-900 flex items-center gap-1.5">
                    {g.compliant ? (
                      <CheckCircle2 className="w-4 h-4 text-emerald-600" />
                    ) : (
                      <AlertTriangle className="w-4 h-4 text-amber-600" />
                    )}
                    {g.name}
                  </div>
                  {isAdmin && (
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteStoragePoolGroup(g.id);
                        loadAll();
                      }}
                      className="text-red-600 hover:text-red-800 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
                <div className="text-slate-600">
                  Members: <strong>{g.members.length}</strong> · Policy: driver{' '}
                  <code className="font-mono">{g.required_driver || 'any'}</code>, min{' '}
                  <strong>{g.min_free_pct}%</strong> free
                </div>
                {g.total_bytes > 0 && (
                  <div className="text-slate-700 font-mono">
                    Aggregate capacity: {formatBytes(g.used_bytes)} / {formatBytes(g.total_bytes)}
                  </div>
                )}
                {g.violations.length > 0 && (
                  <ul className="list-disc pl-4 text-amber-800 space-y-0.5">
                    {g.violations.map((v, idx) => (
                      <li key={idx}>{v}</li>
                    ))}
                  </ul>
                )}
              </div>
            ))
          )}
        </div>
      </div>

      {/* Update Planner, Metrics Retention & Config Bundle Export */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <RefreshCw className="w-4 h-4 text-teal-600" /> IncusCenter Update Planner
            </h3>
            <button onClick={loadAll} className="text-teal-700 hover:underline font-semibold cursor-pointer">
              Check Now
            </button>
          </div>
          {updateInfo ? (
            <div className="space-y-1.5">
              <div className="flex items-center gap-3">
                <span>
                  Running: <strong className="font-mono">{updateInfo.current_version}</strong>
                </span>
                <span>
                  Latest Release: <strong className="font-mono">{updateInfo.latest_version}</strong>
                </span>
                <span
                  className={`px-2 py-0.5 rounded-full font-semibold ${
                    updateInfo.is_dev_build
                      ? 'bg-indigo-100 text-indigo-800'
                      : updateInfo.update_available
                        ? 'bg-amber-100 text-amber-800'
                        : 'bg-emerald-100 text-emerald-800'
                  }`}
                >
                  {updateInfo.is_dev_build
                    ? 'Dev / Main Build'
                    : updateInfo.update_available
                      ? 'Update Available'
                      : 'Up to Date'}
                </span>
              </div>
              {updateInfo.release_url && (
                <a
                  href={updateInfo.release_url}
                  target="_blank"
                  rel="noreferrer"
                  className="text-teal-700 hover:underline inline-block"
                >
                  View release notes &amp; binaries on GitHub →
                </a>
              )}
              {updateInfo.error && <div className="text-amber-700">{updateInfo.error}</div>}
            </div>
          ) : (
            <div className="text-slate-400">Checking GitHub Releases...</div>
          )}
        </div>

        {isAdmin && (
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Sliders className="w-4 h-4 text-teal-600" /> Telemetry Retention &amp; Config Profile
            </h3>
            {settingsMsg && (
              <div className="px-2.5 py-1 rounded bg-teal-50 border border-teal-200 text-teal-900">{settingsMsg}</div>
            )}
            <div className="flex flex-wrap items-center gap-3">
              <label className="font-semibold text-slate-700">Metrics Retention (days):</label>
              <input
                type="number"
                min={1}
                max={90}
                value={retentionDays}
                onChange={(e) => setRetentionDays(e.target.value)}
                className="w-20 px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <button
                type="button"
                onClick={async () => {
                  await api.saveAppSettings({ metric_retention_days: retentionDays });
                  setSettingsMsg(`Saved retention policy (${retentionDays} days).`);
                }}
                className="px-3 py-1 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                Save
              </button>
              <button
                type="button"
                onClick={async () => {
                  const bundle = await api.exportConfigBundle();
                  const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' });
                  const url = URL.createObjectURL(blob);
                  const a = document.createElement('a');
                  a.href = url;
                  a.download = `incuscenter-config-${new Date().toISOString().slice(0, 10)}.json`;
                  document.body.appendChild(a);
                  a.click();
                  a.remove();
                  URL.revokeObjectURL(url);
                }}
                className="inline-flex items-center gap-1 px-3 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" /> Export Config JSON
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
