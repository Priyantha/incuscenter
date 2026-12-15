import React, { useEffect, useState } from 'react';
import { X, Upload, Loader2, CheckCircle2, AlertTriangle } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot } from '../types';

interface ImportVMModalProps {
  snapshot: HostSnapshot;
  onClose: () => void;
  onStarted: (taskId: string) => void;
}

export const ImportVMModal: React.FC<ImportVMModalProps> = ({ snapshot, onClose, onStarted }) => {
  const [file, setFile] = useState<File | null>(null);
  const [name, setName] = useState('');
  const [pool, setPool] = useState(snapshot.storage_pools[0]?.name || '');
  const [network, setNetwork] = useState(snapshot.networks[0]?.name || '');
  const [cpu, setCpu] = useState('2');
  const [memory, setMemory] = useState('4GiB');
  const [secureBoot, setSecureBoot] = useState(false);
  const [startNow, setStartNow] = useState(false);
  const [imageOnly, setImageOnly] = useState(false);
  const [caps, setCaps] = useState<{ qemu_img_available: boolean; supported_formats: string[] } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    api
      .importCapabilities(snapshot.host.id)
      .then((c) => setCaps(c))
      .catch(() => setCaps(null));
  }, [snapshot.host.id]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!file) return;
    setBusy(true);
    setError('');
    try {
      const res = await api.importVM(snapshot.host.id, file, {
        project: 'default',
        name: name.trim() || undefined,
        pool,
        network: network || undefined,
        cpu: cpu.trim() || undefined,
        memory: memory.trim() || undefined,
        secure_boot: secureBoot,
        start_now: startNow,
        image_only: imageOnly,
      });
      onStarted(res.task.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'VM import failed');
      setBusy(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 bg-slate-900/50 backdrop-blur-[1px] flex items-center justify-center p-4">
      <div className="bg-white rounded-xl shadow-2xl border border-slate-200 w-full max-w-xl overflow-hidden">
        <div className="px-5 py-4 border-b border-slate-200 bg-slate-50 flex items-center justify-between">
          <div>
            <h3 className="text-base font-bold text-slate-900 flex items-center gap-2">
              <Upload className="w-4 h-4 text-teal-600" />
              Import VM Disk / Appliance on <span className="font-mono text-teal-800">{snapshot.host.name}</span>
            </h3>
            <p className="text-xs text-slate-500 mt-0.5">
              Import OVA, VMDK, QCOW2, or RAW virtual disks into an Incus KVM virtual machine.
            </p>
          </div>
          <button onClick={onClose} className="p-1 text-slate-400 hover:text-slate-700 cursor-pointer">
            <X className="w-5 h-5" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="p-5 space-y-4 text-xs">
          {caps && (
            <div
              className={`px-3 py-2 rounded-lg border flex items-center gap-2 ${
                caps.qemu_img_available
                  ? 'bg-emerald-50 border-emerald-200 text-emerald-900'
                  : 'bg-amber-50 border-amber-200 text-amber-900'
              }`}
            >
              {caps.qemu_img_available ? (
                <CheckCircle2 className="w-4 h-4 shrink-0 text-emerald-600" />
              ) : (
                <AlertTriangle className="w-4 h-4 shrink-0 text-amber-600" />
              )}
              <span>
                {caps.qemu_img_available
                  ? `qemu-img detected — full support for ${caps.supported_formats.join(', ')}`
                  : 'qemu-img is not installed on the IncusCenter server — .raw/.img files work directly; install qemu-utils for .ova/.vmdk/.qcow2 conversion.'}
              </span>
            </div>
          )}

          {error && <div className="p-3 rounded bg-red-50 border border-red-200 text-red-800">{error}</div>}

          <div>
            <label className="block font-semibold text-slate-700 mb-1">Virtual Disk / OVA File</label>
            <input
              required
              type="file"
              accept=".ova,.vmdk,.qcow2,.raw,.img,.vdi,.vhdx"
              onChange={(e) => {
                const f = e.target.files?.[0] || null;
                setFile(f);
                if (f && !name) {
                  setName(f.name.replace(/\.[^.]+$/, '').toLowerCase().replace(/[^a-z0-9-]/g, '-'));
                }
              }}
              className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
            />
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Target VM Name</label>
              <input
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="imported-vm-01"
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
              <label className="block font-semibold text-slate-700 mb-1">vCPU Limit (auto from OVF if empty)</label>
              <input
                value={cpu}
                onChange={(e) => setCpu(e.target.value)}
                placeholder="2"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Memory Limit (auto from OVF if empty)</label>
              <input
                value={memory}
                onChange={(e) => setMemory(e.target.value)}
                placeholder="4GiB"
                className="w-full px-3 py-2 border border-slate-300 rounded-md font-mono"
              />
            </div>
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-700 mb-1">Network</label>
              <select
                value={network}
                onChange={(e) => setNetwork(e.target.value)}
                className="w-full px-3 py-2 border border-slate-300 rounded-md bg-white"
              >
                <option value="">Profile default</option>
                {snapshot.networks.map((n) => (
                  <option key={n.name} value={n.name}>
                    {n.name} ({n.type})
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="flex flex-wrap gap-4 bg-slate-50 border border-slate-200 rounded-lg px-3.5 py-2.5">
            <label className="inline-flex items-center gap-1.5 cursor-pointer font-medium text-slate-700">
              <input type="checkbox" checked={secureBoot} onChange={(e) => setSecureBoot(e.target.checked)} />
              Enable UEFI Secure Boot
            </label>
            <label className="inline-flex items-center gap-1.5 cursor-pointer font-medium text-slate-700">
              <input type="checkbox" checked={imageOnly} onChange={(e) => setImageOnly(e.target.checked)} />
              Import as reusable image only
            </label>
            {!imageOnly && (
              <label className="inline-flex items-center gap-1.5 cursor-pointer font-medium text-slate-700">
                <input type="checkbox" checked={startNow} onChange={(e) => setStartNow(e.target.checked)} />
                Start VM after import
              </label>
            )}
          </div>

          <div className="flex justify-end gap-2 pt-2 border-t border-slate-200">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 rounded-md border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={busy || !file}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-md bg-[#087363] hover:bg-[#065d51] disabled:opacity-50 text-white font-semibold cursor-pointer"
            >
              {busy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Upload className="w-3.5 h-3.5" />}
              {busy ? 'Uploading & Importing...' : 'Start VM Import'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
};
