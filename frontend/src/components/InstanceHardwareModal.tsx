import React, { useEffect, useState } from 'react';
import { Cpu, X, Trash2, Plus, RefreshCw } from 'lucide-react';
import type { HostSnapshot, Instance } from '../types';

interface Props {
  snapshot: HostSnapshot;
  instance: Instance;
  onClose: () => void;
  onUpdated: () => void;
}

interface HardwareSnapshot {
  config: Record<string, string>;
  devices: Record<string, Record<string, string>>;
}

export const InstanceHardwareModal: React.FC<Props> = ({ snapshot, instance, onClose, onUpdated }) => {
  const [hw, setHw] = useState<HardwareSnapshot | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  // Form fields
  const [limitsCPU, setLimitsCPU] = useState('');
  const [limitsCPUNodes, setLimitsCPUNodes] = useState('');
  const [secureBoot, setSecureBoot] = useState<'' | 'true' | 'false'>('');
  const [securityCSM, setSecurityCSM] = useState<'' | 'true' | 'false'>('');
  const [gpuPCI, setGpuPCI] = useState('');
  const [gpuType, setGpuType] = useState('physical');
  const [gpuMigCI, setGpuMigCI] = useState('');
  const [gpuMigGI, setGpuMigGI] = useState('');
  const [pciAddress, setPciAddress] = useState('');
  const [pciReBAR, setPciReBAR] = useState(false);
  const [usbSelection, setUsbSelection] = useState('');
  const [usbVendor, setUsbVendor] = useState('');
  const [usbProduct, setUsbProduct] = useState('');
  const [enableTPM, setEnableTPM] = useState(false);

  const hostGPUs = snapshot.resources?.gpu?.cards || [];
  const hostPCIs = snapshot.resources?.pci?.devices || [];
  const hostUSBs = snapshot.resources?.usb?.devices || [];

  const loadHardware = async () => {
    setLoading(true);
    setErr('');
    try {
      const res = await fetch(
        `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(instance.name)}/hardware?project=${encodeURIComponent(instance.project || 'default')}`,
        { credentials: 'include' }
      );
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      setHw(data as HardwareSnapshot);
      setLimitsCPU(data.config?.['limits.cpu'] || '');
      setLimitsCPUNodes(data.config?.['limits.cpu.nodes'] || '');
      setSecureBoot(data.config?.['security.secureboot'] === 'true' ? 'true' : data.config?.['security.secureboot'] === 'false' ? 'false' : '');
      setSecurityCSM(data.config?.['security.csm'] === 'true' ? 'true' : data.config?.['security.csm'] === 'false' ? 'false' : '');
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to inspect hardware');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadHardware();
  }, [snapshot.host.id, instance.name, instance.project]);

  const handleDetach = async (devName: string) => {
    setSaving(true);
    setErr('');
    setMsg('');
    try {
      const res = await fetch(
        `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(instance.name)}/hardware`,
        {
          method: 'PUT',
          credentials: 'include',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ project: instance.project || 'default', remove_devices: [devName] }),
        }
      );
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      setMsg(`Detached "${devName}".`);
      await loadHardware();
      onUpdated();
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Detach failed');
    } finally {
      setSaving(false);
    }
  };

  const handleApply = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setErr('');
    setMsg('');
    const body: Record<string, unknown> = { project: instance.project || 'default' };
    if (limitsCPU.trim()) body.limits_cpu = limitsCPU.trim();
    if (limitsCPUNodes.trim()) body.limits_cpu_nodes = limitsCPUNodes.trim();
    if (secureBoot !== '') body.secure_boot = secureBoot === 'true';
    if (securityCSM !== '') body.security_csm = securityCSM === 'true';
    if (gpuPCI.trim()) {
      body.gpu = { pci: gpuPCI.trim(), gputype: gpuType, mig_ci: gpuMigCI.trim(), mig_gi: gpuMigGI.trim() };
    }
    if (pciAddress.trim()) {
      body.pci = { address: pciAddress.trim(), rebar: pciReBAR };
    }
    const vID = usbVendor.trim() || (usbSelection.includes(':') ? usbSelection.split(':')[0] : '');
    const pID = usbProduct.trim() || (usbSelection.includes(':') ? usbSelection.split(':')[1] : '');
    if (vID || pID) {
      body.usb = { vendorid: vID, productid: pID };
    }
    if (enableTPM) body.enable_tpm = true;
    try {
      const res = await fetch(
        `/api/v1/hosts/${encodeURIComponent(snapshot.host.id)}/instances/${encodeURIComponent(instance.name)}/hardware`,
        {
          method: 'PUT',
          credentials: 'include',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
        }
      );
      const data = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
      setMsg('Hardware configuration updated.');
      setGpuPCI('');
      setPciAddress('');
      setUsbSelection('');
      setUsbVendor('');
      setUsbProduct('');
      setEnableTPM(false);
      await loadHardware();
      onUpdated();
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Hardware update failed');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 bg-slate-900/60 flex items-center justify-center p-4">
      <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-700 rounded-xl shadow-2xl max-w-2xl w-full max-h-[90vh] overflow-y-auto">
        <div className="px-5 py-3.5 border-b border-slate-200 dark:border-slate-800 flex items-center justify-between">
          <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100 flex items-center gap-2">
            <Cpu className="w-4 h-4 text-teal-600" /> Edit Virtual Hardware — {instance.name}
          </h3>
          <div className="flex items-center gap-2">
            <button onClick={() => void loadHardware()} className="p-1 text-slate-500 hover:text-slate-800 cursor-pointer" title="Refresh">
              <RefreshCw className="w-4 h-4" />
            </button>
            <button onClick={onClose} className="p-1 text-slate-500 hover:text-slate-800 cursor-pointer" title="Close">
              <X className="w-4 h-4" />
            </button>
          </div>
        </div>

        <div className="p-5 space-y-4 text-xs">
          {msg && <div className="bg-emerald-50 border border-emerald-200 text-emerald-900 px-3 py-2 rounded">{msg}</div>}
          {err && <div className="bg-red-50 border border-red-200 text-red-900 px-3 py-2 rounded">{err}</div>}

          {/* Attached Hardware Devices */}
          <div className="rounded-lg border border-slate-200 dark:border-slate-800 p-3 space-y-2">
            <div className="font-bold text-slate-800 dark:text-slate-200">
              Currently Attached Pass-Through & Security Devices ({Object.keys(hw?.devices || {}).length})
            </div>
            {loading ? (
              <div className="text-slate-400">Loading hardware from Incus...</div>
            ) : Object.keys(hw?.devices || {}).length === 0 ? (
              <div className="text-slate-400">No GPU, PCI, USB, or vTPM devices attached.</div>
            ) : (
              <div className="space-y-1.5">
                {Object.entries(hw?.devices || {}).map(([devName, spec]) => (
                  <div key={devName} className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded bg-slate-50 dark:bg-slate-800 font-mono">
                    <span>
                      <strong>{devName}</strong> · {spec.type}
                      {spec.gputype ? ` (${spec.gputype})` : ''}
                      {spec.pci || spec.address ? ` @ ${spec.pci || spec.address}` : ''}
                      {spec['pci.rebar'] === 'true' ? ' [ReBAR]' : ''}
                      {spec.vendorid ? ` USB ${spec.vendorid}:${spec.productid || '*'}` : ''}
                    </span>
                    <button
                      disabled={saving}
                      onClick={() => void handleDetach(devName)}
                      className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-red-600 hover:bg-red-700 text-white font-sans font-semibold cursor-pointer disabled:opacity-40"
                    >
                      <Trash2 className="w-3 h-3" /> Detach
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>

          <form onSubmit={handleApply} className="space-y-4">
            {/* CPU Topology & UEFI */}
            <div className="grid grid-cols-2 gap-3">
              <div>
                <label className="block font-semibold text-slate-700 dark:text-slate-300 mb-1">CPU Limit / Pinning (`limits.cpu`)</label>
                <input value={limitsCPU} onChange={(e) => setLimitsCPU(e.target.value)} placeholder="e.g. 4 or 0-3" className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-700 dark:text-slate-300 mb-1">NUMA Nodes (`limits.cpu.nodes`)</label>
                <input value={limitsCPUNodes} onChange={(e) => setLimitsCPUNodes(e.target.value)} placeholder="e.g. 0 or 0,1" className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-700 dark:text-slate-300 mb-1">UEFI SecureBoot</label>
                <select value={secureBoot} onChange={(e) => setSecureBoot(e.target.value as '' | 'true' | 'false')} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="">Unchanged</option>
                  <option value="true">Enabled</option>
                  <option value="false">Disabled</option>
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-700 dark:text-slate-300 mb-1">UEFI Legacy CSM</label>
                <select value={securityCSM} onChange={(e) => setSecurityCSM(e.target.value as '' | 'true' | 'false')} className="w-full px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="">Unchanged</option>
                  <option value="true">Enabled</option>
                  <option value="false">Disabled</option>
                </select>
              </div>
            </div>

            {/* Host GPU Dropdown */}
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 p-3 space-y-2">
              <div className="font-bold text-slate-800 dark:text-slate-200">Attach GPU (Physical / SR-IOV / vGPU mdev / NVIDIA MIG)</div>
              <div className="grid grid-cols-2 gap-2">
                <select value={gpuPCI} onChange={(e) => setGpuPCI(e.target.value)} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono">
                  <option value="">Select host GPU ({hostGPUs.length} detected)...</option>
                  {hostGPUs.map((g) => (
                    <option key={g.pci_address} value={g.pci_address}>
                      {g.pci_address} — {g.vendor} {g.product} ({g.driver || 'no driver'})
                    </option>
                  ))}
                </select>
                <select value={gpuType} onChange={(e) => setGpuType(e.target.value)} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="physical">physical</option>
                  <option value="sriov">sriov (SR-IOV VF)</option>
                  <option value="mdev">mdev (vGPU)</option>
                  <option value="mig">mig (NVIDIA MIG)</option>
                </select>
                <input value={gpuPCI} onChange={(e) => setGpuPCI(e.target.value)} placeholder="Or enter PCI address manually (0000:01:00.0)" className="col-span-2 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                {gpuType === 'mig' && (
                  <>
                    <input value={gpuMigCI} onChange={(e) => setGpuMigCI(e.target.value)} placeholder="mig.ci (Compute Instance ID)" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                    <input value={gpuMigGI} onChange={(e) => setGpuMigGI(e.target.value)} placeholder="mig.gi (GPU Instance ID)" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                  </>
                )}
              </div>
            </div>

            {/* Host PCI Dropdown with IOMMU Groups */}
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 p-3 space-y-2">
              <div className="font-bold text-slate-800 dark:text-slate-200">Attach PCI Device (with IOMMU Group Visibility)</div>
              <div className="grid grid-cols-3 gap-2 items-center">
                <select value={pciAddress} onChange={(e) => setPciAddress(e.target.value)} className="col-span-2 px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono">
                  <option value="">Select host PCI device ({hostPCIs.length} detected)...</option>
                  {hostPCIs.map((p) => (
                    <option key={p.pci_address} value={p.pci_address}>
                      [IOMMU {p.iommu_group}] {p.pci_address} — {p.vendor} {p.product}
                    </option>
                  ))}
                </select>
                <label className="flex items-center gap-1.5">
                  <input type="checkbox" checked={pciReBAR} onChange={(e) => setPciReBAR(e.target.checked)} /> PCI ReBAR
                </label>
              </div>
            </div>

            {/* Host USB Dropdown + vTPM */}
            <div className="rounded-lg border border-slate-200 dark:border-slate-800 p-3 space-y-2">
              <div className="font-bold text-slate-800 dark:text-slate-200">Attach USB Device & vTPM 2.0</div>
              <div className="grid grid-cols-2 gap-2">
                <select value={usbSelection} onChange={(e) => setUsbSelection(e.target.value)} className="col-span-2 px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono">
                  <option value="">Select host USB device ({hostUSBs.length} detected)...</option>
                  {hostUSBs.map((u, idx) => (
                    <option key={`${u.vendor_id}:${u.product_id}-${idx}`} value={`${u.vendor_id}:${u.product_id}`}>
                      {u.vendor_id}:{u.product_id} — {u.vendor} {u.product} (bus {u.bus_address})
                    </option>
                  ))}
                </select>
                <input value={usbVendor} onChange={(e) => setUsbVendor(e.target.value)} placeholder="Manual vendorid (e.g. 046d)" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
                <input value={usbProduct} onChange={(e) => setUsbProduct(e.target.value)} placeholder="Manual productid (e.g. c52b)" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent font-mono" />
              </div>
              <label className="flex items-center gap-2 pt-1">
                <input type="checkbox" checked={enableTPM} onChange={(e) => setEnableTPM(e.target.checked)} /> Attach vTPM 2.0 (`/dev/tpm0`)
              </label>
            </div>

            <div className="flex justify-end gap-2 pt-2 border-t border-slate-200 dark:border-slate-800">
              <button type="button" onClick={onClose} className="px-3 py-1.5 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">
                Close
              </button>
              <button type="submit" disabled={saving} className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065f52] text-white font-semibold cursor-pointer disabled:opacity-40">
                <Plus className="w-3.5 h-3.5" /> Apply Hardware Changes
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  );
};
