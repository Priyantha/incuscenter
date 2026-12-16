import React, { useEffect, useState } from 'react';
import { Server, Plus, Trash2, RefreshCw, ArrowRightLeft, Monitor, AlertTriangle } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot, Role } from '../types';

interface VMwareMigrateViewProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

export const VMwareMigrateView: React.FC<VMwareMigrateViewProps> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [sources, setSources] = useState<Awaited<ReturnType<typeof api.listVMwareSources>>['sources']>([]);
  const [selectedId, setSelectedId] = useState('');
  const [vms, setVMs] = useState<Awaited<ReturnType<typeof api.listVMwareVMs>>['vms']>([]);
  const [loadingVMs, setLoadingVMs] = useState(false);
  const [msg, setMsg] = useState('');

  // New source form
  const [name, setName] = useState('');
  const [url, setUrl] = useState('');
  const [username, setUsername] = useState('root');
  const [password, setPassword] = useState('');
  const [insecureTLS, setInsecureTLS] = useState(true);

  // Migrate target selection
  const [migratingVM, setMigratingVM] = useState<Awaited<ReturnType<typeof api.listVMwareVMs>>['vms'][0] | null>(null);
  const [targetHostId, setTargetHostId] = useState(snapshots[0]?.host.id || '');
  const [targetName, setTargetName] = useState('');
  const [targetPool, setTargetPool] = useState(snapshots[0]?.storage_pools[0]?.name || 'default');
  const [targetNet, setTargetNet] = useState(snapshots[0]?.networks[0]?.name || '');
  const [diskBus, setDiskBus] = useState<'nvme' | 'virtio-scsi' | 'virtio-blk'>('nvme');
  const [secureBoot, setSecureBoot] = useState(false);
  const [startNow, setStartNow] = useState(true);

  const loadSources = async () => {
    try {
      const res = await api.listVMwareSources();
      setSources(res.sources || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadSources();
  }, []);

  const loadVMs = async (id: string) => {
    setSelectedId(id);
    setLoadingVMs(true);
    setMsg('');
    setVMs([]);
    try {
      const res = await api.listVMwareVMs(id);
      setVMs(res.vms || []);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to query ESXi / vCenter');
    } finally {
      setLoadingVMs(false);
    }
  };

  const targetSnap = snapshots.find((s) => s.host.id === targetHostId) || snapshots[0];

  return (
    <div className="space-y-4 text-xs">
      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
        <div>
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Server className="w-4 h-4 text-teal-600" /> VMware ESXi / vCenter → Incus VM Direct Migrator
          </h3>
          <p className="text-slate-500 mt-0.5">
            Connect directly to standalone ESXi 7.x/8.x or vCenter Server via vSphere API (<code className="font-mono">HttpNfcLease</code>), stream VMDKs, convert via <code className="font-mono">qemu-img</code>, and provision Incus KVM virtual machines automatically.
          </p>
        </div>

        {isAdmin && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.createVMwareSource({
                  name: name.trim(),
                  url: url.trim(),
                  username: username.trim(),
                  password,
                  insecure_tls: insecureTLS,
                });
                setName('');
                setUrl('');
                setPassword('');
                setMsg('VMware ESXi / vCenter source added.');
                loadSources();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Failed to add source');
              }
            }}
            className="grid grid-cols-1 md:grid-cols-6 gap-2.5 items-end bg-slate-50 border border-slate-200 rounded p-3"
          >
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Label</label>
              <input required value={name} onChange={(e) => setName(e.target.value)} placeholder="esxi-01" className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white" />
            </div>
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-600 mb-1">ESXi / vCenter URL</label>
              <input required value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://10.0.0.50" className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Username</label>
              <input required value={username} onChange={(e) => setUsername(e.target.value)} placeholder="root" className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Password</label>
              <input required type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="••••••••" className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white font-mono" />
            </div>
            <div className="space-y-1">
              <label className="inline-flex items-center gap-1.5 cursor-pointer text-[11px] text-slate-700">
                <input type="checkbox" checked={insecureTLS} onChange={(e) => setInsecureTLS(e.target.checked)} />
                Skip TLS verify
              </label>
              <button type="submit" className="w-full inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                <Plus className="w-3.5 h-3.5" /> Add Source
              </button>
            </div>
          </form>
        )}

        <div className="flex flex-wrap gap-2">
          {sources.length === 0 ? (
            <div className="text-slate-400 py-2">No VMware ESXi / vCenter sources registered yet.</div>
          ) : (
            sources.map((s) => (
              <div
                key={s.id}
                className={`inline-flex items-center gap-2 px-3 py-1.5 rounded-md border ${
                  selectedId === s.id ? 'border-teal-600 bg-teal-50 text-teal-900' : 'border-slate-200 bg-white text-slate-800'
                }`}
              >
                <button onClick={() => loadVMs(s.id)} className="font-semibold cursor-pointer inline-flex items-center gap-1.5">
                  <RefreshCw className={`w-3.5 h-3.5 ${loadingVMs && selectedId === s.id ? 'animate-spin' : ''}`} />
                  {s.name} <span className="font-mono text-slate-500">({s.url})</span>
                </button>
                {isAdmin && (
                  <button
                    onClick={async () => {
                      if (window.confirm(`Remove VMware source "${s.name}"?`)) {
                        await api.deleteVMwareSource(s.id);
                        if (selectedId === s.id) {
                          setSelectedId('');
                          setVMs([]);
                        }
                        loadSources();
                      }
                    }}
                    className="text-red-500 hover:text-red-700 cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            ))
          )}
        </div>
      </div>

      {selectedId && (
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-2.5 border-b border-slate-200 font-bold text-slate-800 flex items-center justify-between">
            <span className="flex items-center gap-1.5">
              <Monitor className="w-4 h-4 text-indigo-600" /> Discovered VMware Virtual Machines ({vms.length})
            </span>
            <span className="text-[11px] font-normal text-slate-500">Power off a VM on ESXi before migrating</span>
          </div>
          <table className="w-full">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-4 py-2">VM Name</th>
                <th className="text-left px-4 py-2">Power State</th>
                <th className="text-left px-4 py-2">Guest OS</th>
                <th className="text-left px-4 py-2">Compute / Disk</th>
                <th className="text-left px-4 py-2">Firmware</th>
                {canOperate && <th className="text-right px-4 py-2">Action</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {loadingVMs ? (
                <tr><td colSpan={6} className="px-4 py-6 text-center text-slate-400">Querying ESXi / vCenter inventory...</td></tr>
              ) : vms.length === 0 ? (
                <tr><td colSpan={6} className="px-4 py-6 text-center text-slate-400">No virtual machines found on this source.</td></tr>
              ) : (
                vms.map((vm) => (
                  <tr key={vm.moref} className="hover:bg-slate-50">
                    <td className="px-4 py-2.5 font-semibold text-slate-900">{vm.name}</td>
                    <td className="px-4 py-2.5">
                      <span
                        className={`px-2 py-0.5 rounded text-[10px] font-bold uppercase ${
                          vm.power_state === 'poweredOff' ? 'bg-slate-200 text-slate-800' : 'bg-emerald-100 text-emerald-800'
                        }`}
                      >
                        {vm.power_state}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 text-slate-600">{vm.guest_os || 'Unknown'}</td>
                    <td className="px-4 py-2.5 font-mono text-slate-700">
                      {vm.num_cpu} vCPU · {(vm.memory_mb / 1024).toFixed(1)} GiB · {vm.total_disk_gib.toFixed(1)} GiB
                    </td>
                    <td className="px-4 py-2.5 font-mono uppercase text-slate-500">{vm.firmware}</td>
                    {canOperate && (
                      <td className="px-4 py-2.5 text-right">
                        <button
                          disabled={vm.power_state !== 'poweredOff'}
                          title={vm.power_state !== 'poweredOff' ? 'Power off this VM on ESXi first' : 'Migrate VM to Incus'}
                          onClick={() => {
                            setMigratingVM(vm);
                            setTargetName(vm.name.toLowerCase().replace(/[^a-z0-9-]/g, '-'));
                            setSecureBoot(vm.firmware === 'efi');
                          }}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
                        >
                          <ArrowRightLeft className="w-3 h-3" /> Migrate to Incus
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

      {migratingVM && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            try {
              await api.migrateVMwareVM(selectedId, {
                vm_moref: migratingVM.moref,
                target_host_id: targetHostId || snapshots[0]?.host.id,
                target_project: 'default',
                target_name: targetName.trim(),
                target_pool: targetPool,
                target_network: targetNet || undefined,
                disk_bus: diskBus,
                secure_boot: secureBoot,
                start_now: startNow,
              });
              setMsg(`VMware migration started for "${migratingVM.name}" → "${targetName.trim()}" (track progress in Recent Tasks).`);
              setMigratingVM(null);
              onRefreshTasks();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Migration failed to start');
            }
          }}
          className="bg-white border-2 border-teal-500 rounded-lg p-4 space-y-3 shadow-sm"
        >
          <div className="flex items-center justify-between">
            <div className="font-bold text-slate-900 text-sm">
              Migrate VMware VM <span className="font-mono text-teal-800">{migratingVM.name}</span> → Incus KVM VM
            </div>
            <button type="button" onClick={() => setMigratingVM(null)} className="text-slate-500 hover:text-slate-800 cursor-pointer">
              Cancel
            </button>
          </div>
          <div className="bg-amber-50 border border-amber-200 rounded px-3 py-2 text-amber-900 flex items-start gap-2">
            <AlertTriangle className="w-4 h-4 shrink-0 mt-0.5" />
            <span>
              Tip: Select <strong>nvme</strong> disk bus for Windows or modern Linux VMs so they boot natively without requiring VirtIO storage driver injection first.
            </span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-5 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Target Incus Host</label>
              <select
                value={targetHostId}
                onChange={(e) => {
                  const id = e.target.value;
                  setTargetHostId(id);
                  const sn = snapshots.find((s) => s.host.id === id);
                  if (sn?.storage_pools[0]) setTargetPool(sn.storage_pools[0].name);
                  if (sn?.networks[0]) setTargetNet(sn.networks[0].name);
                }}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">New Incus VM Name</label>
              <input required value={targetName} onChange={(e) => setTargetName(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Storage Pool</label>
              <select value={targetPool} onChange={(e) => setTargetPool(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                {(targetSnap?.storage_pools || []).map((p) => (
                  <option key={p.name} value={p.name}>{p.name} ({p.driver})</option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Network</label>
              <select value={targetNet} onChange={(e) => setTargetNet(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                <option value="">Default profile</option>
                {(targetSnap?.networks || []).map((n) => (
                  <option key={n.name} value={n.name}>{n.name}</option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Disk Bus</label>
              <select value={diskBus} onChange={(e) => setDiskBus(e.target.value as typeof diskBus)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono">
                <option value="nvme">nvme (Recommended)</option>
                <option value="virtio-scsi">virtio-scsi</option>
                <option value="virtio-blk">virtio-blk</option>
              </select>
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
            <div className="flex gap-4">
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input type="checkbox" checked={secureBoot} onChange={(e) => setSecureBoot(e.target.checked)} />
                UEFI Secure Boot
              </label>
              <label className="inline-flex items-center gap-2 cursor-pointer">
                <input type="checkbox" checked={startNow} onChange={(e) => setStartNow(e.target.checked)} />
                Start VM automatically after migration
              </label>
            </div>
            <button type="submit" className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
              Start Direct Migration
            </button>
          </div>
        </form>
      )}
    </div>
  );
};
