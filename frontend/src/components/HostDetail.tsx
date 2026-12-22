import React, { useEffect, useState } from 'react';
import {
  Server,
  RefreshCw,
  HardDrive,
  Network as NetworkIcon,
  Cpu,
  AlertTriangle,
  Box,
  Layers,
  Monitor,
  Info,
  Plus,
  Trash2,
  Disc,
  Download,
  Upload,
} from 'lucide-react';
import { api, formatBytes, formatRelativeTime } from '../api';
import type { HostSnapshot, IncusImage, Instance, Role } from '../types';
import { MetricsCharts } from './MetricsCharts';
import { CreateWorkloadModal } from './CreateWorkloadModal';
import { ImportVMModal } from './ImportVMModal';
import { StorageBucketsPanel } from './StorageBucketsPanel';
import { OVNAdvancedPanel } from './OVNAdvancedPanel';
import { HostTrafficAndLACPPanel } from './HostTrafficAndLACPPanel';
import { HostOSPanel } from './HostOSPanel';
import { IncusOSPanel } from './IncusOSPanel';
import { HardwareProfilesPanel } from './HardwareProfilesPanel';
import {
  HostCapabilitiesAndAdminSection,
  HostRoutedNetworkSection,
  HostVolumeFileToolsSection,
  HostImageLibrarySyncSection,
  HostProjectRestrictionsSection,
} from './HostPlatformSections';

interface HostDetailProps {
  snapshot: HostSnapshot;
  allSnapshots?: HostSnapshot[];
  userRole?: Role;
  canSync: boolean;
  onSync: () => void;
  onSelectInstance: (inst: Instance) => void;
}

export const HostDetail: React.FC<HostDetailProps> = ({ snapshot, allSnapshots = [], userRole = 'viewer', canSync, onSync, onSelectInstance }) => {
  const [tab, setTab] = useState<'summary' | 'monitor' | 'workloads' | 'storage' | 'networks' | 'images' | 'projects' | 'host_os'>('summary');
  const [showCreateWorkload, setShowCreateWorkload] = useState(false);
  const [showImportVM, setShowImportVM] = useState(false);
  const [selectedInsts, setSelectedInsts] = useState<string[]>([]);
  const [bulkMsg, setBulkMsg] = useState('');
  const [newProjName, setNewProjName] = useState('');
  const [newProjDesc, setNewProjDesc] = useState('');
  const [newProjCPU, setNewProjCPU] = useState('');
  const [newProjMem, setNewProjMem] = useState('');
  const [newProjDisk, setNewProjDisk] = useState('');
  const [impactProfile, setImpactProfile] = useState('');
  const [impactKey, setImpactKey] = useState('');
  const [impactResult, setImpactResult] = useState<{
    profile: string;
    affected_count: number;
    affected: Array<{ instance_name: string; project: string; status: string; profile_order: string; local_override: boolean; effective_value: string }>;
  } | null>(null);
  const [showCreateVol, setShowCreateVol] = useState(false);
  const [showCreatePool, setShowCreatePool] = useState(false);
  const [newPoolName, setNewPoolName] = useState('');
  const [newPoolDriver, setNewPoolDriver] = useState('zfs');
  const [newPoolSource, setNewPoolSource] = useState('');
  const [newPoolSize, setNewPoolSize] = useState('50GiB');
  const [showCreateNet, setShowCreateNet] = useState(false);
  const [newNetName, setNewNetName] = useState('');
  const [newNetType, setNewNetType] = useState('bridge');
  const [newNetSubnet, setNewNetSubnet] = useState('auto');
  const [inspectNet, setInspectNet] = useState<string | null>(null);
  const [netLeases, setNetLeases] = useState<Array<{ hostname: string; hwaddr: string; address: string; type: string }>>([]);
  const [netForwards, setNetForwards] = useState<
    Array<{ listen_address: string; description: string; ports: Array<{ protocol: string; listen_port: string; target_port: string; target_address: string }> }>
  >([]);
  const [netACLs, setNetACLs] = useState<Array<{ name: string; description: string; used_by?: string[] }>>([]);
  const [newACLName, setNewACLName] = useState('');
  const [newACLDesc, setNewACLDesc] = useState('');
  const [joinToken, setJoinToken] = useState('');
  const [volPool, setVolPool] = useState(snapshot.storage_pools[0]?.name || '');
  const [volName, setVolName] = useState('');
  const [volType, setVolType] = useState<'filesystem' | 'block'>('filesystem');
  const [volSize, setVolSize] = useState('10GiB');
  const [volDesc, setVolDesc] = useState('');
  const [volMsg, setVolMsg] = useState('');
  const [images, setImages] = useState<IncusImage[]>([]);
  const [loadingImages, setLoadingImages] = useState(false);
  const [hwDevices, setHwDevices] = useState<{ resources?: Record<string, any>; pci_owner?: Record<string, string> } | null>(null);
  const { host } = snapshot;

  const running = snapshot.instances.filter((i) => i.status === 'Running').length;
  const memUsed = snapshot.resources?.memory?.used ?? null;
  const memTotal = snapshot.resources?.memory?.total ?? null;
  const poolDriverByName = new Map(snapshot.storage_pools.map((p) => [p.name, p.driver]));
  const memPct = memUsed !== null && memTotal ? Math.round((memUsed / memTotal) * 100) : null;

  const loadImages = async () => {
    setLoadingImages(true);
    try {
      const res = await api.listImages(host.id, 'default');
      setImages(res.images || []);
    } catch {
      /* ignore */
    } finally {
      setLoadingImages(false);
    }
  };

  useEffect(() => {
    if (tab === 'summary') {
      api
        .hostHardwareDevices(host.id)
        .then((r) => setHwDevices(r))
        .catch(() => setHwDevices(null));
    }
    if (tab === 'images') loadImages();
    if (tab === 'networks') {
      api
        .listNetworkACLs(host.id)
        .then((r) => setNetACLs(r.acls || []))
        .catch(() => setNetACLs([]));
    }
  }, [tab, host.id]);

  const handleCreateVolume = async (e: React.FormEvent) => {
    e.preventDefault();
    setVolMsg('');
    try {
      await api.createStorageVolume(host.id, volPool || snapshot.storage_pools[0]?.name || 'default', {
        name: volName.trim(),
        content_type: volType,
        size: volSize.trim() || undefined,
        description: volDesc.trim() || undefined,
      });
      setVolName('');
      setVolDesc('');
      setShowCreateVol(false);
      setVolMsg('Custom storage volume created.');
      onSync();
    } catch (err) {
      setVolMsg(err instanceof Error ? err.message : 'Failed to create volume');
    }
  };

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-4">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <div className="text-xs text-slate-500">
              {host.location} · <span className="uppercase font-semibold">{host.environment_tag}</span>
            </div>
            <div className="flex items-center gap-2.5 mt-1">
              <Server className="w-5 h-5 text-teal-700" />
              <h2 className="text-xl font-bold text-slate-900">{host.name}</h2>
              <span
                className={`px-2 py-0.5 text-xs font-semibold rounded-full ${
                  host.status === 'online'
                    ? 'bg-emerald-100 text-emerald-800'
                    : 'bg-red-100 text-red-800'
                }`}
              >
                {host.status}
              </span>
              <span className="px-2 py-0.5 text-xs font-mono bg-slate-100 text-slate-700 rounded border border-slate-200">
                {(snapshot.server_info?.environment as { server?: string } | undefined)?.server === 'lxd' ||
                (host.socket_path || '').toLowerCase().includes('lxd')
                  ? 'LXD'
                  : 'Incus'}{' '}
                {host.incus_version || 'Unknown'}
              </span>
              <span className="px-2 py-0.5 text-xs font-mono bg-slate-100 text-slate-600 rounded">
                {host.transport_type}
              </span>
              {snapshot.is_incus_os && (
                <span className="px-2 py-0.5 text-xs font-semibold bg-indigo-100 text-indigo-800 border border-indigo-200 rounded">
                  IncusOS {snapshot.incus_os_version || ''}
                </span>
              )}
            </div>
            {host.description && <p className="text-xs text-slate-600 mt-1">{host.description}</p>}
          </div>

          <div className="flex items-center gap-2.5">
            <div className="text-right text-xs text-slate-500 mr-1">
              <div>Last synced: {formatRelativeTime(host.last_seen_at)}</div>
              <div className="font-mono text-[11px]">{host.endpoint}</div>
            </div>
            {canSync && (
              <>
                <button
                  onClick={() => setShowCreateWorkload(true)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> New VM / LXC
                </button>
                <button
                  onClick={() => setShowImportVM(true)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 cursor-pointer"
                  title="Import OVA / VMDK / QCOW2 / RAW virtual machine"
                >
                  <Upload className="w-3.5 h-3.5" /> Import VM
                </button>
                <label
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-indigo-300 bg-indigo-50 hover:bg-indigo-100 text-indigo-900 cursor-pointer"
                  title="Import / restore an Incus backup archive (.tar.gz / .tar.zst / .tar.xz)"
                >
                  <Upload className="w-3.5 h-3.5" /> Import Backup
                  <input
                    type="file"
                    accept=".tar,.gz,.tgz,.zst,.xz,.bz2"
                    className="hidden"
                    onChange={async (e) => {
                      const file = e.target.files?.[0];
                      e.target.value = '';
                      if (!file) return;
                      const defaultName = file.name.replace(/\.(tar\.(gz|zst|xz|bz2)|tgz|tar)$/i, '').replace(/[^a-zA-Z0-9-]/g, '-');
                      const targetName = window.prompt('Target instance name (leave blank to use name inside archive):', defaultName) ?? '';
                      const defaultPool = snapshot.storage_pools[0]?.name || 'default';
                      const targetPool = window.prompt('Target storage pool:', defaultPool) ?? defaultPool;
                      try {
                        await api.importInstanceBackupArchive(host.id, file, {
                          project: 'default',
                          name: targetName.trim() || undefined,
                          pool: targetPool.trim() || undefined,
                        });
                        window.alert(`Backup archive "${file.name}" imported successfully.`);
                        onSync();
                      } catch (err) {
                        window.alert(err instanceof Error ? err.message : 'Backup archive import failed');
                      }
                    }}
                  />
                </label>
                <button
                  onClick={onSync}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 text-slate-700 cursor-pointer"
                >
                  <RefreshCw className="w-3.5 h-3.5" /> Resync
                </button>
              </>
            )}
          </div>
        </div>

        {host.last_error && (
          <div className="mt-3 p-3 bg-red-50 border border-red-200 rounded-lg text-xs text-red-800 flex items-center gap-2">
            <AlertTriangle className="w-4 h-4 shrink-0" />
            <span>
              <strong>Host unreachable:</strong> {host.last_error} (showing last known inventory from{' '}
              {formatRelativeTime(host.last_seen_at)})
            </span>
          </div>
        )}

        <div className="flex gap-6 border-t border-slate-200 mt-4 pt-2 -mb-4 overflow-x-auto">
          {[
            { id: 'summary', label: 'Summary' },
            { id: 'monitor', label: 'Monitor' },
            { id: 'workloads', label: `Workloads (${snapshot.instances.length})` },
            { id: 'storage', label: `Storage (${snapshot.volumes.length})` },
            { id: 'networks', label: `Networks (${snapshot.networks.length})` },
            { id: 'images', label: 'Images' },
            { id: 'projects', label: `Projects & Profiles (${snapshot.projects.length})` },
            { id: 'host_os', label: snapshot.is_incus_os ? 'IncusOS System' : 'Host OS & Firewall' },
          ].map((t) => (
            <button
              key={t.id}
              onClick={() => setTab(t.id as typeof tab)}
              className={`pb-2.5 text-sm font-semibold border-b-2 transition whitespace-nowrap cursor-pointer ${
                tab === t.id
                  ? 'border-teal-600 text-teal-800'
                  : 'border-transparent text-slate-500 hover:text-slate-800'
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {tab === 'summary' && (
        <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
              <Cpu className="w-4 h-4 text-teal-600" /> Hardware & OS
            </div>
            <dl className="grid grid-cols-2 gap-y-2 text-xs">
              <dt className="text-slate-500">CPU</dt>
              <dd className="font-medium text-slate-800">
                {snapshot.resources?.cpu.total ?? '—'} threads ({snapshot.resources?.cpu.architecture || '—'})
              </dd>
              <dt className="text-slate-500">Driver / Storage</dt>
              <dd className="font-medium text-slate-800 truncate">
                {snapshot.server_info?.environment.driver || '—'} · {snapshot.server_info?.environment.storage || '—'}
              </dd>
              <dt className="text-slate-500">OS / Kernel</dt>
              <dd className="font-medium text-slate-800">
                {snapshot.server_info?.environment.os_name || '—'} ·{' '}
                {snapshot.server_info?.environment.kernel_version || '—'}
              </dd>
              <dt className="text-slate-500">Workloads</dt>
              <dd className="font-medium text-slate-800">
                {running} running / {snapshot.instances.length} total
              </dd>
              <dt className="text-slate-500">API Extensions</dt>
              <dd className="font-medium text-slate-800">{host.api_extensions?.length ?? 0} advertised</dd>
              {snapshot.server_info?.environment?.server_clustered && (
                <>
                  <dt className="text-slate-500">Cluster Quorum</dt>
                  <dd className="font-semibold text-indigo-800">
                    {(() => {
                      const voters = (snapshot.cluster_members || []).filter((m) => m.database);
                      const onlineVoters = voters.filter((m) => m.status.toLowerCase() === 'online');
                      const needed = Math.floor(voters.length / 2) + 1;
                      return `${onlineVoters.length}/${voters.length} DB voters (quorum ≥ ${needed})`;
                    })()}
                  </dd>
                </>
              )}
            </dl>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
              <Server className="w-4 h-4 text-teal-600" /> Host Memory
            </div>
            <div className="text-2xl font-bold text-slate-900 tabular-nums">
              {formatBytes(memUsed)}{' '}
              <span className="text-sm font-normal text-slate-500">/ {formatBytes(memTotal)}</span>
            </div>
            <div className="w-full h-2.5 bg-slate-200 rounded-full overflow-hidden">
              <div
                className={`h-full ${memPct && memPct > 85 ? 'bg-amber-500' : 'bg-teal-600'}`}
                style={{ width: `${memPct ?? 0}%` }}
              />
            </div>
            <p className="text-xs text-slate-500">
              Actual host RAM consumption is kept strictly separate from summed container/VM limits.
            </p>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
              <HardDrive className="w-4 h-4 text-teal-600" /> Storage Pools
            </div>
            <div className="space-y-3">
              {snapshot.storage_pools.map((p) => {
                const pct =
                  p.space_used_bytes !== null && p.space_total_bytes
                    ? Math.round((p.space_used_bytes / p.space_total_bytes) * 100)
                    : null;
                return (
                  <div key={p.name} className="space-y-1">
                    <div className="flex justify-between text-xs">
                      <span className="font-semibold text-slate-800">
                        {p.name} <span className="font-mono text-slate-500">({p.driver})</span>
                      </span>
                      <span className="tabular-nums text-slate-600">
                        {formatBytes(p.space_used_bytes)} / {formatBytes(p.space_total_bytes)}
                      </span>
                    </div>
                    <div className="w-full h-2 bg-slate-200 rounded-full overflow-hidden">
                      <div
                        className={`h-full ${pct && pct > 80 ? 'bg-amber-500' : 'bg-teal-600'}`}
                        style={{ width: `${pct ?? 0}%` }}
                      />
                    </div>
                  </div>
                );
              })}
            </div>
          </div>

          {snapshot.server_info?.environment?.server_clustered && (snapshot.cluster_members?.length ?? 0) > 0 && (
            <div className="lg:col-span-3 bg-white border border-indigo-200 rounded-lg p-4 space-y-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="font-bold text-slate-900 text-sm">
                  Native Incus Cluster Members & Maintenance Mode
                </div>
                {canSync && (
                  <button
                    onClick={async () => {
                      const mName = window.prompt('New cluster member server name (generates one-time join token):');
                      if (!mName?.trim()) return;
                      try {
                        const res = await api.createClusterJoinToken(host.id, mName.trim());
                        setJoinToken(res.token);
                      } catch (err) {
                        window.alert(err instanceof Error ? err.message : 'Failed to generate join token');
                      }
                    }}
                    className="px-3 py-1 rounded bg-indigo-600 hover:bg-indigo-700 text-white font-semibold cursor-pointer"
                  >
                    + Generate Join Token
                  </button>
                )}
              </div>
              {joinToken && (
                <div className="p-2.5 bg-slate-900 text-teal-300 font-mono rounded break-all">
                  <div className="text-[10px] text-slate-400 mb-1">One-time join token (not logged):</div>
                  {joinToken}
                </div>
              )}
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2.5">
                {(snapshot.cluster_members || []).map((m) => (
                  <div key={m.server_name} className="border border-slate-200 rounded p-3 flex flex-col justify-between gap-2">
                    <div>
                      <div className="font-bold text-slate-900 flex items-center justify-between">
                        <span>{m.server_name}</span>
                        <span className={`px-1.5 py-0.5 rounded text-[10px] font-semibold ${m.status === 'Online' ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>
                          {m.status}
                        </span>
                      </div>
                      <div className="text-[11px] text-slate-500 mt-0.5">
                        {m.database ? 'Database Voter' : 'Worker'} · {m.architecture}
                      </div>
                    </div>
                    {canSync && (
                      <div className="flex gap-1.5 pt-1">
                        <button
                          onClick={async () => {
                            if (!window.confirm(`Evacuate all workloads from cluster member "${m.server_name}" (Maintenance Mode)?`)) return;
                            await api.setClusterMemberState(host.id, m.server_name, 'evacuate');
                            onSync();
                          }}
                          className="flex-1 px-2 py-1 rounded border border-amber-300 bg-amber-50 hover:bg-amber-100 text-amber-900 font-semibold cursor-pointer"
                        >
                          Evacuate
                        </button>
                        <button
                          onClick={async () => {
                            if (!window.confirm(`Restore workloads back to cluster member "${m.server_name}"?`)) return;
                            await api.setClusterMemberState(host.id, m.server_name, 'restore');
                            onSync();
                          }}
                          className="flex-1 px-2 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
                        >
                          Restore
                        </button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* Physical Hardware: GPUs, PCI, USB & Physical NICs (HO04, GP01, GP04, HW09) */}
          {hwDevices?.resources && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-bold text-slate-800 flex items-center gap-2">
                  <Cpu className="w-4 h-4 text-teal-600" /> Physical Hardware, GPUs, PCI & NICs
                </h3>
                <span className="text-[11px] text-slate-500">
                  Live host resources &amp; exclusive PCI ownership map
                </span>
              </div>
              <div className="grid grid-cols-1 lg:grid-cols-3 gap-3">
                {/* GPUs */}
                <div className="border border-slate-200 rounded p-3 space-y-1.5">
                  <div className="font-semibold text-slate-700">
                    GPUs ({hwDevices.resources.gpu?.cards?.length || 0})
                  </div>
                  {(hwDevices.resources.gpu?.cards || []).length === 0 ? (
                    <div className="text-slate-400">No discrete GPUs reported.</div>
                  ) : (
                    (hwDevices.resources.gpu.cards as any[]).map((g, idx) => {
                      const owner = g.pci_address ? hwDevices.pci_owner?.[g.pci_address] : undefined;
                      return (
                        <div key={idx} className="p-2 rounded bg-slate-50 border border-slate-100">
                          <div className="font-medium text-slate-900 truncate">
                            {g.vendor || ''} {g.product || g.driver || 'GPU'}
                          </div>
                          <div className="flex items-center justify-between text-[11px] text-slate-500 font-mono mt-0.5">
                            <span>{g.pci_address || '—'}</span>
                            <span className={owner ? 'text-amber-700 font-semibold' : 'text-emerald-700'}>
                              {owner ? `In use: ${owner}` : 'Available'}
                            </span>
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>

                {/* Physical NICs */}
                <div className="border border-slate-200 rounded p-3 space-y-1.5">
                  <div className="font-semibold text-slate-700">
                    Physical NICs ({hwDevices.resources.network?.cards?.length || 0})
                  </div>
                  {(hwDevices.resources.network?.cards || []).length === 0 ? (
                    <div className="text-slate-400">No physical NICs reported.</div>
                  ) : (
                    (hwDevices.resources.network.cards as any[]).slice(0, 8).map((n, idx) => {
                      const owner = n.pci_address ? hwDevices.pci_owner?.[n.pci_address] : undefined;
                      return (
                        <div key={idx} className="p-2 rounded bg-slate-50 border border-slate-100">
                          <div className="font-medium text-slate-900 truncate">
                            {n.product || n.driver || 'NIC'} {n.ports?.[0]?.id ? `(${n.ports[0].id})` : ''}
                          </div>
                          <div className="flex items-center justify-between text-[11px] text-slate-500 font-mono mt-0.5">
                            <span>{n.pci_address || n.driver || '—'}</span>
                            <span className={owner ? 'text-amber-700 font-semibold' : 'text-slate-500'}>
                              {owner ? `Passthrough: ${owner}` : n.ports?.[0]?.link_detected ? 'Link Up' : 'Host'}
                            </span>
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>

                {/* PCI, USB & Physical Storage Disks */}
                <div className="border border-slate-200 rounded p-3 space-y-1.5">
                  <div className="font-semibold text-slate-700">
                    PCI ({hwDevices.resources.pci?.devices?.length || 0}), USB ({hwDevices.resources.usb?.devices?.length || 0}) &amp; Disks ({hwDevices.resources.storage?.disks?.length || 0})
                  </div>
                  {(hwDevices.resources.storage?.disks || []).length > 0 && (
                    <div className="space-y-1 pb-1 border-b border-slate-100">
                      {(hwDevices.resources.storage.disks as any[]).slice(0, 6).map((d, idx) => (
                        <div key={`disk-${idx}`} className="flex items-center justify-between text-[11px] px-2 py-1 rounded bg-slate-50">
                          <span className="truncate mr-2 font-mono">
                            {d.id} · {d.model || d.type || 'disk'}
                          </span>
                          <span className="text-slate-600 shrink-0 font-mono">
                            {d.size ? formatBytes(d.size) : '—'}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}
                  {(hwDevices.resources.pci?.devices || []).length === 0 && (hwDevices.resources.usb?.devices || []).length === 0 ? (
                    <div className="text-slate-400">No passthrough PCI/USB devices reported.</div>
                  ) : (
                    <div className="max-h-36 overflow-auto space-y-1">
                      {(hwDevices.resources.pci?.devices || []).slice(0, 10).map((p: any, idx: number) => {
                        const owner = p.pci_address ? hwDevices.pci_owner?.[p.pci_address] : undefined;
                        return (
                          <div key={`pci-${idx}`} className="flex items-center justify-between text-[11px] px-2 py-1 rounded bg-slate-50">
                            <span className="truncate mr-2" title={`${p.vendor || ''} ${p.product || ''}`}>
                              <span className="font-mono text-slate-500">{p.pci_address}</span> {p.product || p.driver || 'PCI'}
                            </span>
                            <span className={`shrink-0 ${owner ? 'text-amber-700 font-semibold' : 'text-emerald-700'}`}>
                              {owner ? owner : 'Free'}
                            </span>
                          </div>
                        );
                      })}
                      {(hwDevices.resources.usb?.devices || []).slice(0, 6).map((u: any, idx: number) => (
                        <div key={`usb-${idx}`} className="flex items-center justify-between text-[11px] px-2 py-1 rounded bg-slate-50">
                          <span className="truncate mr-2">
                            <span className="font-mono text-slate-500">USB {u.vendor_id}:{u.product_id}</span> {u.product || 'USB Device'}
                          </span>
                          <span className="text-slate-500 shrink-0">Bus {u.bus_address}</span>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            </div>
          )}
          <HostCapabilitiesAndAdminSection hostId={host.id} userRole={userRole} />
        </div>
      )}

      {tab === 'monitor' && <MetricsCharts hostId={host.id} />}

      {tab === 'workloads' && (
        <div className="space-y-2.5">
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              {canSync && selectedInsts.length > 0 && (
                <>
                  <span className="font-semibold text-teal-900 bg-teal-50 border border-teal-200 px-2.5 py-1 rounded">
                    {selectedInsts.length} selected
                  </span>
                  {(['start', 'stop', 'restart', 'snapshot'] as const).map((act) => (
                    <button
                      key={act}
                      onClick={async () => {
                        if (!window.confirm(`Run bulk "${act}" on ${selectedInsts.length} selected workload(s)?`)) return;
                        setBulkMsg('');
                        try {
                          const res = await api.bulkInstanceAction(host.id, { action: act, instances: selectedInsts });
                          const ok = res.results.filter((r) => r.status === 'succeeded').length;
                          const fail = res.results.length - ok;
                          setBulkMsg(`Bulk ${act}: ${ok} succeeded${fail > 0 ? `, ${fail} failed` : ''}.`);
                          setSelectedInsts([]);
                          onSync();
                        } catch (err) {
                          setBulkMsg(err instanceof Error ? err.message : 'Bulk action failed');
                        }
                      }}
                      className="px-2.5 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold capitalize cursor-pointer"
                    >
                      Bulk {act}
                    </button>
                  ))}
                </>
              )}
              {bulkMsg && <span className="text-teal-800 font-medium">{bulkMsg}</span>}
            </div>
            <button
              onClick={() => {
                const header = 'Name,Type,Status,vCPU,RAMLimit,Description\n';
                const rows = snapshot.instances
                  .map((i) =>
                    [
                      i.name,
                      i.workload_kind,
                      i.status,
                      i.expanded_config['limits.cpu'] || '',
                      i.expanded_config['limits.memory'] || '',
                      (i.description || '').replace(/,/g, ';'),
                    ].join(',')
                  )
                  .join('\n');
                const blob = new Blob([header + rows], { type: 'text/csv;charset=utf-8' });
                const url = URL.createObjectURL(blob);
                const a = document.createElement('a');
                a.href = url;
                a.download = `${host.name}-workloads.csv`;
                a.click();
                URL.revokeObjectURL(url);
              }}
              className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              title="Export visible workloads list as CSV"
            >
              <Download className="w-3.5 h-3.5" /> Export CSV
            </button>
          </div>
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                {canSync && (
                  <th className="w-8 px-3 py-2.5">
                    <input
                      type="checkbox"
                      checked={selectedInsts.length > 0 && selectedInsts.length === snapshot.instances.length}
                      onChange={(e) =>
                        setSelectedInsts(e.target.checked ? snapshot.instances.map((i) => i.name) : [])
                      }
                    />
                  </th>
                )}
                <th className="text-left px-4 py-2.5">Name</th>
                <th className="text-left px-4 py-2.5">Type</th>
                <th className="text-left px-4 py-2.5">Status</th>
                <th className="text-left px-4 py-2.5">IP Address</th>
                <th className="text-left px-4 py-2.5">vCPU</th>
                <th className="text-left px-4 py-2.5">RAM Used / Limit</th>
                <th className="text-left px-4 py-2.5">Storage Used / Quota</th>
                <th className="text-left px-4 py-2.5">Description</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {snapshot.instances.map((inst) => {
                const ip =
                  Object.entries(inst.state?.network ?? {})
                    .filter(([k]) => k !== 'lo')
                    .flatMap(([, n]) => n.addresses || [])
                    .find((a) => a.family === 'inet')?.address || '—';
                const diskEntries = Object.entries(inst.state?.disk ?? {});
                const rootDisk = inst.state?.disk?.root;
                const rootPoolName = inst.expanded_devices?.root?.pool;
                const rootPoolDriver = rootPoolName ? poolDriverByName.get(rootPoolName) : undefined;
                const rootUsageValid = rootDisk && rootDisk.usage >= 0;
                const extraDisks = diskEntries.filter(([k]) => k !== 'root');
                const extraUsed = extraDisks.reduce((sum, [, d]) => sum + (d.usage > 0 ? d.usage : 0), 0);
                const rootQuotaLabel =
                  rootDisk && rootDisk.total > 0
                    ? formatBytes(rootDisk.total)
                    : inst.expanded_devices?.root?.size || '—';
                return (
                  <tr
                    key={`${inst.project}/${inst.name}`}
                    onClick={() => onSelectInstance(inst)}
                    className="hover:bg-teal-50/40 cursor-pointer"
                  >
                    {canSync && (
                      <td className="px-3 py-2.5" onClick={(e) => e.stopPropagation()}>
                        <input
                          type="checkbox"
                          checked={selectedInsts.includes(inst.name)}
                          onChange={(e) =>
                            setSelectedInsts((prev) =>
                              e.target.checked ? [...prev, inst.name] : prev.filter((n) => n !== inst.name)
                            )
                          }
                        />
                      </td>
                    )}
                    <td className="px-4 py-2.5 font-semibold text-teal-800">{inst.name}</td>
                    <td className="px-4 py-2.5">
                      <span className="inline-flex items-center gap-1 font-medium text-slate-700">
                        {inst.workload_kind === 'vm' ? (
                          <Monitor className="w-3.5 h-3.5 text-indigo-600" />
                        ) : inst.workload_kind === 'oci' ? (
                          <Box className="w-3.5 h-3.5 text-cyan-600" />
                        ) : (
                          <Layers className="w-3.5 h-3.5 text-teal-600" />
                        )}
                        {inst.workload_kind.toUpperCase()}
                      </span>
                    </td>
                    <td className="px-4 py-2.5">
                      <span
                        className={`px-2 py-0.5 rounded-full font-semibold ${
                          inst.status === 'Running'
                            ? 'bg-emerald-100 text-emerald-800'
                            : 'bg-slate-200 text-slate-700'
                        }`}
                      >
                        {inst.status}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">{ip}</td>
                    <td className="px-4 py-2.5">{inst.expanded_config['limits.cpu'] || '—'}</td>
                    <td className="px-4 py-2.5 tabular-nums">
                      {formatBytes(inst.state?.memory?.usage)} / {inst.expanded_config['limits.memory'] || '—'}
                    </td>
                    <td className="px-4 py-2.5 tabular-nums">
                      {rootUsageValid ? (
                        <div>
                          <div className="font-medium text-slate-800">
                            {formatBytes(rootDisk.usage)} / {rootQuotaLabel}
                          </div>
                          {extraDisks.length > 0 && (
                            <div className="text-[10px] text-slate-500">
                              +{extraDisks.length} vol ({formatBytes(extraUsed)})
                            </div>
                          )}
                        </div>
                      ) : (
                        <span
                          className="inline-flex items-center gap-1 text-slate-400"
                          title={
                            rootPoolDriver === 'dir'
                              ? "Per-volume usage is not reported by the Incus 'dir' driver without local ext4/XFS project quotas (unavailable on NFS mounts)."
                              : 'Disk usage not reported by Incus for this instance.'
                          }
                        >
                          {rootDisk && rootDisk.usage < 0 ? 'Unknown' : '—'} / {rootQuotaLabel}
                          {rootPoolDriver === 'dir' && <Info className="w-3 h-3 text-slate-400" />}
                        </span>
                      )}
                    </td>
                    <td className="px-4 py-2.5 text-slate-500 truncate max-w-xs">{inst.description}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        </div>
      )}

      {tab === 'storage' && (() => {
        const dirPoolsWithoutUsage = Array.from(
          new Set(
            snapshot.volumes
              .filter((v) => (v.usage_bytes === null || v.usage_bytes < 0) && poolDriverByName.get(v.pool) === 'dir')
              .map((v) => v.pool)
          )
        );
        return (
          <div className="space-y-3">
            {canSync && (
              <div className="flex items-center justify-between">
                <div className="text-xs text-slate-500">
                  {volMsg && <span className="text-teal-800 font-medium">{volMsg}</span>}
                </div>
                <div className="flex items-center gap-2">
                  <button
                    onClick={() => setShowCreatePool((v) => !v)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 text-slate-700 cursor-pointer"
                  >
                    <Plus className="w-3.5 h-3.5" /> Create Pool
                  </button>
                  <button
                    onClick={() => setShowCreateVol((v) => !v)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
                  >
                    <Plus className="w-3.5 h-3.5" /> Create Custom Volume
                  </button>
                </div>
              </div>
            )}

            {showCreatePool && canSync && (
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  setVolMsg('');
                  try {
                    const cfg: Record<string, string> = {};
                    if (newPoolSource.trim()) cfg.source = newPoolSource.trim();
                    if (!newPoolSource.trim() && newPoolSize.trim() && newPoolDriver !== 'dir') cfg.size = newPoolSize.trim();
                    await api.createStoragePool(host.id, { name: newPoolName.trim(), driver: newPoolDriver, config: cfg });
                    setNewPoolName('');
                    setNewPoolSource('');
                    setShowCreatePool(false);
                    setVolMsg('Storage pool created.');
                    onSync();
                  } catch (err) {
                    setVolMsg(err instanceof Error ? err.message : 'Failed to create pool');
                  }
                }}
                className="bg-white border border-slate-300 rounded-lg p-4 grid grid-cols-1 md:grid-cols-5 gap-2.5 text-xs items-end"
              >
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Pool Name</label>
                  <input required value={newPoolName} onChange={(e) => setNewPoolName(e.target.value)} placeholder="fast-nvme" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Driver</label>
                  <select value={newPoolDriver} onChange={(e) => setNewPoolDriver(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                    <option value="zfs">zfs</option>
                    <option value="btrfs">btrfs</option>
                    <option value="lvm">lvm</option>
                    <option value="dir">dir</option>
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Source (device/path, opt)</label>
                  <input value={newPoolSource} onChange={(e) => setNewPoolSource(e.target.value)} placeholder="/dev/nvme1n1 or /mnt/data" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Loop Size (if no source)</label>
                  <input value={newPoolSize} onChange={(e) => setNewPoolSize(e.target.value)} placeholder="50GiB" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                </div>
                <div className="flex gap-1.5">
                  <button type="submit" className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer">Create</button>
                  <button type="button" onClick={() => setShowCreatePool(false)} className="px-2.5 py-1.5 rounded border border-slate-300 cursor-pointer">Cancel</button>
                </div>
              </form>
            )}

            {showCreateVol && canSync && (
              <form
                onSubmit={handleCreateVolume}
                className="bg-white border border-teal-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-6 gap-2.5 text-xs items-end"
              >
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Pool</label>
                  <select
                    value={volPool || snapshot.storage_pools[0]?.name || ''}
                    onChange={(e) => setVolPool(e.target.value)}
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                  >
                    {snapshot.storage_pools.map((p) => (
                      <option key={p.name} value={p.name}>
                        {p.name} ({p.driver})
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Volume Name</label>
                  <input
                    required
                    value={volName}
                    onChange={(e) => setVolName(e.target.value)}
                    placeholder="app-data"
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                  />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Content Type</label>
                  <select
                    value={volType}
                    onChange={(e) => setVolType(e.target.value as 'filesystem' | 'block')}
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                  >
                    <option value="filesystem">filesystem</option>
                    <option value="block">block (VM disk)</option>
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Quota Size</label>
                  <input
                    value={volSize}
                    onChange={(e) => setVolSize(e.target.value)}
                    placeholder="10GiB"
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                  />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Description</label>
                  <input
                    value={volDesc}
                    onChange={(e) => setVolDesc(e.target.value)}
                    placeholder="Optional"
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                </div>
                <div className="flex gap-1.5">
                  <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                    Create
                  </button>
                  <button
                    type="button"
                    onClick={() => setShowCreateVol(false)}
                    className="px-2.5 py-1.5 rounded border border-slate-300 cursor-pointer"
                  >
                    Cancel
                  </button>
                </div>
              </form>
            )}

            {dirPoolsWithoutUsage.length > 0 && (
              <div className="bg-amber-50 border border-amber-200 text-amber-900 rounded-lg px-4 py-2.5 text-xs flex items-start gap-2.5">
                <Info className="w-4 h-4 text-amber-600 shrink-0 mt-0.5" />
                <div>
                  <span className="font-semibold">
                    Per-volume usage unavailable for {dirPoolsWithoutUsage.join(', ')}:
                  </span>{' '}
                  Incus <code className="font-mono bg-amber-100 px-1 rounded">dir</code> pools only report per-volume
                  usage on local ext4/XFS filesystems with project quotas enabled (not on NFS mounts). Pool-level
                  capacity is still monitored on the Summary tab.
                </div>
              </div>
            )}

            <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
              {canSync && (
                <div className="px-4 py-2 bg-slate-50/70 border-b border-slate-200 flex flex-wrap items-center justify-between gap-2 text-xs">
                  <span className="text-slate-600">
                    Custom volumes support online/offline resize (including Incus 7.8 QCOW2 block growth while VM is stopped) and backup archive import/export.
                  </span>
                  <label className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded border border-teal-300 bg-white hover:bg-teal-50 text-teal-800 font-semibold cursor-pointer">
                    Import Volume Backup (.tar.gz)
                    <input
                      type="file"
                      className="hidden"
                      onChange={async (e) => {
                        const file = e.target.files?.[0];
                        e.target.value = '';
                        if (!file) return;
                        const defaultPool = snapshot.storage_pools[0]?.name || 'default';
                        const pool = window.prompt('Target storage pool for backup import:', defaultPool);
                        if (!pool?.trim()) return;
                        const volName = window.prompt('Optional new custom volume name (leave empty to keep archive name):', '');
                        const q = volName?.trim() ? `?name=${encodeURIComponent(volName.trim())}` : '';
                        try {
                          const resp = await fetch(
                            `/api/v1/hosts/${encodeURIComponent(host.id)}/storage-pools/${encodeURIComponent(pool.trim())}/volumes/custom/import-backup${q}`,
                            { method: 'POST', credentials: 'include', headers: { 'Content-Type': 'application/octet-stream' }, body: file }
                          );
                          const data = await resp.json().catch(() => ({}));
                          if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
                          setVolMsg(`Imported custom volume backup into pool "${pool.trim()}".`);
                          onSync();
                        } catch (err) {
                          window.alert(err instanceof Error ? err.message : 'Volume backup import failed');
                        }
                      }}
                    />
                  </label>
                </div>
              )}
              <table className="w-full text-xs">
                <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                  <tr>
                    <th className="text-left px-4 py-2.5">Volume</th>
                    <th className="text-left px-4 py-2.5">Pool / Type</th>
                    <th className="text-left px-4 py-2.5">Actual Usage / Quota</th>
                    <th className="text-left px-4 py-2.5">Attached Instances</th>
                    <th className="text-left px-4 py-2.5">Description</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {snapshot.volumes.map((v) => {
                    const poolDriver = poolDriverByName.get(v.pool);
                    const isDirUnknown = (v.usage_bytes === null || v.usage_bytes < 0) && poolDriver === 'dir';
                    const usageKnown = v.usage_bytes !== null && v.usage_bytes >= 0;
                    const pct =
                      usageKnown && v.quota_bytes
                        ? Math.min(100, Math.round(((v.usage_bytes as number) / v.quota_bytes) * 100))
                        : null;
                    return (
                      <tr key={`${v.pool}/${v.name}`} className="hover:bg-slate-50">
                        <td className="px-4 py-2.5 font-semibold text-slate-900">{v.name}</td>
                        <td className="px-4 py-2.5 font-mono text-slate-600">
                          {v.pool} · {v.type}/{v.content_type}
                        </td>
                        <td className="px-4 py-2.5 w-60">
                          <div className="flex justify-between gap-2 text-[11px] mb-1 tabular-nums">
                            <span
                              className={`inline-flex items-center gap-1 font-medium ${usageKnown ? 'text-slate-800' : 'text-slate-500'}`}
                              title={
                                isDirUnknown
                                  ? "Not reported by Incus 'dir' driver (requires local ext4/XFS project quotas; unavailable on NFS mounts)."
                                  : !usageKnown
                                    ? 'Usage not reported by Incus for this volume.'
                                    : undefined
                              }
                            >
                              {usageKnown ? formatBytes(v.usage_bytes) : 'Unknown'}
                              {isDirUnknown && <Info className="w-3 h-3 text-slate-400 cursor-help" />}
                            </span>
                            <span className="text-slate-500">
                              {v.quota_bytes ? formatBytes(v.quota_bytes) : 'No quota'}
                            </span>
                          </div>
                          <div className="w-full h-1.5 bg-slate-200 rounded-full overflow-hidden">
                            <div className="h-full bg-teal-600" style={{ width: `${pct ?? 0}%` }} />
                          </div>
                        </td>
                        <td className="px-4 py-2.5 font-mono text-teal-700">
                          {(v.used_by || []).map((u) => u.replace('/1.0/instances/', '')).join(', ') || 'Unattached'}
                        </td>
                        <td className="px-4 py-2.5 text-slate-500 flex items-center justify-between gap-2">
                          <span>{v.description}</span>
                          {canSync && v.type === 'custom' && (
                            <span className="inline-flex items-center gap-1 shrink-0">
                              <button
                                onClick={async () => {
                                  const isBlock = v.content_type === 'block';
                                  const hint = isBlock
                                    ? `New size for block/QCOW2 volume ${v.pool}/${v.name} (Incus 7.8 supports growing QCOW2 volumes while the VM is stopped; e.g. 50GiB):`
                                    : `New quota size for ${v.pool}/${v.name} (e.g. 50GiB):`;
                                  const next = window.prompt(hint, v.config?.size || '20GiB');
                                  if (!next?.trim()) return;
                                  try {
                                    await api.resizeStorageVolume(host.id, v.pool, v.type, v.name, next.trim());
                                    setVolMsg(`Resized ${v.pool}/${v.name} to ${next.trim()}.`);
                                    onSync();
                                  } catch (err) {
                                    window.alert(err instanceof Error ? err.message : 'Resize failed');
                                  }
                                }}
                                className="text-[10px] px-1.5 py-0.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
                                title={v.content_type === 'block' ? 'Resize custom block/QCOW2 volume (supported while attached VM is stopped in Incus 7.8)' : 'Resize custom volume quota'}
                              >
                                {v.content_type === 'block' ? 'Grow QCOW2' : 'Resize'}
                              </button>
                              <button
                                onClick={async () => {
                                  const dstPool = window.prompt(`Copy volume "${v.name}" to target pool:`, v.pool);
                                  if (!dstPool?.trim()) return;
                                  const dstName = window.prompt('Target volume name:', `${v.name}-copy`);
                                  if (!dstName?.trim()) return;
                                  try {
                                    await api.copyStorageVolume(host.id, v.pool, v.name, {
                                      target_pool: dstPool.trim(),
                                      target_name: dstName.trim(),
                                    });
                                    setVolMsg(`Copied ${v.pool}/${v.name} → ${dstPool.trim()}/${dstName.trim()}.`);
                                    onSync();
                                  } catch (err) {
                                    setVolMsg(err instanceof Error ? err.message : 'Volume copy failed');
                                  }
                                }}
                                className="text-slate-600 hover:text-teal-800 px-1.5 py-0.5 text-[11px] font-semibold border border-slate-200 rounded bg-white hover:bg-slate-50 cursor-pointer"
                                title="Copy custom volume to another pool or name"
                              >
                                Copy
                              </button>
                              <button
                                onClick={async () => {
                                  const resp = await fetch(
                                    `/api/v1/hosts/${encodeURIComponent(host.id)}/storage-pools/${encodeURIComponent(v.pool)}/volumes/custom/${encodeURIComponent(v.name)}/backup/export`,
                                    { method: 'POST', credentials: 'include' }
                                  );
                                  if (!resp.ok) {
                                    window.alert(`Volume backup failed: ${await resp.text()}`);
                                    return;
                                  }
                                  const blob = await resp.blob();
                                  const url = URL.createObjectURL(blob);
                                  const a = document.createElement('a');
                                  a.href = url;
                                  a.download = `volume-${v.pool}-${v.name}.tar.gz`;
                                  document.body.appendChild(a);
                                  a.click();
                                  a.remove();
                                  URL.revokeObjectURL(url);
                                }}
                                className="text-teal-700 hover:text-teal-900 p-1 cursor-pointer"
                                title="Export custom volume backup (.tar.gz)"
                              >
                                <Download className="w-3.5 h-3.5" />
                              </button>
                              {(!v.used_by || v.used_by.length === 0) && (
                                <button
                                  onClick={async () => {
                                    if (window.confirm(`Delete unattached custom volume ${v.pool}/${v.name}?`)) {
                                      await api.deleteStorageVolume(host.id, v.pool, v.type, v.name);
                                      onSync();
                                    }
                                  }}
                                  className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                                  title="Delete unattached custom volume"
                                >
                                  <Trash2 className="w-3.5 h-3.5" />
                                </button>
                              )}
                            </span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            <StorageBucketsPanel hostId={host.id} pools={snapshot.storage_pools} canManage={canSync} />
            <HostVolumeFileToolsSection hostId={host.id} defaultPool={snapshot.storage_pools[0]?.name || 'default'} canOperate={canSync} />
          </div>
        );
      })()}

      {tab === 'networks' && (
        <div className="space-y-4">
          {canSync && (
            <div className="flex justify-end">
              <button
                onClick={() => setShowCreateNet((v) => !v)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" /> Create Network
              </button>
            </div>
          )}

          {showCreateNet && canSync && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                const cfg: Record<string, string> = {};
                if (newNetSubnet.trim()) cfg['ipv4.address'] = newNetSubnet.trim();
                if (newNetType === 'bridge') cfg['ipv4.nat'] = 'true';
                await api.createNetwork(host.id, { name: newNetName.trim(), type: newNetType, config: cfg });
                setNewNetName('');
                setShowCreateNet(false);
                onSync();
              }}
              className="bg-white border border-teal-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-4 gap-2.5 text-xs items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Network Name</label>
                <input required value={newNetName} onChange={(e) => setNewNetName(e.target.value)} placeholder="appbr0" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Type</label>
                <select value={newNetType} onChange={(e) => setNewNetType(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                  <option value="bridge">bridge (Managed)</option>
                  <option value="ovn">ovn (SDN Overlay)</option>
                  <option value="macvlan">macvlan</option>
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">IPv4 CIDR (or auto)</label>
                <input value={newNetSubnet} onChange={(e) => setNewNetSubnet(e.target.value)} placeholder="10.240.0.1/24 or auto" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div className="flex gap-1.5">
                <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer">Create</button>
                <button type="button" onClick={() => setShowCreateNet(false)} className="px-2.5 py-1.5 rounded border border-slate-300 cursor-pointer">Cancel</button>
              </div>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-4 py-2.5">Network</th>
                  <th className="text-left px-4 py-2.5">Type / Scope</th>
                  <th className="text-left px-4 py-2.5">IPv4 Subnet</th>
                  <th className="text-left px-4 py-2.5">Connected Workloads</th>
                  <th className="text-left px-4 py-2.5">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {snapshot.networks.map((n) => (
                  <tr key={n.name} className="hover:bg-slate-50">
                    <td className="px-4 py-2.5 font-semibold text-slate-900 flex items-center gap-1.5">
                      <NetworkIcon className="w-3.5 h-3.5 text-teal-600" />
                      {n.name}
                    </td>
                    <td className="px-4 py-2.5">
                      <span className="font-mono mr-1.5">{n.type}</span>
                      <span
                        className={`px-1.5 py-0.5 rounded text-[11px] font-semibold ${
                          n.managed ? 'bg-teal-50 text-teal-800' : 'bg-amber-50 text-amber-800'
                        }`}
                      >
                        {n.managed ? 'Managed' : 'External'}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">{n.config['ipv4.address'] || '—'}</td>
                    <td className="px-4 py-2.5 text-slate-600">{(n.used_by || []).length} attached</td>
                    <td className="px-4 py-2.5 space-x-2">
                      {n.managed && (
                        <button
                          onClick={async () => {
                            setInspectNet(n.name);
                            const [lRes, fRes] = await Promise.all([
                              api.listNetworkLeases(host.id, n.name).catch(() => ({ leases: [] })),
                              api.listNetworkForwards(host.id, n.name).catch(() => ({ forwards: [] })),
                            ]);
                            setNetLeases(lRes.leases || []);
                            setNetForwards(fRes.forwards || []);
                          }}
                          className="text-teal-700 hover:underline font-semibold cursor-pointer"
                        >
                          Leases & Forwards
                        </button>
                      )}
                      {canSync && n.managed && (n.used_by || []).length === 0 && (
                        <button
                          onClick={async () => {
                            if (window.confirm(`Delete unused managed network "${n.name}"?`)) {
                              await api.deleteNetwork(host.id, n.name);
                              onSync();
                            }
                          }}
                          className="text-red-600 hover:underline font-semibold cursor-pointer"
                        >
                          Delete
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          {inspectNet && (
            <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
              <div className="bg-white border border-teal-200 rounded-lg p-4 space-y-2">
                <div className="flex justify-between items-center">
                  <h4 className="font-bold text-slate-900">DHCP / IPAM Leases — {inspectNet}</h4>
                  <button onClick={() => setInspectNet(null)} className="text-slate-400 hover:text-slate-700 cursor-pointer">Close</button>
                </div>
                {netLeases.length === 0 ? (
                  <div className="text-slate-400">No active DHCP leases reported.</div>
                ) : (
                  <div className="divide-y divide-slate-100 border border-slate-200 rounded max-h-48 overflow-auto">
                    {netLeases.map((l) => (
                      <div key={`${l.hwaddr}-${l.address}`} className="px-3 py-1.5 flex justify-between font-mono">
                        <span className="font-semibold text-slate-800">{l.hostname || '(unnamed)'}</span>
                        <span className="text-teal-700">{l.address}</span>
                        <span className="text-slate-400">{l.hwaddr}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
              <div className="bg-white border border-teal-200 rounded-lg p-4 space-y-2">
                <h4 className="font-bold text-slate-900">NAT / Port Forwards — {inspectNet}</h4>
                {netForwards.length === 0 ? (
                  <div className="text-slate-400">No network forwards configured on {inspectNet}.</div>
                ) : (
                  <div className="divide-y divide-slate-100 border border-slate-200 rounded">
                    {netForwards.map((f) => (
                      <div key={f.listen_address} className="px-3 py-2 font-mono">
                        <div className="font-semibold text-slate-900">{f.listen_address}</div>
                        {(f.ports || []).map((p, idx) => (
                          <div key={idx} className="text-[11px] text-slate-600">
                            {p.protocol} :{p.listen_port} → {p.target_address}:{p.target_port}
                          </div>
                        ))}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}

          {/* Network ACLs (SD08) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
            <h4 className="font-bold text-slate-900 text-sm">Network ACLs & Microsegmentation</h4>
            <div className="divide-y divide-slate-100 border border-slate-200 rounded">
              {netACLs.length === 0 ? (
                <div className="px-3 py-3 text-slate-400">No Network ACLs configured on this host yet.</div>
              ) : (
                netACLs.map((acl) => (
                  <div key={acl.name} className="px-3 py-2 flex items-center justify-between">
                    <div>
                      <span className="font-mono font-semibold text-slate-900">{acl.name}</span>{' '}
                      <span className="text-slate-500">{acl.description}</span>
                    </div>
                    {canSync && (
                      <button
                        onClick={async () => {
                          if (window.confirm(`Delete Network ACL "${acl.name}"?`)) {
                            await api.deleteNetworkACL(host.id, acl.name);
                            const r = await api.listNetworkACLs(host.id).catch(() => ({ acls: [] }));
                            setNetACLs(r.acls || []);
                          }
                        }}
                        className="text-red-600 hover:underline font-semibold cursor-pointer"
                      >
                        Delete
                      </button>
                    )}
                  </div>
                ))
              )}
            </div>
            {canSync && (
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  await api.createNetworkACL(host.id, { name: newACLName.trim(), description: newACLDesc.trim() });
                  setNewACLName('');
                  setNewACLDesc('');
                  const r = await api.listNetworkACLs(host.id).catch(() => ({ acls: [] }));
                  setNetACLs(r.acls || []);
                }}
                className="flex gap-2"
              >
                <input required value={newACLName} onChange={(e) => setNewACLName(e.target.value)} placeholder="ACL name (e.g. web-dmz)" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <input value={newACLDesc} onChange={(e) => setNewACLDesc(e.target.value)} placeholder="Description" className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded" />
                <button type="submit" className="px-3 py-1.5 rounded bg-slate-800 hover:bg-slate-900 text-white font-semibold cursor-pointer">+ Add ACL</button>
              </form>
            )}
          </div>
          <OVNAdvancedPanel hostId={host.id} networks={snapshot.networks} canManage={canSync} onSync={onSync} />
          <HostRoutedNetworkSection hostId={host.id} canOperate={canSync} onCreated={onSync} />
          <HostTrafficAndLACPPanel snapshot={snapshot} canManage={canSync} onSync={onSync} />
        </div>
      )}

      {tab === 'images' && (
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-3 border-b border-slate-200 bg-slate-50 flex items-center justify-between">
            <div className="text-xs font-bold text-slate-700 flex items-center gap-1.5">
              <Disc className="w-4 h-4 text-teal-600" /> Local Host Image Library
            </div>
            <button onClick={loadImages} className="text-xs text-teal-700 font-semibold hover:underline cursor-pointer">
              Refresh
            </button>
          </div>
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-4 py-2">Description / Alias</th>
                <th className="text-left px-4 py-2">Type</th>
                <th className="text-left px-4 py-2">Arch</th>
                <th className="text-left px-4 py-2">Size</th>
                <th className="text-left px-4 py-2">Fingerprint (SHA-256)</th>
                {canSync && <th className="text-right px-4 py-2">Actions</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {loadingImages ? (
                <tr>
                  <td colSpan={6} className="px-4 py-6 text-center text-slate-400">
                    Loading images...
                  </td>
                </tr>
              ) : images.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-4 py-6 text-center text-slate-400">
                    No cached local images on this host yet.
                  </td>
                </tr>
              ) : (
                images.map((img) => (
                  <tr key={img.fingerprint} className="hover:bg-slate-50">
                    <td className="px-4 py-2.5">
                      <div className="font-semibold text-slate-900">
                        {img.properties?.description || img.aliases?.[0]?.name || 'Unnamed image'}
                      </div>
                      {img.aliases && img.aliases.length > 0 && (
                        <div className="text-[11px] font-mono text-teal-700">
                          {img.aliases.map((a) => a.name).join(', ')}
                        </div>
                      )}
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">{img.type}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">{img.architecture}</td>
                    <td className="px-4 py-2.5 tabular-nums">{formatBytes(img.size)}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-500">{img.fingerprint.slice(0, 12)}</td>
                    {canSync && (
                      <td className="px-4 py-2.5 text-right whitespace-nowrap space-x-1.5">
                        <button
                          onClick={async () => {
                            try {
                              const invRes = await api.inventory();
                              const others = (invRes.hosts || [])
                                .map((s) => s.host)
                                .filter((h) => h.id !== host.id && h.enabled);
                              if (others.length === 0) {
                                window.alert('No other enabled managed hosts available to distribute this image to.');
                                return;
                              }
                              const alias = img.aliases?.[0]?.name || '';
                              const targetNames = others.map((h) => h.name).join(', ');
                              if (!window.confirm(`Distribute image ${alias || img.fingerprint.slice(0, 12)} to all other managed hosts (${targetNames})?`)) return;
                              await api.distributeImage(host.id, img.fingerprint, {
                                alias,
                                target_host_ids: others.map((h) => h.id),
                              });
                              window.alert(`Image distribution started to ${others.length} host(s) (see Recent Tasks).`);
                            } catch (err) {
                              window.alert(err instanceof Error ? err.message : 'Image distribution failed');
                            }
                          }}
                          className="px-2 py-0.5 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold text-[11px] cursor-pointer"
                          title="Distribute image to other managed hosts"
                        >
                          Distribute
                        </button>
                        <button
                          onClick={async () => {
                            if (window.confirm(`Delete cached image ${img.fingerprint.slice(0, 12)}?`)) {
                              await api.deleteImage(host.id, img.fingerprint);
                              loadImages();
                            }
                          }}
                          className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                          title="Delete image"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </td>
                    )}
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {tab === 'images' && (
        <div className="mt-4">
          <HostImageLibrarySyncSection hostId={host.id} allSnapshots={allSnapshots} canOperate={canSync} onUploaded={loadImages} />
        </div>
      )}

      {tab === 'projects' && (
        <>
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
          {/* Projects & Quotas (OR07, OR08) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Incus Projects & Quotas</h3>
            <div className="divide-y divide-slate-100 border border-slate-200 rounded">
              {snapshot.projects.map((p) => (
                <div key={p.name} className="px-3 py-2 flex items-center justify-between">
                  <div>
                    <div className="font-semibold text-slate-900 font-mono">{p.name}</div>
                    {p.description && <div className="text-slate-500">{p.description}</div>}
                  </div>
                  {canSync && p.name !== 'default' && (
                    <button
                      onClick={async () => {
                        if (window.confirm(`Delete project "${p.name}"? (Must be empty.)`)) {
                          await api.deleteProject(host.id, p.name);
                          onSync();
                        }
                      }}
                      className="text-red-600 hover:underline font-semibold cursor-pointer"
                    >
                      Delete
                    </button>
                  )}
                </div>
              ))}
            </div>
            {canSync && (
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  const cfg: Record<string, string> = { 'features.images': 'true', 'features.profiles': 'true' };
                  if (newProjCPU.trim()) cfg['limits.cpu'] = newProjCPU.trim();
                  if (newProjMem.trim()) cfg['limits.memory'] = newProjMem.trim();
                  if (newProjDisk.trim()) cfg['limits.disk'] = newProjDisk.trim();
                  await api.createProject(host.id, { name: newProjName.trim(), description: newProjDesc.trim(), config: cfg });
                  setNewProjName('');
                  setNewProjDesc('');
                  setNewProjCPU('');
                  setNewProjMem('');
                  setNewProjDisk('');
                  onSync();
                }}
                className="grid grid-cols-2 gap-2 pt-2 border-t border-slate-100"
              >
                <input required value={newProjName} onChange={(e) => setNewProjName(e.target.value)} placeholder="Project name" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <input value={newProjDesc} onChange={(e) => setNewProjDesc(e.target.value)} placeholder="Description" className="px-2.5 py-1.5 border border-slate-300 rounded" />
                <input value={newProjCPU} onChange={(e) => setNewProjCPU(e.target.value)} placeholder="limits.cpu (e.g. 16)" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <input value={newProjMem} onChange={(e) => setNewProjMem(e.target.value)} placeholder="limits.memory (e.g. 32GiB)" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <input value={newProjDisk} onChange={(e) => setNewProjDisk(e.target.value)} placeholder="limits.disk (e.g. 500GiB)" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                  + Create Project
                </button>
              </form>
            )}
          </div>

          {/* Profile Impact Preview (IC04) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Profile Change Impact Preview</h3>
            <p className="text-slate-500">
              Preview which workloads inherit a profile and whether a specific config key is locally overridden before modifying a profile.
            </p>
            <div className="flex gap-2">
              <select
                value={impactProfile}
                onChange={(e) => setImpactProfile(e.target.value)}
                className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono"
              >
                <option value="">Select profile...</option>
                {snapshot.profiles.map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name} ({(p.used_by || []).length} refs)
                  </option>
                ))}
              </select>
              <input
                value={impactKey}
                onChange={(e) => setImpactKey(e.target.value)}
                placeholder="Config key (e.g. limits.memory)"
                className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
              <button
                type="button"
                disabled={!impactProfile}
                onClick={async () => {
                  const res = await api.profileImpact(host.id, impactProfile, impactKey.trim());
                  setImpactResult(res);
                }}
                className="px-3 py-1.5 rounded bg-slate-800 hover:bg-slate-900 disabled:opacity-40 text-white font-semibold cursor-pointer"
              >
                Preview
              </button>
            </div>
            {impactResult && (
              <div className="border border-slate-200 rounded max-h-60 overflow-auto">
                <div className="px-3 py-1.5 bg-slate-50 border-b border-slate-200 font-semibold text-slate-700">
                  {impactResult.affected_count} workload(s) use profile <span className="font-mono">{impactResult.profile}</span>
                </div>
                <div className="divide-y divide-slate-100">
                  {impactResult.affected.map((a) => (
                    <div key={`${a.project}/${a.instance_name}`} className="px-3 py-2 flex items-center justify-between">
                      <div>
                        <span className="font-mono font-semibold text-slate-800">{a.instance_name}</span>{' '}
                        <span className="text-slate-500">({a.profile_order})</span>
                      </div>
                      <span
                        className={`px-1.5 py-0.5 rounded font-semibold text-[10px] ${
                          a.local_override ? 'bg-amber-100 text-amber-800' : 'bg-emerald-100 text-emerald-800'
                        }`}
                      >
                        {a.local_override ? 'Local override (unaffected)' : 'Inherits change'}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        </div>
        <div className="mt-4 space-y-4">
          <HostProjectRestrictionsSection hostId={host.id} userRole={userRole} />
          <HardwareProfilesPanel hostId={host.id} isAdmin={canSync} onSync={onSync} />
        </div>
        </>
      )}

      {tab === 'host_os' &&
        (snapshot.is_incus_os ? (
          <IncusOSPanel hostId={host.id} hostName={host.name} isAdmin={canSync} />
        ) : (
          <HostOSPanel
            hostId={host.id}
            hostName={host.name}
            isAdmin={canSync}
            isClustered={Boolean(snapshot.server_info?.environment?.server_clustered)}
          />
        ))}

      {showCreateWorkload && (
        <CreateWorkloadModal
          snapshot={snapshot}
          onClose={() => setShowCreateWorkload(false)}
          onCreated={() => {
            setShowCreateWorkload(false);
            onSync();
          }}
        />
      )}
      {showImportVM && (
        <ImportVMModal
          snapshot={snapshot}
          onClose={() => setShowImportVM(false)}
          onStarted={() => {
            setShowImportVM(false);
            onSync();
          }}
        />
      )}
    </div>
  );
};
