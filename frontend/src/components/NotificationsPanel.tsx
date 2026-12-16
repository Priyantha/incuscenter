import React, { useEffect, useState } from 'react';
import {
  Inbox,
  Send,
  Sliders,
  CheckCheck,
  Download,
  Plus,
  Trash2,
  RefreshCw,
  Edit3,
  Clock,
  CheckCircle2,
  AlertTriangle,
} from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import type { Role } from '../types';

interface NotificationsPanelProps {
  userRole: Role;
  onUnreadChanged?: (count: number) => void;
}

const CHANNEL_SCHEMAS: Record<
  string,
  { label: string; fields: Array<{ key: string; label: string; placeholder: string; secret?: boolean }> }
> = {
  smtp: {
    label: 'SMTP / Email',
    fields: [
      { key: 'host', label: 'SMTP Host', placeholder: 'smtp.example.com' },
      { key: 'port', label: 'Port', placeholder: '587' },
      { key: 'username', label: 'Username', placeholder: 'alerts@example.com' },
      { key: 'password', label: 'Password', placeholder: '••••••••', secret: true },
      { key: 'from', label: 'From Address', placeholder: 'incuscenter@example.com' },
      { key: 'to', label: 'Recipient(s) (comma-separated)', placeholder: 'ops@example.com' },
    ],
  },
  webhook: {
    label: 'Webhook (HMAC-SHA256)',
    fields: [
      { key: 'url', label: 'Webhook URL', placeholder: 'https://hooks.example.com/incus' },
      { key: 'secret', label: 'HMAC Signing Secret (optional)', placeholder: 'optional-secret', secret: true },
    ],
  },
  discord: {
    label: 'Discord',
    fields: [{ key: 'webhook_url', label: 'Discord Webhook URL', placeholder: 'https://discord.com/api/webhooks/...' }],
  },
  slack: {
    label: 'Slack',
    fields: [{ key: 'webhook_url', label: 'Slack Incoming Webhook URL', placeholder: 'https://hooks.slack.com/services/...' }],
  },
  teams: {
    label: 'Microsoft Teams',
    fields: [{ key: 'webhook_url', label: 'Teams Webhook URL', placeholder: 'https://outlook.office.com/webhook/...' }],
  },
  telegram: {
    label: 'Telegram',
    fields: [
      { key: 'bot_token', label: 'Bot Token', placeholder: '123456:ABC-DEF...', secret: true },
      { key: 'chat_id', label: 'Chat ID', placeholder: '-1001234567890' },
    ],
  },
  matrix: {
    label: 'Matrix',
    fields: [
      { key: 'homeserver_url', label: 'Homeserver URL', placeholder: 'https://matrix.example.org' },
      { key: 'room_id', label: 'Room ID', placeholder: '!abcdef:example.org' },
      { key: 'access_token', label: 'Access Token', placeholder: 'syt_...', secret: true },
    ],
  },
  rocketchat: {
    label: 'Rocket.Chat',
    fields: [{ key: 'webhook_url', label: 'Incoming Webhook URL', placeholder: 'https://chat.example.com/hooks/...' }],
  },
  gotify: {
    label: 'Gotify',
    fields: [
      { key: 'server_url', label: 'Gotify Server URL', placeholder: 'https://gotify.example.com' },
      { key: 'app_token', label: 'Application Token', placeholder: 'Axxxxxxxxxx', secret: true },
    ],
  },
  ntfy: {
    label: 'ntfy',
    fields: [
      { key: 'server_url', label: 'Server URL', placeholder: 'https://ntfy.sh' },
      { key: 'topic', label: 'Topic', placeholder: 'incuscenter-ops' },
      { key: 'token', label: 'Access Token (optional)', placeholder: 'tk_...', secret: true },
    ],
  },
  pushover: {
    label: 'Pushover',
    fields: [
      { key: 'api_token', label: 'Application API Token', placeholder: 'azGDORePK8gMaC0QOYAMyEEuzJnyUi', secret: true },
      { key: 'user_key', label: 'User / Group Key', placeholder: 'uQiRzpo4DXghDmr9QzzfQu27cmVRsG' },
    ],
  },
};

const CATEGORY_LABELS: Record<string, string> = {
  alerts: 'Threshold Alerts',
  host_health: 'Host Health & Reachability',
  lifecycle: 'Instance Lifecycle',
  backups: 'Backups & Replication',
  security: 'Security & Auth',
  tasks: 'Own Action Receipts',
};

export const NotificationsPanel: React.FC<NotificationsPanelProps> = ({ userRole, onUnreadChanged }) => {
  const isAdmin = userRole === 'admin';
  const [tab, setTab] = useState<'inbox' | 'subscriptions' | 'channels'>('inbox');
  const [msg, setMsg] = useState('');

  // Inbox state
  const [items, setItems] = useState<
    Array<{
      id: string;
      category: string;
      severity: string;
      title: string;
      message: string;
      host_id?: string;
      resource_name?: string;
      is_read: boolean;
      created_at: string;
    }>
  >([]);
  const [unreadCount, setUnreadCount] = useState(0);
  const [filterCat, setFilterCat] = useState('');
  const [filterSev, setFilterSev] = useState('');
  const [unreadOnly, setUnreadOnly] = useState(false);

  // Channels & Outbox state
  const [channels, setChannels] = useState<
    Array<{
      id: string;
      name: string;
      channel_type: string;
      config?: Record<string, string>;
      enabled: boolean;
      rate_limit_per_min: number;
    }>
  >([]);
  const [outbox, setOutbox] = useState<
    Array<{ id: string; channel_id: string; status: string; attempts: number; last_error?: string; created_at: string }>
  >([]);
  const [editingChId, setEditingChId] = useState<string | undefined>(undefined);
  const [chName, setChName] = useState('');
  const [chType, setChType] = useState('discord');
  const [chConfig, setChConfig] = useState<Record<string, string>>({});
  const [chEnabled, setChEnabled] = useState(true);
  const [chRateLimit, setChRateLimit] = useState(20);

  // Subscriptions state
  const [subs, setSubs] = useState<
    Record<
      string,
      { min_severity: string; channel_ids: string[]; quiet_hours_start: string; quiet_hours_end: string; enabled: boolean }
    >
  >({});

  const loadAll = async () => {
    try {
      const [inb, chRes, subRes] = await Promise.all([
        api.notificationInbox({
          category: filterCat || undefined,
          severity: filterSev || undefined,
          unread_only: unreadOnly,
          limit: 100,
        }),
        api.notificationChannels(),
        api.notificationSubscriptions(),
      ]);
      setItems(inb.notifications || []);
      setUnreadCount(inb.unread_count || 0);
      onUnreadChanged?.(inb.unread_count || 0);
      setChannels(chRes.channels || []);

      const subMap: typeof subs = {};
      for (const s of subRes.subscriptions || []) {
        subMap[s.category] = {
          min_severity: s.min_severity,
          channel_ids: s.channel_ids || [],
          quiet_hours_start: s.quiet_hours_start || '',
          quiet_hours_end: s.quiet_hours_end || '',
          enabled: s.enabled,
        };
      }
      setSubs(subMap);

      if (isAdmin) {
        const ob = await api.notificationOutbox();
        setOutbox(ob.outbox || []);
      }
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadAll();
  }, [filterCat, filterSev, unreadOnly]);

  const handleSaveChannel = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
    try {
      await api.saveNotificationChannel({
        id: editingChId,
        name: chName,
        channel_type: chType,
        config: chConfig,
        enabled: chEnabled,
        rate_limit_per_min: chRateLimit,
      });
      setMsg(editingChId ? 'Notification channel updated.' : 'Notification channel created.');
      setEditingChId(undefined);
      setChName('');
      setChConfig({});
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to save channel');
    }
  };

  const handleSaveSub = async (category: string) => {
    const cur = subs[category] || {
      min_severity: 'warning',
      channel_ids: [],
      quiet_hours_start: '',
      quiet_hours_end: '',
      enabled: true,
    };
    setMsg('');
    try {
      await api.saveNotificationSubscription({ category, ...cur });
      setMsg(`Saved subscription for ${CATEGORY_LABELS[category] || category}.`);
      loadAll();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to save subscription');
    }
  };

  const schema = CHANNEL_SCHEMAS[chType] || CHANNEL_SCHEMAS.webhook;

  return (
    <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
      <div className="px-4 py-3 border-b border-slate-200 flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setTab('inbox')}
            className={`px-3 py-1.5 text-xs font-semibold rounded-md flex items-center gap-1.5 cursor-pointer ${
              tab === 'inbox' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            <Inbox className="w-3.5 h-3.5" /> Inbox {unreadCount > 0 && <span className="px-1.5 py-0.2 bg-amber-600 text-white rounded-full text-[10px]">{unreadCount}</span>}
          </button>
          <button
            type="button"
            onClick={() => setTab('subscriptions')}
            className={`px-3 py-1.5 text-xs font-semibold rounded-md flex items-center gap-1.5 cursor-pointer ${
              tab === 'subscriptions' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            <Sliders className="w-3.5 h-3.5" /> Subscriptions & Quiet Hours
          </button>
          {isAdmin && (
            <button
              type="button"
              onClick={() => setTab('channels')}
              className={`px-3 py-1.5 text-xs font-semibold rounded-md flex items-center gap-1.5 cursor-pointer ${
                tab === 'channels' ? 'bg-teal-50 text-teal-900 border border-teal-200' : 'text-slate-600 hover:bg-slate-100'
              }`}
            >
              <Send className="w-3.5 h-3.5" /> Delivery Channels ({channels.length})
            </button>
          )}
        </div>
        <button
          type="button"
          onClick={loadAll}
          className="px-2.5 py-1 text-xs border border-slate-300 rounded hover:bg-slate-50 flex items-center gap-1 cursor-pointer"
        >
          <RefreshCw className="w-3 h-3" /> Refresh
        </button>
      </div>

      {msg && <div className="px-4 py-2 text-xs bg-teal-50 text-teal-800 border-b border-teal-100">{msg}</div>}

      {tab === 'inbox' && (
        <div className="p-4 space-y-3 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <select
                value={filterCat}
                onChange={(e) => setFilterCat(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded bg-white"
              >
                <option value="">All Categories</option>
                {Object.entries(CATEGORY_LABELS).map(([k, label]) => (
                  <option key={k} value={k}>
                    {label}
                  </option>
                ))}
              </select>
              <select
                value={filterSev}
                onChange={(e) => setFilterSev(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded bg-white"
              >
                <option value="">All Severities</option>
                <option value="critical">Critical</option>
                <option value="warning">Warning</option>
                <option value="info">Info</option>
              </select>
              <label className="flex items-center gap-1.5 cursor-pointer">
                <input type="checkbox" checked={unreadOnly} onChange={(e) => setUnreadOnly(e.target.checked)} />
                Unread only
              </label>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={async () => {
                  await api.markAllNotificationsRead();
                  loadAll();
                }}
                className="px-2.5 py-1 bg-slate-100 hover:bg-slate-200 text-slate-800 font-semibold rounded flex items-center gap-1 cursor-pointer"
              >
                <CheckCheck className="w-3.5 h-3.5" /> Mark all read
              </button>
              <a
                href="/api/v1/notifications/inbox/export.csv"
                className="px-2.5 py-1 border border-slate-300 hover:bg-slate-50 text-slate-700 font-semibold rounded flex items-center gap-1"
              >
                <Download className="w-3.5 h-3.5" /> CSV
              </a>
            </div>
          </div>

          {items.length === 0 ? (
            <div className="py-8 text-center text-slate-500">No notifications matching current filters.</div>
          ) : (
            <div className="divide-y divide-slate-100 border border-slate-200 rounded-lg overflow-hidden">
              {items.map((n) => (
                <div
                  key={n.id}
                  className={`px-3.5 py-2.5 flex items-start justify-between gap-3 ${!n.is_read ? 'bg-teal-50/40' : ''}`}
                >
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span
                        className={`px-1.5 py-0.5 text-[10px] uppercase font-bold rounded ${
                          n.severity === 'critical'
                            ? 'bg-red-100 text-red-800'
                            : n.severity === 'warning'
                              ? 'bg-amber-100 text-amber-800'
                              : 'bg-slate-100 text-slate-700'
                        }`}
                      >
                        {n.severity}
                      </span>
                      <span className="font-semibold text-slate-900">{n.title}</span>
                      <span className="text-[10px] text-slate-400">{CATEGORY_LABELS[n.category] || n.category}</span>
                    </div>
                    <div className="text-slate-600 mt-0.5">{n.message}</div>
                    <div className="text-[10px] text-slate-400 mt-0.5">
                      {formatRelativeTime(n.created_at)} {n.resource_name ? `· ${n.resource_name}` : ''}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={async () => {
                      await api.markNotificationRead(n.id, !n.is_read);
                      loadAll();
                    }}
                    className="px-2 py-1 text-[11px] border border-slate-300 rounded hover:bg-slate-50 shrink-0 cursor-pointer"
                  >
                    {n.is_read ? 'Mark unread' : 'Mark read'}
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'subscriptions' && (
        <div className="p-4 space-y-3 text-xs">
          <div className="text-slate-600">
            Configure opt-in alert subscriptions, delivery channels, and optional UTC quiet hours (notifications during quiet hours are deferred, never dropped).
          </div>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
            {Object.entries(CATEGORY_LABELS).map(([cat, label]) => {
              const cur = subs[cat] || {
                min_severity: 'warning',
                channel_ids: [],
                quiet_hours_start: '',
                quiet_hours_end: '',
                enabled: false,
              };
              const updateLocal = (patch: Partial<typeof cur>) =>
                setSubs((prev) => ({ ...prev, [cat]: { ...cur, ...patch } }));
              return (
                <div key={cat} className="border border-slate-200 rounded-lg p-3 space-y-2">
                  <div className="flex items-center justify-between">
                    <label className="font-semibold text-slate-900 flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={cur.enabled}
                        onChange={(e) => updateLocal({ enabled: e.target.checked })}
                      />
                      {label}
                    </label>
                    <select
                      value={cur.min_severity}
                      onChange={(e) => updateLocal({ min_severity: e.target.value })}
                      className="px-2 py-0.5 border border-slate-300 rounded bg-white text-[11px]"
                    >
                      <option value="info">Min: Info</option>
                      <option value="warning">Min: Warning</option>
                      <option value="critical">Min: Critical</option>
                    </select>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {channels.map((c) => {
                      const checked = cur.channel_ids.includes(c.id);
                      return (
                        <label
                          key={c.id}
                          className={`px-2 py-0.5 rounded border text-[11px] flex items-center gap-1 cursor-pointer ${
                            checked ? 'bg-teal-50 border-teal-300 text-teal-900' : 'border-slate-200 text-slate-600'
                          }`}
                        >
                          <input
                            type="checkbox"
                            checked={checked}
                            onChange={(e) => {
                              const next = e.target.checked
                                ? [...cur.channel_ids, c.id]
                                : cur.channel_ids.filter((id) => id !== c.id);
                              updateLocal({ channel_ids: next });
                            }}
                          />
                          {c.name}
                        </label>
                      );
                    })}
                    {channels.length === 0 && <span className="text-[11px] text-slate-400">In-app inbox only (no external channels yet)</span>}
                  </div>
                  <div className="flex items-center gap-2">
                    <Clock className="w-3.5 h-3.5 text-slate-400" />
                    <span className="text-[11px] text-slate-500">Quiet UTC:</span>
                    <input
                      type="text"
                      placeholder="22:00"
                      value={cur.quiet_hours_start}
                      onChange={(e) => updateLocal({ quiet_hours_start: e.target.value })}
                      className="w-16 px-1.5 py-0.5 border border-slate-300 rounded font-mono text-[11px]"
                    />
                    <span>–</span>
                    <input
                      type="text"
                      placeholder="07:00"
                      value={cur.quiet_hours_end}
                      onChange={(e) => updateLocal({ quiet_hours_end: e.target.value })}
                      className="w-16 px-1.5 py-0.5 border border-slate-300 rounded font-mono text-[11px]"
                    />
                    <button
                      type="button"
                      onClick={() => handleSaveSub(cat)}
                      className="ml-auto px-2.5 py-1 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
                    >
                      Save
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {tab === 'channels' && isAdmin && (
        <div className="p-4 space-y-4 text-xs">
          <form onSubmit={handleSaveChannel} className="border border-slate-200 rounded-lg p-3.5 space-y-3 bg-slate-50/50">
            <div className="font-bold text-slate-800 flex items-center gap-1.5">
              <Plus className="w-3.5 h-3.5 text-teal-600" />
              {editingChId ? 'Edit Delivery Channel' : 'Add Delivery Channel (11 Connectors)'}
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2">
              <input
                type="text"
                required
                value={chName}
                onChange={(e) => setChName(e.target.value)}
                placeholder="Channel Name (e.g. Ops Discord)"
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              />
              <select
                value={chType}
                onChange={(e) => {
                  setChType(e.target.value);
                  setChConfig({});
                }}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              >
                {Object.entries(CHANNEL_SCHEMAS).map(([k, v]) => (
                  <option key={k} value={k}>
                    {v.label}
                  </option>
                ))}
              </select>
              <div className="flex items-center gap-2">
                <input
                  type="number"
                  min={1}
                  max={300}
                  value={chRateLimit}
                  onChange={(e) => setChRateLimit(Number(e.target.value))}
                  className="w-20 px-2 py-1.5 border border-slate-300 rounded bg-white"
                  title="Max notifications per minute"
                />
                <span className="text-slate-500">/min</span>
                <label className="ml-auto flex items-center gap-1 cursor-pointer">
                  <input type="checkbox" checked={chEnabled} onChange={(e) => setChEnabled(e.target.checked)} />
                  Enabled
                </label>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
              {schema.fields.map((f) => (
                <div key={f.key}>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">{f.label}</label>
                  <input
                    type={f.secret ? 'password' : 'text'}
                    value={chConfig[f.key] || ''}
                    onChange={(e) => setChConfig((prev) => ({ ...prev, [f.key]: e.target.value }))}
                    placeholder={f.placeholder}
                    className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono text-[11px]"
                  />
                </div>
              ))}
            </div>

            <div className="flex gap-2">
              <button
                type="submit"
                className="px-3.5 py-1.5 bg-[#087363] hover:bg-[#065d51] text-white font-semibold rounded cursor-pointer"
              >
                {editingChId ? 'Update Channel' : 'Save Channel'}
              </button>
              {editingChId && (
                <button
                  type="button"
                  onClick={() => {
                    setEditingChId(undefined);
                    setChName('');
                    setChConfig({});
                  }}
                  className="px-3 py-1.5 bg-slate-200 text-slate-700 rounded cursor-pointer"
                >
                  Cancel
                </button>
              )}
            </div>
          </form>

          <div className="border border-slate-200 rounded-lg overflow-hidden">
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600">
                <tr>
                  <th className="text-left px-3 py-2">Name</th>
                  <th className="text-left px-3 py-2">Type</th>
                  <th className="text-left px-3 py-2">Rate Limit</th>
                  <th className="text-left px-3 py-2">Status</th>
                  <th className="text-right px-3 py-2">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {channels.map((c) => (
                  <tr key={c.id}>
                    <td className="px-3 py-2 font-semibold text-slate-900">{c.name}</td>
                    <td className="px-3 py-2 uppercase text-[11px] font-mono text-slate-600">{c.channel_type}</td>
                    <td className="px-3 py-2 text-slate-500">{c.rate_limit_per_min}/min</td>
                    <td className="px-3 py-2">
                      <span
                        className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                          c.enabled ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-600'
                        }`}
                      >
                        {c.enabled ? 'Enabled' : 'Disabled'}
                      </span>
                    </td>
                    <td className="px-3 py-2 text-right space-x-1.5">
                      <button
                        type="button"
                        onClick={async () => {
                          setMsg(`Sending test to ${c.name}...`);
                          try {
                            await api.testNotificationChannel(c.id);
                            setMsg(`Test notification delivered to ${c.name}!`);
                          } catch (err) {
                            setMsg(`Test failed: ${err instanceof Error ? err.message : 'error'}`);
                          }
                        }}
                        className="px-2 py-0.5 border border-teal-300 text-teal-800 rounded hover:bg-teal-50 cursor-pointer"
                      >
                        Test
                      </button>
                      <button
                        type="button"
                        onClick={() => {
                          setEditingChId(c.id);
                          setChName(c.name);
                          setChType(c.channel_type);
                          setChConfig(c.config || {});
                          setChEnabled(c.enabled);
                          setChRateLimit(c.rate_limit_per_min);
                        }}
                        className="p-1 text-slate-600 hover:text-teal-700 cursor-pointer"
                        title="Edit"
                      >
                        <Edit3 className="w-3.5 h-3.5 inline" />
                      </button>
                      <button
                        type="button"
                        onClick={async () => {
                          if (!window.confirm(`Delete channel ${c.name}?`)) return;
                          await api.deleteNotificationChannel(c.id);
                          loadAll();
                        }}
                        className="p-1 text-red-600 hover:text-red-800 cursor-pointer"
                        title="Delete"
                      >
                        <Trash2 className="w-3.5 h-3.5 inline" />
                      </button>
                    </td>
                  </tr>
                ))}
                {channels.length === 0 && (
                  <tr>
                    <td colSpan={5} className="px-3 py-6 text-center text-slate-400">
                      No delivery channels configured yet.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>

          {outbox.length > 0 && (
            <div className="border border-slate-200 rounded-lg overflow-hidden">
              <div className="px-3 py-2 bg-slate-50 border-b border-slate-200 font-semibold text-slate-700">
                Recent Outbox Deliveries ({outbox.length})
              </div>
              <div className="max-h-44 overflow-y-auto divide-y divide-slate-100">
                {outbox.map((o) => (
                  <div key={o.id} className="px-3 py-1.5 flex items-center justify-between text-[11px]">
                    <div className="flex items-center gap-2">
                      {o.status === 'sent' ? (
                        <CheckCircle2 className="w-3.5 h-3.5 text-emerald-600" />
                      ) : (
                        <AlertTriangle className="w-3.5 h-3.5 text-amber-600" />
                      )}
                      <span className="font-mono text-slate-600">{o.channel_id}</span>
                      <span className="uppercase font-semibold">{o.status}</span>
                      <span className="text-slate-400">attempts: {o.attempts}</span>
                      {o.last_error && <span className="text-red-600 truncate max-w-xs">{o.last_error}</span>}
                    </div>
                    <span className="text-slate-400">{formatRelativeTime(o.created_at)}</span>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
};
