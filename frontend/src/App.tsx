import React, { useEffect, useMemo, useState } from 'react';
import {
  Server,
  Layers,
  HardDrive,
  Network as NetworkIcon,
  Search,
  LogOut,
  LayoutDashboard,
  Users,
  FileText,
  Settings,
  Box,
  Monitor,
  ChevronRight,
  ChevronDown,
  RefreshCw,
  GitBranch,
  Bell,
  Tag,
  Activity,
  Plug,
  Moon,
  Sun,
  Shield,
  Building2,
} from 'lucide-react';
import { api, formatBytes, formatRelativeTime } from './api';
import type { AlertEvent, HostSnapshot, Instance, TaskRecord, User } from './types';
import { AuthScreen } from './components/AuthScreen';
import { HostDetail } from './components/HostDetail';
import { InstanceDetail } from './components/InstanceDetail';
import { AdminViews } from './components/AdminViews';
import { TasksDock } from './components/TasksDock';
import { TopologyView } from './components/TopologyView';
import { OCIAppsView } from './components/OCIAppsView';
import { AlertsView } from './components/AlertsView';
import { ReplicationView } from './components/ReplicationView';
import { TagsView } from './components/TagsView';
import { OpsCenterView } from './components/OpsCenterView';
import { IntegrationsView } from './components/IntegrationsView';
import { TotpSettingsModal } from './components/TotpSettingsModal';
import { CommandPalette } from './components/CommandPalette';
import { TenantsAdminView } from './components/TenantsAdminView';
import { TenantSelfServicePortal } from './components/TenantSelfServicePortal';

type SidebarView = 'hosts' | 'workloads' | 'storage' | 'networks';
type MainRoute =
  | { kind: 'overview' }
  | { kind: 'topology'; hostId?: string }
  | { kind: 'oci' }
  | { kind: 'replication' }
  | { kind: 'tags' }
  | { kind: 'ops' }
  | { kind: 'integrations' }
  | { kind: 'alerts'; tab?: 'alerts' | 'notifications' }
  | { kind: 'host'; hostId: string }
  | { kind: 'instance'; hostId: string; project: string; name: string }
  | { kind: 'tenants' }
  | { kind: 'admin'; section: 'hosts' | 'users' | 'audit' };

export function App() {
  const [authReady, setAuthReady] = useState(false);
  const [setupRequired, setSetupRequired] = useState(false);
  const [oidcEnabled, setOidcEnabled] = useState(false);
  const [oidcProviderName, setOidcProviderName] = useState('');
  const [user, setUser] = useState<User | null>(null);
  const [darkMode, setDarkMode] = useState<boolean>(() => {
    try {
      return localStorage.getItem('incuscenter_theme') === 'dark';
    } catch {
      return false;
    }
  });

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', darkMode ? 'dark' : 'light');
    try {
      localStorage.setItem('incuscenter_theme', darkMode ? 'dark' : 'light');
    } catch {
      /* ignore */
    }
  }, [darkMode]);

  const [snapshots, setSnapshots] = useState<HostSnapshot[]>([]);
  const [tasks, setTasks] = useState<TaskRecord[]>([]);
  const [alertEvents, setAlertEvents] = useState<AlertEvent[]>([]);
  const [generatedAt, setGeneratedAt] = useState<string>('');
  const [sidebarView, setSidebarView] = useState<SidebarView>('hosts');
  const [route, setRoute] = useState<MainRoute>({ kind: 'overview' });
  const [search, setSearch] = useState('');
  const [expandedHosts, setExpandedHosts] = useState<Record<string, boolean>>({});
  const [cmdOpen, setCmdOpen] = useState(false);
  const [totpOpen, setTotpOpen] = useState(false);
  const [unreadNotifs, setUnreadNotifs] = useState(0);
  const [bellOpen, setBellOpen] = useState(false);
  const [recentNotifs, setRecentNotifs] = useState<
    Array<{ id: string; severity: string; title: string; message: string; is_read: boolean; created_at: string }>
  >([]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setCmdOpen((o) => !o);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const loadAuth = async () => {
    try {
      const st = await api.authStatus();
      setSetupRequired(st.setup_required);
      setOidcEnabled(Boolean(st.oidc_enabled));
      setOidcProviderName(st.oidc_provider_name || '');
      setUser(st.authenticated && st.user ? st.user : null);
    } finally {
      setAuthReady(true);
    }
  };

  const loadData = async () => {
    try {
      const [inv, tRes, aRes, nRes] = await Promise.all([
        api.inventory(),
        api.tasks(40),
        api.alertEvents(),
        api.notificationInbox({ limit: 6 }).catch(() => ({ notifications: [], unread_count: 0 })),
      ]);
      setSnapshots(inv.hosts || []);
      setGeneratedAt(inv.generated_at);
      setTasks(tRes.tasks || []);
      setAlertEvents(aRes.events || []);
      setUnreadNotifs(nRes.unread_count || 0);
      setRecentNotifs(nRes.notifications || []);
      setExpandedHosts((prev) => {
        const next = { ...prev };
        for (const s of inv.hosts || []) {
          if (next[s.host.id] === undefined) next[s.host.id] = true;
        }
        return next;
      });
    } catch {
      /* ignore transient poll error */
    }
  };

  useEffect(() => {
    loadAuth();
  }, []);

  useEffect(() => {
    if (!user) return;
    if (user.role === 'tenant_admin' || user.role === 'tenant_user') return;
    loadData();
    const timer = setInterval(loadData, 15000);

    // Realtime SSE-driven inventory refresh (debounced 1.5s to avoid burst reloads)
    let es: EventSource | null = null;
    let debounceTimer: ReturnType<typeof setTimeout> | null = null;
    try {
      es = new EventSource('/api/v1/events/stream');
      es.onmessage = () => {
        if (debounceTimer) clearTimeout(debounceTimer);
        debounceTimer = setTimeout(() => {
          loadData();
        }, 1500);
      };
    } catch {
      /* ignore if SSE unsupported */
    }

    return () => {
      clearInterval(timer);
      if (debounceTimer) clearTimeout(debounceTimer);
      es?.close();
    };
  }, [user]);

  const query = search.trim().toLowerCase();

  const totals = useMemo(() => {
    let hostsOnline = 0;
    let totalInstances = 0;
    let runningInstances = 0;
    let vms = 0;
    let lxcs = 0;
    let ocis = 0;
    let totalCPUs = 0;
    let memUsed = 0;
    let memTotal = 0;
    let storageUsed = 0;
    let storageTotal = 0;

    for (const s of snapshots) {
      if (s.host.status === 'online') hostsOnline++;
      totalCPUs += s.resources?.cpu.total || 0;
      memUsed += s.resources?.memory.used || 0;
      memTotal += s.resources?.memory.total || 0;
      for (const p of s.storage_pools) {
        storageUsed += p.space_used_bytes || 0;
        storageTotal += p.space_total_bytes || 0;
      }
      for (const inst of s.instances) {
        totalInstances++;
        if (inst.status === 'Running') runningInstances++;
        if (inst.workload_kind === 'vm') vms++;
        else if (inst.workload_kind === 'oci') ocis++;
        else lxcs++;
      }
    }
    return {
      hostsOnline,
      totalHosts: snapshots.length,
      totalInstances,
      runningInstances,
      vms,
      lxcs,
      ocis,
      totalCPUs,
      memUsed,
      memTotal,
      storageUsed,
      storageTotal,
    };
  }, [snapshots]);

  const filteredInstances = useMemo(() => {
    const list: Array<{ snapshot: HostSnapshot; inst: Instance }> = [];
    for (const s of snapshots) {
      for (const inst of s.instances) {
        if (!query) {
          list.push({ snapshot: s, inst });
          continue;
        }
        const ips = Object.values(inst.state?.network ?? {})
          .flatMap((n) => n.addresses || [])
          .map((a) => a.address)
          .join(' ');
        const hay = `${s.host.name} ${inst.name} ${inst.project} ${inst.workload_kind} ${inst.description} ${ips}`.toLowerCase();
        if (hay.includes(query)) list.push({ snapshot: s, inst });
      }
    }
    return list;
  }, [snapshots, query]);

  if (!authReady) {
    return (
      <div className="min-h-screen bg-[#0c1d2a] text-slate-300 flex items-center justify-center text-sm">
        Initializing IncusCenter...
      </div>
    );
  }

  if (!user) {
    return (
      <AuthScreen
        setupRequired={setupRequired}
        oidcEnabled={oidcEnabled}
        oidcProviderName={oidcProviderName}
        onAuthenticated={(u) => {
          setUser(u);
          setSetupRequired(false);
        }}
      />
    );
  }

  if (user.role === 'tenant_admin' || user.role === 'tenant_user') {
    return (
      <TenantSelfServicePortal
        user={user}
        darkMode={darkMode}
        onToggleDarkMode={() => setDarkMode((d) => !d)}
        onUserUpdated={(u) => setUser(u)}
        onLogout={async () => {
          await api.logout();
          setUser(null);
        }}
      />
    );
  }

  const activeHostSnap =
    route.kind === 'host' || route.kind === 'instance'
      ? snapshots.find((s) => s.host.id === route.hostId)
      : undefined;

  const activeInstance =
    route.kind === 'instance' && activeHostSnap
      ? activeHostSnap.instances.find((i) => i.name === route.name && i.project === route.project)
      : undefined;

  return (
    <div className="h-screen flex flex-col overflow-hidden bg-slate-100">
      {/* Topbar (vSphere Client inspired) */}
      <header className="h-12 bg-[#0f2433] text-white px-4 flex items-center justify-between border-b-2 border-teal-500 shrink-0">
        <div className="flex items-center gap-4">
          <button
            onClick={() => setRoute({ kind: 'overview' })}
            className="flex items-center gap-2 font-bold tracking-tight text-sm hover:text-teal-300 cursor-pointer"
          >
            <Server className="w-4 h-4 text-teal-400" />
            <span>IncusCenter</span>
          </button>

          <div className="relative w-64 md:w-80">
            <Search className="w-3.5 h-3.5 text-slate-400 absolute left-2.5 top-2" />
            <input
              type="search"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="Search hosts, instances, IPs, OCI..."
              className="w-full pl-8 pr-14 py-1 text-xs bg-[#173347] border border-slate-600 rounded text-white placeholder-slate-400 focus:outline-none focus:border-teal-400"
            />
            <button
              type="button"
              onClick={() => setCmdOpen(true)}
              title="Open Command Palette (Ctrl+K)"
              className="absolute right-1.5 top-1 px-1.5 py-0.5 text-[10px] font-mono bg-[#0f2433] border border-slate-600 rounded text-slate-300 hover:text-white hover:border-teal-400 cursor-pointer"
            >
              Ctrl K
            </button>
          </div>
        </div>

        <div className="flex items-center gap-3 text-xs">
          <span className="hidden md:inline text-slate-400">
            Inventory: {formatRelativeTime(generatedAt)}
          </span>
          <div className="relative">
            <button
              onClick={() => setBellOpen((b) => !b)}
              title="Notifications Inbox"
              className="relative p-1.5 rounded hover:bg-[#173347] text-slate-300 hover:text-white cursor-pointer"
            >
              <Bell className="w-3.5 h-3.5" />
              {unreadNotifs > 0 && (
                <span className="absolute -top-0.5 -right-0.5 px-1 min-w-[14px] h-[14px] text-[9px] font-bold bg-amber-500 text-slate-950 rounded-full flex items-center justify-center">
                  {unreadNotifs > 99 ? '99+' : unreadNotifs}
                </span>
              )}
            </button>
            {bellOpen && (
              <div className="absolute right-0 mt-2 w-80 bg-white border border-slate-200 rounded-lg shadow-2xl z-50 overflow-hidden text-slate-800">
                <div className="px-3 py-2 bg-slate-50 border-b border-slate-200 flex items-center justify-between">
                  <span className="font-bold text-xs">Notifications ({unreadNotifs} unread)</span>
                  <button
                    type="button"
                    onClick={async () => {
                      await api.markAllNotificationsRead();
                      setUnreadNotifs(0);
                      setRecentNotifs((prev) => prev.map((x) => ({ ...x, is_read: true })));
                    }}
                    className="text-[11px] text-teal-700 hover:underline cursor-pointer"
                  >
                    Mark all read
                  </button>
                </div>
                <div className="max-h-64 overflow-y-auto divide-y divide-slate-100">
                  {recentNotifs.length === 0 ? (
                    <div className="p-4 text-center text-xs text-slate-400">No notifications yet.</div>
                  ) : (
                    recentNotifs.map((n) => (
                      <div key={n.id} className={`px-3 py-2 text-xs ${!n.is_read ? 'bg-teal-50/40' : ''}`}>
                        <div className="font-semibold text-slate-900 truncate">{n.title}</div>
                        <div className="text-[11px] text-slate-600 line-clamp-2">{n.message}</div>
                        <div className="text-[10px] text-slate-400 mt-0.5">{formatRelativeTime(n.created_at)}</div>
                      </div>
                    ))
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => {
                    setBellOpen(false);
                    setRoute({ kind: 'alerts', tab: 'notifications' });
                  }}
                  className="w-full py-2 text-center text-xs font-semibold text-teal-700 bg-slate-50 hover:bg-slate-100 border-t border-slate-200 cursor-pointer"
                >
                  Open Full Inbox & Delivery Channels →
                </button>
              </div>
            )}
          </div>
          <button
            onClick={() => setDarkMode((d) => !d)}
            title={darkMode ? 'Switch to Light Mode' : 'Switch to Dark Mode'}
            className="p-1.5 rounded hover:bg-[#173347] text-slate-300 hover:text-white cursor-pointer"
          >
            {darkMode ? <Sun className="w-3.5 h-3.5 text-amber-300" /> : <Moon className="w-3.5 h-3.5" />}
          </button>
          <button
            onClick={loadData}
            title="Refresh inventory"
            className="p-1.5 rounded hover:bg-[#173347] text-slate-300 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" />
          </button>
          <div className="flex items-center gap-2 pl-2 border-l border-slate-700">
            <span className="font-semibold text-teal-300">{user.username}</span>
            <span className="px-1.5 py-0.5 text-[10px] uppercase rounded bg-[#173347] text-slate-300 border border-slate-600">
              {user.role}
            </span>
            <button
              onClick={() => setTotpOpen(true)}
              title={user.totp_enabled ? 'Two-Factor Authentication (Enabled)' : 'Configure Two-Factor Authentication (2FA)'}
              className={`px-1.5 py-0.5 text-[10px] rounded border flex items-center gap-1 cursor-pointer ${
                user.totp_enabled
                  ? 'bg-emerald-900/50 text-emerald-300 border-emerald-600/60 hover:bg-emerald-800/60'
                  : 'bg-[#173347] text-slate-300 border-slate-600 hover:text-white hover:border-teal-400'
              }`}
            >
              <Shield className="w-3 h-3" />
              2FA
            </button>
            <button
              onClick={async () => {
                await api.logout();
                setUser(null);
              }}
              title="Sign out"
              className="p-1.5 rounded hover:bg-[#173347] text-slate-300 hover:text-white cursor-pointer"
            >
              <LogOut className="w-3.5 h-3.5" />
            </button>
          </div>
        </div>
      </header>

      {/* Main split workspace */}
      <div className="flex-1 flex min-h-0 overflow-hidden">
        {/* Left Inventory Sidebar with 4 vSphere Views (IN01–IN04) */}
        <aside className="w-72 bg-white border-r border-slate-200 flex flex-col shrink-0">
          {/* 4-view switcher icons */}
          <div className="grid grid-cols-4 border-b border-slate-200 bg-slate-50">
            {[
              { id: 'hosts', label: 'Hosts', Icon: Server },
              { id: 'workloads', label: 'Workloads', Icon: Layers },
              { id: 'storage', label: 'Storage', Icon: HardDrive },
              { id: 'networks', label: 'Networks', Icon: NetworkIcon },
            ].map(({ id, label, Icon }) => (
              <button
                key={id}
                onClick={() => setSidebarView(id as SidebarView)}
                title={label}
                className={`py-2.5 flex flex-col items-center gap-0.5 text-[10px] font-semibold border-b-2 transition cursor-pointer ${
                  sidebarView === id
                    ? 'border-teal-600 text-teal-800 bg-white'
                    : 'border-transparent text-slate-500 hover:text-slate-800'
                }`}
              >
                <Icon className="w-4 h-4" />
                <span>{label}</span>
              </button>
            ))}
          </div>

          {/* Tree content */}
          <div className="flex-1 overflow-y-auto p-2 text-xs space-y-1">
            <button
              onClick={() => setRoute({ kind: 'overview' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'overview' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <LayoutDashboard className="w-3.5 h-3.5 text-teal-600" />
              <span>Datacenter Overview</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'topology' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'topology' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <GitBranch className="w-3.5 h-3.5 text-teal-600" />
              <span>Visual Topology</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'oci' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'oci' ? 'bg-cyan-50 text-cyan-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <Box className="w-3.5 h-3.5 text-cyan-600" />
              <span>OCI / Docker & Compose</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'replication' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'replication' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <RefreshCw className="w-3.5 h-3.5 text-teal-600" />
              <span>Backups & Replication</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'tags' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'tags' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <Tag className="w-3.5 h-3.5 text-teal-600" />
              <span>Tags & Categories</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'ops' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'ops' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <Activity className="w-3.5 h-3.5 text-teal-600" />
              <span>Operations & Reports</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'integrations' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'integrations' ? 'bg-teal-50 text-teal-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <Plug className="w-3.5 h-3.5 text-teal-600" />
              <span>Enterprise Integrations</span>
            </button>
            <button
              onClick={() => setRoute({ kind: 'alerts' })}
              className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded font-semibold cursor-pointer ${
                route.kind === 'alerts' ? 'bg-amber-50 text-amber-900' : 'text-slate-700 hover:bg-slate-100'
              }`}
            >
              <span className="flex items-center gap-2">
                <Bell className="w-3.5 h-3.5 text-amber-600" />
                <span>Alerts & Rules</span>
              </span>
              {alertEvents.filter((e) => e.status === 'firing').length > 0 && (
                <span className="px-1.5 py-0.5 text-[10px] rounded-full bg-red-600 text-white">
                  {alertEvents.filter((e) => e.status === 'firing').length}
                </span>
              )}
            </button>

            {sidebarView === 'hosts' && (
              <div className="pt-1 space-y-1">
                {snapshots.map((snap) => {
                  const isExp = !!expandedHosts[snap.host.id];
                  const matchingInsts = snap.instances.filter((i) =>
                    !query || i.name.toLowerCase().includes(query) || snap.host.name.toLowerCase().includes(query)
                  );
                  return (
                    <div key={snap.host.id}>
                      <div className="flex items-center">
                        <button
                          onClick={() => setExpandedHosts((p) => ({ ...p, [snap.host.id]: !p[snap.host.id] }))}
                          className="p-1 text-slate-400 hover:text-slate-700 cursor-pointer"
                        >
                          {isExp ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
                        </button>
                        <button
                          onClick={() => setRoute({ kind: 'host', hostId: snap.host.id })}
                          className={`flex-1 flex items-center justify-between px-2 py-1.5 rounded text-left cursor-pointer ${
                            route.kind === 'host' && route.hostId === snap.host.id
                              ? 'bg-teal-50 text-teal-900 font-semibold'
                              : 'text-slate-800 hover:bg-slate-100 font-medium'
                          }`}
                        >
                          <span className="flex items-center gap-1.5 truncate">
                            <span
                              className={`w-2 h-2 rounded-full shrink-0 ${
                                snap.host.status === 'online' ? 'bg-emerald-500' : 'bg-red-500'
                              }`}
                            />
                            <span className="truncate">{snap.host.name}</span>
                          </span>
                          <span className="text-[10px] text-slate-400 ml-1">{snap.instances.length}</span>
                        </button>
                      </div>

                      {isExp && (
                        <div className="pl-6 space-y-0.5 mt-0.5">
                          {matchingInsts.map((inst) => (
                            <button
                              key={`${inst.project}/${inst.name}`}
                              onClick={() =>
                                setRoute({
                                  kind: 'instance',
                                  hostId: snap.host.id,
                                  project: inst.project,
                                  name: inst.name,
                                })
                              }
                              className={`w-full flex items-center justify-between px-2 py-1 rounded text-left cursor-pointer ${
                                route.kind === 'instance' &&
                                route.hostId === snap.host.id &&
                                route.name === inst.name
                                  ? 'bg-teal-100 text-teal-900 font-semibold'
                                  : 'text-slate-600 hover:bg-slate-100'
                              }`}
                            >
                              <span className="flex items-center gap-1.5 truncate">
                                {inst.workload_kind === 'vm' ? (
                                  <Monitor className="w-3 h-3 text-indigo-500 shrink-0" />
                                ) : inst.workload_kind === 'oci' ? (
                                  <Box className="w-3 h-3 text-cyan-600 shrink-0" />
                                ) : (
                                  <Layers className="w-3 h-3 text-teal-600 shrink-0" />
                                )}
                                <span className="truncate">{inst.name}</span>
                              </span>
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                  inst.status === 'Running' ? 'bg-emerald-500' : 'bg-slate-300'
                                }`}
                              />
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}

            {sidebarView === 'workloads' && (
              <div className="pt-1 space-y-0.5">
                {filteredInstances.map(({ snapshot, inst }) => (
                  <button
                    key={`${snapshot.host.id}/${inst.project}/${inst.name}`}
                    onClick={() =>
                      setRoute({ kind: 'instance', hostId: snapshot.host.id, project: inst.project, name: inst.name })
                    }
                    className={`w-full flex items-center justify-between px-2.5 py-1.5 rounded text-left cursor-pointer ${
                      route.kind === 'instance' &&
                      route.hostId === snapshot.host.id &&
                      route.name === inst.name
                        ? 'bg-teal-100 text-teal-900 font-semibold'
                        : 'text-slate-700 hover:bg-slate-100'
                    }`}
                  >
                    <div className="truncate">
                      <div className="font-medium truncate">{inst.name}</div>
                      <div className="text-[10px] text-slate-400">
                        {snapshot.host.name} · {inst.workload_kind.toUpperCase()}
                      </div>
                    </div>
                    <span
                      className={`w-2 h-2 rounded-full shrink-0 ${
                        inst.status === 'Running' ? 'bg-emerald-500' : 'bg-slate-300'
                      }`}
                    />
                  </button>
                ))}
              </div>
            )}

            {sidebarView === 'storage' && (
              <div className="pt-1 space-y-2">
                {snapshots.map((snap) => (
                  <div key={snap.host.id} className="space-y-0.5">
                    <div className="px-2 text-[10px] font-bold uppercase text-slate-400">{snap.host.name}</div>
                    {snap.volumes.map((v) => (
                      <button
                        key={`${snap.host.id}/${v.pool}/${v.name}`}
                        onClick={() => setRoute({ kind: 'host', hostId: snap.host.id })}
                        className="w-full flex items-center justify-between px-2.5 py-1 rounded text-left text-slate-700 hover:bg-slate-100 cursor-pointer"
                      >
                        <span className="truncate">{v.name}</span>
                        <span className="text-[10px] text-slate-400 shrink-0 ml-1">{formatBytes(v.usage_bytes)}</span>
                      </button>
                    ))}
                  </div>
                ))}
              </div>
            )}

            {sidebarView === 'networks' && (
              <div className="pt-1 space-y-2">
                {snapshots.map((snap) => (
                  <div key={snap.host.id} className="space-y-0.5">
                    <div className="px-2 text-[10px] font-bold uppercase text-slate-400">{snap.host.name}</div>
                    {snap.networks.map((n) => (
                      <button
                        key={`${snap.host.id}/${n.name}`}
                        onClick={() => setRoute({ kind: 'host', hostId: snap.host.id })}
                        className="w-full flex items-center justify-between px-2.5 py-1 rounded text-left text-slate-700 hover:bg-slate-100 cursor-pointer"
                      >
                        <span className="truncate">{n.name}</span>
                        <span className="text-[10px] font-mono text-slate-400">{n.config['ipv4.address'] || n.type}</span>
                      </button>
                    ))}
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* Administration footer links */}
          <div className="border-t border-slate-200 p-2 bg-slate-50 space-y-0.5 text-xs">
            <div className="px-2 pb-1 text-[10px] font-bold uppercase tracking-wider text-slate-400">
              Administration
            </div>
            <button
              onClick={() => setRoute({ kind: 'admin', section: 'hosts' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded cursor-pointer ${
                route.kind === 'admin' && route.section === 'hosts'
                  ? 'bg-teal-100 text-teal-900 font-semibold'
                  : 'text-slate-700 hover:bg-slate-200/70'
              }`}
            >
              <Settings className="w-3.5 h-3.5 text-slate-500" /> Hosts & Connectors
            </button>
            {user.role === 'admin' && (
              <>
                <button
                  onClick={() => setRoute({ kind: 'tenants' })}
                  className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded cursor-pointer ${
                    route.kind === 'tenants'
                      ? 'bg-teal-100 text-teal-900 font-semibold'
                      : 'text-slate-700 hover:bg-slate-200/70'
                  }`}
                >
                  <Building2 className="w-3.5 h-3.5 text-teal-600" /> Tenants &amp; Catalog
                </button>
                <button
                  onClick={() => setRoute({ kind: 'admin', section: 'users' })}
                  className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded cursor-pointer ${
                    route.kind === 'admin' && route.section === 'users'
                      ? 'bg-teal-100 text-teal-900 font-semibold'
                      : 'text-slate-700 hover:bg-slate-200/70'
                  }`}
                >
                  <Users className="w-3.5 h-3.5 text-slate-500" /> Users, RBAC & Sessions
                </button>
              </>
            )}
            <button
              onClick={() => setRoute({ kind: 'admin', section: 'audit' })}
              className={`w-full flex items-center gap-2 px-2.5 py-1.5 rounded cursor-pointer ${
                route.kind === 'admin' && route.section === 'audit'
                  ? 'bg-teal-100 text-teal-900 font-semibold'
                  : 'text-slate-700 hover:bg-slate-200/70'
              }`}
            >
              <FileText className="w-3.5 h-3.5 text-slate-500" /> Audit Trail
            </button>
          </div>
        </aside>

        {/* Main Content Canvas */}
        <main className="flex-1 overflow-y-auto p-5">
          {route.kind === 'overview' && (
            <div className="space-y-5">
              <div>
                <h1 className="text-xl font-bold text-slate-900">Datacenter Overview</h1>
                <p className="text-xs text-slate-500">
                  Unified multi-host inventory across standalone Incus 7.x hosts · Last refresh {formatRelativeTime(generatedAt)}
                </p>
              </div>

              <div className="grid grid-cols-2 lg:grid-cols-4 gap-4">
                <KPI
                  label="Hosts Online"
                  value={`${totals.hostsOnline} / ${totals.totalHosts}`}
                  sub={`${totals.totalCPUs} total CPU threads`}
                />
                <KPI
                  label="Workloads Running"
                  value={`${totals.runningInstances} / ${totals.totalInstances}`}
                  sub={`${totals.lxcs} LXC · ${totals.ocis} OCI · ${totals.vms} VM`}
                />
                <KPI
                  label="Aggregate Memory"
                  value={formatBytes(totals.memUsed)}
                  sub={`of ${formatBytes(totals.memTotal)} physical RAM`}
                />
                <KPI
                  label="Aggregate ZFS Storage"
                  value={formatBytes(totals.storageUsed)}
                  sub={`of ${formatBytes(totals.storageTotal)} pool quota`}
                />
              </div>

              {/* Host Cards */}
              <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
                {snapshots.map((snap) => {
                  const pool = snap.storage_pools[0];
                  const zfsPct =
                    pool?.space_used_bytes != null && pool.space_total_bytes
                      ? Math.round((pool.space_used_bytes / pool.space_total_bytes) * 100)
                      : null;
                  const ramPct =
                    snap.resources?.memory.total
                      ? Math.round((snap.resources.memory.used / snap.resources.memory.total) * 100)
                      : null;

                  return (
                    <div
                      key={snap.host.id}
                      onClick={() => setRoute({ kind: 'host', hostId: snap.host.id })}
                      className="bg-white border border-slate-200 hover:border-teal-400 rounded-lg p-4 cursor-pointer transition shadow-xs space-y-3"
                    >
                      <div className="flex items-start justify-between">
                        <div>
                          <div className="text-[11px] uppercase tracking-wide text-slate-400 font-semibold">
                            {snap.host.location} · {snap.host.environment_tag}
                          </div>
                          <div className="text-base font-bold text-slate-900 mt-0.5 flex items-center gap-2">
                            <Server className="w-4 h-4 text-teal-600" />
                            {snap.host.name}
                          </div>
                        </div>
                        <span
                          className={`px-2 py-0.5 text-xs font-semibold rounded-full ${
                            snap.host.status === 'online'
                              ? 'bg-emerald-100 text-emerald-800'
                              : 'bg-red-100 text-red-800'
                          }`}
                        >
                          {snap.host.status}
                        </span>
                      </div>

                      <div className="grid grid-cols-3 gap-3 text-xs pt-1">
                        <div>
                          <div className="text-slate-500">Workloads</div>
                          <div className="font-bold text-slate-800">
                            {snap.instances.filter((i) => i.status === 'Running').length}/{snap.instances.length} running
                          </div>
                        </div>
                        <div>
                          <div className="text-slate-500">RAM</div>
                          <div className="font-bold text-slate-800">{ramPct !== null ? `${ramPct}%` : 'Unknown'}</div>
                        </div>
                        <div>
                          <div className="text-slate-500">ZFS Pool</div>
                          <div className="font-bold text-slate-800">{zfsPct !== null ? `${zfsPct}%` : 'Unknown'}</div>
                        </div>
                      </div>

                      <div className="flex items-center justify-between text-[11px] text-slate-500 pt-2 border-t border-slate-100">
                        <span className="font-mono">
                          Incus {snap.host.incus_version || '?'} · {snap.host.transport_type}
                        </span>
                        <span>Synced {formatRelativeTime(snap.host.last_seen_at)}</span>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {route.kind === 'topology' && (
            <TopologyView
              snapshots={snapshots}
              initialHostId={route.hostId}
              userRole={user.role}
              onRefresh={loadData}
              onOpenInstance={(hostId, inst) =>
                setRoute({ kind: 'instance', hostId, project: inst.project, name: inst.name })
              }
            />
          )}

          {route.kind === 'oci' && (
            <OCIAppsView
              snapshots={snapshots}
              userRole={user.role}
              onRefreshInventory={loadData}
              onOpenInstance={(hostId, inst) =>
                setRoute({ kind: 'instance', hostId, project: inst.project, name: inst.name })
              }
            />
          )}

          {route.kind === 'replication' && (
            <ReplicationView snapshots={snapshots} userRole={user.role} onRefreshTasks={loadData} />
          )}

          {route.kind === 'tags' && <TagsView userRole={user.role} />}

          {route.kind === 'ops' && <OpsCenterView snapshots={snapshots} userRole={user.role} onRefreshTasks={loadData} />}

          {route.kind === 'integrations' && <IntegrationsView snapshots={snapshots} userRole={user.role} />}

          {route.kind === 'alerts' && (
            <AlertsView
              userRole={user.role}
              initialTab={route.tab || 'alerts'}
              onUnreadChanged={(c) => setUnreadNotifs(c)}
            />
          )}

          {route.kind === 'host' && activeHostSnap && (
            <HostDetail
              snapshot={activeHostSnap}
              allSnapshots={snapshots}
              userRole={user.role}
              canSync={user.role === 'admin' || user.role === 'operator'}
              onSync={async () => {
                await api.syncHost(activeHostSnap.host.id);
                loadData();
              }}
              onSelectInstance={(inst) =>
                setRoute({
                  kind: 'instance',
                  hostId: activeHostSnap.host.id,
                  project: inst.project,
                  name: inst.name,
                })
              }
            />
          )}

          {route.kind === 'instance' && activeHostSnap && activeInstance && (
            <InstanceDetail
              snapshot={activeHostSnap}
              allSnapshots={snapshots}
              instance={activeInstance}
              userRole={user.role}
              onRefresh={loadData}
              onBackToHost={() => setRoute({ kind: 'host', hostId: activeHostSnap.host.id })}
              onSelectInstance={(nextInst) =>
                setRoute({
                  kind: 'instance',
                  hostId: activeHostSnap.host.id,
                  project: nextInst.project,
                  name: nextInst.name,
                })
              }
            />
          )}

          {route.kind === 'tenants' && user.role === 'admin' && <TenantsAdminView snapshots={snapshots} />}

          {route.kind === 'admin' && (
            <AdminViews
              section={route.section}
              userRole={user.role}
              snapshots={snapshots}
              onRefreshInventory={loadData}
            />
          )}
        </main>
      </div>

      {/* Bottom vSphere-style Recent Tasks Dock (OB01 / OB02) */}
      <TasksDock tasks={tasks} />

      <CommandPalette
        open={cmdOpen}
        onClose={() => setCmdOpen(false)}
        snapshots={snapshots}
        userRole={user.role}
        darkMode={darkMode}
        onToggleDarkMode={() => setDarkMode((d) => !d)}
        onOpenTotp={() => setTotpOpen(true)}
        onRefresh={loadData}
        onNavigate={(next) => setRoute(next)}
      />

      {totpOpen && (
        <TotpSettingsModal
          username={user.username}
          onClose={() => setTotpOpen(false)}
          onStatusChanged={(enabled) => setUser((prev) => (prev ? { ...prev, totp_enabled: enabled } : prev))}
        />
      )}
    </div>
  );
}

const KPI: React.FC<{ label: string; value: string; sub: string }> = ({ label, value, sub }) => (
  <div className="bg-white border border-slate-200 rounded-lg p-4">
    <div className="text-[11px] font-semibold uppercase tracking-wide text-slate-500">{label}</div>
    <div className="text-2xl font-bold text-slate-900 mt-1 tabular-nums">{value}</div>
    <div className="text-xs text-slate-500 mt-0.5">{sub}</div>
  </div>
);
