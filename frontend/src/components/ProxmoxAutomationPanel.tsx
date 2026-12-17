import React, { useEffect, useState } from 'react';
import {
  Upload,
  ShieldCheck,
  KeyRound,
  Terminal,
  Network,
  RefreshCw,
  Download,
  Trash2,
  Play,
  Plus,
  CheckCircle2,
  AlertTriangle,
  Copy,
  Disc,
  RotateCcw,
} from 'lucide-react';
import type { HostSnapshot, Role } from '../types';

interface Props {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshTasks: () => void;
}

async function reqJSON<T>(url: string, opts?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: opts?.body instanceof FormData ? undefined : { 'Content-Type': 'application/json' },
    ...opts,
  });
  const text = await res.text();
  let data: any = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { error: text };
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

export const ProxmoxAutomationPanel: React.FC<Props> = ({ snapshots, userRole, onRefreshTasks }) => {
  const isAdmin = userRole === 'admin';
  const canOperate = isAdmin || userRole === 'operator';
  const [sub, setSub] = useState<'proxmox' | 'iso' | 'verify' | 'automation' | 'traffic' | 'ota'>('proxmox');
  const [notice, setNotice] = useState<{ ok: boolean; text: string } | null>(null);
  const [busy, setBusy] = useState(false);

  const defaultHostId = snapshots[0]?.host.id || '';
  const allInstances = snapshots.flatMap((s) =>
    (s.instances || []).map((i) => ({
      key: `${s.host.id}|${i.project || 'default'}|${i.name}`,
      host_id: s.host.id,
      host_name: s.host.name,
      project: i.project || 'default',
      instance_name: i.name,
      status: i.status,
    }))
  );

  // 1. Proxmox Import state
  const [pveHostId, setPveHostId] = useState(defaultHostId);
  const [pveFile, setPveFile] = useState<File | null>(null);
  const [pveRawConf, setPveRawConf] = useState('');
  const [pvePreview, setPvePreview] = useState<any | null>(null);
  const [pveTargetName, setPveTargetName] = useState('');
  const [pveStartNow, setPveStartNow] = useState(true);
  const [pveImports, setPveImports] = useState<any[]>([]);

  // 2. Blank ISO VM state
  const [isoHostId, setIsoHostId] = useState(defaultHostId);
  const [isoPool, setIsoPool] = useState(snapshots[0]?.storage_pools[0]?.name || 'default');
  const [isoName, setIsoName] = useState('');
  const [isoFile, setIsoFile] = useState<File | null>(null);
  const [vmName, setVmName] = useState('');
  const [vmIsoVol, setVmIsoVol] = useState('');
  const [vmCpu, setVmCpu] = useState('2');
  const [vmMem, setVmMem] = useState('4GiB');
  const [vmDisk, setVmDisk] = useState('40GiB');
  const [vmSecureBoot, setVmSecureBoot] = useState(false);

  // 3. Backup Verify & Encrypt state
  const [verifyPolicies, setVerifyPolicies] = useState<any[]>([]);
  const [verifications, setVerifications] = useState<any[]>([]);
  const [vpTarget, setVpTarget] = useState(allInstances[0]?.key || '');
  const [vpHours, setVpHours] = useState(168);
  const [vpTestRestore, setVpTestRestore] = useState(true);
  const [encPassphrase, setEncPassphrase] = useState('');

  // 4. SSH Keys & Script Library state
  const [sshKeys, setSshKeys] = useState<any[]>([]);
  const [scripts, setScripts] = useState<any[]>([]);
  const [autoRuns, setAutoRuns] = useState<any[]>([]);
  const [newKeyName, setNewKeyName] = useState('');
  const [newKeyPub, setNewKeyPub] = useState('');
  const [newScriptName, setNewScriptName] = useState('');
  const [newScriptInterp, setNewScriptInterp] = useState('/bin/sh');
  const [newScriptBody, setNewScriptBody] = useState('uptime && df -h /');
  const [selectedTargets, setSelectedTargets] = useState<Record<string, boolean>>({});

  // 5. Traffic Quotas & NAT Port Forwards state
  const [quotas, setQuotas] = useState<any[]>([]);
  const [forwards, setForwards] = useState<any[]>([]);
  const [tqTarget, setTqTarget] = useState(allInstances[0]?.key || '');
  const [tqMonthlyGB, setTqMonthlyGB] = useState(1000);
  const [tqDirection, setTqDirection] = useState<'both' | 'egress' | 'ingress'>('both');
  const [tqAction, setTqAction] = useState<'warn' | 'stop' | 'throttle'>('warn');
  const [pfTarget, setPfTarget] = useState(allInstances[0]?.key || '');
  const [pfProto, setPfProto] = useState<'tcp' | 'udp'>('tcp');
  const [pfHostPort, setPfHostPort] = useState(2222);
  const [pfGuestPort, setPfGuestPort] = useState(22);
  const [pfPreserveIP, setPfPreserveIP] = useState(false);
  const [pfDesc, setPfDesc] = useState('');

  // 6. OTA Self-Update state
  const [otaStatus, setOtaStatus] = useState<any | null>(null);
  const [otaResult, setOtaResult] = useState<any | null>(null);

  const flash = (ok: boolean, text: string) => setNotice({ ok, text });

  const loadTabData = async () => {
    try {
      if (sub === 'proxmox') {
        const res = await reqJSON<{ imports: any[] }>('/api/v1/proxmox/imports');
        setPveImports(res.imports || []);
      } else if (sub === 'verify') {
        const [pRes, vRes] = await Promise.all([
          reqJSON<{ policies: any[] }>('/api/v1/backups/verify-policies'),
          reqJSON<{ verifications: any[] }>('/api/v1/backups/verifications'),
        ]);
        setVerifyPolicies(pRes.policies || []);
        setVerifications(vRes.verifications || []);
      } else if (sub === 'automation') {
        const [kRes, sRes, rRes] = await Promise.all([
          reqJSON<{ ssh_keys: any[] }>('/api/v1/automation/ssh-keys'),
          reqJSON<{ scripts: any[] }>('/api/v1/automation/scripts'),
          reqJSON<{ runs: any[] }>('/api/v1/automation/runs'),
        ]);
        setSshKeys(kRes.ssh_keys || []);
        setScripts(sRes.scripts || []);
        setAutoRuns(rRes.runs || []);
      } else if (sub === 'traffic') {
        const [qRes, fRes] = await Promise.all([
          reqJSON<{ quotas: any[] }>('/api/v1/traffic/quotas'),
          reqJSON<{ forwards: any[] }>('/api/v1/port-forwards'),
        ]);
        setQuotas(qRes.quotas || []);
        setForwards(fRes.forwards || []);
      } else if (sub === 'ota' && isAdmin) {
        const res = await reqJSON<any>('/api/v1/ops/ota/status');
        setOtaStatus(res);
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadTabData();
  }, [sub]);

  const parseTarget = (key: string) => {
    const [host_id, project, instance_name] = key.split('|');
    return { host_id, project: project || 'default', instance_name };
  };

  const getSelectedBatchTargets = () =>
    allInstances
      .filter((i) => selectedTargets[i.key])
      .map((i) => ({ host_id: i.host_id, project: i.project, instance_name: i.instance_name }));

  // --- Handlers ---
  const handleInspectProxmox = async () => {
    setBusy(true);
    setNotice(null);
    try {
      let res: { preview: any };
      if (pveFile) {
        const fd = new FormData();
        fd.append('file', pveFile);
        res = await reqJSON('/api/v1/proxmox/inspect', { method: 'POST', body: fd });
      } else {
        res = await reqJSON('/api/v1/proxmox/inspect', {
          method: 'POST',
          body: JSON.stringify({ filename: 'pve-backup.conf', raw_config: pveRawConf }),
        });
      }
      setPvePreview(res.preview);
      setPveTargetName(res.preview.suggested_name || '');
      flash(true, `Inspected ${res.preview.filename} (${res.preview.workload_type}, ${res.preview.vcpu} vCPU, ${res.preview.memory_mb} MiB RAM).`);
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleImportProxmox = async () => {
    if (!pvePreview) return;
    setBusy(true);
    setNotice(null);
    try {
      let res: any;
      if (pveFile) {
        const fd = new FormData();
        fd.append('file', pveFile);
        fd.append('target_host_id', pveHostId);
        fd.append('target_project', 'default');
        fd.append('target_name', pveTargetName || pvePreview.suggested_name);
        fd.append('start_now', pveStartNow ? 'true' : 'false');
        res = await reqJSON('/api/v1/proxmox/import', { method: 'POST', body: fd });
      } else {
        res = await reqJSON('/api/v1/proxmox/import', {
          method: 'POST',
          body: JSON.stringify({
            target_host_id: pveHostId,
            target_project: 'default',
            target_name: pveTargetName || pvePreview.suggested_name,
            filename: pvePreview.filename,
            raw_config: pveRawConf,
            start_now: pveStartNow,
          }),
        });
      }
      flash(true, res.message || 'Proxmox workload imported successfully!');
      onRefreshTasks();
      loadTabData();
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleUploadISO = async () => {
    if (!isoFile || !isoHostId || !isoPool) return;
    setBusy(true);
    setNotice(null);
    try {
      const fd = new FormData();
      if (isoName.trim()) fd.append('name', isoName.trim());
      fd.append('file', isoFile);
      const res = await reqJSON<any>(`/api/v1/hosts/${encodeURIComponent(isoHostId)}/storage-pools/${encodeURIComponent(isoPool)}/isos`, {
        method: 'POST',
        body: fd,
      });
      const volName = res.iso || isoName || isoFile.name.replace(/\.iso$/i, '');
      setVmIsoVol(volName);
      flash(true, `Uploaded ISO "${volName}" to pool "${isoPool}".`);
      onRefreshTasks();
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleLaunchBlankISO = async () => {
    if (!vmName.trim() || !vmIsoVol.trim()) return;
    setBusy(true);
    setNotice(null);
    try {
      await reqJSON(`/api/v1/hosts/${encodeURIComponent(isoHostId)}/instances/blank-iso-vm`, {
        method: 'POST',
        body: JSON.stringify({
          name: vmName.trim(),
          pool: isoPool,
          iso_pool: isoPool,
          iso_volume: vmIsoVol.trim(),
          cpu_limit: vmCpu,
          memory_limit: vmMem,
          root_size: vmDisk,
          secure_boot: vmSecureBoot,
          start_now: true,
        }),
      });
      flash(true, `Blank KVM VM "${vmName.trim()}" launched from ISO "${vmIsoVol.trim()}"! Open its VGA/SPICE Console to install the OS.`);
      setVmName('');
      onRefreshTasks();
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleCreateVerifyPolicy = async () => {
    const t = parseTarget(vpTarget);
    if (!t.host_id || !t.instance_name) return;
    setBusy(true);
    try {
      await reqJSON('/api/v1/backups/verify-policies', {
        method: 'POST',
        body: JSON.stringify({
          host_id: t.host_id,
          project: t.project,
          instance_name: t.instance_name,
          interval_hours: vpHours,
          test_restore: vpTestRestore,
        }),
      });
      flash(true, `Verification policy created for ${t.instance_name}.`);
      loadTabData();
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleVerifyNow = async (opts: { policy_id?: string; host_id?: string; project?: string; instance_name?: string; test_restore?: boolean }) => {
    setBusy(true);
    try {
      const res = await reqJSON<{ verification: any }>('/api/v1/backups/verify-now', {
        method: 'POST',
        body: JSON.stringify(opts),
      });
      flash(res.verification.status === 'passed', res.verification.message);
      loadTabData();
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  const handleDownloadEncryptedBackup = async () => {
    const t = parseTarget(vpTarget);
    if (!t.host_id || !t.instance_name || encPassphrase.length < 8) {
      flash(false, 'Select an instance and enter a passphrase of at least 8 characters.');
      return;
    }
    setBusy(true);
    try {
      const res = await fetch(
        `/api/v1/hosts/${encodeURIComponent(t.host_id)}/instances/${encodeURIComponent(t.instance_name)}/backup/export-encrypted?project=${encodeURIComponent(t.project)}`,
        {
          method: 'POST',
          credentials: 'include',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ passphrase: encPassphrase, instance_only: true }),
        }
      );
      if (!res.ok) {
        const errText = await res.text();
        throw new Error(errText || `HTTP ${res.status}`);
      }
      const sha = res.headers.get('X-IncusCenter-SHA256') || '';
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${t.instance_name}-encrypted.tar.gz.icenc`;
      a.click();
      URL.revokeObjectURL(url);
      flash(true, `AES-256-GCM encrypted backup downloaded (SHA-256: ${sha.slice(0, 16)}…).`);
    } catch (e: any) {
      flash(false, e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-3 flex flex-wrap gap-2">
        {[
          { id: 'proxmox', label: 'Proxmox VE Import', icon: Upload },
          { id: 'iso', label: 'Blank ISO VM', icon: Disc },
          { id: 'verify', label: 'Backup Verify & Encrypt', icon: ShieldCheck },
          { id: 'automation', label: 'SSH Keys & Batch Scripts', icon: Terminal },
          { id: 'traffic', label: 'Traffic Quotas & NAT Forwards', icon: Network },
          ...(isAdmin ? [{ id: 'ota', label: 'OTA Update & Installer', icon: RefreshCw }] : []),
        ].map((item) => {
          const Icon = item.icon;
          const active = sub === item.id;
          return (
            <button
              key={item.id}
              onClick={() => {
                setSub(item.id as any);
                setNotice(null);
              }}
              className={`px-3 py-1.5 rounded text-xs font-semibold flex items-center gap-1.5 border transition ${
                active ? 'bg-teal-600 text-white border-teal-600' : 'bg-slate-50 text-slate-700 border-slate-200 hover:bg-slate-100'
              }`}
            >
              <Icon className="w-3.5 h-3.5" />
              {item.label}
            </button>
          );
        })}
      </div>

      {notice && (
        <div
          className={`p-3 rounded-lg border text-xs flex items-center gap-2 ${
            notice.ok ? 'bg-emerald-50 border-emerald-200 text-emerald-800' : 'bg-rose-50 border-rose-200 text-rose-800'
          }`}
        >
          {notice.ok ? <CheckCircle2 className="w-4 h-4 shrink-0" /> : <AlertTriangle className="w-4 h-4 shrink-0" />}
          <span>{notice.text}</span>
        </div>
      )}

      {/* 1. PROXMOX VE IMPORT */}
      {sub === 'proxmox' && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Import from Proxmox VE (.tar.gz / .tar.zst / .vma / .conf)</h3>
            <p className="text-xs text-slate-500">
              Upload a Proxmox <code>vzdump</code> archive or paste a <code>pct.conf</code> / <code>qemu-server.conf</code> to preview compatibility warnings before importing.
            </p>
            <div className="space-y-2">
              <label className="block text-xs font-medium text-slate-700">Backup File (optional if pasting config)</label>
              <input
                type="file"
                accept=".gz,.tgz,.tar,.zst,.vma,.conf"
                onChange={(e) => setPveFile(e.target.files?.[0] || null)}
                className="w-full text-xs border border-slate-200 rounded p-1.5"
              />
            </div>
            <div className="space-y-1">
              <label className="block text-xs font-medium text-slate-700">Or Paste Proxmox Config (pct.conf / qemu-server.conf)</label>
              <textarea
                rows={5}
                value={pveRawConf}
                onChange={(e) => setPveRawConf(e.target.value)}
                placeholder={'hostname: web-01\ncores: 2\nmemory: 2048\nostype: debian\nrootfs: local-lvm:vm-101-disk-0,size=20G\nunprivileged: 1'}
                className="w-full text-xs font-mono border border-slate-200 rounded p-2"
              />
            </div>
            <button
              disabled={busy || (!pveFile && !pveRawConf.trim()) || !canOperate}
              onClick={handleInspectProxmox}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold hover:bg-teal-700 disabled:opacity-50"
            >
              Inspect & Preview Compatibility
            </button>

            {pvePreview && (
              <div className="mt-3 p-3 rounded-lg bg-slate-50 border border-slate-200 space-y-2 text-xs">
                <div className="font-bold text-slate-900">
                  Preview: {pvePreview.workload_type.toUpperCase()} · {pvePreview.vcpu} vCPU · {pvePreview.memory_mb} MiB RAM · {pvePreview.root_disk_gb} GiB
                </div>
                {pvePreview.warnings?.length > 0 && (
                  <ul className="list-disc pl-4 text-amber-700 space-y-1">
                    {pvePreview.warnings.map((w: string, idx: number) => (
                      <li key={idx}>{w}</li>
                    ))}
                  </ul>
                )}
                <div className="grid grid-cols-2 gap-2 pt-2">
                  <select value={pveHostId} onChange={(e) => setPveHostId(e.target.value)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                    {snapshots.map((s) => (
                      <option key={s.host.id} value={s.host.id}>
                        {s.host.name}
                      </option>
                    ))}
                  </select>
                  <input
                    value={pveTargetName}
                    onChange={(e) => setPveTargetName(e.target.value)}
                    placeholder="Target instance name"
                    className="border border-slate-200 rounded px-2 py-1.5 text-xs"
                  />
                </div>
                <label className="flex items-center gap-2 text-xs text-slate-700">
                  <input type="checkbox" checked={pveStartNow} onChange={(e) => setPveStartNow(e.target.checked)} />
                  Start instance after import
                </label>
                <button
                  disabled={busy || !canOperate}
                  onClick={handleImportProxmox}
                  className="px-3 py-1.5 bg-emerald-600 text-white rounded text-xs font-semibold hover:bg-emerald-700 disabled:opacity-50"
                >
                  Execute Import to Incus
                </button>
              </div>
            )}
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
            <h3 className="text-sm font-bold text-slate-900">Recent Proxmox Imports ({pveImports.length})</h3>
            {pveImports.length === 0 ? (
              <p className="text-xs text-slate-500">No Proxmox imports recorded yet.</p>
            ) : (
              <div className="space-y-2 max-h-96 overflow-y-auto">
                {pveImports.map((imp) => (
                  <div key={imp.id} className="p-2.5 rounded border border-slate-200 text-xs">
                    <div className="flex items-center justify-between font-semibold">
                      <span>{imp.target_name} ({imp.workload_type})</span>
                      <span className={imp.status === 'succeeded' ? 'text-emerald-600' : 'text-rose-600'}>{imp.status}</span>
                    </div>
                    <div className="text-slate-500 mt-0.5">{imp.message}</div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* 2. BLANK ISO VM */}
      {sub === 'iso' && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Step 1: Upload Custom ISO Image</h3>
            <p className="text-xs text-slate-500">Upload Windows, FreeBSD, pfSense/OPNsense, or custom Linux ISOs into an Incus storage pool.</p>
            <div className="grid grid-cols-2 gap-2">
              <select value={isoHostId} onChange={(e) => setIsoHostId(e.target.value)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                {snapshots.map((s) => (
                  <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                ))}
              </select>
              <input value={isoPool} onChange={(e) => setIsoPool(e.target.value)} placeholder="Storage pool (e.g. default)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
            </div>
            <input value={isoName} onChange={(e) => setIsoName(e.target.value)} placeholder="ISO volume name (optional)" className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs" />
            <input type="file" accept=".iso" onChange={(e) => setIsoFile(e.target.files?.[0] || null)} className="w-full text-xs border border-slate-200 rounded p-1.5" />
            <button disabled={busy || !isoFile || !canOperate} onClick={handleUploadISO} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold hover:bg-teal-700 disabled:opacity-50">
              Upload ISO to Pool
            </button>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">Step 2: Launch Blank KVM VM from ISO</h3>
            <div className="grid grid-cols-2 gap-2">
              <input value={vmName} onChange={(e) => setVmName(e.target.value)} placeholder="VM Name (e.g. opnsense-gw)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <input value={vmIsoVol} onChange={(e) => setVmIsoVol(e.target.value)} placeholder="ISO Volume Name" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <input value={vmCpu} onChange={(e) => setVmCpu(e.target.value)} placeholder="vCPU (e.g. 2)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <input value={vmMem} onChange={(e) => setVmMem(e.target.value)} placeholder="RAM (e.g. 4GiB)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <input value={vmDisk} onChange={(e) => setVmDisk(e.target.value)} placeholder="Disk Size (e.g. 40GiB)" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <label className="flex items-center gap-2 text-xs text-slate-700 px-1">
                <input type="checkbox" checked={vmSecureBoot} onChange={(e) => setVmSecureBoot(e.target.checked)} />
                Enable UEFI Secure Boot
              </label>
            </div>
            <button disabled={busy || !vmName.trim() || !vmIsoVol.trim() || !canOperate} onClick={handleLaunchBlankISO} className="px-3 py-1.5 bg-emerald-600 text-white rounded text-xs font-semibold hover:bg-emerald-700 disabled:opacity-50">
              Launch Blank KVM VM & Boot ISO
            </button>
          </div>
        </div>
      )}

      {/* 3. BACKUP VERIFY & ENCRYPT */}
      {sub === 'verify' && (
        <div className="space-y-4">
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900">Automated Checksum & Test-Restore Policy</h3>
              <select value={vpTarget} onChange={(e) => setVpTarget(e.target.value)} className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs">
                {allInstances.map((i) => (
                  <option key={i.key} value={i.key}>{i.host_name} / {i.project} / {i.instance_name}</option>
                ))}
              </select>
              <div className="flex items-center gap-3">
                <input type="number" min={1} value={vpHours} onChange={(e) => setVpHours(Number(e.target.value))} className="w-28 border border-slate-200 rounded px-2 py-1.5 text-xs" />
                <span className="text-xs text-slate-500">hours interval (168 = weekly)</span>
              </div>
              <label className="flex items-center gap-2 text-xs text-slate-700">
                <input type="checkbox" checked={vpTestRestore} onChange={(e) => setVpTestRestore(e.target.checked)} />
                Perform live temporary test-restore & automatic cleanup
              </label>
              <div className="flex gap-2">
                <button disabled={busy || !canOperate} onClick={handleCreateVerifyPolicy} className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold hover:bg-teal-700 disabled:opacity-50">
                  <Plus className="w-3.5 h-3.5 inline mr-1" />Save Policy
                </button>
                <button
                  disabled={busy || !canOperate}
                  onClick={() => handleVerifyNow({ ...parseTarget(vpTarget), test_restore: vpTestRestore })}
                  className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-semibold hover:bg-slate-900 disabled:opacity-50"
                >
                  <Play className="w-3.5 h-3.5 inline mr-1" />Verify Now
                </button>
              </div>
            </div>

            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900">AES-256-GCM Encrypted Backup Export</h3>
              <p className="text-xs text-slate-500">Download an encrypted <code>.icenc</code> archive with SHA-256 checksum header for the selected instance.</p>
              <input
                type="password"
                value={encPassphrase}
                onChange={(e) => setEncPassphrase(e.target.value)}
                placeholder="Encryption passphrase (min 8 chars)"
                className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs"
              />
              <button disabled={busy || !canOperate || encPassphrase.length < 8} onClick={handleDownloadEncryptedBackup} className="px-3 py-1.5 bg-indigo-600 text-white rounded text-xs font-semibold hover:bg-indigo-700 disabled:opacity-50">
                <Download className="w-3.5 h-3.5 inline mr-1" />Export Encrypted Backup
              </button>
            </div>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
            <h3 className="text-sm font-bold text-slate-900">Policies ({verifyPolicies.length}) & Recent Verifications ({verifications.length})</h3>
            <div className="space-y-1.5">
              {verifyPolicies.map((p) => (
                <div key={p.id} className="flex items-center justify-between p-2 rounded border border-slate-200 text-xs">
                  <span><strong>{p.name}</strong> · every {p.interval_hours}h · {p.test_restore ? 'Checksum + Test-Restore' : 'Checksum only'} · last: {p.last_status || 'never'}</span>
                  <div className="flex gap-1.5">
                    <button onClick={() => handleVerifyNow({ policy_id: p.id })} className="px-2 py-1 bg-teal-600 text-white rounded text-[11px]">Run</button>
                    <button onClick={async () => { await reqJSON(`/api/v1/backups/verify-policies/${p.id}`, { method: 'DELETE' }); loadTabData(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>
                  </div>
                </div>
              ))}
            </div>
            <div className="overflow-x-auto pt-2">
              <table className="w-full text-xs">
                <thead className="text-left text-slate-500 border-b border-slate-200">
                  <tr><th className="py-1.5">Instance</th><th>Status</th><th>SHA-256</th><th>Entries</th><th>Test-Restore</th><th>Details</th></tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {verifications.map((v) => (
                    <tr key={v.id}>
                      <td className="py-1.5 font-medium">{v.instance_name}</td>
                      <td className={v.status === 'passed' ? 'text-emerald-600 font-semibold' : 'text-rose-600 font-semibold'}>{v.status}</td>
                      <td className="font-mono text-[11px]">{v.sha256 ? `${v.sha256.slice(0, 14)}…` : '-'}</td>
                      <td>{v.archive_entries}</td>
                      <td>{v.test_restore ? (v.restore_ok ? 'Passed' : 'Failed') : 'Skipped'}</td>
                      <td className="text-slate-500">{v.message}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}

      {/* 4. SHARED SSH KEYS & BATCH SCRIPTS */}
      {sub === 'automation' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
            <h3 className="text-sm font-bold text-slate-900">Target Instances for Batch Execution</h3>
            <div className="flex flex-wrap gap-2">
              {allInstances.map((i) => (
                <label key={i.key} className="flex items-center gap-1.5 px-2.5 py-1 rounded border border-slate-200 text-xs bg-slate-50 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={!!selectedTargets[i.key]}
                    onChange={(e) => setSelectedTargets((prev) => ({ ...prev, [i.key]: e.target.checked }))}
                  />
                  <span>{i.host_name}/{i.instance_name}</span>
                </label>
              ))}
            </div>
          </div>

          <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5"><KeyRound className="w-4 h-4 text-teal-600" />Shared SSH Key Library</h3>
              <input value={newKeyName} onChange={(e) => setNewKeyName(e.target.value)} placeholder="Key label (e.g. sre-ed25519)" className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <textarea rows={2} value={newKeyPub} onChange={(e) => setNewKeyPub(e.target.value)} placeholder="ssh-ed25519 AAAA..." className="w-full border border-slate-200 rounded p-2 text-xs font-mono" />
              <button
                disabled={busy || !newKeyName.trim() || !newKeyPub.trim() || !canOperate}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await reqJSON('/api/v1/automation/ssh-keys', { method: 'POST', body: JSON.stringify({ name: newKeyName, public_key: newKeyPub }) });
                    setNewKeyName('');
                    setNewKeyPub('');
                    flash(true, 'SSH key saved to library.');
                    loadTabData();
                  } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                }}
                className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
              >
                Save SSH Key
              </button>
              <div className="space-y-1.5 pt-2">
                {sshKeys.map((k) => (
                  <div key={k.id} className="p-2 rounded border border-slate-200 text-xs flex items-center justify-between gap-2">
                    <div className="truncate">
                      <div className="font-semibold">{k.name}</div>
                      <div className="font-mono text-[11px] text-slate-500">{k.fingerprint}</div>
                    </div>
                    <div className="flex gap-1.5 shrink-0">
                      <button
                        disabled={busy || getSelectedBatchTargets().length === 0}
                        onClick={async () => {
                          setBusy(true);
                          try {
                            const res = await reqJSON<{ run: any }>(`/api/v1/automation/ssh-keys/${k.id}/deploy`, {
                              method: 'POST',
                              body: JSON.stringify({ targets: getSelectedBatchTargets() }),
                            });
                            flash(res.run.failure_count === 0, `Deployed "${k.name}" to ${res.run.success_count}/${res.run.target_count} instances.`);
                            loadTabData();
                          } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                        }}
                        className="px-2 py-1 bg-emerald-600 text-white rounded text-[11px] disabled:opacity-40"
                      >
                        Deploy Selected
                      </button>
                      <button onClick={async () => { await reqJSON(`/api/v1/automation/ssh-keys/${k.id}`, { method: 'DELETE' }); loadTabData(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>
                    </div>
                  </div>
                ))}
              </div>
            </div>

            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5"><Terminal className="w-4 h-4 text-teal-600" />Reusable Script Library</h3>
              <div className="grid grid-cols-3 gap-2">
                <input value={newScriptName} onChange={(e) => setNewScriptName(e.target.value)} placeholder="Script name" className="col-span-2 border border-slate-200 rounded px-2 py-1.5 text-xs" />
                <input value={newScriptInterp} onChange={(e) => setNewScriptInterp(e.target.value)} placeholder="/bin/sh" className="border border-slate-200 rounded px-2 py-1.5 text-xs font-mono" />
              </div>
              <textarea rows={3} value={newScriptBody} onChange={(e) => setNewScriptBody(e.target.value)} className="w-full border border-slate-200 rounded p-2 text-xs font-mono" />
              <button
                disabled={busy || !newScriptName.trim() || !newScriptBody.trim() || !canOperate}
                onClick={async () => {
                  setBusy(true);
                  try {
                    await reqJSON('/api/v1/automation/scripts', { method: 'POST', body: JSON.stringify({ name: newScriptName, interpreter: newScriptInterp, body: newScriptBody }) });
                    setNewScriptName('');
                    flash(true, 'Script saved to library.');
                    loadTabData();
                  } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                }}
                className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
              >
                Save Script
              </button>
              <div className="space-y-1.5 pt-2">
                {scripts.map((sc) => (
                  <div key={sc.id} className="p-2 rounded border border-slate-200 text-xs flex items-center justify-between gap-2">
                    <div className="truncate">
                      <div className="font-semibold">{sc.name} <span className="font-mono text-[11px] text-slate-400">({sc.interpreter})</span></div>
                      <div className="font-mono text-[11px] text-slate-500 truncate">{sc.body}</div>
                    </div>
                    <div className="flex gap-1.5 shrink-0">
                      <button
                        disabled={busy || getSelectedBatchTargets().length === 0}
                        onClick={async () => {
                          setBusy(true);
                          try {
                            const res = await reqJSON<{ run: any }>(`/api/v1/automation/scripts/${sc.id}/execute`, {
                              method: 'POST',
                              body: JSON.stringify({ targets: getSelectedBatchTargets() }),
                            });
                            flash(res.run.failure_count === 0, `Executed "${sc.name}": ${res.run.success_count}/${res.run.target_count} succeeded.`);
                            loadTabData();
                          } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                        }}
                        className="px-2 py-1 bg-indigo-600 text-white rounded text-[11px] disabled:opacity-40"
                      >
                        Run Selected
                      </button>
                      <button onClick={async () => { await reqJSON(`/api/v1/automation/scripts/${sc.id}`, { method: 'DELETE' }); loadTabData(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>

          {autoRuns.length > 0 && (
            <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
              <h3 className="text-sm font-bold text-slate-900">Recent Batch Runs</h3>
              {autoRuns.slice(0, 6).map((r) => (
                <div key={r.id} className="p-2.5 rounded border border-slate-200 text-xs space-y-1">
                  <div className="flex justify-between font-semibold">
                    <span>{r.ref_name} ({r.kind})</span>
                    <span className={r.failure_count === 0 ? 'text-emerald-600' : 'text-amber-600'}>{r.success_count}/{r.target_count} OK</span>
                  </div>
                  {r.results?.map((res: any, idx: number) => (
                    <pre key={idx} className="bg-slate-900 text-slate-100 rounded p-2 text-[11px] overflow-x-auto">
                      [{res.instance_name} rc={res.return_code} {res.duration_ms}ms] {res.stdout || res.stderr}
                    </pre>
                  ))}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* 5. TRAFFIC QUOTAS & NAT PORT FORWARDS */}
      {sub === 'traffic' && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-bold text-slate-900">Monthly Traffic Quotas (GB/TB)</h3>
              <button
                disabled={busy || !canOperate}
                onClick={async () => {
                  setBusy(true);
                  try {
                    const res = await reqJSON<any>('/api/v1/traffic/evaluate', { method: 'POST', body: '{}' });
                    flash(true, `Evaluated ${res.evaluated} monthly traffic quotas for ${res.month}.`);
                    loadTabData();
                  } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
                }}
                className="px-2.5 py-1 bg-slate-800 text-white rounded text-xs font-semibold"
              >
                Evaluate Now
              </button>
            </div>
            <select value={tqTarget} onChange={(e) => setTqTarget(e.target.value)} className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs">
              {allInstances.map((i) => (
                <option key={i.key} value={i.key}>{i.host_name} / {i.instance_name}</option>
              ))}
            </select>
            <div className="grid grid-cols-3 gap-2">
              <input type="number" min={1} value={tqMonthlyGB} onChange={(e) => setTqMonthlyGB(Number(e.target.value))} placeholder="Monthly GB" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <select value={tqDirection} onChange={(e) => setTqDirection(e.target.value as any)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                <option value="both">Both (RX+TX)</option>
                <option value="egress">Egress only</option>
                <option value="ingress">Ingress only</option>
              </select>
              <select value={tqAction} onChange={(e) => setTqAction(e.target.value as any)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                <option value="warn">Warn only</option>
                <option value="stop">Auto-Stop</option>
                <option value="throttle">Throttle</option>
              </select>
            </div>
            <button
              disabled={busy || !canOperate}
              onClick={async () => {
                setBusy(true);
                try {
                  await reqJSON('/api/v1/traffic/quotas', {
                    method: 'PUT',
                    body: JSON.stringify({ ...parseTarget(tqTarget), monthly_gb: tqMonthlyGB, direction: tqDirection, action: tqAction }),
                  });
                  flash(true, 'Monthly traffic quota saved.');
                  loadTabData();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
            >
              Save Traffic Quota
            </button>
            <div className="space-y-1.5 pt-2">
              {quotas.map((q) => (
                <div key={q.id} className="p-2 rounded border border-slate-200 text-xs flex items-center justify-between">
                  <div>
                    <span className="font-semibold">{q.instance_name}</span> · {q.used_gb} / {q.monthly_gb} GB ({q.used_percent}%) · <span className="uppercase">{q.action}</span>
                  </div>
                  <button onClick={async () => { await reqJSON(`/api/v1/traffic/quotas/${q.id}`, { method: 'DELETE' }); loadTabData(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>
                </div>
              ))}
            </div>
          </div>

          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900">NAT Port Forwarding (Incus Proxy Devices)</h3>
            <select value={pfTarget} onChange={(e) => setPfTarget(e.target.value)} className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs">
              {allInstances.map((i) => (
                <option key={i.key} value={i.key}>{i.host_name} / {i.instance_name}</option>
              ))}
            </select>
            <div className="grid grid-cols-3 gap-2">
              <select value={pfProto} onChange={(e) => setPfProto(e.target.value as any)} className="border border-slate-200 rounded px-2 py-1.5 text-xs">
                <option value="tcp">TCP</option>
                <option value="udp">UDP</option>
              </select>
              <input type="number" value={pfHostPort} onChange={(e) => setPfHostPort(Number(e.target.value))} placeholder="Host Port" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
              <input type="number" value={pfGuestPort} onChange={(e) => setPfGuestPort(Number(e.target.value))} placeholder="Guest Port" className="border border-slate-200 rounded px-2 py-1.5 text-xs" />
            </div>
            <input value={pfDesc} onChange={(e) => setPfDesc(e.target.value)} placeholder="Description (e.g. HTTPS / SSH NAT)" className="w-full border border-slate-200 rounded px-2 py-1.5 text-xs" />
            <label className="flex items-center gap-2 text-xs text-slate-700">
              <input type="checkbox" checked={pfPreserveIP} onChange={(e) => setPfPreserveIP(e.target.checked)} />
              Preserve real client source IP (Incus DNAT mode)
            </label>
            <button
              disabled={busy || !canOperate}
              onClick={async () => {
                setBusy(true);
                try {
                  await reqJSON('/api/v1/port-forwards', {
                    method: 'POST',
                    body: JSON.stringify({
                      ...parseTarget(pfTarget),
                      protocol: pfProto,
                      host_port: pfHostPort,
                      guest_port: pfGuestPort,
                      description: pfDesc,
                      preserve_src_ip: pfPreserveIP,
                    }),
                  });
                  setPfDesc('');
                  flash(true, `NAT port forward ${pfProto.toUpperCase()} :${pfHostPort} → :${pfGuestPort} created.`);
                  loadTabData();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold"
            >
              Add NAT Port Forward
            </button>
            <div className="space-y-1.5 pt-2">
              {forwards.map((f) => (
                <div key={f.id} className="p-2 rounded border border-slate-200 text-xs flex items-center justify-between">
                  <div>
                    <span className="font-mono font-semibold">{f.protocol.toUpperCase()} {f.listen_address}:{f.host_port} → {f.instance_name}:{f.guest_port}</span>
                    {f.description && <span className="text-slate-500 ml-2">({f.description})</span>}
                  </div>
                  <button onClick={async () => { await reqJSON(`/api/v1/port-forwards/${f.id}`, { method: 'DELETE' }); loadTabData(); }} className="p-1 text-rose-600"><Trash2 className="w-3.5 h-3.5" /></button>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* 6. OTA SELF-UPDATE & LINUX INSTALLER */}
      {sub === 'ota' && isAdmin && (
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4">
          <h3 className="text-sm font-bold text-slate-900">1-Click OTA Self-Update (SHA-256 Verified) & Rollback</h3>
          {otaStatus && (
            <div className="grid grid-cols-2 md:grid-cols-4 gap-3 text-xs">
              <div className="p-2.5 rounded bg-slate-50 border border-slate-200"><div className="text-slate-500">Current Version</div><div className="font-mono font-bold">{otaStatus.current_version}</div></div>
              <div className="p-2.5 rounded bg-slate-50 border border-slate-200"><div className="text-slate-500">Platform Asset</div><div className="font-mono font-bold">{otaStatus.asset_name}</div></div>
              <div className="p-2.5 rounded bg-slate-50 border border-slate-200"><div className="text-slate-500">Binary Writable</div><div className="font-bold">{otaStatus.writable ? 'Yes' : 'Read-Only'}</div></div>
              <div className="p-2.5 rounded bg-slate-50 border border-slate-200"><div className="text-slate-500">Rollback Backup (.bak)</div><div className="font-bold">{otaStatus.can_rollback ? 'Available' : 'None'}</div></div>
            </div>
          )}
          <div className="flex flex-wrap gap-2">
            <button
              disabled={busy}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await reqJSON<any>('/api/v1/ops/ota/apply', { method: 'POST', body: JSON.stringify({ dry_run: true }) });
                  setOtaResult(res);
                  flash(true, `Verified release ${res.target_version} manifest (SHA-256: ${res.expected_sha256.slice(0, 16)}…).`);
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-slate-800 text-white rounded text-xs font-semibold"
            >
              Verify Latest Manifest (Dry Run)
            </button>
            <button
              disabled={busy || !otaStatus?.writable}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await reqJSON<any>('/api/v1/ops/ota/apply', { method: 'POST', body: JSON.stringify({ dry_run: false }) });
                  setOtaResult(res);
                  flash(true, res.message);
                  loadTabData();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-teal-600 text-white rounded text-xs font-semibold disabled:opacity-40"
            >
              <RefreshCw className="w-3.5 h-3.5 inline mr-1" />Download, Verify SHA-256 & Install
            </button>
            <button
              disabled={busy || !otaStatus?.can_rollback}
              onClick={async () => {
                setBusy(true);
                try {
                  const res = await reqJSON<any>('/api/v1/ops/ota/rollback', { method: 'POST', body: '{}' });
                  flash(true, res.message);
                  loadTabData();
                } catch (e: any) { flash(false, e.message); } finally { setBusy(false); }
              }}
              className="px-3 py-1.5 bg-amber-600 text-white rounded text-xs font-semibold disabled:opacity-40"
            >
              <RotateCcw className="w-3.5 h-3.5 inline mr-1" />Rollback to .bak
            </button>
          </div>
          {otaResult && (
            <pre className="bg-slate-900 text-slate-100 rounded p-3 text-xs overflow-x-auto">{JSON.stringify(otaResult, null, 2)}</pre>
          )}
          <div className="pt-2 border-t border-slate-200 space-y-1.5">
            <div className="text-xs font-semibold text-slate-700">One-Line Linux Installer / Upgrader</div>
            <div className="flex items-center gap-2">
              <code className="flex-1 bg-slate-900 text-emerald-300 rounded px-3 py-2 text-xs overflow-x-auto">
                curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh
              </code>
              <button
                onClick={() => {
                  navigator.clipboard?.writeText('curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh');
                  flash(true, 'Copied installer command to clipboard.');
                }}
                className="px-2.5 py-2 border border-slate-200 rounded text-xs hover:bg-slate-50"
              >
                <Copy className="w-3.5 h-3.5" />
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
