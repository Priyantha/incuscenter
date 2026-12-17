import React, { useEffect, useState } from 'react';
import { Globe, Cpu, Plus, Trash2, CheckCircle2, AlertTriangle, RefreshCw, Copy, Clock } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
}

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    ...opts,
  });
  const text = await res.text();
  let data: any = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: text };
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const IPAMAndOvercommitPanel: React.FC<Props> = ({ snapshots, userRole }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [sub, setSub] = useState<'ipam' | 'overcommit'>('ipam');
  const [notice, setNotice] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  // IPAM state
  const [providers, setProviders] = useState<any[]>([]);
  const [pools, setPools] = useState<any[]>([]);
  const [selectedPoolId, setSelectedPoolId] = useState('');
  const [allocations, setAllocations] = useState<any[]>([]);
  const [generatedSnippet, setGeneratedSnippet] = useState<{ netplan: string; cli: string; ip: string; provider: string } | null>(null);

  // New Pool form
  const [poolName, setPoolName] = useState('');
  const [providerProfile, setProviderProfile] = useState('ovh_vmac');
  const [cidr, setCidr] = useState('');
  const [gateway, setGateway] = useState('');
  const [poolHostId, setPoolHostId] = useState(snapshots[0]?.host.id || '');
  const [parentIface, setParentIface] = useState('eno1');
  const [cooldownMin, setCooldownMin] = useState(60);
  const [autoPopulate, setAutoPopulate] = useState(true);

  // Add single IP + vMAC
  const [newIP, setNewIP] = useState('');
  const [newVMAC, setNewVMAC] = useState('');

  // Allocate IP to instance
  const allInstances = snapshots.flatMap((s) =>
    (s.instances || []).map((i) => ({
      key: `${s.host.id}|${i.project || 'default'}|${i.name}`,
      host_id: s.host.id,
      host_name: s.host.name,
      project: i.project || 'default',
      instance_name: i.name,
    }))
  );
  const [allocTarget, setAllocTarget] = useState(allInstances[0]?.key || '');
  const [allocVMAC, setAllocVMAC] = useState('');
  const [applyToIncus, setApplyToIncus] = useState(false);

  // Overcommit state
  const [overcommitRows, setOvercommitRows] = useState<any[]>([]);
  const [edits, setEdits] = useState<Record<string, { cpu: number; ram: number; storage: number; notes: string }>>({});

  const flash = (ok: boolean, text: string) => setNotice({ ok, text });

  const loadIPAM = async () => {
    try {
      const [provRes, poolRes] = await Promise.all([
        reqJSON<{ providers: any[] }>('/api/v1/ipam/providers'),
        reqJSON<{ pools: any[] }>('/api/v1/ipam/pools'),
      ]);
      setProviders(provRes.providers || []);
      const list = poolRes.pools || [];
      setPools(list);
      const activeId = selectedPoolId && list.some((p) => p.id === selectedPoolId) ? selectedPoolId : list[0]?.id || '';
      setSelectedPoolId(activeId);
      if (activeId) {
        const aRes = await reqJSON<{ allocations: any[] }>(`/api/v1/ipam/pools/${activeId}/allocations`);
        setAllocations(aRes.allocations || []);
      } else {
        setAllocations([]);
      }
    } catch {
      /* ignore */
    }
  };

  const loadOvercommit = async () => {
    try {
      const res = await reqJSON<{ hosts: any[] }>('/api/v1/ops/overcommit');
      const rows = res.hosts || [];
      setOvercommitRows(rows);
      const nextEdits: Record<string, { cpu: number; ram: number; storage: number; notes: string }> = {};
      rows.forEach((r) => {
        nextEdits[r.host_id] = { cpu: r.cpu_ratio, ram: r.ram_ratio, storage: r.storage_ratio, notes: r.notes || '' };
      });
      setEdits(nextEdits);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    if (sub === 'ipam') loadIPAM();
    else loadOvercommit();
  }, [sub]);

  useEffect(() => {
    if (selectedPoolId) {
      reqJSON<{ allocations: any[] }>(`/api/v1/ipam/pools/${selectedPoolId}/allocations`)
        .then((r) => setAllocations(r.allocations || []))
        .catch(() => {});
    }
  }, [selectedPoolId]);

  const activeProvider = providers.find((p) => p.id === providerProfile);
  const selectedPool = pools.find((p) => p.id === selectedPoolId);

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-3 flex flex-wrap gap-2">
        <button
          onClick={() => { setSub('ipam'); setNotice(null); }}
          className={`px-3 py-1.5 rounded text-xs font-semibold flex items-center gap-1.5 border ${
            sub === 'ipam' ? 'bg-teal-600 text-white border-teal-600' : 'bg-slate-50 text-slate-700 border-slate-200'
          }`}
        >
          <Globe className="w-3.5 h-3.5" /> Dual-Stack IPAM (OVH / Hetzner / Scaleway)
        </button>
        <button
          onClick={() => { setSub('overcommit'); setNotice(null); }}
          className={`px-3 py-1.5 rounded text-xs font-semibold flex items-center gap-1.5 border ${
            sub === 'overcommit' ? 'bg-teal-600 text-white border-teal-600' : 'bg-slate-50 text-slate-700 border-slate-200'
          }`}
        >
          <Cpu className="w-3.5 h-3.5" /> Host Capacity Overcommit Ratios
        </button>
      </div>

      {notice && (
        <div className={`p-3 rounded-lg border text-xs flex items-center gap-2 ${notice.ok ? 'bg-emerald-50 border-emerald-200 text-emerald-800' : 'bg-rose-50 border-rose-200 text-rose-800'}`}>
          {notice.ok ? <CheckCircle2 className="w-4 h-4 shrink-0" /> : <AlertTriangle className="w-4 h-4 shrink-0" />}
          <span>{notice.text}</span>
        </div>
      )}

      {sub === 'ipam' && (
        <div className="space-y-4">
          {isAdmin && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900">Create Dual-Stack IPAM Pool</h3>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
                <input value={poolName} onChange={(e) => setPoolName(e.target.value)} placeholder="Pool name (e.g. OVH GRA Failover)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
                <select value={providerProfile} onChange={(e) => setProviderProfile(e.target.value)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                  {providers.map((p) => (
                    <option key={p.id} value={p.id}>{p.name}</option>
                  ))}
                </select>
                <input value={cidr} onChange={(e) => setCidr(e.target.value)} placeholder="CIDR (e.g. 51.210.10.0/29 or 2001:41d0::/64)" className="border border-slate-200 rounded px-2 py-1.5 text-xs font-mono" />
                <input value={gateway} onChange={(e) => setGateway(e.target.value)} placeholder="Gateway (OVH: host-ip.254, Hetzner: auto)" className="border border-slate-200 rounded px-2 py-1.5 text-xs font-mono" />
                <select value={poolHostId} onChange={(e) => setPoolHostId(e.target.value)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                  <option value="">All / Shared Pool</option>
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                  ))}
                </select>
                <div className="flex gap-2">
                  <input value={parentIface} onChange={(e) => setParentIface(e.target.value)} placeholder="Parent NIC (eno1)" className="w-1/2 border border-slate-200 rounded px-2 py-1.5 text-xs font-mono" />
                  <input type="number" min={0} value={cooldownMin} onChange={(e) => setCooldownMin(Number(e.target.value))} title="IP Cooldown (minutes)" className="w-1/2 border border-slate-200 rounded px-2 py-1.5 text-xs" />
                </div>
              </div>
              {activeProvider && (
                <div className="p-2.5 rounded bg-slate-50 border border-slate-200 text-xs text-slate-600">
                  <strong>{activeProvider.name}:</strong> NIC mode <code>{activeProvider.nic_mode}</code> · {activeProvider.requires_vmac ? 'Requires Virtual MAC (vMAC)' : 'No vMAC required'} · {activeProvider.uses_on_link_gw ? 'Uses /32 on-link gateway route' : 'Standard CIDR gateway'}. {activeProvider.notes}
                </div>
              )}
              <div className="flex items-center justify-between">
                <label className="flex items-center gap-2 text-xs text-slate-700">
                  <input type="checkbox" checked={autoPopulate} onChange={(e) => setAutoPopulate(e.target.checked)} />
                  Auto-populate usable host IPs from CIDR (up to 64 IPs)
                </label>
                <button
                  disabled={busy || !poolName.trim() || !cidr.trim()}
                  onClick={async () => {
                    setBusy(true);
                    try {
                      const res = await reqJSON<any>('/api/v1/ipam/pools', {
                        method: 'POST',
                        body: JSON.stringify({
                          name: poolName,
                          provider_profile: providerProfile,
                          cidr,
                          gateway,
                          host_id: poolHostId,
                          parent_interface: parentIface,
                          cooldown_minutes: cooldownMin,
                          auto_populate: autoPopulate,
                        }),
                      });
                      setPoolName('');
                      setCidr('');
                      flash(true, `Pool "${res.name}" created (IPv${res.ip_version}, ${res.populated_ips} IPs populated).`);
                      loadIPAM();
                    } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                  }}
                  className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold hover:bg-teal-700 disabled:opacity-50"
                >
                  <Plus className="w-3.5 h-3.5 inline mr-1" />Create Pool
                </button>
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-bold text-slate-900">IPAM Pools ({pools.length})</h3>
                <button onClick={loadIPAM} className="p-1 text-slate-500 hover:text-slate-800"><RefreshCw className="w-3.5 h-3.5" /></button>
              </div>
              {pools.length === 0 ? (
                <p className="text-xs text-slate-500">No IPAM pools configured yet.</p>
              ) : (
                pools.map((p) => (
                  <div
                    key={p.id}
                    onClick={() => setSelectedPoolId(p.id)}
                    className={`p-2.5 rounded border text-xs cursor-pointer transition ${
                      selectedPoolId === p.id ? 'border-teal-600 bg-teal-50/40' : 'border-slate-200 hover:bg-slate-50'
                    }`}
                  >
                    <div className="flex items-center justify-between font-bold text-slate-900">
                      <span>{p.name}</span>
                      {isAdmin && (
                        <button
                          onClick={async (e) => {
                            e.stopPropagation();
                            await reqJSON(`/api/v1/ipam/pools/${p.id}`, { method: 'DELETE' });
                            loadIPAM();
                          }}
                          className="text-rose-600 p-0.5"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )}
                    </div>
                    <div className="font-mono text-[11px] text-slate-600 mt-0.5">{p.cidr} · GW {p.gateway || 'auto'}</div>
                    <div className="text-[11px] text-slate-500 mt-0.5">{p.provider_profile} · Cooldown {p.cooldown_minutes}m</div>
                    <div className="flex gap-2 mt-1.5 text-[11px]">
                      <span className="text-emerald-700 font-semibold">{p.free_ips} free</span>
                      <span className="text-blue-700 font-semibold">{p.allocated_ips} used</span>
                      <span className="text-amber-700 font-semibold">{p.cooldown_ips} cooldown</span>
                    </div>
                  </div>
                ))
              )}
            </div>

            <div className="lg:col-span-2 bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              {!selectedPool ? (
                <p className="text-xs text-slate-500">Select or create an IPAM pool to inspect addresses and allocate IPs.</p>
              ) : (
                <>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <h3 className="text-sm font-bold text-slate-900">{selectedPool.name} — Address Inspector</h3>
                      <div className="text-xs text-slate-500">{selectedPool.provider_name}</div>
                    </div>
                  </div>

                  {canOperate && (
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-3 p-3 rounded bg-slate-50 border border-slate-200">
                      <div className="space-y-1.5">
                        <div className="text-xs font-semibold text-slate-700">Add Single IP + Optional Virtual MAC</div>
                        <div className="flex gap-1.5">
                          <input value={newIP} onChange={(e) => setNewIP(e.target.value)} placeholder="IP (e.g. 51.210.10.2)" className="w-1/2 border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
                          <input value={newVMAC} onChange={(e) => setNewVMAC(e.target.value)} placeholder="vMAC (02:00:00:...)" className="w-1/2 border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
                        </div>
                        <button
                          disabled={busy || !newIP.trim()}
                          onClick={async () => {
                            setBusy(true);
                            try {
                              await reqJSON(`/api/v1/ipam/pools/${selectedPool.id}/ips`, {
                                method: 'POST',
                                body: JSON.stringify({ ip_address: newIP, vmac: newVMAC }),
                              });
                              setNewIP('');
                              setNewVMAC('');
                              flash(true, 'IP added to pool.');
                              loadIPAM();
                            } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                          }}
                          className="px-2.5 py-1 bg-slate-800 text-white rounded text-xs font-semibold"
                        >
                          Add IP
                        </button>
                      </div>

                      <div className="space-y-1.5">
                        <div className="text-xs font-semibold text-slate-700">Allocate Next Free IP to Instance</div>
                        <select value={allocTarget} onChange={(e) => setAllocTarget(e.target.value)} className="w-full border border-slate-200 rounded px-2 py-1 text-xs">
                          {allInstances.map((i) => (
                            <option key={i.key} value={i.key}>{i.host_name} / {i.instance_name}</option>
                          ))}
                        </select>
                        <div className="flex items-center gap-2">
                          <input value={allocVMAC} onChange={(e) => setAllocVMAC(e.target.value)} placeholder="vMAC override (optional)" className="flex-1 border border-slate-200 rounded px-2 py-1 text-xs font-mono" />
                          <label className="flex items-center gap-1 text-[11px] text-slate-700">
                            <input type="checkbox" checked={applyToIncus} onChange={(e) => setApplyToIncus(e.target.checked)} />
                            Apply NIC
                          </label>
                        </div>
                        <button
                          disabled={busy || !allocTarget}
                          onClick={async () => {
                            setBusy(true);
                            const [host_id, project, instance_name] = allocTarget.split('|');
                            try {
                              const res = await reqJSON<any>(`/api/v1/ipam/pools/${selectedPool.id}/allocate`, {
                                method: 'POST',
                                body: JSON.stringify({ host_id, project, instance_name, vmac: allocVMAC, apply_to_incus: applyToIncus }),
                              });
                              setGeneratedSnippet({ netplan: res.netplan_yaml, cli: res.cli_snippet, ip: res.ip_address, provider: res.provider });
                              flash(true, `Allocated ${res.ip_address} to ${instance_name}${res.applied ? ' and applied to Incus' : ''}.`);
                              loadIPAM();
                            } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                          }}
                          className="px-2.5 py-1 bg-teal-600 text-white rounded text-xs font-semibold"
                        >
                          Allocate Next Free IP
                        </button>
                      </div>
                    </div>
                  )}

                  {generatedSnippet && (
                    <div className="p-3 rounded bg-slate-900 text-slate-100 text-xs space-y-2">
                      <div className="flex items-center justify-between font-semibold text-emerald-300">
                        <span>Generated Config for {generatedSnippet.ip} ({generatedSnippet.provider})</span>
                        <button onClick={() => navigator.clipboard?.writeText(generatedSnippet.netplan)} className="text-slate-300 hover:text-white flex items-center gap-1"><Copy className="w-3 h-3" />Copy Netplan</button>
                      </div>
                      <pre className="overflow-x-auto text-[11px] text-sky-300">{generatedSnippet.cli}</pre>
                      <pre className="overflow-x-auto text-[11px]">{generatedSnippet.netplan}</pre>
                    </div>
                  )}

                  <div className="overflow-x-auto max-h-80 overflow-y-auto">
                    <table className="w-full text-xs">
                      <thead className="text-left text-slate-500 border-b border-slate-200">
                        <tr><th className="py-1.5">IP Address</th><th>vMAC</th><th>Status</th><th>Instance / Cooldown</th><th>Action</th></tr>
                      </thead>
                      <tbody className="divide-y divide-slate-100">
                        {allocations.map((a) => (
                          <tr key={a.id}>
                            <td className="py-1.5 font-mono font-semibold">{a.ip_address}</td>
                            <td className="font-mono text-[11px] text-slate-500">{a.vmac || '-'}</td>
                            <td>
                              <span className={`px-1.5 py-0.5 rounded text-[11px] font-semibold ${
                                a.status === 'free' ? 'bg-emerald-100 text-emerald-800' :
                                a.status === 'allocated' ? 'bg-blue-100 text-blue-800' :
                                'bg-amber-100 text-amber-800'
                              }`}>{a.status}</span>
                            </td>
                            <td className="text-slate-600">
                              {a.status === 'allocated' ? a.instance_name : a.status === 'cooldown' && a.cooldown_until ? (
                                <span className="inline-flex items-center gap-1 text-amber-700"><Clock className="w-3 h-3" />until {new Date(a.cooldown_until).toLocaleTimeString()}</span>
                              ) : '-'}
                            </td>
                            <td>
                              {canOperate && a.status === 'allocated' && (
                                <button
                                  onClick={async () => {
                                    await reqJSON(`/api/v1/ipam/allocations/${a.id}/release`, { method: 'POST', body: '{}' });
                                    flash(true, `Released ${a.ip_address} into cooldown.`);
                                    loadIPAM();
                                  }}
                                  className="text-amber-700 hover:underline text-[11px] font-semibold"
                                >
                                  Release
                                </button>
                              )}
                              {isAdmin && a.status === 'cooldown' && (
                                <button
                                  onClick={async () => {
                                    await reqJSON(`/api/v1/ipam/allocations/${a.id}/release`, { method: 'POST', body: JSON.stringify({ skip_cooldown: true }) });
                                    flash(true, `Cleared cooldown for ${a.ip_address}.`);
                                    loadIPAM();
                                  }}
                                  className="text-teal-700 hover:underline text-[11px] font-semibold"
                                >
                                  End Cooldown
                                </button>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
            </div>
          </div>
        </div>
      )}

      {sub === 'overcommit' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <h3 className="text-sm font-bold text-slate-900">Compute Host Capacity Overcommit Ratios</h3>
          <p className="text-xs text-slate-500">
            Configure vCPU and RAM oversubscription ratios per host (e.g., <code>4.0x</code> vCPU for VPS hosting nodes) to track effective allocatable capacity.
          </p>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead className="text-left text-slate-500 border-b border-slate-200">
                <tr>
                  <th className="py-2">Host</th>
                  <th>Physical</th>
                  <th>CPU Ratio</th>
                  <th>RAM Ratio</th>
                  <th>Effective Capacity</th>
                  <th>Allocated</th>
                  {isAdmin && <th>Save</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {overcommitRows.map((r) => {
                  const ed = edits[r.host_id] || { cpu: r.cpu_ratio, ram: r.ram_ratio, storage: r.storage_ratio, notes: '' };
                  return (
                    <tr key={r.host_id}>
                      <td className="py-2 font-semibold">{r.host_name}</td>
                      <td>{r.physical_cpus} CPU · {r.physical_ram_gib} GiB</td>
                      <td>
                        <input
                          type="number"
                          step="0.5"
                          min="0.5"
                          max="16"
                          disabled={!isAdmin}
                          value={ed.cpu}
                          onChange={(e) => setEdits((prev) => ({ ...prev, [r.host_id]: { ...ed, cpu: Number(e.target.value) } }))}
                          className="w-16 border border-slate-200 rounded px-1.5 py-1 text-xs"
                        />x
                      </td>
                      <td>
                        <input
                          type="number"
                          step="0.1"
                          min="0.5"
                          max="8"
                          disabled={!isAdmin}
                          value={ed.ram}
                          onChange={(e) => setEdits((prev) => ({ ...prev, [r.host_id]: { ...ed, ram: Number(e.target.value) } }))}
                          className="w-16 border border-slate-200 rounded px-1.5 py-1 text-xs"
                        />x
                      </td>
                      <td className="font-semibold text-teal-700">{r.effective_vcpus} vCPU · {r.effective_ram_gib} GiB</td>
                      <td>{r.allocated_vcpus} vCPU ({r.cpu_alloc_percent}%) · {r.allocated_ram_gib} GiB ({r.ram_alloc_percent}%)</td>
                      {isAdmin && (
                        <td>
                          <button
                            disabled={busy}
                            onClick={async () => {
                              setBusy(true);
                              try {
                                await reqJSON(`/api/v1/ops/overcommit/${r.host_id}`, {
                                  method: 'PUT',
                                  body: JSON.stringify({ cpu_ratio: ed.cpu, ram_ratio: ed.ram, storage_ratio: ed.storage, notes: ed.notes }),
                                });
                                flash(true, `Updated overcommit ratios for ${r.host_name}.`);
                                loadOvercommit();
                              } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                            }}
                            className="px-2.5 py-1 bg-teal-600 text-white rounded text-xs font-semibold"
                          >
                            Save
                          </button>
                        </td>
                      )}
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
};
