import React, { useEffect, useState } from 'react';
import {
  Cloud,
  Server,
  Package,
  Users,
  Shield,
  Moon,
  Sun,
  LogOut,
  Play,
  Square,
  RotateCw,
  Trash2,
  RefreshCw,
  Copy,
  Check,
  KeyRound,
  Receipt,
  Printer,
  AlertCircle,
  CheckCircle2,
  X,
} from 'lucide-react';
import { api } from '../api';
import type { User } from '../types';
import { TotpSettingsModal } from './TotpSettingsModal';

interface TenantSelfServicePortalProps {
  user: User;
  darkMode: boolean;
  onToggleDarkMode: () => void;
  onUserUpdated: (u: User) => void;
  onLogout: () => void;
}

export const TenantSelfServicePortal: React.FC<TenantSelfServicePortalProps> = ({
  user,
  darkMode,
  onToggleDarkMode,
  onUserUpdated,
  onLogout,
}) => {
  const isTenantAdmin = user.role === 'tenant_admin';
  const [tab, setTab] = useState<'workloads' | 'catalog' | 'team' | 'billing'>('workloads');
  const [totpOpen, setTotpOpen] = useState(false);
  const [banner, setBanner] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);
  const setMsg = (text: string, kind: 'success' | 'error' = 'success') =>
    setBanner(text ? { kind, text } : null);
  const [data, setData] = useState<Awaited<ReturnType<typeof api.tenantMe>> | null>(null);
  const [catalog, setCatalog] = useState<Awaited<ReturnType<typeof api.catalog>>['items']>([]);
  const [invoices, setInvoices] = useState<Awaited<ReturnType<typeof api.billingInvoices>>['invoices']>([]);
  const [usageTotal, setUsageTotal] = useState(0);
  const [currency, setCurrency] = useState('EUR');

  // Deploy modal state
  const [deployItem, setDeployItem] = useState<Awaited<ReturnType<typeof api.catalog>>['items'][number] | null>(null);
  const [deployName, setDeployName] = useState('');
  const [deployTargetIdx, setDeployTargetIdx] = useState(0);
  const [deployBusy, setDeployBusy] = useState(false);

  // Team & OIDC state (tenant_admin)
  const [team, setTeam] = useState<Awaited<ReturnType<typeof api.tenantTeam>> | null>(null);
  const [oidcProviders, setOidcProviders] = useState<Awaited<ReturnType<typeof api.tenantOIDC>>['providers']>([]);
  const [inviteEmail, setInviteEmail] = useState('');
  const [inviteRole, setInviteRole] = useState<'tenant_admin' | 'tenant_user'>('tenant_user');
  const [lastInviteUrl, setLastInviteUrl] = useState('');
  const [copiedInv, setCopiedInv] = useState(false);

  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcClientSecret, setOidcClientSecret] = useState('');

  const loadAll = async () => {
    try {
      const [me, cat] = await Promise.all([api.tenantMe(), api.catalog()]);
      setData(me);
      setCatalog(cat.items || []);
      if (isTenantAdmin) {
        const [tRes, oRes, iRes, uRes] = await Promise.all([
          api.tenantTeam(),
          api.tenantOIDC(),
          api.billingInvoices().catch(() => ({ invoices: [] })),
          api.billingUsage({ limit: 50 }).catch(() => ({ records: [], total_cents: 0, currency: 'EUR' })),
        ]);
        setTeam(tRes);
        setOidcProviders(oRes.providers || []);
        setInvoices(iRes.invoices || []);
        setUsageTotal(uRes.total_cents || 0);
        setCurrency(uRes.currency || 'EUR');
      }
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to load portal data', 'error');
    }
  };

  useEffect(() => {
    loadAll();
    const timer = setInterval(loadAll, 15000);
    return () => clearInterval(timer);
  }, []);

  useEffect(() => {
    if (!deployItem) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setDeployItem(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [deployItem]);

  const handleDeploy = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!deployItem || !data?.projects[deployTargetIdx]) return;
    setDeployBusy(true);
    setBanner(null);
    try {
      const target = data.projects[deployTargetIdx];
      await api.tenantDeploy({
        catalog_item_id: deployItem.id,
        host_id: target.host_id,
        project: target.project,
        name: deployName,
      });
      setMsg(`Deploying "${deployName}" from ${deployItem.name}...`, 'success');
      setDeployItem(null);
      setDeployName('');
      setTab('workloads');
      setTimeout(loadAll, 2000);
    } catch (err) {
      setDeployItem(null);
      setMsg(err instanceof Error ? err.message : 'Deployment failed', 'error');
    } finally {
      setDeployBusy(false);
    }
  };

  const quotaPct = (used: number, max: number) => Math.min(100, Math.round((used / Math.max(1, max)) * 100));

  return (
    <div className="min-h-screen flex flex-col bg-slate-100">
      <header className="h-12 bg-[#0f2433] text-white px-4 flex items-center justify-between border-b-2 border-teal-500">
        <div className="flex items-center gap-3">
          <Cloud className="w-5 h-5 text-teal-400" />
          <span className="font-bold text-sm">IncusCenter Cloud Portal</span>
          {data?.tenant && (
            <span className="px-2 py-0.5 text-[11px] bg-[#173347] border border-slate-600 rounded text-teal-300 font-semibold">
              {data.tenant.name}
            </span>
          )}
        </div>
        <div className="flex items-center gap-2.5 text-xs">
          <button
            onClick={onToggleDarkMode}
            className="p-1.5 rounded hover:bg-[#173347] text-slate-300 cursor-pointer"
            title="Toggle theme"
          >
            {darkMode ? <Sun className="w-3.5 h-3.5 text-amber-300" /> : <Moon className="w-3.5 h-3.5" />}
          </button>
          <button
            onClick={loadAll}
            className="p-1.5 rounded hover:bg-[#173347] text-slate-300 cursor-pointer"
            title="Refresh"
          >
            <RefreshCw className="w-3.5 h-3.5" />
          </button>
          <span className="font-semibold text-teal-300">{user.username}</span>
          <span className="px-1.5 py-0.5 text-[10px] uppercase rounded bg-[#173347] text-slate-300 border border-slate-600">
            {user.role.replace('_', ' ')}
          </span>
          <button
            onClick={() => setTotpOpen(true)}
            className={`px-1.5 py-0.5 text-[10px] rounded border flex items-center gap-1 cursor-pointer ${
              user.totp_enabled
                ? 'bg-emerald-900/50 text-emerald-300 border-emerald-600/60'
                : 'bg-[#173347] text-slate-300 border-slate-600'
            }`}
          >
            <Shield className="w-3 h-3" /> 2FA
          </button>
          <button onClick={onLogout} className="p-1.5 rounded hover:bg-[#173347] text-slate-300 cursor-pointer" title="Sign out">
            <LogOut className="w-3.5 h-3.5" />
          </button>
        </div>
      </header>

      <main className="max-w-6xl w-full mx-auto p-5 space-y-4 text-xs flex-1">
        {banner && (
          <div
            className={`p-3 rounded-lg border flex items-center justify-between gap-2 ${
              banner.kind === 'error'
                ? 'bg-red-50 border-red-200 text-red-800'
                : 'bg-emerald-50 border-emerald-200 text-emerald-900'
            }`}
          >
            <div className="flex items-center gap-2 font-medium">
              {banner.kind === 'error' ? <AlertCircle className="w-4 h-4 shrink-0" /> : <CheckCircle2 className="w-4 h-4 shrink-0" />}
              <span>{banner.text}</span>
            </div>
            <button onClick={() => setBanner(null)} className="p-0.5 hover:opacity-70 cursor-pointer">
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        )}

        {/* Quota Cards */}
        {data && (
          <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
            {[
              { label: 'Instances', used: data.usage.instances, max: data.quotas.max_instances, unit: '' },
              { label: 'vCPU', used: data.usage.vcpu, max: data.quotas.max_vcpu, unit: ' cores' },
              {
                label: 'Memory',
                used: Number((data.usage.memory_mb / 1024).toFixed(1)),
                max: Number((data.quotas.max_memory_mb / 1024).toFixed(1)),
                unit: ' GiB',
              },
              { label: 'Storage', used: data.usage.disk_gb, max: data.quotas.max_disk_gb, unit: ' GiB' },
            ].map((q) => {
              const pct = quotaPct(q.used, q.max);
              return (
                <div key={q.label} className="bg-white border border-slate-200 rounded-lg p-3.5">
                  <div className="text-[11px] font-semibold uppercase text-slate-500">{q.label} Quota</div>
                  <div className="text-lg font-bold text-slate-900 mt-0.5 tabular-nums">
                    {q.used} / {q.max}
                    <span className="text-xs font-normal text-slate-500">{q.unit}</span>
                  </div>
                  <div className="h-1.5 bg-slate-100 rounded-full overflow-hidden mt-2">
                    <div
                      className={`h-full ${pct >= 90 ? 'bg-red-500' : pct >= 75 ? 'bg-amber-500' : 'bg-teal-600'}`}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {/* Navigation Tabs */}
        <div className="flex items-center gap-2 border-b border-slate-200 pb-2">
          <button
            onClick={() => setTab('workloads')}
            className={`px-3 py-1.5 rounded-md font-semibold flex items-center gap-1.5 cursor-pointer ${
              tab === 'workloads' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-white'
            }`}
          >
            <Server className="w-3.5 h-3.5" /> My Workloads ({data?.instances.length || 0})
          </button>
          <button
            onClick={() => setTab('catalog')}
            className={`px-3 py-1.5 rounded-md font-semibold flex items-center gap-1.5 cursor-pointer ${
              tab === 'catalog' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-white'
            }`}
          >
            <Package className="w-3.5 h-3.5" /> Deploy from Catalog ({catalog.length})
          </button>
          {isTenantAdmin && (
            <>
              <button
                onClick={() => setTab('team')}
                className={`px-3 py-1.5 rounded-md font-semibold flex items-center gap-1.5 cursor-pointer ${
                  tab === 'team' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-white'
                }`}
              >
                <Users className="w-3.5 h-3.5" /> Team, Invitations &amp; SSO
              </button>
              <button
                onClick={() => setTab('billing')}
                className={`px-3 py-1.5 rounded-md font-semibold flex items-center gap-1.5 cursor-pointer ${
                  tab === 'billing' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-white'
                }`}
              >
                <Receipt className="w-3.5 h-3.5" /> Usage &amp; Invoices ({invoices.length})
              </button>
            </>
          )}
        </div>

        {/* Workloads Tab */}
        {tab === 'workloads' && (
          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600">
                <tr>
                  <th className="text-left px-4 py-2.5">Name</th>
                  <th className="text-left px-4 py-2.5">Project / Region</th>
                  <th className="text-left px-4 py-2.5">Type</th>
                  <th className="text-left px-4 py-2.5">Status</th>
                  <th className="text-left px-4 py-2.5">Resources</th>
                  <th className="text-left px-4 py-2.5">IP Address</th>
                  <th className="text-right px-4 py-2.5">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {(data?.instances || []).map((inst) => (
                  <tr key={`${inst.host_id}-${inst.project}-${inst.name}`}>
                    <td className="px-4 py-2.5 font-semibold text-slate-900">{inst.name}</td>
                    <td className="px-4 py-2.5 text-slate-600">
                      <span className="font-mono">{inst.project}</span> · {inst.host_region}
                    </td>
                    <td className="px-4 py-2.5 uppercase font-mono text-[11px]">{inst.workload_kind}</td>
                    <td className="px-4 py-2.5">
                      <span
                        className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                          inst.status === 'Running' ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                        }`}
                      >
                        {inst.status}
                      </span>
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-600">
                      {inst.vcpu} vCPU · {(inst.memory_mb / 1024).toFixed(1)}G · {inst.disk_gb}G
                    </td>
                    <td className="px-4 py-2.5 font-mono text-slate-600">{(inst.ip_addresses || []).join(', ') || '—'}</td>
                    <td className="px-4 py-2.5 text-right space-x-1">
                      {inst.status !== 'Running' ? (
                        <button
                          onClick={async () => {
                            await api.tenantInstanceState(inst.host_id, inst.project, inst.name, 'start');
                            setMsg(`Starting ${inst.name}...`);
                            setTimeout(loadAll, 1500);
                          }}
                          className="p-1 text-emerald-700 hover:bg-emerald-50 rounded cursor-pointer"
                          title="Start"
                        >
                          <Play className="w-3.5 h-3.5 inline" />
                        </button>
                      ) : (
                        <>
                          <button
                            onClick={async () => {
                              await api.tenantInstanceState(inst.host_id, inst.project, inst.name, 'stop');
                              setMsg(`Stopping ${inst.name}...`);
                              setTimeout(loadAll, 1500);
                            }}
                            className="p-1 text-amber-700 hover:bg-amber-50 rounded cursor-pointer"
                            title="Stop"
                          >
                            <Square className="w-3.5 h-3.5 inline" />
                          </button>
                          <button
                            onClick={async () => {
                              await api.tenantInstanceState(inst.host_id, inst.project, inst.name, 'restart');
                              setMsg(`Restarting ${inst.name}...`);
                              setTimeout(loadAll, 1500);
                            }}
                            className="p-1 text-teal-700 hover:bg-teal-50 rounded cursor-pointer"
                            title="Restart"
                          >
                            <RotateCw className="w-3.5 h-3.5 inline" />
                          </button>
                        </>
                      )}
                      <button
                        onClick={async () => {
                          const plans = catalog.filter((c) => c.enabled);
                          const planList = plans.map((p, idx) => `${idx + 1}. ${p.name} (${p.vcpu} vCPU, ${Math.round(p.memory_mb / 1024)} GiB RAM, ${p.disk_gb} GiB)`).join('\n');
                          const pick = window.prompt(
                            `Upgrade or downgrade "${inst.name}" online to a Service Catalog plan:\n\n${planList}\n\nEnter plan number (1-${plans.length}):`,
                            '1'
                          );
                          if (!pick) return;
                          const chosen = plans[Number(pick) - 1];
                          if (!chosen) {
                            setMsg('Invalid plan number selected.', 'error');
                            return;
                          }
                          try {
                            const res = await fetch(
                              `/api/v1/tenant/instances/${encodeURIComponent(inst.host_id)}/${encodeURIComponent(inst.name)}/resize?project=${encodeURIComponent(inst.project)}`,
                              {
                                method: 'POST',
                                credentials: 'include',
                                headers: { 'Content-Type': 'application/json' },
                                body: JSON.stringify({ catalog_item_id: chosen.id }),
                              }
                            );
                            const out = await res.json();
                            if (!res.ok) throw new Error(out.error || `HTTP ${res.status}`);
                            setMsg(`Resized "${inst.name}" to ${out.plan_name} (${out.vcpu} vCPU, ${out.memory_mb} MiB RAM; disk ${out.disk_note}).`, 'success');
                            setTimeout(loadAll, 1000);
                          } catch (e: any) {
                            setMsg(e.message || 'Plan resize failed', 'error');
                          }
                        }}
                        className="px-1.5 py-0.5 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-50 rounded cursor-pointer"
                        title="Upgrade or downgrade plan online"
                      >
                        Resize
                      </button>
                      <button
                        onClick={async () => {
                          if (!window.confirm(`Permanently delete ${inst.name}?`)) return;
                          await api.tenantDeleteInstance(inst.host_id, inst.project, inst.name);
                          setMsg(`Deleting ${inst.name}...`);
                          setTimeout(loadAll, 1500);
                        }}
                        className="p-1 text-red-600 hover:bg-red-50 rounded cursor-pointer"
                        title="Delete"
                      >
                        <Trash2 className="w-3.5 h-3.5 inline" />
                      </button>
                    </td>
                  </tr>
                ))}
                {(data?.instances || []).length === 0 && (
                  <tr>
                    <td colSpan={7} className="px-4 py-10 text-center text-slate-400">
                      No workloads deployed yet. Open <strong>Deploy from Catalog</strong> to launch your first VPS, container, or app.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}

        {/* Catalog Tab */}
        {tab === 'catalog' && (
          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-3">
            {catalog.map((c) => (
              <div key={c.id} className="bg-white border border-slate-200 rounded-lg p-4 flex flex-col justify-between">
                <div>
                  <span className="px-2 py-0.5 text-[10px] uppercase font-bold rounded bg-teal-50 text-teal-800 border border-teal-200">
                    {c.category} · {c.workload_type}
                  </span>
                  <div className="font-bold text-sm text-slate-900 mt-2">{c.name}</div>
                  <div className="text-slate-500 mt-0.5">{c.description}</div>
                  <div className="font-mono text-[11px] text-slate-600 mt-2">
                    {c.vcpu} vCPU · {(c.memory_mb / 1024).toFixed(1)} GiB RAM · {c.disk_gb} GiB Disk
                  </div>
                </div>
                <div className="pt-3 mt-3 border-t border-slate-100 flex items-center justify-between">
                  <span className="font-bold text-sm text-teal-700">€{(c.monthly_price_cents / 100).toFixed(2)}/mo</span>
                  <button
                    type="button"
                    disabled={!data?.projects.length}
                    onClick={() => {
                      setDeployItem(c);
                      setDeployName('');
                    }}
                    className="px-3 py-1.5 bg-[#087363] hover:bg-[#065d51] disabled:opacity-50 text-white font-semibold rounded cursor-pointer"
                  >
                    Deploy
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}

        {/* Team, Invitations & Per-Tenant OIDC Tab (tenant_admin only) */}
        {tab === 'team' && isTenantAdmin && (
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <div className="font-bold text-sm text-slate-800">Team Members &amp; Invitations</div>
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  const res = await api.createTenantInvitation(inviteEmail, inviteRole);
                  setLastInviteUrl(`${window.location.origin}${res.invite_url}`);
                  setInviteEmail('');
                  loadAll();
                }}
                className="flex gap-2"
              >
                <input
                  type="email"
                  required
                  value={inviteEmail}
                  onChange={(e) => setInviteEmail(e.target.value)}
                  placeholder="colleague@company.com"
                  className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded"
                />
                <select
                  value={inviteRole}
                  onChange={(e) => setInviteRole(e.target.value as 'tenant_admin' | 'tenant_user')}
                  className="px-2 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="tenant_user">User</option>
                  <option value="tenant_admin">Admin</option>
                </select>
                <button type="submit" className="px-3 py-1.5 bg-[#087363] text-white font-semibold rounded cursor-pointer">
                  Invite
                </button>
              </form>

              {lastInviteUrl && (
                <div className="p-2.5 bg-teal-50 border border-teal-200 rounded flex items-center justify-between gap-2">
                  <span className="font-mono text-[11px] truncate text-teal-900">{lastInviteUrl}</span>
                  <button
                    type="button"
                    onClick={() => {
                      navigator.clipboard.writeText(lastInviteUrl).catch(() => {});
                      setCopiedInv(true);
                      setTimeout(() => setCopiedInv(false), 2000);
                    }}
                    className="px-2 py-1 bg-white border border-teal-300 rounded flex items-center gap-1 shrink-0 cursor-pointer"
                  >
                    {copiedInv ? <Check className="w-3.5 h-3.5 text-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                    {copiedInv ? 'Copied' : 'Copy'}
                  </button>
                </div>
              )}

              <div className="divide-y divide-slate-100 border border-slate-200 rounded">
                {(team?.members || []).map((m) => (
                  <div key={m.id} className="px-3 py-2 flex items-center justify-between">
                    <div>
                      <span className="font-semibold text-slate-900">{m.username}</span>{' '}
                      <span className="text-slate-500">({m.email || m.display_name})</span>
                    </div>
                    <span className="px-2 py-0.5 text-[10px] uppercase font-semibold bg-slate-100 rounded">{m.role}</span>
                  </div>
                ))}
              </div>
            </div>

            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                <KeyRound className="w-4 h-4 text-teal-600" /> Per-Tenant OIDC SSO Providers
              </div>
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  await api.saveTenantOIDC({
                    name: oidcName,
                    issuer_url: oidcIssuer,
                    client_id: oidcClientId,
                    client_secret: oidcClientSecret || undefined,
                    default_role: 'tenant_user',
                    enabled: true,
                  });
                  setOidcName('');
                  setOidcIssuer('');
                  setOidcClientId('');
                  setOidcClientSecret('');
                  setMsg('Tenant OIDC provider saved.');
                  loadAll();
                }}
                className="space-y-2"
              >
                <div className="grid grid-cols-2 gap-2">
                  <input
                    type="text"
                    required
                    value={oidcName}
                    onChange={(e) => setOidcName(e.target.value)}
                    placeholder="Provider Name (e.g. Okta)"
                    className="px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                  <input
                    type="url"
                    required
                    value={oidcIssuer}
                    onChange={(e) => setOidcIssuer(e.target.value)}
                    placeholder="https://idp.company.com/..."
                    className="px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                  <input
                    type="text"
                    required
                    value={oidcClientId}
                    onChange={(e) => setOidcClientId(e.target.value)}
                    placeholder="Client ID"
                    className="px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                  <input
                    type="password"
                    value={oidcClientSecret}
                    onChange={(e) => setOidcClientSecret(e.target.value)}
                    placeholder="Client Secret"
                    className="px-2.5 py-1.5 border border-slate-300 rounded"
                  />
                </div>
                <button type="submit" className="px-3.5 py-1.5 bg-[#087363] text-white font-semibold rounded cursor-pointer">
                  Save OIDC Provider
                </button>
              </form>

              <div className="divide-y divide-slate-100 border border-slate-200 rounded">
                {oidcProviders.map((p) => (
                  <div key={p.id} className="px-3 py-2 flex items-center justify-between">
                    <div>
                      <div className="font-semibold text-slate-900">{p.name}</div>
                      <div className="text-[11px] text-slate-500 font-mono">{p.issuer_url}</div>
                    </div>
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteTenantOIDC(p.id);
                        loadAll();
                      }}
                      className="text-red-600 hover:underline cursor-pointer"
                    >
                      Remove
                    </button>
                  </div>
                ))}
                {oidcProviders.length === 0 && (
                  <div className="p-3 text-center text-slate-400">No tenant OIDC providers configured.</div>
                )}
              </div>
            </div>
          </div>
        )}
        {/* Billing & Invoices Tab (tenant_admin only) */}
        {tab === 'billing' && isTenantAdmin && (
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <div className="font-bold text-sm text-slate-900">
                Invoices &amp; Metered Usage ({(usageTotal / 100).toFixed(2)} {currency} accrued)
              </div>
              <a
                href="/api/v1/billing/usage.csv"
                className="px-2.5 py-1 border border-slate-300 rounded hover:bg-slate-50 font-semibold"
              >
                Export Usage CSV
              </a>
            </div>
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600">
                <tr>
                  <th className="text-left px-3 py-2">Invoice #</th>
                  <th className="text-left px-3 py-2">Period</th>
                  <th className="text-left px-3 py-2">Status</th>
                  <th className="text-right px-3 py-2">Total</th>
                  <th className="text-right px-3 py-2">PDF</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {invoices.map((inv) => (
                  <tr key={inv.id}>
                    <td className="px-3 py-2 font-mono font-semibold text-slate-900">{inv.invoice_number}</td>
                    <td className="px-3 py-2 font-mono text-slate-500">
                      {inv.period_start} → {inv.period_end}
                    </td>
                    <td className="px-3 py-2 uppercase text-[10px] font-semibold">{inv.status}</td>
                    <td className="px-3 py-2 text-right font-mono font-bold text-slate-900">
                      {(inv.total_cents / 100).toFixed(2)} {inv.currency}
                    </td>
                    <td className="px-3 py-2 text-right">
                      <a
                        href={`/api/v1/billing/invoices/${encodeURIComponent(inv.id)}/print`}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex items-center gap-1 px-2 py-1 border border-slate-300 rounded hover:bg-slate-50"
                      >
                        <Printer className="w-3.5 h-3.5" /> Print / PDF
                      </a>
                    </td>
                  </tr>
                ))}
                {invoices.length === 0 && (
                  <tr>
                    <td colSpan={5} className="px-3 py-6 text-center text-slate-400">
                      No invoices issued yet.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}
      </main>

      {/* Deploy Modal */}
      {deployItem && data && (
        <div
          className="fixed inset-0 z-50 bg-black/60 flex items-center justify-center p-4"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget && !deployBusy) setDeployItem(null);
          }}
        >
          <form onSubmit={handleDeploy} className="w-full max-w-md bg-white border border-slate-200 rounded-xl p-5 space-y-3 text-xs shadow-2xl">
            <div className="flex items-center justify-between">
              <div className="text-sm font-bold text-slate-900">Deploy: {deployItem.name}</div>
              <button type="button" onClick={() => setDeployItem(null)} className="p-1 text-slate-400 hover:text-slate-700 cursor-pointer">
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="text-slate-500">
              {deployItem.vcpu} vCPU · {(deployItem.memory_mb / 1024).toFixed(1)} GiB RAM · {deployItem.disk_gb} GiB Disk ·{' '}
              <strong className="text-teal-700">€{(deployItem.monthly_price_cents / 100).toFixed(2)}/mo</strong>
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Instance Name</label>
              <input
                type="text"
                required
                autoFocus
                value={deployName}
                onChange={(e) => setDeployName(e.target.value)}
                placeholder="web-01"
                className="w-full px-3 py-2 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-700 mb-1">Target Project</label>
              <select
                value={deployTargetIdx}
                onChange={(e) => setDeployTargetIdx(Number(e.target.value))}
                className="w-full px-3 py-2 border border-slate-300 rounded bg-white font-mono"
              >
                {data.projects.map((p, idx) => (
                  <option key={p.id} value={idx}>
                    {p.project}
                  </option>
                ))}
              </select>
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <button type="button" onClick={() => setDeployItem(null)} className="px-3 py-1.5 bg-slate-100 rounded cursor-pointer">
                Cancel
              </button>
              <button
                type="submit"
                disabled={deployBusy}
                className="px-4 py-1.5 bg-[#087363] text-white font-semibold rounded cursor-pointer"
              >
                {deployBusy ? 'Deploying...' : 'Launch Now'}
              </button>
            </div>
          </form>
        </div>
      )}

      {totpOpen && (
        <TotpSettingsModal
          username={user.username}
          onClose={() => setTotpOpen(false)}
          onStatusChanged={(enabled) => onUserUpdated({ ...user, totp_enabled: enabled })}
        />
      )}
    </div>
  );
};
