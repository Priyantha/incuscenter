import React, { useEffect, useState } from 'react';
import { Receipt, Calculator, Play, Download, Printer, RefreshCw, Save } from 'lucide-react';
import { api } from '../api';

interface BillingPanelProps {
  tenants: Array<{ id: number; name: string; slug: string }>;
}

export const BillingPanel: React.FC<BillingPanelProps> = ({ tenants }) => {
  const [msg, setMsg] = useState('');
  const [rateCard, setRateCard] = useState({
    id: 'rate-default',
    name: 'Standard Cloud EUR',
    currency: 'EUR',
    vcpu_per_hour_cents: 1.0,
    ram_gb_per_hour_cents: 0.5,
    disk_gb_per_month_cents: 10.0,
    gpu_per_hour_cents: 50.0,
    public_ip_per_month_cents: 200.0,
    backup_gb_per_month_cents: 5.0,
    charge_stopped_compute: false,
    is_default: true,
  });

  // Live cost estimator state
  const [estVcpu, setEstVcpu] = useState(2);
  const [estMemMB, setEstMemMB] = useState(4096);
  const [estDiskGB, setEstDiskGB] = useState(40);
  const [estGPU, setEstGPU] = useState(0);
  const [estIPs, setEstIPs] = useState(1);
  const [estimate, setEstimate] = useState<Awaited<ReturnType<typeof api.estimateBillingCost>>['estimate'] | null>(null);

  // Usage ledger & invoices
  const [usage, setUsage] = useState<Awaited<ReturnType<typeof api.billingUsage>>['records']>([]);
  const [usageTotal, setUsageTotal] = useState(0);
  const [currency, setCurrency] = useState('EUR');
  const [invoices, setInvoices] = useState<Awaited<ReturnType<typeof api.billingInvoices>>['invoices']>([]);

  // Invoice generation form
  const now = new Date();
  const ymStart = `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}-01`;
  const nextMonth = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1));
  const ymEnd = `${nextMonth.getUTCFullYear()}-${String(nextMonth.getUTCMonth() + 1).padStart(2, '0')}-01`;
  const [invTenantId, setInvTenantId] = useState<number>(tenants[0]?.id || 0);
  const [invStart, setInvStart] = useState(ymStart);
  const [invEnd, setInvEnd] = useState(ymEnd);
  const [invTax, setInvTax] = useState(21);

  const loadAll = async () => {
    try {
      const [rcRes, uRes, iRes] = await Promise.all([
        api.billingRateCards(),
        api.billingUsage({ limit: 100 }),
        api.billingInvoices(),
      ]);
      if (rcRes.rate_cards?.[0]) {
        setRateCard(rcRes.rate_cards[0]);
      }
      setUsage(uRes.records || []);
      setUsageTotal(uRes.total_cents || 0);
      setCurrency(uRes.currency || 'EUR');
      setInvoices(iRes.invoices || []);
      if (!invTenantId && tenants[0]?.id) {
        setInvTenantId(tenants[0].id);
      }
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to load billing data');
    }
  };

  useEffect(() => {
    loadAll();
  }, [tenants]);

  useEffect(() => {
    api
      .estimateBillingCost({ vcpu: estVcpu, memory_mb: estMemMB, disk_gb: estDiskGB, gpu_count: estGPU, public_ips: estIPs })
      .then((res) => setEstimate(res.estimate))
      .catch(() => {});
  }, [estVcpu, estMemMB, estDiskGB, estGPU, estIPs, rateCard]);

  return (
    <div className="space-y-4 text-xs">
      {msg && <div className="p-3 bg-teal-50 border border-teal-200 text-teal-900 rounded-lg">{msg}</div>}

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        {/* Rate Card Editor */}
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setMsg('');
            try {
              await api.saveBillingRateCard(rateCard);
              setMsg('Billing rate card saved.');
              loadAll();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to save rate card');
            }
          }}
          className="bg-white border border-slate-200 rounded-lg p-4 space-y-3"
        >
          <div className="font-bold text-sm text-slate-900 flex items-center justify-between">
            <span>Default Rate Card (cents)</span>
            <input
              type="text"
              value={rateCard.currency}
              onChange={(e) => setRateCard((r) => ({ ...r, currency: e.target.value.toUpperCase() }))}
              className="w-16 px-2 py-0.5 border border-slate-300 rounded font-mono text-center"
            />
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-2">
            {[
              { key: 'vcpu_per_hour_cents', label: 'vCPU / hour (¢)' },
              { key: 'ram_gb_per_hour_cents', label: 'RAM GiB / hour (¢)' },
              { key: 'disk_gb_per_month_cents', label: 'Disk GiB / month (¢)' },
              { key: 'gpu_per_hour_cents', label: 'GPU / hour (¢)' },
              { key: 'public_ip_per_month_cents', label: 'Public IP / month (¢)' },
              { key: 'backup_gb_per_month_cents', label: 'Backup GiB / month (¢)' },
            ].map(({ key, label }) => (
              <div key={key}>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">{label}</label>
                <input
                  type="number"
                  step="0.01"
                  min={0}
                  value={(rateCard as Record<string, unknown>)[key] as number}
                  onChange={(e) => setRateCard((r) => ({ ...r, [key]: Number(e.target.value) }))}
                  className="w-full px-2 py-1 border border-slate-300 rounded font-mono"
                />
              </div>
            ))}
          </div>
          <div className="flex items-center justify-between pt-1">
            <label className="flex items-center gap-1.5 text-slate-700 cursor-pointer">
              <input
                type="checkbox"
                checked={rateCard.charge_stopped_compute}
                onChange={(e) => setRateCard((r) => ({ ...r, charge_stopped_compute: e.target.checked }))}
              />
              Bill vCPU/RAM while stopped
            </label>
            <button
              type="submit"
              className="px-3 py-1.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded flex items-center gap-1 cursor-pointer"
            >
              <Save className="w-3.5 h-3.5" /> Save Rate Card
            </button>
          </div>
        </form>

        {/* Live Cost Estimator */}
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <div className="font-bold text-sm text-slate-900 flex items-center gap-1.5">
            <Calculator className="w-4 h-4 text-teal-600" /> Live Cost Estimator
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-5 gap-2">
            <div>
              <label className="block text-[10px] font-semibold text-slate-500">vCPU</label>
              <input type="number" min={1} value={estVcpu} onChange={(e) => setEstVcpu(Number(e.target.value))} className="w-full px-2 py-1 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block text-[10px] font-semibold text-slate-500">RAM (MiB)</label>
              <input type="number" step={512} min={256} value={estMemMB} onChange={(e) => setEstMemMB(Number(e.target.value))} className="w-full px-2 py-1 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block text-[10px] font-semibold text-slate-500">Disk (GiB)</label>
              <input type="number" min={5} value={estDiskGB} onChange={(e) => setEstDiskGB(Number(e.target.value))} className="w-full px-2 py-1 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block text-[10px] font-semibold text-slate-500">GPUs</label>
              <input type="number" min={0} value={estGPU} onChange={(e) => setEstGPU(Number(e.target.value))} className="w-full px-2 py-1 border border-slate-300 rounded font-mono" />
            </div>
            <div>
              <label className="block text-[10px] font-semibold text-slate-500">Public IPs</label>
              <input type="number" min={0} value={estIPs} onChange={(e) => setEstIPs(Number(e.target.value))} className="w-full px-2 py-1 border border-slate-300 rounded font-mono" />
            </div>
          </div>
          {estimate && (
            <div className="grid grid-cols-2 gap-3 p-3 bg-slate-50 border border-slate-200 rounded-lg">
              <div>
                <div className="text-[10px] uppercase font-semibold text-slate-500">Estimated Hourly</div>
                <div className="text-lg font-bold text-slate-900 font-mono">
                  {(estimate.hourly_cents / 100).toFixed(4)} {estimate.currency}/hr
                </div>
              </div>
              <div>
                <div className="text-[10px] uppercase font-semibold text-slate-500">Estimated Monthly (730h)</div>
                <div className="text-lg font-bold text-teal-700 font-mono">
                  {(estimate.monthly_cents / 100).toFixed(2)} {estimate.currency}/mo
                </div>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Invoice Generator & Invoices Table */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="font-bold text-sm text-slate-900 flex items-center gap-1.5">
            <Receipt className="w-4 h-4 text-teal-600" /> Invoices ({invoices.length})
          </div>
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              if (!invTenantId) {
                setMsg('Create and select a tenant first.');
                return;
              }
              setMsg('');
              try {
                const res = await api.generateBillingInvoice({
                  tenant_id: invTenantId,
                  period_start: invStart,
                  period_end: invEnd,
                  tax_percent: invTax,
                });
                setMsg(`Invoice ${res.invoice.invoice_number} generated.`);
                loadAll();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Failed to generate invoice');
              }
            }}
            className="flex flex-wrap items-center gap-2"
          >
            <select
              value={invTenantId}
              onChange={(e) => setInvTenantId(Number(e.target.value))}
              className="px-2 py-1 border border-slate-300 rounded bg-white"
            >
              {tenants.length === 0 && <option value={0}>No tenants</option>}
              {tenants.map((t) => (
                <option key={t.id} value={t.id}>
                  {t.name}
                </option>
              ))}
            </select>
            <input type="text" value={invStart} onChange={(e) => setInvStart(e.target.value)} className="w-24 px-2 py-1 border border-slate-300 rounded font-mono" title="Period Start (YYYY-MM-DD)" />
            <span>→</span>
            <input type="text" value={invEnd} onChange={(e) => setInvEnd(e.target.value)} className="w-24 px-2 py-1 border border-slate-300 rounded font-mono" title="Period End (YYYY-MM-DD)" />
            <input type="number" step="0.5" value={invTax} onChange={(e) => setInvTax(Number(e.target.value))} className="w-16 px-2 py-1 border border-slate-300 rounded font-mono" title="Tax %" />
            <span className="text-slate-500">% VAT</span>
            <button type="submit" className="px-3 py-1 bg-[#087363] text-white font-semibold rounded cursor-pointer">
              Generate Invoice
            </button>
          </form>
        </div>

        <table className="w-full text-xs">
          <thead className="bg-slate-50 text-slate-600">
            <tr>
              <th className="text-left px-3 py-2">Invoice #</th>
              <th className="text-left px-3 py-2">Tenant</th>
              <th className="text-left px-3 py-2">Period</th>
              <th className="text-right px-3 py-2">Total</th>
              <th className="text-left px-3 py-2">Status</th>
              <th className="text-right px-3 py-2">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {invoices.map((inv) => (
              <tr key={inv.id}>
                <td className="px-3 py-2 font-mono font-semibold text-slate-900">{inv.invoice_number}</td>
                <td className="px-3 py-2 text-slate-700">{inv.tenant_name || `Tenant #${inv.tenant_id}`}</td>
                <td className="px-3 py-2 font-mono text-slate-500">
                  {inv.period_start} → {inv.period_end}
                </td>
                <td className="px-3 py-2 text-right font-mono font-bold text-slate-900">
                  {(inv.total_cents / 100).toFixed(2)} {inv.currency}
                </td>
                <td className="px-3 py-2">
                  <select
                    value={inv.status}
                    onChange={async (e) => {
                      await api.updateBillingInvoiceStatus(inv.id, e.target.value as 'draft' | 'issued' | 'paid' | 'void');
                      loadAll();
                    }}
                    className="px-2 py-0.5 border border-slate-300 rounded bg-white uppercase text-[10px] font-semibold"
                  >
                    <option value="draft">Draft</option>
                    <option value="issued">Issued</option>
                    <option value="paid">Paid</option>
                    <option value="void">Void</option>
                  </select>
                </td>
                <td className="px-3 py-2 text-right">
                  <a
                    href={`/api/v1/billing/invoices/${encodeURIComponent(inv.id)}/print`}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 px-2 py-1 border border-slate-300 rounded hover:bg-slate-50 text-slate-700 font-semibold"
                  >
                    <Printer className="w-3.5 h-3.5" /> Print / PDF
                  </a>
                </td>
              </tr>
            ))}
            {invoices.length === 0 && (
              <tr>
                <td colSpan={6} className="px-3 py-6 text-center text-slate-400">
                  No invoices generated yet.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {/* Hourly Usage Ledger */}
      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 flex flex-wrap items-center justify-between gap-2">
          <div>
            <span className="font-bold text-sm text-slate-900">Hourly Usage Ledger ({usage.length} samples)</span>
            <span className="ml-2 text-teal-700 font-mono font-semibold">
              Total: {(usageTotal / 100).toFixed(2)} {currency}
            </span>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={async () => {
                const res = await api.billingMeterNow();
                const hourLabel = res.period_hour.slice(11, 16) + ' UTC';
                setMsg(
                  res.recorded_samples === 0
                    ? `Current hour (${hourLabel}) was already metered — no duplicate samples created.`
                    : `Metered ${res.recorded_samples} workload(s) for the current hour (${hourLabel}).`,
                );
                loadAll();
              }}
              className="px-2.5 py-1 bg-[#087363] text-white font-semibold rounded flex items-center gap-1 cursor-pointer"
            >
              <Play className="w-3 h-3" /> Meter Current Hour
            </button>
            <a
              href="/api/v1/billing/usage.csv"
              className="px-2.5 py-1 border border-slate-300 rounded hover:bg-slate-50 font-semibold flex items-center gap-1"
            >
              <Download className="w-3 h-3" /> CSV
            </a>
            <button type="button" onClick={loadAll} className="p-1.5 border border-slate-300 rounded hover:bg-slate-50 cursor-pointer">
              <RefreshCw className="w-3 h-3" />
            </button>
          </div>
        </div>
        <div className="max-h-72 overflow-y-auto">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 sticky top-0">
              <tr>
                <th className="text-left px-3 py-2">Hour (UTC)</th>
                <th className="text-left px-3 py-2">Project / Instance</th>
                <th className="text-left px-3 py-2">Status</th>
                <th className="text-left px-3 py-2">Allocated</th>
                <th className="text-right px-3 py-2">Hourly Cost</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {usage.map((u) => (
                <tr key={u.id}>
                  <td className="px-3 py-1.5 font-mono text-slate-500">{u.period_hour}</td>
                  <td className="px-3 py-1.5 font-semibold text-slate-900">
                    {u.project}/{u.instance_name}
                  </td>
                  <td className="px-3 py-1.5 text-slate-600">{u.status}</td>
                  <td className="px-3 py-1.5 font-mono text-slate-600">
                    {u.vcpu_allocated} vCPU · {(u.ram_mb_allocated / 1024).toFixed(1)}G · {u.disk_gb_allocated}G
                  </td>
                  <td className="px-3 py-1.5 text-right font-mono font-semibold text-teal-800">
                    {(u.cost_cents / 100).toFixed(4)} {currency}
                  </td>
                </tr>
              ))}
              {usage.length === 0 && (
                <tr>
                  <td colSpan={5} className="px-3 py-6 text-center text-slate-400">
                    No metered samples recorded yet. Click "Meter Current Hour" or wait for the automatic hourly collector.
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
};
