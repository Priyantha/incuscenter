import React, { useEffect, useState } from 'react';
import { Layers, Cable, Copy, Check } from 'lucide-react';
import { api } from '../api';
import type { HostSnapshot } from '../types';

interface HostTrafficAndLACPPanelProps {
  snapshot: HostSnapshot;
  canManage: boolean;
  onSync: () => void;
}

export const HostTrafficAndLACPPanel: React.FC<HostTrafficAndLACPPanelProps> = ({
  snapshot,
  canManage,
  onSync,
}) => {
  const cfg = ((snapshot.server_info as { config?: Record<string, string> } | undefined)?.config) || {};
  const [httpsAddr, setHttpsAddr] = useState(cfg['core.https_address'] || '');
  const [metricsAddr, setMetricsAddr] = useState(cfg['core.metrics_address'] || '');
  const [s3Addr, setS3Addr] = useState(cfg['core.storage_buckets_address'] || '');
  const [bgpAddr, setBgpAddr] = useState(cfg['core.bgp_address'] || '');
  const [dnsAddr, setDnsAddr] = useState(cfg['core.dns_address'] || '');
  const clusterAddr = cfg['cluster.https_address'] || '';
  const [msg, setMsg] = useState('');

  const [hwNics, setHwNics] = useState<Array<{ id: string; product: string; driver: string; mac: string; linkUp: boolean; speed?: number }>>([]);
  const [selectedMembers, setSelectedMembers] = useState<string[]>([]);
  const [bondName, setBondName] = useState('bond0');
  const [bridgeName, setBridgeName] = useState('br0');
  const [vlanId, setVlanId] = useState('');
  const [hashPolicy, setHashPolicy] = useState<'layer3+4' | 'layer2+3' | 'layer2'>('layer3+4');
  const [yamlMode, setYamlMode] = useState<'netplan' | 'incusos'>('netplan');
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    const c = ((snapshot.server_info as { config?: Record<string, string> } | undefined)?.config) || {};
    setHttpsAddr(c['core.https_address'] || '');
    setMetricsAddr(c['core.metrics_address'] || '');
    setS3Addr(c['core.storage_buckets_address'] || '');
    setBgpAddr(c['core.bgp_address'] || '');
    setDnsAddr(c['core.dns_address'] || '');
  }, [snapshot.host.id, snapshot.server_info]);

  useEffect(() => {
    api
      .hostHardwareDevices(snapshot.host.id)
      .then((res) => {
        const netRes = (res.resources as Record<string, any> | undefined)?.network;
        const cards = (netRes?.cards || []) as Array<Record<string, any>>;
        const flat: Array<{ id: string; product: string; driver: string; mac: string; linkUp: boolean; speed?: number }> = [];
        for (const card of cards) {
          const ports = Array.isArray(card.ports) ? card.ports : [];
          for (const p of ports) {
            if (p.id) {
              flat.push({
                id: String(p.id),
                product: String(card.product || card.driver || 'NIC'),
                driver: String(card.driver || ''),
                mac: String(p.address || ''),
                linkUp: Boolean(p.link_detected),
                speed: typeof p.link_speed === 'number' ? p.link_speed : undefined,
              });
            }
          }
        }
        setHwNics(flat);
        if (flat.length >= 2) {
          setSelectedMembers([flat[0].id, flat[1].id]);
        } else if (flat.length === 1) {
          setSelectedMembers([flat[0].id]);
        }
      })
      .catch(() => setHwNics([]));
  }, [snapshot.host.id]);

  const detectedBonds = snapshot.networks.filter(
    (n) => !n.managed && (n.name.startsWith('bond') || n.type === 'bond' || n.type === 'bridge' || n.type === 'vlan')
  );

  const membersList = selectedMembers.length > 0 ? selectedMembers : ['eth0', 'eth1'];
  const generatedYAML =
    yamlMode === 'netplan'
      ? [
          'network:',
          '  version: 2',
          '  ethernets:',
          ...membersList.map((m) => `    ${m}: {}`),
          '  bonds:',
          `    ${bondName}:`,
          '      interfaces:',
          ...membersList.map((m) => `        - ${m}`),
          '      parameters:',
          '        mode: "802.3ad"',
          '        lacp-rate: "fast"',
          `        transmit-hash-policy: "${hashPolicy}"`,
          ...(vlanId.trim()
            ? [
                '  vlans:',
                `    ${bondName}.${vlanId.trim()}:`,
                `      id: ${vlanId.trim()}`,
                `      link: ${bondName}`,
              ]
            : []),
          '  bridges:',
          `    ${bridgeName}:`,
          '      interfaces:',
          `        - ${vlanId.trim() ? `${bondName}.${vlanId.trim()}` : bondName}`,
          '      parameters:',
          '        stp: false',
          '        forward-delay: 0',
        ].join('\n')
      : [
          'config:',
          '  bonds:',
          `    - name: "${bondName}"`,
          '      mode: "802.3ad"',
          '      lacp_rate: "fast"',
          `      xmit_hash_policy: "${hashPolicy}"`,
          '      lldp: true',
          '      min_links: "1"',
          '      members:',
          ...membersList.map((m) => `        - "${m}"`),
          '      roles:',
          '        - "instances"',
          '        - "cluster"',
          '        - "storage"',
          ...(vlanId.trim()
            ? [
                '  vlans:',
                `    - name: "vlan${vlanId.trim()}"`,
                `      parent: "${bondName}"`,
                `      id: ${vlanId.trim()}`,
                '      roles:',
                '        - "instances"',
              ]
            : []),
        ].join('\n');

  return (
    <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 text-xs">
      {/* NW07: Incus Traffic Classes (Service Listener Separation) */}
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          setMsg('');
          try {
            await api.patchHostTrafficClasses(snapshot.host.id, {
              core_https_address: httpsAddr,
              core_metrics_address: metricsAddr,
              core_storage_buckets_address: s3Addr,
              core_bgp_address: bgpAddr,
              core_dns_address: dnsAddr,
            });
            setMsg('Incus traffic class listeners updated.');
            onSync();
          } catch (err) {
            setMsg(err instanceof Error ? err.message : 'Failed to update traffic class listeners');
          }
        }}
        className="bg-white border border-slate-200 rounded-lg p-4 space-y-3"
      >
        <div>
          <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Layers className="w-4 h-4 text-teal-600" /> Host Traffic Classes &amp; Service Separation
          </h4>
          <p className="text-slate-500">
            Bind Incus management API, cluster/migration sync, Prometheus metrics, S3 storage, BGP, and DNS to dedicated interfaces or VLAN IPs.
          </p>
        </div>

        {msg && <div className="px-3 py-1.5 rounded bg-teal-50 border border-teal-200 text-teal-900">{msg}</div>}

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Management API (core.https_address)</label>
            <input
              value={httpsAddr}
              onChange={(e) => setHttpsAddr(e.target.value)}
              disabled={!canManage}
              placeholder="e.g. 10.10.0.10:8443 (empty = Unix socket only)"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white disabled:bg-slate-50"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Cluster &amp; Migration (cluster.https_address)</label>
            <input
              value={clusterAddr || '(standalone — not clustered)'}
              disabled
              className="w-full px-2.5 py-1.5 border border-slate-200 rounded font-mono bg-slate-50 text-slate-500"
              title="Cluster sync address is configured during cluster initialization"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Metrics Listener (core.metrics_address)</label>
            <input
              value={metricsAddr}
              onChange={(e) => setMetricsAddr(e.target.value)}
              disabled={!canManage}
              placeholder="e.g. 10.10.20.10:9100"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white disabled:bg-slate-50"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">S3 Buckets (core.storage_buckets_address)</label>
            <input
              value={s3Addr}
              onChange={(e) => setS3Addr(e.target.value)}
              disabled={!canManage}
              placeholder="e.g. 10.10.30.10:8555"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white disabled:bg-slate-50"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">BGP Control Plane (core.bgp_address)</label>
            <input
              value={bgpAddr}
              onChange={(e) => setBgpAddr(e.target.value)}
              disabled={!canManage}
              placeholder="e.g. 10.10.40.10:179"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white disabled:bg-slate-50"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Authoritative DNS (core.dns_address)</label>
            <input
              value={dnsAddr}
              onChange={(e) => setDnsAddr(e.target.value)}
              disabled={!canManage}
              placeholder="e.g. 10.10.0.10:53"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono bg-white disabled:bg-slate-50"
            />
          </div>
        </div>

        {canManage && (
          <div className="flex justify-end pt-1">
            <button
              type="submit"
              className="px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
            >
              Save Traffic Class Bindings
            </button>
          </div>
        )}
      </form>

      {/* NW06: LACP (802.3ad) Teaming & Bonded Uplink Inspector + Config Generator */}
      <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
        <div className="flex items-center justify-between">
          <div>
            <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
              <Cable className="w-4 h-4 text-teal-600" /> Uplink Teaming, LACP (802.3ad) &amp; Bonds
            </h4>
            <p className="text-slate-500">
              Inspect host physical uplinks &amp; bonds and generate Netplan or IncusOS 802.3ad LACP configs.
            </p>
          </div>
          <div className="inline-flex rounded border border-slate-300 overflow-hidden text-[11px] font-semibold">
            <button
              type="button"
              onClick={() => setYamlMode('netplan')}
              className={`px-2 py-1 cursor-pointer ${yamlMode === 'netplan' ? 'bg-[#087363] text-white' : 'bg-white text-slate-700'}`}
            >
              Netplan
            </button>
            <button
              type="button"
              onClick={() => setYamlMode('incusos')}
              className={`px-2 py-1 border-l border-slate-300 cursor-pointer ${yamlMode === 'incusos' ? 'bg-[#087363] text-white' : 'bg-white text-slate-700'}`}
            >
              IncusOS
            </button>
          </div>
        </div>

        {detectedBonds.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {detectedBonds.map((b) => (
              <span key={b.name} className="px-2 py-0.5 rounded bg-slate-100 border border-slate-200 font-mono text-[11px] text-slate-700">
                {b.name} ({b.type})
              </span>
            ))}
          </div>
        )}

        {hwNics.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {hwNics.map((nic) => {
              const checked = selectedMembers.includes(nic.id);
              return (
                <label
                  key={nic.id}
                  className={`inline-flex items-center gap-1.5 px-2 py-1 rounded border cursor-pointer text-[11px] ${
                    checked ? 'bg-teal-50 border-teal-400 text-teal-900' : 'bg-white border-slate-200 text-slate-700'
                  }`}
                >
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={(e) =>
                      setSelectedMembers((prev) =>
                        e.target.checked ? [...prev, nic.id] : prev.filter((x) => x !== nic.id)
                      )
                    }
                  />
                  <span className="font-mono font-semibold">{nic.id}</span>
                  <span className={nic.linkUp ? 'text-emerald-700' : 'text-slate-400'}>
                    {nic.linkUp ? (nic.speed ? `${nic.speed}M` : 'Up') : 'Down'}
                  </span>
                </label>
              );
            })}
          </div>
        )}

        <div className="grid grid-cols-4 gap-2">
          <input
            value={bondName}
            onChange={(e) => setBondName(e.target.value)}
            placeholder="bond0"
            className="px-2 py-1 border border-slate-300 rounded font-mono"
            title="Bond interface name"
          />
          <input
            value={bridgeName}
            onChange={(e) => setBridgeName(e.target.value)}
            placeholder="br0"
            className="px-2 py-1 border border-slate-300 rounded font-mono"
            title="External bridge name"
          />
          <input
            value={vlanId}
            onChange={(e) => setVlanId(e.target.value)}
            placeholder="VLAN (opt)"
            className="px-2 py-1 border border-slate-300 rounded font-mono"
          />
          <select
            value={hashPolicy}
            onChange={(e) => setHashPolicy(e.target.value as 'layer3+4' | 'layer2+3' | 'layer2')}
            className="px-2 py-1 border border-slate-300 rounded bg-white font-mono"
          >
            <option value="layer3+4">layer3+4</option>
            <option value="layer2+3">layer2+3</option>
            <option value="layer2">layer2</option>
          </select>
        </div>

        <div className="relative">
          <pre className="p-2.5 rounded bg-slate-900 text-teal-300 font-mono text-[11px] overflow-auto max-h-40">
            {generatedYAML}
          </pre>
          <button
            type="button"
            onClick={() => {
              navigator.clipboard?.writeText(generatedYAML);
              setCopied(true);
              setTimeout(() => setCopied(false), 1500);
            }}
            className="absolute top-2 right-2 inline-flex items-center gap-1 px-2 py-1 rounded bg-slate-800 hover:bg-slate-700 text-slate-200 text-[10px] cursor-pointer"
          >
            {copied ? <Check className="w-3 h-3 text-emerald-400" /> : <Copy className="w-3 h-3" />}
            {copied ? 'Copied' : 'Copy YAML'}
          </button>
        </div>
      </div>
    </div>
  );
};
