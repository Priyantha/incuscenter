import React, { useEffect, useState } from 'react';
import { ChevronDown, ChevronUp, CheckCircle2, XCircle, Loader2, ListChecks, Radio } from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import type { TaskRecord } from '../types';

interface LiveIncusEvent {
  id: string;
  ts: string;
  host_name: string;
  type: string;
  action: string;
  source: string;
}

interface TasksDockProps {
  tasks: TaskRecord[];
}

export const TasksDock: React.FC<TasksDockProps> = ({ tasks }) => {
  const [open, setOpen] = useState(false);
  const [tab, setTab] = useState<'tasks' | 'events'>('tasks');
  const [sseConnected, setSseConnected] = useState(false);
  const [liveEvents, setLiveEvents] = useState<LiveIncusEvent[]>([]);

  // Subscribe to live Incus lifecycle/operation events via Server-Sent Events (OB05, AU04)
  useEffect(() => {
    const es = new EventSource('/api/v1/events/stream', { withCredentials: true });
    es.addEventListener('connected', () => setSseConnected(true));
    es.addEventListener('incus', (msg) => {
      try {
        const ev = JSON.parse((msg as MessageEvent).data || '{}');
        const meta = ev.metadata || {};
        const entry: LiveIncusEvent = {
          id: `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
          ts: ev.timestamp || new Date().toISOString(),
          host_name: ev.host_name || ev.host_id || 'host',
          type: ev.type || 'event',
          action: meta.action || meta.class || meta.description || ev.type || 'update',
          source: meta.source || (Array.isArray(meta.resources?.instances) ? meta.resources.instances[0] : '') || ev.project || '—',
        };
        setLiveEvents((prev) => [entry, ...prev].slice(0, 100));
      } catch {
        /* ignore malformed event */
      }
    });
    es.onerror = () => setSseConnected(false);
    return () => es.close();
  }, []);

  const runningCount = tasks.filter((t) => t.status === 'running' || t.status === 'pending').length;
  const failedCount = tasks.filter((t) => t.status === 'failed').length;

  return (
    <div className="border-t border-slate-300 bg-white shrink-0">
      <div className="w-full px-4 py-2 flex items-center justify-between text-xs font-semibold text-slate-700 hover:bg-slate-50">
        <div className="flex items-center gap-3">
          <button
            onClick={() => {
              setTab('tasks');
              setOpen((v) => (tab === 'tasks' ? !v : true));
            }}
            className={`flex items-center gap-1.5 cursor-pointer ${
              open && tab === 'tasks' ? 'text-teal-700' : 'text-slate-800'
            }`}
          >
            <ListChecks className="w-4 h-4 text-teal-600" />
            Recent Tasks ({tasks.length})
          </button>
          <button
            onClick={() => {
              setTab('events');
              setOpen((v) => (tab === 'events' ? !v : true));
            }}
            className={`flex items-center gap-1.5 px-2 py-0.5 rounded border cursor-pointer ${
              open && tab === 'events'
                ? 'bg-teal-50 border-teal-300 text-teal-800'
                : 'bg-slate-50 border-slate-200 text-slate-600 hover:bg-slate-100'
            }`}
            title="Live Incus Event Stream via SSE (OB05)"
          >
            <Radio className={`w-3.5 h-3.5 ${sseConnected ? 'text-emerald-600' : 'text-slate-400'}`} />
            Live Events ({liveEvents.length})
            {sseConnected && <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />}
          </button>
          {runningCount > 0 && (
            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-blue-100 text-blue-700">
              <Loader2 className="w-3 h-3 animate-spin" /> {runningCount} running
            </span>
          )}
          {failedCount > 0 && (
            <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-red-100 text-red-700">
              {failedCount} failed
            </span>
          )}
        </div>
        <button onClick={() => setOpen((v) => !v)} className="p-0.5 cursor-pointer" title="Toggle dock">
          {open ? <ChevronDown className="w-4 h-4" /> : <ChevronUp className="w-4 h-4" />}
        </button>
      </div>

      {open && tab === 'tasks' && (
        <div className="max-h-52 overflow-auto border-t border-slate-200">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 sticky top-0">
              <tr>
                <th className="text-left px-3 py-1.5 font-semibold">Action</th>
                <th className="text-left px-3 py-1.5 font-semibold">Target</th>
                <th className="text-left px-3 py-1.5 font-semibold">Host</th>
                <th className="text-left px-3 py-1.5 font-semibold">Status</th>
                <th className="text-left px-3 py-1.5 font-semibold">Initiated By</th>
                <th className="text-left px-3 py-1.5 font-semibold">Time</th>
                <th className="text-left px-3 py-1.5 font-semibold">Details</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {tasks.length === 0 ? (
                <tr>
                  <td colSpan={7} className="px-3 py-4 text-center text-slate-400">
                    No portal tasks recorded yet.
                  </td>
                </tr>
              ) : (
                tasks.map((t) => {
                  const prog =
                    t.progress && typeof t.progress === 'object'
                      ? (t.progress as { pct?: number; message?: string })
                      : null;
                  const detailText =
                    t.error_message ||
                    (prog?.message ? `${typeof prog.pct === 'number' ? `${prog.pct}% · ` : ''}${prog.message}` : '') ||
                    t.operation_id ||
                    '—';
                  return (
                    <tr key={t.id} className="hover:bg-slate-50">
                      <td className="px-3 py-1.5 font-mono text-slate-800">{t.action}</td>
                      <td className="px-3 py-1.5 font-medium text-slate-800">
                        {t.project}/{t.target_name}
                      </td>
                      <td className="px-3 py-1.5 text-slate-600">{t.host_id}</td>
                      <td className="px-3 py-1.5">
                        {t.status === 'succeeded' ? (
                          <span className="inline-flex items-center gap-1 text-emerald-700 font-semibold">
                            <CheckCircle2 className="w-3.5 h-3.5" /> Completed
                          </span>
                        ) : t.status === 'failed' ? (
                          <span className="inline-flex items-center gap-1 text-red-700 font-semibold">
                            <XCircle className="w-3.5 h-3.5" /> Failed
                          </span>
                        ) : (
                          <span className="inline-flex items-center gap-1.5 text-blue-700 font-semibold">
                            <Loader2 className="w-3.5 h-3.5 animate-spin" />{' '}
                            {typeof prog?.pct === 'number' ? `${prog.pct}%` : t.status}
                            <button
                              onClick={async () => {
                                if (window.confirm(`Cancel task "${t.action}"?`)) {
                                  await api.cancelTask(t.id).catch(() => {});
                                }
                              }}
                              className="ml-1 text-[10px] px-1.5 py-0.5 rounded bg-red-50 hover:bg-red-100 text-red-700 border border-red-200 cursor-pointer"
                              title="Cancel running operation (OB03)"
                            >
                              Cancel
                            </button>
                          </span>
                        )}
                      </td>
                      <td className="px-3 py-1.5 text-slate-600">{t.username}</td>
                      <td className="px-3 py-1.5 text-slate-500">{formatRelativeTime(t.created_at)}</td>
                      <td
                        className={`px-3 py-1.5 truncate max-w-md ${t.error_message ? 'text-red-600' : 'text-slate-600'}`}
                        title={detailText}
                      >
                        {detailText}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      )}

      {open && tab === 'events' && (
        <div className="max-h-52 overflow-auto border-t border-slate-200">
          <table className="w-full text-xs">
            <thead className="bg-slate-50 text-slate-600 sticky top-0">
              <tr>
                <th className="text-left px-3 py-1.5 font-semibold">Time</th>
                <th className="text-left px-3 py-1.5 font-semibold">Host</th>
                <th className="text-left px-3 py-1.5 font-semibold">Type</th>
                <th className="text-left px-3 py-1.5 font-semibold">Action / Event</th>
                <th className="text-left px-3 py-1.5 font-semibold">Resource</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {liveEvents.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-3 py-4 text-center text-slate-400">
                    {sseConnected
                      ? 'Connected to Incus live event stream — waiting for lifecycle & operation events...'
                      : 'Connecting to live event stream...'}
                  </td>
                </tr>
              ) : (
                liveEvents.map((ev) => (
                  <tr key={ev.id} className="hover:bg-slate-50">
                    <td className="px-3 py-1.5 text-slate-500 font-mono">
                      {new Date(ev.ts).toLocaleTimeString()}
                    </td>
                    <td className="px-3 py-1.5 font-semibold text-slate-800">{ev.host_name}</td>
                    <td className="px-3 py-1.5 font-mono text-teal-700">{ev.type}</td>
                    <td className="px-3 py-1.5 text-slate-800">{ev.action}</td>
                    <td className="px-3 py-1.5 font-mono text-slate-600 truncate max-w-md">{ev.source}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
};
