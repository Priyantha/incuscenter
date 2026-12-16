import React, { useEffect, useState } from 'react';
import { Folder, FileText, Download, Save, ArrowUp, RefreshCw, Trash2, Plus, Upload } from 'lucide-react';
import { api } from '../api';
import { GuestUpdatesAndScripts } from './GuestUpdatesAndScripts';
import type { Role } from '../types';

interface GuestFilesTabProps {
  hostId: string;
  project: string;
  instanceName: string;
  userRole: Role;
}

export const GuestFilesTab: React.FC<GuestFilesTabProps> = ({ hostId, project, instanceName, userRole }) => {
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const [curPath, setCurPath] = useState('/etc');
  const [kind, setKind] = useState<'directory' | 'file'>('directory');
  const [entries, setEntries] = useState<string[]>([]);
  const [content, setContent] = useState('');
  const [loading, setLoading] = useState(false);
  const [msg, setMsg] = useState('');

  const loadPath = async (target: string) => {
    setLoading(true);
    setMsg('');
    try {
      const res = await api.readInstanceFile(hostId, instanceName, project, target);
      setCurPath(res.path);
      setKind(res.type);
      if (res.type === 'directory') {
        setEntries((res.entries || []).slice().sort());
      } else {
        setContent(res.content || '');
      }
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to read path');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (canOperate) loadPath('/etc');
  }, [hostId, project, instanceName]);

  if (!canOperate) {
    return (
      <div className="bg-amber-50 border border-amber-200 rounded-lg p-5 text-sm text-amber-900">
        Guest file transfer requires <strong>Operator</strong> or <strong>Admin</strong> permissions.
      </div>
    );
  }

  const goUp = () => {
    const parts = curPath.replace(/\/+$/, '').split('/').filter(Boolean);
    parts.pop();
    loadPath('/' + parts.join('/'));
  };

  const handleSave = async () => {
    setLoading(true);
    setMsg('');
    try {
      await api.writeInstanceFile(hostId, instanceName, project, curPath, content);
      setMsg(`Saved ${curPath}.`);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Write failed');
    } finally {
      setLoading(false);
    }
  };

  return (
    <>
    <div className="bg-white border border-slate-200 rounded-lg overflow-hidden text-xs">
      <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 flex flex-wrap items-center justify-between gap-2">
        <form
          onSubmit={(e) => {
            e.preventDefault();
            loadPath(curPath);
          }}
          className="flex items-center gap-2 flex-1 min-w-[260px]"
        >
          <button
            type="button"
            onClick={goUp}
            className="p-1.5 rounded border border-slate-300 bg-white hover:bg-slate-100 cursor-pointer"
            title="Parent directory"
          >
            <ArrowUp className="w-3.5 h-3.5" />
          </button>
          <input
            value={curPath}
            onChange={(e) => setCurPath(e.target.value)}
            className="flex-1 px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white"
          />
          <button
            type="submit"
            disabled={loading}
            className="px-3 py-1.5 rounded bg-slate-800 hover:bg-slate-900 text-white font-semibold cursor-pointer inline-flex items-center gap-1"
          >
            <RefreshCw className="w-3.5 h-3.5" /> Open
          </button>
        </form>
        <div className="flex items-center gap-1.5">
          {['/', '/etc', '/var/log', '/root', '/tmp'].map((q) => (
            <button
              key={q}
              type="button"
              onClick={() => loadPath(q)}
              className="px-2 py-1 rounded border border-slate-200 bg-white hover:bg-slate-100 font-mono text-[11px] text-slate-700 cursor-pointer"
            >
              {q}
            </button>
          ))}
          <button
            type="button"
            onClick={() => {
              const p = window.prompt('Create or edit file at path:', curPath.endsWith('/') ? curPath + 'newfile.txt' : curPath + '/newfile.txt');
              if (!p?.trim()) return;
              setCurPath(p.trim());
              setKind('file');
              setContent('');
            }}
            className="inline-flex items-center gap-1 px-2 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
          >
            <Plus className="w-3 h-3" /> New File
          </button>
          <label className="inline-flex items-center gap-1 px-2 py-1 rounded border border-indigo-300 bg-indigo-50 hover:bg-indigo-100 text-indigo-900 font-semibold cursor-pointer">
            <Upload className="w-3 h-3" /> Upload File
            <input
              type="file"
              className="hidden"
              onChange={async (e) => {
                const file = e.target.files?.[0];
                e.target.value = '';
                if (!file) return;
                const dir = kind === 'directory' ? curPath.replace(/\/+$/, '') : curPath.replace(/\/[^/]+$/, '');
                const dest = `${dir || ''}/${file.name}`;
                setLoading(true);
                setMsg('');
                try {
                  const res = await api.uploadInstanceFile(hostId, instanceName, project, dest, file);
                  setMsg(`Uploaded ${file.name} (${res.bytes} bytes) → ${res.path}.`);
                  if (kind === 'directory') loadPath(curPath);
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Upload failed');
                } finally {
                  setLoading(false);
                }
              }}
            />
          </label>
        </div>
        {kind === 'file' && (
          <div className="flex items-center gap-2">
            <a
              href={`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/files/download?project=${encodeURIComponent(project)}&path=${encodeURIComponent(curPath)}`}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 font-semibold text-slate-700"
            >
              <Download className="w-3.5 h-3.5" /> Download
            </a>
            <button
              type="button"
              onClick={async () => {
                if (!window.confirm(`Delete file ${curPath} inside ${instanceName}?`)) return;
                try {
                  await api.deleteInstanceFile(hostId, instanceName, project, curPath);
                  setMsg(`Deleted ${curPath}.`);
                  goUp();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Delete failed');
                }
              }}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded border border-red-300 bg-red-50 hover:bg-red-100 font-semibold text-red-800 cursor-pointer"
            >
              <Trash2 className="w-3.5 h-3.5" /> Delete
            </button>
            <button
              onClick={handleSave}
              disabled={loading}
              className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              <Save className="w-3.5 h-3.5" /> Save File
            </button>
          </div>
        )}
      </div>

      {msg && <div className="px-4 py-2 bg-teal-50 text-teal-900 border-b border-teal-200">{msg}</div>}

      {kind === 'directory' ? (
        <div className="max-h-[420px] overflow-auto divide-y divide-slate-100">
          {entries.length === 0 ? (
            <div className="p-6 text-center text-slate-400">Directory is empty.</div>
          ) : (
            entries.map((entry) => {
              const full = curPath.endsWith('/') ? curPath + entry : curPath + '/' + entry;
              return (
                <button
                  key={entry}
                  onClick={() => loadPath(full)}
                  className="w-full px-4 py-2 text-left hover:bg-teal-50/40 flex items-center gap-2 font-mono text-slate-800 cursor-pointer"
                >
                  {entry.includes('.') ? (
                    <FileText className="w-3.5 h-3.5 text-slate-400" />
                  ) : (
                    <Folder className="w-3.5 h-3.5 text-teal-600" />
                  )}
                  <span>{entry}</span>
                </button>
              );
            })
          )}
        </div>
      ) : (
        <textarea
          value={content}
          onChange={(e) => setContent(e.target.value)}
          rows={20}
          className="w-full p-4 font-mono text-xs bg-[#0b1622] text-slate-100 focus:outline-none"
        />
      )}
    </div>
    <GuestUpdatesAndScripts hostId={hostId} project={project} instanceName={instanceName} isRunning={true} />
    </>
  );
};
