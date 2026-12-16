import React, { useEffect, useState } from 'react';
import { Cpu, Plus, Trash2 } from 'lucide-react';
import { api } from '../api';

interface HardwareProfilesPanelProps {
  hostId: string;
  isAdmin: boolean;
  onSync: () => void;
}

export const HardwareProfilesPanel: React.FC<HardwareProfilesPanelProps> = ({ hostId, isAdmin, onSync }) => {
  const [profiles, setProfiles] = useState<Awaited<ReturnType<typeof api.listHardwareProfiles>>['profiles']>([]);
  const [name, setName] = useState('');
  const [desc, setDesc] = useState('');
  const [devType, setDevType] = useState<'pci' | 'gpu'>('pci');
  const [address, setAddress] = useState('');
  const [msg, setMsg] = useState('');

  const load = async () => {
    try {
      const res = await api.listHardwareProfiles(hostId);
      setProfiles(res.profiles || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, [hostId]);

  return (
    <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
      <div>
        <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
          <Cpu className="w-4 h-4 text-teal-600" /> PCI / GPU DirectPath Hardware Profile Groups
        </h3>
        <p className="text-slate-500">
          Bundle physical PCI or GPU addresses into reusable Incus profiles so VMs can claim passthrough hardware cleanly by attaching the profile.
        </p>
      </div>

      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3 py-1.5 rounded">{msg}</div>}

      {isAdmin && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            try {
              await api.createHardwareProfile(hostId, {
                name: name.trim(),
                description: desc.trim(),
                devices: [{ name: `${devType}-0`, type: devType, address: address.trim() }],
              });
              setName('');
              setDesc('');
              setAddress('');
              setMsg('Hardware passthrough profile created.');
              load();
              onSync();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to create hardware profile');
            }
          }}
          className="grid grid-cols-1 md:grid-cols-5 gap-2 items-end"
        >
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Profile Name</label>
            <input
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="gpu-passthrough-0"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Device Type</label>
            <select
              value={devType}
              onChange={(e) => setDevType(e.target.value as 'pci' | 'gpu')}
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
            >
              <option value="pci">Raw PCIe (VFIO)</option>
              <option value="gpu">Physical GPU</option>
            </select>
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">PCI Bus Address</label>
            <input
              required
              value={address}
              onChange={(e) => setAddress(e.target.value)}
              placeholder="0000:01:00.0"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Description</label>
            <input
              value={desc}
              onChange={(e) => setDesc(e.target.value)}
              placeholder="Dedicated HBA / GPU"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
            />
          </div>
          <button
            type="submit"
            className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> Create Group
          </button>
        </form>
      )}

      <div className="border border-slate-200 rounded divide-y divide-slate-100">
        {profiles.length === 0 ? (
          <div className="p-4 text-center text-slate-400">No PCI/GPU hardware profile groups defined on this host yet.</div>
        ) : (
          profiles.map((p) => (
            <div key={p.name} className="px-3 py-2 flex items-center justify-between gap-3">
              <div>
                <div className="font-mono font-bold text-slate-900">
                  {p.name}{' '}
                  {p.description && <span className="font-sans font-normal text-slate-500">— {p.description}</span>}
                </div>
                <div className="font-mono text-[11px] text-teal-800">
                  {Object.entries(p.devices || {})
                    .map(([k, v]) => `${k}: ${v.type} (${v.address || v.pci || 'auto'})`)
                    .join(' · ')}
                </div>
                <div className="text-[11px] text-slate-500">
                  Claimed by: {(p.used_by || []).length > 0 ? p.used_by.map((u) => u.replace('/1.0/instances/', '')).join(', ') : 'Unassigned'}
                </div>
              </div>
              {isAdmin && (p.used_by || []).length === 0 && (
                <button
                  onClick={async () => {
                    if (window.confirm(`Delete hardware profile "${p.name}"?`)) {
                      await api.deleteHardwareProfile(hostId, p.name);
                      load();
                      onSync();
                    }
                  }}
                  className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          ))
        )}
      </div>
    </div>
  );
};
