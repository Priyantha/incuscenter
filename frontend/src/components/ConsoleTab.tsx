import React, { useEffect, useRef, useState } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import { SpiceMainConn, sendCtrlAltDel } from 'spice-client';
import { Terminal as TerminalIcon, Plug, Unplug, FileText, Monitor, RefreshCw, Camera, Maximize2, Keyboard } from 'lucide-react';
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
  const spiceRef = useRef<SpiceMainConn | null>(null);
  const vgaControlWsRef = useRef<WebSocket | null>(null);
  const spiceScreenRef = useRef<HTMLDivElement | null>(null);
  const spiceViewportRef = useRef<HTMLDivElement | null>(null);
  const [mode, setMode] = useState<'exec' | 'serial' | 'bootlog' | 'instlogs' | 'vga'>('exec');
  const [shell, setShell] = useState('auto');
  const [connected, setConnected] = useState(false);
  const [vgaConnected, setVgaConnected] = useState(false);
  const [vgaAgentActive, setVgaAgentActive] = useState(false);
  const [vgaStatus, setVgaStatus] = useState('');
  const [bootLog, setBootLog] = useState('');
  const [loadingLog, setLoadingLog] = useState(false);
  const [instLogFiles, setInstLogFiles] = useState<string[]>([]);
  const [selectedLogFile, setSelectedLogFile] = useState('');
  const [instLogContent, setInstLogContent] = useState('');

  const canOperate = userRole === 'admin' || userRole === 'operator';
  const isVM = instanceType === 'virtual-machine';

  const disconnectVGA = () => {
    if (spiceRef.current) {
      try {
        spiceRef.current.stop();
      } catch {
        /* ignore */
      }
      spiceRef.current = null;
    }
    if (vgaControlWsRef.current) {
      try {
        vgaControlWsRef.current.onclose = null;
        vgaControlWsRef.current.onerror = null;
        vgaControlWsRef.current.close();
      } catch {
        /* ignore */
      }
      vgaControlWsRef.current = null;
    }
    if (spiceScreenRef.current) {
      spiceScreenRef.current.innerHTML = '';
      spiceScreenRef.current.style.height = '';
      spiceScreenRef.current.style.cursor = 'auto';
    }
    setVgaConnected(false);
    setVgaAgentActive(false);
  };

  const fitGuestDisplay = () => {
    const sc = spiceRef.current as (SpiceMainConn & { resize_window?: (id: number, w: number, h: number, depth: number, x: number, y: number) => void }) | null;
    const vp = spiceViewportRef.current;
    if (!sc || !vp || typeof sc.resize_window !== 'function') return;
    const w = Math.max(800, Math.floor((vp.clientWidth - 16) / 8) * 8);
    const h = Math.max(600, Math.floor((Math.max(vp.clientHeight, 600) - 16) / 8) * 8);
    try {
      sc.resize_window(0, w, h, 32, 0, 0);
    } catch {
      /* ignore if vdagent is not ready */
    }
  };

  const connectVGA = async () => {
    disconnectVGA();
    setVgaStatus('Allocating Incus SPICE/VGA session...');
    try {
      const sess = await api.createVGASession(hostId, instanceName, project);
      const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
      const wsBase = `${proto}//${window.location.host}/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(instanceName)}/console/vga-ws`;

      // Incus requires the VGA control WebSocket to stay connected for the lifetime of the session.
      if (sess.secret_control) {
        setVgaStatus('Opening Incus VGA control channel...');
        const ctrlQs = new URLSearchParams({ op: sess.operation_id, secret: sess.secret_control });
        const ctrlWs = new WebSocket(`${wsBase}?${ctrlQs.toString()}`);
        vgaControlWsRef.current = ctrlWs;

        await new Promise<void>((resolve, reject) => {
          const timer = window.setTimeout(() => reject(new Error('Timed out opening VGA control channel')), 10000);
          ctrlWs.onopen = () => {
            window.clearTimeout(timer);
            resolve();
          };
          ctrlWs.onerror = () => {
            window.clearTimeout(timer);
            reject(new Error('Failed to open VGA control WebSocket'));
          };
          ctrlWs.onclose = (ev) => {
            window.clearTimeout(timer);
            reject(new Error(`VGA control WebSocket closed before ready (code ${ev.code})`));
          };
        });

        ctrlWs.onclose = () => {
          if (vgaControlWsRef.current === ctrlWs) {
            vgaControlWsRef.current = null;
            setVgaConnected(false);
            setVgaAgentActive(false);
            setVgaStatus('VGA session ended by host');
          }
        };
        ctrlWs.onerror = () => {
          setVgaStatus('VGA control channel error');
        };
      }

      const qs = new URLSearchParams({ op: sess.operation_id, secret: sess.secret_io });
      const uri = `${wsBase}?${qs.toString()}`;
      setVgaStatus('Connecting SPICE display channel...');
      const sc = new SpiceMainConn({
        uri,
        screen_id: `spice-screen-${hostId}-${instanceName}`,
        password: '',
        scale_view: false,
        onsuccess: () => {
          setVgaConnected(true);
          setVgaStatus('SPICE/VGA connected');
          window.setTimeout(() => {
            const canvas = spiceScreenRef.current?.querySelector('canvas');
            canvas?.focus?.();
          }, 150);
        },
        onerror: (err: unknown) => {
          setVgaConnected(false);
          setVgaAgentActive(false);
          setVgaStatus(`SPICE error: ${err instanceof Error ? err.message : String(err)}`);
        },
        onagent: () => {
          setVgaAgentActive(true);
          setVgaStatus('SPICE/VGA connected (VDAGENT active)');
        },
      });
      spiceRef.current = sc;
    } catch (err) {
      disconnectVGA();
      setVgaStatus(err instanceof Error ? err.message : 'Failed to start SPICE/VGA session');
    }
  };

  const captureVGAScreenshot = () => {
    const canvas = spiceScreenRef.current?.querySelector('canvas');
    if (!canvas) return;
    const url = canvas.toDataURL('image/png');
    const a = document.createElement('a');
    a.href = url;
    a.download = `${instanceName}-vga-${new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')}.png`;
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  const disconnect = () => {
    disconnectVGA();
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
              Serial Console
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
            <button
              onClick={async () => {
                disconnect();
                setMode('instlogs');
                setLoadingLog(true);
                try {
                  const res = await api.listInstanceLogs(hostId, instanceName, project);
                  const files = res.logs || [];
                  setInstLogFiles(files);
                  if (files.length > 0) {
                    setSelectedLogFile(files[0]);
                    const fRes = await api.getInstanceLogFile(hostId, instanceName, files[0], project);
                    setInstLogContent(fRes.content || '(empty log file)');
                  } else {
                    setInstLogContent('(no daemon/hypervisor log files available)');
                  }
                } catch (err) {
                  setInstLogContent(err instanceof Error ? err.message : 'Failed to load logs');
                } finally {
                  setLoadingLog(false);
                }
              }}
              className={`px-2.5 py-1 border-l border-slate-300 cursor-pointer inline-flex items-center gap-1 ${mode === 'instlogs' ? 'bg-[#087363] text-white' : 'text-slate-700 hover:bg-slate-50'}`}
            >
              <FileText className="w-3 h-3" /> Instance Logs
            </button>
            {isVM && (
              <button
                onClick={() => {
                  disconnect();
                  setMode('vga');
                }}
                className={`px-2.5 py-1 border-l border-slate-300 cursor-pointer inline-flex items-center gap-1 ${mode === 'vga' ? 'bg-indigo-600 text-white' : 'text-slate-700 hover:bg-slate-50'}`}
              >
                <Monitor className="w-3 h-3" /> VGA / SPICE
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

      {mode === 'instlogs' && (
        <div className="bg-[#0b1622] text-slate-200">
          <div className="px-4 py-2 bg-slate-900 border-b border-slate-800 flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex flex-wrap items-center gap-1.5">
              {instLogFiles.map((f) => (
                <button
                  key={f}
                  type="button"
                  onClick={async () => {
                    setSelectedLogFile(f);
                    setLoadingLog(true);
                    try {
                      const fRes = await api.getInstanceLogFile(hostId, instanceName, f, project);
                      setInstLogContent(fRes.content || '(empty log file)');
                    } catch (err) {
                      setInstLogContent(err instanceof Error ? err.message : 'Failed to load log');
                    } finally {
                      setLoadingLog(false);
                    }
                  }}
                  className={`px-2 py-0.5 rounded font-mono cursor-pointer ${
                    selectedLogFile === f ? 'bg-teal-600 text-white font-semibold' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'
                  }`}
                >
                  {f}
                </button>
              ))}
            </div>
            <button
              type="button"
              onClick={() => navigator.clipboard.writeText(instLogContent)}
              className="px-2 py-0.5 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 cursor-pointer"
            >
              Copy Log
            </button>
          </div>
          <pre className="p-4 text-[11px] font-mono overflow-auto max-h-[480px] whitespace-pre-wrap">
            {loadingLog ? 'Loading instance log...' : instLogContent}
          </pre>
        </div>
      )}

      {mode === 'vga' && (
        <div className="bg-[#0b1622] text-slate-200">
          <div className="px-4 py-2 bg-slate-900/90 border-b border-slate-800 flex flex-wrap items-center justify-between gap-2 text-xs">
            <div className="flex items-center gap-2">
              <span className={`w-2 h-2 rounded-full ${vgaConnected ? 'bg-emerald-400' : 'bg-slate-500'}`} />
              <span className="text-slate-300 font-medium">
                {vgaStatus || 'Click Connect VGA to open the browser SPICE graphical console'}
              </span>
            </div>
            <div className="flex items-center gap-2">
              {!vgaConnected ? (
                <button
                  type="button"
                  disabled={instanceStatus !== 'Running'}
                  onClick={connectVGA}
                  className="inline-flex items-center gap-1.5 px-3 py-1 rounded bg-indigo-600 hover:bg-indigo-500 disabled:opacity-40 text-white font-semibold cursor-pointer"
                >
                  <Plug className="w-3.5 h-3.5" /> Connect VGA
                </button>
              ) : (
                <>
                  {vgaAgentActive && (
                    <button
                      type="button"
                      onClick={fitGuestDisplay}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 font-semibold cursor-pointer"
                      title="Resize guest desktop to match viewport (requires spice-vdagent)"
                    >
                      <Monitor className="w-3.5 h-3.5" /> Fit Display
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => {
                      if (spiceRef.current) sendCtrlAltDel(spiceRef.current);
                    }}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 font-semibold cursor-pointer"
                    title="Send Ctrl+Alt+Del to VM"
                  >
                    <Keyboard className="w-3.5 h-3.5" /> Ctrl+Alt+Del
                  </button>
                  <button
                    type="button"
                    onClick={captureVGAScreenshot}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 font-semibold cursor-pointer"
                    title="Download PNG screenshot"
                  >
                    <Camera className="w-3.5 h-3.5" /> Screenshot
                  </button>
                  <button
                    type="button"
                    onClick={() => spiceViewportRef.current?.requestFullscreen?.()}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 font-semibold cursor-pointer"
                    title="Fullscreen"
                  >
                    <Maximize2 className="w-3.5 h-3.5" /> Fullscreen
                  </button>
                  <button
                    type="button"
                    onClick={disconnectVGA}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded bg-red-600 hover:bg-red-700 text-white font-semibold cursor-pointer"
                  >
                    <Unplug className="w-3.5 h-3.5" /> Disconnect
                  </button>
                </>
              )}
            </div>
          </div>
          <div
            ref={spiceViewportRef}
            onClick={() => {
              const canvas = spiceScreenRef.current?.querySelector('canvas');
              canvas?.focus?.();
            }}
            className="min-h-[540px] max-h-[78vh] w-full overflow-auto bg-[#0b1622] p-2 text-center"
          >
            <div
              id={`spice-screen-${hostId}-${instanceName}`}
              ref={spiceScreenRef}
              className="relative inline-block leading-none text-left align-top"
            />
          </div>
        </div>
      )}
    </div>
  );
};
