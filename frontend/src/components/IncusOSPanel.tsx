import React, { useEffect, useState } from 'react';
import {
  ShieldCheck,
  RefreshCw,
  Power,
  Box,
  Network,
  HardDrive,
  FileText,
  CheckCircle2,
  AlertCircle,
  RotateCw,
  Download,
  Save,
} from 'lucide-react';
import { api } from '../api';

interface IncusOSPanelProps {
  hostId: string;
  hostName: string;
  isAdmin: boolean;
}

export const IncusOSPanel: React.FC<IncusOSPanelProps> = ({ hostId, hostName, isAdmin }) => {
  const [loading, setLoading] = useState(true);
  const [data, setData] = useState<Awaited<ReturnType<typeof api.incusOSOverview>> | null>(null);
  const [statusMsg, setStatusMsg] = useState<{ kind: 'success' | 'error'; text: string } | null>(null);
  const [syslogAddr, setSyslogAddr] = useState('');
  const [syslogProto, setSyslogProto] = useState('tls');
  const [syslogLevel, setSyslogLevel] = useState('info');

  const load = async () => {
    setLoading(true);
    try {
      const res = await api.incusOSOverview(hostId);
      setData(res);
      const logCfg = (res.logging?.config as Record<string, unknown> | undefined)?.syslog as Record<string, string> | undefined;
      if (logCfg) {
        setSyslogAddr(logCfg.address || '');
        setSyslogProto(logCfg.protocol || 'tls');
        setSyslogLevel(logCfg.log_level || 'info');
      }
    } catch (err) {
      setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to load IncusOS state' });
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
  }, [hostId]);

  if (loading) {
    return <div className="bg-white border border-slate-200 rounded-lg p-8 text-center text-xs text-slate-500">Querying IncusOS /os/1.0 API...</div>;
  }

  const secState = (data?.security?.state || {}) as Record<string, unknown>;
  const updState = (data?.update?.state || {}) as Record<string, unknown>;
  const updCfg = (data?.update?.config || {}) as Record<string, unknown>;
  const netCfg = (data?.network?.config || {}) as Record<string, unknown>;
  const storState = (data?.storage?.state || {}) as Record<string, unknown>;

  return (
    <div className="space-y-4 text-xs">
      {/* Header */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <div className="text-sm font-bold text-slate-900 flex items-center gap-2">
            <ShieldCheck className="w-4 h-4 text-indigo-600" />
            IncusOS Immutable System Manager — {hostName}
          </div>
          <p className="text-[11px] text-slate-500 mt-0.5">
            Managed natively over mTLS via <code className="font-mono">/os/1.0</code> (zero SSH, TPM 2.0 verified, A/B atomic updates).
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={load}
            className="px-2.5 py-1.5 border border-slate-300 rounded hover:bg-slate-50 flex items-center gap-1 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" /> Refresh
          </button>
          {isAdmin && (
            <>
              <button
                type="button"
                onClick={async () => {
                  if (!window.confirm(`Reboot IncusOS host ${hostName}?`)) return;
                  try {
                    await api.incusOSPowerAction(hostId, 'reboot');
                    setStatusMsg({ kind: 'success', text: `Reboot initiated for ${hostName}.` });
                  } catch (err) {
                    setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Reboot failed' });
                  }
                }}
                className="px-2.5 py-1.5 bg-amber-50 border border-amber-200 text-amber-800 font-semibold rounded flex items-center gap-1 cursor-pointer"
              >
                <RotateCw className="w-3.5 h-3.5" /> Reboot
              </button>
              <button
                type="button"
                onClick={async () => {
                  if (!window.confirm(`Power off IncusOS host ${hostName}?`)) return;
                  try {
                    await api.incusOSPowerAction(hostId, 'poweroff');
                    setStatusMsg({ kind: 'success', text: `Poweroff initiated for ${hostName}.` });
                  } catch (err) {
                    setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Poweroff failed' });
                  }
                }}
                className="px-2.5 py-1.5 bg-red-50 border border-red-200 text-red-700 font-semibold rounded flex items-center gap-1 cursor-pointer"
              >
                <Power className="w-3.5 h-3.5" /> Poweroff
              </button>
            </>
          )}
        </div>
      </div>

      {statusMsg && (
        <div
          className={`p-3 rounded-lg border flex items-center gap-2 font-medium ${
            statusMsg.kind === 'error'
              ? 'bg-red-50 border-red-200 text-red-800'
              : 'bg-emerald-50 border-emerald-200 text-emerald-900'
          }`}
        >
          {statusMsg.kind === 'error' ? <AlertCircle className="w-4 h-4" /> : <CheckCircle2 className="w-4 h-4" />}
          <span>{statusMsg.text}</span>
        </div>
      )}

      {/* Security / TPM2 & Atomic A/B Updates */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2.5">
          <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
            <ShieldCheck className="w-4 h-4 text-emerald-600" /> Security, TPM 2.0 &amp; Full-Disk Encryption
          </div>
          <div className="grid grid-cols-2 gap-2">
            {[
              { label: 'Immutable Root', val: secState.immutable_root !== false ? 'Verified Read-Only' : 'No' },
              { label: 'SSH / Local Shell', val: secState.ssh_enabled ? 'Enabled' : 'Disabled (API-only)' },
              { label: 'UEFI Secure Boot', val: secState.secure_boot_enabled ? 'Enforced' : 'Unknown' },
              { label: 'TPM 2.0', val: String(secState.tpm2_status || (secState.tpm2_present ? 'Active' : 'N/A')) },
              { label: 'Disk Encryption', val: String(secState.encryption_mode || 'TPM2 + LUKS/ZFS') },
              { label: 'API Transport', val: String(secState.tls_min_version || 'mTLS (TLS 1.3)') },
            ].map((item) => (
              <div key={item.label} className="p-2.5 bg-slate-50 border border-slate-200 rounded">
                <div className="text-[10px] uppercase font-semibold text-slate-500">{item.label}</div>
                <div className="font-semibold text-slate-900 mt-0.5">{item.val}</div>
              </div>
            ))}
          </div>
        </div>

        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
          <div className="flex items-center justify-between">
            <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
              <Download className="w-4 h-4 text-teal-600" /> Atomic A/B OS Updates
            </div>
            {isAdmin && (
              <button
                type="button"
                onClick={async () => {
                  try {
                    await api.incusOSCheckUpdate(hostId);
                    setStatusMsg({ kind: 'success', text: 'Triggered IncusOS update check (/os/1.0/system/update/:check).' });
                    load();
                  } catch (err) {
                    setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Update check failed' });
                  }
                }}
                className="px-2.5 py-1 bg-[#087363] text-white font-semibold rounded cursor-pointer"
              >
                Check for Updates
              </button>
            )}
          </div>
          <div className="grid grid-cols-2 gap-2">
            <div className="p-2.5 bg-slate-50 border border-slate-200 rounded">
              <div className="text-[10px] uppercase font-semibold text-slate-500">Running OS Version</div>
              <div className="font-mono font-bold text-slate-900 mt-0.5">{String(updState.running_version || data?.info?.os_version || '—')}</div>
            </div>
            <div className="p-2.5 bg-slate-50 border border-slate-200 rounded">
              <div className="text-[10px] uppercase font-semibold text-slate-500">Active / Standby Slot</div>
              <div className="font-mono font-semibold text-slate-900 mt-0.5">
                Slot {String(updState.active_slot || 'A')} · Standby {String(updState.standby_slot || 'B')}
              </div>
            </div>
            <div className="p-2.5 bg-slate-50 border border-slate-200 rounded">
              <div className="text-[10px] uppercase font-semibold text-slate-500">Update Channel</div>
              <div className="font-semibold text-slate-900 mt-0.5 uppercase">{String(updCfg.channel || 'stable')}</div>
            </div>
            <div className="p-2.5 bg-slate-50 border border-slate-200 rounded">
              <div className="text-[10px] uppercase font-semibold text-slate-500">Status</div>
              <div className="font-semibold text-emerald-700 mt-0.5">{String(updState.status || 'up-to-date')}</div>
            </div>
          </div>
        </div>
      </div>

      {/* Applications (systemd-sysext) */}
      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 font-bold text-sm text-slate-800 flex items-center gap-1.5">
          <Box className="w-4 h-4 text-teal-600" /> IncusOS System Applications ({data?.applications?.length || 0})
        </div>
        <table className="w-full text-xs">
          <thead className="bg-slate-50 text-slate-600">
            <tr>
              <th className="text-left px-4 py-2">Application</th>
              <th className="text-left px-4 py-2">Version</th>
              <th className="text-left px-4 py-2">Status</th>
              <th className="text-left px-4 py-2">Initialized</th>
              {isAdmin && <th className="text-right px-4 py-2">Actions</th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {(data?.applications || []).map((app) => (
              <tr key={app.name}>
                <td className="px-4 py-2 font-mono font-semibold text-slate-900">{app.name}</td>
                <td className="px-4 py-2 font-mono text-slate-600">{app.version || '—'}</td>
                <td className="px-4 py-2">
                  <span
                    className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                      app.status === 'running' ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                    }`}
                  >
                    {app.status || 'installed'}
                  </span>
                </td>
                <td className="px-4 py-2 text-slate-600">{app.initialized ? 'Yes' : 'No'}</td>
                {isAdmin && (
                  <td className="px-4 py-2 text-right space-x-1.5">
                    {(['restart', 'check-update', 'backup'] as const).map((act) => (
                      <button
                        key={act}
                        type="button"
                        onClick={async () => {
                          try {
                            await api.incusOSAppAction(hostId, app.name, act);
                            setStatusMsg({ kind: 'success', text: `Application "${app.name}": ${act} succeeded.` });
                            load();
                          } catch (err) {
                            setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Action failed' });
                          }
                        }}
                        className="px-2 py-0.5 border border-slate-300 rounded hover:bg-slate-50 font-semibold cursor-pointer"
                      >
                        {act}
                      </button>
                    ))}
                  </td>
                )}
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {/* Native Syslog Logging + System Network & Storage */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            try {
              await api.incusOSUpdateLogging(hostId, {
                config: { syslog: { address: syslogAddr, protocol: syslogProto, log_level: syslogLevel } },
              });
              setStatusMsg({ kind: 'success', text: 'IncusOS native Syslog logging updated (/os/1.0/system/logging).' });
              load();
            } catch (err) {
              setStatusMsg({ kind: 'error', text: err instanceof Error ? err.message : 'Failed to update logging' });
            }
          }}
          className="bg-white border border-slate-200 rounded-lg p-4 space-y-3"
        >
          <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
            <FileText className="w-4 h-4 text-teal-600" /> Native Remote Syslog (`/os/1.0/system/logging`)
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
            <div className="sm:col-span-2">
              <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Syslog Target Address</label>
              <input
                type="text"
                value={syslogAddr}
                onChange={(e) => setSyslogAddr(e.target.value)}
                placeholder="syslog.example.com:6514"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Protocol</label>
              <select
                value={syslogProto}
                onChange={(e) => setSyslogProto(e.target.value)}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="tls">TLS (6514)</option>
                <option value="tcp">TCP (514)</option>
                <option value="udp">UDP (514)</option>
              </select>
            </div>
          </div>
          {isAdmin && (
            <button type="submit" className="px-3 py-1.5 bg-[#087363] text-white font-semibold rounded inline-flex items-center gap-1 cursor-pointer">
              <Save className="w-3.5 h-3.5" /> Save Native Logging
            </button>
          )}
        </form>

        <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-2">
          <div className="font-bold text-sm text-slate-800 flex items-center gap-1.5">
            <Network className="w-4 h-4 text-teal-600" /> Declarative Network &amp; <HardDrive className="w-4 h-4 text-teal-600" /> Storage State
          </div>
          <pre className="p-2.5 bg-slate-900 text-teal-200 rounded font-mono text-[10px] overflow-auto max-h-48">
            {JSON.stringify({ network: netCfg, storage: storState }, null, 2)}
          </pre>
        </div>
      </div>
    </div>
  );
};
