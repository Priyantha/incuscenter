import React, { useEffect, useState } from 'react';
import { Globe, GitBranch, Scale, Plus, Trash2 } from 'lucide-react';
import { api } from '../api';
import type { Network } from '../types';

interface OVNAdvancedPanelProps {
  hostId: string;
  networks: Network[];
  canManage: boolean;
  onSync: () => void;
}

export const OVNAdvancedPanel: React.FC<OVNAdvancedPanelProps> = ({ hostId, networks, canManage, onSync }) => {
  const managedNets = networks.filter((n) => n.managed);
  const [selectedNet, setSelectedNet] = useState(managedNets[0]?.name || '');
  const [peers, setPeers] = useState<Array<{ name: string; target_project?: string; target_network?: string; status?: string }>>([]);
  const [lbs, setLbs] = useState<Array<{ listen_address: string; description?: string; backends?: Array<{ name: string; target_address: string; target_port?: string }>; ports?: Array<{ protocol: string; listen_port: string; target_backend: string[] }> }>>([]);
  const [msg, setMsg] = useState('');

  // Peer form (SD04)
  const [peerName, setPeerName] = useState('');
  const [peerTargetNet, setPeerTargetNet] = useState('');
  const [peerTargetProj, setPeerTargetProj] = useState('default');

  // LB form (SD06)
  const [lbListen, setLbListen] = useState('');
  const [lbPort, setLbPort] = useState('80');
  const [lbTargetAddr, setLbTargetAddr] = useState('');
  const [lbTargetPort, setLbTargetPort] = useState('80');

  // BGP form (SD07)
  const [bgpAddr, setBgpAddr] = useState('');
  const [bgpASN, setBgpASN] = useState('');
  const [bgpRouterID, setBgpRouterID] = useState('');
  const [netBgpPeerName, setNetBgpPeerName] = useState('');
  const [netBgpPeerAddr, setNetBgpPeerAddr] = useState('');
  const [netBgpPeerASN, setNetBgpPeerASN] = useState('');

  const loadOVN = async (netName: string) => {
    if (!netName) return;
    const [pRes, lRes] = await Promise.all([
      api.listNetworkPeers(hostId, netName).catch(() => ({ peers: [] })),
      api.listNetworkLoadBalancers(hostId, netName).catch(() => ({ load_balancers: [] })),
    ]);
    setPeers(pRes.peers || []);
    setLbs(lRes.load_balancers || []);
  };

  useEffect(() => {
    const n = selectedNet || managedNets[0]?.name || '';
    if (n) {
      if (!selectedNet) setSelectedNet(n);
      loadOVN(n);
    }
  }, [hostId, selectedNet]);

  return (
    <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Globe className="w-4 h-4 text-teal-600" /> Advanced SDN: OVN Peering, Load Balancers &amp; BGP (SD04 / SD06 / SD07)
          </h4>
          <p className="text-slate-500">
            Configure OVN network peering, L4 load balancers, and host/network BGP dynamic routing.
          </p>
        </div>
        {managedNets.length > 0 && (
          <select
            value={selectedNet}
            onChange={(e) => setSelectedNet(e.target.value)}
            className="px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono"
          >
            {managedNets.map((n) => (
              <option key={n.name} value={n.name}>
                Network: {n.name} ({n.type})
              </option>
            ))}
          </select>
        )}
      </div>

      {msg && <div className="px-3 py-1.5 rounded bg-teal-50 border border-teal-200 text-teal-900">{msg}</div>}

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        {/* OVN Network Peers (SD04) */}
        <div className="border border-slate-200 rounded-lg p-3 space-y-2.5">
          <h5 className="font-bold text-slate-800 flex items-center gap-1.5">
            <GitBranch className="w-3.5 h-3.5 text-teal-600" /> Network Peers — {selectedNet || '—'} (SD04)
          </h5>
          {canManage && selectedNet && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.createNetworkPeer(hostId, selectedNet, {
                    name: peerName.trim(),
                    target_project: peerTargetProj.trim() || 'default',
                    target_network: peerTargetNet.trim(),
                  });
                  setPeerName('');
                  setPeerTargetNet('');
                  setMsg('Network peer created.');
                  loadOVN(selectedNet);
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create peer (requires OVN network)');
                }
              }}
              className="grid grid-cols-3 gap-1.5"
            >
              <input
                required
                placeholder="peer-name"
                value={peerName}
                onChange={(e) => setPeerName(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <input
                required
                placeholder="target-net"
                value={peerTargetNet}
                onChange={(e) => setPeerTargetNet(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <div className="flex gap-1">
                <input
                  placeholder="project"
                  value={peerTargetProj}
                  onChange={(e) => setPeerTargetProj(e.target.value)}
                  className="w-full px-2 py-1 border border-slate-300 rounded font-mono"
                />
                <button type="submit" className="px-2 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                  <Plus className="w-3.5 h-3.5" />
                </button>
              </div>
            </form>
          )}
          <div className="divide-y divide-slate-100 border border-slate-200 rounded">
            {peers.length === 0 ? (
              <div className="px-2.5 py-2 text-slate-400">No network peers configured.</div>
            ) : (
              peers.map((p) => (
                <div key={p.name} className="px-2.5 py-1.5 flex items-center justify-between font-mono">
                  <span>
                    <strong>{p.name}</strong> → {p.target_project || 'default'}/{p.target_network}
                    {p.status ? ` (${p.status})` : ''}
                  </span>
                  {canManage && (
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteNetworkPeer(hostId, selectedNet, p.name);
                        loadOVN(selectedNet);
                      }}
                      className="text-red-600 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              ))
            )}
          </div>
        </div>

        {/* OVN Load Balancers (SD06) */}
        <div className="border border-slate-200 rounded-lg p-3 space-y-2.5">
          <h5 className="font-bold text-slate-800 flex items-center gap-1.5">
            <Scale className="w-3.5 h-3.5 text-teal-600" /> Network Load Balancers — {selectedNet || '—'} (SD06)
          </h5>
          {canManage && selectedNet && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.createNetworkLoadBalancer(hostId, selectedNet, {
                    listen_address: lbListen.trim(),
                    backends: [{ name: 'backend-1', target_address: lbTargetAddr.trim(), target_port: lbTargetPort.trim() || lbPort.trim() }],
                    ports: [{ protocol: 'tcp', listen_port: lbPort.trim(), target_backend: ['backend-1'] }],
                  });
                  setLbListen('');
                  setLbTargetAddr('');
                  setMsg('Network Load Balancer created.');
                  loadOVN(selectedNet);
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Failed to create LB (requires OVN network)');
                }
              }}
              className="grid grid-cols-4 gap-1.5"
            >
              <input
                required
                placeholder="Listen IP"
                value={lbListen}
                onChange={(e) => setLbListen(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <input
                required
                placeholder="Port (80)"
                value={lbPort}
                onChange={(e) => setLbPort(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <input
                required
                placeholder="Backend IP"
                value={lbTargetAddr}
                onChange={(e) => setLbTargetAddr(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <div className="flex gap-1">
                <input
                  placeholder="Target Port"
                  value={lbTargetPort}
                  onChange={(e) => setLbTargetPort(e.target.value)}
                  className="w-full px-2 py-1 border border-slate-300 rounded font-mono"
                />
                <button type="submit" className="px-2 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                  <Plus className="w-3.5 h-3.5" />
                </button>
              </div>
            </form>
          )}
          <div className="divide-y divide-slate-100 border border-slate-200 rounded">
            {lbs.length === 0 ? (
              <div className="px-2.5 py-2 text-slate-400">No OVN load balancers configured.</div>
            ) : (
              lbs.map((lb) => (
                <div key={lb.listen_address} className="px-2.5 py-1.5 flex items-center justify-between font-mono">
                  <div>
                    <strong>{lb.listen_address}</strong>{' '}
                    <span className="text-slate-500">
                      ({(lb.backends || []).map((b) => `${b.target_address}:${b.target_port || '*'}`).join(', ')})
                    </span>
                  </div>
                  {canManage && (
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteNetworkLoadBalancer(hostId, selectedNet, lb.listen_address);
                        loadOVN(selectedNet);
                      }}
                      className="text-red-600 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              ))
            )}
          </div>
        </div>
      </div>

      {/* BGP Dynamic Routing (SD07) */}
      {canManage && (
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 pt-1">
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setMsg('');
              try {
                await api.patchHostBGP(hostId, {
                  bgp_address: bgpAddr.trim() || undefined,
                  bgp_asn: bgpASN.trim() || undefined,
                  bgp_routerid: bgpRouterID.trim() || undefined,
                });
                setMsg('Host BGP daemon configuration updated.');
                onSync();
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Host BGP update failed');
              }
            }}
            className="border border-slate-200 rounded-lg p-3 space-y-2"
          >
            <div className="font-bold text-slate-800">Host BGP Server Config (SD07)</div>
            <div className="grid grid-cols-3 gap-2">
              <input
                placeholder="core.bgp_address (:179)"
                value={bgpAddr}
                onChange={(e) => setBgpAddr(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <input
                placeholder="core.bgp_asn (64512)"
                value={bgpASN}
                onChange={(e) => setBgpASN(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
              <input
                placeholder="core.bgp_routerid"
                value={bgpRouterID}
                onChange={(e) => setBgpRouterID(e.target.value)}
                className="px-2 py-1 border border-slate-300 rounded font-mono"
              />
            </div>
            <button type="submit" className="px-3 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer">
              Save Host BGP
            </button>
          </form>

          {selectedNet && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setMsg('');
                try {
                  await api.patchNetworkBGP(hostId, selectedNet, {
                    peer_name: netBgpPeerName.trim(),
                    peer_address: netBgpPeerAddr.trim(),
                    peer_asn: netBgpPeerASN.trim(),
                  });
                  setNetBgpPeerName('');
                  setNetBgpPeerAddr('');
                  setNetBgpPeerASN('');
                  setMsg(`BGP peer attached to network ${selectedNet}.`);
                  onSync();
                } catch (err) {
                  setMsg(err instanceof Error ? err.message : 'Network BGP peer update failed');
                }
              }}
              className="border border-slate-200 rounded-lg p-3 space-y-2"
            >
              <div className="font-bold text-slate-800">Network BGP Peer — {selectedNet} (SD07)</div>
              <div className="grid grid-cols-3 gap-2">
                <input
                  required
                  placeholder="Peer Name (tor1)"
                  value={netBgpPeerName}
                  onChange={(e) => setNetBgpPeerName(e.target.value)}
                  className="px-2 py-1 border border-slate-300 rounded font-mono"
                />
                <input
                  required
                  placeholder="Peer IP"
                  value={netBgpPeerAddr}
                  onChange={(e) => setNetBgpPeerAddr(e.target.value)}
                  className="px-2 py-1 border border-slate-300 rounded font-mono"
                />
                <input
                  required
                  placeholder="Peer ASN"
                  value={netBgpPeerASN}
                  onChange={(e) => setNetBgpPeerASN(e.target.value)}
                  className="px-2 py-1 border border-slate-300 rounded font-mono"
                />
              </div>
              <button type="submit" className="px-3 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer">
                Add Network BGP Peer
              </button>
            </form>
          )}
        </div>
      )}
    </div>
  );
};
