import React, { useEffect, useState } from 'react';
import {
  ShieldAlert,
  Cpu,
  Scale,
  HardDrive,
  FileCode2,
  CheckCircle2,
  AlertTriangle,
  Lock,
  Plus,
  Trash2,
  Play,
  Layers,
} from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot, Role } from '../types';

interface OpsHAStorageDRSPanelProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

export const OpsHAStorageDRSPanel: React.FC<OpsHAStorageDRSPanelProps> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [sec, setSec] = useState<'ha' | 'drs' | 'storage' | 'templates' | 'protection' | 'capture' | 'logs'>('ha');
  const [logForwarders, setLogForwarders] = useState<Awaited<ReturnType<typeof api.listLogForwarders>>['forwarders']>([]);
  const [lfName, setLfName] = useState('');
  const [lfType, setLfType] = useState<'syslog' | 'loki'>('syslog');
  const [lfEndpoint, setLfEndpoint] = useState('');
  const [lfHostId, setLfHostId] = useState('');
  const [msg, setMsg] = useState('');

  // HA
  const [haPolicies, setHaPolicies] = useState<Awaited<ReturnType<typeof api.listHAPolicies>>['policies']>([]);
  const [haHostId, setHaHostId] = useState(snapshots[0]?.host.id || '');
  const [haFailId, setHaFailId] = useState(snapshots[1]?.host.id || '');
  const [haRfId, setHaRfId] = useState('');
  const [haAutoFence, setHaAutoFence] = useState(false);
  const [haProactive, setHaProactive] = useState(false);
  const [haFindings, setHaFindings] = useState<Awaited<ReturnType<typeof api.haEvaluate>>['findings']>([]);
  const [proactiveRes, setProactiveRes] = useState<Awaited<ReturnType<typeof api.haProactiveCheck>>['results']>([]);
  const [cpHA, setCpHA] = useState<Awaited<ReturnType<typeof api.controlPlaneHAStatus>> | null>(null);

  // DRS / EVC / Placement
  const [evc, setEvc] = useState<Awaited<ReturnType<typeof api.cpuEVCMatrix>> | null>(null);
  const [rebalProps, setRebalProps] = useState<Awaited<ReturnType<typeof api.drsRebalance>>['proposals']>([]);
  const [restrictions, setRestrictions] = useState<Awaited<ReturnType<typeof api.listPlacementRestrictions>>['restrictions']>([]);
  const [resName, setResName] = useState('');
  const [resProj, setResProj] = useState('default');
  const [resHosts, setResHosts] = useState<string[]>([]);

  // Storage DRS & Compatibility
  const [stRecs, setStRecs] = useState<Awaited<ReturnType<typeof api.storageDRSRecommendations>>['recommendations']>([]);
  const [stCompat, setStCompat] = useState<Awaited<ReturnType<typeof api.storageCompatibility>>['pools']>([]);

  // Template Versioning & Approval
  const [tplVersions, setTplVersions] = useState<Awaited<ReturnType<typeof api.listTemplateVersions>>['versions']>([]);
  const [tvHostId, setTvHostId] = useState(snapshots[0]?.host.id || '');
  const [tvName, setTvName] = useState('');
  const [tvVer, setTvVer] = useState('1.0.0');
  const [tvFP, setTvFP] = useState('');
  const [tvNotes, setTvNotes] = useState('');

  // Backup Protection
  const [prot, setProt] = useState<Awaited<ReturnType<typeof api.backupProtectionOverview>> | null>(null);

  // Code Capture
  const [captureScript, setCaptureScript] = useState('');

  const hostNameById = new Map(snapshots.map((s) => [s.host.id, s.host.name]));

  const load = async () => {
    try {
      if (sec === 'ha') {
        const [pRes, cpRes] = await Promise.all([api.listHAPolicies(), api.controlPlaneHAStatus()]);
        setHaPolicies(pRes.policies || []);
        setCpHA(cpRes);
      } else if (sec === 'drs') {
        const [eRes, rRes] = await Promise.all([api.cpuEVCMatrix(), api.listPlacementRestrictions()]);
        setEvc(eRes);
        setRestrictions(rRes.restrictions || []);
      } else if (sec === 'storage') {
        const [dRes, cRes] = await Promise.all([api.storageDRSRecommendations(), api.storageCompatibility()]);
        setStRecs(dRes.recommendations || []);
        setStCompat(cRes.pools || []);
      } else if (sec === 'templates') {
        const tRes = await api.listTemplateVersions();
        setTplVersions(tRes.versions || []);
      } else if (sec === 'protection') {
        const bRes = await api.backupProtectionOverview();
        setProt(bRes);
      } else if (sec === 'capture') {
        const cRes = await api.codeCapture();
        setCaptureScript(cRes.shell_script || '');
      } else if (sec === 'logs') {
        const lRes = await api.listLogForwarders();
        setLogForwarders(lRes.forwarders || []);
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    setMsg('');
    load();
  }, [sec]);

  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap gap-2 bg-slate-50 border border-slate-200 rounded-lg p-2">
        {[
          { id: 'ha', label: 'High Availability & Fencing', icon: ShieldAlert },
          { id: 'drs', label: 'DRS Rebalancer, EVC & Placement', icon: Scale },
          { id: 'storage', label: 'Storage DRS & Compatibility', icon: HardDrive },
          { id: 'templates', label: 'Template Versions & Approvals', icon: Layers },
          { id: 'protection', label: 'Delete Protection & Immutability', icon: Lock },
          { id: 'capture', label: 'Code Capture', icon: FileCode2 },
          { id: 'logs', label: 'Log Forwarding (Syslog / Loki)', icon: FileCode2 },
        ].map((t) => {
          const Icon = t.icon;
          return (
            <button
              key={t.id}
              onClick={() => setSec(t.id as typeof sec)}
              className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded font-semibold cursor-pointer ${
                sec === t.id ? 'bg-slate-900 text-white' : 'bg-white text-slate-700 border border-slate-200 hover:bg-slate-100'
              }`}
            >
              <Icon className="w-3.5 h-3.5" /> {t.label}
            </button>
          );
        })}
      </div>

      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {/* HA, Fencing, Proactive HA & Control Plane HA */}
      {sec === 'ha' && (
        <div className="space-y-4">
          {isAdmin && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                await api.saveHAPolicy({
                  host_id: haHostId || snapshots[0]?.host.id,
                  enabled: true,
                  failover_host_id: haFailId,
                  redfish_integration_id: haRfId.trim(),
                  heartbeat_timeout_sec: 120,
                  auto_fence: haAutoFence,
                  proactive_evacuate: haProactive,
                });
                setMsg('HA & Fencing policy saved.');
                load();
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 space-y-3"
            >
              <div className="font-bold text-slate-900 text-sm">Configure Host HA, Redfish STONITH Fencing &amp; Proactive HA</div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Protected Host</label>
                  <select value={haHostId} onChange={(e) => setHaHostId(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                    {snapshots.map((s) => (
                      <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Failover Target Host</label>
                  <select value={haFailId} onChange={(e) => setHaFailId(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                    <option value="">None</option>
                    {snapshots.map((s) => (
                      <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Redfish Integration ID (for STONITH / Proactive HA)</label>
                  <input value={haRfId} onChange={(e) => setHaRfId(e.target.value)} placeholder="int-xxxxxx (optional)" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                </div>
              </div>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex flex-wrap gap-4">
                  <label className="inline-flex items-center gap-2 cursor-pointer">
                    <input type="checkbox" checked={haAutoFence} onChange={(e) => setHaAutoFence(e.target.checked)} />
                    Auto-Fence via Redfish ForceOff before failover
                  </label>
                  <label className="inline-flex items-center gap-2 cursor-pointer">
                    <input type="checkbox" checked={haProactive} onChange={(e) => setHaProactive(e.target.checked)} />
                    Proactive HA (evacuate on BMC hardware degradation)
                  </label>
                </div>
                <button type="submit" className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                  Save HA Policy
                </button>
              </div>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="font-bold text-slate-900">Active HA Policies ({haPolicies.length})</div>
              {canOperate && (
                <div className="flex flex-wrap gap-2">
                  <button
                    onClick={async () => {
                      const r = await api.haEvaluate(false);
                      setHaFindings(r.findings || []);
                      setMsg('HA evaluation completed (dry run).');
                    }}
                    className="px-3 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer"
                  >
                    Evaluate HA Health
                  </button>
                  <button
                    onClick={async () => {
                      if (!window.confirm('Execute failover for any offline HA-protected hosts?')) return;
                      const r = await api.haEvaluate(true);
                      setHaFindings(r.findings || []);
                      setMsg('HA failover evaluation executed.');
                    }}
                    className="px-3 py-1 rounded bg-red-600 hover:bg-red-700 text-white font-semibold cursor-pointer"
                  >
                    Execute Failover
                  </button>
                  <button
                    onClick={async () => {
                      const r = await api.haProactiveCheck();
                      setProactiveRes(r.results || []);
                      setMsg('Proactive Redfish hardware health check complete.');
                    }}
                    className="px-3 py-1 rounded border border-amber-300 bg-amber-50 hover:bg-amber-100 text-amber-900 font-semibold cursor-pointer"
                  >
                    Run Proactive HA Check
                  </button>
                </div>
              )}
            </div>
            {haPolicies.map((p) => (
              <div key={p.host_id} className="border border-slate-200 rounded p-3 flex items-center justify-between">
                <div>
                  <span className="font-bold text-slate-900">{hostNameById.get(p.host_id) || p.host_id}</span> → Failover:{' '}
                  <span className="font-mono">{hostNameById.get(p.failover_host_id) || p.failover_host_id || 'Unset'}</span>
                  {p.redfish_integration_id && <span className="ml-2 font-mono text-teal-700">BMC: {p.redfish_integration_id}</span>}
                </div>
                {isAdmin && p.redfish_integration_id && (
                  <button
                    onClick={async () => {
                      const c = window.prompt(`Type FENCE-HOST to send Redfish ForceOff STONITH to ${hostNameById.get(p.host_id) || p.host_id}:`);
                      if (c !== 'FENCE-HOST') return;
                      try {
                        await api.haFenceHost(p.host_id, c);
                        setMsg('STONITH ForceOff sent via Redfish.');
                      } catch (err) {
                        setMsg(err instanceof Error ? err.message : 'Fencing failed');
                      }
                    }}
                    className="px-2.5 py-1 rounded bg-red-100 hover:bg-red-200 text-red-900 font-semibold cursor-pointer"
                  >
                    Fence Host (STONITH)
                  </button>
                )}
              </div>
            ))}
            {haFindings.length > 0 && (
              <div className="space-y-1">
                {haFindings.map((f) => (
                  <div key={f.host_id} className="px-3 py-1.5 rounded bg-slate-50 border border-slate-200">
                    <strong>{f.host_name}</strong> ({f.status}): {f.action}
                  </div>
                ))}
              </div>
            )}
            {proactiveRes.length > 0 && (
              <div className="space-y-1">
                {proactiveRes.map((r) => (
                  <div key={r.host_id} className="px-3 py-1.5 rounded bg-amber-50 border border-amber-200">
                    <strong>{hostNameById.get(r.host_id) || r.host_id}</strong> — BMC Health: {r.health} · {r.action}
                  </div>
                ))}
              </div>
            )}
          </div>

          {cpHA && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
              <div className="font-bold text-slate-900">IncusCenter Control Plane Standby Readiness</div>
              <div className="flex flex-wrap gap-4 text-slate-700">
                <span>SQLite Journal: <strong className="font-mono uppercase">{cpHA.sqlite_journal_mode}</strong></span>
                <span>Off-Host Backup: <strong>{cpHA.offhost_replication ? `Active (${cpHA.backup_destination})` : 'Not configured'}</strong></span>
                <span>Standby Ready: <strong className={cpHA.standby_ready ? 'text-emerald-700' : 'text-amber-700'}>{cpHA.standby_ready ? 'YES' : 'Configure SFTP/S3 Self-Backup'}</strong></span>
              </div>
              <pre className="bg-slate-900 text-teal-200 rounded p-2.5 font-mono text-[11px] overflow-auto">{cpHA.promote_command}</pre>
            </div>
          )}
        </div>
      )}

      {/* DRS Rebalancer, CPU EVC Matrix & Placement Restrictions */}
      {sec === 'drs' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <div>
                <h4 className="font-bold text-slate-900 text-sm">Automated DRS Rebalancer</h4>
                <p className="text-slate-500">Detects memory imbalance (≥15% spread) across online hosts and proposes or executes safe migrations.</p>
              </div>
              {canOperate && (
                <div className="flex gap-2">
                  <button
                    onClick={async () => {
                      const res = await api.drsRebalance(true);
                      setRebalProps(res.proposals || []);
                      setMsg(res.proposals.length ? `Found ${res.proposals.length} rebalance recommendation(s).` : 'Fleet is balanced — no moves needed.');
                    }}
                    className="px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer"
                  >
                    Simulate Rebalance
                  </button>
                  <button
                    onClick={async () => {
                      if (!window.confirm('Execute recommended DRS rebalance migration now?')) return;
                      const res = await api.drsRebalance(false);
                      setRebalProps(res.proposals || []);
                      onRefreshTasks();
                      setMsg(res.proposals.length ? `Started ${res.proposals.length} rebalance migration(s).` : 'No rebalance needed.');
                    }}
                    className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
                  >
                    <Play className="w-3.5 h-3.5" /> Execute Rebalance
                  </button>
                </div>
              )}
            </div>
            {rebalProps.map((p, i) => (
              <div key={i} className="p-3 rounded bg-teal-50 border border-teal-200 flex items-center justify-between">
                <div>
                  Move <strong className="font-mono">{p.project}/{p.instance_name}</strong> from <strong>{p.source_host_name}</strong> ({p.source_mem_pct}%) → <strong>{p.target_host_name}</strong> ({p.target_mem_pct}%) — {p.reason}
                </div>
                {p.task_id && <span className="font-mono text-teal-800">Task {p.task_id}</span>}
              </div>
            ))}
          </div>

          {evc && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
              <div className="font-bold text-slate-900 flex items-center gap-1.5">
                <Cpu className="w-4 h-4 text-teal-600" /> CPU Compatibility &amp; QEMU EVC Baseline
              </div>
              <div className="p-2.5 rounded bg-slate-50 border border-slate-200">
                Recommended VM baseline: <code className="font-mono font-bold text-teal-800">{evc.qemu_flag}</code> — {evc.reason}
              </div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
                {evc.hosts.map((h) => (
                  <div key={h.host_id} className="border border-slate-200 rounded p-2.5">
                    <div className="font-bold text-slate-900">{h.host_name}</div>
                    <div className="font-mono text-[11px] text-slate-600">{h.architecture} · {h.total_threads} threads</div>
                    <div className="text-[11px] text-slate-500 truncate">{h.vendor} {h.model}</div>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="font-bold text-slate-900">Project → Allowed Host Placement Restrictions</div>
            {isAdmin && (
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (resHosts.length === 0) return;
                  await api.createPlacementRestriction({ name: resName.trim(), project: resProj.trim() || 'default', allowed_host_ids: resHosts });
                  setResName('');
                  setResHosts([]);
                  load();
                }}
                className="flex flex-wrap items-end gap-2"
              >
                <input required value={resName} onChange={(e) => setResName(e.target.value)} placeholder="Rule name" className="px-2.5 py-1.5 border border-slate-300 rounded" />
                <input required value={resProj} onChange={(e) => setResProj(e.target.value)} placeholder="Project (e.g. prod)" className="px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
                <div className="flex flex-wrap gap-2 items-center border border-slate-200 rounded px-2.5 py-1">
                  {snapshots.map((s) => (
                    <label key={s.host.id} className="inline-flex items-center gap-1 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={resHosts.includes(s.host.id)}
                        onChange={(e) =>
                          setResHosts((prev) => (e.target.checked ? [...prev, s.host.id] : prev.filter((id) => id !== s.host.id)))
                        }
                      />
                      {s.host.name}
                    </label>
                  ))}
                </div>
                <button type="submit" className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer">
                  <Plus className="w-3.5 h-3.5" /> Add
                </button>
              </form>
            )}
            {restrictions.map((r) => (
              <div key={r.id} className="border border-slate-200 rounded p-2.5 flex items-center justify-between">
                <div>
                  <span className="font-bold">{r.name}</span> (project <code className="font-mono">{r.project}</code>) — Allowed:{' '}
                  {r.allowed_host_ids.map((id) => hostNameById.get(id) || id).join(', ')}{' '}
                  {r.compliant ? (
                    <span className="ml-1 text-emerald-700 font-semibold">Compliant</span>
                  ) : (
                    <span className="ml-1 text-red-700 font-semibold">Violations: {r.violations.join('; ')}</span>
                  )}
                </div>
                {isAdmin && (
                  <button onClick={async () => { await api.deletePlacementRestriction(r.id); load(); }} className="text-red-600 p-1 cursor-pointer">
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Storage DRS & Compatibility */}
      {sec === 'storage' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
            <div className="font-bold text-slate-900">Storage DRS Space Rebalance Advisor</div>
            {stRecs.length === 0 ? (
              <div className="text-emerald-700 flex items-center gap-1.5">
                <CheckCircle2 className="w-4 h-4" /> All storage pools are balanced (&lt;70% used or &lt;20% spread).
              </div>
            ) : (
              stRecs.map((r, i) => (
                <div key={i} className="p-2.5 rounded bg-amber-50 border border-amber-200 text-amber-900 flex items-center gap-2">
                  <AlertTriangle className="w-4 h-4 shrink-0" />
                  <span><strong>{r.host_name}:</strong> {r.suggestion}</span>
                </div>
              ))
            )}
          </div>

          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <div className="px-4 py-2.5 border-b border-slate-200 font-bold text-slate-900">Storage Driver Compatibility &amp; Feature Matrix</div>
            <table className="w-full">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-3 py-2">Host / Pool</th>
                  <th className="text-left px-3 py-2">Driver</th>
                  <th className="text-center px-2 py-2">Thin</th>
                  <th className="text-center px-2 py-2">Snapshots</th>
                  <th className="text-center px-2 py-2">Quota</th>
                  <th className="text-center px-2 py-2">Multi-Attach</th>
                  <th className="text-left px-3 py-2">Notes</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {stCompat.map((p, i) => (
                  <tr key={i}>
                    <td className="px-3 py-2 font-semibold">{p.host_name} / <span className="font-mono">{p.pool_name}</span></td>
                    <td className="px-3 py-2 font-mono uppercase">{p.driver}</td>
                    <td className="px-2 py-2 text-center">{p.thin_provisioning ? 'Yes' : 'No'}</td>
                    <td className="px-2 py-2 text-center">{p.snapshots ? 'Yes' : 'No'}</td>
                    <td className="px-2 py-2 text-center">{p.live_volume_quota ? 'Yes' : 'No'}</td>
                    <td className="px-2 py-2 text-center">{p.shared_multi_attach ? 'Yes' : 'No'}</td>
                    <td className="px-3 py-2 text-slate-600">{p.notes}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* Template Versions & Approvals */}
      {sec === 'templates' && (
        <div className="space-y-4">
          {canOperate && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                await api.createTemplateVersion({
                  host_id: tvHostId || snapshots[0]?.host.id,
                  template_name: tvName.trim(),
                  version_tag: tvVer.trim(),
                  fingerprint: tvFP.trim(),
                  notes: tvNotes.trim(),
                });
                setTvName('');
                setTvFP('');
                setTvNotes('');
                setMsg('Template version checked in (pending approval).');
                load();
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-6 gap-2 items-end"
            >
              <select value={tvHostId} onChange={(e) => setTvHostId(e.target.value)} className="px-2 py-1.5 border border-slate-300 rounded bg-white">
                {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
              </select>
              <input required value={tvName} onChange={(e) => setTvName(e.target.value)} placeholder="Template name" className="px-2 py-1.5 border border-slate-300 rounded font-mono" />
              <input required value={tvVer} onChange={(e) => setTvVer(e.target.value)} placeholder="v1.0.0" className="px-2 py-1.5 border border-slate-300 rounded font-mono" />
              <input required value={tvFP} onChange={(e) => setTvFP(e.target.value)} placeholder="SHA-256 fingerprint" className="px-2 py-1.5 border border-slate-300 rounded font-mono" />
              <input value={tvNotes} onChange={(e) => setTvNotes(e.target.value)} placeholder="Changelog notes" className="px-2 py-1.5 border border-slate-300 rounded" />
              <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer">Check-In</button>
            </form>
          )}
          <div className="bg-white border border-slate-200 rounded-lg divide-y divide-slate-100">
            {tplVersions.length === 0 ? (
              <div className="p-6 text-center text-slate-400">No template versions checked in yet.</div>
            ) : (
              tplVersions.map((v) => (
                <div key={v.id} className="p-3 flex items-center justify-between gap-3">
                  <div>
                    <div className="font-bold text-slate-900 font-mono">
                      {v.template_name}:{v.version_tag}{' '}
                      <span className={`ml-1 px-1.5 py-0.5 rounded text-[10px] uppercase font-bold ${
                        v.approval_status === 'approved' ? 'bg-emerald-100 text-emerald-800' : v.approval_status === 'rejected' ? 'bg-red-100 text-red-800' : 'bg-amber-100 text-amber-800'
                      }`}>{v.approval_status}</span>
                    </div>
                    <div className="font-mono text-[11px] text-slate-500">SHA256: {v.fingerprint} · by {v.created_by}</div>
                    {v.notes && <div className="text-slate-600">{v.notes}</div>}
                  </div>
                  {isAdmin && (
                    <div className="flex items-center gap-1.5">
                      <button onClick={async () => { await api.approveTemplateVersion(v.id, 'approved'); load(); }} className="px-2 py-1 rounded bg-emerald-100 hover:bg-emerald-200 text-emerald-900 font-semibold cursor-pointer">Approve</button>
                      <button onClick={async () => { await api.approveTemplateVersion(v.id, 'rejected'); load(); }} className="px-2 py-1 rounded bg-red-100 hover:bg-red-200 text-red-900 font-semibold cursor-pointer">Reject</button>
                      <button onClick={async () => { await api.deleteTemplateVersion(v.id); load(); }} className="p-1 text-red-600 cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>
                    </div>
                  )}
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {/* Delete Protection & Immutability */}
      {sec === 'protection' && prot && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <div className="flex items-center justify-between">
            <div>
              <div className="font-bold text-slate-900">Workload Delete Protection &amp; Backup Immutability</div>
              <div className="text-slate-500">{prot.protected_count} / {prot.total} workloads protected with <code className="font-mono">security.protection.delete=true</code></div>
            </div>
            {canOperate && (
              <button
                onClick={async () => {
                  if (!window.confirm('Enable security.protection.delete=true on all unprotected workloads across all hosts?')) return;
                  const byHost = new Map<string, string[]>();
                  prot.instances.filter((i) => !i.protected).forEach((i) => {
                    byHost.set(i.host_id, [...(byHost.get(i.host_id) || []), i.instance_name]);
                  });
                  for (const [hId, names] of byHost.entries()) {
                    await api.bulkProtectInstances(hId, 'default', names, true);
                  }
                  setMsg('Enabled delete protection across fleet.');
                  load();
                }}
                className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer"
              >
                Protect All Workloads
              </button>
            )}
          </div>
        </div>
      )}

      {/* Code Capture */}
      {sec === 'logs' && (
        <div className="space-y-4">
          {isAdmin && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.createLogForwarder({
                    name: lfName.trim(),
                    target_type: lfType,
                    endpoint: lfEndpoint.trim(),
                    host_id: lfHostId,
                  });
                  setLfName('');
                  setLfEndpoint('');
                  setMsg('Log forwarder saved.');
                  load();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create log forwarder');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-5 gap-2 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Name</label>
                <input required value={lfName} onChange={(e) => setLfName(e.target.value)} placeholder="Central Loki / Syslog" className="w-full px-2.5 py-1.5 border border-slate-300 rounded" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Target Type</label>
                <select value={lfType} onChange={(e) => setLfType(e.target.value as 'syslog' | 'loki')} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                  <option value="syslog">Remote Syslog (rsyslog TCP/UDP)</option>
                  <option value="loki">Grafana Loki HTTP Push</option>
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Endpoint</label>
                <input
                  required
                  value={lfEndpoint}
                  onChange={(e) => setLfEndpoint(e.target.value)}
                  placeholder={lfType === 'loki' ? 'https://loki.internal:3100' : 'syslog.internal:514'}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Target Host (Syslog)</label>
                <select value={lfHostId} onChange={(e) => setLfHostId(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                  <option value="">All SSH Hosts</option>
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                  ))}
                </select>
              </div>
              <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                + Add Forwarder
              </button>
            </form>
          )}
          <div className="bg-white border border-slate-200 rounded-lg divide-y divide-slate-100">
            {logForwarders.length === 0 ? (
              <div className="p-6 text-center text-slate-400">No Syslog or Loki log forwarders configured yet.</div>
            ) : (
              logForwarders.map((lf) => (
                <div key={lf.id} className="p-3 flex items-center justify-between gap-3">
                  <div>
                    <div className="font-bold text-slate-900">
                      {lf.name}{' '}
                      <span className="ml-1 px-1.5 py-0.5 rounded bg-slate-100 text-slate-700 uppercase text-[10px] font-semibold">
                        {lf.target_type}
                      </span>
                    </div>
                    <div className="font-mono text-slate-600">{lf.endpoint}</div>
                    <div className="text-[11px] text-slate-400">Last status: {lf.last_status}</div>
                  </div>
                  {isAdmin && (
                    <div className="flex items-center gap-2">
                      <button
                        onClick={async () => {
                          setMsg('');
                          try {
                            const res = await api.applyLogForwarder(lf.id);
                            setMsg(`Log forwarder "${lf.name}": ${res.status}`);
                            load();
                          } catch (err) {
                            setMsg(err instanceof Error ? err.message : 'Apply failed');
                            load();
                          }
                        }}
                        className="px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
                      >
                        {lf.target_type === 'loki' ? 'Send Test Push' : 'Apply to Host(s)'}
                      </button>
                      <button onClick={async () => { await api.deleteLogForwarder(lf.id); load(); }} className="p-1 text-red-600 cursor-pointer">
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  )}
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {sec === 'capture' && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
          <div className="flex items-center justify-between">
            <div>
              <div className="font-bold text-slate-900">Code Capture (Recent UI Actions → Replayable Script)</div>
              <div className="text-slate-500">Automatically translates your recent IncusCenter audit actions into a reusable bash/incus automation script.</div>
            </div>
            <button onClick={() => navigator.clipboard.writeText(captureScript)} className="px-3 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer">
              Copy Script
            </button>
          </div>
          <pre className="bg-slate-900 text-teal-200 rounded p-3 font-mono text-[11px] overflow-auto max-h-96">{captureScript}</pre>
        </div>
      )}
    </div>
  );
};
