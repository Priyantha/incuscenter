import React, { useEffect, useState } from 'react';
import {
  Building2,
  Plus,
  Trash2,
  FolderGit2,
  UserPlus,
  Sliders,
  Package,
  RefreshCw,
  CheckCircle2,
  PauseCircle,
  AlertCircle,
  Edit3,
  X,
  KeyRound,
} from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import type { HostSnapshot, User } from '../types';
import { BillingPanel } from './BillingPanel';

interface TenantsAdminViewProps {
  snapshots: HostSnapshot[];
}

export const TenantsAdminView: React.FC<TenantsAdminViewProps> = ({ snapshots }) => {
  const [tab, setTab] = useState<'tenants' | 'catalog' | 'billing'>('tenants');
  const [banner, setBanner] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);

  // Tenants state
  const [tenants, setTenants] = useState<Awaited<ReturnType<typeof api.tenants>>['tenants']>([]);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [projects, setProjects] = useState<Awaited<ReturnType<typeof api.tenantProjects>>['projects']>([]);
  const [tenantUsers, setTenantUsers] = useState<User[]>([]);

  // Inline section feedback states
  const [projectSaving, setProjectSaving] = useState(false);
  const [projectStatus, setProjectStatus] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);
  const [quotaSaving, setQuotaSaving] = useState(false);
  const [quotaStatus, setQuotaStatus] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);
  const [userSaving, setUserSaving] = useState(false);
  const [userStatus, setUserStatus] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);

  // Create tenant form
  const [slug, setSlug] = useState('');
  const [name, setName] = useState('');
  const [contactEmail, setContactEmail] = useState('');

  // Bind / provision project form
  const [bindHostId, setBindHostId] = useState(snapshots[0]?.host.id || '');
  const [bindProject, setBindProject] = useState('');
  const [createIncusProj, setCreateIncusProj] = useState(true);

  // Create tenant user form
  const [tuUsername, setTuUsername] = useState('');
  const [tuDisplay, setTuDisplay] = useState('');
  const [tuEmail, setTuEmail] = useState('');
  const [tuPassword, setTuPassword] = useState('');
  const [tuRole, setTuRole] = useState<'tenant_admin' | 'tenant_user'>('tenant_admin');

  // Inline edit tenant user state
  const [editingUser, setEditingUser] = useState<{
    id: number;
    username: string;
    display_name: string;
    email: string;
    role: 'tenant_admin' | 'tenant_user';
    is_active: boolean;
    new_password: string;
  } | null>(null);

  // Quota editor
  const [quotaForm, setQuotaForm] = useState({
    max_instances: 10,
    max_vcpu: 16,
    max_memory_mb: 32768,
    max_disk_gb: 250,
    max_snapshots: 50,
    max_backups: 20,
    max_public_ips: 4,
    allow_vms: true,
    allow_containers: true,
    allow_oci: true,
    allow_ovn: false,
  });

  // Service catalog state
  const [catalog, setCatalog] = useState<Awaited<ReturnType<typeof api.catalog>>['items']>([]);
  const [catName, setCatName] = useState('');
  const [catCategory, setCatCategory] = useState<'iaas' | 'caas' | 'paas' | 'vps'>('vps');
  const [catDesc, setCatDesc] = useState('');
  const [catWorkload, setCatWorkload] = useState<'vm' | 'container' | 'oci' | 'compose'>('vm');
  const [catImage, setCatImage] = useState('images:ubuntu/24.04');
  const [catVcpu, setCatVcpu] = useState(2);
  const [catMem, setCatMem] = useState(4096);
  const [catDisk, setCatDisk] = useState(40);
  const [catMonthly, setCatMonthly] = useState(1200);
  const [catHourly, setCatHourly] = useState(2);

  const loadAll = async () => {
    try {
      const [tRes, cRes] = await Promise.all([api.tenants(), api.catalog()]);
      setTenants(tRes.tenants || []);
      setCatalog(cRes.items || []);
      if (!bindHostId && snapshots[0]?.host.id) {
        setBindHostId(snapshots[0].host.id);
      }
    } catch (err) {
      setBanner({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to load tenants' });
    }
  };

  const loadSelectedTenantDetails = async (tid: number) => {
    try {
      const [pRes, uRes] = await Promise.all([api.tenantProjects(tid), api.tenantUsers(tid)]);
      setProjects(pRes.projects || []);
      setTenantUsers(uRes.users || []);
    } catch {
      setProjects([]);
      setTenantUsers([]);
    }
  };

  useEffect(() => {
    loadAll();
  }, []);

  const selectedTenant = tenants.find((t) => t.id === selectedId) || null;

  useEffect(() => {
    setProjectStatus(null);
    setQuotaStatus(null);
    setUserStatus(null);
    setEditingUser(null);
    if (!selectedId) {
      setProjects([]);
      setTenantUsers([]);
      return;
    }
    const t = tenants.find((x) => x.id === selectedId);
    if (t?.quotas) {
      setQuotaForm({
        max_instances: t.quotas.max_instances,
        max_vcpu: t.quotas.max_vcpu,
        max_memory_mb: t.quotas.max_memory_mb,
        max_disk_gb: t.quotas.max_disk_gb,
        max_snapshots: t.quotas.max_snapshots,
        max_backups: t.quotas.max_backups,
        max_public_ips: t.quotas.max_public_ips,
        allow_vms: t.quotas.allow_vms,
        allow_containers: t.quotas.allow_containers,
        allow_oci: t.quotas.allow_oci,
        allow_ovn: t.quotas.allow_ovn,
      });
    }
    loadSelectedTenantDetails(selectedId);
  }, [selectedId, tenants]);

  const handleCreateTenant = async (e: React.FormEvent) => {
    e.preventDefault();
    setBanner(null);
    try {
      const res = await api.createTenant({ slug, name, contact_email: contactEmail });
      setSlug('');
      setName('');
      setContactEmail('');
      setBanner({ kind: 'success', text: `Tenant "${res.name}" has been created.` });
      await loadAll();
      setSelectedId(res.id);
    } catch (err) {
      setBanner({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to create tenant' });
    }
  };

  const handleBindProject = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setProjectSaving(true);
    setProjectStatus(null);
    try {
      const res = await api.bindTenantProject(selectedId, {
        host_id: bindHostId,
        incus_project: bindProject,
        create_incus_project: createIncusProj,
      });
      const projName = bindProject;
      setBindProject('');
      setProjectStatus({
        kind: 'success',
        text: res.provisioned
          ? `Project "${projName}" was created on Incus and bound to this tenant.`
          : `Existing project "${projName}" was bound to this tenant.`,
      });
      await loadAll();
      await loadSelectedTenantDetails(selectedId);
    } catch (err) {
      setProjectStatus({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to bind project' });
    } finally {
      setProjectSaving(false);
    }
  };

  const handleSaveQuotas = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setQuotaSaving(true);
    setQuotaStatus(null);
    try {
      await api.updateTenantQuotas(selectedId, quotaForm);
      setQuotaStatus({ kind: 'success', text: 'Quotas saved and enforced immediately.' });
      await loadAll();
    } catch (err) {
      setQuotaStatus({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to save quotas' });
    } finally {
      setQuotaSaving(false);
    }
  };

  const handleCreateTenantUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setUserSaving(true);
    setUserStatus(null);
    try {
      const roleLabel = tuRole === 'tenant_admin' ? 'Tenant Admin' : 'Tenant User';
      const createdName = tuUsername;
      await api.createTenantUser(selectedId, {
        username: tuUsername,
        display_name: tuDisplay || tuUsername,
        email: tuEmail,
        password: tuPassword,
        role: tuRole,
      });
      setTuUsername('');
      setTuDisplay('');
      setTuEmail('');
      setTuPassword('');
      setUserStatus({ kind: 'success', text: `Account "${createdName}" created with ${roleLabel} access.` });
      await loadAll();
      await loadSelectedTenantDetails(selectedId);
    } catch (err) {
      setUserStatus({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to create user account' });
    } finally {
      setUserSaving(false);
    }
  };

  const handleSaveEditedUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId || !editingUser) return;
    setUserSaving(true);
    setUserStatus(null);
    try {
      await api.updateTenantUser(selectedId, editingUser.id, {
        display_name: editingUser.display_name,
        email: editingUser.email,
        role: editingUser.role,
        is_active: editingUser.is_active,
        new_password: editingUser.new_password || undefined,
      });
      setUserStatus({
        kind: 'success',
        text: `Updated account "${editingUser.username}"${editingUser.new_password ? ' (password changed)' : ''}.`,
      });
      setEditingUser(null);
      await loadSelectedTenantDetails(selectedId);
    } catch (err) {
      setUserStatus({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to update account' });
    } finally {
      setUserSaving(false);
    }
  };

  const handleSaveCatalogItem = async (e: React.FormEvent) => {
    e.preventDefault();
    setBanner(null);
    try {
      await api.saveCatalogItem({
        name: catName,
        category: catCategory,
        description: catDesc,
        workload_type: catWorkload,
        image_source: catImage,
        vcpu: catVcpu,
        memory_mb: catMem,
        disk_gb: catDisk,
        monthly_price_cents: catMonthly,
        hourly_price_cents: catHourly,
        enabled: true,
      });
      setCatName('');
      setCatDesc('');
      setBanner({ kind: 'success', text: 'Service catalog plan saved.' });
      loadAll();
    } catch (err) {
      setBanner({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to save catalog plan' });
    }
  };

  return (
    <div className="space-y-4 text-xs">
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold text-slate-900 flex items-center gap-2">
            <Building2 className="w-5 h-5 text-teal-600" /> Multi-Tenancy &amp; Self-Service Catalog
          </h1>
          <p className="text-xs text-slate-500">
            Provision isolated customer tenants, bind or auto-create Incus projects, enforce resource quotas, and publish IaaS / VPS / CaaS / PaaS catalog plans.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setTab('tenants')}
            className={`px-3 py-1.5 font-semibold rounded-md cursor-pointer ${
              tab === 'tenants' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            Tenants &amp; Quotas ({tenants.length})
          </button>
          <button
            type="button"
            onClick={() => setTab('catalog')}
            className={`px-3 py-1.5 font-semibold rounded-md cursor-pointer ${
              tab === 'catalog' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            Service Catalog ({catalog.length})
          </button>
          <button
            type="button"
            onClick={() => setTab('billing')}
            className={`px-3 py-1.5 font-semibold rounded-md cursor-pointer ${
              tab === 'billing' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            Metering &amp; Billing
          </button>
          <button
            type="button"
            onClick={loadAll}
            className="px-2.5 py-1.5 border border-slate-300 rounded-md hover:bg-slate-50 flex items-center gap-1 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" /> Refresh
          </button>
        </div>
      </div>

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

      {tab === 'billing' ? (
        <BillingPanel tenants={tenants} />
      ) : tab === 'tenants' ? (
        <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
          {/* Left column: Create + List tenants */}
          <div className="space-y-4">
            <form onSubmit={handleCreateTenant} className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
              <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                <Plus className="w-4 h-4 text-teal-600" /> Create Customer Tenant
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Tenant Slug (unique identifier)</label>
                <input
                  type="text"
                  required
                  value={slug}
                  onChange={(e) => setSlug(e.target.value)}
                  placeholder="e.g. acme-corp"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Organization / Customer Name</label>
                <input
                  type="text"
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g. Acme Corp"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Contact Email (optional)</label>
                <input
                  type="email"
                  value={contactEmail}
                  onChange={(e) => setContactEmail(e.target.value)}
                  placeholder="ops@acme.com"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <button
                type="submit"
                className="w-full py-2 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded-md cursor-pointer"
              >
                Create Tenant
              </button>
            </form>

            <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
              <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 font-bold text-slate-800">
                Tenants ({tenants.length})
              </div>
              <div className="divide-y divide-slate-100">
                {tenants.map((t) => (
                  <div
                    key={t.id}
                    onClick={() => setSelectedId(t.id)}
                    className={`px-4 py-3 cursor-pointer flex items-center justify-between ${
                      selectedId === t.id ? 'bg-teal-50' : 'hover:bg-slate-50'
                    }`}
                  >
                    <div>
                      <div className="font-semibold text-slate-900 flex items-center gap-1.5">
                        {t.name}
                        <span className="font-mono text-[10px] text-slate-400">({t.slug})</span>
                      </div>
                      <div className="text-[11px] text-slate-500 mt-0.5">
                        {t.project_count} project(s) · {t.user_count} user(s) · {t.usage?.instances || 0}/{t.quotas?.max_instances || 10} instances
                      </div>
                    </div>
                    <span
                      className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                        t.status === 'active' ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-700'
                      }`}
                    >
                      {t.status}
                    </span>
                  </div>
                ))}
                {tenants.length === 0 && (
                  <div className="p-6 text-center text-slate-400">No customer tenants configured yet.</div>
                )}
              </div>
            </div>
          </div>

          {/* Right 2 columns: Selected tenant management */}
          <div className="lg:col-span-2 space-y-4">
            {!selectedTenant ? (
              <div className="bg-white border border-slate-200 rounded-lg p-10 text-center text-slate-500">
                Select a tenant on the left to manage Incus project bindings, quotas, and tenant user accounts.
              </div>
            ) : (
              <>
                {/* Header & Status Toggle */}
                <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="text-base font-bold text-slate-900">{selectedTenant.name}</div>
                    <div className="text-slate-500">
                      Slug: <span className="font-mono">{selectedTenant.slug}</span>
                      {selectedTenant.contact_email ? ` · ${selectedTenant.contact_email}` : ''}
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <button
                      type="button"
                      onClick={async () => {
                        const nextStatus = selectedTenant.status === 'active' ? 'suspended' : 'active';
                        await api.updateTenant(selectedTenant.id, {
                          name: selectedTenant.name,
                          status: nextStatus,
                          contact_email: selectedTenant.contact_email,
                          notes: selectedTenant.notes,
                        });
                        setBanner({ kind: 'success', text: `Tenant "${selectedTenant.name}" is now ${nextStatus}.` });
                        loadAll();
                      }}
                      className="px-3 py-1.5 border border-slate-300 rounded font-semibold flex items-center gap-1 cursor-pointer"
                    >
                      {selectedTenant.status === 'active' ? (
                        <>
                          <PauseCircle className="w-3.5 h-3.5 text-amber-600" /> Suspend
                        </>
                      ) : (
                        <>
                          <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600" /> Activate
                        </>
                      )}
                    </button>
                    <button
                      type="button"
                      onClick={async () => {
                        if (!window.confirm(`Delete tenant "${selectedTenant.name}" and all its tenant user accounts?`)) return;
                        await api.deleteTenant(selectedTenant.id);
                        setSelectedId(null);
                        setBanner({ kind: 'success', text: `Tenant "${selectedTenant.name}" deleted.` });
                        loadAll();
                      }}
                      className="px-3 py-1.5 bg-red-50 text-red-700 border border-red-200 rounded font-semibold flex items-center gap-1 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" /> Delete
                    </button>
                  </div>
                </div>

                {/* Incus Project Bindings (Auto-provision OR bind existing) */}
                <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
                  <div>
                    <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                      <FolderGit2 className="w-4 h-4 text-teal-600" /> Isolated Incus Projects ({projects.length})
                    </div>
                    <p className="text-[11px] text-slate-500 mt-0.5">
                      Bind an existing Incus project or automatically provision a new isolated project on a target host.
                    </p>
                  </div>
                  <form onSubmit={handleBindProject} className="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-end">
                    <div className="sm:col-span-4">
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Target Incus Host</label>
                      <select
                        value={bindHostId}
                        onChange={(e) => setBindHostId(e.target.value)}
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                      >
                        {snapshots.map((s) => (
                          <option key={s.host.id} value={s.host.id}>
                            {s.host.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div className="sm:col-span-4">
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Incus Project Name</label>
                      <input
                        type="text"
                        required
                        value={bindProject}
                        onChange={(e) => setBindProject(e.target.value)}
                        placeholder={`e.g. tenant-${selectedTenant.slug}`}
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                      />
                    </div>
                    <div className="sm:col-span-2 pb-1.5">
                      <label className="flex items-center gap-1.5 text-[11px] text-slate-700 cursor-pointer" title="Create this project on the Incus host automatically with tenant limits">
                        <input
                          type="checkbox"
                          checked={createIncusProj}
                          onChange={(e) => setCreateIncusProj(e.target.checked)}
                        />
                        Auto-create
                      </label>
                    </div>
                    <div className="sm:col-span-2">
                      <button
                        type="submit"
                        disabled={projectSaving}
                        className="w-full py-1.5 px-3 bg-[#087363] hover:bg-[#065d51] disabled:opacity-60 text-white font-semibold rounded cursor-pointer"
                      >
                        {projectSaving ? 'Working...' : createIncusProj ? 'Provision & Bind' : 'Bind Existing'}
                      </button>
                    </div>
                  </form>

                  {projectStatus && (
                    <div
                      className={`px-3 py-2 rounded border flex items-center gap-2 text-[11px] font-medium ${
                        projectStatus.kind === 'error'
                          ? 'bg-red-50 border-red-200 text-red-700'
                          : 'bg-emerald-50 border-emerald-200 text-emerald-800'
                      }`}
                    >
                      {projectStatus.kind === 'error' ? <AlertCircle className="w-3.5 h-3.5" /> : <CheckCircle2 className="w-3.5 h-3.5" />}
                      <span>{projectStatus.text}</span>
                    </div>
                  )}

                  <div className="divide-y divide-slate-100 border border-slate-200 rounded">
                    {projects.map((p) => (
                      <div key={p.id} className="px-3 py-2 flex items-center justify-between">
                        <div>
                          <span className="font-semibold text-slate-900">{p.host_name}</span>
                          <span className="mx-1.5 text-slate-400">/</span>
                          <span className="font-mono text-teal-800 font-semibold">{p.incus_project}</span>
                        </div>
                        <button
                          type="button"
                          onClick={async () => {
                            await api.unbindTenantProject(selectedTenant.id, p.id);
                            setProjectStatus({ kind: 'success', text: `Unbound project "${p.incus_project}".` });
                            await loadAll();
                            await loadSelectedTenantDetails(selectedTenant.id);
                          }}
                          className="text-red-600 hover:underline cursor-pointer"
                        >
                          Unbind
                        </button>
                      </div>
                    ))}
                    {projects.length === 0 && (
                      <div className="p-3 text-center text-slate-400">No Incus projects bound to this tenant yet.</div>
                    )}
                  </div>
                </div>

                {/* Resource Quotas */}
                <form onSubmit={handleSaveQuotas} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
                  <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                    <Sliders className="w-4 h-4 text-teal-600" /> Hard Resource Quotas
                  </div>
                  <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
                    {[
                      { key: 'max_instances', label: 'Max Instances' },
                      { key: 'max_vcpu', label: 'Max vCPU' },
                      { key: 'max_memory_mb', label: 'Max RAM (MiB)' },
                      { key: 'max_disk_gb', label: 'Max Disk (GiB)' },
                    ].map(({ key, label }) => (
                      <div key={key}>
                        <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">{label}</label>
                        <input
                          type="number"
                          min={1}
                          value={(quotaForm as Record<string, number | boolean>)[key] as number}
                          onChange={(e) => {
                            setQuotaStatus(null);
                            setQuotaForm((f) => ({ ...f, [key]: Number(e.target.value) }));
                          }}
                          className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
                        />
                      </div>
                    ))}
                  </div>
                  <div className="flex flex-wrap items-center gap-4 pt-1">
                    {[
                      { key: 'allow_vms', label: 'Allow VMs (IaaS/VPS)' },
                      { key: 'allow_containers', label: 'Allow Containers (CaaS)' },
                      { key: 'allow_oci', label: 'Allow OCI / Compose (PaaS)' },
                      { key: 'allow_ovn', label: 'Allow OVN Networks' },
                    ].map(({ key, label }) => (
                      <label key={key} className="flex items-center gap-1.5 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={Boolean((quotaForm as Record<string, number | boolean>)[key])}
                          onChange={(e) => {
                            setQuotaStatus(null);
                            setQuotaForm((f) => ({ ...f, [key]: e.target.checked }));
                          }}
                        />
                        {label}
                      </label>
                    ))}
                    <div className="ml-auto flex items-center gap-2.5">
                      {quotaStatus && (
                        <span
                          className={`inline-flex items-center gap-1 text-[11px] font-semibold ${
                            quotaStatus.kind === 'error' ? 'text-red-700' : 'text-emerald-700'
                          }`}
                        >
                          {quotaStatus.kind === 'error' ? (
                            <AlertCircle className="w-3.5 h-3.5" />
                          ) : (
                            <CheckCircle2 className="w-3.5 h-3.5" />
                          )}
                          {quotaStatus.text}
                        </span>
                      )}
                      <button
                        type="submit"
                        disabled={quotaSaving}
                        className="px-3.5 py-1.5 bg-[#087363] hover:bg-[#065d51] disabled:opacity-60 text-white font-semibold rounded cursor-pointer"
                      >
                        {quotaSaving ? 'Saving...' : 'Save Quotas'}
                      </button>
                    </div>
                  </div>
                </form>

                {/* Tenant Users Management (Create + List + Edit / Password Reset / Delete) */}
                <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
                  <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                    <UserPlus className="w-4 h-4 text-teal-600" /> Tenant User Accounts ({tenantUsers.length})
                  </div>

                  <form onSubmit={handleCreateTenantUser} autoComplete="off" className="grid grid-cols-1 sm:grid-cols-6 gap-2 items-end">
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Username</label>
                      <input
                        type="text"
                        required
                        autoComplete="off"
                        value={tuUsername}
                        onChange={(e) => setTuUsername(e.target.value)}
                        placeholder="e.g. alice"
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Display Name</label>
                      <input
                        type="text"
                        autoComplete="off"
                        value={tuDisplay}
                        onChange={(e) => setTuDisplay(e.target.value)}
                        placeholder="Alice Smith"
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Email</label>
                      <input
                        type="email"
                        autoComplete="off"
                        value={tuEmail}
                        onChange={(e) => setTuEmail(e.target.value)}
                        placeholder="alice@acme.com"
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Password (min 8)</label>
                      <input
                        type="password"
                        required
                        minLength={8}
                        autoComplete="new-password"
                        value={tuPassword}
                        onChange={(e) => setTuPassword(e.target.value)}
                        placeholder="••••••••"
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                      />
                    </div>
                    <div>
                      <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Tenant Role</label>
                      <select
                        value={tuRole}
                        onChange={(e) => setTuRole(e.target.value as 'tenant_admin' | 'tenant_user')}
                        className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                      >
                        <option value="tenant_admin">Tenant Admin</option>
                        <option value="tenant_user">Tenant User</option>
                      </select>
                    </div>
                    <div>
                      <button
                        type="submit"
                        disabled={userSaving}
                        className="w-full py-1.5 px-3 bg-[#087363] hover:bg-[#065d51] disabled:opacity-60 text-white font-semibold rounded cursor-pointer"
                      >
                        {userSaving ? 'Creating...' : 'Create User'}
                      </button>
                    </div>
                  </form>

                  {userStatus && (
                    <div
                      className={`px-3 py-2 rounded border flex items-center gap-2 text-[11px] font-medium ${
                        userStatus.kind === 'error'
                          ? 'bg-red-50 border-red-200 text-red-700'
                          : 'bg-emerald-50 border-emerald-200 text-emerald-800'
                      }`}
                    >
                      {userStatus.kind === 'error' ? <AlertCircle className="w-3.5 h-3.5" /> : <CheckCircle2 className="w-3.5 h-3.5" />}
                      <span>{userStatus.text}</span>
                    </div>
                  )}

                  {editingUser && (
                    <form
                      onSubmit={handleSaveEditedUser}
                      className="p-3 bg-slate-50 border border-teal-200 rounded-lg space-y-2.5"
                    >
                      <div className="flex items-center justify-between">
                        <span className="font-bold text-slate-800 flex items-center gap-1.5">
                          <KeyRound className="w-3.5 h-3.5 text-teal-600" /> Edit Account: {editingUser.username}
                        </span>
                        <button type="button" onClick={() => setEditingUser(null)} className="text-slate-400 hover:text-slate-700 cursor-pointer">
                          <X className="w-4 h-4" />
                        </button>
                      </div>
                      <div className="grid grid-cols-1 sm:grid-cols-4 gap-2">
                        <div>
                          <label className="block text-[10px] font-semibold text-slate-600 mb-0.5">Display Name</label>
                          <input
                            type="text"
                            value={editingUser.display_name}
                            onChange={(e) => setEditingUser({ ...editingUser, display_name: e.target.value })}
                            className="w-full px-2 py-1 border border-slate-300 rounded bg-white"
                          />
                        </div>
                        <div>
                          <label className="block text-[10px] font-semibold text-slate-600 mb-0.5">Email</label>
                          <input
                            type="email"
                            value={editingUser.email}
                            onChange={(e) => setEditingUser({ ...editingUser, email: e.target.value })}
                            className="w-full px-2 py-1 border border-slate-300 rounded bg-white"
                          />
                        </div>
                        <div>
                          <label className="block text-[10px] font-semibold text-slate-600 mb-0.5">Role</label>
                          <select
                            value={editingUser.role}
                            onChange={(e) => setEditingUser({ ...editingUser, role: e.target.value as 'tenant_admin' | 'tenant_user' })}
                            className="w-full px-2 py-1 border border-slate-300 rounded bg-white"
                          >
                            <option value="tenant_admin">Tenant Admin</option>
                            <option value="tenant_user">Tenant User</option>
                          </select>
                        </div>
                        <div>
                          <label className="block text-[10px] font-semibold text-slate-600 mb-0.5">New Password (leave blank to keep)</label>
                          <input
                            type="password"
                            minLength={8}
                            autoComplete="new-password"
                            value={editingUser.new_password}
                            onChange={(e) => setEditingUser({ ...editingUser, new_password: e.target.value })}
                            placeholder="Optional new password"
                            className="w-full px-2 py-1 border border-slate-300 rounded bg-white"
                          />
                        </div>
                      </div>
                      <div className="flex items-center justify-between pt-1">
                        <label className="flex items-center gap-1.5 cursor-pointer">
                          <input
                            type="checkbox"
                            checked={editingUser.is_active}
                            onChange={(e) => setEditingUser({ ...editingUser, is_active: e.target.checked })}
                          />
                          Account Active
                        </label>
                        <div className="flex gap-2">
                          <button type="button" onClick={() => setEditingUser(null)} className="px-3 py-1 bg-slate-200 rounded cursor-pointer">
                            Cancel
                          </button>
                          <button type="submit" disabled={userSaving} className="px-3 py-1 bg-[#087363] text-white font-semibold rounded cursor-pointer">
                            Save Changes
                          </button>
                        </div>
                      </div>
                    </form>
                  )}

                  <div className="border border-slate-200 rounded overflow-hidden">
                    <table className="w-full text-xs">
                      <thead className="bg-slate-50 text-slate-600">
                        <tr>
                          <th className="text-left px-3 py-2">Account</th>
                          <th className="text-left px-3 py-2">Role</th>
                          <th className="text-left px-3 py-2">Status</th>
                          <th className="text-left px-3 py-2">2FA</th>
                          <th className="text-left px-3 py-2">Last Login</th>
                          <th className="text-right px-3 py-2">Actions</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-slate-100">
                        {tenantUsers.map((u) => (
                          <tr key={u.id}>
                            <td className="px-3 py-2">
                              <div className="font-semibold text-slate-900">
                                {u.username} <span className="font-normal text-slate-500">({u.display_name})</span>
                              </div>
                              {u.email && <div className="text-[10px] text-slate-400">{u.email}</div>}
                            </td>
                            <td className="px-3 py-2">
                              <span className="px-2 py-0.5 rounded bg-teal-50 text-teal-800 border border-teal-200 font-semibold text-[10px]">
                                {u.role === 'tenant_admin' ? 'Tenant Admin' : 'Tenant User'}
                              </span>
                            </td>
                            <td className="px-3 py-2">
                              <span
                                className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                                  u.is_active ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-700'
                                }`}
                              >
                                {u.is_active ? 'Active' : 'Disabled'}
                              </span>
                            </td>
                            <td className="px-3 py-2">
                              {u.totp_enabled ? (
                                <button
                                  type="button"
                                  onClick={async () => {
                                    if (!window.confirm(`Reset 2FA for ${u.username}?`)) return;
                                    await api.adminResetUserTotp(u.id);
                                    setUserStatus({ kind: 'success', text: `2FA reset for "${u.username}".` });
                                    loadSelectedTenantDetails(selectedTenant.id);
                                  }}
                                  className="text-[10px] text-amber-700 hover:underline cursor-pointer"
                                >
                                  Enabled (Reset)
                                </button>
                              ) : (
                                <span className="text-slate-400 text-[10px]">Off</span>
                              )}
                            </td>
                            <td className="px-3 py-2 text-slate-500">{formatRelativeTime(u.last_login_at)}</td>
                            <td className="px-3 py-2 text-right space-x-2">
                              <button
                                type="button"
                                onClick={() =>
                                  setEditingUser({
                                    id: u.id,
                                    username: u.username,
                                    display_name: u.display_name,
                                    email: u.email || '',
                                    role: u.role === 'tenant_admin' ? 'tenant_admin' : 'tenant_user',
                                    is_active: u.is_active,
                                    new_password: '',
                                  })
                                }
                                className="text-teal-700 hover:underline inline-flex items-center gap-0.5 cursor-pointer"
                                title="Edit user or reset password"
                              >
                                <Edit3 className="w-3 h-3" /> Edit
                              </button>
                              <button
                                type="button"
                                onClick={async () => {
                                  if (!window.confirm(`Permanently delete user "${u.username}"?`)) return;
                                  await api.deleteTenantUser(selectedTenant.id, u.id);
                                  setUserStatus({ kind: 'success', text: `Deleted account "${u.username}".` });
                                  await loadAll();
                                  await loadSelectedTenantDetails(selectedTenant.id);
                                }}
                                className="text-red-600 hover:underline inline-flex items-center gap-0.5 cursor-pointer"
                                title="Delete user"
                              >
                                <Trash2 className="w-3 h-3" /> Delete
                              </button>
                            </td>
                          </tr>
                        ))}
                        {tenantUsers.length === 0 && (
                          <tr>
                            <td colSpan={6} className="px-3 py-4 text-center text-slate-400">
                              No user accounts assigned to this tenant yet.
                            </td>
                          </tr>
                        )}
                      </tbody>
                    </table>
                  </div>
                </div>
              </>
            )}
          </div>
        </div>
      ) : (
        /* Service Catalog Tab */
        <div className="space-y-4">
          <form onSubmit={handleSaveCatalogItem} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
              <Package className="w-4 h-4 text-teal-600" /> Add Service Catalog Plan (IaaS / VPS / CaaS / PaaS)
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-4 gap-2">
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Plan Name</label>
                <input
                  type="text"
                  required
                  value={catName}
                  onChange={(e) => setCatName(e.target.value)}
                  placeholder="e.g. VPS Large"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Category</label>
                <select
                  value={catCategory}
                  onChange={(e) => setCatCategory(e.target.value as 'iaas' | 'caas' | 'paas' | 'vps')}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="vps">VPS</option>
                  <option value="iaas">IaaS</option>
                  <option value="caas">CaaS</option>
                  <option value="paas">PaaS</option>
                </select>
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Workload Type</label>
                <select
                  value={catWorkload}
                  onChange={(e) => setCatWorkload(e.target.value as 'vm' | 'container' | 'oci' | 'compose')}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                >
                  <option value="vm">Virtual Machine (KVM)</option>
                  <option value="container">System Container (LXC)</option>
                  <option value="oci">OCI App Container</option>
                </select>
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Image Source</label>
                <input
                  type="text"
                  required
                  value={catImage}
                  onChange={(e) => setCatImage(e.target.value)}
                  placeholder="images:ubuntu/24.04"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
            <div className="grid grid-cols-2 sm:grid-cols-6 gap-2">
              <div className="col-span-2">
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Description</label>
                <input
                  type="text"
                  value={catDesc}
                  onChange={(e) => setCatDesc(e.target.value)}
                  placeholder="Short description"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">vCPU</label>
                <input
                  type="number"
                  min={1}
                  value={catVcpu}
                  onChange={(e) => setCatVcpu(Number(e.target.value))}
                  className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">RAM (MiB)</label>
                <input
                  type="number"
                  min={256}
                  step={256}
                  value={catMem}
                  onChange={(e) => setCatMem(Number(e.target.value))}
                  className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Disk (GiB)</label>
                <input
                  type="number"
                  min={5}
                  value={catDisk}
                  onChange={(e) => setCatDisk(Number(e.target.value))}
                  className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Monthly Price (¢)</label>
                <input
                  type="number"
                  min={0}
                  value={catMonthly}
                  onChange={(e) => {
                    const m = Number(e.target.value);
                    setCatMonthly(m);
                    setCatHourly(Math.max(1, Math.round(m / 730)));
                  }}
                  className="w-full px-2 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
            <button
              type="submit"
              className="px-4 py-1.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
            >
              Add Catalog Plan
            </button>
          </form>

          <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-3">
            {catalog.map((c) => (
              <div key={c.id} className="bg-white border border-slate-200 rounded-lg p-4 flex flex-col justify-between">
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="px-2 py-0.5 text-[10px] uppercase font-bold rounded bg-teal-50 text-teal-800 border border-teal-200">
                      {c.category} · {c.workload_type}
                    </span>
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteCatalogItem(c.id);
                        loadAll();
                      }}
                      className="text-red-500 hover:text-red-700 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                  <div className="font-bold text-sm text-slate-900 mt-2">{c.name}</div>
                  <div className="text-slate-500 mt-0.5">{c.description}</div>
                  <div className="font-mono text-[11px] text-slate-600 mt-2">
                    {c.vcpu} vCPU · {(c.memory_mb / 1024).toFixed(1)} GiB · {c.disk_gb} GiB
                  </div>
                  <div className="font-mono text-[10px] text-slate-400 truncate mt-0.5">{c.image_source}</div>
                </div>
                <div className="pt-3 mt-3 border-t border-slate-100 flex items-center justify-between">
                  <span className="font-bold text-sm text-teal-700">
                    €{(c.monthly_price_cents / 100).toFixed(2)}/mo
                  </span>
                  <span className="text-[10px] text-slate-400">~€{(c.hourly_price_cents / 100).toFixed(2)}/hr</span>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};
