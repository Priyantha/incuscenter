import React, { useEffect, useState } from 'react';
import {
  Area,
  AreaChart,
  CartesianGrid,
  Legend,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { Activity, RefreshCw } from 'lucide-react';
import { api, formatBytes, formatRate } from '../api';
import type { MetricPoint } from '../types';

interface MetricsChartsProps {
  hostId: string;
  instanceName?: string;
  project?: string;
}

const RANGES = [
  { id: '15m', label: '15m' },
  { id: '1h', label: '1h' },
  { id: '6h', label: '6h' },
  { id: '24h', label: '24h' },
  { id: '7d', label: '7d' },
];

export const MetricsCharts: React.FC<MetricsChartsProps> = ({ hostId, instanceName, project = 'default' }) => {
  const [range, setRange] = useState('1h');
  const [points, setPoints] = useState<MetricPoint[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const load = async () => {
    setLoading(true);
    setError('');
    try {
      const res = instanceName
        ? await api.instanceMetrics(hostId, instanceName, project, range)
        : await api.hostMetrics(hostId, range);
      setPoints(res.points || []);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load metrics');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    load();
    const timer = setInterval(load, 15000);
    return () => clearInterval(timer);
  }, [hostId, instanceName, project, range]);

  const chartData = points.map((p) => {
    const d = new Date(p.ts * 1000);
    return {
      time: d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }),
      cpu: p.cpu_pct !== null ? Number(p.cpu_pct.toFixed(1)) : null,
      memGiB: p.mem_used_bytes !== null ? Number((p.mem_used_bytes / (1 << 30)).toFixed(2)) : null,
      memTotalGiB: p.mem_total_bytes !== null ? Number((p.mem_total_bytes / (1 << 30)).toFixed(2)) : null,
      readIOPS: p.disk_read_iops !== null ? Number(p.disk_read_iops.toFixed(1)) : null,
      writeIOPS: p.disk_write_iops !== null ? Number(p.disk_write_iops.toFixed(1)) : null,
      readMBs: p.disk_read_bps !== null ? Number((p.disk_read_bps / (1024 * 1024)).toFixed(2)) : null,
      writeMBs: p.disk_write_bps !== null ? Number((p.disk_write_bps / (1024 * 1024)).toFixed(2)) : null,
      netRxMBs: p.net_rx_bps !== null ? Number((p.net_rx_bps / (1024 * 1024)).toFixed(2)) : null,
      netTxMBs: p.net_tx_bps !== null ? Number((p.net_tx_bps / (1024 * 1024)).toFixed(2)) : null,
    };
  });

  const latest = points[points.length - 1];

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 bg-white border border-slate-200 rounded-lg px-4 py-3">
        <div className="flex items-center gap-2 text-sm font-semibold text-slate-800">
          <Activity className="w-4 h-4 text-teal-600" />
          <span>Performance Telemetry</span>
          <span className="text-xs font-normal text-slate-500">
            ({points.length} samples · source: /1.0/metrics · gaps preserved as null)
          </span>
        </div>
        <div className="flex items-center gap-2">
          <div className="inline-flex rounded-md border border-slate-200 overflow-hidden bg-slate-50">
            {RANGES.map((r) => (
              <button
                key={r.id}
                onClick={() => setRange(r.id)}
                className={`px-2.5 py-1 text-xs font-semibold cursor-pointer transition ${
                  range === r.id ? 'bg-[#12354a] text-white' : 'text-slate-600 hover:bg-slate-200'
                }`}
              >
                {r.label}
              </button>
            ))}
          </div>
          <button
            onClick={load}
            title="Refresh metrics"
            className="p-1.5 rounded-md border border-slate-200 text-slate-600 hover:bg-slate-100 cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {error && (
        <div className="p-3 text-sm bg-amber-50 border border-amber-200 text-amber-800 rounded-lg">{error}</div>
      )}

      {/* Latest snapshot strip */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3">
        <StatTile label="CPU Usage" value={latest?.cpu_pct != null ? `${latest.cpu_pct.toFixed(1)}%` : 'Unknown'} />
        <StatTile
          label="Memory Used"
          value={
            latest?.mem_used_bytes != null
              ? `${formatBytes(latest.mem_used_bytes)} / ${formatBytes(latest.mem_total_bytes)}`
              : 'Unknown'
          }
        />
        <StatTile
          label="Disk IOPS (R / W)"
          value={
            latest?.disk_read_iops != null
              ? `${latest.disk_read_iops.toFixed(0)} / ${(latest.disk_write_iops ?? 0).toFixed(0)}`
              : 'Unknown'
          }
        />
        <StatTile
          label="Network (RX / TX)"
          value={
            latest?.net_rx_bps != null
              ? `${formatRate(latest.net_rx_bps)} / ${formatRate(latest.net_tx_bps)}`
              : 'Unknown'
          }
        />
      </div>

      {chartData.length === 0 ? (
        <div className="bg-white border border-slate-200 rounded-lg p-10 text-center text-sm text-slate-500">
          Waiting for at least two poll cycles (~15s) to compute counter rates for this target.
        </div>
      ) : (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-4">
          <ChartCard title="CPU Utilization (%)" subtitle="Derived from incus_cpu_seconds_total">
            <ResponsiveContainer width="100%" height={220}>
              <AreaChart data={chartData}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                <XAxis dataKey="time" tick={{ fontSize: 11 }} stroke="#64748b" />
                <YAxis tick={{ fontSize: 11 }} stroke="#64748b" unit="%" />
                <Tooltip />
                <Area
                  type="monotone"
                  dataKey="cpu"
                  name="CPU %"
                  stroke="#0d9488"
                  fill="#ccfbf1"
                  strokeWidth={2}
                  connectNulls={false}
                />
              </AreaChart>
            </ResponsiveContainer>
          </ChartCard>

          <ChartCard title="Memory Usage (GiB)" subtitle="Actual consumption vs. configured limit">
            <ResponsiveContainer width="100%" height={220}>
              <AreaChart data={chartData}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                <XAxis dataKey="time" tick={{ fontSize: 11 }} stroke="#64748b" />
                <YAxis tick={{ fontSize: 11 }} stroke="#64748b" unit=" GiB" />
                <Tooltip />
                <Area
                  type="monotone"
                  dataKey="memGiB"
                  name="Used GiB"
                  stroke="#2563eb"
                  fill="#dbeafe"
                  strokeWidth={2}
                  connectNulls={false}
                />
              </AreaChart>
            </ResponsiveContainer>
          </ChartCard>

          <ChartCard title="Disk IOPS (Read / Write)" subtitle="Completed I/O operations per second">
            <ResponsiveContainer width="100%" height={220}>
              <LineChart data={chartData}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                <XAxis dataKey="time" tick={{ fontSize: 11 }} stroke="#64748b" />
                <YAxis tick={{ fontSize: 11 }} stroke="#64748b" />
                <Tooltip />
                <Legend wrapperStyle={{ fontSize: 12 }} />
                <Line type="monotone" dataKey="readIOPS" name="Read IOPS" stroke="#0891b2" dot={false} strokeWidth={2} connectNulls={false} />
                <Line type="monotone" dataKey="writeIOPS" name="Write IOPS" stroke="#d97706" dot={false} strokeWidth={2} connectNulls={false} />
              </LineChart>
            </ResponsiveContainer>
          </ChartCard>

          <ChartCard title="Network & Disk Throughput (MiB/s)" subtitle="Non-loopback NIC RX/TX and block I/O">
            <ResponsiveContainer width="100%" height={220}>
              <LineChart data={chartData}>
                <CartesianGrid strokeDasharray="3 3" stroke="#e2e8f0" />
                <XAxis dataKey="time" tick={{ fontSize: 11 }} stroke="#64748b" />
                <YAxis tick={{ fontSize: 11 }} stroke="#64748b" unit=" MB/s" />
                <Tooltip />
                <Legend wrapperStyle={{ fontSize: 12 }} />
                <Line type="monotone" dataKey="netRxMBs" name="Net RX" stroke="#16a34a" dot={false} strokeWidth={2} connectNulls={false} />
                <Line type="monotone" dataKey="netTxMBs" name="Net TX" stroke="#7c3aed" dot={false} strokeWidth={2} connectNulls={false} />
                <Line type="monotone" dataKey="readMBs" name="Disk Read" stroke="#0284c7" dot={false} strokeDasharray="4 2" connectNulls={false} />
                <Line type="monotone" dataKey="writeMBs" name="Disk Write" stroke="#ea580c" dot={false} strokeDasharray="4 2" connectNulls={false} />
              </LineChart>
            </ResponsiveContainer>
          </ChartCard>
        </div>
      )}
    </div>
  );
};

const StatTile: React.FC<{ label: string; value: string }> = ({ label, value }) => (
  <div className="bg-white border border-slate-200 rounded-lg px-4 py-3">
    <div className="text-[11px] font-semibold uppercase tracking-wide text-slate-500">{label}</div>
    <div className="text-base font-bold text-slate-900 mt-1 tabular-nums">{value}</div>
  </div>
);

const ChartCard: React.FC<{ title: string; subtitle: string; children: React.ReactNode }> = ({
  title,
  subtitle,
  children,
}) => (
  <div className="bg-white border border-slate-200 rounded-lg p-4">
    <div className="mb-3">
      <div className="text-sm font-semibold text-slate-800">{title}</div>
      <div className="text-xs text-slate-500">{subtitle}</div>
    </div>
    {children}
  </div>
);
