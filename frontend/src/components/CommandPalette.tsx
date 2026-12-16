import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Search,
  Server,
  Box,
  Monitor,
  Layers,
  LayoutDashboard,
  GitBranch,
  RefreshCw,
  Tag,
  Activity,
  Plug,
  Bell,
  Users,
  FileText,
  Settings,
  Play,
  Square,
  RotateCw,
  Moon,
  Sun,
  Shield,
  Clock,
  CornerDownLeft,
} from 'lucide-react';
import type { HostSnapshot, Role } from '../types';
import { api } from '../api';

export interface CommandPaletteAction {
  id: string;
  label: string;
  subtitle?: string;
  group: 'Recent' | 'Navigation' | 'Hosts' | 'Instances' | 'Quick Actions';
  keywords?: string;
  icon: React.ReactNode;
  run: () => void | Promise<void>;
}

interface CommandPaletteProps {
  open: boolean;
  onClose: () => void;
  snapshots: HostSnapshot[];
  userRole: Role;
  darkMode: boolean;
  onToggleDarkMode: () => void;
  onOpenTotp: () => void;
  onRefresh: () => void;
  onNavigate: (
    route:
      | { kind: 'overview' }
      | { kind: 'topology'; hostId?: string }
      | { kind: 'oci' }
      | { kind: 'replication' }
      | { kind: 'tags' }
      | { kind: 'ops' }
      | { kind: 'integrations' }
      | { kind: 'alerts' }
      | { kind: 'host'; hostId: string }
      | { kind: 'instance'; hostId: string; project: string; name: string }
      | { kind: 'admin'; section: 'hosts' | 'users' | 'audit' },
  ) => void;
}

const RECENTS_KEY = 'incuscenter_cmd_recents_v1';

function fuzzyScore(text: string, query: string): number {
  const hay = text.toLowerCase();
  const q = query.toLowerCase().trim();
  if (!q) return 1;
  if (hay === q) return 100;
  if (hay.startsWith(q)) return 85;
  if (hay.includes(q)) return 65;
  // Subsequence match
  let qi = 0;
  for (let i = 0; i < hay.length && qi < q.length; i++) {
    if (hay[i] === q[qi]) qi++;
  }
  return qi === q.length ? 30 : 0;
}

export const CommandPalette: React.FC<CommandPaletteProps> = ({
  open,
  onClose,
  snapshots,
  userRole,
  darkMode,
  onToggleDarkMode,
  onOpenTotp,
  onRefresh,
  onNavigate,
}) => {
  const [query, setQuery] = useState('');
  const [selectedIdx, setSelectedIdx] = useState(0);
  const [busyMsg, setBusyMsg] = useState('');
  const [recentIds, setRecentIds] = useState<string[]>(() => {
    try {
      const raw = localStorage.getItem(RECENTS_KEY);
      return raw ? JSON.parse(raw) : [];
    } catch {
      return [];
    }
  });
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setQuery('');
      setSelectedIdx(0);
      setBusyMsg('');
      setTimeout(() => inputRef.current?.focus(), 20);
    }
  }, [open]);

  const canOperate = userRole === 'admin' || userRole === 'operator';
  const isAdmin = userRole === 'admin';

  const allItems = useMemo<CommandPaletteAction[]>(() => {
    const items: CommandPaletteAction[] = [
      {
        id: 'nav:overview',
        label: 'Datacenter Overview',
        subtitle: 'Global cluster capacity and summary',
        group: 'Navigation',
        keywords: 'dashboard home summary overview',
        icon: <LayoutDashboard className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'overview' }),
      },
      {
        id: 'nav:topology',
        label: 'Visual Topology',
        subtitle: 'Interactive network, instance and storage graph',
        group: 'Navigation',
        keywords: 'graph map topology network',
        icon: <GitBranch className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'topology' }),
      },
      {
        id: 'nav:oci',
        label: 'OCI / Docker & Compose',
        subtitle: 'Deploy OCI containers, Compose stacks and HTTP routes',
        group: 'Navigation',
        keywords: 'docker oci compose container proxy',
        icon: <Box className="w-4 h-4 text-cyan-600" />,
        run: () => onNavigate({ kind: 'oci' }),
      },
      {
        id: 'nav:replication',
        label: 'Backups & Replication',
        subtitle: 'Scheduled backups, snapshots and cross-host replication',
        group: 'Navigation',
        keywords: 'backup replication snapshot schedule',
        icon: <RefreshCw className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'replication' }),
      },
      {
        id: 'nav:tags',
        label: 'Tags & Categories',
        subtitle: 'Organize workloads with central tags',
        group: 'Navigation',
        keywords: 'tags categories labels',
        icon: <Tag className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'tags' }),
      },
      {
        id: 'nav:ops',
        label: 'Operations & Reports',
        subtitle: 'DRS, HA, Forecast, Firewall Policies, VMware Migration',
        group: 'Navigation',
        keywords: 'ops drs ha forecast cost vmware migration firewall policies',
        icon: <Activity className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'ops' }),
      },
      {
        id: 'nav:integrations',
        label: 'Enterprise Integrations',
        subtitle: 'Redfish BMC, OVN, Ceph/TrueNAS, Kubernetes',
        group: 'Navigation',
        keywords: 'redfish ipmi ovn ceph truenas kubernetes integrations',
        icon: <Plug className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'integrations' }),
      },
      {
        id: 'nav:alerts',
        label: 'Alerts & Rules',
        subtitle: 'Threshold rules and active alert events',
        group: 'Navigation',
        keywords: 'alerts rules notifications',
        icon: <Bell className="w-4 h-4 text-amber-600" />,
        run: () => onNavigate({ kind: 'alerts' }),
      },
      {
        id: 'act:theme',
        label: darkMode ? 'Switch to Light Mode' : 'Switch to Dark Mode',
        subtitle: 'Toggle UI color theme',
        group: 'Quick Actions',
        keywords: 'theme dark light mode appearance',
        icon: darkMode ? <Sun className="w-4 h-4 text-amber-500" /> : <Moon className="w-4 h-4 text-slate-600" />,
        run: () => onToggleDarkMode(),
      },
      {
        id: 'act:totp',
        label: 'Manage Two-Factor Authentication (2FA)',
        subtitle: 'Configure TOTP authenticator app and recovery codes',
        group: 'Quick Actions',
        keywords: '2fa totp mfa security authenticator',
        icon: <Shield className="w-4 h-4 text-emerald-600" />,
        run: () => onOpenTotp(),
      },
      {
        id: 'act:refresh',
        label: 'Refresh Inventory Now',
        subtitle: 'Re-fetch all hosts, instances, tasks and alerts',
        group: 'Quick Actions',
        keywords: 'sync refresh reload inventory',
        icon: <RefreshCw className="w-4 h-4 text-teal-600" />,
        run: () => onRefresh(),
      },
    ];

    if (isAdmin) {
      items.push(
        {
          id: 'admin:hosts',
          label: 'Hosts & Connectors',
          subtitle: 'Register or edit Incus / LXD hosts (SSH or mTLS)',
          group: 'Navigation',
          keywords: 'admin hosts connectors ssh mtls lxd',
          icon: <Settings className="w-4 h-4 text-slate-600" />,
          run: () => onNavigate({ kind: 'admin', section: 'hosts' }),
        },
        {
          id: 'admin:users',
          label: 'Users, RBAC & Sessions',
          subtitle: 'Manage accounts, roles, 2FA policy, OIDC and API tokens',
          group: 'Navigation',
          keywords: 'admin users rbac oidc sessions tokens 2fa',
          icon: <Users className="w-4 h-4 text-slate-600" />,
          run: () => onNavigate({ kind: 'admin', section: 'users' }),
        },
        {
          id: 'admin:audit',
          label: 'Audit Trail',
          subtitle: 'Review immutable portal activity logs',
          group: 'Navigation',
          keywords: 'admin audit logs security history',
          icon: <FileText className="w-4 h-4 text-slate-600" />,
          run: () => onNavigate({ kind: 'admin', section: 'audit' }),
        },
      );
    }

    for (const snap of snapshots) {
      const h = snap.host;
      items.push({
        id: `host:${h.id}`,
        label: h.name,
        subtitle: `${h.location} · ${h.status} · ${snap.instances.length} workloads`,
        group: 'Hosts',
        keywords: `${h.name} ${h.endpoint} ${h.location} ${h.environment_tag} ${h.incus_version}`,
        icon: <Server className="w-4 h-4 text-teal-600" />,
        run: () => onNavigate({ kind: 'host', hostId: h.id }),
      });

      if (canOperate) {
        items.push({
          id: `host-sync:${h.id}`,
          label: `Sync host ${h.name}`,
          subtitle: 'Trigger immediate inventory poll',
          group: 'Quick Actions',
          keywords: `sync poll refresh host ${h.name}`,
          icon: <RefreshCw className="w-4 h-4 text-slate-500" />,
          run: async () => {
            setBusyMsg(`Syncing ${h.name}...`);
            await api.syncHost(h.id);
            onRefresh();
          },
        });
      }

      for (const inst of snap.instances) {
        const ips: string[] = [];
        if (inst.state?.network) {
          for (const [iface, net] of Object.entries(inst.state.network)) {
            if (iface === 'lo') continue;
            for (const a of net.addresses || []) {
              if (a.scope === 'global') ips.push(a.address);
            }
          }
        }
        const ipStr = ips.join(', ');
        const icon =
          inst.workload_kind === 'vm' ? (
            <Monitor className="w-4 h-4 text-indigo-600" />
          ) : inst.workload_kind === 'oci' ? (
            <Box className="w-4 h-4 text-cyan-600" />
          ) : (
            <Layers className="w-4 h-4 text-teal-600" />
          );
        items.push({
          id: `inst:${h.id}:${inst.project}:${inst.name}`,
          label: inst.name,
          subtitle: `${h.name} / ${inst.project} · ${inst.status}${ipStr ? ` · ${ipStr}` : ''}`,
          group: 'Instances',
          keywords: `${inst.name} ${h.name} ${inst.project} ${inst.status} ${inst.workload_kind} ${ipStr}`,
          icon,
          run: () => onNavigate({ kind: 'instance', hostId: h.id, project: inst.project, name: inst.name }),
        });

        if (canOperate) {
          const isRunning = inst.status.toLowerCase() === 'running';
          if (isRunning) {
            items.push(
              {
                id: `inst-stop:${h.id}:${inst.project}:${inst.name}`,
                label: `Stop ${inst.name}`,
                subtitle: `${h.name} / ${inst.project}`,
                group: 'Quick Actions',
                keywords: `stop shutdown poweroff ${inst.name} ${h.name}`,
                icon: <Square className="w-3.5 h-3.5 text-amber-600" />,
                run: async () => {
                  setBusyMsg(`Stopping ${inst.name}...`);
                  await api.instanceState(h.id, inst.name, inst.project, 'stop');
                  onRefresh();
                },
              },
              {
                id: `inst-restart:${h.id}:${inst.project}:${inst.name}`,
                label: `Restart ${inst.name}`,
                subtitle: `${h.name} / ${inst.project}`,
                group: 'Quick Actions',
                keywords: `restart reboot ${inst.name} ${h.name}`,
                icon: <RotateCw className="w-3.5 h-3.5 text-teal-600" />,
                run: async () => {
                  setBusyMsg(`Restarting ${inst.name}...`);
                  await api.instanceState(h.id, inst.name, inst.project, 'restart');
                  onRefresh();
                },
              },
            );
          } else {
            items.push({
              id: `inst-start:${h.id}:${inst.project}:${inst.name}`,
              label: `Start ${inst.name}`,
              subtitle: `${h.name} / ${inst.project}`,
              group: 'Quick Actions',
              keywords: `start boot poweron ${inst.name} ${h.name}`,
              icon: <Play className="w-3.5 h-3.5 text-emerald-600" />,
              run: async () => {
                setBusyMsg(`Starting ${inst.name}...`);
                await api.instanceState(h.id, inst.name, inst.project, 'start');
                onRefresh();
              },
            });
          }
        }
      }
    }

    return items;
  }, [snapshots, canOperate, isAdmin, darkMode, onNavigate, onToggleDarkMode, onOpenTotp, onRefresh]);

  const filtered = useMemo(() => {
    const q = query.trim();
    if (!q) {
      const byId = new Map(allItems.map((i) => [i.id, i]));
      const recents: CommandPaletteAction[] = [];
      for (const id of recentIds) {
        const found = byId.get(id);
        if (found) recents.push({ ...found, group: 'Recent' });
      }
      const defaults = allItems.filter((i) => i.group === 'Navigation' || i.group === 'Hosts').slice(0, 12);
      return [...recents.slice(0, 5), ...defaults];
    }
    return allItems
      .map((item) => ({
        item,
        score: Math.max(
          fuzzyScore(item.label, q),
          fuzzyScore(item.subtitle || '', q) * 0.8,
          fuzzyScore(item.keywords || '', q) * 0.7,
        ),
      }))
      .filter((x) => x.score > 0)
      .sort((a, b) => b.score - a.score)
      .slice(0, 24)
      .map((x) => x.item);
  }, [allItems, query, recentIds]);

  useEffect(() => {
    setSelectedIdx(0);
  }, [query]);

  const executeItem = async (item: CommandPaletteAction) => {
    try {
      const nextRecents = [item.id, ...recentIds.filter((r) => r !== item.id)].slice(0, 8);
      setRecentIds(nextRecents);
      localStorage.setItem(RECENTS_KEY, JSON.stringify(nextRecents));
    } catch {
      /* ignore */
    }
    try {
      await item.run();
      onClose();
    } catch (err) {
      setBusyMsg(err instanceof Error ? err.message : 'Action failed');
    }
  };

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onClose();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSelectedIdx((i) => (filtered.length > 0 ? (i + 1) % filtered.length : 0));
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSelectedIdx((i) => (filtered.length > 0 ? (i - 1 + filtered.length) % filtered.length : 0));
      } else if (e.key === 'Enter' && filtered[selectedIdx]) {
        e.preventDefault();
        executeItem(filtered[selectedIdx]);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, filtered, selectedIdx]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 bg-black/60 flex items-start justify-center pt-[12vh] px-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-2xl bg-white border border-slate-200 rounded-xl shadow-2xl overflow-hidden">
        <div className="flex items-center gap-2.5 px-4 py-3 border-b border-slate-200">
          <Search className="w-4 h-4 text-teal-600 shrink-0" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Jump to host, instance, view, or run action (e.g. 'stop web', 'topology', '2fa')..."
            className="flex-1 text-sm bg-transparent focus:outline-none text-slate-900 placeholder-slate-400"
          />
          <kbd className="px-1.5 py-0.5 text-[10px] font-mono bg-slate-100 border border-slate-200 rounded text-slate-500">
            ESC
          </kbd>
        </div>

        {busyMsg && (
          <div className="px-4 py-2 text-xs bg-teal-50 text-teal-800 border-b border-teal-100">{busyMsg}</div>
        )}

        <div className="max-h-[55vh] overflow-y-auto divide-y divide-slate-100">
          {filtered.length === 0 ? (
            <div className="py-10 text-center text-xs text-slate-500">No matching hosts, instances, or actions.</div>
          ) : (
            filtered.map((item, idx) => {
              const active = idx === selectedIdx;
              return (
                <button
                  key={`${item.group}-${item.id}`}
                  type="button"
                  onMouseEnter={() => setSelectedIdx(idx)}
                  onClick={() => executeItem(item)}
                  className={`w-full px-4 py-2.5 flex items-center justify-between text-left transition cursor-pointer ${
                    active ? 'bg-teal-50' : 'hover:bg-slate-50'
                  }`}
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <div className="shrink-0">{item.group === 'Recent' ? <Clock className="w-4 h-4 text-slate-400" /> : item.icon}</div>
                    <div className="min-w-0">
                      <div className="text-xs font-semibold text-slate-900 truncate">{item.label}</div>
                      {item.subtitle && <div className="text-[11px] text-slate-500 truncate">{item.subtitle}</div>}
                    </div>
                  </div>
                  <div className="flex items-center gap-2 shrink-0 ml-3">
                    <span className="px-1.5 py-0.5 text-[10px] rounded bg-slate-100 text-slate-600 font-medium">
                      {item.group}
                    </span>
                    {active && <CornerDownLeft className="w-3.5 h-3.5 text-teal-600" />}
                  </div>
                </button>
              );
            })
          )}
        </div>

        <div className="px-4 py-2 bg-slate-50 border-t border-slate-200 flex items-center justify-between text-[11px] text-slate-500">
          <span>↑↓ Navigate · ↵ Run · Esc Close</span>
          <span>Ctrl+K / ⌘K anywhere</span>
        </div>
      </div>
    </div>
  );
};
