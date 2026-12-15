import React, { useEffect, useState } from 'react';
import { Shield, Plus, Trash2 } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot, Role, User } from '../types';

interface ScopedGrantsPanelProps {
  users: User[];
  snapshots: HostSnapshot[];
}

export const ScopedGrantsPanel: React.FC<ScopedGrantsPanelProps> = ({ users, snapshots }) => {
  const [grants, setGrants] = useState<Array<{ id: number; user_id: number; username: string; host_id: string; project: string; role: Role }>>([]);
  const [userId, setUserId] = useState<number>(users[0]?.id || 0);
  const [hostId, setHostId] = useState('*');
  const [project, setProject] = useState('*');
  const [role, setRole] = useState<Role>('operator');
  const [msg, setMsg] = useState('');

  const load = async () => {
    try {
      const res = await api.listUserGrants();
      setGrants(res.grants || []);
    } catch {
      setGrants([]);
    }
  };

  useEffect(() => {
    load();
  }, []);

  useEffect(() => {
    if (!userId && users.length > 0) setUserId(users[0].id);
  }, [users]);

  const hostNameById = new Map(snapshots.map((s) => [s.host.id, s.host.name]));

  return (
    <div className="bg-white border border-slate-200 rounded-lg overflow-hidden text-xs">
      <div className="px-4 py-3 border-b border-slate-200 flex items-center justify-between">
        <div>
          <h3 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Shield className="w-4 h-4 text-teal-600" /> Scoped Object Permissions &amp; Inheritance
          </h3>
          <p className="text-slate-500">
            Grant per-host and per-project roles that override or refine a user&apos;s inherited global role.
          </p>
        </div>
      </div>

      <div className="p-4 space-y-3">
        {msg && <div className="px-3 py-1.5 rounded bg-teal-50 border border-teal-200 text-teal-900">{msg}</div>}

        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!userId) return;
            setMsg('');
            try {
              await api.createUserGrant({ user_id: userId, host_id: hostId, project: project.trim() || '*', role });
              setMsg('Scoped permission grant saved.');
              load();
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to save grant');
            }
          }}
          className="grid grid-cols-1 md:grid-cols-5 gap-2 items-center"
        >
          <select
            value={userId}
            onChange={(e) => setUserId(Number(e.target.value))}
            className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
          >
            {users.map((u) => (
              <option key={u.id} value={u.id}>
                {u.username} ({u.role})
              </option>
            ))}
          </select>
          <select
            value={hostId}
            onChange={(e) => setHostId(e.target.value)}
            className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
          >
            <option value="*">All Hosts (*)</option>
            {snapshots.map((s) => (
              <option key={s.host.id} value={s.host.id}>
                {s.host.name}
              </option>
            ))}
          </select>
          <input
            value={project}
            onChange={(e) => setProject(e.target.value)}
            placeholder="Project (* or default)"
            className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
          />
          <select
            value={role}
            onChange={(e) => setRole(e.target.value as Role)}
            className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
          >
            <option value="viewer">Viewer</option>
            <option value="operator">Operator</option>
            <option value="admin">Admin</option>
          </select>
          <button
            type="submit"
            className="inline-flex items-center justify-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> Add Grant
          </button>
        </form>

        <div className="divide-y divide-slate-100 border border-slate-200 rounded">
          {grants.length === 0 ? (
            <div className="px-3 py-3 text-slate-400">
              No scoped overrides defined — all users inherit their global account role across hosts and projects.
            </div>
          ) : (
            grants.map((g) => (
              <div key={g.id} className="px-3 py-2 flex items-center justify-between">
                <div className="flex items-center gap-2">
                  <span className="font-semibold text-slate-900">{g.username}</span>
                  <span className="text-slate-400">→</span>
                  <span className="font-mono text-slate-700">
                    {g.host_id === '*' ? 'All Hosts' : hostNameById.get(g.host_id) || g.host_id}
                  </span>
                  <span className="text-slate-400">/</span>
                  <span className="font-mono text-slate-700">{g.project === '*' ? 'All Projects' : g.project}</span>
                  <span className="px-2 py-0.5 rounded-full bg-teal-100 text-teal-800 uppercase font-semibold text-[10px]">
                    {g.role}
                  </span>
                </div>
                <button
                  type="button"
                  onClick={async () => {
                    await api.deleteUserGrant(g.id);
                    load();
                  }}
                  className="text-red-600 hover:text-red-800 cursor-pointer"
                  title="Remove grant"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
};
