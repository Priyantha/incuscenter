import React, { useEffect, useState } from 'react';
import { Bell, CheckCircle2, AlertTriangle, Plus, Trash2, RefreshCw } from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import type { AlertEvent, AlertRule, Role } from '../types';
import { NotificationsPanel } from './NotificationsPanel';

interface AlertsViewProps {
  userRole: Role;
  initialTab?: 'alerts' | 'notifications';
  onUnreadChanged?: (count: number) => void;
}

export const AlertsView: React.FC<AlertsViewProps> = ({ userRole, initialTab = 'alerts', onUnreadChanged }) => {
  const [activeTab, setActiveTab] = useState<'alerts' | 'notifications'>(initialTab);
  const [rules, setRules] = useState<AlertRule[]>([]);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);
  const [events, setEvents] = useState<AlertEvent[]>([]);
  const [name, setName] = useState('');
  const [metric, setMetric] = useState<AlertRule['metric']>('storage_pool_pct');
  const [threshold, setThreshold] = useState(80);
  const [duration, setDuration] = useState(60);
  const [severity, setSeverity] = useState<'warning' | 'critical'>('critical');
  const [webhookURL, setWebhookURL] = useState('');

  const isAdmin = userRole === 'admin';
  const canOperate = userRole === 'admin' || userRole === 'operator';

  const load = async () => {
    try {
      const [rRes, eRes] = await Promise.all([api.alertRules(), api.alertEvents()]);
      setRules(rRes.rules || []);
      setEvents(eRes.events || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleCreateRule = async (e: React.FormEvent) => {
    e.preventDefault();
    await api.createAlertRule({
      name,
      metric,
      threshold,
      duration_sec: duration,
      severity,
      webhook_url: webhookURL,
      enabled: true,
    });
    setName('');
    setWebhookURL('');
    load();
  };

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-bold text-slate-900 flex items-center gap-2">
            <Bell className="w-5 h-5 text-amber-600" /> Alerts & Notifications
          </h1>
          <p className="text-xs text-slate-500">
            Threshold alert rules, active incidents, personal notification inbox, and 11-channel delivery connectors.
          </p>
        </div>
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setActiveTab('alerts')}
            className={`px-3 py-1.5 text-xs font-semibold rounded-md cursor-pointer ${
              activeTab === 'alerts'
                ? 'bg-amber-50 text-amber-900 border border-amber-200'
                : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            Alert Rules & Incidents ({events.filter((e) => e.status === 'firing').length})
          </button>
          <button
            type="button"
            onClick={() => setActiveTab('notifications')}
            className={`px-3 py-1.5 text-xs font-semibold rounded-md cursor-pointer ${
              activeTab === 'notifications'
                ? 'bg-teal-50 text-teal-900 border border-teal-200'
                : 'text-slate-600 hover:bg-slate-100'
            }`}
          >
            Inbox, Subscriptions & Delivery Channels
          </button>
          <button
            type="button"
            onClick={load}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold border border-slate-300 rounded-md hover:bg-slate-50 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" /> Refresh
          </button>
        </div>
      </div>

      {activeTab === 'notifications' ? (
        <NotificationsPanel userRole={userRole} onUnreadChanged={onUnreadChanged} />
      ) : (
        <>

      {/* Active & Recent Incidents */}
      <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
        <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800">
          Alert Incidents ({events.length})
        </div>
        <table className="w-full text-xs">
          <thead className="bg-slate-50 text-slate-600">
            <tr>
              <th className="text-left px-4 py-2">Status</th>
              <th className="text-left px-4 py-2">Severity</th>
              <th className="text-left px-4 py-2">Target</th>
              <th className="text-left px-4 py-2">Message</th>
              <th className="text-left px-4 py-2">Fired</th>
              {canOperate && <th className="text-right px-4 py-2">Action</th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-slate-100">
            {events.length === 0 ? (
              <tr>
                <td colSpan={6} className="px-4 py-8 text-center text-emerald-700 font-medium">
                  <CheckCircle2 className="w-4 h-4 inline mr-1.5" />
                  All monitored hosts, ZFS pools, and protected workloads are healthy.
                </td>
              </tr>
            ) : (
              events.map((ev) => (
                <tr key={ev.id} className="hover:bg-slate-50">
                  <td className="px-4 py-2.5">
                    <span
                      className={`px-2 py-0.5 rounded-full font-semibold uppercase text-[10px] ${
                        ev.status === 'firing'
                          ? 'bg-red-100 text-red-800'
                          : ev.status === 'acknowledged'
                          ? 'bg-amber-100 text-amber-800'
                          : 'bg-emerald-100 text-emerald-800'
                      }`}
                    >
                      {ev.status}
                    </span>
                  </td>
                  <td className="px-4 py-2.5 uppercase font-semibold">{ev.severity}</td>
                  <td className="px-4 py-2.5 font-mono text-slate-800">{ev.target_name}</td>
                  <td className="px-4 py-2.5 text-slate-700">
                    {ev.message}
                    {ev.acked_by && <span className="text-slate-400 ml-2">(acked by {ev.acked_by})</span>}
                  </td>
                  <td className="px-4 py-2.5 text-slate-500">{formatRelativeTime(ev.fired_at)}</td>
                  {canOperate && (
                    <td className="px-4 py-2.5 text-right">
                      {ev.status === 'firing' && (
                        <button
                          onClick={async () => {
                            await api.ackAlertEvent(ev.id);
                            load();
                          }}
                          className="px-2.5 py-1 text-[11px] font-semibold rounded bg-amber-100 text-amber-900 hover:bg-amber-200 cursor-pointer"
                        >
                          Acknowledge
                        </button>
                      )}
                    </td>
                  )}
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>

      {/* Rules List & Creator */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4">
        {isAdmin && (
          <form onSubmit={handleCreateRule} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h2 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Plus className="w-4 h-4 text-teal-600" /> Add Alert Rule
            </h2>
            <input
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Rule name (e.g. ZFS Pool > 85%)"
              className="w-full px-3 py-1.5 text-xs border border-slate-300 rounded-md"
            />
            <select
              value={metric}
              onChange={(e) => setMetric(e.target.value as AlertRule['metric'])}
              className="w-full px-3 py-1.5 text-xs border border-slate-300 rounded-md"
            >
              <option value="storage_pool_pct">Storage Pool Usage (%)</option>
              <option value="host_mem_pct">Host Memory Usage (%)</option>
              <option value="host_unreachable">Host Unreachable</option>
              <option value="instance_stopped">Protected Instance Stopped</option>
            </select>
            <div className="grid grid-cols-2 gap-2">
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Threshold</label>
                <input
                  type="number"
                  value={threshold}
                  onChange={(e) => setThreshold(Number(e.target.value))}
                  className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-[11px] font-semibold text-slate-600 mb-0.5">Duration (sec)</label>
                <input
                  type="number"
                  value={duration}
                  onChange={(e) => setDuration(Number(e.target.value))}
                  className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                />
              </div>
            </div>
            <select
              value={severity}
              onChange={(e) => setSeverity(e.target.value as 'warning' | 'critical')}
              className="w-full px-3 py-1.5 text-xs border border-slate-300 rounded-md"
            >
              <option value="warning">Warning</option>
              <option value="critical">Critical</option>
            </select>
            <input
              value={webhookURL}
              onChange={(e) => setWebhookURL(e.target.value)}
              placeholder="Webhook URL (optional, JSON POST)"
              className="w-full px-3 py-1.5 text-xs font-mono border border-slate-300 rounded-md"
            />
            <button
              type="submit"
              className="w-full py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
            >
              Save Rule
            </button>
          </form>
        )}

        <div className={`${isAdmin ? 'lg:col-span-2' : 'lg:col-span-3'} bg-white border border-slate-200 rounded-lg overflow-hidden`}>
          <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800 flex items-center gap-2">
            <AlertTriangle className="w-4 h-4 text-amber-600" /> Configured Alert Rules ({rules.length})
          </div>
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600">
              <tr>
                <th className="text-left px-4 py-2">Name</th>
                <th className="text-left px-4 py-2">Metric / Threshold</th>
                <th className="text-left px-4 py-2">Duration</th>
                <th className="text-left px-4 py-2">Severity</th>
                {isAdmin && <th className="text-right px-4 py-2">Actions</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {rules.map((r) => (
                <tr key={r.id}>
                  <td className="px-4 py-2.5 font-semibold text-slate-900">{r.name}</td>
                  <td className="px-4 py-2.5 font-mono text-slate-600">
                    {r.metric} ≥ {r.threshold}
                  </td>
                  <td className="px-4 py-2.5 text-slate-600">{r.duration_sec}s</td>
                  <td className="px-4 py-2.5 uppercase font-semibold">{r.severity}</td>
                  {isAdmin && (
                    <td className="px-4 py-2.5 text-right">
                      <button
                        onClick={async () => {
                          await api.deleteAlertRule(r.id);
                          load();
                        }}
                        className="text-red-500 hover:text-red-700 p-1 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
        </>
      )}
    </div>
  );
};
