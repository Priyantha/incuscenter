import React, { useEffect, useState } from 'react';
import { Tag, Plus, Trash2 } from 'lucide-react';
import { api } from '../api';
import type { Role, TagCategory } from '../types';

interface TagsViewProps {
  userRole: Role;
}

export const TagsView: React.FC<TagsViewProps> = ({ userRole }) => {
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const isAdmin = userRole === 'admin';
  const [categories, setCategories] = useState<TagCategory[]>([]);
  const [catName, setCatName] = useState('');
  const [catDesc, setCatDesc] = useState('');
  const [cardinality, setCardinality] = useState<'single' | 'multi'>('single');
  const [tagInputs, setTagInputs] = useState<Record<string, { name: string; color: string }>>({});
  const [msg, setMsg] = useState('');

  const load = async () => {
    try {
      const res = await api.listTagCategories();
      setCategories(res.categories || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    load();
  }, []);

  const handleCreateCategory = async (e: React.FormEvent) => {
    e.preventDefault();
    setMsg('');
    try {
      await api.createTagCategory({ name: catName, description: catDesc, cardinality });
      setCatName('');
      setCatDesc('');
      setMsg('Tag category created.');
      load();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create category');
    }
  };

  const handleCreateTag = async (catId: string) => {
    const inp = tagInputs[catId] || { name: '', color: '#0d9488' };
    if (!inp.name.trim()) return;
    setMsg('');
    try {
      await api.createTag({ category_id: catId, name: inp.name.trim(), color: inp.color || '#0d9488' });
      setTagInputs((prev) => ({ ...prev, [catId]: { name: '', color: inp.color || '#0d9488' } }));
      load();
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Failed to create tag');
    }
  };

  return (
    <div className="space-y-4">
      <div className="bg-white border border-slate-200 rounded-lg p-4 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
            <Tag className="w-5 h-5 text-teal-600" /> Tag Categories &amp; Metadata
          </h2>
          <p className="text-xs text-slate-500 mt-0.5">
            Organize hosts and workloads with vCenter-style tag categories. Single-cardinality categories enforce at most
            one value per object (e.g. Environment, Cost Center, SLA Tier).
          </p>
        </div>
        {canOperate && (
          <button
            type="button"
            onClick={async () => {
              setMsg('Syncing central tags to Incus host metadata...');
              try {
                const res = await api.syncTagsToHosts();
                setMsg(
                  `Synced tags to ${res.synced} instance(s) via user.incuscenter.tags.${
                    res.errors && res.errors.length > 0 ? ` (${res.errors.length} warning(s))` : ''
                  }`
                );
              } catch (err) {
                setMsg(err instanceof Error ? err.message : 'Tag sync failed');
              }
            }}
            className="px-3 py-1.5 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 text-xs font-semibold cursor-pointer"
          >
            Sync Tags to Incus Hosts
          </button>
        )}
      </div>

      {msg && <div className="text-xs bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{msg}</div>}

      {canOperate && (
        <form onSubmit={handleCreateCategory} className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-4 gap-3 text-xs items-end">
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Category Name</label>
            <input
              required
              value={catName}
              onChange={(e) => setCatName(e.target.value)}
              placeholder="e.g. SLA Tier, Owner, Backup Policy"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Description</label>
            <input
              value={catDesc}
              onChange={(e) => setCatDesc(e.target.value)}
              placeholder="Optional description"
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded"
            />
          </div>
          <div>
            <label className="block font-semibold text-slate-600 mb-1">Cardinality</label>
            <select
              value={cardinality}
              onChange={(e) => setCardinality(e.target.value as 'single' | 'multi')}
              className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white"
            >
              <option value="single">Single (max 1 tag per object)</option>
              <option value="multi">Multiple (unlimited tags)</option>
            </select>
          </div>
          <button
            type="submit"
            className="inline-flex items-center justify-center gap-1.5 px-4 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> Add Category
          </button>
        </form>
      )}

      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        {categories.length === 0 ? (
          <div className="col-span-2 bg-white border border-slate-200 rounded-lg p-8 text-center text-xs text-slate-400">
            No tag categories defined yet.
          </div>
        ) : (
          categories.map((cat) => {
            const inp = tagInputs[cat.id] || { name: '', color: '#0d9488' };
            return (
              <div key={cat.id} className="bg-white border border-slate-200 rounded-lg p-4 space-y-3 text-xs">
                <div className="flex items-start justify-between">
                  <div>
                    <div className="font-bold text-slate-900 text-sm flex items-center gap-2">
                      {cat.name}
                      <span className="text-[10px] uppercase px-1.5 py-0.5 rounded bg-slate-100 text-slate-600 font-semibold">
                        {cat.cardinality}
                      </span>
                    </div>
                    {cat.description && <div className="text-slate-500 mt-0.5">{cat.description}</div>}
                  </div>
                  {isAdmin && (
                    <button
                      onClick={async () => {
                        if (window.confirm(`Delete tag category "${cat.name}" and all its tags?`)) {
                          await api.deleteTagCategory(cat.id);
                          load();
                        }
                      }}
                      className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                      title="Delete category"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>

                <div className="flex flex-wrap gap-1.5">
                  {cat.tags.map((t) => (
                    <span
                      key={t.id}
                      className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full text-white font-semibold text-[11px]"
                      style={{ backgroundColor: t.color }}
                    >
                      {t.name}
                      {canOperate && (
                        <button
                          onClick={async () => {
                            await api.deleteTag(t.id);
                            load();
                          }}
                          className="hover:opacity-75 cursor-pointer"
                          title="Delete tag"
                        >
                          ×
                        </button>
                      )}
                    </span>
                  ))}
                  {cat.tags.length === 0 && <span className="text-slate-400">No tags yet.</span>}
                </div>

                {canOperate && (
                  <div className="flex items-center gap-2 pt-1 border-t border-slate-100">
                    <input
                      type="color"
                      value={inp.color}
                      onChange={(e) => setTagInputs((p) => ({ ...p, [cat.id]: { ...inp, color: e.target.value } }))}
                      className="w-7 h-7 rounded border border-slate-300 cursor-pointer"
                    />
                    <input
                      value={inp.name}
                      onChange={(e) => setTagInputs((p) => ({ ...p, [cat.id]: { ...inp, name: e.target.value } }))}
                      placeholder="New tag value..."
                      className="flex-1 px-2.5 py-1 border border-slate-300 rounded"
                    />
                    <button
                      type="button"
                      onClick={() => handleCreateTag(cat.id)}
                      className="px-2.5 py-1 rounded bg-slate-800 hover:bg-slate-900 text-white font-semibold cursor-pointer"
                    >
                      Add
                    </button>
                  </div>
                )}
              </div>
            );
          })
        )}
      </div>
    </div>
  );
};
