import React, { useEffect, useState } from 'react';
import { Activity, Download, Mail, Play, Square, Plus, Trash2, CheckCircle2, Layers, Cpu } from 'lucide-react';
import { api, formatBytes } from '../api';
import { OpsHealthDiagnosticsPanel } from './OpsHealthDiagnosticsPanel';
import { OpsGovernancePanel } from './OpsGovernancePanel';
import { VMwareMigrateView } from './VMwareMigrateView';
import { ProxmoxAutomationPanel } from './ProxmoxAutomationPanel';
import { IPAMAndOvercommitPanel } from './IPAMAndOvercommitPanel';
import { VSphereParityPanel } from './VSphereParityPanel';
import { VSphereEnterprisePanel } from './VSphereEnterprisePanel';
import { V060EnterprisePanel } from './V060EnterprisePanel';
import { V070CloudSuitePanel } from './V070CloudSuitePanel';
import { V080ParityPanel } from './V080ParityPanel';
import { Incus78Panel } from './Incus78Panel';
import type { HostSnapshot, Role } from '../types';

interface OpsCenterViewProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

export const OpsCenterView: React.FC<OpsCenterViewProps> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [tab, setTab] = useState<'capacity' | 'governance' | 'vmware' | 'proxmox_tools' | 'ipam_overcommit' | 'vsphere_parity' | 'vsphere_enterprise' | 'v060_enterprise' | 'v070_cloud' | 'v080_parity' | 'incus_78' | 'drift' | 'catalog' | 'vapps' | 'health' | 'api' | 'smtp'>('capacity');
  const [drift, setDrift] = useState<Awaited<ReturnType<typeof api.complianceDrift>> | null>(null);
  const [blueprints, setBlueprints] = useState<Awaited<ReturnType<typeof api.selfServiceCatalog>>['blueprints']>([]);
  const [bpHostId, setBpHostId] = useState(snapshots[0]?.host.id || '');
  const [apiSpec, setApiSpec] = useState<Awaited<ReturnType<typeof api.apiExplorerSpec>> | null>(null);
  const [apiTryOut, setApiTryOut] = useState<string>('');

  const [capRows, setCapRows] = useState<Awaited<ReturnType<typeof api.capacityReport>>['hosts']>([]);
  const [health, setHealth] = useState<Awaited<ReturnType<typeof api.applianceHealth>> | null>(null);
  const [vapps, setVapps] = useState<Awaited<ReturnType<typeof api.listVApps>>['vapps']>([]);
  const [smtp, setSmtp] = useState({
    enabled: false,
    host: '',
    port: 587,
    username: '',
    has_password: false,
    from_address: '',
    to_addresses: '',
    use_tls: true,
  });
  const [smtpPass, setSmtpPass] = useState('');
  const [msg, setMsg] = useState('');

  // New vApp builder
  const [vappName, setVappName] = useState('');
  const [vappDesc, setVappDesc] = useState('');
  const [vappSteps, setVappSteps] = useState<Array<{ host_id: string; project: string; instance_name: string; delay_sec: number }>>([]);
  const [stepHostId, setStepHostId] = useState(snapshots[0]?.host.id || '');
  const [stepInst, setStepInst] = useState('');
  const [stepDelay, setStepDelay] = useState(5);

  const loadAll = async () => {
    try {
      const [cRes, hRes, vRes, dRes, bRes, aRes] = await Promise.all([
        api.capacityReport(),
        api.applianceHealth(),
        api.listVApps(),
        api.complianceDrift(),
        api.selfServiceCatalog(),
        api.apiExplorerSpec(),
      ]);
      setCapRows(cRes.hosts || []);
      setHealth(hRes);
      setVapps(vRes.vapps || []);
      setDrift(dRes);
      setBlueprints(bRes.blueprints || []);
      setApiSpec(aRes);
      if (isAdmin) {
        const sRes = await api.getSMTPConfig();
        if (sRes.smtp) setSmtp(sRes.smtp);
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadAll();
  }, [tab]);

  const hostNameById = new Map(snapshots.map((s) => [s.host.id, s.host.name]));
  const stepHostSnap = snapshots.find((s) => s.host.id === stepHostId) || snapshots[0];

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-4">
        <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
          <Activity className="w-5 h-5 text-teal-600" /> Operations, DRS Capacity & Diagnostics
        </h2>
        <p className="text-xs text-slate-500 mt-0.5">
          DRS placement scoring, 7-day capacity trends, ordered vApp startup groups,
          anonymized support bundles, and SMTP alerting.
        </p>
        <div className="flex gap-6 border-t border-slate-200 mt-4 pt-2 -mb-4 overflow-x-auto">
          {[
            { id: 'capacity', label: 'DRS & Capacity' },
            { id: 'vsphere_parity', label: 'Live DRS, Affinity & N+1 HA' },
            { id: 'vsphere_enterprise', label: 'vLCM, Profiles, SPBM & vMotion' },
            { id: 'v060_enterprise', label: 'Storage vMotion, HA, Resource Pools & SDRS' },
            { id: 'v070_cloud', label: 'SDN VPCs, VCF Ops & Managed K8s' },
            { id: 'v080_parity', label: 'Folders, HA plan & chargeback' },
            { id: 'incus_78', label: 'Incus 7.8 Features' },
            { id: 'governance', label: 'Governance & Automation' },
            { id: 'proxmox_tools', label: 'Proxmox, ISO, Verify & NAT' },
            { id: 'ipam_overcommit', label: 'IPAM & Overcommit' },
            { id: 'vmware', label: 'VMware ESXi Migrator' },
            { id: 'drift', label: 'Fleet Drift' },
            { id: 'catalog', label: 'Self-Service Catalog' },
            { id: 'vapps', label: `vApps (${vapps.length})` },
            { id: 'health', label: 'Health & Diagnostics' },
            { id: 'api', label: 'API Explorer' },
            ...(isAdmin ? [{ id: 'smtp', label: 'SMTP Alerts' }] : []),
          ].map((t) => (
            <button
              key={t.id}
              onClick={() => setTab(t.id as typeof tab)}
              className={`pb-2.5 text-sm font-semibold border-b-2 transition whitespace-nowrap cursor-pointer ${
                tab === t.id ? 'border-teal-600 text-teal-800' : 'border-transparent text-slate-500 hover:text-slate-800'
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {msg && <div className="text-xs bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {tab === 'capacity' && (
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-4 py-2.5">Host</th>
                <th className="text-left px-4 py-2.5">DRS Score</th>
                <th className="text-left px-4 py-2.5">CPU (Now / 7d Avg / Peak)</th>
                <th className="text-left px-4 py-2.5">Free RAM</th>
                <th className="text-left px-4 py-2.5">Free Storage</th>
                <th className="text-left px-4 py-2.5">Admission Control Note</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {capRows.map((r) => (
                <tr key={r.host_id} className="hover:bg-slate-50">
                  <td className="px-4 py-2.5 font-semibold text-slate-900">
                    {r.host_name}
                    {r.recommended && (
                      <span className="ml-2 px-1.5 py-0.5 text-[10px] rounded bg-emerald-100 text-emerald-800 font-bold">
                        Recommended Target
                      </span>
                    )}
                  </td>
                  <td className="px-4 py-2.5">
                    <span
                      className={`px-2 py-0.5 rounded-full font-bold tabular-nums ${
                        r.score >= 65
                          ? 'bg-emerald-100 text-emerald-800'
                          : r.score >= 40
                          ? 'bg-amber-100 text-amber-800'
                          : 'bg-red-100 text-red-800'
                      }`}
                    >
                      {r.score} / 100
                    </span>
                  </td>
                  <td className="px-4 py-2.5 tabular-nums text-slate-700">
                    {r.cpu_usage_pct !== null ? `${r.cpu_usage_pct.toFixed(1)}%` : '—'} /{' '}
                    {r.avg_cpu_pct_7d !== null ? `${r.avg_cpu_pct_7d}%` : '—'} /{' '}
                    {r.peak_cpu_pct_7d !== null ? `${r.peak_cpu_pct_7d}%` : '—'}
                  </td>
                  <td className="px-4 py-2.5 tabular-nums text-slate-700">
                    {formatBytes(r.mem_free_bytes)} / {formatBytes(r.mem_total_bytes)}
                  </td>
                  <td className="px-4 py-2.5 tabular-nums text-slate-700">
                    {formatBytes(r.storage_free_bytes)} / {formatBytes(r.storage_total_bytes)}
                    {r.days_to_90pct_disk !== null && (
                      <div className="text-[10px] text-amber-700">~{r.days_to_90pct_disk}d to 90%</div>
                    )}
                  </td>
                  <td className="px-4 py-2.5 text-slate-600">{r.note}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {tab === 'drift' && drift && (
        <div className="space-y-3 text-xs">
          <div className="bg-slate-50 border border-slate-200 rounded-lg px-4 py-2.5 flex items-center justify-between">
            <span>
              Fleet Incus Baseline: <strong className="font-mono">{drift.baseline_incus_version || 'Unknown'}</strong>
            </span>
            <span className="text-slate-500">Checks version drift, storage thresholds, and poll freshness</span>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            {drift.hosts.map((h) => (
              <div key={h.host_id} className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
                <div className="flex items-center justify-between">
                  <span className="font-bold text-slate-900">{h.host_name}</span>
                  <span className={`px-2 py-0.5 rounded-full text-[10px] font-bold ${h.compliant ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>
                    {h.compliant ? 'Compliant' : 'Drift Detected'}
                  </span>
                </div>
                <div className="font-mono text-[11px] text-slate-500">
                  Incus {h.incus_version || '—'} · Kernel {h.kernel_version || '—'}
                </div>
                <div className="space-y-1 pt-1">
                  {h.findings.map((f, idx) => (
                    <div
                      key={idx}
                      className={`px-2.5 py-1 rounded ${
                        f.severity === 'ok'
                          ? 'bg-emerald-50 text-emerald-900'
                          : f.severity === 'warn'
                          ? 'bg-amber-50 text-amber-900'
                          : 'bg-red-50 text-red-900'
                      }`}
                    >
                      <strong>[{f.code}]</strong> {f.message}
                    </div>
                  ))}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {tab === 'catalog' && (
        <div className="space-y-3 text-xs">
          <div className="bg-white border border-slate-200 rounded-lg p-3 flex items-center gap-3">
            <span className="font-semibold text-slate-700">Target Host for 1-Click Blueprints:</span>
            <select value={bpHostId || snapshots[0]?.host.id || ''} onChange={(e) => setBpHostId(e.target.value)} className="px-2.5 py-1.5 border border-slate-300 rounded bg-white">
              {snapshots.map((s) => (
                <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
              ))}
            </select>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {blueprints.map((bp) => (
              <div key={bp.id} className="bg-white border border-slate-200 rounded-lg p-4 flex flex-col justify-between gap-3">
                <div>
                  <div className="flex items-center justify-between">
                    <span className="font-bold text-slate-900 text-sm">{bp.name}</span>
                    <span className="px-2 py-0.5 rounded bg-slate-100 text-slate-700 font-semibold text-[10px]">{bp.category}</span>
                  </div>
                  <p className="text-slate-600 mt-1">{bp.description}</p>
                  <div className="font-mono text-[11px] text-slate-500 mt-2">
                    {bp.cpu} vCPU · {bp.memory} RAM{bp.disk ? ` · ${bp.disk} Disk` : ''}
                  </div>
                </div>
                {canOperate && (
                  <button
                    onClick={async () => {
                      const instName = window.prompt(`Instance name for "${bp.name}":`);
                      if (!instName?.trim()) return;
                      const targetId = bpHostId || snapshots[0]?.host.id;
                      const snap = snapshots.find((s) => s.host.id === targetId);
                      try {
                        if (bp.kind === 'oci') {
                          await api.ociDeploy(targetId, {
                            project: 'default',
                            name: instName.trim(),
                            description: bp.description,
                            registry: bp.registry || 'docker.io',
                            repository: bp.repository || '',
                            tag: bp.tag || 'latest',
                            cpu_limit: bp.cpu,
                            memory_limit: bp.memory,
                            network: snap?.networks[0]?.name || 'incusbr0',
                            auto_start: true,
                            start_now: true,
                          });
                        } else {
                          await api.createInstance(targetId, {
                            project: 'default',
                            name: instName.trim(),
                            description: bp.description,
                            type: bp.kind,
                            source_type: 'remote',
                            remote_alias: bp.alias,
                            profiles: ['default'],
                            pool: snap?.storage_pools[0]?.name || 'default',
                            root_size: bp.disk,
                            network: snap?.networks[0]?.name || 'incusbr0',
                            cpu_limit: bp.cpu,
                            memory_limit: bp.memory,
                            stateful_migration: bp.kind === 'virtual-machine',
                            start_now: true,
                          });
                        }
                        setMsg(`Blueprint "${bp.name}" deploying as "${instName.trim()}" (track in Recent Tasks).`);
                        onRefreshTasks();
                      } catch (err) {
                        setMsg(err instanceof Error ? err.message : 'Blueprint deploy failed');
                      }
                    }}
                    className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer self-start"
                  >
                    Deploy Blueprint
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      {tab === 'api' && apiSpec && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 font-bold text-slate-800">
              IncusCenter REST API Explorer (Role: {apiSpec.current_role})
            </div>
            <div className="divide-y divide-slate-100 max-h-[420px] overflow-auto">
              {apiSpec.endpoints.map((ep) => (
                <div key={ep.path} className="px-3.5 py-2 flex items-center justify-between gap-2 hover:bg-slate-50">
                  <div>
                    <span className="px-1.5 py-0.5 rounded bg-teal-100 text-teal-900 font-mono font-bold mr-2">{ep.method}</span>
                    <span className="font-mono text-slate-800">{ep.path}</span>
                    <div className="text-[11px] text-slate-500 mt-0.5">{ep.summary}</div>
                  </div>
                  <button
                    onClick={async () => {
                      const res = await fetch(ep.path, { credentials: 'include' });
                      const txt = await res.text();
                      try {
                        setApiTryOut(JSON.stringify(JSON.parse(txt), null, 2));
                      } catch {
                        setApiTryOut(txt);
                      }
                    }}
                    className="px-2.5 py-1 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer shrink-0"
                  >
                    Try It
                  </button>
                </div>
              ))}
            </div>
          </div>
          <div className="bg-slate-900 text-teal-200 rounded-lg p-4 font-mono text-[11px] overflow-auto max-h-[460px]">
            <div className="text-slate-400 mb-2">Live JSON Response (executed with your active RBAC session):</div>
            <pre className="whitespace-pre-wrap">{apiTryOut || 'Click "Try It" on any endpoint to inspect the live response.'}</pre>
          </div>
        </div>
      )}

      {tab === 'vapps' && (
        <div className="space-y-4 text-xs">
          {canOperate && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <Layers className="w-4 h-4 text-teal-600" /> Create vApp Startup Group
              </h3>
              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                <input value={vappName} onChange={(e) => setVappName(e.target.value)} placeholder="vApp name (e.g. Web Application Stack)" className="px-2.5 py-1.5 border border-slate-300 rounded" />
                <input value={vappDesc} onChange={(e) => setVappDesc(e.target.value)} placeholder="Description (DB first, then app servers)" className="px-2.5 py-1.5 border border-slate-300 rounded" />
              </div>
              <div className="flex flex-wrap gap-2 items-center bg-slate-50 p-2.5 rounded border border-slate-200">
                <select value={stepHostId} onChange={(e) => { setStepHostId(e.target.value); setStepInst(''); }} className="px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                  ))}
                </select>
                <select value={stepInst} onChange={(e) => setStepInst(e.target.value)} className="px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono">
                  <option value="">Select instance...</option>
                  {(stepHostSnap?.instances || []).map((i) => (
                    <option key={i.name} value={i.name}>{i.name}</option>
                  ))}
                </select>
                <input type="number" min={0} max={300} value={stepDelay} onChange={(e) => setStepDelay(Number(e.target.value))} className="w-24 px-2.5 py-1.5 border border-slate-300 rounded" title="Wait seconds before next step" />
                <span className="text-slate-500">sec delay</span>
                <button
                  type="button"
                  disabled={!stepInst}
                  onClick={() => {
                    setVappSteps((p) => [...p, { host_id: stepHostId, project: 'default', instance_name: stepInst, delay_sec: stepDelay }]);
                    setStepInst('');
                  }}
                  className="px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer disabled:opacity-40"
                >
                  <Plus className="w-3.5 h-3.5 inline" /> Add Step
                </button>
              </div>
              {vappSteps.length > 0 && (
                <div className="space-y-1">
                  {vappSteps.map((st, idx) => (
                    <div key={idx} className="px-3 py-1.5 bg-teal-50 border border-teal-200 rounded flex justify-between">
                      <span>
                        <strong>#{idx + 1}</strong> {hostNameById.get(st.host_id) || st.host_id} /{' '}
                        <span className="font-mono">{st.instance_name}</span> (wait {st.delay_sec}s)
                      </span>
                      <button onClick={() => setVappSteps((p) => p.filter((_, i) => i !== idx))} className="text-red-600 cursor-pointer">Remove</button>
                    </div>
                  ))}
                  <button
                    onClick={async () => {
                      await api.createVApp({ name: vappName.trim(), description: vappDesc.trim(), steps: vappSteps });
                      setVappName('');
                      setVappDesc('');
                      setVappSteps([]);
                      setMsg('vApp startup group saved.');
                      loadAll();
                    }}
                    disabled={!vappName.trim()}
                    className="mt-2 px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
                  >
                    Save vApp Group
                  </button>
                </div>
              )}
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            {vapps.map((v) => (
              <div key={v.id} className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
                <div className="flex items-start justify-between">
                  <div>
                    <div className="font-bold text-slate-900 text-sm">{v.name}</div>
                    {v.description && <div className="text-slate-500">{v.description}</div>}
                  </div>
                  {canOperate && (
                    <div className="flex gap-1.5">
                      <button
                        onClick={async () => {
                          await api.runVAppAction(v.id, 'start');
                          setMsg(`Starting vApp "${v.name}" in order...`);
                          onRefreshTasks();
                        }}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-emerald-600 hover:bg-emerald-700 text-white font-semibold cursor-pointer"
                      >
                        <Play className="w-3 h-3" /> Start
                      </button>
                      <button
                        onClick={async () => {
                          await api.runVAppAction(v.id, 'stop');
                          setMsg(`Stopping vApp "${v.name}" in reverse order...`);
                          onRefreshTasks();
                        }}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-700 hover:bg-slate-800 text-white font-semibold cursor-pointer"
                      >
                        <Square className="w-3 h-3" /> Stop
                      </button>
                      <button
                        onClick={async () => {
                          await api.deleteVApp(v.id);
                          loadAll();
                        }}
                        className="p-1 text-red-600 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  )}
                </div>
                <ol className="list-decimal list-inside space-y-1 text-slate-700 font-mono">
                  {v.steps.map((st, idx) => (
                    <li key={idx}>
                      {st.instance_name} <span className="text-slate-400">({hostNameById.get(st.host_id) || st.host_id}, +{st.delay_sec}s)</span>
                    </li>
                  ))}
                </ol>
              </div>
            ))}
          </div>
        </div>
      )}

      {tab === 'health' && health && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <Cpu className="w-4 h-4 text-teal-600" /> IncusCenter Appliance Health
              </h3>
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-emerald-100 text-emerald-800 font-semibold">
                <CheckCircle2 className="w-3.5 h-3.5" /> {health.status}
              </span>
            </div>
            <dl className="grid grid-cols-2 gap-y-2">
              <dt className="text-slate-500">Runtime</dt>
              <dd className="font-mono font-semibold">{health.go_version} ({health.goroutines} goroutines)</dd>
              <dt className="text-slate-500">Uptime</dt>
              <dd className="font-mono">{Math.floor(health.uptime_seconds / 3600)}h {Math.floor((health.uptime_seconds % 3600) / 60)}m</dd>
              <dt className="text-slate-500">Heap Memory</dt>
              <dd className="font-mono">{formatBytes(health.heap_alloc_bytes)}</dd>
              <dt className="text-slate-500">SQLite WAL DB Size</dt>
              <dd className="font-mono">{formatBytes(health.db_size_bytes)}</dd>
              <dt className="text-slate-500">Stored Metric Samples</dt>
              <dd className="font-mono">{health.host_metric_samples.toLocaleString()} host / {health.inst_metric_samples.toLocaleString()} instance</dd>
              <dt className="text-slate-500">Tasks / Audit Entries</dt>
              <dd className="font-mono">{health.tasks_count} / {health.audit_entries_count}</dd>
            </dl>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Anonymized Support & Diagnostics Bundle</h3>
            <p className="text-slate-600">
              Export a ZIP bundle with appliance health, host capabilities, recent tasks, and DRS capacity scores. All
              passwords, SSH keys, TLS keys, and session tokens are strictly excluded.
            </p>
            {isAdmin && (
              <button
                onClick={async () => {
                  const resp = await fetch('/api/v1/ops/diagnostics/bundle', { method: 'POST', credentials: 'include' });
                  if (!resp.ok) return;
                  const blob = await resp.blob();
                  const url = URL.createObjectURL(blob);
                  const a = document.createElement('a');
                  a.href = url;
                  a.download = `incuscenter-diagnostics-${new Date().toISOString().slice(0, 10)}.zip`;
                  a.click();
                  URL.revokeObjectURL(url);
                }}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                <Download className="w-4 h-4" /> Download Diagnostics ZIP
              </button>
            )}
          </div>
        </div>
      )}

      {tab === 'smtp' && isAdmin && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            await api.saveSMTPConfig({ ...smtp, password: smtpPass.trim() || undefined });
            setSmtpPass('');
            setMsg('SMTP notification settings saved (password encrypted in vault).');
            loadAll();
          }}
          className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs"
        >
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Mail className="w-4 h-4 text-teal-600" /> SMTP Email Alerts
            </h3>
            <label className="inline-flex items-center gap-2 font-semibold cursor-pointer">
              <input type="checkbox" checked={smtp.enabled} onChange={(e) => setSmtp({ ...smtp, enabled: e.target.checked })} />
              Enabled
            </label>
          </div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">SMTP Host</label>
              <input value={smtp.host} onChange={(e) => setSmtp({ ...smtp, host: e.target.value })} placeholder="smtp.example.nl" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Port</label>
              <input type="number" value={smtp.port} onChange={(e) => setSmtp({ ...smtp, port: Number(e.target.value) })} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">From Address</label>
              <input value={smtp.from_address} onChange={(e) => setSmtp({ ...smtp, from_address: e.target.value })} placeholder="incuscenter@example.com" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Username</label>
              <input value={smtp.username} onChange={(e) => setSmtp({ ...smtp, username: e.target.value })} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Password {smtp.has_password ? '(stored in vault)' : ''}</label>
              <input type="password" value={smtpPass} onChange={(e) => setSmtpPass(e.target.value)} placeholder="••••••••" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Recipients (comma-separated)</label>
              <input value={smtp.to_addresses} onChange={(e) => setSmtp({ ...smtp, to_addresses: e.target.value })} placeholder="ops@example.com" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
            </div>
          </div>
          <div className="flex items-center justify-between pt-2">
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input type="checkbox" checked={smtp.use_tls} onChange={(e) => setSmtp({ ...smtp, use_tls: e.target.checked })} />
              Use STARTTLS
            </label>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={async () => {
                  setMsg('');
                  try {
                    const r = await api.testSMTP();
                    setMsg(`Test email sent to ${r.to}.`);
                  } catch (err) {
                    setMsg(err instanceof Error ? err.message : 'SMTP test failed');
                  }
                }}
                className="px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold cursor-pointer"
              >
                Send Test Email
              </button>
              <button type="submit" className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                Save SMTP Settings
              </button>
            </div>
          </div>
        </form>
      )}

      {tab === 'governance' && <OpsGovernancePanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'vsphere_parity' && <VSphereParityPanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'vsphere_enterprise' && <VSphereEnterprisePanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'v060_enterprise' && <V060EnterprisePanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'v070_cloud' && <V070CloudSuitePanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'v080_parity' && <V080ParityPanel snapshots={snapshots} userRole={userRole} />}
      {tab === 'incus_78' && <Incus78Panel snapshots={snapshots} userRole={userRole} />}
      {tab === 'proxmox_tools' && <ProxmoxAutomationPanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}
      {tab === 'ipam_overcommit' && <IPAMAndOvercommitPanel snapshots={snapshots} userRole={userRole} />}
      {tab === 'vmware' && <VMwareMigrateView snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}

      {tab === 'health' && <OpsHealthDiagnosticsPanel snapshots={snapshots} isAdmin={isAdmin} />}
    </div>
  );
};
