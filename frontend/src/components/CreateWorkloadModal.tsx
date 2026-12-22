import React, { useEffect, useState } from 'react';
import { X, Layers, Monitor, Loader2, Rocket, KeyRound } from 'lucide-react';
import { api, formatBytes } from '../api';
import type { HostSnapshot, IncusImage, RemoteImagePreset } from '../types';

interface CreateWorkloadModalProps {
  snapshot: HostSnapshot;
  onClose: () => void;
  onCreated: (taskId: string) => void;
}

export const CreateWorkloadModal: React.FC<CreateWorkloadModalProps> = ({ snapshot, onClose, onCreated }) => {
  const [workloadType, setWorkloadType] = useState<'container' | 'virtual-machine'>('container');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [sourceType, setSourceType] = useState<'remote' | 'local' | 'none'>('remote');
  const [remoteAlias, setRemoteAlias] = useState('debian/12/cloud');
  const [localFingerprint, setLocalFingerprint] = useState('');
  const [pool, setPool] = useState(snapshot.storage_pools[0]?.name || '');
  const [rootSize, setRootSize] = useState('20GiB');
  const [rootDiskBus, setRootDiskBus] = useState<'virtio-scsi' | 'virtio-blk' | 'nvme'>('virtio-scsi');
  const [network, setNetwork] = useState(snapshot.networks[0]?.name || '');
  const [staticIPv4, setStaticIPv4] = useState('');
  const [cpuLimit, setCpuLimit] = useState('2');
  const [memLimit, setMemLimit] = useState('2GiB');
  const [sshKey, setSshKey] = useState('');
  const [cloudInit, setCloudInit] = useState('');
  const [secureBoot, setSecureBoot] = useState(true);
  const [securitySEV, setSecuritySEV] = useState(false);
  const [securitySEVES, setSecuritySEVES] = useState(false);
  const [securitySEVSNP, setSecuritySEVSNP] = useState(false);
  const [statefulMig, setStatefulMig] = useState(true);
  const [isoVolume, setIsoVolume] = useState('');
  const [isoUploading, setIsoUploading] = useState(false);
  const [isoUploadMsg, setIsoUploadMsg] = useState('');
  const [uploadedISOs, setUploadedISOs] = useState<string[]>([]);
  const [startNow, setStartNow] = useState(true);

  const [images, setImages] = useState<IncusImage[]>([]);
  const [presets, setPresets] = useState<RemoteImagePreset[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    api
      .listImages(snapshot.host.id, 'default')
      .then((res) => {
        setImages(res.images || []);
        setPresets(res.remote_presets || []);
      })
      .catch(() => {});
  }, [snapshot.host.id]);

  const matchingLocalImages = images.filter((img) => img.type === workloadType);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      const res = await api.createInstance(snapshot.host.id, {
        project: 'default',
        name: name.trim(),
        description: description.trim(),
        type: workloadType,
        source_type: sourceType,
        image_fingerprint: sourceType === 'local' ? localFingerprint : undefined,
        remote_alias: sourceType === 'remote' ? remoteAlias.trim() : undefined,
        profiles: ['default'],
        pool,
        root_size: rootSize.trim() || undefined,
        root_disk_bus: workloadType === 'virtual-machine' ? rootDiskBus : undefined,
        network: network || undefined,
        static_ipv4: staticIPv4.trim() || undefined,
        cpu_limit: cpuLimit.trim() || undefined,
        memory_limit: memLimit.trim() || undefined,
        ssh_authorized_key: sshKey.trim() || undefined,
        cloud_init_user_data: cloudInit.trim() || undefined,
        secure_boot: workloadType === 'virtual-machine' ? secureBoot : undefined,
        security_sev: workloadType === 'virtual-machine' && (securitySEV || securitySEVES || securitySEVSNP) ? true : undefined,
        security_sev_es: workloadType === 'virtual-machine' && securitySEVES ? true : undefined,
        security_sev_snp: workloadType === 'virtual-machine' && securitySEVSNP ? true : undefined,
        stateful_migration: workloadType === 'virtual-machine' ? statefulMig : undefined,
        iso_pool: workloadType === 'virtual-machine' && sourceType === 'none' && isoVolume ? pool : undefined,
        iso_volume: workloadType === 'virtual-machine' && sourceType === 'none' && isoVolume ? isoVolume : undefined,
        start_now: startNow,
      });
      onCreated(res.task.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create workload');
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 bg-slate-900/50 backdrop-blur-[1px] flex items-center justify-center p-4">
      <div className="bg-white rounded-xl shadow-2xl border border-slate-200 w-full max-w-2xl max-h-[90vh] flex flex-col overflow-hidden">
        <div className="px-5 py-4 border-b border-slate-200 flex items-center justify-between bg-slate-50">
          <div>
            <h3 className="text-base font-bold text-slate-900 flex items-center gap-2">
              <Rocket className="w-4 h-4 text-teal-600" />
              New VM / LXC Container on <span className="font-mono text-teal-800">{snapshot.host.name}</span>
            </h3>
            <p className="text-xs text-slate-500 mt-0.5">
              Provision a system container or KVM virtual machine with cloud-init customization.
            </p>
          </div>
          <button onClick={onClose} className="p-1 text-slate-400 hover:text-slate-700 cursor-pointer">
            <X className="w-5 h-5" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-5 space-y-4 overflow-y-auto text-xs">
          {error && <div className="p-3 rounded bg-red-50 border border-red-200 text-red-800">{error}</div>}

          {/* Workload Type */}
          <div className="grid grid-cols-2 gap-2.5">
            <button
              type="button"
              onClick={() => {
                setWorkloadType('container');
                if (sourceType === 'none') setSourceType('remote');
              }}
              className={`p-3 rounded-lg border text-left cursor-pointer ${
                workloadType === 'container'
                  ? 'border-teal-600 bg-teal-50/70 ring-1 ring-teal-600'
                  : 'border-slate-200 hover:border-slate-300'
              }`}
            >
              <div className="font-bold text-slate-900 flex items-center gap-1.5">
                <Layers className="w-4 h-4 text-teal-600" /> LXC System Container
              </div>
              <div className="text-[11px] text-slate-600 mt-0.5">Lightweight full Linux OS sharing host kernel.</div>
            </button>
            <button
              type="button"
              onClick={() => setWorkloadType('virtual-machine')}
              className={`p-3 rounded-lg border text-left cursor-pointer ${
                workloadType === 'virtual-machine'
                  ? 'border-indigo-600 bg-indigo-50/70 ring-1 ring-indigo-600'
                  : 'border-slate-200 hover:border-slate-300'
              }`}
            >
              <div className="font-bold text-slate-900 flex items-center gap-1.5">
                <Monitor className="w-4 h-4 text-indigo-600" /> Virtual Machine (KVM/QEMU)
              </div>
              <div className="text-[11px] text-slate-600 mt-0.5">Dedicated kernel, UEFI boot, live vMotion capable.</div>
            </button>
          </div>

          {/* Name & Description */}
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Instance Name</label>
              <input
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="app-server-01"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Description</label>
              <input
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Optional notes..."
                className="w-full px-3 py-2 border border-slate-300 rounded-md"
              />
            </div>
          </div>

          {/* Image Source */}
          <div className="p-3.5 bg-slate-50 border border-slate-200 rounded-lg space-y-2.5">
            <div className="flex flex-wrap items-center gap-4">
              <span className="font-semibold text-slate-700">Image Source:</span>
              <label className="inline-flex items-center gap-1.5 cursor-pointer">
                <input type="radio" checked={sourceType === 'remote'} onChange={() => setSourceType('remote')} />
                LinuxContainers Cloud Image
              </label>
              <label className="inline-flex items-center gap-1.5 cursor-pointer">
                <input type="radio" checked={sourceType === 'local'} onChange={() => setSourceType('local')} />
                Local Host Image ({matchingLocalImages.length})
              </label>
              {workloadType === 'virtual-machine' && (
                <label className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input type="radio" checked={sourceType === 'none'} onChange={() => setSourceType('none')} />
                  Empty VM (for ISO install)
                </label>
              )}
            </div>

            {sourceType === 'remote' && (
              <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5">
                <select
                  value={presets.some((p) => p.alias === remoteAlias) ? remoteAlias : ''}
                  onChange={(e) => e.target.value && setRemoteAlias(e.target.value)}
                  className="px-3 py-2 border border-slate-300 rounded-md bg-white"
                >
                  <option value="">Select preset OS image...</option>
                  {presets.map((p) => (
                    <option key={p.alias} value={p.alias}>
                      {p.label}
                    </option>
                  ))}
                </select>
                <input
                  value={remoteAlias}
                  onChange={(e) => setRemoteAlias(e.target.value)}
                  placeholder="e.g. debian/12/cloud"
                  className="px-3 py-2 border border-slate-300 rounded-md bg-white font-mono"
                />
              </div>
            )}

            {sourceType === 'local' && (
              <select
                value={localFingerprint}
                onChange={(e) => setLocalFingerprint(e.target.value)}
                required
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white font-mono"
              >
                <option value="">Select a local {workloadType} image...</option>
                {matchingLocalImages.map((img) => (
                  <option key={img.fingerprint} value={img.fingerprint}>
                    {img.properties?.description || img.aliases?.[0]?.name || img.fingerprint.slice(0, 12)} (
                    {img.architecture} · {formatBytes(img.size)})
                  </option>
                ))}
              </select>
            )}

            {sourceType === 'none' && workloadType === 'virtual-machine' && (
              <div className="space-y-2 pt-1">
                <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5 items-center">
                  <select
                    value={isoVolume}
                    onChange={(e) => setIsoVolume(e.target.value)}
                    className="px-3 py-2 border border-slate-300 rounded-md bg-white font-mono"
                  >
                    <option value="">No boot ISO attached (blank disk)</option>
                    {[
                      ...snapshot.volumes
                        .filter((v) => v.content_type === 'iso')
                        .map((v) => v.name),
                      ...uploadedISOs,
                    ]
                      .filter((v, i, a) => a.indexOf(v) === i)
                      .map((vName) => (
                        <option key={vName} value={vName}>
                          [ISO] {vName} (boot.priority=10)
                        </option>
                      ))}
                  </select>
                  <label className="inline-flex items-center justify-center gap-2 px-3 py-2 rounded-md border border-indigo-300 bg-indigo-50 hover:bg-indigo-100 text-indigo-900 font-semibold cursor-pointer">
                    {isoUploading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : null}
                    {isoUploading ? 'Uploading ISO...' : 'Upload .iso to Pool'}
                    <input
                      type="file"
                      accept=".iso"
                      className="hidden"
                      disabled={isoUploading}
                      onChange={async (e) => {
                        const file = e.target.files?.[0];
                        if (!file) return;
                        const cleanName = file.name.replace(/\.iso$/i, '').replace(/[^a-zA-Z0-9._-]/g, '-');
                        setIsoUploading(true);
                        setIsoUploadMsg('');
                        try {
                          const targetPool = pool || snapshot.storage_pools[0]?.name || 'default';
                          const res = await api.uploadISOVolume(snapshot.host.id, targetPool, cleanName, file);
                          setUploadedISOs((prev) => [...prev, res.name]);
                          setIsoVolume(res.name);
                          setIsoUploadMsg(`Uploaded ISO "${res.name}" to pool ${res.pool} and selected for boot.`);
                        } catch (err) {
                          setIsoUploadMsg(err instanceof Error ? err.message : 'ISO upload failed');
                        } finally {
                          setIsoUploading(false);
                        }
                      }}
                    />
                  </label>
                </div>
                {isoUploadMsg && <div className="text-[11px] text-indigo-900 bg-indigo-50 border border-indigo-200 px-2.5 py-1 rounded">{isoUploadMsg}</div>}
              </div>
            )}
          </div>

          {/* Compute, Storage & Network */}
          <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1">vCPU Limit</label>
              <input
                value={cpuLimit}
                onChange={(e) => setCpuLimit(e.target.value)}
                placeholder="2"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Memory Limit</label>
              <input
                value={memLimit}
                onChange={(e) => setMemLimit(e.target.value)}
                placeholder="2GiB"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Storage Pool</label>
              <select
                value={pool}
                onChange={(e) => setPool(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                {snapshot.storage_pools.map((p) => (
                  <option key={p.name} value={p.name}>
                    {p.name} ({p.driver})
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Root Disk Size</label>
              <input
                value={rootSize}
                onChange={(e) => setRootSize(e.target.value)}
                placeholder="20GiB"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
          </div>

          {workloadType === 'virtual-machine' && (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block font-semibold text-slate-700 mb-1">VM Disk Controller / Bus</label>
                <select
                  value={rootDiskBus}
                  onChange={(e) => setRootDiskBus(e.target.value as 'virtio-scsi' | 'virtio-blk' | 'nvme')}
                  className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white font-mono"
                >
                  <option value="virtio-scsi">virtio-scsi (Default, TRIM/discard, scalable)</option>
                  <option value="virtio-blk">virtio-blk (Lowest overhead / latency)</option>
                  <option value="nvme">nvme (PCIe NVMe — native Windows &amp; Linux driver)</option>
                </select>
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Primary Network (eth0)</label>
              <select
                value={network}
                onChange={(e) => setNetwork(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                <option value="">Use default profile network</option>
                {snapshot.networks.map((n) => (
                  <option key={n.name} value={n.name}>
                    {n.name} ({n.type}
                    {n.config?.['ipv4.address'] ? ` · ${n.config['ipv4.address']}` : ''})
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Static IPv4 (optional)</label>
              <input
                value={staticIPv4}
                onChange={(e) => setStaticIPv4(e.target.value)}
                placeholder="DHCP if empty (e.g. 10.10.0.50)"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
          </div>

          {/* Cloud-init (GS08) */}
          <div className="space-y-2 p-3.5 bg-slate-50 border border-slate-200 rounded-lg">
            <div className="font-semibold text-slate-700 flex items-center gap-1.5">
              <KeyRound className="w-3.5 h-3.5 text-teal-600" /> Cloud-Init Customization (optional)
            </div>
            <input
              value={sshKey}
              onChange={(e) => setSshKey(e.target.value)}
              placeholder="SSH Public Key (ssh-ed25519 AAAA...)"
              className="w-full px-3 py-1.5 border border-slate-300 rounded-md bg-white font-mono"
            />
            <textarea
              rows={2}
              value={cloudInit}
              onChange={(e) => setCloudInit(e.target.value)}
              placeholder="Or custom #cloud-config YAML (overrides SSH key field if filled)"
              className="w-full px-3 py-1.5 border border-slate-300 rounded-md bg-white font-mono"
            />
          </div>

          {/* Flags */}
          <div className="flex flex-wrap items-center gap-5">
            <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
              <input type="checkbox" checked={startNow} onChange={(e) => setStartNow(e.target.checked)} />
              Start immediately after creation
            </label>
            {workloadType === 'virtual-machine' && (
              <>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                  <input type="checkbox" checked={statefulMig} onChange={(e) => setStatefulMig(e.target.checked)} />
                  Enable Stateful Live Migration (`migration.stateful=true`)
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                  <input type="checkbox" checked={secureBoot} onChange={(e) => setSecureBoot(e.target.checked)} />
                  UEFI Secure Boot
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                  <input type="checkbox" checked={securitySEV} onChange={(e) => setSecuritySEV(e.target.checked)} />
                  AMD SEV
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800">
                  <input type="checkbox" checked={securitySEVES} onChange={(e) => { setSecuritySEVES(e.target.checked); if (e.target.checked) setSecuritySEV(true); }} />
                  SEV-ES
                </label>
                <label className="inline-flex items-center gap-2 cursor-pointer font-medium text-slate-800" title="Incus 7.8 AMD SEV-SNP memory encryption + integrity (disables memory hotplug)">
                  <input type="checkbox" checked={securitySEVSNP} onChange={(e) => { setSecuritySEVSNP(e.target.checked); if (e.target.checked) setSecuritySEV(true); }} />
                  AMD SEV-SNP (Incus 7.8)
                </label>
                {securitySEVSNP && (
                  <div className="w-full text-[11px] text-amber-800 bg-amber-50 border border-amber-200 px-2.5 py-1 rounded">
                    AMD SEV-SNP enables memory integrity protection on Incus 7.8+. Memory hotplug is unavailable and all vCPUs are fixed at startup.
                  </div>
                )}
              </>
            )}
          </div>

          <div className="flex items-center justify-end gap-2 pt-2 border-t border-slate-200">
            <button
              type="button"
              onClick={onClose}
              className="px-3.5 py-2 rounded-md border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={busy || !name.trim()}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-md bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
            >
              {busy ? <Loader2 className="w-4 h-4 animate-spin" /> : <Rocket className="w-4 h-4" />}
              Create {workloadType === 'virtual-machine' ? 'VM' : 'Container'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
