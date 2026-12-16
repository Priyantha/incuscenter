import React, { useEffect, useState } from 'react';
import { Server, Shield, Play, Square, RotateCw, AlertTriangle, RefreshCw, Terminal, Wrench, Plus, Trash2, Pencil } from 'lucide-react';
import { api } from '../api';

interface HostOSPanelProps {
  hostId: string;
  hostName: string;
  isAdmin: boolean;
  isClustered: boolean;
}

export const HostOSPanel: React.FC<HostOSPanelProps> = ({ hostId, hostName, isAdmin, isClustered }) => {
  const [sub, setSub] = useState<'config' | 'services' | 'firewall' | 'quorum'>('config');
  const [msg, setMsg] = useState('');
  const [manualCmd, setManualCmd] = useState('');
  const [loading, setLoading] = useState(false);

  // OS Config
  const [hostname, setHostname] = useState('');
  const [timezone, setTimezone] = useState('');
  const [ntpEnabled, setNtpEnabled] = useState(true);
  const [ntpSynced, setNtpSynced] = useState(false);
  const [dnsServers, setDnsServers] = useState<string[]>([]);
  const [sysctls, setSysctls] = useState<Record<string, string>>({});

  // Services
  const [services, setServices] = useState<Array<{ unit: string; load: string; active: string; sub: string; description: string }>>([]);
  const [svcFilter, setSvcFilter] = useState('');

  // Firewall
  const [fwBackend, setFwBackend] = useState('');
  const [fwRaw, setFwRaw] = useState('');
  const [fwRules, setFwRules] = useState<
    Array<{
      id: string;
      label: string;
      delete_token: string;
      action?: 'allow' | 'deny';
      direction?: 'in' | 'out';
      protocol?: 'tcp' | 'udp' | 'any';
      port?: string;
      source_cidr?: string;
      name?: string;
    }>
  >([]);
  const [editingToken, setEditingToken] = useState<string | null>(null);
  const [editingLabel, setEditingLabel] = useState('');
  const [newFwName, setNewFwName] = useState('');
  const [newFwAction, setNewFwAction] = useState<'allow' | 'deny'>('allow');
  const [newFwDir, setNewFwDir] = useState<'in' | 'out'>('in');
  const [newFwProto, setNewFwProto] = useState<'tcp' | 'udp' | 'any'>('tcp');
  const [newFwPort, setNewFwPort] = useState('');
  const [newFwCIDR, setNewFwCIDR] = useState('');

  // Quorum
  const [quorum, setQuorum] = useState<{ ssh_supported: boolean; database_output?: string; runbook: string[] } | null>(null);
  const [confirmText, setConfirmText] = useState('');
  const [quorumLogs, setQuorumLogs] = useState<string[]>([]);

  const load = async () => {
    setLoading(true);
    setMsg('');
    setManualCmd('');
    try {
      if (sub === 'config') {
        const res = await api.getHostOSConfig(hostId);
        setHostname(res.hostname || '');
        setTimezone(res.timezone || '');
        setNtpEnabled(res.ntp_enabled);
        setNtpSynced(res.ntp_synced);
        setDnsServers(res.dns_servers || []);
        setSysctls(res.sysctls || {});
      } else if (sub === 'services') {
        const res = await api.listHostServices(hostId);
        setServices(res.services || []);
      } else if (sub === 'firewall') {
        const res = await api.getHostFirewall(hostId);
        setFwBackend(res.backend || 'unknown');
        setFwRaw(res.raw || '');
        setFwRules(res.rules || []);
      } else if (sub === 'quorum' && isAdmin) {
        const res = await api.clusterQuorumStatus(hostId);
        setQuorum(res);
      }
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to query host OS');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
  }, [hostId, sub]);

  const filteredServices = services.filter(
    (s) =>
      !svcFilter.trim() ||
      s.unit.toLowerCase().includes(svcFilter.toLowerCase()) ||
      s.description.toLowerCase().includes(svcFilter.toLowerCase())
  );

  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 bg-white border border-slate-200 rounded-lg p-2.5">
        <div className="flex flex-wrap gap-2">
          {[
            { id: 'config', label: 'OS Config, NTP & Sysctl', icon: Server },
            { id: 'services', label: 'Systemd Services', icon: Wrench },
            { id: 'firewall', label: 'Host Firewall', icon: Shield },
            ...(isAdmin ? [{ id: 'quorum', label: 'Cluster Quorum Recovery', icon: AlertTriangle }] : []),
          ].map((t) => {
            const Icon = t.icon;
            return (
              <button
                key={t.id}
                onClick={() => setSub(t.id as typeof sub)}
                className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md font-semibold cursor-pointer ${
                  sub === t.id
                    ? 'bg-[#087363] text-white'
                    : 'bg-slate-50 text-slate-700 hover:bg-slate-100 border border-slate-200'
                }`}
              >
                <Icon className="w-3.5 h-3.5" /> {t.label}
              </button>
            );
          })}
        </div>
        <button
          onClick={load}
          disabled={loading}
          className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} /> Refresh
        </button>
      </div>

      {msg && <div className="bg-amber-50 border border-amber-200 text-amber-900 px-3.5 py-2 rounded">{msg}</div>}
      {manualCmd && (
        <div className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] space-y-1">
          <div className="text-slate-400">Passwordless sudo not granted — run manually on {hostName}:</div>
          <div className="break-all">{manualCmd}</div>
        </div>
      )}

      {sub === 'config' && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            setManualCmd('');
            try {
              const res = await api.patchHostOSConfig(hostId, {
                hostname: hostname.trim(),
                timezone: timezone.trim(),
                ntp_enabled: ntpEnabled,
                sysctls,
              });
              if (res.manual_command) setManualCmd(res.manual_command);
              setMsg('Host OS configuration updated.');
              load();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Update failed');
            }
          }}
          className="bg-white border border-slate-200 rounded-lg p-5 space-y-4"
        >
          <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Host FQDN / Hostname</label>
              <input
                disabled={!isAdmin}
                value={hostname}
                onChange={(e) => setHostname(e.target.value)}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Timezone</label>
              <input
                disabled={!isAdmin}
                value={timezone}
                onChange={(e) => setTimezone(e.target.value)}
                placeholder="Europe/Amsterdam or UTC"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div className="flex flex-col justify-end pb-1">
              <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer">
                <input
                  type="checkbox"
                  disabled={!isAdmin}
                  checked={ntpEnabled}
                  onChange={(e) => setNtpEnabled(e.target.checked)}
                />
                NTP Time Synchronization{' '}
                <span
                  className={`px-1.5 py-0.5 rounded text-[10px] font-bold ${
                    ntpSynced ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'
                  }`}
                >
                  {ntpSynced ? 'SYNCED' : 'UNSYNCED'}
                </span>
              </label>
            </div>
          </div>

          <div>
            <div className="font-semibold text-slate-600 mb-1">Configured DNS Resolvers (/etc/resolv.conf)</div>
            <div className="flex flex-wrap gap-1.5">
              {dnsServers.length === 0 ? (
                <span className="text-slate-400">None detected</span>
              ) : (
                dnsServers.map((d) => (
                  <span key={d} className="px-2 py-0.5 rounded bg-slate-100 border border-slate-200 font-mono text-slate-800">
                    {d}
                  </span>
                ))
              )}
            </div>
          </div>

          <div className="border-t border-slate-200 pt-3">
            <h4 className="font-bold text-slate-800 mb-2">Kernel Sysctl Tuning (persisted to /etc/sysctl.d/99-incuscenter.conf)</h4>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              {Object.entries(sysctls).map(([k, v]) => (
                <div key={k}>
                  <label className="block font-mono text-[11px] font-semibold text-slate-600 mb-1">{k}</label>
                  <input
                    disabled={!isAdmin}
                    value={v}
                    onChange={(e) => setSysctls((prev) => ({ ...prev, [k]: e.target.value }))}
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                  />
                </div>
              ))}
            </div>
          </div>

          {isAdmin && (
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Apply Host OS Configuration
            </button>
          )}
        </form>
      )}

      {sub === 'services' && (
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-2.5 border-b border-slate-200 flex items-center justify-between gap-3">
            <span className="font-bold text-slate-800">Host Systemd Services ({filteredServices.length})</span>
            <input
              value={svcFilter}
              onChange={(e) => setSvcFilter(e.target.value)}
              placeholder="Filter services (e.g. incus, ssh, ufw)..."
              className="w-64 px-2.5 py-1 border border-slate-300 rounded"
            />
          </div>
          <div className="max-h-[460px] overflow-auto">
            <table className="w-full">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200 sticky top-0">
                <tr>
                  <th className="text-left px-4 py-2">Unit</th>
                  <th className="text-left px-4 py-2">State</th>
                  <th className="text-left px-4 py-2">Description</th>
                  {isAdmin && <th className="text-right px-4 py-2">Controls</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {filteredServices.map((s) => (
                  <tr key={s.unit} className="hover:bg-slate-50">
                    <td className="px-4 py-2 font-mono font-semibold text-slate-900">{s.unit}</td>
                    <td className="px-4 py-2">
                      <span
                        className={`px-2 py-0.5 rounded text-[10px] font-bold uppercase ${
                          s.active === 'active'
                            ? 'bg-emerald-100 text-emerald-800'
                            : s.active === 'failed'
                            ? 'bg-red-100 text-red-800'
                            : 'bg-slate-100 text-slate-600'
                        }`}
                      >
                        {s.active} ({s.sub})
                      </span>
                    </td>
                    <td className="px-4 py-2 text-slate-600 truncate max-w-md">{s.description}</td>
                    {isAdmin && (
                      <td className="px-4 py-2 text-right whitespace-nowrap space-x-1">
                        <button
                          onClick={async () => {
                            try {
                              await api.hostServiceAction(hostId, s.unit, 'start');
                              setMsg(`Started ${s.unit}`);
                              load();
                            } catch (err) {
                              setMsg(err instanceof Error ? err.message : 'Action failed');
                            }
                          }}
                          className="p-1 text-emerald-700 hover:bg-emerald-50 rounded cursor-pointer"
                          title="Start"
                        >
                          <Play className="w-3.5 h-3.5 inline" />
                        </button>
                        <button
                          onClick={async () => {
                            if (!window.confirm(`Restart service ${s.unit} on ${hostName}?`)) return;
                            try {
                              await api.hostServiceAction(hostId, s.unit, 'restart');
                              setMsg(`Restarted ${s.unit}`);
                              load();
                            } catch (err) {
                              setMsg(err instanceof Error ? err.message : 'Action failed');
                            }
                          }}
                          className="p-1 text-amber-700 hover:bg-amber-50 rounded cursor-pointer"
                          title="Restart"
                        >
                          <RotateCw className="w-3.5 h-3.5 inline" />
                        </button>
                        <button
                          onClick={async () => {
                            if (!window.confirm(`Stop service ${s.unit} on ${hostName}?`)) return;
                            try {
                              await api.hostServiceAction(hostId, s.unit, 'stop');
                              setMsg(`Stopped ${s.unit}`);
                              load();
                            } catch (err) {
                              setMsg(err instanceof Error ? err.message : 'Action failed');
                            }
                          }}
                          className="p-1 text-red-600 hover:bg-red-50 rounded cursor-pointer"
                          title="Stop"
                        >
                          <Square className="w-3.5 h-3.5 inline" />
                        </button>
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {sub === 'firewall' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h4 className="font-bold text-slate-900">
                Interactive Host Firewall Manager{' '}
                <span className="ml-1.5 px-2 py-0.5 rounded bg-teal-50 text-teal-800 border border-teal-200 font-mono text-[11px] uppercase">
                  {fwBackend || 'detecting'}
                </span>
              </h4>
              <p className="text-slate-500">
                Supports <code className="font-mono">ufw</code>, <code className="font-mono">firewalld</code>, and <code className="font-mono">nftables</code> (Debian 12/13 default). Add or remove rules directly on {hostName}.
              </p>
            </div>
          </div>

          {isAdmin && fwBackend && fwBackend !== 'none' && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                setManualCmd('');
                try {
                  if (editingToken) {
                    const res = await api.updateHostFirewallRule(hostId, {
                      backend: fwBackend,
                      delete_token: editingToken,
                      name: newFwName.trim(),
                      direction: newFwDir,
                      action: newFwAction,
                      protocol: newFwProto,
                      port: newFwPort.trim(),
                      source_cidr: newFwCIDR.trim(),
                    });
                    if (res.manual_command) setManualCmd(res.manual_command);
                    setEditingToken(null);
                    setEditingLabel('');
                    setMsg(`Firewall rule safely updated via ${fwBackend} (added new rule before removing old).`);
                  } else {
                    const res = await api.addHostFirewallRule(hostId, {
                      backend: fwBackend,
                      name: newFwName.trim(),
                      direction: newFwDir,
                      action: newFwAction,
                      protocol: newFwProto,
                      port: newFwPort.trim(),
                      source_cidr: newFwCIDR.trim(),
                    });
                    if (res.manual_command) setManualCmd(res.manual_command);
                    setMsg(`Firewall rule applied via ${fwBackend}.`);
                  }
                  setNewFwName('');
                  setNewFwPort('');
                  setNewFwCIDR('');
                  load();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to save firewall rule');
                }
              }}
              className={`space-y-2 bg-slate-50 border rounded p-3 ${editingToken ? 'border-teal-500 ring-1 ring-teal-500/30' : 'border-slate-200'}`}
            >
              {editingToken && (
                <div className="flex items-center justify-between text-[11px] bg-teal-50 border border-teal-200 text-teal-900 px-2.5 py-1 rounded">
                  <span className="truncate">
                    Editing existing rule: <code className="font-mono font-bold">{editingLabel}</code>
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setEditingToken(null);
                      setEditingLabel('');
                      setNewFwName('');
                      setNewFwPort('');
                      setNewFwCIDR('');
                    }}
                    className="font-semibold underline ml-2 shrink-0 cursor-pointer"
                  >
                    Cancel Edit
                  </button>
                </div>
              )}
              <div className="grid grid-cols-1 md:grid-cols-7 gap-2 items-end">
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Action / Dir</label>
                  <div className="flex gap-1">
                    <select value={newFwAction} onChange={(e) => setNewFwAction(e.target.value as 'allow' | 'deny')} className="w-1/2 px-1.5 py-1.5 border border-slate-300 rounded bg-white">
                      <option value="allow">Allow</option>
                      <option value="deny">Deny</option>
                    </select>
                    <select value={newFwDir} onChange={(e) => setNewFwDir(e.target.value as 'in' | 'out')} className="w-1/2 px-1.5 py-1.5 border border-slate-300 rounded bg-white">
                      <option value="in">In</option>
                      <option value="out">Out</option>
                    </select>
                  </div>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Protocol</label>
                  <select value={newFwProto} onChange={(e) => setNewFwProto(e.target.value as 'tcp' | 'udp' | 'any')} className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white">
                    <option value="tcp">TCP</option>
                    <option value="udp">UDP</option>
                    <option value="any">Any</option>
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Port / Range</label>
                  <input value={newFwPort} onChange={(e) => setNewFwPort(e.target.value)} placeholder="443 or 8000:8100" className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono bg-white" />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Source CIDR</label>
                  <input value={newFwCIDR} onChange={(e) => setNewFwCIDR(e.target.value)} placeholder="Any or 10.0.0.0/8" className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono bg-white" />
                </div>
                <div className="md:col-span-2">
                  <label className="block font-semibold text-slate-600 mb-1">Comment / Label</label>
                  <input value={newFwName} onChange={(e) => setNewFwName(e.target.value)} placeholder="Allow HTTPS" className="w-full px-2 py-1.5 border border-slate-300 rounded bg-white" />
                </div>
                <button type="submit" className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                  <Plus className="w-3.5 h-3.5" /> {editingToken ? 'Save Rule' : 'Add Rule'}
                </button>
              </div>
            </form>
          )}

          {fwRules.length > 0 && (
            <div className="border border-slate-200 rounded overflow-hidden">
              <div className="px-3 py-1.5 bg-slate-50 border-b border-slate-200 font-bold text-slate-700">
                Active Rules ({fwRules.length})
              </div>
              <div className="divide-y divide-slate-100 max-h-64 overflow-auto">
                {fwRules.map((r) => (
                  <div key={r.id} className="px-3 py-1.5 flex items-center justify-between gap-2 hover:bg-slate-50">
                    <span className="font-mono text-[11px] text-slate-800 break-all">{r.label}</span>
                    {isAdmin && (
                      <div className="flex items-center gap-1 shrink-0">
                        <button
                          type="button"
                          onClick={() => {
                            setEditingToken(r.delete_token);
                            setEditingLabel(r.label);
                            setNewFwAction(r.action || 'allow');
                            setNewFwDir(r.direction || 'in');
                            setNewFwProto(r.protocol || 'tcp');
                            setNewFwPort(r.port || '');
                            setNewFwCIDR(r.source_cidr || '');
                            setNewFwName(r.name || '');
                          }}
                          className="text-teal-700 hover:text-teal-900 p-1 cursor-pointer"
                          title="Edit rule"
                        >
                          <Pencil className="w-3.5 h-3.5" />
                        </button>
                        <button
                          type="button"
                          onClick={async () => {
                            if (!window.confirm(`Delete firewall rule "${r.label}" on ${hostName}?`)) return;
                            setMsg('');
                            setManualCmd('');
                            try {
                              const res = await api.deleteHostFirewallRule(hostId, fwBackend, r.delete_token);
                              if (res.manual_command) setManualCmd(res.manual_command);
                              setMsg('Firewall rule deleted.');
                              load();
                            } catch (err) {
                              setMsg(err instanceof Error ? err.message : 'Failed to delete rule');
                            }
                          }}
                          className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                          title="Delete rule"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          <div>
            <div className="text-[11px] font-semibold text-slate-500 mb-1">Raw Firewall Output ({fwBackend})</div>
            <pre className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] overflow-auto max-h-80 whitespace-pre-wrap">
              {fwRaw || 'No firewall output returned.'}
            </pre>
          </div>
        </div>
      )}

      {sub === 'quorum' && isAdmin && (
        <div className="bg-white border border-red-200 rounded-lg p-5 space-y-4">
          <div className="flex items-start gap-2.5 text-red-900 bg-red-50 border border-red-200 rounded p-3">
            <AlertTriangle className="w-5 h-5 shrink-0 mt-0.5 text-red-600" />
            <div>
              <div className="font-bold">Dqlite Cluster Quorum Loss Emergency Recovery</div>
              <p className="text-[11px] mt-0.5">
                Only execute this procedure if a majority of cluster database members are permanently lost and will never rejoin.
                {!isClustered && ' Note: This host is currently reporting standalone (non-clustered) mode.'}
              </p>
            </div>
          </div>

          {quorum?.database_output && (
            <div>
              <div className="font-semibold text-slate-700 mb-1 flex items-center gap-1">
                <Terminal className="w-3.5 h-3.5" /> Live Cluster Database Members (`incus admin cluster list-database`)
              </div>
              <pre className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] overflow-auto max-h-40">
                {quorum.database_output}
              </pre>
            </div>
          )}

          {quorum?.runbook && (
            <div className="bg-slate-50 border border-slate-200 rounded p-3 space-y-1">
              <div className="font-bold text-slate-800">Official 5-Step Recovery Procedure:</div>
              {quorum.runbook.map((step, i) => (
                <div key={i} className="font-mono text-[11px] text-slate-700">
                  {step}
                </div>
              ))}
            </div>
          )}

          {quorum?.ssh_supported && (
            <div className="border-t border-slate-200 pt-3 space-y-2.5">
              <label className="block font-semibold text-slate-700">
                Type <code className="font-mono bg-red-100 text-red-800 px-1 rounded">RECOVER-QUORUM</code> to run automated SSH recovery with{' '}
                <span className="font-mono">{hostName}</span> as the surviving leader:
              </label>
              <div className="flex gap-2">
                <input
                  value={confirmText}
                  onChange={(e) => setConfirmText(e.target.value)}
                  placeholder="RECOVER-QUORUM"
                  className="w-64 px-2.5 py-1.5 border border-red-300 rounded font-mono"
                />
                <button
                  type="button"
                  disabled={confirmText !== 'RECOVER-QUORUM'}
                  onClick={async () => {
                    setMsg('');
                    setQuorumLogs([]);
                    try {
                      const res = await api.clusterQuorumRecover(hostId, confirmText, [hostId]);
                      setQuorumLogs(res.logs || []);
                      setMsg('Quorum recovery command finished — verify cluster members.');
                      setConfirmText('');
                    } catch (err) {
                      setMsg(err instanceof Error ? err.message : 'Quorum recovery failed');
                    }
                  }}
                  className="px-4 py-1.5 rounded bg-red-600 hover:bg-red-700 disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  Execute Quorum Recovery
                </button>
              </div>
              {quorumLogs.length > 0 && (
                <pre className="bg-slate-900 text-amber-200 rounded p-3 font-mono text-[11px] overflow-auto max-h-48">
                  {quorumLogs.join('\n')}
                </pre>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
};
