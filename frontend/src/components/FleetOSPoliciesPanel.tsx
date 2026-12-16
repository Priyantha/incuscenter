import React, { useEffect, useState } from 'react';
import { Shield, Wrench, Plus, Trash2, CheckCircle2, AlertTriangle, Play, Eye } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot, Role } from '../types';

interface FleetOSPoliciesPanelProps {
  snapshots: HostSnapshot[];
  userRole: Role;
}

export const FleetOSPoliciesPanel: React.FC<FleetOSPoliciesPanelProps> = ({ snapshots, userRole }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [msg, setMsg] = useState('');
  const sshHosts = snapshots.filter((s) => s.host.transport_type === 'ssh_unix');
  const [svcSelectedHosts, setSvcSelectedHosts] = useState<string[]>(() => sshHosts.map((s) => s.host.id));
  const [fwSelectedHosts, setFwSelectedHosts] = useState<string[]>(() => sshHosts.map((s) => s.host.id));

  // Service policies
  const [svcPolicies, setSvcPolicies] = useState<Awaited<ReturnType<typeof api.listFleetServicePolicies>>['policies']>([]);
  const [svcName, setSvcName] = useState('');
  const [svcState, setSvcState] = useState<'active' | 'inactive'>('active');
  const [svcDesc, setSvcDesc] = useState('');
  const [svcAudit, setSvcAudit] = useState<Awaited<ReturnType<typeof api.auditFleetServices>>['results']>([]);

  // Firewall rules
  const [fwRules, setFwRules] = useState<Awaited<ReturnType<typeof api.listFleetFirewallRules>>['rules']>([]);
  const [fwName, setFwName] = useState('');
  const [fwDir, setFwDir] = useState<'in' | 'out'>('in');
  const [fwAction, setFwAction] = useState<'allow' | 'deny'>('allow');
  const [fwProto, setFwProto] = useState<'tcp' | 'udp' | 'any'>('tcp');
  const [fwPort, setFwPort] = useState('');
  const [fwCIDR, setFwCIDR] = useState('');
  const [fwPreview, setFwPreview] = useState<string[]>([]);
  const [fwOutcomes, setFwOutcomes] = useState<
    Array<{ host_id: string; host_name: string; applied: number; status: string; error?: string }>
  >([]);

  const load = async () => {
    try {
      const [sRes, fRes] = await Promise.all([api.listFleetServicePolicies(), api.listFleetFirewallRules()]);
      setSvcPolicies(sRes.policies || []);
      setFwRules(fRes.rules || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, []);

  return (
    <div className="space-y-6 text-xs">
      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {/* Fleet Mandatory / Prohibited Services */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Wrench className="w-4 h-4 text-teal-600" /> Centralized Host Service Policies
            </h3>
            <p className="text-slate-500">
              Define systemd services that must be running (e.g. <code className="font-mono">incus.service</code>, <code className="font-mono">ssh.service</code>) or must stay stopped across all managed SSH hosts.
            </p>
          </div>
          {canOperate && (
            <div className="flex items-center gap-2">
              <button
                disabled={svcSelectedHosts.length === 0}
                onClick={async () => {
                  setMsg(`Auditing services across ${svcSelectedHosts.length} selected host(s)...`);
                  try {
                    const res = await api.auditFleetServices(false, svcSelectedHosts);
                    setSvcAudit(res.results || []);
                    setMsg(`Audit finished (${(res.results || []).length} check(s)).`);
                  } catch (err) {
                    setMsg(err instanceof Error ? err.message : 'Audit failed');
                  }
                }}
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 font-semibold text-slate-700 cursor-pointer"
              >
                <Eye className="w-3.5 h-3.5" /> Audit Selected ({svcSelectedHosts.length})
              </button>
              {isAdmin && (
                <button
                  disabled={svcSelectedHosts.length === 0}
                  onClick={async () => {
                    if (!window.confirm(`Enforce all service policies on ${svcSelectedHosts.length} selected host(s)?`)) return;
                    setMsg('Enforcing service policies across selected hosts...');
                    try {
                      const res = await api.auditFleetServices(true, svcSelectedHosts);
                      setSvcAudit(res.results || []);
                      setMsg(`Enforcement complete (${(res.results || []).length} check(s)).`);
                    } catch (err) {
                      setMsg(err instanceof Error ? err.message : 'Enforcement failed');
                    }
                  }}
                  className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  <Play className="w-3.5 h-3.5" /> Enforce Selected ({svcSelectedHosts.length})
                </button>
              )}
            </div>
          )}
        </div>

        {sshHosts.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 bg-slate-50 border border-slate-200 rounded px-3 py-2">
            <span className="font-semibold text-slate-600">Target Hosts:</span>
            {sshHosts.map((s) => (
              <label key={s.host.id} className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-white border border-slate-200 cursor-pointer">
                <input
                  type="checkbox"
                  checked={svcSelectedHosts.includes(s.host.id)}
                  onChange={(e) =>
                    setSvcSelectedHosts((prev) =>
                      e.target.checked ? [...prev, s.host.id] : prev.filter((id) => id !== s.host.id)
                    )
                  }
                />
                <span className="font-mono">{s.host.name}</span>
              </label>
            ))}
            <button type="button" onClick={() => setSvcSelectedHosts(sshHosts.map((s) => s.host.id))} className="text-teal-700 hover:underline font-semibold cursor-pointer ml-1">All</button>
            <button type="button" onClick={() => setSvcSelectedHosts([])} className="text-slate-500 hover:underline cursor-pointer">None</button>
          </div>
        )}

        {isAdmin && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.createFleetServicePolicy({
                  service_name: svcName.trim(),
                  desired_state: svcState,
                  description: svcDesc.trim(),
                });
                setSvcName('');
                setSvcDesc('');
                setMsg('Fleet service policy added.');
                load();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Failed to add policy');
              }
            }}
            className="grid grid-cols-1 md:grid-cols-4 gap-2.5 items-end"
          >
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Systemd Service Unit</label>
              <input
                required
                value={svcName}
                onChange={(e) => setSvcName(e.target.value)}
                placeholder="incus.service"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Required State</label>
              <select
                value={svcState}
                onChange={(e) => setSvcState(e.target.value as 'active' | 'inactive')}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="active">Must be Active (Running)</option>
                <option value="inactive">Must be Inactive (Stopped)</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Description</label>
              <input
                value={svcDesc}
                onChange={(e) => setSvcDesc(e.target.value)}
                placeholder="Core virtualization daemon"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
            </div>
            <button
              type="submit"
              className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-slate-800 hover:bg-slate-900 text-white font-semibold cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" /> Add Service Policy
            </button>
          </form>
        )}

        <div className="border border-slate-200 rounded divide-y divide-slate-100">
          {svcPolicies.length === 0 ? (
            <div className="p-4 text-center text-slate-400">No fleet service policies defined yet.</div>
          ) : (
            svcPolicies.map((p) => (
              <div key={p.id} className="px-3 py-2 flex items-center justify-between">
                <div>
                  <span className="font-mono font-bold text-slate-900">{p.service_name}</span>{' '}
                  <span
                    className={`ml-1 px-1.5 py-0.5 rounded text-[10px] font-bold uppercase ${
                      p.desired_state === 'active' ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-800'
                    }`}
                  >
                    Must be {p.desired_state}
                  </span>
                  {p.description && <span className="ml-2 text-slate-500">{p.description}</span>}
                </div>
                {isAdmin && (
                  <button
                    onClick={async () => {
                      await api.deleteFleetServicePolicy(p.id);
                      load();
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

        {svcAudit.length > 0 && (
          <table className="w-full border border-slate-200 rounded overflow-hidden">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-3 py-1.5">Host</th>
                <th className="text-left px-3 py-1.5">Service</th>
                <th className="text-left px-3 py-1.5">Desired / Actual</th>
                <th className="text-left px-3 py-1.5">Compliance</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {svcAudit.map((r, i) => (
                <tr key={i}>
                  <td className="px-3 py-1.5 font-semibold">{r.host_name}</td>
                  <td className="px-3 py-1.5 font-mono">{r.service_name}</td>
                  <td className="px-3 py-1.5 font-mono">
                    {r.desired} / {r.actual}
                  </td>
                  <td className="px-3 py-1.5">
                    {r.compliant ? (
                      <span className="inline-flex items-center gap-1 text-emerald-700 font-semibold">
                        <CheckCircle2 className="w-3.5 h-3.5" /> {r.remediated ? 'Remediated' : 'Compliant'}
                      </span>
                    ) : (
                      <span className="inline-flex items-center gap-1 text-red-700 font-semibold">
                        <AlertTriangle className="w-3.5 h-3.5" /> Drift {r.error ? `(${r.error})` : ''}
                      </span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      {/* Centralized Fleet Firewall Rules */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Shield className="w-4 h-4 text-teal-600" /> Centralized Host Firewall Rules
            </h3>
            <p className="text-slate-500">
              Author standard firewall rules once and push them across selected SSH hosts (auto-detects <code className="font-mono">ufw</code>, <code className="font-mono">firewalld</code>, or <code className="font-mono">nftables</code> per host).
            </p>
          </div>
          {isAdmin && (
            <div className="flex items-center gap-2">
              <button
                onClick={async () => {
                  const res = await api.enforceFleetFirewall(true, fwSelectedHosts);
                  setFwPreview(res.commands || []);
                }}
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              >
                <Eye className="w-3.5 h-3.5" /> Preview Commands
              </button>
              <button
                disabled={fwSelectedHosts.length === 0}
                onClick={async () => {
                  if (!window.confirm(`Push all enabled centralized firewall rules to ${fwSelectedHosts.length} selected host(s)?`)) return;
                  setMsg('Enforcing centralized firewall rules across selected hosts...');
                  try {
                    const res = await api.enforceFleetFirewall(false, fwSelectedHosts);
                    setFwPreview(res.commands || []);
                    setFwOutcomes(res.outcomes || []);
                    setMsg('Firewall enforcement finished.');
                  } catch (err) {
                    setMsg(err instanceof Error ? err.message : 'Firewall enforcement failed');
                  }
                }}
                className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
              >
                <Play className="w-3.5 h-3.5" /> Enforce on Selected ({fwSelectedHosts.length})
              </button>
            </div>
          )}
        </div>

        {sshHosts.length > 0 && (
          <div className="flex flex-wrap items-center gap-2 bg-slate-50 border border-slate-200 rounded px-3 py-2">
            <span className="font-semibold text-slate-600">Target Hosts:</span>
            {sshHosts.map((s) => (
              <label key={s.host.id} className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-white border border-slate-200 cursor-pointer">
                <input
                  type="checkbox"
                  checked={fwSelectedHosts.includes(s.host.id)}
                  onChange={(e) =>
                    setFwSelectedHosts((prev) =>
                      e.target.checked ? [...prev, s.host.id] : prev.filter((id) => id !== s.host.id)
                    )
                  }
                />
                <span className="font-mono">{s.host.name}</span>
              </label>
            ))}
            <button type="button" onClick={() => setFwSelectedHosts(sshHosts.map((s) => s.host.id))} className="text-teal-700 hover:underline font-semibold cursor-pointer ml-1">All</button>
            <button type="button" onClick={() => setFwSelectedHosts([])} className="text-slate-500 hover:underline cursor-pointer">None</button>
          </div>
        )}

        {isAdmin && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.createFleetFirewallRule({
                  name: fwName.trim(),
                  direction: fwDir,
                  action: fwAction,
                  protocol: fwProto,
                  port: fwPort.trim(),
                  source_cidr: fwCIDR.trim(),
                });
                setFwName('');
                setFwPort('');
                setFwCIDR('');
                setMsg('Centralized firewall rule saved.');
                load();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Failed to create rule');
              }
            }}
            className="grid grid-cols-1 md:grid-cols-7 gap-2 items-end"
          >
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-600 mb-1">Rule Name</label>
              <input
                required
                value={fwName}
                onChange={(e) => setFwName(e.target.value)}
                placeholder="Allow HTTPS Ingress"
                className="w-full px-2 py-1.5 border border-slate-300 rounded"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Action / Dir</label>
              <div className="flex gap-1">
                <select
                  value={fwAction}
                  onChange={(e) => setFwAction(e.target.value as 'allow' | 'deny')}
                  className="w-1/2 px-1.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="allow">Allow</option>
                  <option value="deny">Deny</option>
                </select>
                <select
                  value={fwDir}
                  onChange={(e) => setFwDir(e.target.value as 'in' | 'out')}
                  className="w-1/2 px-1.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="in">In</option>
                  <option value="out">Out</option>
                </select>
              </div>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Proto</label>
              <select
                value={fwProto}
                onChange={(e) => setFwProto(e.target.value as 'tcp' | 'udp' | 'any')}
                className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="tcp">TCP</option>
                <option value="udp">UDP</option>
                <option value="any">Any</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Port</label>
              <input
                value={fwPort}
                onChange={(e) => setFwPort(e.target.value)}
                placeholder="443 or 8000:8100"
                className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Source CIDR</label>
              <input
                value={fwCIDR}
                onChange={(e) => setFwCIDR(e.target.value)}
                placeholder="Any or 10.0.0.0/8"
                className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <button
              type="submit"
              className="inline-flex items-center justify-center gap-1 px-2.5 py-1.5 rounded bg-slate-800 hover:bg-slate-900 text-white font-semibold cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" /> Add
            </button>
          </form>
        )}

        <div className="border border-slate-200 rounded divide-y divide-slate-100">
          {fwRules.length === 0 ? (
            <div className="p-4 text-center text-slate-400">No centralized firewall rules configured yet.</div>
          ) : (
            fwRules.map((r) => (
              <div key={r.id} className="px-3 py-2 flex items-center justify-between">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-slate-900">{r.name}</span>
                  <span
                    className={`px-1.5 py-0.5 rounded text-[10px] font-bold uppercase ${
                      r.action === 'allow' ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-800'
                    }`}
                  >
                    {r.action} {r.direction}
                  </span>
                  <span className="font-mono text-slate-600">
                    {r.protocol.toUpperCase()} {r.port || 'any'} from {r.source_cidr || 'any'}
                  </span>
                </div>
                {isAdmin && (
                  <button
                    onClick={async () => {
                      await api.deleteFleetFirewallRule(r.id);
                      load();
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

        {fwPreview.length > 0 && (
          <pre className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] overflow-auto">
            {fwPreview.join('\n')}
          </pre>
        )}

        {fwOutcomes.length > 0 && (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
            {fwOutcomes.map((o) => (
              <div
                key={o.host_id}
                className={`px-3 py-2 rounded border ${
                  o.status === 'enforced' ? 'bg-emerald-50 border-emerald-200 text-emerald-900' : 'bg-red-50 border-red-200 text-red-900'
                }`}
              >
                <div className="font-bold">
                  {o.host_name}: {o.status} ({o.applied} rule(s))
                </div>
                {o.error && <div className="text-[11px] mt-0.5 break-all">{o.error}</div>}
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};
