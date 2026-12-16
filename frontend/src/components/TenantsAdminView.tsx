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
} from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot } from '../types';
import { BillingPanel } from './BillingPanel';

interface TenantsAdminViewProps {
  snapshots: HostSnapshot[];
}

export const TenantsAdminView: React.FC<TenantsAdminViewProps> = ({ snapshots }) => {
  const [tab, setTab] = useState<'tenants' | 'catalog' | 'billing'>('tenants');
  const [msg, setMsg] = useState('');

  // Tenants state
  const [tenants, setTenants] = useState<Awaited<ReturnType<typeof api.tenants>>['tenants']>([]);
  const [selectedId, setSelectedId] = useState<number | null>(null);
  const [projects, setProjects] = useState<Awaited<ReturnType<typeof api.tenantProjects>>['projects']>([]);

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
      setMsg(err instanceof Error ? err.message : 'Failed to load tenants');
    }
  };

  useEffect(() => {
    loadAll();
  }, []);

  const selectedTenant = tenants.find((t) => t.id === selectedId) || null;

  useEffect(() => {
    if (!selectedId) {
      setProjects([]);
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
    api
      .tenantProjects(selectedId)
      .then((res) => setProjects(res.projects || []))
      .catch(() => setProjects([]));
  }, [selectedId, tenants]);

  const handleCreateTenant = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
    try {
      const res = await api.createTenant({ slug, name, contact_email: contactEmail });
      setSlug('');
      setName('');
      setContactEmail('');
      setMsg(`Tenant "${res.name}" created.`);
      await loadAll();
      setSelectedId(res.id);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create tenant');
    }
  };

  const handleBindProject = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setMsg('');
    try {
      const res = await api.bindTenantProject(selectedId, {
        host_id: bindHostId,
        incus_project: bindProject,
        create_incus_project: createIncusProj,
      });
      setBindProject('');
      setMsg(
        res.provisioned
          ? 'New isolated Incus project provisioned and bound to tenant.'
          : 'Existing Incus project bound to tenant.',
      );
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to bind project');
    }
  };

  const handleSaveQuotas = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setMsg('');
    try {
      await api.updateTenantQuotas(selectedId, quotaForm);
      setMsg('Tenant quotas updated.');
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to save quotas');
    }
  };

  const handleCreateTenantUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedId) return;
    setMsg('');
    try {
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
      setMsg(`Tenant user created (${tuRole}).`);
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create tenant user');
    }
  };

  const handleSaveCatalogItem = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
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
      setMsg('Service catalog item saved.');
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to save catalog item');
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

      {msg && <div className="p-3 bg-teal-50 border border-teal-200 text-teal-900 rounded-lg">{msg}</div>}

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
              <input
                type="text"
                required
                value={slug}
                onChange={(e) => setSlug(e.target.value)}
                placeholder="Slug (e.g. acme-corp)"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
              <input
                type="text"
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Display Name (e.g. Acme Corp)"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
              <input
                type="email"
                value={contactEmail}
                onChange={(e) => setContactEmail(e.target.value)}
                placeholder="Contact Email (optional)"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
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
                Select a tenant on the left to manage Incus project bindings, quotas, and tenant users.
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
                        if (!window.confirm(`Delete tenant "${selectedTenant.name}" and its tenant users?`)) return;
                        await api.deleteTenant(selectedTenant.id);
                        setSelectedId(null);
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
                  <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                    <FolderGit2 className="w-4 h-4 text-teal-600" /> Isolated Incus Projects ({projects.length})
                  </div>
                  <form onSubmit={handleBindProject} className="grid grid-cols-1 sm:grid-cols-4 gap-2 items-center">
                    <select
                      value={bindHostId}
                      onChange={(e) => setBindHostId(e.target.value)}
                      className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                    >
                      {snapshots.map((s) => (
                        <option key={s.host.id} value={s.host.id}>
                          {s.host.name}
                        </option>
                      ))}
                    </select>
                    <input
                      type="text"
                      required
                      value={bindProject}
                      onChange={(e) => setBindProject(e.target.value)}
                      placeholder={`e.g. tenant-${selectedTenant.slug}`}
                      className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                    />
                    <label className="flex items-center gap-1.5 text-[11px] text-slate-700 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={createIncusProj}
                        onChange={(e) => setCreateIncusProj(e.target.checked)}
                      />
                      Auto-create on Incus
                    </label>
                    <button
                      type="submit"
                      className="py-1.5 px-3 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
                    >
                      {createIncusProj ? 'Provision & Bind' : 'Bind Existing'}
                    </button>
                  </form>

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
                            loadAll();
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
                          onChange={(e) => setQuotaForm((f) => ({ ...f, [key]: Number(e.target.value) }))}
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
                          onChange={(e) => setQuotaForm((f) => ({ ...f, [key]: e.target.checked }))}
                        />
                        {label}
                      </label>
                    ))}
                    <button
                      type="submit"
                      className="ml-auto px-3.5 py-1.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
                    >
                      Save Quotas
                    </button>
                  </div>
                </form>

                {/* Create Tenant User */}
                <form onSubmit={handleCreateTenantUser} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
                  <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
                    <UserPlus className="w-4 h-4 text-teal-600" /> Provision Tenant User Account
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-5 gap-2">
                    <input
                      type="text"
                      required
                      value={tuUsername}
                      onChange={(e) => setTuUsername(e.target.value)}
                      placeholder="Username"
                      className="px-2.5 py-1.5 border border-slate-300 rounded"
                    />
                    <input
                      type="text"
                      value={tuDisplay}
                      onChange={(e) => setTuDisplay(e.target.value)}
                      placeholder="Display Name"
                      className="px-2.5 py-1.5 border border-slate-300 rounded"
                    />
                    <input
                      type="email"
                      value={tuEmail}
                      onChange={(e) => setTuEmail(e.target.value)}
                      placeholder="Email"
                      className="px-2.5 py-1.5 border border-slate-300 rounded"
                    />
                    <input
                      type="password"
                      required
                      minLength={8}
                      value={tuPassword}
                      onChange={(e) => setTuPassword(e.target.value)}
                      placeholder="Password (min 8)"
                      className="px-2.5 py-1.5 border border-slate-300 rounded"
                    />
                    <select
                      value={tuRole}
                      onChange={(e) => setTuRole(e.target.value as 'tenant_admin' | 'tenant_user')}
                      className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
                    >
                      <option value="tenant_admin">Tenant Admin</option>
                      <option value="tenant_user">Tenant User</option>
                    </select>
                  </div>
                  <button
                    type="submit"
                    className="px-3.5 py-1.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
                  >
                    Create Tenant User
                  </button>
                </form>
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
              <input
                type="text"
                required
                value={catName}
                onChange={(e) => setCatName(e.target.value)}
                placeholder="Plan Name (e.g. VPS Large)"
                className="px-2.5 py-1.5 border border-slate-300 rounded"
              />
              <select
                value={catCategory}
                onChange={(e) => setCatCategory(e.target.value as 'iaas' | 'caas' | 'paas' | 'vps')}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="vps">VPS</option>
                <option value="iaas">IaaS</option>
                <option value="caas">CaaS</option>
                <option value="paas">PaaS</option>
              </select>
              <select
                value={catWorkload}
                onChange={(e) => setCatWorkload(e.target.value as 'vm' | 'container' | 'oci' | 'compose')}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="vm">Virtual Machine (KVM)</option>
                <option value="container">System Container (LXC)</option>
                <option value="oci">OCI App Container</option>
              </select>
              <input
                type="text"
                required
                value={catImage}
                onChange={(e) => setCatImage(e.target.value)}
                placeholder="images:ubuntu/24.04"
                className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div className="grid grid-cols-2 sm:grid-cols-6 gap-2">
              <input
                type="text"
                value={catDesc}
                onChange={(e) => setCatDesc(e.target.value)}
                placeholder="Short description"
                className="col-span-2 px-2.5 py-1.5 border border-slate-300 rounded"
              />
              <input
                type="number"
                min={1}
                value={catVcpu}
                onChange={(e) => setCatVcpu(Number(e.target.value))}
                placeholder="vCPU"
                className="px-2 py-1.5 border border-slate-300 rounded font-mono"
                title="vCPU"
              />
              <input
                type="number"
                min={256}
                step={256}
                value={catMem}
                onChange={(e) => setCatMem(Number(e.target.value))}
                placeholder="RAM MiB"
                className="px-2 py-1.5 border border-slate-300 rounded font-mono"
                title="Memory (MiB)"
              />
              <input
                type="number"
                min={5}
                value={catDisk}
                onChange={(e) => setCatDisk(Number(e.target.value))}
                placeholder="Disk GiB"
                className="px-2 py-1.5 border border-slate-300 rounded font-mono"
                title="Disk (GiB)"
              />
              <input
                type="number"
                min={0}
                value={catMonthly}
                onChange={(e) => {
                  const m = Number(e.target.value);
                  setCatMonthly(m);
                  setCatHourly(Math.max(1, Math.round(m / 730)));
                }}
                placeholder="Monthly cents"
                className="px-2 py-1.5 border border-slate-300 rounded font-mono"
                title="Monthly price in cents (e.g. 1200 = €12.00)"
              />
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
