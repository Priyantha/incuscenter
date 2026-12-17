import React, { useEffect, useState } from 'react';
import {
  TrendingUp,
  DollarSign,
  Download,
  GitBranch,
  Clock,
  ShieldCheck,
  Webhook,
  Play,
  Plus,
  Trash2,
  CheckCircle2,
  AlertTriangle,
  Send,
  LifeBuoy,
} from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import { FleetOSPoliciesPanel } from './FleetOSPoliciesPanel';
import { OpsHAStorageDRSPanel } from './OpsHAStorageDRSPanel';
import type { HostSnapshot, Role } from '../types';

interface OpsGovernancePanelProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

export const OpsGovernancePanel: React.FC<OpsGovernancePanelProps> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [subTab, setSubTab] = useState<'forecast' | 'showback' | 'affinity' | 'leases' | 'dr' | 'webhooks' | 'policies' | 'fleet_os' | 'ha_drs'>('forecast');
  const [msg, setMsg] = useState('');

  // Capacity Forecast
  const [forecasts, setForecasts] = useState<Awaited<ReturnType<typeof api.capacityForecast>>['forecasts']>([]);

  // Cost & Showback
  const [rateCPU, setRateCPU] = useState(5.0);
  const [rateRAM, setRateRAM] = useState(2.5);
  const [rateDisk, setRateDisk] = useState(0.15);
  const [showback, setShowback] = useState<Awaited<ReturnType<typeof api.showbackReport>> | null>(null);

  // Affinity rules
  const [rules, setRules] = useState<Awaited<ReturnType<typeof api.listAffinityRules>>['rules']>([]);
  const [ruleName, setRuleName] = useState('');
  const [ruleType, setRuleType] = useState<'host_affinity' | 'anti_affinity'>('anti_affinity');
  const [ruleHostId, setRuleHostId] = useState(snapshots[0]?.host.id || '');
  const [ruleInstances, setRuleInstances] = useState('');

  // Workload leases
  const [leases, setLeases] = useState<Awaited<ReturnType<typeof api.listWorkloadLeases>>['leases']>([]);
  const [leaseHostId, setLeaseHostId] = useState(snapshots[0]?.host.id || '');
  const [leaseInst, setLeaseInst] = useState('');
  const [leaseDays, setLeaseDays] = useState(14);
  const [leaseAction, setLeaseAction] = useState<'stop' | 'notify'>('stop');

  // DR Runbooks
  const [runbooks, setRunbooks] = useState<Awaited<ReturnType<typeof api.listDRRunbooks>>['runbooks']>([]);
  const [drName, setDrName] = useState('');
  const [drDesc, setDrDesc] = useState('');
  const [drHostId, setDrHostId] = useState(snapshots[0]?.host.id || '');
  const [drStepsRaw, setDrStepsRaw] = useState('default/db-primary:10\ndefault/app-web:5');

  // Webhooks
  const [webhooks, setWebhooks] = useState<Awaited<ReturnType<typeof api.listWebhooks>>['webhooks']>([]);
  const [whName, setWhName] = useState('');
  const [whURL, setWhURL] = useState('');
  const [whEvents, setWhEvents] = useState('*');
  const [whSecret, setWhSecret] = useState('');

  // Governance Policies
  const [blockLatest, setBlockLatest] = useState(false);
  const [allowedRegs, setAllowedRegs] = useState('');
  const [deniedImgs, setDeniedImgs] = useState('');
  const [namingRegex, setNamingRegex] = useState('');

  const hostNameById = new Map(snapshots.map((s) => [s.host.id, s.host.name]));

  const loadSection = async () => {
    try {
      if (subTab === 'forecast') {
        const res = await api.capacityForecast();
        setForecasts(res.forecasts || []);
      } else if (subTab === 'showback') {
        const res = await api.showbackReport({ rate_cpu: rateCPU, rate_ram: rateRAM, rate_disk: rateDisk });
        setShowback(res);
      } else if (subTab === 'affinity') {
        const res = await api.listAffinityRules();
        setRules(res.rules || []);
      } else if (subTab === 'leases') {
        const res = await api.listWorkloadLeases();
        setLeases(res.leases || []);
      } else if (subTab === 'dr') {
        const res = await api.listDRRunbooks();
        setRunbooks(res.runbooks || []);
      } else if (subTab === 'webhooks') {
        const res = await api.listWebhooks();
        setWebhooks(res.webhooks || []);
      } else if (subTab === 'policies') {
        const res = await api.getGovernancePolicies();
        if (res.policies) {
          setBlockLatest(res.policies.block_latest_tag);
          setAllowedRegs((res.policies.allowed_registries || []).join(', '));
          setDeniedImgs((res.policies.denied_images || []).join(', '));
          setNamingRegex(res.policies.naming_regex || '');
        }
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    setMsg('');
    loadSection();
  }, [subTab]);

  const exportShowbackCSV = () => {
    if (!showback) return;
    const header = 'Host,Project,Instance,vCPUs,RAM_GiB,Disk_GiB,Monthly_Cost_EUR\n';
    const rows = showback.workloads
      .map((w) => `${w.host_name},${w.project},${w.instance_name},${w.vcpus},${w.ram_gib},${w.disk_gib},${w.monthly_cost}`)
      .join('\n');
    const blob = new Blob([header + rows], { type: 'text/csv;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `incuscenter-showback-${new Date().toISOString().slice(0, 10)}.csv`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  };

  const leaseHostSnap = snapshots.find((s) => s.host.id === leaseHostId) || snapshots[0];

  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap gap-2 bg-white border border-slate-200 rounded-lg p-2.5">
        {[
          { id: 'forecast', label: 'Capacity Forecast', icon: TrendingUp },
          { id: 'showback', label: 'Cost & Showback', icon: DollarSign },
          { id: 'affinity', label: 'Affinity & Anti-Affinity', icon: GitBranch },
          { id: 'leases', label: 'Workload Leases', icon: Clock },
          { id: 'dr', label: 'DR Failover Runbooks', icon: LifeBuoy },
          { id: 'webhooks', label: 'Outbound Webhooks', icon: Webhook },
          { id: 'policies', label: 'Governance Policies', icon: ShieldCheck },
          { id: 'fleet_os', label: 'Host OS & Firewall Policies', icon: ShieldCheck },
          { id: 'ha_drs', label: 'HA, DRS, Storage & Code Capture', icon: LifeBuoy },
        ].map((t) => {
          const Icon = t.icon;
          return (
            <button
              key={t.id}
              onClick={() => setSubTab(t.id as typeof subTab)}
              className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-md font-semibold transition cursor-pointer ${
                subTab === t.id
                  ? 'bg-[#087363] text-white'
                  : 'bg-slate-50 text-slate-700 hover:bg-slate-100 border border-slate-200'
              }`}
            >
              <Icon className="w-3.5 h-3.5" /> {t.label}
            </button>
          );
        })}
      </div>

      {msg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {/* Capacity Forecast */}
      {subTab === 'forecast' && (
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-3 border-b border-slate-200 flex items-center justify-between">
            <div>
              <h3 className="text-sm font-bold text-slate-900">Memory Capacity Forecast (Days Until Full)</h3>
              <p className="text-slate-500">
                Linear regression over historical host telemetry samples to estimate days remaining before 95% memory saturation.
              </p>
            </div>
            <button
              onClick={loadSection}
              className="px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
            >
              Recalculate
            </button>
          </div>
          <table className="w-full">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-4 py-2">Host</th>
                <th className="text-left px-4 py-2">Current Memory</th>
                <th className="text-left px-4 py-2">Daily Growth Rate</th>
                <th className="text-left px-4 py-2">Estimated Days to 95%</th>
                <th className="text-left px-4 py-2">Samples Analyzed</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {forecasts.map((f) => (
                <tr key={f.host_id} className="hover:bg-slate-50">
                  <td className="px-4 py-2.5 font-semibold text-slate-900">{f.host_name}</td>
                  <td className="px-4 py-2.5 tabular-nums">{f.current_mem_pct.toFixed(1)}%</td>
                  <td className="px-4 py-2.5 tabular-nums">
                    {f.mem_daily_growth_pct > 0 ? `+${f.mem_daily_growth_pct}% / day` : `${f.mem_daily_growth_pct}% / day`}
                  </td>
                  <td className="px-4 py-2.5">
                    {f.mem_days_until_full !== null ? (
                      <span
                        className={`px-2 py-0.5 rounded font-bold tabular-nums ${
                          f.mem_days_until_full < 14
                            ? 'bg-red-100 text-red-800'
                            : f.mem_days_until_full < 45
                            ? 'bg-amber-100 text-amber-800'
                            : 'bg-emerald-100 text-emerald-800'
                        }`}
                      >
                        ~{f.mem_days_until_full} days
                      </span>
                    ) : (
                      <span className="text-emerald-700 font-semibold">Stable / No upward trend</span>
                    )}
                  </td>
                  <td className="px-4 py-2.5 text-slate-500 tabular-nums">{f.samples_analyzed}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {/* Cost & Showback */}
      {subTab === 'showback' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-end justify-between gap-3">
            <div className="flex flex-wrap items-end gap-3">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">EUR / vCPU / mo</label>
                <input
                  type="number"
                  step="0.5"
                  min={0}
                  value={rateCPU}
                  onChange={(e) => setRateCPU(Number(e.target.value))}
                  className="w-28 px-2.5 py-1.5 border border-slate-300 rounded tabular-nums"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">EUR / GiB RAM / mo</label>
                <input
                  type="number"
                  step="0.25"
                  min={0}
                  value={rateRAM}
                  onChange={(e) => setRateRAM(Number(e.target.value))}
                  className="w-28 px-2.5 py-1.5 border border-slate-300 rounded tabular-nums"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">EUR / GiB Disk / mo</label>
                <input
                  type="number"
                  step="0.05"
                  min={0}
                  value={rateDisk}
                  onChange={(e) => setRateDisk(Number(e.target.value))}
                  className="w-28 px-2.5 py-1.5 border border-slate-300 rounded tabular-nums"
                />
              </div>
              <button
                onClick={loadSection}
                className="px-3.5 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                Update Estimate
              </button>
            </div>
            <div className="flex items-center gap-3">
              {showback && (
                <div className="text-right">
                  <div className="text-[11px] text-slate-500">Estimated Fleet Total</div>
                  <div className="text-lg font-bold text-slate-900 tabular-nums">
                    {showback.currency} {showback.total_cost.toFixed(2)} / mo
                  </div>
                </div>
              )}
              <button
                onClick={exportShowbackCSV}
                disabled={!showback}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" /> Export CSV
              </button>
            </div>
          </div>

          {showback && (
            <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
              <table className="w-full">
                <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                  <tr>
                    <th className="text-left px-4 py-2">Host</th>
                    <th className="text-left px-4 py-2">Project</th>
                    <th className="text-left px-4 py-2">Instance</th>
                    <th className="text-right px-4 py-2">vCPUs</th>
                    <th className="text-right px-4 py-2">RAM (GiB)</th>
                    <th className="text-right px-4 py-2">Disk (GiB)</th>
                    <th className="text-right px-4 py-2">Monthly Cost</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {showback.workloads.map((w, i) => (
                    <tr key={`${w.host_name}-${w.project}-${w.instance_name}-${i}`} className="hover:bg-slate-50">
                      <td className="px-4 py-2 text-slate-700">{w.host_name}</td>
                      <td className="px-4 py-2 font-mono text-slate-500">{w.project}</td>
                      <td className="px-4 py-2 font-mono font-semibold text-slate-900">{w.instance_name}</td>
                      <td className="px-4 py-2 text-right tabular-nums">{w.vcpus}</td>
                      <td className="px-4 py-2 text-right tabular-nums">{w.ram_gib.toFixed(2)}</td>
                      <td className="px-4 py-2 text-right tabular-nums">{w.disk_gib.toFixed(1)}</td>
                      <td className="px-4 py-2 text-right font-bold text-slate-900 tabular-nums">
                        {showback.currency} {w.monthly_cost.toFixed(2)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* Affinity & Anti-Affinity */}
      {subTab === 'affinity' && (
        <div className="space-y-4">
          {canOperate && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                const instList = ruleInstances
                  .split(',')
                  .map((s) => s.trim())
                  .filter(Boolean);
                if (instList.length === 0) return;
                try {
                  await api.createAffinityRule({
                    name: ruleName.trim(),
                    rule_type: ruleType,
                    host_id: ruleType === 'host_affinity' ? ruleHostId : '',
                    instances: instList,
                  });
                  setRuleName('');
                  setRuleInstances('');
                  setMsg('Placement rule saved and evaluated against live fleet.');
                  loadSection();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create rule');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-5 gap-3 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Rule Name</label>
                <input
                  required
                  value={ruleName}
                  onChange={(e) => setRuleName(e.target.value)}
                  placeholder="Separate Primary & Standby DB"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Rule Type</label>
                <select
                  value={ruleType}
                  onChange={(e) => setRuleType(e.target.value as 'host_affinity' | 'anti_affinity')}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="anti_affinity">Anti-Affinity (Keep on different hosts)</option>
                  <option value="host_affinity">Host Affinity (Pin to specific host)</option>
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Target Host (Host Affinity)</label>
                <select
                  disabled={ruleType !== 'host_affinity'}
                  value={ruleHostId}
                  onChange={(e) => setRuleHostId(e.target.value)}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white disabled:opacity-40"
                >
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>
                      {s.host.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Instances (comma-separated)</label>
                <input
                  required
                  value={ruleInstances}
                  onChange={(e) => setRuleInstances(e.target.value)}
                  placeholder="db-01, db-02"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <button
                type="submit"
                className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" /> Add Rule
              </button>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg divide-y divide-slate-100">
            {rules.length === 0 ? (
              <div className="p-8 text-center text-slate-400">No affinity or anti-affinity rules configured yet.</div>
            ) : (
              rules.map((r) => (
                <div key={r.id} className="p-4 flex items-start justify-between gap-4">
                  <div className="space-y-1">
                    <div className="flex items-center gap-2">
                      <span className="font-bold text-slate-900">{r.name}</span>
                      <span className="px-2 py-0.5 rounded bg-slate-100 text-slate-700 uppercase text-[10px] font-semibold">
                        {r.rule_type === 'host_affinity'
                          ? `Pin to ${hostNameById.get(r.host_id) || r.host_id}`
                          : 'Separate Hosts'}
                      </span>
                      {r.compliant ? (
                        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-emerald-100 text-emerald-800 font-semibold">
                          <CheckCircle2 className="w-3 h-3" /> Compliant
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-red-100 text-red-800 font-semibold">
                          <AlertTriangle className="w-3 h-3" /> Violation
                        </span>
                      )}
                    </div>
                    <div className="font-mono text-slate-600">Instances: {r.instances.join(', ')}</div>
                    {r.violations && r.violations.length > 0 && (
                      <div className="text-red-700 font-medium">{r.violations.join(' · ')}</div>
                    )}
                  </div>
                  {canOperate && (
                    <button
                      onClick={async () => {
                        await api.deleteAffinityRule(r.id);
                        loadSection();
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
      )}

      {/* Workload Leases */}
      {subTab === 'leases' && (
        <div className="space-y-4">
          {canOperate && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.createWorkloadLease({
                    host_id: leaseHostId || snapshots[0]?.host.id,
                    project: 'default',
                    instance_name: leaseInst.trim(),
                    duration_days: leaseDays,
                    action_on_expiry: leaseAction,
                  });
                  setLeaseInst('');
                  setMsg('Workload lease set.');
                  loadSection();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create lease');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-5 gap-3 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Host</label>
                <select
                  value={leaseHostId}
                  onChange={(e) => setLeaseHostId(e.target.value)}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>
                      {s.host.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Instance</label>
                <select
                  required
                  value={leaseInst}
                  onChange={(e) => setLeaseInst(e.target.value)}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono"
                >
                  <option value="">Select instance...</option>
                  {(leaseHostSnap?.instances || []).map((i) => (
                    <option key={i.name} value={i.name}>
                      {i.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Lease Duration (days)</label>
                <input
                  type="number"
                  min={1}
                  max={365}
                  value={leaseDays}
                  onChange={(e) => setLeaseDays(Number(e.target.value))}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Action on Expiry</label>
                <select
                  value={leaseAction}
                  onChange={(e) => setLeaseAction(e.target.value as 'stop' | 'notify')}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="stop">Graceful Stop</option>
                  <option value="notify">Mark Expired Only</option>
                </select>
              </div>
              <button
                type="submit"
                className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                + Set Lease
              </button>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <div className="px-4 py-2.5 border-b border-slate-200 flex items-center justify-between">
              <span className="font-bold text-slate-800">Active &amp; Expired Workload Leases ({leases.length})</span>
              {isAdmin && (
                <button
                  onClick={async () => {
                    const res = await api.enforceExpiredLeases();
                    setMsg(`Enforced ${res.enforced} expired lease(s).`);
                    loadSection();
                  }}
                  className="px-3 py-1 rounded border border-amber-300 bg-amber-50 hover:bg-amber-100 text-amber-900 font-semibold cursor-pointer"
                >
                  Enforce Expired Now
                </button>
              )}
            </div>
            <table className="w-full">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-4 py-2">Instance</th>
                  <th className="text-left px-4 py-2">Owner</th>
                  <th className="text-left px-4 py-2">Expires At</th>
                  <th className="text-left px-4 py-2">Action</th>
                  <th className="text-left px-4 py-2">Status</th>
                  {canOperate && <th className="text-right px-4 py-2">Remove</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {leases.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-4 py-6 text-center text-slate-400">
                      No workload leases configured.
                    </td>
                  </tr>
                ) : (
                  leases.map((l) => (
                    <tr key={l.id}>
                      <td className="px-4 py-2 font-mono font-semibold text-slate-900">
                        {hostNameById.get(l.host_id) || l.host_id} / {l.instance_name}
                      </td>
                      <td className="px-4 py-2">{l.owner}</td>
                      <td className="px-4 py-2 font-mono">{new Date(l.expires_at).toLocaleString()}</td>
                      <td className="px-4 py-2 uppercase text-[10px] font-semibold">{l.action_on_expiry}</td>
                      <td className="px-4 py-2">
                        <span
                          className={`px-2 py-0.5 rounded text-[10px] font-bold uppercase ${
                            l.status === 'active' ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                          }`}
                        >
                          {l.status}
                        </span>
                      </td>
                      {canOperate && (
                        <td className="px-4 py-2 text-right">
                          <button
                            onClick={async () => {
                              await api.deleteWorkloadLease(l.id);
                              loadSection();
                            }}
                            className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5 inline" />
                          </button>
                        </td>
                      )}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* DR Failover Runbooks */}
      {subTab === 'dr' && (
        <div className="space-y-4">
          {canOperate && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                const steps = drStepsRaw
                  .split('\n')
                  .map((line) => line.trim())
                  .filter(Boolean)
                  .map((line) => {
                    const [projInst, delayStr] = line.split(':');
                    const [proj, inst] = projInst.includes('/') ? projInst.split('/', 2) : ['default', projInst];
                    return { project: proj.trim(), instance_name: inst.trim(), delay_sec: Number(delayStr) || 0 };
                  });
                if (steps.length === 0) return;
                try {
                  await api.createDRRunbook({
                    name: drName.trim(),
                    description: drDesc.trim(),
                    target_host_id: drHostId || snapshots[0]?.host.id,
                    steps,
                  });
                  setDrName('');
                  setDrDesc('');
                  setMsg('DR failover runbook saved.');
                  loadSection();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create runbook');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 space-y-3"
            >
              <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Runbook Name</label>
                  <input
                    required
                    value={drName}
                    onChange={(e) => setDrName(e.target.value)}
                    placeholder="Site A → Site B Failover"
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Target Failover Host</label>
                  <select
                    value={drHostId}
                    onChange={(e) => setDrHostId(e.target.value)}
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                  >
                    {snapshots.map((s) => (
                      <option key={s.host.id} value={s.host.id}>
                        {s.host.name}
                      </option>
                    ))}
                  </select>
                </div>
                <div>
                  <label className="block font-semibold text-slate-600 mb-1">Description</label>
                  <input
                    value={drDesc}
                    onChange={(e) => setDrDesc(e.target.value)}
                    placeholder="Ordered boot of replicated workloads"
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                </div>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">
                  Ordered Boot Steps (one per line: <code className="font-mono">project/instance:delay_sec</code>)
                </label>
                <textarea
                  rows={3}
                  value={drStepsRaw}
                  onChange={(e) => setDrStepsRaw(e.target.value)}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <button
                type="submit"
                className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                Save DR Runbook
              </button>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg divide-y divide-slate-100">
            {runbooks.length === 0 ? (
              <div className="p-8 text-center text-slate-400">No DR failover runbooks defined yet.</div>
            ) : (
              runbooks.map((rb) => (
                <div key={rb.id} className="p-4 flex items-center justify-between gap-4">
                  <div>
                    <div className="font-bold text-slate-900">
                      {rb.name}{' '}
                      <span className="font-normal text-slate-500">
                        → {hostNameById.get(rb.target_host_id) || rb.target_host_id}
                      </span>
                    </div>
                    {rb.description && <div className="text-slate-500">{rb.description}</div>}
                    <div className="font-mono text-[11px] text-slate-600 mt-1">
                      {rb.steps.map((s) => `${s.project}/${s.instance_name} (+${s.delay_sec}s)`).join(' → ')}
                    </div>
                    <div className="text-[11px] text-slate-400 mt-0.5">
                      Last run: {rb.last_run_at ? formatRelativeTime(rb.last_run_at) : 'Never'} ({rb.last_status})
                    </div>
                  </div>
                  {canOperate && (
                    <div className="flex items-center gap-2 shrink-0">
                      <button
                        onClick={async () => {
                          if (!window.confirm(`Execute DR Failover Runbook "${rb.name}"? This will start all listed workloads in order.`)) return;
                          await api.executeDRRunbook(rb.id);
                          setMsg(`DR Runbook "${rb.name}" triggered (see Recent Tasks).`);
                          onRefreshTasks();
                        }}
                        className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-red-600 hover:bg-red-700 text-white font-semibold cursor-pointer"
                      >
                        <Play className="w-3.5 h-3.5" /> Execute Failover
                      </button>
                      <button
                        onClick={async () => {
                          await api.deleteDRRunbook(rb.id);
                          loadSection();
                        }}
                        className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                      >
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

      {/* Outbound Webhooks */}
      {subTab === 'webhooks' && (
        <div className="space-y-4">
          {isAdmin && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.createWebhook({
                    name: whName.trim(),
                    url: whURL.trim(),
                    events: whEvents.trim() || '*',
                    secret: whSecret,
                  });
                  setWhName('');
                  setWhURL('');
                  setWhSecret('');
                  setMsg('Outbound webhook registered.');
                  loadSection();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create webhook');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-5 gap-3 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Name</label>
                <input
                  required
                  value={whName}
                  onChange={(e) => setWhName(e.target.value)}
                  placeholder="Slack / n8n / PagerDuty"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div className="md:col-span-2">
                <label className="block font-semibold text-slate-600 mb-1">Target URL</label>
                <input
                  required
                  value={whURL}
                  onChange={(e) => setWhURL(e.target.value)}
                  placeholder="https://hooks.example.com/incuscenter"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">HMAC Secret (optional)</label>
                <input
                  type="password"
                  value={whSecret}
                  onChange={(e) => setWhSecret(e.target.value)}
                  placeholder="X-IncusCenter-Signature"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <button
                type="submit"
                className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
              >
                + Add Webhook
              </button>
            </form>
          )}

          <div className="bg-white border border-slate-200 rounded-lg divide-y divide-slate-100">
            {webhooks.length === 0 ? (
              <div className="p-8 text-center text-slate-400">No outbound webhooks configured yet.</div>
            ) : (
              webhooks.map((w) => (
                <div key={w.id} className="p-4 flex items-center justify-between gap-4">
                  <div>
                    <div className="font-bold text-slate-900">
                      {w.name}{' '}
                      {w.has_secret && (
                        <span className="ml-1 px-1.5 py-0.5 rounded bg-teal-50 text-teal-800 text-[10px] font-semibold">
                          HMAC-SHA256
                        </span>
                      )}
                    </div>
                    <div className="font-mono text-slate-600">{w.url}</div>
                    <div className="text-[11px] text-slate-400">
                      Events: <span className="font-mono">{w.events}</span> · Last status: {w.last_status}
                      {w.last_fired_at ? ` (${formatRelativeTime(w.last_fired_at)})` : ''}
                    </div>
                  </div>
                  {isAdmin && (
                    <div className="flex items-center gap-2 shrink-0">
                      <button
                        onClick={async () => {
                          setMsg('');
                          try {
                            const res = await api.testWebhook(w.id);
                            setMsg(`Webhook "${w.name}" test delivered: ${res.status}`);
                            loadSection();
                          } catch (err) {
                            setMsg(err instanceof Error ? err.message : 'Webhook test failed');
                            loadSection();
                          }
                        }}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
                      >
                        <Send className="w-3 h-3" /> Send Test
                      </button>
                      <button
                        onClick={async () => {
                          await api.deleteWebhook(w.id);
                          loadSection();
                        }}
                        className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                      >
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

      {/* Governance Policies */}
      {subTab === 'fleet_os' && <FleetOSPoliciesPanel snapshots={snapshots} userRole={userRole} />}
      {subTab === 'ha_drs' && <OpsHAStorageDRSPanel snapshots={snapshots} userRole={userRole} onRefreshTasks={onRefreshTasks} />}

      {subTab === 'policies' && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            try {
              await api.saveGovernancePolicies({
                block_latest_tag: blockLatest,
                allowed_registries: allowedRegs
                  .split(',')
                  .map((s) => s.trim())
                  .filter(Boolean),
                denied_images: deniedImgs
                  .split(',')
                  .map((s) => s.trim())
                  .filter(Boolean),
                naming_regex: namingRegex.trim(),
              });
              setMsg('Governance & OCI image policies saved.');
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to save policies');
            }
          }}
          className="bg-white border border-slate-200 rounded-lg p-5 space-y-4"
        >
          <div>
            <h3 className="text-sm font-bold text-slate-900">OCI Image &amp; Workload Naming Governance</h3>
            <p className="text-slate-500">
              Enforce registry allowlists, block mutable <code className="font-mono">:latest</code> tags, and require consistent naming conventions.
            </p>
          </div>
          <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer">
            <input
              type="checkbox"
              disabled={!isAdmin}
              checked={blockLatest}
              onChange={(e) => setBlockLatest(e.target.checked)}
            />
            Block unpinned <code className="font-mono">:latest</code> OCI image tags
          </label>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">
                Allowed OCI Registries (comma-separated, empty = allow all)
              </label>
              <input
                disabled={!isAdmin}
                value={allowedRegs}
                onChange={(e) => setAllowedRegs(e.target.value)}
                placeholder="docker.io, ghcr.io, registry.internal.local"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">
                Denied Image Patterns (comma-separated)
              </label>
              <input
                disabled={!isAdmin}
                value={deniedImgs}
                onChange={(e) => setDeniedImgs(e.target.value)}
                placeholder="untrusted/*, crypto-miner"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">
              Workload Naming Regex Policy (optional, Go RE2 syntax)
            </label>
            <input
              disabled={!isAdmin}
              value={namingRegex}
              onChange={(e) => setNamingRegex(e.target.value)}
              placeholder="^(prod|stage|dev)-[a-z0-9-]+$"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
            />
          </div>
          {isAdmin && (
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save Governance Policies
            </button>
          )}
        </form>
      )}
    </div>
  );
};
