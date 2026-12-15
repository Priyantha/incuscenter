import React, { useEffect, useState } from 'react';
import { Database, KeyRound, Plus, Trash2 } from 'lucide-react';
import { api } from '../api';
import type { StoragePool } from '../types';

interface StorageBucketsPanelProps {
  hostId: string;
  pools: StoragePool[];
  canManage: boolean;
}

export const StorageBucketsPanel: React.FC<StorageBucketsPanelProps> = ({ hostId, pools, canManage }) => {
  const [pool, setPool] = useState(pools[0]?.name || '');
  const [buckets, setBuckets] = useState<Array<{ name: string; description?: string; size?: string; s3_url?: string }>>([]);
  const [selectedBucket, setSelectedBucket] = useState<string | null>(null);
  const [keys, setKeys] = useState<Array<{ name: string; role: string; description?: string; 'access-key'?: string; 'secret-key'?: string }>>([]);
  const [newName, setNewName] = useState('');
  const [newSize, setNewSize] = useState('');
  const [newKeyName, setNewKeyName] = useState('');
  const [newKeyRole, setNewKeyRole] = useState<'admin' | 'read-only'>('admin');
  const [createdKeySecret, setCreatedKeySecret] = useState<{ name: string; access: string; secret: string } | null>(null);
  const [msg, setMsg] = useState('');

  const loadBuckets = async (targetPool: string) => {
    if (!targetPool) return;
    setMsg('');
    try {
      const res = await api.listStorageBuckets(hostId, targetPool);
      setBuckets(res.buckets || []);
    } catch (err) {
      setBuckets([]);
      setMsg(err instanceof Error ? err.message : 'Storage buckets not supported on this pool');
    }
  };

  useEffect(() => {
    const p = pool || pools[0]?.name || '';
    if (p) {
      if (!pool) setPool(p);
      loadBuckets(p);
    }
  }, [hostId, pool]);

  const loadKeys = async (bucketName: string) => {
    setSelectedBucket(bucketName);
    setCreatedKeySecret(null);
    try {
      const res = await api.listStorageBucketKeys(hostId, pool, bucketName);
      setKeys(res.keys || []);
    } catch {
      setKeys([]);
    }
  };

  return (
    <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h4 className="text-sm font-bold text-slate-900 flex items-center gap-1.5">
            <Database className="w-4 h-4 text-teal-600" /> Incus S3 Storage Buckets &amp; Keys (ST10)
          </h4>
          <p className="text-slate-500">
            Manage native Incus S3-compatible object storage buckets and access keys on supported pools.
          </p>
        </div>
        <select
          value={pool}
          onChange={(e) => {
            setPool(e.target.value);
            setSelectedBucket(null);
          }}
          className="px-2.5 py-1.5 border border-slate-300 rounded bg-white font-mono"
        >
          {pools.map((p) => (
            <option key={p.name} value={p.name}>
              Pool: {p.name} ({p.driver})
            </option>
          ))}
        </select>
      </div>

      {msg && <div className="px-3 py-1.5 rounded bg-amber-50 border border-amber-200 text-amber-900">{msg}</div>}

      {canManage && pool && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!newName.trim()) return;
            setMsg('');
            try {
              await api.createStorageBucket(hostId, pool, {
                name: newName.trim(),
                size: newSize.trim() || undefined,
              });
              setNewName('');
              setNewSize('');
              loadBuckets(pool);
            } catch (err) {
              setMsg(err instanceof Error ? err.message : 'Failed to create bucket');
            }
          }}
          className="flex flex-wrap gap-2 items-center"
        >
          <input
            required
            placeholder="bucket-name"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
            className="px-2.5 py-1.5 border border-slate-300 rounded font-mono"
          />
          <input
            placeholder="Quota (e.g. 50GiB, optional)"
            value={newSize}
            onChange={(e) => setNewSize(e.target.value)}
            className="px-2.5 py-1.5 border border-slate-300 rounded font-mono w-44"
          />
          <button
            type="submit"
            className="inline-flex items-center gap-1 px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> Create Bucket
          </button>
        </form>
      )}

      <div className="divide-y divide-slate-100 border border-slate-200 rounded">
        {buckets.length === 0 ? (
          <div className="px-3 py-3 text-slate-400">No S3 storage buckets in pool {pool || '—'}.</div>
        ) : (
          buckets.map((b) => (
            <div key={b.name} className="px-3 py-2 flex items-center justify-between gap-2">
              <div>
                <span className="font-mono font-semibold text-slate-900">{b.name}</span>
                {b.s3_url && <span className="ml-2 font-mono text-slate-500">{b.s3_url}</span>}
                {b.size && <span className="ml-2 text-slate-500">({b.size})</span>}
              </div>
              <div className="flex items-center gap-3">
                <button
                  type="button"
                  onClick={() => loadKeys(b.name)}
                  className="inline-flex items-center gap-1 text-teal-700 hover:underline font-semibold cursor-pointer"
                >
                  <KeyRound className="w-3.5 h-3.5" /> Keys
                </button>
                {canManage && (
                  <button
                    type="button"
                    onClick={async () => {
                      if (!window.confirm(`Delete S3 bucket "${b.name}" from pool "${pool}"?`)) return;
                      await api.deleteStorageBucket(hostId, pool, b.name);
                      if (selectedBucket === b.name) setSelectedBucket(null);
                      loadBuckets(pool);
                    }}
                    className="text-red-600 hover:text-red-800 cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            </div>
          ))
        )}
      </div>

      {selectedBucket && (
        <div className="border border-teal-200 bg-teal-50/30 rounded-lg p-3 space-y-2.5">
          <div className="flex items-center justify-between">
            <h5 className="font-bold text-slate-900">Access Keys — {selectedBucket}</h5>
            <button onClick={() => setSelectedBucket(null)} className="text-slate-400 hover:text-slate-700 cursor-pointer">
              Close
            </button>
          </div>
          {createdKeySecret && (
            <div className="p-2.5 rounded bg-slate-900 text-emerald-300 font-mono text-[11px] space-y-0.5">
              <div className="text-slate-400">New S3 Key Created ({createdKeySecret.name}) — save secret now:</div>
              <div>Access Key: {createdKeySecret.access}</div>
              <div>Secret Key: {createdKeySecret.secret}</div>
            </div>
          )}
          {canManage && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                if (!newKeyName.trim()) return;
                const res = await api.createStorageBucketKey(hostId, pool, selectedBucket, {
                  name: newKeyName.trim(),
                  role: newKeyRole,
                });
                setNewKeyName('');
                if (res.key?.['access-key'] || res.key?.['secret-key']) {
                  setCreatedKeySecret({
                    name: res.key.name,
                    access: res.key['access-key'] || '',
                    secret: res.key['secret-key'] || '',
                  });
                }
                loadKeys(selectedBucket);
              }}
              className="flex flex-wrap gap-2 items-center"
            >
              <input
                required
                placeholder="key-name"
                value={newKeyName}
                onChange={(e) => setNewKeyName(e.target.value)}
                className="px-2.5 py-1 border border-slate-300 rounded bg-white font-mono"
              />
              <select
                value={newKeyRole}
                onChange={(e) => setNewKeyRole(e.target.value as 'admin' | 'read-only')}
                className="px-2.5 py-1 border border-slate-300 rounded bg-white"
              >
                <option value="admin">admin</option>
                <option value="read-only">read-only</option>
              </select>
              <button
                type="submit"
                className="px-3 py-1 rounded bg-[#087363] text-white font-semibold cursor-pointer"
              >
                + Generate Key
              </button>
            </form>
          )}
          <div className="divide-y divide-slate-200 bg-white border border-slate-200 rounded">
            {keys.length === 0 ? (
              <div className="px-3 py-2 text-slate-400">No access keys configured.</div>
            ) : (
              keys.map((k) => (
                <div key={k.name} className="px-3 py-1.5 flex items-center justify-between">
                  <div>
                    <span className="font-mono font-semibold">{k.name}</span>
                    <span className="ml-2 px-1.5 py-0.5 rounded bg-slate-100 text-slate-700 text-[10px] uppercase">
                      {k.role}
                    </span>
                    {k['access-key'] && <span className="ml-2 font-mono text-slate-500">{k['access-key']}</span>}
                  </div>
                  {canManage && (
                    <button
                      type="button"
                      onClick={async () => {
                        await api.deleteStorageBucketKey(hostId, pool, selectedBucket, k.name);
                        loadKeys(selectedBucket);
                      }}
                      className="text-red-600 hover:underline font-semibold cursor-pointer"
                    >
                      Revoke
                    </button>
                  )}
                </div>
              ))
            )}
          </div>
        </div>
      )}
    </div>
  );
};
