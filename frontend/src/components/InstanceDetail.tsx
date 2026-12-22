import React, { useEffect, useState } from 'react';
import {
  Play,
  Square,
  RotateCw,
  Pause,
  Trash2,
  ShieldAlert,
  Cpu,
  HardDrive,
  Network as NetworkIcon,
  Save,
  AlertTriangle,
  Box,
  Layers,
  Monitor,
  CheckCircle2,
  ArrowRightLeft,
  Download,
  Plus,
  Edit3,
  Disc,
  Tag,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import type { HostSnapshot, Instance, Role, TagAssignment, TagCategory } from '../types';
import { MetricsCharts } from './MetricsCharts';
import { SnapshotsTab } from './SnapshotsTab';
import { ConsoleTab } from './ConsoleTab';
import { MigrateModal } from './MigrateModal';
import { GuestFilesTab } from './GuestFilesTab';
import { InstanceHardwareModal } from './InstanceHardwareModal';
import { InstanceFileTransferSection, InstanceRepairSection } from './HostPlatformSections';

interface InstanceDetailProps {
  snapshot: HostSnapshot;
  allSnapshots: HostSnapshot[];
  instance: Instance;
  userRole: Role;
  onRefresh: () => void;
  onBackToHost: () => void;
  onSelectInstance?: (inst: Instance) => void;
}

export const InstanceDetail: React.FC<InstanceDetailProps> = ({
  snapshot,
  allSnapshots,
  instance: initialInstance,
  userRole,
  onRefresh,
  onBackToHost,
  onSelectInstance,
}) => {
  const [tab, setTab] = useState<'summary' | 'monitor' | 'snapshots' | 'console' | 'files' | 'configure'>('summary');
  const [inst, setInst] = useState<Instance>(initialInstance);
  const [tagCategories, setTagCategories] = useState<TagCategory[]>([]);
  const [assignedTags, setAssignedTags] = useState<TagAssignment[]>([]);
  const [selectedTagId, setSelectedTagId] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<{ type: 'ok' | 'err'; text: string } | null>(null);
  const [confirmForce, setConfirmForce] = useState(false);
  const [showMigrate, setShowMigrate] = useState(false);
  const [showHardware, setShowHardware] = useState(false);
  const [diskDevName, setDiskDevName] = useState('data');
  const [diskPool, setDiskPool] = useState(snapshot.storage_pools[0]?.name || '');
  const [diskVol, setDiskVol] = useState('');
  const [diskPath, setDiskPath] = useState('/mnt/data');
  const [nicDevName, setNicDevName] = useState('eth1');
  const [nicNetwork, setNicNetwork] = useState(snapshot.networks[0]?.name || '');
  const [nicIP, setNicIP] = useState('');

  // Editable config fields (AU05 ETag-protected)
  const [cpuLimit, setCpuLimit] = useState('');
  const [memLimit, setMemLimit] = useState('');
  const [rootQuota, setRootQuota] = useState('');
  const [diskReadLimit, setDiskReadLimit] = useState('');
  const [diskWriteLimit, setDiskWriteLimit] = useState('');
  const [description, setDescription] = useState('');
  const [deleteProt, setDeleteProt] = useState(false);
  const [autoStart, setAutoStart] = useState(false);
  const [autoRestart, setAutoRestart] = useState(false);
  const [cpuNodes, setCpuNodes] = useState('');
  const [cpuSockets, setCpuSockets] = useState('');
  const [cpuCores, setCpuCores] = useState('');
  const [cpuThreads, setCpuThreads] = useState('');
  const [rootDiskBus, setRootDiskBus] = useState('');
  const [cpuPriority, setCpuPriority] = useState('');
  const [cpuAllowance, setCpuAllowance] = useState('');
  const [diskPriority, setDiskPriority] = useState('');
  const [diskMaxLimit, setDiskMaxLimit] = useState('');
  const [memEnforce, setMemEnforce] = useState('');
  const [nicVlan, setNicVlan] = useState('');
  const [nicVlanTagged, setNicVlanTagged] = useState('');
  const [nicPortIso, setNicPortIso] = useState(false);
  const [nicIngress, setNicIngress] = useState('');
  const [nicEgress, setNicEgress] = useState('');
  const [revealSecrets, setRevealSecrets] = useState(false);
  const [iacSnippet, setIacSnippet] = useState<{ hcl: string; cli: string } | null>(null);
  const [hwDevices, setHwDevices] = useState<{ resources?: Record<string, any>; pci_owner?: Record<string, string> } | null>(null);
  const [selectedHW, setSelectedHW] = useState('');

  const canOperate = userRole === 'admin' || userRole === 'operator';

  const syncFields = (item: Instance) => {
    setInst(item);
    setCpuLimit(item.config['limits.cpu'] ?? item.expanded_config['limits.cpu'] ?? '');
    setMemLimit(item.config['limits.memory'] ?? item.expanded_config['limits.memory'] ?? '');
    setRootQuota(item.devices?.root?.size ?? item.expanded_devices?.root?.size ?? '');
    setDiskReadLimit(item.devices?.root?.['limits.read'] ?? item.expanded_devices?.root?.['limits.read'] ?? '');
    setDiskWriteLimit(item.devices?.root?.['limits.write'] ?? item.expanded_devices?.root?.['limits.write'] ?? '');
    setDescription(item.description ?? '');
    setDeleteProt(item.protected);
    setAutoStart((item.config['boot.autostart'] ?? item.expanded_config['boot.autostart']) === 'true');
    setAutoRestart((item.config['boot.autorestart'] ?? item.expanded_config['boot.autorestart']) === 'true');
    setCpuNodes(item.config['limits.cpu.nodes'] ?? item.expanded_config['limits.cpu.nodes'] ?? '');
    setRootDiskBus(item.devices?.root?.['io.bus'] ?? item.expanded_devices?.root?.['io.bus'] ?? '');
    setCpuPriority(item.config['limits.cpu.priority'] ?? item.expanded_config['limits.cpu.priority'] ?? '');
    setCpuAllowance(item.config['limits.cpu.allowance'] ?? item.expanded_config['limits.cpu.allowance'] ?? '');
    setDiskPriority(item.config['limits.disk.priority'] ?? item.expanded_config['limits.disk.priority'] ?? '');
    setDiskMaxLimit(item.devices?.root?.['limits.max'] ?? item.expanded_devices?.root?.['limits.max'] ?? '');
    setMemEnforce(item.config['limits.memory.enforce'] ?? item.expanded_config['limits.memory.enforce'] ?? '');
    const rawQemu = item.config['raw.qemu'] ?? item.expanded_config['raw.qemu'] ?? '';
    const smpMatch = rawQemu.match(/-smp\s+([^\s]+)/);
    if (smpMatch) {
      const parts = Object.fromEntries(smpMatch[1].split(',').map((kv) => kv.split('=')));
      setCpuSockets(parts.sockets || '');
      setCpuCores(parts.cores || '');
      setCpuThreads(parts.threads || '');
    } else {
      setCpuSockets('');
      setCpuCores('');
      setCpuThreads('');
    }
  };

  const objectTagID = `${snapshot.host.id}/${inst.project}/${inst.name}`;
  const loadTags = async () => {
    try {
      const [cRes, aRes] = await Promise.all([
        api.listTagCategories(),
        api.listTagAssignments('instance', objectTagID),
      ]);
      setTagCategories(cRes.categories || []);
      setAssignedTags(aRes.assignments || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    syncFields(initialInstance);
    loadTags();
    // Fetch fresh ETag and config origins from live endpoint
    api
      .getInstance(snapshot.host.id, initialInstance.name, initialInstance.project)
      .then((res) => syncFields(res.instance))
      .catch(() => {});
    api
      .hostHardwareDevices(snapshot.host.id)
      .then((r) => setHwDevices(r))
      .catch(() => setHwDevices(null));
  }, [snapshot.host.id, initialInstance.name, initialInstance.project]);

  const runAction = async (action: string, force = false) => {
    setBusy(true);
    setNotice(null);
    try {
      await api.instanceState(snapshot.host.id, inst.name, inst.project, action, force);
      setNotice({ type: 'ok', text: `Action "${action}${force ? ' (force)' : ''}" completed.` });
      setConfirmForce(false);
      onRefresh();
      const fresh = await api.getInstance(snapshot.host.id, inst.name, inst.project);
      syncFields(fresh.instance);
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Operation failed' });
    } finally {
      setBusy(false);
    }
  };

  const handlePublishTemplate = async () => {
    const alias = window.prompt(
      `Publish "${inst.name}" as a reusable Incus image template.\nNote: Instance should be stopped first.\n\nTemplate alias:`,
      `${inst.name}-template`
    );
    if (!alias || !alias.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await api.publishInstanceTemplate(snapshot.host.id, inst.name, inst.project, {
        alias: alias.trim(),
        description: `Template published from ${inst.name}`,
      });
      setNotice({ type: 'ok', text: `Publishing template "${res.alias}" (task ${res.task?.id || ''}). Track in Recent Tasks.` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Publish template failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleRebuildOS = async () => {
    const alias = window.prompt(
      `Rebuild "${inst.name}" from a fresh OS image (preserves instance name, IP, profiles & devices).\n\nEnter image alias (e.g. ubuntu/26.04, debian/13, alpine/3.21):`,
      'ubuntu/26.04'
    );
    if (!alias || !alias.trim()) return;
    if (!window.confirm(`WARNING: Rebuilding "${inst.name}" with "${alias.trim()}" will wipe its root filesystem (IP, name & profiles are preserved). Continue?`)) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await fetch(
        `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(inst.name)}/rebuild?project=${encodeURIComponent(inst.project)}`,
        {
          method: 'POST',
          credentials: 'include',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            remote_alias: alias.trim(),
            force_stop: true,
            start_after: true,
          }),
        }
      );
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      setNotice({ type: 'ok', text: `Instance "${inst.name}" rebuilt cleanly from ${data.image} (IP & profiles preserved).` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Rebuild OS failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleRename = async () => {
    const next = window.prompt(`Rename instance "${inst.name}" to:`, inst.name);
    if (!next || next.trim() === '' || next.trim() === inst.name) return;
    setBusy(true);
    setNotice(null);
    try {
      await api.renameInstance(snapshot.host.id, inst.name, inst.project, next.trim());
      setNotice({ type: 'ok', text: `Renamed to "${next.trim()}".` });
      onRefresh();
      onBackToHost();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Rename failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleExportBackup = async () => {
    setBusy(true);
    setNotice({ type: 'ok', text: `Creating compressed backup archive for ${inst.name}... (download starts automatically)` });
    try {
      const resp = await fetch(
        `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(inst.name)}/backup/export?project=${encodeURIComponent(inst.project || 'default')}`,
        { method: 'POST', credentials: 'include' }
      );
      if (!resp.ok) {
        const txt = await resp.text();
        throw new Error(txt || `HTTP ${resp.status}`);
      }
      const blob = await resp.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${inst.name}-backup.tar.gz`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      setNotice({ type: 'ok', text: `Backup archive downloaded for ${inst.name}.` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Backup export failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleAttachDisk = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!diskDevName.trim() || !diskVol.trim() || !diskPath.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
        devices: {
          [diskDevName.trim()]: {
            type: 'disk',
            pool: diskPool || snapshot.storage_pools[0]?.name || 'default',
            source: diskVol.trim(),
            path: diskPath.trim(),
          },
        },
        etag: inst.etag,
      });
      syncFields(res.instance);
      setNotice({ type: 'ok', text: `Attached volume ${diskVol} at ${diskPath}.` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Attach disk failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleAddNIC = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!nicDevName.trim() || !nicNetwork) return;
    setBusy(true);
    setNotice(null);
    try {
      const devCfg: Record<string, string> = {
        type: 'nic',
        name: nicDevName.trim(),
        network: nicNetwork,
      };
      if (nicIP.trim()) devCfg['ipv4.address'] = nicIP.trim();
      if (nicVlan.trim()) devCfg['vlan'] = nicVlan.trim();
      if (nicVlanTagged.trim()) devCfg['vlan.tagged'] = nicVlanTagged.trim();
      if (nicPortIso) devCfg['security.port_isolation'] = 'true';
      if (nicIngress.trim()) devCfg['limits.ingress'] = nicIngress.trim();
      if (nicEgress.trim()) devCfg['limits.egress'] = nicEgress.trim();
      const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
        devices: { [nicDevName.trim()]: devCfg },
        etag: inst.etag,
      });
      syncFields(res.instance);
      setNotice({ type: 'ok', text: `Added network interface ${nicDevName} on ${nicNetwork}.` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Add NIC failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleDetachDevice = async (devName: string, label: string) => {
    if (!window.confirm(`Detach ${label} "${devName}" from ${inst.name}? (Underlying volume/network is NOT deleted.)`)) return;
    setBusy(true);
    setNotice(null);
    try {
      const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
        remove_devices: [devName],
        etag: inst.etag,
      });
      syncFields(res.instance);
      setNotice({ type: 'ok', text: `Detached ${label} "${devName}".` });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Detach failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleSaveConfig = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setNotice(null);
    try {
      const cfg: Record<string, string> = {
        'security.protection.delete': deleteProt ? 'true' : 'false',
        'boot.autostart': autoStart ? 'true' : 'false',
        'boot.autorestart': autoRestart ? 'true' : 'false',
      };
      if (cpuLimit.trim()) cfg['limits.cpu'] = cpuLimit.trim();
      if (memLimit.trim()) cfg['limits.memory'] = memLimit.trim();
      cfg['limits.cpu.nodes'] = cpuNodes.trim();
      if (cpuPriority.trim()) cfg['limits.cpu.priority'] = cpuPriority.trim();
      if (cpuAllowance.trim()) cfg['limits.cpu.allowance'] = cpuAllowance.trim();
      if (diskPriority.trim()) cfg['limits.disk.priority'] = diskPriority.trim();
      if (memEnforce) cfg['limits.memory.enforce'] = memEnforce;

      if (inst.type === 'virtual-machine') {
        const s = Number(cpuSockets) || 0;
        const c = Number(cpuCores) || 0;
        const t = Number(cpuThreads) || 0;
        const existingRaw = (inst.config['raw.qemu'] || '').replace(/-smp\s+[^\s]+/g, '').trim();
        if (s > 0 && c > 0 && t > 0) {
          const total = s * c * t;
          const smpFlag = `-smp cpus=${total},sockets=${s},cores=${c},threads=${t}`;
          cfg['raw.qemu'] = existingRaw ? `${existingRaw} ${smpFlag}` : smpFlag;
        } else if (existingRaw !== (inst.config['raw.qemu'] || '').trim()) {
          cfg['raw.qemu'] = existingRaw;
        }
      }

      const rootDev: Record<string, string> = {
        ...(inst.devices?.root || inst.expanded_devices?.root || { type: 'disk', path: '/' }),
      };
      if (diskReadLimit.trim()) rootDev['limits.read'] = diskReadLimit.trim();
      else delete rootDev['limits.read'];
      if (diskWriteLimit.trim()) rootDev['limits.write'] = diskWriteLimit.trim();
      else delete rootDev['limits.write'];
      if (diskMaxLimit.trim()) rootDev['limits.max'] = diskMaxLimit.trim();
      else delete rootDev['limits.max'];
      if (rootQuota.trim()) rootDev.size = rootQuota.trim();
      else delete rootDev.size;
      if (inst.type === 'virtual-machine') {
        if (rootDiskBus) rootDev['io.bus'] = rootDiskBus;
        else delete rootDev['io.bus'];
      }

      const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
        description,
        config: cfg,
        root_quota: rootQuota.trim(),
        devices: { root: rootDev },
        etag: inst.etag,
      });
      syncFields(res.instance);
      setNotice({ type: 'ok', text: 'Configuration saved (ETag verified).' });
      onRefresh();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Save failed' });
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    if (inst.protected) return;
    if (!window.confirm(`Permanently delete ${inst.project}/${inst.name}? Independent custom volumes are preserved.`)) {
      return;
    }
    setBusy(true);
    try {
      await api.deleteInstance(snapshot.host.id, inst.name, inst.project);
      onRefresh();
      onBackToHost();
    } catch (err) {
      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Delete failed' });
      setBusy(false);
    }
  };

  const ips = Object.entries(inst.state?.network ?? {})
    .filter(([k]) => k !== 'lo')
    .flatMap(([iface, net]) =>
      (net.addresses || [])
        .filter((a) => a.scope === 'global')
        .map((a) => ({ iface, addr: `${a.address}/${a.netmask}`, mac: net.hwaddr, state: net.state }))
    );

  const attachedVolumes = Object.entries(inst.expanded_devices ?? {}).filter(
    ([k, d]) => d.type === 'disk' && k !== 'root'
  );

  const workloadBadge =
    inst.workload_kind === 'vm'
      ? { label: 'Virtual Machine', cls: 'bg-indigo-100 text-indigo-800 border-indigo-200', Icon: Monitor }
      : inst.workload_kind === 'oci'
      ? { label: 'OCI / Docker App', cls: 'bg-cyan-100 text-cyan-800 border-cyan-200', Icon: Box }
      : { label: 'LXC System Container', cls: 'bg-teal-100 text-teal-800 border-teal-200', Icon: Layers };

  return (
    <div className="space-y-4">
      {/* Header bar */}
      <div className="bg-white border border-slate-200 rounded-lg p-4">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <div className="flex items-center gap-2 text-xs text-slate-500">
              <button onClick={onBackToHost} className="hover:underline text-teal-700 font-medium cursor-pointer">
                {snapshot.host.name}
              </button>
              <span>/</span>
              <span>project: {inst.project}</span>
              {onSelectInstance && snapshot.instances.length > 1 && (
                <>
                  <span>/</span>
                  <select
                    value={`${inst.project}/${inst.name}`}
                    onChange={(e) => {
                      const target = snapshot.instances.find((i) => `${i.project}/${i.name}` === e.target.value);
                      if (target) onSelectInstance(target);
                    }}
                    className="px-2 py-0.5 border border-slate-200 rounded bg-slate-50 text-slate-700 font-mono text-xs cursor-pointer"
                    title="Quickly switch to another instance on this host"
                  >
                    {snapshot.instances.map((i) => (
                      <option key={`${i.project}/${i.name}`} value={`${i.project}/${i.name}`}>
                        {i.name} ({i.status})
                      </option>
                    ))}
                  </select>
                </>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2.5 mt-1">
              <h2 className="text-xl font-bold text-slate-900">{inst.name}</h2>
              <span
                className={`inline-flex items-center gap-1 px-2 py-0.5 text-xs font-semibold rounded border ${workloadBadge.cls}`}
              >
                <workloadBadge.Icon className="w-3.5 h-3.5" />
                {workloadBadge.label}
              </span>
              <span
                className={`px-2 py-0.5 text-xs font-semibold rounded-full ${
                  inst.status === 'Running'
                    ? 'bg-emerald-100 text-emerald-800'
                    : inst.status === 'Frozen'
                    ? 'bg-sky-100 text-sky-800'
                    : 'bg-slate-200 text-slate-700'
                }`}
              >
                {inst.status}
              </span>
              {inst.protected && (
                <span className="inline-flex items-center gap-1 px-2 py-0.5 text-xs font-medium bg-amber-50 text-amber-800 border border-amber-200 rounded">
                  <ShieldAlert className="w-3 h-3" /> Delete Protected
                </span>
              )}
              {inst.type === 'virtual-machine' && inst.status === 'Running' && (
                <span
                  className={`inline-flex items-center gap-1 px-2 py-0.5 text-xs font-medium rounded border ${
                    inst.state?.os_info || (inst.state?.processes ?? 0) > 0
                      ? 'bg-emerald-50 text-emerald-800 border-emerald-200'
                      : 'bg-amber-50 text-amber-800 border-amber-200'
                  }`}
                  title="incus-agent guest status — tracked independently of VM power state"
                >
                  {inst.state?.os_info?.os
                    ? `Agent: ${inst.state.os_info.os} ${inst.state.os_info.os_version || ''}`.trim()
                    : (inst.state?.processes ?? 0) > 0
                    ? 'Agent: Connected'
                    : 'Agent: Unavailable'}
                </span>
              )}
            </div>
            {inst.description && <p className="text-sm text-slate-600 mt-1">{inst.description}</p>}
          </div>

          {/* Power & lifecycle controls (RBAC-gated) */}
          <div className="flex flex-wrap items-center gap-2">
            <button
              disabled={!canOperate || busy || inst.status === 'Running'}
              onClick={() => runAction('start')}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md bg-emerald-600 hover:bg-emerald-700 disabled:opacity-40 text-white cursor-pointer"
            >
              <Play className="w-3.5 h-3.5" /> Start
            </button>
            <button
              disabled={!canOperate || busy || inst.status === 'Stopped'}
              onClick={() => runAction('stop', false)}
              title="Graceful shutdown (never forces stop on timeout)"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md bg-slate-700 hover:bg-slate-800 disabled:opacity-40 text-white cursor-pointer"
            >
              <Square className="w-3.5 h-3.5" /> Graceful Stop
            </button>
            <button
              disabled={!canOperate || busy || inst.status !== 'Running'}
              onClick={() => runAction('restart', false)}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <RotateCw className="w-3.5 h-3.5" /> Restart
            </button>
            <button
              disabled={!canOperate || busy || inst.status === 'Stopped'}
              onClick={() => runAction(inst.status === 'Frozen' ? 'unfreeze' : 'freeze')}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <Pause className="w-3.5 h-3.5" /> {inst.status === 'Frozen' ? 'Unfreeze' : 'Freeze'}
            </button>
            {canOperate && inst.status !== 'Stopped' && (
              <button
                disabled={busy}
                onClick={() => setConfirmForce(true)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-amber-300 bg-amber-50 hover:bg-amber-100 text-amber-800 cursor-pointer"
              >
                <AlertTriangle className="w-3.5 h-3.5" /> Force Stop
              </button>
            )}
            <button
              disabled={!canOperate || busy}
              onClick={() => setShowMigrate(true)}
              title="Migrate or clone this workload to another host or cluster member (vMotion)"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-teal-300 bg-teal-50 hover:bg-teal-100 disabled:opacity-40 text-teal-800 cursor-pointer"
            >
              <ArrowRightLeft className="w-3.5 h-3.5" /> Migrate
            </button>
            <button
              disabled={!canOperate || busy}
              onClick={() => setShowHardware(true)}
              title="Edit GPU/SR-IOV/MIG, PCI+IOMMU/ReBAR, USB, vTPM, UEFI, and CPU topology"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <Cpu className="w-3.5 h-3.5" /> Edit Hardware
            </button>
            <button
              disabled={!canOperate || busy}
              onClick={async () => {
                const comp = window.prompt('Backup compression algorithm (gzip, zstd, xz, bzip2, none):', 'gzip');
                if (comp === null) return;
                const cleanComp = comp.trim() || 'gzip';
                if (cleanComp === 'gzip') {
                  handleExportBackup();
                  return;
                }
                setBusy(true);
                setNotice({ type: 'ok', text: `Exporting ${cleanComp} backup archive for ${inst.name}...` });
                try {
                  const resp = await fetch(
                    `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(inst.name)}/backup/export-custom?project=${encodeURIComponent(inst.project)}&compression=${encodeURIComponent(cleanComp)}`,
                    { method: 'POST', credentials: 'include' }
                  );
                  if (!resp.ok) throw new Error(await resp.text());
                  const blob = await resp.blob();
                  const url = URL.createObjectURL(blob);
                  const a = document.createElement('a');
                  a.href = url;
                  a.download = `${inst.name}-backup.${cleanComp === 'zstd' ? 'tar.zst' : cleanComp === 'xz' ? 'tar.xz' : cleanComp === 'bzip2' ? 'tar.bz2' : 'tar'}`;
                  document.body.appendChild(a);
                  a.click();
                  a.remove();
                  URL.revokeObjectURL(url);
                  setNotice({ type: 'ok', text: `Downloaded ${cleanComp} backup archive.` });
                } catch (err) {
                  setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Backup export failed' });
                } finally {
                  setBusy(false);
                }
              }}
              title="Create and download compressed Incus backup archive (gzip/zstd/xz/bzip2/none)"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <Download className="w-3.5 h-3.5" /> Export Backup
            </button>
            <button
              disabled={!canOperate || busy}
              onClick={handleRename}
              title="Rename instance"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <Edit3 className="w-3.5 h-3.5" /> Rename
            </button>
            <button
              disabled={!canOperate || busy}
              onClick={handleRebuildOS}
              title="Reinstall OS from a new image while preserving instance name, IP, profiles, and devices"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-amber-300 bg-amber-50 hover:bg-amber-100 disabled:opacity-40 text-amber-800 cursor-pointer"
            >
              <RotateCw className="w-3.5 h-3.5" /> Rebuild OS
            </button>
            <button
              disabled={!canOperate || busy}
              onClick={handlePublishTemplate}
              title="Publish stopped instance as a reusable Incus image template"
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
            >
              <Disc className="w-3.5 h-3.5" /> Publish Template
            </button>
            <button
              disabled={!canOperate || busy || inst.protected}
              onClick={handleDelete}
              title={inst.protected ? 'Disabled by security.protection.delete=true' : 'Delete instance'}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded-md border border-red-200 bg-red-50 hover:bg-red-100 disabled:opacity-40 text-red-700 cursor-pointer"
            >
              <Trash2 className="w-3.5 h-3.5" /> Delete
            </button>
          </div>
        </div>

        {confirmForce && (
          <div className="mt-3 p-3 bg-amber-50 border border-amber-300 rounded-lg flex flex-wrap items-center justify-between gap-3">
            <div className="text-xs text-amber-900">
              <strong>Confirm Hard Power-Off:</strong> Force stopping <code>{inst.name}</code> may cause data
              corruption in databases or active writes.
            </div>
            <div className="flex gap-2">
              <button
                onClick={() => setConfirmForce(false)}
                className="px-2.5 py-1 text-xs font-semibold bg-white border border-slate-300 rounded cursor-pointer"
              >
                Cancel
              </button>
              <button
                onClick={() => runAction('stop', true)}
                className="px-2.5 py-1 text-xs font-semibold bg-red-600 text-white rounded cursor-pointer"
              >
                Confirm Force Stop
              </button>
            </div>
          </div>
        )}

        {notice && (
          <div
            className={`mt-3 p-2.5 text-xs rounded-lg flex items-center gap-2 ${
              notice.type === 'ok'
                ? 'bg-emerald-50 border border-emerald-200 text-emerald-800'
                : 'bg-red-50 border border-red-200 text-red-800'
            }`}
          >
            <CheckCircle2 className="w-4 h-4 shrink-0" />
            <span>{notice.text}</span>
          </div>
        )}

        {/* vCenter-style object tabs */}
        <div className="flex gap-6 border-t border-slate-200 mt-4 pt-2 -mb-4">
          {[
            { id: 'summary', label: 'Summary' },
            { id: 'monitor', label: 'Monitor' },
            { id: 'snapshots', label: 'Snapshots' },
            { id: 'console', label: 'Console' },
            { id: 'files', label: 'Files' },
            { id: 'configure', label: 'Configure & Profiles' },
          ].map((t) => (
            <button
              key={t.id}
              onClick={() => setTab(t.id as typeof tab)}
              className={`pb-2.5 text-sm font-semibold border-b-2 transition cursor-pointer ${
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
              <Cpu className="w-4 h-4 text-teal-600" /> Compute & Runtime
            </div>
            <dl className="grid grid-cols-2 gap-y-2 text-xs">
              <dt className="text-slate-500">vCPU Limit</dt>
              <dd className="font-semibold text-slate-800">{inst.expanded_config['limits.cpu'] || 'Unlimited'}</dd>
              <dt className="text-slate-500">Memory Usage / Limit</dt>
              <dd className="font-semibold text-slate-800">
                {formatBytes(inst.state?.memory?.usage)} / {inst.expanded_config['limits.memory'] || 'Unlimited'}
              </dd>
              <dt className="text-slate-500">PID / Processes</dt>
              <dd className="font-semibold text-slate-800">
                {inst.state?.pid || '—'} / {inst.state?.processes || '—'}
              </dd>
              <dt className="text-slate-500">Architecture</dt>
              <dd className="font-semibold text-slate-800">{inst.architecture || 'x86_64'}</dd>
              <dt className="text-slate-500">Profiles</dt>
              <dd className="font-semibold text-slate-800">{inst.profiles.join(', ')}</dd>
              {inst.workload_kind === 'oci' && (
                <>
                  <dt className="text-slate-500">OCI Entrypoint</dt>
                  <dd className="font-mono text-slate-800 truncate">{inst.expanded_config['oci.entrypoint'] || 'Image default'}</dd>
                </>
              )}
            </dl>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
              <HardDrive className="w-4 h-4 text-teal-600" /> Storage & Volumes
            </div>
            <div className="text-xs space-y-2">
              <div className="p-2.5 bg-slate-50 rounded border border-slate-200">
                <div className="flex justify-between font-semibold text-slate-800">
                  <span>Root Disk (/)</span>
                  <span>
                    {formatBytes(inst.state?.disk?.root?.usage)} / {inst.expanded_devices?.root?.size || 'Pool default'}
                  </span>
                </div>
                <div className="text-slate-500 mt-0.5">Pool: {inst.expanded_devices?.root?.pool || 'local'}</div>
              </div>
              {attachedVolumes.length === 0 ? (
                <div className="text-slate-400">No additional custom volumes attached.</div>
              ) : (
                attachedVolumes.map(([devName, dev]) => (
                  <div key={devName} className="p-2 bg-slate-50 rounded border border-slate-200 flex justify-between">
                    <div>
                      <div className="font-semibold text-slate-800">{dev.source || devName}</div>
                      <div className="text-slate-500 font-mono">{dev.path}</div>
                    </div>
                    <span className="text-[11px] px-1.5 py-0.5 h-fit rounded bg-teal-50 text-teal-700 border border-teal-200">
                      {dev.pool || 'local'}
                    </span>
                  </div>
                ))
              )}
            </div>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
              <NetworkIcon className="w-4 h-4 text-teal-600" /> Network Interfaces
            </div>
            {ips.length === 0 ? (
              <div className="text-xs text-slate-400">No active global IP addresses reported.</div>
            ) : (
              <div className="space-y-2 text-xs">
                {ips.map((item, idx) => (
                  <div key={idx} className="p-2.5 bg-slate-50 rounded border border-slate-200">
                    <div className="flex justify-between font-semibold text-slate-800">
                      <span>{item.iface}</span>
                      <span className="font-mono text-teal-700">{item.addr}</span>
                    </div>
                    <div className="text-slate-500 mt-0.5 font-mono">
                      MAC: {item.mac} · {item.state}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {tab === 'monitor' && (
        <MetricsCharts hostId={snapshot.host.id} instanceName={inst.name} project={inst.project} />
      )}

      {tab === 'snapshots' && (
        <SnapshotsTab hostId={snapshot.host.id} instance={inst} userRole={userRole} onRefresh={onRefresh} />
      )}

      {tab === 'console' && (
        <ConsoleTab
          hostId={snapshot.host.id}
          project={inst.project}
          instanceName={inst.name}
          instanceStatus={inst.status}
          instanceType={inst.type}
          userRole={userRole}
        />
      )}

      {tab === 'files' && (
        <>
          <GuestFilesTab hostId={snapshot.host.id} project={inst.project} instanceName={inst.name} userRole={userRole} />
          <InstanceFileTransferSection hostId={snapshot.host.id} project={inst.project} instanceName={inst.name} canOperate={canOperate} />
        </>
      )}

      {tab === 'configure' && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <form onSubmit={handleSaveConfig} className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold text-slate-800">Resource Limits & Settings</h3>
              <span className="text-[11px] font-mono text-slate-400">ETag: {inst.etag || 'none'}</span>
            </div>

            <div>
              <label className="block text-xs font-semibold text-slate-600 mb-1">Description</label>
              <input
                type="text"
                disabled={!canOperate}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100"
              />
            </div>

            <div className="grid grid-cols-3 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">vCPU Limit</label>
                <input
                  type="text"
                  disabled={!canOperate}
                  value={cpuLimit}
                  onChange={(e) => setCpuLimit(e.target.value)}
                  placeholder="e.g. 4"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Memory Limit</label>
                <input
                  type="text"
                  disabled={!canOperate}
                  value={memLimit}
                  onChange={(e) => setMemLimit(e.target.value)}
                  placeholder="e.g. 8GiB"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Root Quota</label>
                <input
                  type="text"
                  disabled={!canOperate}
                  value={rootQuota}
                  onChange={(e) => setRootQuota(e.target.value)}
                  placeholder="e.g. 32GiB"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Disk Read Limit</label>
                <input
                  type="text"
                  disabled={!canOperate}
                  value={diskReadLimit}
                  onChange={(e) => setDiskReadLimit(e.target.value)}
                  placeholder="e.g. 100MB or 2000iops"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100 font-mono"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Disk Write Limit</label>
                <input
                  type="text"
                  disabled={!canOperate}
                  value={diskWriteLimit}
                  onChange={(e) => setDiskWriteLimit(e.target.value)}
                  placeholder="e.g. 50MB or 1000iops"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md disabled:bg-slate-100 font-mono"
                />
              </div>
            </div>

            {/* CPU Topology, NUMA & VM Disk Bus */}
            <div className="p-3 rounded-md bg-slate-50 border border-slate-200 space-y-2.5">
              <div className="text-xs font-bold text-slate-700">CPU Topology, NUMA &amp; Disk Controller</div>
              <div className="grid grid-cols-2 md:grid-cols-5 gap-2.5">
                <div className={inst.type === 'virtual-machine' ? '' : 'col-span-2'}>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">NUMA Nodes</label>
                  <input
                    type="text"
                    disabled={!canOperate}
                    value={cpuNodes}
                    onChange={(e) => setCpuNodes(e.target.value)}
                    placeholder="balanced or 0,1"
                    className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono"
                  />
                </div>
                {inst.type === 'virtual-machine' && (
                  <>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Sockets</label>
                      <input
                        type="number"
                        min={1}
                        disabled={!canOperate}
                        value={cpuSockets}
                        onChange={(e) => setCpuSockets(e.target.value)}
                        placeholder="1"
                        className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Cores / Socket</label>
                      <input
                        type="number"
                        min={1}
                        disabled={!canOperate}
                        value={cpuCores}
                        onChange={(e) => setCpuCores(e.target.value)}
                        placeholder="2"
                        className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Threads / Core</label>
                      <input
                        type="number"
                        min={1}
                        disabled={!canOperate}
                        value={cpuThreads}
                        onChange={(e) => setCpuThreads(e.target.value)}
                        placeholder="1"
                        className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Root Disk Bus</label>
                      <select
                        disabled={!canOperate}
                        value={rootDiskBus}
                        onChange={(e) => setRootDiskBus(e.target.value)}
                        className="w-full px-2 py-1 text-xs border border-slate-300 rounded bg-white font-mono"
                      >
                        <option value="">Default (virtio-scsi)</option>
                        <option value="virtio-scsi">virtio-scsi</option>
                        <option value="virtio-blk">virtio-blk</option>
                        <option value="nvme">nvme</option>
                      </select>
                    </div>
                  </>
                )}
              </div>
              {inst.type === 'virtual-machine' &&
                Number(cpuSockets) > 0 &&
                Number(cpuCores) > 0 &&
                Number(cpuThreads) > 0 &&
                Number(cpuLimit) > 0 &&
                Number(cpuSockets) * Number(cpuCores) * Number(cpuThreads) !== Number(cpuLimit) && (
                  <div className="text-[11px] text-amber-800 bg-amber-50 border border-amber-200 px-2.5 py-1 rounded">
                    Note: Sockets × Cores × Threads ({Number(cpuSockets) * Number(cpuCores) * Number(cpuThreads)}) differs from vCPU Limit ({cpuLimit}).
                  </div>
                )}
            </div>

            {/* Resource Shares, Priority & Storage I/O Control */}
            <div className="p-3 rounded-md bg-slate-50 border border-slate-200 space-y-2.5">
              <div className="text-xs font-bold text-slate-700">Resource Shares, Priority &amp; Storage I/O Control</div>
              <div className="grid grid-cols-2 md:grid-cols-5 gap-2.5">
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">CPU Priority (0–10)</label>
                  <input type="number" min={0} max={10} disabled={!canOperate} value={cpuPriority} onChange={(e) => setCpuPriority(e.target.value)} placeholder="10" className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono" />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">CPU Allowance</label>
                  <input type="text" disabled={!canOperate} value={cpuAllowance} onChange={(e) => setCpuAllowance(e.target.value)} placeholder="50% or 25ms/100ms" className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono" />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Disk I/O Priority (0–10)</label>
                  <input type="number" min={0} max={10} disabled={!canOperate} value={diskPriority} onChange={(e) => setDiskPriority(e.target.value)} placeholder="5" className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono" />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Disk Max IOPS/BW</label>
                  <input type="text" disabled={!canOperate} value={diskMaxLimit} onChange={(e) => setDiskMaxLimit(e.target.value)} placeholder="2000iops or 200MiB" className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white font-mono" />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Memory Enforcement</label>
                  <select disabled={!canOperate} value={memEnforce} onChange={(e) => setMemEnforce(e.target.value)} className="w-full px-2 py-1 text-xs border border-slate-300 rounded bg-white font-mono">
                    <option value="">Default (hard)</option>
                    <option value="hard">hard (strict limit)</option>
                    <option value="soft">soft (reclaimable share)</option>
                  </select>
                </div>
              </div>
            </div>

            <div className="flex flex-wrap gap-4">
              <label className="flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                <input
                  type="checkbox"
                  disabled={!canOperate}
                  checked={deleteProt}
                  onChange={(e) => setDeleteProt(e.target.checked)}
                  className="rounded border-slate-300 text-teal-600"
                />
                Delete protection
              </label>
              <label className="flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                <input
                  type="checkbox"
                  disabled={!canOperate}
                  checked={autoStart}
                  onChange={(e) => setAutoStart(e.target.checked)}
                  className="rounded border-slate-300 text-teal-600"
                />
                Boot autostart
              </label>
              <label className="flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                <input
                  type="checkbox"
                  disabled={!canOperate}
                  checked={autoRestart}
                  onChange={(e) => setAutoRestart(e.target.checked)}
                  className="rounded border-slate-300 text-teal-600"
                />
                Auto-restart on crash
              </label>
            </div>

            {canOperate ? (
              <button
                type="submit"
                disabled={busy}
                className="inline-flex items-center gap-2 px-4 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer disabled:opacity-50"
              >
                <Save className="w-3.5 h-3.5" /> Save Changes (If-Match ETag)
              </button>
            ) : (
              <div className="text-xs text-slate-500">Read-only viewer role: configuration edits are disabled.</div>
            )}
          </form>

          {/* Effective Config & Profile Inheritance Table (OR10 / IC03 / AP08) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4">
            <div className="flex items-center justify-between mb-1">
              <h3 className="text-sm font-semibold text-slate-800">Effective Configuration & Profile Origins</h3>
              {canOperate && (
                <button
                  type="button"
                  onClick={() => setRevealSecrets((v) => !v)}
                  className="text-[11px] font-semibold text-teal-700 hover:underline cursor-pointer"
                >
                  {revealSecrets ? 'Mask Secrets' : 'Reveal Secrets'}
                </button>
              )}
              <button
                type="button"
                onClick={async () => {
                  const res = await api.exportInstanceIaC(snapshot.host.id, inst.name, inst.project);
                  setIacSnippet(res);
                }}
                className="text-[11px] font-semibold text-indigo-700 hover:underline cursor-pointer ml-3"
              >
                Export OpenTofu / Terraform
              </button>
            </div>
            {iacSnippet && (
              <div className="mb-3 p-3 bg-slate-900 text-teal-200 rounded-lg text-[11px] font-mono space-y-2">
                <div className="flex justify-between items-center text-slate-400">
                  <span>OpenTofu / Terraform HCL (secrets redacted)</span>
                  <button type="button" onClick={() => setIacSnippet(null)} className="text-slate-300 hover:text-white cursor-pointer">
                    Close
                  </button>
                </div>
                <pre className="overflow-auto max-h-48 whitespace-pre">{iacSnippet.hcl}</pre>
                <div className="pt-1 border-t border-slate-700 text-amber-200">CLI: {iacSnippet.cli}</div>
              </div>
            )}
            <p className="text-xs text-slate-500 mb-3">
              Profile order: <span className="font-mono">{inst.profiles.join(' → ')}</span> → local override
            </p>
            <div className="max-h-72 overflow-auto border border-slate-200 rounded">
              <table className="w-full text-xs">
                <thead className="bg-slate-50 text-slate-600 sticky top-0">
                  <tr>
                    <th className="text-left px-2.5 py-1.5">Key</th>
                    <th className="text-left px-2.5 py-1.5">Effective Value</th>
                    <th className="text-left px-2.5 py-1.5">Origin</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {(inst.config_origins || [])
                    .slice()
                    .sort((a, b) => a.key.localeCompare(b.key))
                    .map((co) => {
                      const isSecret = /PASSWORD|SECRET|TOKEN|API_KEY|PRIVATE_KEY|CREDENTIAL|DSN/i.test(co.key);
                      const displayVal = isSecret && !revealSecrets ? '•••••••• (masked)' : co.value;
                      return (
                        <tr key={co.key}>
                          <td className="px-2.5 py-1.5 font-mono text-slate-700">{co.key}</td>
                          <td className="px-2.5 py-1.5 font-mono text-slate-900 break-all">{displayVal}</td>
                          <td className="px-2.5 py-1.5">
                            <span
                              className={`px-1.5 py-0.5 rounded text-[11px] font-semibold ${
                                co.source === 'local'
                                  ? 'bg-teal-50 text-teal-800 border border-teal-200'
                                  : 'bg-slate-100 text-slate-600'
                              }`}
                            >
                              {co.source}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                </tbody>
              </table>
            </div>
          </div>

          {/* Attached Custom Disks (HW05) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
            <h3 className="text-sm font-semibold text-slate-800 flex items-center gap-1.5">
              <HardDrive className="w-4 h-4 text-teal-600" /> Attached Custom Volumes
            </h3>
            <div className="divide-y divide-slate-100 border border-slate-200 rounded">
              {Object.entries(inst.devices || {})
                .filter(([k, d]) => d.type === 'disk' && k !== 'root')
                .map(([k, d]) => (
                  <div key={k} className="px-3 py-2 flex items-center justify-between">
                    <div>
                      <span className="font-mono font-semibold text-slate-800">{k}</span> ·{' '}
                      <span className="font-mono text-teal-700">
                        {d.pool}/{d.source}
                      </span>{' '}
                      → <span className="font-mono text-slate-600">{d.path}</span>
                    </div>
                    {canOperate && (
                      <button
                        type="button"
                        onClick={() => handleDetachDevice(k, 'disk')}
                        className="text-red-600 hover:underline font-semibold cursor-pointer"
                      >
                        Detach
                      </button>
                    )}
                  </div>
                ))}
              {Object.entries(inst.devices || {}).filter(([k, d]) => d.type === 'disk' && k !== 'root').length === 0 && (
                <div className="px-3 py-2.5 text-slate-400">No extra custom volumes attached directly to this instance.</div>
              )}
            </div>
            {canOperate && (
              <form onSubmit={handleAttachDisk} className="grid grid-cols-2 gap-2 pt-1">
                <input
                  value={diskDevName}
                  onChange={(e) => setDiskDevName(e.target.value)}
                  placeholder="Device name (e.g. data)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <input
                  value={diskPath}
                  onChange={(e) => setDiskPath(e.target.value)}
                  placeholder="Mount path (e.g. /mnt/data)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <select
                  value={diskPool || snapshot.storage_pools[0]?.name || ''}
                  onChange={(e) => setDiskPool(e.target.value)}
                  className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  {snapshot.storage_pools.map((p) => (
                    <option key={p.name} value={p.name}>
                      Pool: {p.name}
                    </option>
                  ))}
                </select>
                <select
                  value={diskVol}
                  onChange={(e) => setDiskVol(e.target.value)}
                  className="px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono"
                >
                  <option value="">Select custom volume...</option>
                  {snapshot.volumes
                    .filter((v) => v.type === 'custom' && (!diskPool || v.pool === diskPool))
                    .map((v) => (
                      <option key={`${v.pool}/${v.name}`} value={v.name}>
                        {v.name} ({v.content_type})
                      </option>
                    ))}
                </select>
                <button
                  type="submit"
                  disabled={busy || !diskVol}
                  className="col-span-2 inline-flex items-center justify-center gap-1.5 py-1.5 rounded bg-slate-800 hover:bg-slate-900 disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Attach Custom Volume
                </button>
              </form>
            )}
          </div>

          {/* Network Interfaces (HW06) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
            <h3 className="text-sm font-semibold text-slate-800 flex items-center gap-1.5">
              <NetworkIcon className="w-4 h-4 text-teal-600" /> Network Interfaces
            </h3>
            <div className="divide-y divide-slate-100 border border-slate-200 rounded">
              {Object.entries(inst.devices || {})
                .filter(([, d]) => d.type === 'nic')
                .map(([k, d]) => (
                  <div key={k} className="px-3 py-2 flex items-center justify-between">
                    <div>
                      <span className="font-mono font-semibold text-slate-800">{k}</span> ·{' '}
                      <span className="font-mono text-teal-700">{d.network || d.parent}</span>
                      {d['ipv4.address'] && <span className="font-mono text-slate-500"> ({d['ipv4.address']})</span>}
                    </div>
                    {canOperate && (
                      <button
                        type="button"
                        onClick={() => handleDetachDevice(k, 'NIC')}
                        className="text-red-600 hover:underline font-semibold cursor-pointer"
                      >
                        Remove
                      </button>
                    )}
                  </div>
                ))}
              {Object.entries(inst.devices || {}).filter(([, d]) => d.type === 'nic').length === 0 && (
                <div className="px-3 py-2.5 text-slate-400">NICs are currently inherited from profiles.</div>
              )}
            </div>
            {canOperate && (
              <form onSubmit={handleAddNIC} className="grid grid-cols-3 gap-2 pt-1">
                <input
                  value={nicDevName}
                  onChange={(e) => setNicDevName(e.target.value)}
                  placeholder="eth1"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <select
                  value={nicNetwork}
                  onChange={(e) => setNicNetwork(e.target.value)}
                  className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  {snapshot.networks.map((n) => (
                    <option key={n.name} value={n.name}>
                      {n.name}
                    </option>
                  ))}
                </select>
                <input
                  value={nicIP}
                  onChange={(e) => setNicIP(e.target.value)}
                  placeholder="Static IP (opt)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <input
                  value={nicVlan}
                  onChange={(e) => setNicVlan(e.target.value)}
                  placeholder="Access VLAN ID (opt)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <input
                  value={nicVlanTagged}
                  onChange={(e) => setNicVlanTagged(e.target.value)}
                  placeholder="Trunk VLANs (e.g. 10,20)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <label className="inline-flex items-center gap-1.5 px-2 text-slate-700 cursor-pointer">
                  <input type="checkbox" checked={nicPortIso} onChange={(e) => setNicPortIso(e.target.checked)} />
                  Port Isolation (PVLAN)
                </label>
                <input
                  value={nicIngress}
                  onChange={(e) => setNicIngress(e.target.value)}
                  placeholder="QoS Ingress (e.g. 100Mbit)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <input
                  value={nicEgress}
                  onChange={(e) => setNicEgress(e.target.value)}
                  placeholder="QoS Egress (e.g. 100Mbit)"
                  className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
                <div />
                <button
                  type="submit"
                  disabled={busy || !nicNetwork}
                  className="col-span-3 inline-flex items-center justify-center gap-1.5 py-1.5 rounded bg-slate-800 hover:bg-slate-900 disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Add Network Interface
                </button>
              </form>
            )}
          </div>

          {/* Tags Assignment (OR03) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
            <h3 className="text-sm font-semibold text-slate-800 flex items-center gap-1.5">
              <Tag className="w-4 h-4 text-teal-600" /> Assigned Tags
            </h3>
            <div className="flex flex-wrap gap-1.5">
              {assignedTags.map((a) => (
                <span
                  key={a.tag_id}
                  className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full text-white font-semibold text-[11px]"
                  style={{ backgroundColor: a.color }}
                >
                  {a.category_name}: {a.tag_name}
                  {canOperate && (
                    <button
                      type="button"
                      onClick={async () => {
                        await api.unassignTag(a.tag_id, 'instance', objectTagID);
                        loadTags();
                      }}
                      className="hover:opacity-75 cursor-pointer"
                    >
                      ×
                    </button>
                  )}
                </span>
              ))}
              {assignedTags.length === 0 && <span className="text-slate-400">No tags assigned to this workload.</span>}
            </div>
            {canOperate && (
              <div className="flex gap-2 pt-1">
                <select
                  value={selectedTagId}
                  onChange={(e) => setSelectedTagId(e.target.value)}
                  className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="">Select tag to assign...</option>
                  {tagCategories.flatMap((c) =>
                    c.tags.map((t) => (
                      <option key={t.id} value={t.id}>
                        {c.name}: {t.name} ({c.cardinality})
                      </option>
                    ))
                  )}
                </select>
                <button
                  type="button"
                  disabled={!selectedTagId}
                  onClick={async () => {
                    try {
                      await api.assignTag(selectedTagId, 'instance', objectTagID);
                      setSelectedTagId('');
                      loadTags();
                    } catch (err) {
                      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Assign tag failed' });
                    }
                  }}
                  className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  Assign
                </button>
              </div>
            )}
          </div>

          {/* VM Hardware & Security (SE04, HW08) */}
          {inst.type === 'virtual-machine' && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
              <h3 className="text-sm font-semibold text-slate-800 flex items-center gap-1.5">
                <Monitor className="w-4 h-4 text-indigo-600" /> VM Hardware & Security
              </h3>
              <div className="flex flex-wrap gap-2">
                {canOperate && (
                  <>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={async () => {
                        const hasTPM = Boolean(inst.devices?.vtpm || inst.expanded_devices?.vtpm);
                        try {
                          const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
                            ...(hasTPM ? { remove_devices: ['vtpm'] } : { devices: { vtpm: { type: 'tpm', path: '/dev/tpm0' } } }),
                            etag: inst.etag,
                          });
                          syncFields(res.instance);
                          setNotice({ type: 'ok', text: hasTPM ? 'Removed Virtual TPM 2.0 device.' : 'Added Virtual TPM 2.0 device (vtpm).' });
                        } catch (err) {
                          setNotice({ type: 'err', text: err instanceof Error ? err.message : 'TPM update failed' });
                        }
                      }}
                      className="px-3 py-1.5 rounded border border-indigo-300 bg-indigo-50 hover:bg-indigo-100 text-indigo-900 font-semibold cursor-pointer"
                    >
                      {inst.devices?.vtpm || inst.expanded_devices?.vtpm ? 'Remove Virtual TPM 2.0' : '+ Add Virtual TPM 2.0'}
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={async () => {
                        const cur = inst.expanded_config['migration.stateful'] === 'true';
                        try {
                          const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
                            config: { 'migration.stateful': cur ? 'false' : 'true' },
                            etag: inst.etag,
                          });
                          syncFields(res.instance);
                          setNotice({ type: 'ok', text: `migration.stateful set to ${!cur}.` });
                        } catch (err) {
                          setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Update failed' });
                        }
                      }}
                      className="px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 text-slate-800 font-semibold cursor-pointer"
                    >
                      vMotion Stateful: {inst.expanded_config['migration.stateful'] === 'true' ? 'Enabled' : 'Disabled'}
                    </button>
                  </>
                )}
              </div>
            </div>
          )}

          {/* Hardware Passthrough: GPU, PCI DirectPath & USB (GP01, GP04, HW09) */}
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-semibold text-slate-800 flex items-center gap-1.5">
                <Cpu className="w-4 h-4 text-teal-600" /> Hardware Passthrough — GPU / PCI / USB
              </h3>
              <span className="text-[11px] text-slate-500">Exclusive PCI ownership enforced</span>
            </div>
            <div className="space-y-1.5">
              {Object.entries(inst.devices || {})
                .filter(([, d]) => d.type === 'gpu' || d.type === 'pci' || d.type === 'usb')
                .map(([name, d]) => (
                  <div key={name} className="flex items-center justify-between px-3 py-1.5 rounded bg-slate-50 border border-slate-200">
                    <div>
                      <span className="font-mono font-semibold text-slate-900">{name}</span>
                      <span className="ml-2 px-1.5 py-0.5 rounded bg-teal-100 text-teal-800 uppercase text-[10px] font-semibold">
                        {d.type}
                      </span>
                      <span className="ml-2 font-mono text-slate-600">
                        {d.pci || d.address || (d.vendorid ? `${d.vendorid}:${d.productid || ''}` : 'auto')}
                      </span>
                    </div>
                    {canOperate && (
                      <button
                        type="button"
                        disabled={busy}
                        onClick={async () => {
                          setBusy(true);
                          try {
                            const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
                              remove_devices: [name],
                              etag: inst.etag,
                            });
                            syncFields(res.instance);
                            setNotice({ type: 'ok', text: `Detached ${name}.` });
                            api.hostHardwareDevices(snapshot.host.id).then((r) => setHwDevices(r)).catch(() => {});
                          } catch (err) {
                            setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Detach failed' });
                          } finally {
                            setBusy(false);
                          }
                        }}
                        className="text-red-600 hover:underline font-semibold cursor-pointer"
                      >
                        Detach
                      </button>
                    )}
                  </div>
                ))}
              {Object.entries(inst.devices || {}).filter(([, d]) => d.type === 'gpu' || d.type === 'pci' || d.type === 'usb').length === 0 && (
                <div className="text-slate-400">No GPU, PCI, or USB passthrough devices attached.</div>
              )}
            </div>
            {canOperate && hwDevices?.resources && (
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <select
                  value={selectedHW}
                  onChange={(e) => setSelectedHW(e.target.value)}
                  className="flex-1 min-w-[240px] px-2.5 py-1.5 border border-slate-300 rounded bg-white text-xs"
                >
                  <option value="">Select available host GPU / PCI / USB device...</option>
                  {(hwDevices.resources.gpu?.cards || []).map((g: any, i: number) => {
                    const addr = g.pci_address || '';
                    const owner = addr ? hwDevices.pci_owner?.[addr] : undefined;
                    return (
                      <option key={`gpu-${i}`} value={`gpu|${addr}`} disabled={Boolean(owner && owner !== inst.name)}>
                        [GPU] {g.vendor || ''} {g.product || g.driver || 'GPU'} ({addr || 'auto'})
                        {owner ? ` — owned by ${owner}` : ' — available'}
                      </option>
                    );
                  })}
                  {(hwDevices.resources.pci?.devices || []).map((p: any, i: number) => {
                    const addr = p.pci_address || '';
                    const owner = addr ? hwDevices.pci_owner?.[addr] : undefined;
                    return (
                      <option key={`pci-${i}`} value={`pci|${addr}`} disabled={!addr || Boolean(owner && owner !== inst.name)}>
                        [PCI] {addr} · {p.vendor || ''} {p.product || p.driver || 'PCI Device'}
                        {owner ? ` — owned by ${owner}` : ' — available'}
                      </option>
                    );
                  })}
                  {(hwDevices.resources.usb?.devices || []).map((u: any, i: number) => (
                    <option key={`usb-${i}`} value={`usb|${u.vendor_id}|${u.product_id}`}>
                      [USB] {u.vendor_id}:{u.product_id} · {u.product || 'USB Device'}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  disabled={busy || !selectedHW}
                  onClick={async () => {
                    const parts = selectedHW.split('|');
                    const kind = parts[0];
                    let devName = '';
                    let devCfg: Record<string, string> = {};
                    if (kind === 'gpu') {
                      devName = `gpu-${(parts[1] || '0').replace(/[^a-zA-Z0-9]/g, '')}`;
                      devCfg = { type: 'gpu', ...(parts[1] ? { pci: parts[1] } : {}) };
                    } else if (kind === 'pci') {
                      devName = `pci-${(parts[1] || '0').replace(/[^a-zA-Z0-9]/g, '')}`;
                      devCfg = { type: 'pci', address: parts[1] };
                    } else if (kind === 'usb') {
                      devName = `usb-${parts[1] || '0'}-${parts[2] || '0'}`;
                      devCfg = { type: 'usb', vendorid: parts[1], ...(parts[2] ? { productid: parts[2] } : {}) };
                    }
                    try {
                      const res = await api.updateInstanceConfig(snapshot.host.id, inst.name, inst.project, {
                        devices: { [devName]: devCfg },
                        etag: inst.etag,
                      });
                      syncFields(res.instance);
                      setSelectedHW('');
                      setNotice({ type: 'ok', text: `Attached ${devName} (${kind.toUpperCase()}).` });
                      api.hostHardwareDevices(snapshot.host.id).then((r) => setHwDevices(r)).catch(() => {});
                    } catch (err) {
                      setNotice({ type: 'err', text: err instanceof Error ? err.message : 'Attach hardware failed' });
                    }
                  }}
                  className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-50 text-white font-semibold cursor-pointer"
                >
                  + Attach Device
                </button>
              </div>
            )}
          </div>
          <div className="lg:col-span-2">
            <InstanceRepairSection hostId={snapshot.host.id} project={inst.project} instanceName={inst.name} canOperate={canOperate} />
          </div>
        </div>
      )}

      {showMigrate && (
        <MigrateModal
          sourceSnapshot={snapshot}
          allSnapshots={allSnapshots}
          instance={inst}
          onClose={() => setShowMigrate(false)}
          onStarted={(taskId) => {
            setShowMigrate(false);
            setNotice({
              type: 'ok',
              text: `Migration started (task ${taskId}). Follow live progress in the Recent Tasks dock below.`,
            });
            onRefresh();
          }}
        />
      )}
      {showHardware && (
        <InstanceHardwareModal
          snapshot={snapshot}
          instance={inst}
          onClose={() => setShowHardware(false)}
          onUpdated={() => onRefresh()}
        />
      )}
    </div>
  );
};
