import React, { useEffect, useState } from 'react';
import { RefreshCw, Play, Plus, Trash2, Terminal, Package } from 'lucide-react';
import { api } from '../api';

interface GuestUpdatesAndScriptsProps {
  hostId: string;
  project: string;
  instanceName: string;
  isRunning: boolean;
}

export const GuestUpdatesAndScripts: React.FC<GuestUpdatesAndScriptsProps> = ({
  hostId,
  project,
  instanceName,
  isRunning,
}) => {
  const [busy, setBusy] = useState(false);
  const [output, setOutput] = useState<{ rc: number; stdout: string; stderr: string; title: string } | null>(null);
  const [scripts, setScripts] = useState<Array<{ id: string; name: string; description: string; interpreter: string; body: string }>>([]);
  const [showNew, setShowNew] = useState(false);
  const [sName, setSName] = useState('');
  const [sDesc, setSDesc] = useState('');
  const [sBody, setSBody] = useState('#!/bin/sh\nuname -a\ndf -h\n');

  const loadScripts = async () => {
    try {
      const res = await api.listGuestScripts();
      setScripts(res.scripts || []);
    } catch {
      setScripts([]);
    }
  };

  useEffect(() => {
    loadScripts();
  }, []);

  const runUpdates = async (action: 'check' | 'upgrade') => {
    if (action === 'upgrade' && !window.confirm(`Apply OS package upgrades inside ${instanceName}?`)) return;
    setBusy(true);
    try {
      const res = await api.guestUpdates(hostId, instanceName, project, action);
      setOutput({
        rc: res.return_code,
        stdout: res.stdout,
        stderr: res.stderr,
        title: action === 'check' ? 'Available Guest OS Updates' : 'Guest OS Package Upgrade',
      });
    } catch (err) {
      setOutput({
        rc: 1,
        stdout: '',
        stderr: err instanceof Error ? err.message : 'Guest update command failed',
        title: 'Guest OS Update Error',
      });
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-4 text-xs mt-4">
      {/* Guest OS Software Updates */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Package className="w-4 h-4 text-teal-600" /> Guest OS Software Updates
            </h4>
            <p className="text-slate-500">
              Detect apt / dnf / apk inside the running guest to check or apply package updates.
            </p>
          </div>
          <div className="flex gap-2">
            <button
              type="button"
              disabled={!isRunning || busy}
              onClick={() => runUpdates('check')}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 font-semibold text-slate-700 cursor-pointer"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${busy ? 'animate-spin' : ''}`} /> Check Updates
            </button>
            <button
              type="button"
              disabled={!isRunning || busy}
              onClick={() => runUpdates('upgrade')}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white font-semibold cursor-pointer"
            >
              <Play className="w-3.5 h-3.5" /> Apply Upgrades
            </button>
          </div>
        </div>
      </div>

      {/* Post-Deploy Script Library */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div className="flex items-center justify-between">
          <div>
            <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Terminal className="w-4 h-4 text-teal-600" /> Post-Deploy Script Library
            </h4>
            <p className="text-slate-500">Save reusable shell scripts and run them on any running workload with 1 click.</p>
          </div>
          <button
            type="button"
            onClick={() => setShowNew((v) => !v)}
            className="inline-flex items-center gap-1 px-3 py-1.5 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> New Script
          </button>
        </div>

        {showNew && (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              await api.createGuestScript({ name: sName.trim(), description: sDesc.trim(), body: sBody });
              setSName('');
              setSDesc('');
              setShowNew(false);
              loadScripts();
            }}
            className="space-y-2 p-3 bg-slate-50 border border-slate-200 rounded-lg"
          >
            <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
              <input
                required
                placeholder="Script name (e.g. Harden SSH)"
                value={sName}
                onChange={(e) => setSName(e.target.value)}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              />
              <input
                placeholder="Description"
                value={sDesc}
                onChange={(e) => setSDesc(e.target.value)}
                className="px-2.5 py-1.5 border border-slate-300 rounded bg-white"
              />
            </div>
            <textarea
              required
              rows={4}
              value={sBody}
              onChange={(e) => setSBody(e.target.value)}
              className="w-full p-2 border border-slate-300 rounded bg-white font-mono"
            />
            <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] text-white font-semibold cursor-pointer">
              Save Script
            </button>
          </form>
        )}

        <div className="divide-y divide-slate-100 border border-slate-200 rounded">
          {scripts.length === 0 ? (
            <div className="px-3 py-3 text-slate-400">No saved guest scripts yet.</div>
          ) : (
            scripts.map((sc) => (
              <div key={sc.id} className="px-3 py-2 flex items-center justify-between gap-2">
                <div>
                  <span className="font-semibold text-slate-900">{sc.name}</span>
                  {sc.description && <span className="ml-2 text-slate-500">{sc.description}</span>}
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={!isRunning || busy}
                    onClick={async () => {
                      setBusy(true);
                      try {
                        const res = await api.runGuestScript(hostId, instanceName, project, sc.id);
                        setOutput({ rc: res.return_code, stdout: res.stdout, stderr: res.stderr, title: `Script: ${sc.name}` });
                      } catch (err) {
                        setOutput({ rc: 1, stdout: '', stderr: err instanceof Error ? err.message : 'Run failed', title: sc.name });
                      } finally {
                        setBusy(false);
                      }
                    }}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-teal-50 hover:bg-teal-100 text-teal-800 border border-teal-200 font-semibold disabled:opacity-40 cursor-pointer"
                  >
                    <Play className="w-3 h-3" /> Run
                  </button>
                  <button
                    type="button"
                    onClick={async () => {
                      await api.deleteGuestScript(sc.id);
                      loadScripts();
                    }}
                    className="text-red-600 hover:text-red-800 cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
            ))
          )}
        </div>
      </div>

      {output && (
        <div className="bg-slate-900 text-slate-100 rounded-lg p-3 font-mono text-[11px] space-y-1.5">
          <div className="flex items-center justify-between border-b border-slate-700 pb-1">
            <span className="font-bold text-teal-300">{output.title}</span>
            <span className={output.rc === 0 ? 'text-emerald-400' : 'text-red-400'}>exit {output.rc}</span>
          </div>
          {output.stdout && <pre className="whitespace-pre-wrap max-h-60 overflow-auto">{output.stdout}</pre>}
          {output.stderr && <pre className="whitespace-pre-wrap text-red-300 max-h-40 overflow-auto">{output.stderr}</pre>}
          {!output.stdout && !output.stderr && <div className="text-slate-400">(no output)</div>}
        </div>
      )}
    </div>
  );
};
