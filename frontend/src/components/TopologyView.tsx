import React, { useMemo, useState } from 'react';
import {
  ReactFlow,
  Background,
  Controls,
  MiniMap,
  type Edge,
  type Node,
  MarkerType,
  Position,
} from '@xyflow/react';
import '@xyflow/react/dist/style.css';
import {
  Server,
  HardDrive,
  Network as NetworkIcon,
  Layers,
  Box,
  Monitor,
  Play,
  Square,
  RotateCw,
  ExternalLink,
  X,
} from 'lucide-react';
import { api, formatBytes } from '../api';
import type { HostSnapshot, Instance, Role, WorkloadKind } from '../types';

interface TopologyViewProps {
  snapshots: HostSnapshot[];
  initialHostId?: string;
  userRole: Role;
  onRefresh: () => void;
  onOpenInstance: (hostId: string, inst: Instance) => void;
}

export const TopologyView: React.FC<TopologyViewProps> = ({
  snapshots,
  initialHostId,
  userRole,
  onRefresh,
  onOpenInstance,
}) => {
  const [selectedHostId, setSelectedHostId] = useState<string>(initialHostId || snapshots[0]?.host.id || '');
  const [kindFilter, setKindFilter] = useState<'all' | WorkloadKind>('all');
  const [selectedInstName, setSelectedInstName] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const canOperate = userRole === 'admin' || userRole === 'operator';
  const snapshot = snapshots.find((s) => s.host.id === selectedHostId) || snapshots[0];

  const { nodes, edges } = useMemo(() => {
    if (!snapshot) return { nodes: [] as Node[], edges: [] as Edge[] };

    const builtNodes: Node[] = [];
    const builtEdges: Edge[] = [];

    const filteredInstances = snapshot.instances.filter(
      (i) => kindFilter === 'all' || i.workload_kind === kindFilter
    );

    // Column 1: Networks (x = 40)
    snapshot.networks.forEach((net, idx) => {
      const y = 60 + idx * 140;
      builtNodes.push({
        id: `net:${net.name}`,
        position: { x: 30, y },
        sourcePosition: Position.Right,
        targetPosition: Position.Left,
        style: {
          width: 230,
          borderRadius: 10,
          border: net.managed ? '2px solid #0d9488' : '2px dashed #d97706',
          background: 'var(--topo-node-bg, #ffffff)',
          padding: 10,
          boxShadow: '0 1px 3px rgba(15, 23, 42, 0.08)',
        },
        data: {
          label: (
            <div className="text-left">
              <div className="flex items-center justify-between gap-1">
                <span className="font-bold text-xs text-slate-900 flex items-center gap-1.5">
                  <NetworkIcon className="w-3.5 h-3.5 text-teal-600" />
                  {net.name}
                </span>
                <span
                  className={`text-[10px] px-1.5 py-0.5 rounded font-semibold ${
                    net.managed ? 'bg-teal-50 text-teal-800' : 'bg-amber-50 text-amber-800'
                  }`}
                >
                  {net.managed ? net.type : 'external'}
                </span>
              </div>
              <div className="text-[11px] font-mono text-slate-600 mt-1">
                {net.config['ipv4.address'] || 'No IPv4 subnet'}
              </div>
            </div>
          ),
        },
      });
    });

    // Column 2: Workloads (x = 380)
    filteredInstances.forEach((inst, idx) => {
      const y = 30 + idx * 96;
      const isRunning = inst.status === 'Running';
      const ip =
        Object.entries(inst.state?.network ?? {})
          .filter(([k]) => k !== 'lo')
          .flatMap(([, n]) => n.addresses || [])
          .find((a) => a.family === 'inet')?.address || '—';

      const borderColor =
        inst.workload_kind === 'vm'
          ? '#6366f1'
          : inst.workload_kind === 'oci'
          ? '#0891b2'
          : '#0f766e';

      builtNodes.push({
        id: `inst:${inst.name}`,
        position: { x: 380, y },
        sourcePosition: Position.Right,
        targetPosition: Position.Left,
        style: {
          width: 260,
          borderRadius: 10,
          border:
            selectedInstName === inst.name
              ? `2.5px solid #f59e0b`
              : `1.5px solid ${isRunning ? borderColor : '#cbd5e1'}`,
          background: isRunning ? 'var(--topo-node-bg, #ffffff)' : 'var(--topo-node-stopped-bg, #f8fafc)',
          padding: 10,
          cursor: 'pointer',
          boxShadow: selectedInstName === inst.name ? '0 0 0 3px rgba(245,158,11,0.2)' : '0 1px 3px rgba(15,23,42,0.08)',
        },
        data: {
          instanceName: inst.name,
          label: (
            <div className="text-left">
              <div className="flex items-center justify-between gap-1">
                <span className="font-bold text-xs text-slate-900 flex items-center gap-1.5 truncate">
                  {inst.workload_kind === 'vm' ? (
                    <Monitor className="w-3.5 h-3.5 text-indigo-600 shrink-0" />
                  ) : inst.workload_kind === 'oci' ? (
                    <Box className="w-3.5 h-3.5 text-cyan-600 shrink-0" />
                  ) : (
                    <Layers className="w-3.5 h-3.5 text-teal-600 shrink-0" />
                  )}
                  <span className="truncate">{inst.name}</span>
                </span>
                <span
                  className={`w-2 h-2 rounded-full shrink-0 ${
                    isRunning ? 'bg-emerald-500' : 'bg-slate-400'
                  }`}
                />
              </div>
              <div className="flex items-center justify-between text-[10px] text-slate-500 mt-1 font-mono">
                <span>{ip}</span>
                <span>
                  {inst.expanded_config['limits.cpu'] || '∞'} vCPU · {inst.expanded_config['limits.memory'] || '∞'}
                </span>
              </div>
            </div>
          ),
        },
      });

      // Edges: Network -> Workload
      Object.values(inst.expanded_devices ?? {}).forEach((dev) => {
        if (dev.type === 'nic' && dev.network) {
          const netId = `net:${dev.network}`;
          if (snapshot.networks.some((n) => n.name === dev.network)) {
            builtEdges.push({
              id: `e:${netId}->inst:${inst.name}`,
              source: netId,
              target: `inst:${inst.name}`,
              animated: isRunning,
              style: { stroke: isRunning ? '#0d9488' : '#94a3b8', strokeWidth: 1.5 },
              markerEnd: { type: MarkerType.ArrowClosed, color: isRunning ? '#0d9488' : '#94a3b8' },
            });
          }
        }
        // Edges: Workload -> Custom Storage Volume
        if (dev.type === 'disk' && dev.source) {
          const volId = `vol:${dev.source}`;
          if (snapshot.volumes.some((v) => v.name === dev.source)) {
            builtEdges.push({
              id: `e:inst:${inst.name}->${volId}`,
              source: `inst:${inst.name}`,
              target: volId,
              style: { stroke: '#2563eb', strokeWidth: 1.5, strokeDasharray: isRunning ? undefined : '4 3' },
              markerEnd: { type: MarkerType.ArrowClosed, color: '#2563eb' },
            });
          }
        }
      });
    });

    // Column 3: Custom Storage Volumes (x = 760)
    snapshot.volumes.forEach((vol, idx) => {
      const y = 30 + idx * 100;
      const pct =
        vol.usage_bytes !== null && vol.quota_bytes
          ? Math.min(100, Math.round((vol.usage_bytes / vol.quota_bytes) * 100))
          : 0;
      builtNodes.push({
        id: `vol:${vol.name}`,
        position: { x: 760, y },
        sourcePosition: Position.Right,
        targetPosition: Position.Left,
        style: {
          width: 245,
          borderRadius: 10,
          border: '1.5px solid #3b82f6',
          background: 'var(--topo-node-bg, #ffffff)',
          padding: 10,
          boxShadow: '0 1px 3px rgba(15, 23, 42, 0.08)',
        },
        data: {
          label: (
            <div className="text-left">
              <div className="font-bold text-xs text-slate-900 flex items-center gap-1.5 truncate">
                <HardDrive className="w-3.5 h-3.5 text-blue-600 shrink-0" />
                <span className="truncate">{vol.name}</span>
              </div>
              <div className="flex justify-between text-[10px] text-slate-500 mt-1">
                <span>{formatBytes(vol.usage_bytes)}</span>
                <span>Quota: {formatBytes(vol.quota_bytes)}</span>
              </div>
              <div className="w-full h-1.5 bg-slate-200 rounded-full overflow-hidden mt-1">
                <div
                  className={`h-full ${pct >= 80 ? 'bg-red-500' : 'bg-blue-600'}`}
                  style={{ width: `${pct}%` }}
                />
              </div>
            </div>
          ),
        },
      });
    });

    return { nodes: builtNodes, edges: builtEdges };
  }, [snapshot, kindFilter, selectedInstName]);

  const selectedInst = snapshot?.instances.find((i) => i.name === selectedInstName) || null;

  const quickAction = async (action: string) => {
    if (!snapshot || !selectedInst) return;
    setBusy(true);
    try {
      await api.instanceState(snapshot.host.id, selectedInst.name, selectedInst.project, action, false);
      onRefresh();
    } finally {
      setBusy(false);
    }
  };

  if (!snapshot) {
    return (
      <div className="bg-white border border-slate-200 rounded-lg p-8 text-center text-sm text-slate-500">
        No Incus hosts configured yet.
      </div>
    );
  }

  return (
    <div className="h-[calc(100vh-11rem)] flex flex-col gap-3">
      {/* Toolbar */}
      <div className="bg-white border border-slate-200 rounded-lg px-4 py-2.5 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-1.5 text-sm font-bold text-slate-900">
            <Server className="w-4 h-4 text-teal-600" />
            <span>Interactive Topology</span>
          </div>
          <select
            value={snapshot.host.id}
            onChange={(e) => {
              setSelectedHostId(e.target.value);
              setSelectedInstName(null);
            }}
            className="text-xs font-semibold px-2.5 py-1.5 border border-slate-300 rounded-md bg-slate-50"
          >
            {snapshots.map((s) => (
              <option key={s.host.id} value={s.host.id}>
                {s.host.name} ({s.host.environment_tag})
              </option>
            ))}
          </select>
        </div>

        <div className="flex items-center gap-2 text-xs">
          <span className="text-slate-500">Filter:</span>
          {(['all', 'container', 'oci', 'vm'] as const).map((k) => (
            <button
              key={k}
              onClick={() => setKindFilter(k)}
              className={`px-2.5 py-1 rounded-md font-semibold cursor-pointer ${
                kindFilter === k
                  ? 'bg-[#12354a] text-white'
                  : 'bg-slate-100 text-slate-600 hover:bg-slate-200'
              }`}
            >
              {k === 'all' ? 'All' : k === 'container' ? 'LXC' : k.toUpperCase()}
            </button>
          ))}
        </div>
      </div>

      {/* Graph + Side Inspector */}
      <div className="flex-1 flex gap-3 min-h-0">
        <div className="flex-1 bg-white border border-slate-200 rounded-lg overflow-hidden relative">
          <div className="absolute top-2 left-3 z-10 flex gap-3 text-[11px] bg-white/90 px-2.5 py-1 rounded border border-slate-200 shadow-xs">
            <span className="font-semibold text-teal-700">Networks / Bridges</span>
            <span className="text-slate-400">→</span>
            <span className="font-semibold text-slate-800">Workloads (Click to inspect)</span>
            <span className="text-slate-400">→</span>
            <span className="font-semibold text-blue-700">Custom ZFS Volumes</span>
          </div>
          <ReactFlow
            className="topo-flow"
            nodes={nodes}
            edges={edges}
            fitView
            nodesDraggable={true}
            style={{ background: 'var(--topo-canvas, #f8fafc)' }}
            onNodeClick={(_, node) => {
              if (node.id.startsWith('inst:')) {
                setSelectedInstName(node.id.replace('inst:', ''));
              }
            }}
          >
            <Background color="var(--topo-grid, #cbd5e1)" bgColor="var(--topo-canvas, #f8fafc)" gap={18} />
            <Controls />
            <MiniMap
              bgColor="var(--topo-minimap-bg, #ffffff)"
              nodeColor="var(--topo-minimap-node, #94a3b8)"
              maskColor="var(--topo-minimap-mask, rgba(241, 245, 249, 0.7))"
              zoomable
              pannable
            />
          </ReactFlow>
        </div>

        {selectedInst && (
          <div className="w-80 bg-white border border-slate-200 rounded-lg p-4 flex flex-col justify-between shrink-0 overflow-y-auto">
            <div className="space-y-3">
              <div className="flex items-start justify-between">
                <div>
                  <div className="text-[10px] font-bold uppercase text-teal-700">
                    {selectedInst.workload_kind.toUpperCase()} · {selectedInst.status}
                  </div>
                  <h3 className="text-base font-bold text-slate-900">{selectedInst.name}</h3>
                </div>
                <button
                  onClick={() => setSelectedInstName(null)}
                  className="p-1 text-slate-400 hover:text-slate-700 cursor-pointer"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>
              {selectedInst.description && (
                <p className="text-xs text-slate-600">{selectedInst.description}</p>
              )}

              <dl className="grid grid-cols-2 gap-y-2 text-xs border-t border-slate-100 pt-3">
                <dt className="text-slate-500">vCPU Limit</dt>
                <dd className="font-semibold">{selectedInst.expanded_config['limits.cpu'] || 'Unlimited'}</dd>
                <dt className="text-slate-500">RAM Used / Limit</dt>
                <dd className="font-semibold">
                  {formatBytes(selectedInst.state?.memory?.usage)} / {selectedInst.expanded_config['limits.memory'] || '∞'}
                </dd>
                <dt className="text-slate-500">Root Quota</dt>
                <dd className="font-semibold">{selectedInst.expanded_devices?.root?.size || 'Pool default'}</dd>
                <dt className="text-slate-500">Profiles</dt>
                <dd className="font-mono text-[11px]">{selectedInst.profiles.join(', ')}</dd>
              </dl>

              {canOperate && (
                <div className="flex gap-1.5 pt-2">
                  <button
                    disabled={busy || selectedInst.status === 'Running'}
                    onClick={() => quickAction('start')}
                    className="flex-1 inline-flex items-center justify-center gap-1 py-1.5 text-xs font-semibold rounded bg-emerald-600 hover:bg-emerald-700 disabled:opacity-40 text-white cursor-pointer"
                  >
                    <Play className="w-3 h-3" /> Start
                  </button>
                  <button
                    disabled={busy || selectedInst.status === 'Stopped'}
                    onClick={() => quickAction('stop')}
                    className="flex-1 inline-flex items-center justify-center gap-1 py-1.5 text-xs font-semibold rounded bg-slate-700 hover:bg-slate-800 disabled:opacity-40 text-white cursor-pointer"
                  >
                    <Square className="w-3 h-3" /> Stop
                  </button>
                  <button
                    disabled={busy || selectedInst.status !== 'Running'}
                    onClick={() => quickAction('restart')}
                    className="flex-1 inline-flex items-center justify-center gap-1 py-1.5 text-xs font-semibold rounded border border-slate-300 bg-white hover:bg-slate-50 disabled:opacity-40 text-slate-700 cursor-pointer"
                  >
                    <RotateCw className="w-3 h-3" /> Restart
                  </button>
                </div>
              )}
            </div>

            <button
              onClick={() => onOpenInstance(snapshot.host.id, selectedInst)}
              className="mt-4 w-full inline-flex items-center justify-center gap-1.5 py-2 text-xs font-semibold rounded-md bg-[#12354a] hover:bg-[#0d2738] text-white cursor-pointer"
            >
              <ExternalLink className="w-3.5 h-3.5" /> Open Full Instance Detail
            </button>
          </div>
        )}
      </div>
    </div>
  );
};
