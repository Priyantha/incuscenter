import React, { useEffect, useState } from 'react';
import {
  Plus,
  Pencil,
  Trash2,
  Server,
  Users,
  Shield,
  FileText,
  KeyRound,
  CheckCircle2,
  XCircle,
  Wifi,
  Download,
  HardDrive,
  Play,
} from 'lucide-react';
import { api, formatBytes, formatRelativeTime } from '../api';
import { ScopedGrantsPanel } from './ScopedGrantsPanel';
import { APITokensPanel } from './APITokensPanel';
import type {
  AuditEntry,
  HostRecord,
  HostSnapshot,
  OIDCConfig,
  ProbeResult,
  Role,
  SessionInfo,
  SystemBackupConfig,
  TransportType,
  User,
} from '../types';

interface AdminViewsProps {
  section: 'hosts' | 'users' | 'audit';
  userRole: Role;
  snapshots: HostSnapshot[];
  onRefreshInventory: () => void;
}

export const AdminViews: React.FC<AdminViewsProps> = ({
  section,
  userRole,
  snapshots,
  onRefreshInventory,
}) => {
  const isAdmin = userRole === 'admin';

  // Host form state (shared for create & edit)
  const [showHostForm, setShowHostForm] = useState(false);
  const [editingHostId, setEditingHostId] = useState<string | null>(null);
  const [hostName, setHostName] = useState('');
  const [location, setLocation] = useState('OVH Roubaix');
  const [envTag, setEnvTag] = useState('production');
  const [description, setDescription] = useState('');
  const [transport, setTransport] = useState<TransportType>('ssh_unix');
  const [endpoint, setEndpoint] = useState('');
  const [sshUser, setSshUser] = useState('incus');
  const [socketPath, setSocketPath] = useState('/var/lib/incus/unix.socket');
  const [sshKey, setSshKey] = useState('');
  const [sshFingerprint, setSshFingerprint] = useState('');
  const [clientCert, setClientCert] = useState('');
  const [clientKey, setClientKey] = useState('');
  const [tlsFingerprint, setTlsFingerprint] = useState('');
  const [enabled, setEnabled] = useState(true);
  const [probe, setProbe] = useState<ProbeResult | null>(null);
  const [hostMsg, setHostMsg] = useState('');

  const resetHostForm = () => {
    setEditingHostId(null);
    setHostName('');
    setLocation('OVH Roubaix');
    setEnvTag('production');
    setDescription('');
    setTransport('ssh_unix');
    setEndpoint('');
    setSshUser('incus');
    setSocketPath('/var/lib/incus/unix.socket');
    setSshKey('');
    setSshFingerprint('');
    setClientCert('');
    setClientKey('');
    setTlsFingerprint('');
    setEnabled(true);
    setProbe(null);
    setHostMsg('');
  };

  const openCreateHost = () => {
    resetHostForm();
    setShowHostForm(true);
  };

  const openEditHost = (h: HostRecord) => {
    setEditingHostId(h.id);
    setHostName(h.name);
    setLocation(h.location || '');
    setEnvTag(h.environment_tag || 'production');
    setDescription(h.description || '');
    setTransport(h.transport_type);
    setEndpoint(h.endpoint);
    setSshUser(h.ssh_user || 'root');
    setSocketPath(h.socket_path || '/var/lib/incus/unix.socket');
    setSshKey('');
    setSshFingerprint(h.ssh_host_key_fingerprint || '');
    setClientCert('');
    setClientKey('');
    setTlsFingerprint(h.tls_cert_fingerprint || '');
    setEnabled(h.enabled);
    setProbe(null);
    setHostMsg('');
    setShowHostForm(true);
  };

  // Users, sessions, audit
  const [users, setUsers] = useState<User[]>([]);
  const [sessions, setSessions] = useState<SessionInfo[]>([]);
  const [effectivePerms, setEffectivePerms] = useState<Record<string, boolean>>({});
  const [auditEntries, setAuditEntries] = useState<AuditEntry[]>([]);
  const [auditChain, setAuditChain] = useState<{ valid: boolean; checked_rows: number; legacy_unhashed: number; tip_hash?: string; failure_reason?: string } | null>(null);
  const [newUser, setNewUser] = useState({ username: '', display_name: '', password: '', role: 'operator' as Role });
  const [userMsg, setUserMsg] = useState('');
  const [oidc, setOidc] = useState<OIDCConfig>({
    enabled: false,
    provider_name: 'SSO (OIDC)',
    issuer_url: '',
    client_id: '',
    has_client_secret: false,
    redirect_url: '',
    default_role: 'viewer',
    auto_create_users: false,
  });
  const [oidcSecret, setOidcSecret] = useState('');
  const [oidcMsg, setOidcMsg] = useState('');
  const [sysBackup, setSysBackup] = useState<SystemBackupConfig>({
    enabled: false,
    destination_type: 'local',
    interval_hours: 24,
    keep_last: 14,
    local_path: '/var/lib/incuscenter/backups',
    sftp_host: '',
    sftp_user: 'root',
    sftp_path: '/var/backups/incuscenter',
    s3_endpoint: '',
    s3_region: 'us-east-1',
    s3_bucket: '',
    s3_prefix: 'incuscenter-backups/',
    s3_access_key: '',
    has_secret: false,
    last_status: 'never',
    last_size_bytes: 0,
  });
  const [backupSecret, setBackupSecret] = useState('');
  const [backupMsg, setBackupMsg] = useState('');
  const [backupBusy, setBackupBusy] = useState(false);
  const [requireTotpLocal, setRequireTotpLocal] = useState(false);

  const loadUsersAndSessions = async () => {
    if (!isAdmin) return;
    try {
      const [uRes, sRes, oRes, bRes, pRes, tRes] = await Promise.all([
        api.users(),
        api.sessions(),
        api.getOIDCConfig(),
        api.getSystemBackupConfig(),
        api.effectivePermissions(),
        api.getTotpPolicy(),
      ]);
      setUsers(uRes.users || []);
      setSessions(sRes.sessions || []);
      if (oRes.oidc) setOidc(oRes.oidc);
      if (bRes.config) setSysBackup(bRes.config);
      if (pRes.permissions) setEffectivePerms(pRes.permissions);
      setRequireTotpLocal(Boolean(tRes.require_totp_local));
    } catch {
      /* ignore */
    }
  };

  const handleSaveSysBackup = async (e: React.FormEvent) => {
    e.preventDefault();
    setBackupMsg('');
    try {
      const res = await api.saveSystemBackupConfig({
        ...sysBackup,
        secret: backupSecret.trim() || undefined,
      });
      setSysBackup(res.config);
      setBackupSecret('');
      setBackupMsg('Automated IncusCenter self-backup policy saved.');
    } catch (err) {
      setBackupMsg(err instanceof Error ? err.message : 'Failed to save backup policy');
    }
  };

  const handleRunSysBackup = async () => {
    setBackupBusy(true);
    setBackupMsg('');
    try {
      const res = await api.runSystemBackupNow();
      setSysBackup(res.config);
      setBackupMsg(`Backup uploaded to ${res.destination} (${formatBytes(res.size_bytes)}).`);
    } catch (err) {
      setBackupMsg(err instanceof Error ? err.message : 'Backup run failed');
    } finally {
      setBackupBusy(false);
    }
  };

  const handleDownloadSysBackup = async () => {
    setBackupBusy(true);
    setBackupMsg('');
    try {
      const resp = await fetch('/api/v1/system/backup/download', { method: 'POST', credentials: 'include' });
      if (!resp.ok) throw new Error(await resp.text());
      const blob = await resp.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `incuscenter-backup-${new Date().toISOString().slice(0, 10)}.db.gz`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      setBackupMsg('Consistent SQLite snapshot downloaded (.db.gz).');
    } catch (err) {
      setBackupMsg(err instanceof Error ? err.message : 'Download failed');
    } finally {
      setBackupBusy(false);
    }
  };

  const handleSaveOIDC = async (e: React.FormEvent) => {
    e.preventDefault();
    setOidcMsg('');
    try {
      const res = await api.updateOIDCConfig({
        ...oidc,
        client_secret: oidcSecret.trim() || undefined,
      });
      setOidc(res.oidc);
      setOidcSecret('');
      setOidcMsg('OIDC / SSO configuration saved.');
    } catch (err) {
      setOidcMsg(err instanceof Error ? err.message : 'Failed to save OIDC config');
    }
  };

  const loadAudit = async () => {
    try {
      const res = await api.audit(100);
      setAuditEntries(res.entries || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    if (section === 'users') loadUsersAndSessions();
    if (section === 'audit') loadAudit();
  }, [section]);

  const buildHostPayload = () => {
    const credentials: Record<string, string> = {};
    if (transport === 'ssh_unix' && sshKey.trim()) {
      credentials.ssh_private_key_pem = sshKey;
    } else if (transport === 'mtls' && (clientCert.trim() || clientKey.trim())) {
      credentials.client_cert_pem = clientCert;
      credentials.client_key_pem = clientKey;
    }
    return {
      ...(editingHostId ? { host_id: editingHostId } : {}),
      name: hostName,
      location,
      environment_tag: envTag,
      description,
      transport_type: transport,
      endpoint,
      ssh_user: sshUser,
      ssh_host_key_fingerprint: sshFingerprint,
      tls_cert_fingerprint: tlsFingerprint,
      socket_path: socketPath,
      enabled,
      credentials,
    };
  };

  const handleProbe = async () => {
    setProbe(null);
    setHostMsg('');
    try {
      const res = await api.probeHost(buildHostPayload());
      setProbe(res);
      if (res.observed_fingerprint) {
        if (transport === 'ssh_unix' && !sshFingerprint) setSshFingerprint(res.observed_fingerprint);
        if (transport === 'mtls' && !tlsFingerprint) setTlsFingerprint(res.observed_fingerprint);
      }
    } catch (err) {
      setHostMsg(err instanceof Error ? err.message : 'Probe failed');
    }
  };

  const handleSaveHost = async (e: React.FormEvent) => {
    e.preventDefault();
    setHostMsg('');
    try {
      if (editingHostId) {
        await api.updateHost(editingHostId, buildHostPayload());
      } else {
        await api.createHost(buildHostPayload());
      }
      setShowHostForm(false);
      resetHostForm();
      onRefreshInventory();
    } catch (err) {
      setHostMsg(err instanceof Error ? err.message : editingHostId ? 'Failed to update host' : 'Failed to create host');
    }
  };

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    setUserMsg('');
    try {
      await api.createUser(newUser.username, newUser.display_name, newUser.password, newUser.role);
      setNewUser({ username: '', display_name: '', password: '', role: 'operator' });
      setUserMsg('User created.');
      loadUsersAndSessions();
    } catch (err) {
      setUserMsg(err instanceof Error ? err.message : 'Failed to create user');
    }
  };

  if (section === 'hosts') {
    return (
      <div className="space-y-4">
        <div className="bg-white border border-slate-200 rounded-lg p-4 flex items-center justify-between">
          <div>
            <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
              <Server className="w-5 h-5 text-teal-600" /> Managed Incus Hosts
            </h2>
            <p className="text-xs text-slate-500">
              Connect standalone or clustered Incus 7.x hosts via SSH Unix-socket (no public port 8443) or mTLS HTTPS.
            </p>
          </div>
          {isAdmin && (
            <button
              onClick={() => (showHostForm && !editingHostId ? setShowHostForm(false) : openCreateHost())}
              className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
            >
              <Plus className="w-4 h-4" /> Add Host
            </button>
          )}
        </div>

        {showHostForm && isAdmin && (
          <form onSubmit={handleSaveHost} className="bg-white border border-teal-200 rounded-lg p-5 space-y-4 shadow-sm">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-bold text-slate-900">
                {editingHostId ? `Edit Host — ${hostName}` : 'Register New Incus Host'}
              </h3>
              {editingHostId && (
                <label className="inline-flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={enabled}
                    onChange={(e) => setEnabled(e.target.checked)}
                    className="rounded border-slate-300"
                  />
                  Polling enabled
                </label>
              )}
            </div>
            {hostMsg && <div className="text-xs text-red-700 bg-red-50 p-2.5 rounded border border-red-200">{hostMsg}</div>}

            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Host Name</label>
                <input
                  required
                  value={hostName}
                  onChange={(e) => setHostName(e.target.value)}
                  placeholder="incus01.example.com"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Transport</label>
                <select
                  value={transport}
                  onChange={(e) => {
                    const next = e.target.value as TransportType;
                    setTransport(next);
                    if (next === 'demo' && !endpoint.startsWith('demo://')) {
                      const slug = (hostName.trim() || 'demo-host').replace(/[^a-zA-Z0-9.-]/g, '');
                      setEndpoint(`demo://${slug}?os=ubuntu`);
                    }
                  }}
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                >
                  <option value="ssh_unix">SSH → /var/lib/incus/unix.socket (Recommended)</option>
                  <option value="mtls">Direct mTLS HTTPS (:8443)</option>
                  <option value="demo">Demo Simulator</option>
                </select>
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">
                  {transport === 'demo' ? 'Simulated Demo OS' : 'Endpoint'}
                </label>
                {transport === 'demo' ? (
                  <select
                    value={
                      endpoint.includes('os=incusos')
                        ? 'incusos'
                        : endpoint.includes('os=debian')
                          ? 'debian'
                          : 'ubuntu'
                    }
                    onChange={(e) => {
                      const slug = (hostName.trim() || 'demo-host').replace(/[^a-zA-Z0-9.-]/g, '');
                      setEndpoint(`demo://${slug}?os=${e.target.value}`);
                    }}
                    className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md bg-white"
                  >
                    <option value="ubuntu">Ubuntu 26.04 LTS (Demo)</option>
                    <option value="debian">Debian 13 trixie (Demo)</option>
                    <option value="incusos">IncusOS Immutable Appliance (Demo /os/1.0)</option>
                  </select>
                ) : (
                  <input
                    required
                    value={endpoint}
                    onChange={(e) => setEndpoint(e.target.value)}
                    placeholder={transport === 'ssh_unix' ? 'incus01.example.com:22' : 'https://10.10.0.10:8443'}
                    className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                  />
                )}
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Location / Datacenter</label>
                <input
                  value={location}
                  onChange={(e) => setLocation(e.target.value)}
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Environment Tag</label>
                <input
                  value={envTag}
                  onChange={(e) => setEnvTag(e.target.value)}
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Description</label>
                <input
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                />
              </div>
            </div>

            {transport === 'ssh_unix' && (
              <div className="space-y-3 p-3 bg-slate-50 rounded border border-slate-200">
                <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
                  <div>
                    <label className="block text-xs font-semibold text-slate-600 mb-1">SSH User</label>
                    <input
                      value={sshUser}
                      onChange={(e) => setSshUser(e.target.value)}
                      className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md bg-white"
                    />
                  </div>
                  <div>
                    <div className="flex items-center justify-between mb-1">
                      <label className="block text-xs font-semibold text-slate-600">Remote Unix Socket</label>
                      <div className="flex gap-1">
                        <button
                          type="button"
                          onClick={() => setSocketPath('/var/lib/incus/unix.socket')}
                          className="px-1.5 py-0.5 text-[10px] rounded border border-slate-300 bg-white hover:bg-slate-100 font-semibold text-teal-800 cursor-pointer"
                        >
                          Incus
                        </button>
                        <button
                          type="button"
                          onClick={() => setSocketPath('/var/snap/lxd/common/lxd/unix.socket')}
                          className="px-1.5 py-0.5 text-[10px] rounded border border-slate-300 bg-white hover:bg-slate-100 font-semibold text-amber-800 cursor-pointer"
                        >
                          LXD (Snap)
                        </button>
                      </div>
                    </div>
                    <input
                      value={socketPath}
                      onChange={(e) => setSocketPath(e.target.value)}
                      className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md bg-white font-mono"
                    />
                  </div>
                  <div>
                    <label className="block text-xs font-semibold text-slate-600 mb-1">SSH Host Key Fingerprint (Pinned)</label>
                    <input
                      value={sshFingerprint}
                      onChange={(e) => setSshFingerprint(e.target.value)}
                      placeholder="SHA256:... (click Test Connection to fetch)"
                      className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md bg-white font-mono"
                    />
                  </div>
                </div>
                <div>
                  <label className="block text-xs font-semibold text-slate-600 mb-1">
                    {editingHostId
                      ? 'SSH Private Key (leave empty to keep existing key or default server key)'
                      : 'SSH Private Key (optional — leave empty to use server key /etc/incuscenter/id_ed25519_incuscenter)'}
                  </label>
                  <textarea
                    rows={3}
                    value={sshKey}
                    onChange={(e) => setSshKey(e.target.value)}
                    placeholder="Leave empty to use default server SSH key, or paste a custom PEM key..."
                    className="w-full px-3 py-1.5 text-xs font-mono border border-slate-300 rounded-md bg-white"
                  />
                </div>
              </div>
            )}

            {transport === 'mtls' && (
              <div className="space-y-3 p-3 bg-slate-50 rounded border border-slate-200">
                <div>
                  <label className="block text-xs font-semibold text-slate-600 mb-1">Pinned Server TLS Fingerprint</label>
                  <input
                    value={tlsFingerprint}
                    onChange={(e) => setTlsFingerprint(e.target.value)}
                    placeholder="SHA256:... (click Test Connection to fetch)"
                    className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md bg-white font-mono"
                  />
                </div>
                <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                  <div>
                    <label className="block text-xs font-semibold text-slate-600 mb-1">Client Certificate (PEM)</label>
                    <textarea
                      rows={3}
                      value={clientCert}
                      onChange={(e) => setClientCert(e.target.value)}
                      className="w-full px-3 py-1.5 text-xs font-mono border border-slate-300 rounded-md bg-white"
                    />
                  </div>
                  <div>
                    <label className="block text-xs font-semibold text-slate-600 mb-1">Client Private Key (PEM)</label>
                    <textarea
                      rows={3}
                      value={clientKey}
                      onChange={(e) => setClientKey(e.target.value)}
                      className="w-full px-3 py-1.5 text-xs font-mono border border-slate-300 rounded-md bg-white"
                    />
                  </div>
                </div>
              </div>
            )}

            {probe && (
              <div
                className={`p-3 rounded text-xs border ${
                  probe.reachable
                    ? 'bg-emerald-50 border-emerald-200 text-emerald-900'
                    : 'bg-red-50 border-red-200 text-red-900'
                }`}
              >
                {probe.reachable ? (
                  <div className="space-y-1">
                    <div className="font-semibold flex items-center gap-1.5">
                      <CheckCircle2 className="w-4 h-4" /> Connection succeeded — Incus {probe.incus_version} ({probe.os_name}) ·{' '}
                      {probe.api_extensions_count} API extensions
                    </div>
                    {probe.observed_fingerprint && (
                      <div className="font-mono">Observed fingerprint: {probe.observed_fingerprint}</div>
                    )}
                  </div>
                ) : (
                  <div className="flex items-center gap-1.5">
                    <XCircle className="w-4 h-4" /> {probe.error}
                  </div>
                )}
              </div>
            )}

            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={handleProbe}
                className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 text-slate-700 cursor-pointer"
              >
                <Wifi className="w-3.5 h-3.5" /> Test Connection & Fetch Fingerprint
              </button>
              <button
                type="submit"
                className="inline-flex items-center gap-1.5 px-4 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
              >
                {editingHostId ? 'Update Host' : 'Save Host'}
              </button>
              <button
                type="button"
                onClick={() => {
                  setShowHostForm(false);
                  resetHostForm();
                }}
                className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md border border-slate-300 bg-white hover:bg-slate-50 text-slate-600 cursor-pointer"
              >
                Cancel
              </button>
            </div>
          </form>
        )}

        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
              <tr>
                <th className="text-left px-4 py-2.5">Host</th>
                <th className="text-left px-4 py-2.5">Transport</th>
                <th className="text-left px-4 py-2.5">Endpoint</th>
                <th className="text-left px-4 py-2.5">Version</th>
                <th className="text-left px-4 py-2.5">Status</th>
                <th className="text-left px-4 py-2.5">Last Seen</th>
                {isAdmin && <th className="text-right px-4 py-2.5">Actions</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {snapshots.map(({ host }) => (
                <tr key={host.id}>
                  <td className="px-4 py-2.5 font-semibold text-slate-900">{host.name}</td>
                  <td className="px-4 py-2.5 font-mono">{host.transport_type}</td>
                  <td className="px-4 py-2.5 font-mono text-slate-600">{host.endpoint}</td>
                  <td className="px-4 py-2.5 font-mono">{host.incus_version || '—'}</td>
                  <td className="px-4 py-2.5">
                    <span
                      className={`px-2 py-0.5 rounded-full font-semibold ${
                        host.status === 'online' ? 'bg-emerald-100 text-emerald-800' : 'bg-red-100 text-red-800'
                      }`}
                    >
                      {host.status}
                    </span>
                  </td>
                  <td className="px-4 py-2.5 text-slate-500">{formatRelativeTime(host.last_seen_at)}</td>
                  {isAdmin && (
                    <td className="px-4 py-2.5 text-right whitespace-nowrap">
                      <button
                        onClick={() => openEditHost(host)}
                        className="text-slate-600 hover:text-teal-700 p-1 mr-1 cursor-pointer"
                        title="Edit host"
                      >
                        <Pencil className="w-4 h-4" />
                      </button>
                      <button
                        onClick={async () => {
                          if (window.confirm(`Remove host ${host.name} from IncusCenter?`)) {
                            await api.deleteHost(host.id);
                            onRefreshInventory();
                          }
                        }}
                        className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                        title="Remove host"
                      >
                        <Trash2 className="w-4 h-4" />
                      </button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        {/* OIDC / SSO Authentication (ID01) */}
        <form onSubmit={handleSaveOIDC} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <Shield className="w-4 h-4 text-teal-600" /> OIDC / Single Sign-On
              </h3>
              <p className="text-slate-500">
                Connect Authentik, Keycloak, Authelia, Entra ID, or Google Workspace via OpenID Connect + PKCE.
              </p>
            </div>
            <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer">
              <input
                type="checkbox"
                checked={oidc.enabled}
                onChange={(e) => setOidc({ ...oidc, enabled: e.target.checked })}
              />
              Enable OIDC Login
            </label>
          </div>
          {oidcMsg && <div className="text-teal-800 bg-teal-50 border border-teal-200 px-3 py-1.5 rounded">{oidcMsg}</div>}
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Provider Button Name</label>
              <input
                value={oidc.provider_name}
                onChange={(e) => setOidc({ ...oidc, provider_name: e.target.value })}
                placeholder="Authentik / Keycloak"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
            </div>
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-600 mb-1">Issuer URL (Discovery Base)</label>
              <input
                value={oidc.issuer_url}
                onChange={(e) => setOidc({ ...oidc, issuer_url: e.target.value })}
                placeholder="https://auth.example.com/application/o/incuscenter"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Client ID</label>
              <input
                value={oidc.client_id}
                onChange={(e) => setOidc({ ...oidc, client_id: e.target.value })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">
                Client Secret {oidc.has_client_secret ? '(stored in vault — leave empty to keep)' : '(optional for public PKCE)'}
              </label>
              <input
                type="password"
                value={oidcSecret}
                onChange={(e) => setOidcSecret(e.target.value)}
                placeholder="••••••••"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Default Role (auto-provision)</label>
              <select
                value={oidc.default_role}
                onChange={(e) => setOidc({ ...oidc, default_role: e.target.value as Role })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="viewer">Viewer</option>
                <option value="operator">Operator</option>
                <option value="admin">Admin</option>
              </select>
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <label className="inline-flex items-center gap-2 font-medium text-slate-700 cursor-pointer">
              <input
                type="checkbox"
                checked={oidc.auto_create_users}
                onChange={(e) => setOidc({ ...oidc, auto_create_users: e.target.checked })}
              />
              Auto-provision new users on first SSO sign-in (Callback URL:{' '}
              <code className="font-mono bg-slate-100 px-1 rounded">
                {window.location.origin}/api/v1/auth/oidc/callback
              </code>
              )
            </label>
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save OIDC Settings
            </button>
          </div>
        </form>

        {/* IncusCenter Self-Backup & Automated Off-Host Schedule (VC09) */}
        <form onSubmit={handleSaveSysBackup} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <HardDrive className="w-4 h-4 text-teal-600" /> IncusCenter Self-Backup & Automated Schedule
              </h3>
              <p className="text-slate-500">
                Consistent online SQLite backup (<code className="font-mono">VACUUM INTO</code> + gzip) — download
                instantly or schedule automated uploads to Local Mount, SSH/SFTP, or S3 Object Storage.
              </p>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={backupBusy}
                onClick={handleDownloadSysBackup}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" /> Download Now (.db.gz)
              </button>
              <button
                type="button"
                disabled={backupBusy}
                onClick={handleRunSysBackup}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 font-semibold text-teal-800 cursor-pointer"
              >
                <Play className="w-3.5 h-3.5" /> Run Scheduled Target Now
              </button>
            </div>
          </div>

          {backupMsg && (
            <div className="text-teal-900 bg-teal-50 border border-teal-200 px-3 py-1.5 rounded">{backupMsg}</div>
          )}

          {sysBackup.last_status !== 'never' && (
            <div className="flex flex-wrap items-center gap-4 bg-slate-50 border border-slate-200 rounded px-3 py-2 text-[11px]">
              <span>
                Last run: <strong>{formatRelativeTime(sysBackup.last_run_at)}</strong>
              </span>
              <span>
                Status:{' '}
                <strong className={sysBackup.last_status === 'succeeded' ? 'text-emerald-700' : 'text-red-700'}>
                  {sysBackup.last_status}
                </strong>
              </span>
              {sysBackup.last_size_bytes > 0 && <span>Size: {formatBytes(sysBackup.last_size_bytes)}</span>}
              {sysBackup.last_file && <span className="font-mono text-slate-600 truncate">{sysBackup.last_file}</span>}
              {sysBackup.last_error && <span className="text-red-600">{sysBackup.last_error}</span>}
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
            <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer pb-2">
              <input
                type="checkbox"
                checked={sysBackup.enabled}
                onChange={(e) => setSysBackup({ ...sysBackup, enabled: e.target.checked })}
              />
              Automated schedule enabled
            </label>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Destination Type</label>
              <select
                value={sysBackup.destination_type}
                onChange={(e) =>
                  setSysBackup({ ...sysBackup, destination_type: e.target.value as 'local' | 'sftp' | 's3' })
                }
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="local">Local Directory / NFS Mount</option>
                <option value="sftp">Remote SSH / SFTP Server</option>
                <option value="s3">S3-Compatible Object Storage (OVH / MinIO / AWS)</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Interval</label>
              <select
                value={sysBackup.interval_hours}
                onChange={(e) => setSysBackup({ ...sysBackup, interval_hours: Number(e.target.value) })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value={6}>Every 6 hours</option>
                <option value={12}>Every 12 hours</option>
                <option value={24}>Daily (24 hours)</option>
                <option value={168}>Weekly (7 days)</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Retention (keep last N)</label>
              <input
                type="number"
                min={1}
                max={365}
                value={sysBackup.keep_last}
                onChange={(e) => setSysBackup({ ...sysBackup, keep_last: Number(e.target.value) })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
            </div>
          </div>

          {sysBackup.destination_type === 'local' && (
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Local Target Directory / Mount Path</label>
              <input
                value={sysBackup.local_path}
                onChange={(e) => setSysBackup({ ...sysBackup, local_path: e.target.value })}
                placeholder="/var/lib/incuscenter/backups"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
          )}

          {sysBackup.destination_type === 'sftp' && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">SSH Host (:port)</label>
                <input
                  value={sysBackup.sftp_host}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_host: e.target.value })}
                  placeholder="backup.example.nl:22"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">SSH User</label>
                <input
                  value={sysBackup.sftp_user}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_user: e.target.value })}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Remote Directory</label>
                <input
                  value={sysBackup.sftp_path}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_path: e.target.value })}
                  placeholder="/var/backups/incuscenter"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div className="md:col-span-3">
                <label className="block font-semibold text-slate-600 mb-1">
                  SSH Private Key (PEM) or Password{' '}
                  {sysBackup.has_secret
                    ? '(stored in vault — leave empty to keep)'
                    : '(leave empty to use server key /etc/incuscenter/id_ed25519_incuscenter)'}
                </label>
                <textarea
                  rows={2}
                  value={backupSecret}
                  onChange={(e) => setBackupSecret(e.target.value)}
                  placeholder="Optional custom PEM key or password..."
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
          )}

          {sysBackup.destination_type === 's3' && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">S3 Endpoint URL</label>
                <input
                  value={sysBackup.s3_endpoint}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_endpoint: e.target.value })}
                  placeholder="https://s3.gra.io.cloud.ovh.net"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Region</label>
                <input
                  value={sysBackup.s3_region}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_region: e.target.value })}
                  placeholder="gra"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Bucket</label>
                <input
                  value={sysBackup.s3_bucket}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_bucket: e.target.value })}
                  placeholder="my-incus-backups"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Key Prefix</label>
                <input
                  value={sysBackup.s3_prefix}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_prefix: e.target.value })}
                  placeholder="incuscenter/"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Access Key ID</label>
                <input
                  value={sysBackup.s3_access_key}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_access_key: e.target.value })}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">
                  Secret Access Key {sysBackup.has_secret ? '(stored in vault)' : ''}
                </label>
                <input
                  type="password"
                  value={backupSecret}
                  onChange={(e) => setBackupSecret(e.target.value)}
                  placeholder="••••••••"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
          )}

          <div className="flex justify-end pt-1">
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save Backup Policy
            </button>
          </div>
        </form>
      </div>
    );
  }

  if (section === 'users') {
    if (!isAdmin) {
      return (
        <div className="bg-white border border-slate-200 rounded-lg p-6 text-sm text-slate-600">
          Administrator role required to manage users and active sessions.
        </div>
      );
    }
    return (
      <div className="space-y-4">
        <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
          <form onSubmit={handleCreateUser} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h3 className="text-sm font-bold text-slate-900 flex items-center gap-2">
              <Users className="w-4 h-4 text-teal-600" /> Create User (RBAC)
            </h3>
            {userMsg && <div className="text-xs text-teal-800 bg-teal-50 p-2 rounded">{userMsg}</div>}
            <input
              required
              placeholder="Username"
              value={newUser.username}
              onChange={(e) => setNewUser({ ...newUser, username: e.target.value })}
              className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
            />
            <input
              placeholder="Display Name"
              value={newUser.display_name}
              onChange={(e) => setNewUser({ ...newUser, display_name: e.target.value })}
              className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
            />
            <input
              required
              type="password"
              minLength={8}
              placeholder="Password (min 8 chars)"
              value={newUser.password}
              onChange={(e) => setNewUser({ ...newUser, password: e.target.value })}
              className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
            />
            <select
              value={newUser.role}
              onChange={(e) => setNewUser({ ...newUser, role: e.target.value as Role })}
              className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
            >
              <option value="viewer">Viewer (Read-only)</option>
              <option value="operator">Operator (Manage Workloads)</option>
              <option value="admin">Admin (Full Control)</option>
            </select>
            <button
              type="submit"
              className="w-full py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
            >
              Create User
            </button>
          </form>

          <div className="lg:col-span-2 bg-white border border-slate-200 rounded-lg overflow-hidden">
            <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800 flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Shield className="w-4 h-4 text-teal-600" /> Portal Accounts ({users.length})
              </div>
              <label className="flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                <input
                  type="checkbox"
                  checked={requireTotpLocal}
                  onChange={async (e) => {
                    const next = e.target.checked;
                    try {
                      await api.updateTotpPolicy(next);
                      setRequireTotpLocal(next);
                      setUserMsg(next ? '2FA is now required for all local logins.' : '2FA requirement disabled.');
                    } catch (err) {
                      setUserMsg(err instanceof Error ? err.message : 'Failed to update 2FA policy');
                    }
                  }}
                />
                Require 2FA (TOTP) for local users
              </label>
            </div>
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600">
                <tr>
                  <th className="text-left px-4 py-2">Username</th>
                  <th className="text-left px-4 py-2">Role</th>
                  <th className="text-left px-4 py-2">Status</th>
                  <th className="text-left px-4 py-2">2FA</th>
                  <th className="text-left px-4 py-2">Last Login</th>
                  <th className="text-right px-4 py-2">Password</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {users.map((u) => (
                  <tr key={u.id}>
                    <td className="px-4 py-2 font-semibold text-slate-900">
                      {u.username} <span className="font-normal text-slate-500">({u.display_name})</span>
                      <button
                        type="button"
                        onClick={async () => {
                          const next = window.prompt(
                            `OIDC subject for ${u.username}. Leave empty to unlink.`,
                            u.oidc_sub || '',
                          );
                          if (next === null) return;
                          try {
                            await api.bindUserOIDCSub(u.id, next.trim());
                            setUserMsg(next.trim() ? `Linked SSO subject for ${u.username}.` : `Cleared SSO subject for ${u.username}.`);
                            loadUsersAndSessions();
                          } catch (err) {
                            setUserMsg(err instanceof Error ? err.message : 'Failed to link SSO subject');
                          }
                        }}
                        className="ml-2 text-[10px] text-teal-700 hover:underline cursor-pointer"
                        title={u.oidc_sub || 'Not linked'}
                      >
                        {u.oidc_sub ? 'SSO linked' : 'Link SSO'}
                      </button>
                    </td>
                    <td className="px-4 py-2">
                      <select
                        value={u.role}
                        onChange={async (e) => {
                          const nextRole = e.target.value as Role;
                          try {
                            await api.updateUser(u.id, u.display_name, nextRole, u.is_active);
                            setUserMsg(`Updated role for ${u.username} to ${nextRole}.`);
                            loadUsersAndSessions();
                          } catch (err) {
                            setUserMsg(err instanceof Error ? err.message : 'Failed to update role');
                          }
                        }}
                        className="px-2 py-0.5 text-xs uppercase font-semibold text-teal-800 border border-slate-300 rounded bg-white cursor-pointer"
                        title="Change user role"
                      >
                        {u.tenant_id ? (
                          <>
                            <option value="tenant_user">Tenant User</option>
                            <option value="tenant_admin">Tenant Admin</option>
                          </>
                        ) : (
                          <>
                            <option value="viewer">Viewer</option>
                            <option value="operator">Operator</option>
                            <option value="admin">Admin</option>
                          </>
                        )}
                      </select>
                    </td>
                    <td className="px-4 py-2">
                      <button
                        type="button"
                        onClick={async () => {
                          try {
                            await api.updateUser(u.id, u.display_name, u.role, !u.is_active);
                            setUserMsg(`${u.username} ${!u.is_active ? 'enabled' : 'disabled'}.`);
                            loadUsersAndSessions();
                          } catch (err) {
                            setUserMsg(err instanceof Error ? err.message : 'Failed to update account');
                          }
                        }}
                        className={`px-2 py-0.5 rounded-full text-[11px] font-semibold cursor-pointer ${
                          u.is_active
                            ? 'bg-emerald-100 text-emerald-800 hover:bg-emerald-200'
                            : 'bg-red-100 text-red-700 hover:bg-red-200'
                        }`}
                        title="Toggle active status"
                      >
                        {u.is_active ? 'Active' : 'Disabled'}
                      </button>
                    </td>
                    <td className="px-4 py-2">
                      {u.totp_enabled ? (
                        <div className="flex items-center gap-1.5">
                          <span className="px-1.5 py-0.5 rounded bg-emerald-100 text-emerald-800 font-semibold text-[10px]">
                            Enabled
                          </span>
                          <button
                            type="button"
                            onClick={async () => {
                              if (!window.confirm(`Reset 2FA for ${u.username}?`)) return;
                              try {
                                await api.adminResetUserTotp(u.id);
                                setUserMsg(`2FA reset for ${u.username}.`);
                                loadUsersAndSessions();
                              } catch (err) {
                                setUserMsg(err instanceof Error ? err.message : 'Failed to reset 2FA');
                              }
                            }}
                            className="text-[10px] text-red-600 hover:underline cursor-pointer"
                          >
                            Reset
                          </button>
                        </div>
                      ) : (
                        <span className="text-slate-400 text-[11px]">Off</span>
                      )}
                    </td>
                    <td className="px-4 py-2 text-slate-500">{formatRelativeTime(u.last_login_at)}</td>
                    <td className="px-4 py-2 text-right">
                      <button
                        type="button"
                        onClick={async () => {
                          const nextPw = window.prompt(`Enter new password for ${u.username} (min 8 characters):`);
                          if (!nextPw) return;
                          if (nextPw.length < 8) {
                            setUserMsg('Password must be at least 8 characters.');
                            return;
                          }
                          try {
                            await api.updateUser(u.id, u.display_name, u.role, u.is_active, nextPw);
                            setUserMsg(`Password updated for ${u.username}.`);
                          } catch (err) {
                            setUserMsg(err instanceof Error ? err.message : 'Failed to update password');
                          }
                        }}
                        className="text-[11px] text-teal-700 hover:underline cursor-pointer"
                      >
                        Reset PW
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>

        {/* Active Sessions (AD04 / ID07) */}
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800 flex items-center gap-2">
            <KeyRound className="w-4 h-4 text-teal-600" /> Active Sessions ({sessions.length})
          </div>
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600">
              <tr>
                <th className="text-left px-4 py-2">User</th>
                <th className="text-left px-4 py-2">Role</th>
                <th className="text-left px-4 py-2">IP Address</th>
                <th className="text-left px-4 py-2">Created</th>
                <th className="text-right px-4 py-2">Action</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {sessions.map((s) => (
                <tr key={s.id}>
                  <td className="px-4 py-2 font-semibold">
                    {s.username}{' '}
                    {s.current && <span className="text-[10px] px-1.5 py-0.5 rounded bg-teal-100 text-teal-800">current</span>}
                  </td>
                  <td className="px-4 py-2 uppercase">{s.role}</td>
                  <td className="px-4 py-2 font-mono">{s.ip_address}</td>
                  <td className="px-4 py-2 text-slate-500">{formatRelativeTime(s.created_at)}</td>
                  <td className="px-4 py-2 text-right">
                    <button
                      onClick={async () => {
                        await api.revokeSession(s.id);
                        loadUsersAndSessions();
                      }}
                      className="text-xs font-semibold text-red-600 hover:underline cursor-pointer"
                    >
                      Revoke
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        {/* Effective Permissions Matrix */}
        <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
          <div className="px-4 py-3 border-b border-slate-200 flex items-center justify-between">
            <div className="text-sm font-bold text-slate-800 flex items-center gap-2">
              <Shield className="w-4 h-4 text-teal-600" /> Effective Permissions Matrix
            </div>
            <span className="text-[11px] text-slate-500">
              Your active role: <strong className="uppercase text-teal-800">{userRole}</strong>
            </span>
          </div>
          <div className="p-4 grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-5 gap-2 text-xs">
            {Object.entries(effectivePerms)
              .sort(([a], [b]) => a.localeCompare(b))
              .map(([perm, allowed]) => (
                <div
                  key={perm}
                  className={`flex items-center justify-between px-2.5 py-1.5 rounded border ${
                    allowed
                      ? 'bg-emerald-50/60 border-emerald-200 text-emerald-900'
                      : 'bg-slate-50 border-slate-200 text-slate-400'
                  }`}
                >
                  <span className="font-mono text-[11px] truncate" title={perm}>
                    {perm}
                  </span>
                  {allowed ? (
                    <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600 shrink-0 ml-1" />
                  ) : (
                    <XCircle className="w-3.5 h-3.5 text-slate-400 shrink-0 ml-1" />
                  )}
                </div>
              ))}
          </div>
        </div>

        <ScopedGrantsPanel users={users} snapshots={snapshots} />

        <APITokensPanel />

        {/* OIDC / SSO Authentication (ID01) */}
        <form onSubmit={handleSaveOIDC} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
          <div className="flex items-center justify-between">
            <div>
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <Shield className="w-4 h-4 text-teal-600" /> OIDC / Single Sign-On
              </h3>
              <p className="text-slate-500">
                Connect Authentik, Keycloak, Authelia, Entra ID, or Google Workspace via OpenID Connect + PKCE.
              </p>
            </div>
            <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer">
              <input
                type="checkbox"
                checked={oidc.enabled}
                onChange={(e) => setOidc({ ...oidc, enabled: e.target.checked })}
              />
              Enable OIDC Login
            </label>
          </div>
          {oidcMsg && <div className="text-teal-800 bg-teal-50 border border-teal-200 px-3 py-1.5 rounded">{oidcMsg}</div>}
          <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Provider Button Name</label>
              <input
                value={oidc.provider_name}
                onChange={(e) => setOidc({ ...oidc, provider_name: e.target.value })}
                placeholder="Authentik / Keycloak"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
            </div>
            <div className="md:col-span-2">
              <label className="block font-semibold text-slate-600 mb-1">Issuer URL (Discovery Base)</label>
              <input
                value={oidc.issuer_url}
                onChange={(e) => setOidc({ ...oidc, issuer_url: e.target.value })}
                placeholder="https://auth.example.com/application/o/incuscenter"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Client ID</label>
              <input
                value={oidc.client_id}
                onChange={(e) => setOidc({ ...oidc, client_id: e.target.value })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">
                Client Secret {oidc.has_client_secret ? '(stored in vault — leave empty to keep)' : '(optional for public PKCE)'}
              </label>
              <input
                type="password"
                value={oidcSecret}
                onChange={(e) => setOidcSecret(e.target.value)}
                placeholder="••••••••"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Default Role (auto-provision)</label>
              <select
                value={oidc.default_role}
                onChange={(e) => setOidc({ ...oidc, default_role: e.target.value as Role })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="viewer">Viewer</option>
                <option value="operator">Operator</option>
                <option value="admin">Admin</option>
              </select>
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
            <label className="inline-flex items-center gap-2 font-medium text-slate-700 cursor-pointer">
              <input
                type="checkbox"
                checked={oidc.auto_create_users}
                onChange={(e) => setOidc({ ...oidc, auto_create_users: e.target.checked })}
              />
              Auto-provision new users on first SSO sign-in (Callback URL:{' '}
              <code className="font-mono bg-slate-100 px-1 rounded">
                {window.location.origin}/api/v1/auth/oidc/callback
              </code>
              )
            </label>
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save OIDC Settings
            </button>
          </div>
        </form>

        {/* IncusCenter Self-Backup & Automated Off-Host Schedule (VC09) */}
        <form onSubmit={handleSaveSysBackup} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
                <HardDrive className="w-4 h-4 text-teal-600" /> IncusCenter Self-Backup & Automated Schedule
              </h3>
              <p className="text-slate-500">
                Consistent online SQLite backup (<code className="font-mono">VACUUM INTO</code> + gzip) — download
                instantly or schedule automated uploads to Local Mount, SSH/SFTP, or S3 Object Storage.
              </p>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={backupBusy}
                onClick={handleDownloadSysBackup}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700 cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" /> Download Now (.db.gz)
              </button>
              <button
                type="button"
                disabled={backupBusy}
                onClick={handleRunSysBackup}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 font-semibold text-teal-800 cursor-pointer"
              >
                <Play className="w-3.5 h-3.5" /> Run Scheduled Target Now
              </button>
            </div>
          </div>

          {backupMsg && (
            <div className="text-teal-900 bg-teal-50 border border-teal-200 px-3 py-1.5 rounded">{backupMsg}</div>
          )}

          {sysBackup.last_status !== 'never' && (
            <div className="flex flex-wrap items-center gap-4 bg-slate-50 border border-slate-200 rounded px-3 py-2 text-[11px]">
              <span>
                Last run: <strong>{formatRelativeTime(sysBackup.last_run_at)}</strong>
              </span>
              <span>
                Status:{' '}
                <strong className={sysBackup.last_status === 'succeeded' ? 'text-emerald-700' : 'text-red-700'}>
                  {sysBackup.last_status}
                </strong>
              </span>
              {sysBackup.last_size_bytes > 0 && <span>Size: {formatBytes(sysBackup.last_size_bytes)}</span>}
              {sysBackup.last_file && <span className="font-mono text-slate-600 truncate">{sysBackup.last_file}</span>}
              {sysBackup.last_error && <span className="text-red-600">{sysBackup.last_error}</span>}
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
            <label className="inline-flex items-center gap-2 font-semibold text-slate-800 cursor-pointer pb-2">
              <input
                type="checkbox"
                checked={sysBackup.enabled}
                onChange={(e) => setSysBackup({ ...sysBackup, enabled: e.target.checked })}
              />
              Automated schedule enabled
            </label>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Destination Type</label>
              <select
                value={sysBackup.destination_type}
                onChange={(e) =>
                  setSysBackup({ ...sysBackup, destination_type: e.target.value as 'local' | 'sftp' | 's3' })
                }
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value="local">Local Directory / NFS Mount</option>
                <option value="sftp">Remote SSH / SFTP Server</option>
                <option value="s3">S3-Compatible Object Storage (OVH / MinIO / AWS)</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Interval</label>
              <select
                value={sysBackup.interval_hours}
                onChange={(e) => setSysBackup({ ...sysBackup, interval_hours: Number(e.target.value) })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                <option value={6}>Every 6 hours</option>
                <option value={12}>Every 12 hours</option>
                <option value={24}>Daily (24 hours)</option>
                <option value={168}>Weekly (7 days)</option>
              </select>
            </div>
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Retention (keep last N)</label>
              <input
                type="number"
                min={1}
                max={365}
                value={sysBackup.keep_last}
                onChange={(e) => setSysBackup({ ...sysBackup, keep_last: Number(e.target.value) })}
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
              />
            </div>
          </div>

          {sysBackup.destination_type === 'local' && (
            <div>
              <label className="block font-semibold text-slate-600 mb-1">Local Target Directory / Mount Path</label>
              <input
                value={sysBackup.local_path}
                onChange={(e) => setSysBackup({ ...sysBackup, local_path: e.target.value })}
                placeholder="/var/lib/incuscenter/backups"
                className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
              />
            </div>
          )}

          {sysBackup.destination_type === 'sftp' && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">SSH Host (:port)</label>
                <input
                  value={sysBackup.sftp_host}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_host: e.target.value })}
                  placeholder="backup.example.nl:22"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">SSH User</label>
                <input
                  value={sysBackup.sftp_user}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_user: e.target.value })}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Remote Directory</label>
                <input
                  value={sysBackup.sftp_path}
                  onChange={(e) => setSysBackup({ ...sysBackup, sftp_path: e.target.value })}
                  placeholder="/var/backups/incuscenter"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div className="md:col-span-3">
                <label className="block font-semibold text-slate-600 mb-1">
                  SSH Private Key (PEM) or Password{' '}
                  {sysBackup.has_secret
                    ? '(stored in vault — leave empty to keep)'
                    : '(leave empty to use server key /etc/incuscenter/id_ed25519_incuscenter)'}
                </label>
                <textarea
                  rows={2}
                  value={backupSecret}
                  onChange={(e) => setBackupSecret(e.target.value)}
                  placeholder="Optional custom PEM key or password..."
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
          )}

          {sysBackup.destination_type === 's3' && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-3">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">S3 Endpoint URL</label>
                <input
                  value={sysBackup.s3_endpoint}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_endpoint: e.target.value })}
                  placeholder="https://s3.gra.io.cloud.ovh.net"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Region</label>
                <input
                  value={sysBackup.s3_region}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_region: e.target.value })}
                  placeholder="gra"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Bucket</label>
                <input
                  value={sysBackup.s3_bucket}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_bucket: e.target.value })}
                  placeholder="my-incus-backups"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Key Prefix</label>
                <input
                  value={sysBackup.s3_prefix}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_prefix: e.target.value })}
                  placeholder="incuscenter/"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Access Key ID</label>
                <input
                  value={sysBackup.s3_access_key}
                  onChange={(e) => setSysBackup({ ...sysBackup, s3_access_key: e.target.value })}
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">
                  Secret Access Key {sysBackup.has_secret ? '(stored in vault)' : ''}
                </label>
                <input
                  type="password"
                  value={backupSecret}
                  onChange={(e) => setBackupSecret(e.target.value)}
                  placeholder="••••••••"
                  className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono"
                />
              </div>
            </div>
          )}

          <div className="flex justify-end pt-1">
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save Backup Policy
            </button>
          </div>
        </form>
      </div>
    );
  }

  return (
    <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
      <div className="px-4 py-3 border-b border-slate-200 flex flex-wrap items-center justify-between gap-2">
        <div className="text-sm font-bold text-slate-800 flex items-center gap-2">
          <FileText className="w-4 h-4 text-teal-600" /> Immutable Audit Trail (SHA-256 Hash-Chained)
        </div>
        <div className="flex items-center gap-3">
          <button
            onClick={async () => {
              try {
                const res = await fetch('/api/v1/audit/verify-chain', { credentials: 'include' });
                const data = await res.json();
                setAuditChain(data);
              } catch {
                /* ignore */
              }
            }}
            className="px-2.5 py-1 rounded bg-slate-800 text-white text-xs font-semibold hover:bg-slate-900 cursor-pointer"
          >
            Verify SHA-256 Chain
          </button>
          <button onClick={loadAudit} className="text-xs font-semibold text-teal-700 hover:underline cursor-pointer">
            Refresh
          </button>
        </div>
      </div>
      {auditChain && (
        <div
          className={`px-4 py-2 text-xs border-b ${
            auditChain.valid ? 'bg-emerald-50 border-emerald-200 text-emerald-800' : 'bg-rose-50 border-rose-200 text-rose-800'
          }`}
        >
          {auditChain.valid ? (
            <span>
              <strong>Tamper-Evident Chain Verified:</strong> {auditChain.checked_rows} hash-chained records intact
              {auditChain.legacy_unhashed > 0 ? ` (${auditChain.legacy_unhashed} pre-chain legacy rows)` : ''}
              {auditChain.tip_hash ? ` · Tip SHA-256: ${auditChain.tip_hash.slice(0, 16)}…` : ''}
            </span>
          ) : (
            <span>
              <strong>INTEGRITY FAILURE:</strong> {auditChain.failure_reason}
            </span>
          )}
        </div>
      )}
      <table className="w-full text-xs">
        <thead className="bg-slate-50 text-slate-600">
          <tr>
            <th className="text-left px-4 py-2">Time</th>
            <th className="text-left px-4 py-2">Actor</th>
            <th className="text-left px-4 py-2">Action</th>
            <th className="text-left px-4 py-2">Target</th>
            <th className="text-left px-4 py-2">Outcome</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-slate-100">
          {auditEntries.map((a) => (
            <tr key={a.id}>
              <td className="px-4 py-2 text-slate-500">{new Date(a.ts).toLocaleString()}</td>
              <td className="px-4 py-2 font-semibold text-slate-800">{a.username}</td>
              <td className="px-4 py-2 font-mono text-slate-800">{a.action}</td>
              <td className="px-4 py-2 font-mono text-slate-600">
                {a.target_type}:{a.target_id}
              </td>
              <td className="px-4 py-2">
                <span
                  className={`px-2 py-0.5 rounded-full font-semibold ${
                    a.status === 'success'
                      ? 'bg-emerald-100 text-emerald-800'
                      : a.status === 'denied'
                      ? 'bg-amber-100 text-amber-800'
                      : 'bg-red-100 text-red-800'
                  }`}
                >
                  {a.status}
                </span>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
};
