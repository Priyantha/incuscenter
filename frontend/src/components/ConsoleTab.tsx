import React, { useEffect, useRef, useState } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { Terminal as TerminalIcon, Plug, Unplug, FileText, Monitor, RefreshCw } from 'lucide-react';
import { api } from '../api';
import type { Role } from '../types';

interface ConsoleTabProps {
  hostId: string;
  project: string;
  instanceName: string;
  instanceStatus: string;
  instanceType?: string;
  userRole: Role;
}

export const ConsoleTab: React.FC<ConsoleTabProps> = ({
  hostId,
  project,
  instanceName,
  instanceStatus,
  instanceType = 'container',
  userRole,
}) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const dataDispRef = useRef<{ dispose: () => void } | null>(null);
  const [mode, setMode] = useState<'exec' | 'serial' | 'bootlog' | 'vga'>('exec');
  const [shell, setShell] = useState('auto');
  const [connected, setConnected] = useState(false);
  const [bootLog, setBootLog] = useState('');
  const [loadingLog, setLoadingLog] = useState(false);

  const canOperate = userRole === 'admin' || userRole === 'operator';
  const isVM = instanceType === 'virtual-machine';

  const disconnect = () => {
    if (dataDispRef.current) {
      dataDispRef.current.dispose();
      dataDispRef.current = null;
    }
    if (wsRef.current) {
      wsRef.current.close();
      wsRef.current = null;
    }
    setConnected(false);
  };

  const loadBootLog = async () => {
    setLoadingLog(true);
    try {
      const res = await api.getConsoleLog(hostId, instanceName, project);
      setBootLog(res.log || '(Console ring buffer is empty)');
    } catch (err) {
      setBootLog(`Failed to load console log: ${err instanceof Error ? err.message : 'unknown error'}`);
    } finally {
      setLoadingLog(false);
    }
  };

  useEffect(() => {
    if (mode === 'bootlog' && canOperate) {
      loadBootLog();
    }
  }, [mode, hostId, instanceName, project]);

  const connect = (targetMode: 'exec' | 'serial') => {
    disconnect();
    if (!containerRef.current) return;

    // Ensure xterm is mounted inside the currently active containerRef DOM element
    if (termRef.current && (!termRef.current.element || !containerRef.current.contains(termRef.current.element))) {
      termRef.current.dispose();
      termRef.current = null;
      fitRef.current = null;
    }

    if (!termRef.current) {
      containerRef.current.innerHTML = '';
      const term = new Terminal({
        cursorBlink: true,
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
        fontSize: 13,
        theme: {
          background: '#0b1622',
          foreground: '#e2e8f0',
          cursor: '#2dd4bf',
        },
      });
      const fit = new FitAddon();
      term.loadAddon(fit);
      term.open(containerRef.current);
      fit.fit();
      termRef.current = term;
      fitRef.current = fit;
    } else {
      fitRef.current?.fit();
    }

    const term = termRef.current;
    term.reset();
    term.writeln(
      `\x1b[36mConnecting to ${project}/${instanceName} (${targetMode === 'serial' ? 'serial console' : shell})...\x1b[0m`
    );

    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    let url = '';
    if (targetMode === 'serial') {
      const qs = new URLSearchParams({ project, type: 'console' });
      url = `${proto}//${window.location.host}/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/console/ws?${qs.toString()}`;
    } else {
      const qs = new URLSearchParams({
        project,
        shell: shell === 'auto' ? '' : shell,
        cols: String(term.cols || 100),
        rows: String(term.rows || 30),
      });
      url = `${proto}//${window.location.host}/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/exec?${qs.toString()}`;
    }

    const ws = new WebSocket(url);
    ws.binaryType = 'arraybuffer';
    wsRef.current = ws;

    ws.onopen = () => {
      setConnected(true);
      fitRef.current?.fit();
      term.focus();
      ws.send(JSON.stringify({ type: 'resize', cols: term.cols, rows: term.rows }));
      if (targetMode === 'serial') {
        term.writeln('\x1b[90m(Connected — press Enter if the login prompt does not appear immediately)\x1b[0m');
      }
    };

    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') {
        term.write(ev.data);
      } else if (ev.data instanceof ArrayBuffer) {
        term.write(new Uint8Array(ev.data));
      } else if (ev.data instanceof Blob) {
        ev.data.arrayBuffer().then((buf) => term.write(new Uint8Array(buf)));
      }
    };

    ws.onclose = () => {
      setConnected(false);
      term.writeln('\r\n\x1b[33m[Console disconnected]\x1b[0m');
    };

    ws.onerror = () => {
      setConnected(false);
      term.writeln('\r\n\x1b[31m[WebSocket connection error]\x1b[0m');
    };

    const disp = term.onData((data) => {
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(data);
      }
    });
    dataDispRef.current = disp;

    ws.addEventListener('close', () => {
      disp.dispose();
      if (dataDispRef.current === disp) dataDispRef.current = null;
    });
  };

  useEffect(() => {
    const onResize = () => {
      if (mode !== 'exec' && mode !== 'serial') return;
      fitRef.current?.fit();
      if (wsRef.current && wsRef.current.readyState === WebSocket.OPEN && termRef.current) {
        wsRef.current.send(JSON.stringify({ type: 'resize', cols: termRef.current.cols, rows: termRef.current.rows }));
      }
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, [mode]);

  useEffect(() => {
    return () => {
      disconnect();
      if (termRef.current) {
        termRef.current.dispose();
        termRef.current = null;
      }
    };
  }, [hostId, project, instanceName]);

  if (!canOperate) {
    return (
      <div className="bg-amber-50 border border-amber-200 rounded-lg p-6 text-sm text-amber-900">
        Interactive console access requires <strong>Operator</strong> or <strong>Admin</strong> permissions (RBAC).
      </div>
    );
  }

  return (
    <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
      <div className="px-4 py-2.5 bg-slate-50 border-b border-slate-200 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <TerminalIcon className="w-4 h-4 text-teal-700" />
          <div className="inline-flex rounded-md border border-slate-300 bg-white overflow-hidden text-xs font-semibold">
            <button
              onClick={() => {
                disconnect();
                setMode('exec');
              }}
              className={`px-2.5 py-1 cursor-pointer ${mode === 'exec' ? 'bg-[#087363] text-white' : 'text-slate-700 hover:bg-slate-50'}`}
            >
              Shell (exec)
            </button>
            <button
              onClick={() => {
                disconnect();
                setMode('serial');
              }}
              className={`px-2.5 py-1 border-l border-slate-300 cursor-pointer ${mode === 'serial' ? 'bg-[#087363] text-white' : 'text-slate-700 hover:bg-slate-50'}`}
            >
              Serial Console (GS02)
            </button>
            <button
              onClick={() => {
                disconnect();
                setMode('bootlog');
              }}
              className={`px-2.5 py-1 border-l border-slate-300 cursor-pointer inline-flex items-center gap-1 ${mode === 'bootlog' ? 'bg-[#087363] text-white' : 'text-slate-700 hover:bg-slate-50'}`}
            >
              <FileText className="w-3 h-3" /> Boot Log
            </button>
            {isVM && (
              <button
                onClick={() => {
                  disconnect();
                  setMode('vga');
                }}
                className={`px-2.5 py-1 border-l border-slate-300 cursor-pointer inline-flex items-center gap-1 ${mode === 'vga' ? 'bg-indigo-600 text-white' : 'text-slate-700 hover:bg-slate-50'}`}
              >
                <Monitor className="w-3 h-3" /> VGA / SPICE (GS01)
              </button>
            )}
          </div>
          {connected && (
            <span className="px-2 py-0.5 text-[11px] font-semibold rounded-full bg-emerald-100 text-emerald-800">
              Connected
            </span>
          )}
        </div>

        {(mode === 'exec' || mode === 'serial') && (
          <div className="flex items-center gap-2">
            {mode === 'exec' && (
              <select
                value={shell}
                onChange={(e) => setShell(e.target.value)}
                className="px-2.5 py-1 text-xs border border-slate-300 rounded bg-white"
              >
                <option value="auto">Auto (bash / sh)</option>
                <option value="/bin/bash">/bin/bash</option>
                <option value="/bin/sh">/bin/sh</option>
              </select>
            )}
            {!connected ? (
              <button
                disabled={instanceStatus !== 'Running'}
                onClick={() => connect(mode)}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white cursor-pointer"
              >
                <Plug className="w-3.5 h-3.5" /> Connect
              </button>
            ) : (
              <button
                onClick={disconnect}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded bg-red-600 hover:bg-red-700 text-white cursor-pointer"
              >
                <Unplug className="w-3.5 h-3.5" /> Disconnect
              </button>
            )}
          </div>
        )}

        {mode === 'bootlog' && (
          <button
            onClick={loadBootLog}
            className="inline-flex items-center gap-1 px-2.5 py-1 text-xs font-semibold rounded border border-slate-300 bg-white hover:bg-slate-50 cursor-pointer"
          >
            <RefreshCw className="w-3.5 h-3.5" /> Refresh Log
          </button>
        )}
      </div>

      <div
        ref={containerRef}
        className={`h-[460px] w-full bg-[#0b1622] p-2 ${mode === 'exec' || mode === 'serial' ? '' : 'hidden'}`}
        onClick={() => termRef.current?.focus()}
      />

      {mode === 'bootlog' && (
        <pre className="h-[460px] overflow-auto bg-[#0b1622] text-slate-200 font-mono text-xs p-4 whitespace-pre-wrap">
          {loadingLog ? 'Loading console boot log...' : bootLog}
        </pre>
      )}

      {mode === 'vga' && (
        <div className="p-6 space-y-4 text-xs text-slate-700">
          <div className="flex items-start gap-3 p-4 rounded-lg bg-indigo-50 border border-indigo-200 text-indigo-950">
            <Monitor className="w-5 h-5 text-indigo-600 shrink-0 mt-0.5" />
            <div className="space-y-1.5">
              <div className="font-bold text-sm">VM Graphical VGA / SPICE Console (GS01)</div>
              <p>
                Incus exposes VM graphical consoles via the SPICE protocol over WebSocket (
                <code className="font-mono bg-indigo-100 px-1 rounded">
                  /api/v1/hosts/{hostId}/instances/{instanceName}/console/ws?type=vga
                </code>
                ), authenticated with your IncusCenter session cookie and audited per session.
              </p>
              <p>
                For full graphical ISO installation or desktop access with native SPICE clipboard/USB support, connect
                with <code className="font-mono bg-indigo-100 px-1 rounded">remote-viewer</code> via Incus CLI, or use
                the <strong>Serial Console (GS02)</strong> tab above directly in the browser for kernel/UEFI boot
                diagnostics.
              </p>
            </div>
          </div>
          <div className="bg-slate-900 text-teal-300 font-mono p-3 rounded-lg">
            incus console --type=vga {instanceName}
          </div>
        </div>
      )}
    </div>
  );
};
