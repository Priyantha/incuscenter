import React, { useEffect, useState } from 'react';
import { Network, Activity, Box, Plus, Trash2, Play, ShieldCheck, RefreshCw, Download, ArrowUpCircle } from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

interface SDNVPC {
  id: string;
  name: string;
  host_id: string;
  project: string;
  ovn_network: string;
  ipv4_cidr: string;
  ipv6_cidr: string;
  isolation_mode: string;
  status: string;
  acl_count: number;
  peering_count: number;
}

interface SDNPeering {
  id: string;
  source_vpc_id: string;
  source_vpc_name: string;
  target_vpc_id: string;
  target_vpc_name: string;
  direction: string;
  allowed_cidrs: string[];
  action: string;
}

interface SDNACLRule {
  id: string;
  vpc_id: string;
  name: string;
  direction: string;
  priority: number;
  action: string;
  protocol: string;
  source_cidr: string;
  destination_cidr: string;
  port_range: string;
}

interface SDNPathResult {
  allowed: boolean;
  verdict: string;
  reason: string;
  hops: { stage: string; target: string; verdict: string; rule_id?: string; detail: string }[];
}

interface RightsizingRec {
  host_id: string;
  project: string;
  instance_name: string;
  workload_kind: string;
  action: string;
  confidence: string;
  sample_count: number;
  avg_cpu_pct: number;
  peak_cpu_pct: number;
  peak_mem_pct: number;
  avg_disk_iops: number;
  reclaimable_mem_mb: number;
  requires_approval: boolean;
  reason: string;
  expected_effect: string;
}

interface WhatIfRes {
  feasible: boolean;
  confidence: string;
  surviving_hosts: number;
  failed_hosts: number;
  cluster_mem_pct_before: number;
  cluster_mem_pct_after: number;
  daily_mem_growth_mb: number;
  days_until_90pct_memory: number | null;
  expected_effect: string;
  warnings: string[];
}

interface CorrelatedLog {
  ts: string;
  source: string;
  id: string;
  target: string;
  actor?: string;
  action: string;
  status: string;
  summary: string;
}

interface K8sCluster {
  id: string;
  name: string;
  host_id: string;
  project: string;
  distro: string;
  k8s_version: string;
  control_plane_count: number;
  worker_count: number;
  api_endpoint: string;
  status: string;
  status_message: string;
  nodes: { id: string; instance_name: string; role: string; k8s_version: string; ip_address: string; status: string }[];
}

interface SDNL7LB {
  id: string;
  name: string;
  vpc_id: string;
  hostname: string;
  listen_port: number;
  tls_enabled: boolean;
  path_prefix: string;
  health_path: string;
  status: string;
  healthy_count: number;
  total_backends: number;
  backends: { id: string; target_url: string; weight: number; healthy: boolean; last_status_code: number; last_error?: string }[];
}

interface K8sAddon {
  id: string;
  cluster_id: string;
  addon_name: string;
  category: string;
  status: string;
  status_message: string;
}

interface K8sAddonCatalogEntry {
  name: string;
  category: string;
  description: string;
}

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json', ...(opts?.headers || {}) },
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const V070CloudSuitePanel: React.FC<Props> = ({ snapshots, userRole, onRefreshTasks }) => {
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const [sub, setSub] = useState<'sdn' | 'ops' | 'k8s'>('sdn');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const defaultHost = snapshots[0]?.host.id || '';

  // SDN state
  const [vpcs, setVpcs] = useState<SDNVPC[]>([]);
  const [peerings, setPeerings] = useState<SDNPeering[]>([]);
  const [selectedVpc, setSelectedVpc] = useState('');
  const [acls, setAcls] = useState<SDNACLRule[]>([]);
  const [vpcForm, setVpcForm] = useState({ name: '', host_id: defaultHost, project: 'default', ipv4_cidr: '10.50.0.0/24', description: '' });
  const [peerForm, setPeerForm] = useState({ source_vpc_id: '', target_vpc_id: '', direction: 'bidirectional', action: 'allow', allowed_cidrs: '' });
  const [aclForm, setAclForm] = useState({ name: '', direction: 'ingress', priority: 100, action: 'drop', protocol: 'tcp', source_cidr: '0.0.0.0/0', destination_cidr: '0.0.0.0/0', port_range: '5432' });
  const [pathForm, setPathForm] = useState({ source_vpc_id: '', destination_vpc_id: '', source_ip: '10.50.0.5', destination_ip: '10.60.0.10', protocol: 'tcp', port: 443 });
  const [pathResult, setPathResult] = useState<SDNPathResult | null>(null);
  const [l7LBs, setL7LBs] = useState<SDNL7LB[]>([]);
  const [l7Form, setL7Form] = useState({ name: '', hostname: 'app.example.com', listen_port: 443, tls_enabled: true, path_prefix: '/', health_path: '/healthz', backend_address: 'http://10.50.0.10:8080' });
  const [l7Rendered, setL7Rendered] = useState('');

  // VCF Operations state
  const [rightsizing, setRightsizing] = useState<RightsizingRec[]>([]);
  const [reclaimableMB, setReclaimableMB] = useState(0);
  const [whatIfForm, setWhatIfForm] = useState({ add_workloads_count: 4, workload_vcpu: 2, workload_memory_mb: 2048, workload_disk_gb: 40, forecast_days: 30, simulate_failed_hosts: '' });
  const [whatIfRes, setWhatIfRes] = useState<WhatIfRes | null>(null);
  const [logs, setLogs] = useState<CorrelatedLog[]>([]);
  const [logTarget, setLogTarget] = useState('');

  // Managed Kubernetes state
  const [k8sClusters, setK8sClusters] = useState<K8sCluster[]>([]);
  const [k8sForm, setK8sForm] = useState({ name: '', host_id: defaultHost, project: 'default', distro: 'k3s', k8s_version: 'v1.31.4+k3s1', image_alias: '', control_plane_endpoint: '', control_plane_count: 1, worker_count: 2, vm_cpu: 2, vm_memory_mb: 2048, vm_disk_gb: 20 });
  const [kubeconfigPreview, setKubeconfigPreview] = useState('');
  const [addonCatalog, setAddonCatalog] = useState<K8sAddonCatalogEntry[]>([]);
  const [clusterAddons, setClusterAddons] = useState<Record<string, K8sAddon[]>>({});

  const loadSDN = async () => {
    try {
      const [v, p, lb] = await Promise.all([
        reqJSON<{ vpcs: SDNVPC[] }>('/api/v1/sdn/vpcs'),
        reqJSON<{ peerings: SDNPeering[] }>('/api/v1/sdn/vpcs/peerings'),
        reqJSON<{ load_balancers: SDNL7LB[] }>('/api/v1/sdn/l7-lb'),
      ]);
      setVpcs(v.vpcs || []);
      setPeerings(p.peerings || []);
      setL7LBs(lb.load_balancers || []);
      if (!selectedVpc && v.vpcs?.length) setSelectedVpc(v.vpcs[0].id);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load SDN');
    }
  };

  const loadACLs = async (vpcId: string) => {
    if (!vpcId) return;
    try {
      const r = await reqJSON<{ rules: SDNACLRule[] }>(`/api/v1/sdn/vpcs/${vpcId}/acls`);
      setAcls(r.rules || []);
    } catch {
      setAcls([]);
    }
  };

  const loadOps = async () => {
    try {
      const [rs, lg] = await Promise.all([
        reqJSON<{ recommendations: RightsizingRec[]; total_reclaimable_mb: number }>('/api/v1/ops/rightsizing?window_hours=168&min_samples=5'),
        reqJSON<{ entries: CorrelatedLog[] }>(`/api/v1/ops/logs/correlate?limit=40${logTarget ? `&target=${encodeURIComponent(logTarget)}` : ''}`),
      ]);
      setRightsizing(rs.recommendations || []);
      setReclaimableMB(rs.total_reclaimable_mb || 0);
      setLogs(lg.entries || []);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load VCF Operations');
    }
  };

  const loadK8s = async () => {
    try {
      const [r, cat] = await Promise.all([
        reqJSON<{ clusters: K8sCluster[] }>('/api/v1/k8s/clusters'),
        reqJSON<{ addons: K8sAddonCatalogEntry[] }>('/api/v1/k8s/addons/catalog'),
      ]);
      const list = r.clusters || [];
      setK8sClusters(list);
      setAddonCatalog(cat.addons || []);
      const addonMap: Record<string, K8sAddon[]> = {};
      await Promise.all(list.map(async (cl) => {
        try {
          const ar = await reqJSON<{ addons: K8sAddon[] }>(`/api/v1/k8s/clusters/${cl.id}/addons`);
          addonMap[cl.id] = ar.addons || [];
        } catch {
          addonMap[cl.id] = [];
        }
      }));
      setClusterAddons(addonMap);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load Kubernetes clusters');
    }
  };

  useEffect(() => {
    setErr('');
    if (sub === 'sdn') loadSDN();
    if (sub === 'ops') loadOps();
    if (sub === 'k8s') loadK8s();
  }, [sub]);

  useEffect(() => {
    if (selectedVpc) loadACLs(selectedVpc);
  }, [selectedVpc]);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-3">
        <div className="flex gap-2">
          <button onClick={() => setSub('sdn')} className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold cursor-pointer ${sub === 'sdn' ? 'bg-[#087363] text-white' : 'bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200'}`}>
            <Network className="w-3.5 h-3.5" /> SDN Tenant VPCs & Microsegmentation
          </button>
          <button onClick={() => setSub('ops')} className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold cursor-pointer ${sub === 'ops' ? 'bg-[#087363] text-white' : 'bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200'}`}>
            <Activity className="w-3.5 h-3.5" /> Rightsizing, What-If & Log Correlation
          </button>
          <button onClick={() => setSub('k8s')} className={`flex items-center gap-1.5 px-3 py-1.5 rounded text-xs font-semibold cursor-pointer ${sub === 'k8s' ? 'bg-[#087363] text-white' : 'bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200'}`}>
            <Box className="w-3.5 h-3.5" /> Managed Kubernetes (VKS)
          </button>
        </div>
        <button onClick={() => { if (sub === 'sdn') loadSDN(); if (sub === 'ops') loadOps(); if (sub === 'k8s') loadK8s(); }} className="flex items-center gap-1 px-2.5 py-1 rounded border border-slate-300 dark:border-slate-700 text-xs font-medium cursor-pointer">
          <RefreshCw className="w-3.5 h-3.5" /> Refresh
        </button>
      </div>

      {msg && <div className="text-xs bg-emerald-50 dark:bg-emerald-950/50 border border-emerald-200 dark:border-emerald-800 text-emerald-900 dark:text-emerald-200 px-3 py-2 rounded">{msg}</div>}
      {err && <div className="text-xs bg-red-50 dark:bg-red-950/50 border border-red-200 dark:border-red-800 text-red-900 dark:text-red-200 px-3 py-2 rounded">{err}</div>}

      {sub === 'sdn' && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Tenant VPCs (OVN Overlay & Isolation)</h3>
            {canOperate && (
              <div className="grid grid-cols-2 gap-2 text-xs">
                <input placeholder="VPC name (e.g. tenant-prod)" value={vpcForm.name} onChange={(e) => setVpcForm({ ...vpcForm, name: e.target.value })} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <select value={vpcForm.host_id} onChange={(e) => setVpcForm({ ...vpcForm, host_id: e.target.value })} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
                </select>
                <input placeholder="IPv4 CIDR (e.g. 10.50.0.0/24)" value={vpcForm.ipv4_cidr} onChange={(e) => setVpcForm({ ...vpcForm, ipv4_cidr: e.target.value })} className="px-2.5 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <button
                  onClick={async () => {
                    setErr(''); setMsg('');
                    try {
                      await reqJSON('/api/v1/sdn/vpcs', { method: 'POST', body: JSON.stringify(vpcForm) });
                      setVpcForm({ ...vpcForm, name: '' });
                      setMsg('Tenant VPC created with strict default-deny isolation.');
                      loadSDN();
                    } catch (e) { setErr(e instanceof Error ? e.message : 'Failed'); }
                  }}
                  className="flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Create VPC
                </button>
              </div>
            )}
            <div className="divide-y divide-slate-100 dark:divide-slate-800 text-xs">
              {vpcs.map((v) => (
                <div key={v.id} className={`py-2 flex items-center justify-between gap-2 cursor-pointer ${selectedVpc === v.id ? 'bg-teal-50/60 dark:bg-teal-950/30 -mx-2 px-2 rounded' : ''}`} onClick={() => setSelectedVpc(v.id)}>
                  <div>
                    <div className="font-semibold text-slate-900 dark:text-slate-100">{v.name} <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800">{v.isolation_mode}</span></div>
                    <div className="text-slate-500">{v.ipv4_cidr} · {v.ovn_network} · {v.acl_count} ACLs · {v.peering_count} peerings</div>
                  </div>
                  {canOperate && (
                    <button onClick={async (e) => { e.stopPropagation(); await reqJSON(`/api/v1/sdn/vpcs/${v.id}`, { method: 'DELETE' }); loadSDN(); }} className="p-1 text-red-600 hover:bg-red-50 rounded cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>
                  )}
                </div>
              ))}
              {vpcs.length === 0 && <div className="text-slate-400 py-2">No Tenant VPCs configured yet.</div>}
            </div>

            <div className="border-t border-slate-200 dark:border-slate-800 pt-3 space-y-2">
              <h4 className="text-xs font-bold text-slate-700 dark:text-slate-300">VPC Peerings ({peerings.length})</h4>
              {canOperate && vpcs.length >= 2 && (
                <div className="grid grid-cols-3 gap-2 text-xs">
                  <select value={peerForm.source_vpc_id} onChange={(e) => setPeerForm({ ...peerForm, source_vpc_id: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                    <option value="">Source VPC...</option>
                    {vpcs.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
                  </select>
                  <select value={peerForm.target_vpc_id} onChange={(e) => setPeerForm({ ...peerForm, target_vpc_id: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                    <option value="">Target VPC...</option>
                    {vpcs.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
                  </select>
                  <button
                    onClick={async () => {
                      setErr(''); setMsg('');
                      try {
                        await reqJSON('/api/v1/sdn/vpcs/peerings', {
                          method: 'POST',
                          body: JSON.stringify({ ...peerForm, allowed_cidrs: peerForm.allowed_cidrs ? peerForm.allowed_cidrs.split(',').map((s) => s.trim()) : [] }),
                        });
                        setMsg('VPC peering created.');
                        loadSDN();
                      } catch (e) { setErr(e instanceof Error ? e.message : 'Failed'); }
                    }}
                    className="px-2.5 py-1 rounded bg-slate-800 text-white font-semibold cursor-pointer"
                  >
                    Peer VPCs
                  </button>
                </div>
              )}
              {peerings.map((p) => (
                <div key={p.id} className="text-xs flex items-center justify-between py-1">
                  <span>{p.source_vpc_name} ↔ {p.target_vpc_name} ({p.direction}, {p.action})</span>
                  {canOperate && <button onClick={async () => { await reqJSON(`/api/v1/sdn/vpcs/peerings/${p.id}`, { method: 'DELETE' }); loadSDN(); }} className="text-red-600 cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>}
                </div>
              ))}
            </div>
          </div>

          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Microsegmentation ACLs & Path Reachability Verifier</h3>
              {selectedVpc && canOperate && (
                <button
                  onClick={async () => {
                    setErr(''); setMsg('');
                    try {
                      const r = await reqJSON<{ acl_name: string; ingress_count: number; egress_count: number }>(`/api/v1/sdn/vpcs/${selectedVpc}/acls/sync-ovn`, { method: 'POST' });
                      setMsg(`Synced ${r.ingress_count} ingress & ${r.egress_count} egress rules to Incus OVN ACL ${r.acl_name}.`);
                      loadSDN();
                    } catch (e) { setErr(e instanceof Error ? e.message : 'OVN ACL sync failed'); }
                  }}
                  className="px-2.5 py-1 rounded bg-teal-700 text-white text-[11px] font-semibold cursor-pointer"
                >
                  Sync ACLs to OVN
                </button>
              )}
            </div>
            {selectedVpc && canOperate && (
              <div className="grid grid-cols-3 gap-2 text-xs">
                <input placeholder="Rule name" value={aclForm.name} onChange={(e) => setAclForm({ ...aclForm, name: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <select value={aclForm.action} onChange={(e) => setAclForm({ ...aclForm, action: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="allow">allow</option><option value="drop">drop</option><option value="reject">reject</option>
                </select>
                <input placeholder="Port (e.g. 5432)" value={aclForm.port_range} onChange={(e) => setAclForm({ ...aclForm, port_range: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <button
                  onClick={async () => {
                    setErr('');
                    try {
                      await reqJSON(`/api/v1/sdn/vpcs/${selectedVpc}/acls`, { method: 'POST', body: JSON.stringify(aclForm) });
                      setAclForm({ ...aclForm, name: '' });
                      loadACLs(selectedVpc); loadSDN();
                    } catch (e) { setErr(e instanceof Error ? e.message : 'Failed'); }
                  }}
                  className="col-span-3 px-3 py-1.5 rounded bg-slate-800 text-white font-semibold cursor-pointer"
                >
                  Add ACL Rule to Selected VPC
                </button>
              </div>
            )}
            <div className="text-xs divide-y divide-slate-100 dark:divide-slate-800 max-h-36 overflow-y-auto">
              {acls.map((a) => (
                <div key={a.id} className="py-1.5 flex items-center justify-between">
                  <span>[{a.priority}] <strong>{a.name}</strong> {a.direction} {a.action.toUpperCase()} {a.protocol}/{a.port_range || 'any'}</span>
                  {canOperate && <button onClick={async () => { await reqJSON(`/api/v1/sdn/vpcs/${a.vpc_id}/acls/${a.id}`, { method: 'DELETE' }); loadACLs(a.vpc_id); loadSDN(); }} className="text-red-600 cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>}
                </div>
              ))}
            </div>

            <div className="border-t border-slate-200 dark:border-slate-800 pt-3 space-y-2">
              <h4 className="text-xs font-bold text-slate-700 dark:text-slate-300 flex items-center gap-1"><ShieldCheck className="w-3.5 h-3.5 text-teal-600" /> Verify Path Reachability</h4>
              <div className="grid grid-cols-2 gap-2 text-xs">
                <select value={pathForm.source_vpc_id} onChange={(e) => setPathForm({ ...pathForm, source_vpc_id: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="">Source VPC...</option>
                  {vpcs.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
                </select>
                <select value={pathForm.destination_vpc_id} onChange={(e) => setPathForm({ ...pathForm, destination_vpc_id: e.target.value })} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                  <option value="">Destination VPC...</option>
                  {vpcs.map((v) => <option key={v.id} value={v.id}>{v.name}</option>)}
                </select>
                <input value={pathForm.source_ip} onChange={(e) => setPathForm({ ...pathForm, source_ip: e.target.value })} placeholder="Source IP" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input value={pathForm.destination_ip} onChange={(e) => setPathForm({ ...pathForm, destination_ip: e.target.value })} placeholder="Dest IP" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input type="number" value={pathForm.port} onChange={(e) => setPathForm({ ...pathForm, port: Number(e.target.value) })} placeholder="Port" className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <button
                  onClick={async () => {
                    setErr('');
                    try {
                      const r = await reqJSON<SDNPathResult>('/api/v1/sdn/vpcs/verify-path', { method: 'POST', body: JSON.stringify(pathForm) });
                      setPathResult(r);
                    } catch (e) { setErr(e instanceof Error ? e.message : 'Path verification failed'); }
                  }}
                  className="flex items-center justify-center gap-1 px-3 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer"
                >
                  <Play className="w-3.5 h-3.5" /> Verify Path
                </button>
              </div>
              {pathResult && (
                <div className={`p-2.5 rounded text-xs border ${pathResult.allowed ? 'bg-emerald-50 dark:bg-emerald-950/40 border-emerald-200 dark:border-emerald-800' : 'bg-red-50 dark:bg-red-950/40 border-red-200 dark:border-red-800'}`}>
                  <div className="font-bold">{pathResult.allowed ? 'ALLOWED' : `BLOCKED (${pathResult.verdict.toUpperCase()})`} — {pathResult.reason}</div>
                  {pathResult.hops.map((h, i) => (
                    <div key={i} className="text-[11px] opacity-85 mt-0.5">• [{h.stage}] {h.target}: {h.verdict} — {h.detail}</div>
                  ))}
                </div>
              )}
            </div>
          </div>

          <div className="lg:col-span-2 bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">L7 Load Balancer Config Model (Active Health Probes & Caddy/Nginx Renderer)</h3>
            {canOperate && (
              <div className="grid grid-cols-2 md:grid-cols-6 gap-2 text-xs">
                <input placeholder="LB name" value={l7Form.name} onChange={(e) => setL7Form({ ...l7Form, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Host (app.example.com)" value={l7Form.hostname} onChange={(e) => setL7Form({ ...l7Form, hostname: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Path (/api)" value={l7Form.path_prefix} onChange={(e) => setL7Form({ ...l7Form, path_prefix: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Health (/healthz)" value={l7Form.health_path} onChange={(e) => setL7Form({ ...l7Form, health_path: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <input placeholder="Backend URL" value={l7Form.backend_address} onChange={(e) => setL7Form({ ...l7Form, backend_address: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <button
                  onClick={async () => {
                    setErr(''); setMsg('');
                    try {
                      await reqJSON('/api/v1/sdn/l7-lb', {
                        method: 'POST',
                        body: JSON.stringify({
                          name: l7Form.name,
                          vpc_id: selectedVpc,
                          hostname: l7Form.hostname,
                          listen_port: l7Form.listen_port,
                          tls_enabled: l7Form.tls_enabled,
                          path_prefix: l7Form.path_prefix,
                          health_path: l7Form.health_path,
                          backends: l7Form.backend_address ? [l7Form.backend_address] : [],
                        }),
                      });
                      setL7Form({ ...l7Form, name: '' });
                      setMsg('L7 Load Balancer created.');
                      loadSDN();
                    } catch (e) { setErr(e instanceof Error ? e.message : 'Failed to create L7 LB'); }
                  }}
                  className="flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" /> Create L7 LB
                </button>
              </div>
            )}
            <div className="divide-y divide-slate-100 dark:divide-slate-800 text-xs">
              {l7LBs.map((lb) => (
                <div key={lb.id} className="py-2 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <span className="font-bold text-slate-900 dark:text-slate-100">{lb.name}</span>
                    <span className="ml-2 text-slate-500">{lb.tls_enabled ? 'https' : 'http'}://{lb.hostname}:{lb.listen_port}{lb.path_prefix}</span>
                    <span className={`ml-2 px-1.5 py-0.5 rounded text-[10px] font-bold ${lb.healthy_count > 0 ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>
                      {lb.healthy_count}/{lb.total_backends} healthy
                    </span>
                  </div>
                  <div className="flex gap-1.5">
                    {canOperate && (
                      <button onClick={async () => { setErr(''); try { await reqJSON(`/api/v1/sdn/l7-lb/${lb.id}/probe`, { method: 'POST' }); setMsg(`Health probe completed for ${lb.name}.`); loadSDN(); } catch (e) { setErr(e instanceof Error ? e.message : 'Probe failed'); } }} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">Probe</button>
                    )}
                    <button onClick={async () => { setErr(''); try { const r = await reqJSON<{ config: string }>(`/api/v1/sdn/l7-lb/${lb.id}/render?format=caddy`); setL7Rendered(r.config); } catch (e) { setErr(e instanceof Error ? e.message : 'Render failed'); } }} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">Caddy</button>
                    <button onClick={async () => { setErr(''); try { const r = await reqJSON<{ config: string }>(`/api/v1/sdn/l7-lb/${lb.id}/render?format=nginx`); setL7Rendered(r.config); } catch (e) { setErr(e instanceof Error ? e.message : 'Render failed'); } }} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">Nginx</button>
                    {canOperate && (
                      <button onClick={async () => { await reqJSON(`/api/v1/sdn/l7-lb/${lb.id}`, { method: 'DELETE' }); loadSDN(); }} className="p-1 text-red-600 cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>
                    )}
                  </div>
                </div>
              ))}
              {l7LBs.length === 0 && <div className="text-slate-400 py-2">No L7 Load Balancers configured yet.</div>}
            </div>
            {l7Rendered && <pre className="p-3 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{l7Rendered}</pre>}
          </div>
        </div>
      )}

      {sub === 'ops' && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2">
              <div className="flex items-center justify-between">
                <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Per-VM Rightsizing & Reclamation</h3>
                <span className="text-xs font-semibold text-teal-700 dark:text-teal-300">Reclaimable: {reclaimableMB} MiB</span>
              </div>
              <div className="max-h-64 overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800 text-xs">
                {rightsizing.map((r) => (
                  <div key={`${r.host_id}-${r.project}-${r.instance_name}`} className="py-2">
                    <div className="flex items-center justify-between">
                      <span className="font-semibold">{r.instance_name} <span className="text-slate-400">({r.workload_kind})</span></span>
                      <span className={`px-1.5 py-0.5 rounded text-[10px] font-bold uppercase ${r.action === 'upsize' ? 'bg-red-100 text-red-800' : r.action === 'downsize' || r.action === 'reclaim_review' ? 'bg-amber-100 text-amber-800' : 'bg-slate-100 text-slate-700'}`}>
                        {r.action} · {r.confidence}
                      </span>
                    </div>
                    <div className="text-[11px] text-slate-500 mt-0.5">{r.reason} — {r.expected_effect}</div>
                  </div>
                ))}
                {rightsizing.length === 0 && <div className="text-slate-400 py-3">No instance telemetry samples in selected window.</div>}
              </div>
            </div>

            <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">What-If Capacity & Failure Simulator (vCPU + RAM + Disk)</h3>
              <div className="grid grid-cols-4 gap-2 text-xs">
                <label className="block">Add VMs<input type="number" value={whatIfForm.add_workloads_count} onChange={(e) => setWhatIfForm({ ...whatIfForm, add_workloads_count: Number(e.target.value) })} className="w-full mt-0.5 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" /></label>
                <label className="block">vCPU/VM<input type="number" value={whatIfForm.workload_vcpu} onChange={(e) => setWhatIfForm({ ...whatIfForm, workload_vcpu: Number(e.target.value) })} className="w-full mt-0.5 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" /></label>
                <label className="block">RAM/VM (MiB)<input type="number" value={whatIfForm.workload_memory_mb} onChange={(e) => setWhatIfForm({ ...whatIfForm, workload_memory_mb: Number(e.target.value) })} className="w-full mt-0.5 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" /></label>
                <label className="block">Forecast Days<input type="number" value={whatIfForm.forecast_days} onChange={(e) => setWhatIfForm({ ...whatIfForm, forecast_days: Number(e.target.value) })} className="w-full mt-0.5 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 bg-transparent" /></label>
              </div>
              <button
                onClick={async () => {
                  setErr('');
                  try {
                    const r = await reqJSON<WhatIfRes>('/api/v1/ops/whatif', {
                      method: 'POST',
                      body: JSON.stringify({ ...whatIfForm, simulate_failed_hosts: whatIfForm.simulate_failed_hosts ? whatIfForm.simulate_failed_hosts.split(',').map((s) => s.trim()) : [] }),
                    });
                    setWhatIfRes(r);
                  } catch (e) { setErr(e instanceof Error ? e.message : 'What-If failed'); }
                }}
                className="px-3 py-1.5 rounded bg-[#087363] text-white text-xs font-semibold cursor-pointer"
              >
                Run What-If Projection
              </button>
              {whatIfRes && (
                <div className={`p-2.5 rounded text-xs border ${whatIfRes.feasible ? 'bg-emerald-50 dark:bg-emerald-950/40 border-emerald-200 dark:border-emerald-800' : 'bg-red-50 dark:bg-red-950/40 border-red-200 dark:border-red-800'}`}>
                  <div className="font-bold">{whatIfRes.feasible ? 'FEASIBLE' : 'CAPACITY EXCEEDED'} (confidence: {whatIfRes.confidence})</div>
                  <div>{whatIfRes.expected_effect}</div>
                  {whatIfRes.days_until_90pct_memory !== null && <div>Estimated days until 90% RAM: <strong>{whatIfRes.days_until_90pct_memory}d</strong> ({whatIfRes.daily_mem_growth_mb} MiB/day)</div>}
                </div>
              )}
            </div>
          </div>

          <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-2">
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Correlated Audit, Task & Alert Timeline</h3>
              <div className="flex gap-2">
                <input placeholder="Filter target..." value={logTarget} onChange={(e) => setLogTarget(e.target.value)} className="px-2 py-1 text-xs rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
                <button onClick={loadOps} className="px-2.5 py-1 text-xs rounded bg-slate-800 text-white font-semibold cursor-pointer">Search</button>
              </div>
            </div>
            <div className="max-h-56 overflow-y-auto divide-y divide-slate-100 dark:divide-slate-800 text-xs">
              {logs.map((l) => (
                <div key={`${l.source}-${l.id}`} className="py-1.5 flex items-center justify-between gap-3">
                  <span><span className="px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 font-bold uppercase text-[10px] mr-1.5">{l.source}</span>{l.summary}</span>
                  <span className="text-[11px] text-slate-400 whitespace-nowrap">{l.ts}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {sub === 'k8s' && (
        <div className="bg-white dark:bg-slate-900 border border-slate-200 dark:border-slate-800 rounded-lg p-4 space-y-4">
          <h3 className="text-sm font-bold text-slate-900 dark:text-slate-100">Managed Kubernetes Clusters (k3s & Talos Linux on Incus VMs)</h3>
          {canOperate && (
            <div className="grid grid-cols-2 md:grid-cols-6 gap-2 text-xs">
              <input placeholder="Cluster name" value={k8sForm.name} onChange={(e) => setK8sForm({ ...k8sForm, name: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              <select value={k8sForm.host_id} onChange={(e) => setK8sForm({ ...k8sForm, host_id: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                {snapshots.map((s) => <option key={s.host.id} value={s.host.id}>{s.host.name}</option>)}
              </select>
              <select value={k8sForm.distro} onChange={(e) => setK8sForm({ ...k8sForm, distro: e.target.value, k8s_version: e.target.value === 'talos' ? 'v1.8.3' : 'v1.31.4+k3s1' })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent">
                <option value="k3s">k3s</option>
                <option value="talos">talos (immutable)</option>
              </select>
              <input value={k8sForm.k8s_version} onChange={(e) => setK8sForm({ ...k8sForm, k8s_version: e.target.value })} className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              {k8sForm.distro === 'talos' ? (
                <>
                  <input placeholder="Talos nocloud image alias" value={k8sForm.image_alias} onChange={(e) => setK8sForm({ ...k8sForm, image_alias: e.target.value })} className="px-2 py-1.5 rounded border border-amber-400 dark:border-amber-600 bg-transparent" />
                  <input placeholder="Fixed CP endpoint (IP/DNS)" value={k8sForm.control_plane_endpoint} onChange={(e) => setK8sForm({ ...k8sForm, control_plane_endpoint: e.target.value })} className="px-2 py-1.5 rounded border border-amber-400 dark:border-amber-600 bg-transparent" />
                </>
              ) : (
                <input type="number" min={0} max={20} value={k8sForm.worker_count} onChange={(e) => setK8sForm({ ...k8sForm, worker_count: Number(e.target.value) })} placeholder="Workers" className="px-2 py-1.5 rounded border border-slate-300 dark:border-slate-700 bg-transparent" />
              )}
              <button
                onClick={async () => {
                  setErr(''); setMsg('');
                  try {
                    await reqJSON('/api/v1/k8s/clusters', { method: 'POST', body: JSON.stringify(k8sForm) });
                    setK8sForm({ ...k8sForm, name: '' });
                    setMsg('Managed Kubernetes cluster provisioned.');
                    loadK8s(); onRefreshTasks();
                  } catch (e) { setErr(e instanceof Error ? e.message : 'Provision failed'); }
                }}
                className="flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer"
              >
                <Plus className="w-3.5 h-3.5" /> Provision
              </button>
            </div>
          )}

          <div className="divide-y divide-slate-100 dark:divide-slate-800 text-xs">
            {k8sClusters.map((c) => {
              const installed = clusterAddons[c.id] || [];
              return (
                <div key={c.id} className="py-3 space-y-2">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <span className="font-bold text-slate-900 dark:text-slate-100">{c.name}</span>
                      <span className="ml-2 px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-[10px] font-semibold">{c.distro} {c.k8s_version}</span>
                      <span className={`ml-1.5 px-1.5 py-0.5 rounded text-[10px] font-bold ${c.status === 'ready' ? 'bg-emerald-100 text-emerald-800' : 'bg-amber-100 text-amber-800'}`}>{c.status}</span>
                      <div className="text-slate-500 mt-0.5">{c.api_endpoint || 'pending endpoint'} · {c.control_plane_count} CP / {c.worker_count} workers · {c.status_message}</div>
                    </div>
                    {canOperate && (
                      <div className="flex gap-1.5">
                        <button onClick={async () => { setErr(''); try { await reqJSON(`/api/v1/k8s/clusters/${c.id}/scale`, { method: 'POST', body: JSON.stringify({ worker_count: c.worker_count + 1 }) }); loadK8s(); } catch (e) { setErr(e instanceof Error ? e.message : 'Scale failed'); } }} className="px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer">+1 Worker</button>
                        {c.distro === 'k3s' && (
                          <button onClick={async () => { const nv = prompt('Target Kubernetes version:', 'v1.32.1+k3s1'); if (!nv) return; setErr(''); try { await reqJSON(`/api/v1/k8s/clusters/${c.id}/upgrade`, { method: 'POST', body: JSON.stringify({ target_version: nv }) }); loadK8s(); } catch (e) { setErr(e instanceof Error ? e.message : 'Upgrade failed'); } }} className="flex items-center gap-1 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer"><ArrowUpCircle className="w-3.5 h-3.5" /> Upgrade</button>
                        )}
                        <button onClick={async () => { setErr(''); try { const r = await reqJSON<{ kubeconfig: string }>(`/api/v1/k8s/clusters/${c.id}/kubeconfig`); setKubeconfigPreview(r.kubeconfig); } catch (e) { setErr(e instanceof Error ? e.message : 'Kubeconfig failed'); } }} className="flex items-center gap-1 px-2 py-1 rounded border border-slate-300 dark:border-slate-700 cursor-pointer"><Download className="w-3.5 h-3.5" /> Kubeconfig</button>
                        <button onClick={async () => { if (!confirm(`Delete Kubernetes cluster ${c.name}?`)) return; await reqJSON(`/api/v1/k8s/clusters/${c.id}`, { method: 'DELETE' }); loadK8s(); }} className="p-1 text-red-600 cursor-pointer"><Trash2 className="w-3.5 h-3.5" /></button>
                      </div>
                    )}
                  </div>
                  {c.distro === 'k3s' && addonCatalog.length > 0 && (
                    <div className="flex flex-wrap items-center gap-1.5 pt-1">
                      <span className="text-[11px] font-semibold text-slate-500">CSI & Add-ons (upstream YAML apply):</span>
                      {addonCatalog.map((a) => {
                        const state = installed.find((x) => x.addon_name === a.name);
                        const active = state?.status === 'installed';
                        return (
                          <button
                            key={a.name}
                            disabled={!canOperate}
                            onClick={async () => {
                              setErr(''); setMsg('');
                              try {
                                if (active) {
                                  await reqJSON(`/api/v1/k8s/clusters/${c.id}/addons/${a.name}`, { method: 'DELETE' });
                                  setMsg(`Uninstalled ${a.name} from ${c.name}.`);
                                } else {
                                  await reqJSON(`/api/v1/k8s/clusters/${c.id}/addons`, { method: 'POST', body: JSON.stringify({ addon_name: a.name }) });
                                  setMsg(`Installed ${a.name} on ${c.name} via kubectl apply.`);
                                }
                                loadK8s();
                              } catch (e) { setErr(e instanceof Error ? e.message : 'Add-on action failed'); }
                            }}
                            className={`px-2 py-0.5 rounded text-[11px] border cursor-pointer ${active ? 'bg-teal-50 dark:bg-teal-950/40 border-teal-400 text-teal-800 dark:text-teal-200 font-semibold' : 'border-slate-300 dark:border-slate-700 text-slate-600 dark:text-slate-300'}`}
                            title={a.description}
                          >
                            {active ? '✓ ' : '+ '}{a.name}
                          </button>
                        );
                      })}
                    </div>
                  )}
                </div>
              );
            })}
            {k8sClusters.length === 0 && <div className="text-slate-400 py-2">No managed Kubernetes clusters provisioned yet.</div>}
          </div>

          {kubeconfigPreview && (
            <pre className="p-3 rounded bg-slate-950 text-emerald-300 text-[11px] overflow-x-auto">{kubeconfigPreview}</pre>
          )}
        </div>
      )}
    </div>
  );
};
