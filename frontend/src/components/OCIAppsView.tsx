import React, { useEffect, useState } from 'react';
import {
  Box,
  Search,
  ShieldCheck,
  Rocket,
  FileCode2,
  CheckCircle2,
  AlertTriangle,
  XCircle,
  Activity,
  Trash2,
  Save,
  Plus,
} from 'lucide-react';
import { api, formatRelativeTime } from '../api';
import { OCIHTTPRoutesPanel } from './OCIHTTPRoutesPanel';
import type {
  ComposeAnalysisResult,
  ComposePlanRecord,
  HostSnapshot,
  Instance,
  OCIDigestResolution,
  OCIRevisionRecord,
  OCISearchResult,
  OCITagInfo,
  Role,
} from '../types';

interface OCIAppsViewProps {
  snapshots: HostSnapshot[];
  userRole: Role;
  onRefreshInventory: () => void;
  onOpenInstance: (hostId: string, inst: Instance) => void;
}

const SAMPLE_COMPOSE = `services:
  api:
    image: registry.example.org/team/api:2
    volumes:
      - appdata:/data
    environment:
      - APP_ENV=staging
      - API_SECRET=\${API_SECRET}
  web:
    image: nginx:1.27-alpine
    ports:
      - "127.0.0.1:8080:80"
    depends_on:
      api:
        condition: service_healthy
volumes:
  appdata: {}
`;

export const OCIAppsView: React.FC<OCIAppsViewProps> = ({
  snapshots,
  userRole,
  onRefreshInventory,
  onOpenInstance,
}) => {
  const [tab, setTab] = useState<'apps' | 'deploy' | 'compose' | 'registries' | 'groups' | 'routes'>('apps');
  const [configFiles, setConfigFiles] = useState<Array<{ path: string; mode: string; content: string }>>([]);
  const canOperate = userRole === 'admin' || userRole === 'operator';
  const isAdmin = userRole === 'admin';

  // OCI Multi-Replica App Groups (SC01-SC09)
  const [appGroups, setAppGroups] = useState<Awaited<ReturnType<typeof api.listOCIAppGroups>>['groups']>([]);
  const [grpName, setGrpName] = useState('');
  const [grpRepo, setGrpRepo] = useState('library/nginx');
  const [grpTag, setGrpTag] = useState('1.27-alpine');
  const [grpReplicas, setGrpReplicas] = useState(2);
  const [grpHostId, setGrpHostId] = useState(snapshots[0]?.host.id || '');
  const [grpMsg, setGrpMsg] = useState('');

  const loadGroups = async () => {
    try {
      const r = await api.listOCIAppGroups();
      setAppGroups(r.groups || []);
    } catch {
      /* ignore */
    }
  };

  // Private OCI registries (RG02, RG03)
  const [registries, setRegistries] = useState<
    Array<{ id: string; name: string; registry_url: string; username: string; has_credentials: boolean; project_scope: string }>
  >([]);
  const [regName, setRegName] = useState('');
  const [regURL, setRegURL] = useState('');
  const [regUser, setRegUser] = useState('');
  const [regPass, setRegPass] = useState('');
  const [regScope, setRegScope] = useState('');
  const [regMsg, setRegMsg] = useState('');

  const loadRegistries = async () => {
    try {
      const r = await api.listOCIRegistries();
      setRegistries(r.registries || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    if (tab === 'registries') loadRegistries();
    if (tab === 'groups') loadGroups();
  }, [tab]);

  // Deployed OCI revisions
  const [revisions, setRevisions] = useState<OCIRevisionRecord[]>([]);
  const [probingId, setProbingId] = useState<string | null>(null);

  // Deploy wizard state
  const [searchQuery, setSearchQuery] = useState('');
  const [searchResults, setSearchResults] = useState<OCISearchResult[]>([]);
  const [searching, setSearching] = useState(false);

  const [registry, setRegistry] = useState('docker.io');
  const [repository, setRepository] = useState('louislam/uptime-kuma');
  const [tag, setTag] = useState('1');
  const [tags, setTags] = useState<OCITagInfo[]>([]);
  const [resolution, setResolution] = useState<OCIDigestResolution | null>(null);
  const [resolving, setResolving] = useState(false);

  const [targetHostId, setTargetHostId] = useState(snapshots[0]?.host.id || '');
  const [appName, setAppName] = useState('');
  const [description, setDescription] = useState('');
  const [network, setNetwork] = useState('appnet0');
  const [cpuLimit, setCpuLimit] = useState('1');
  const [memLimit, setMemLimit] = useState('1GiB');
  const [entrypoint, setEntrypoint] = useState('');
  const [envText, setEnvText] = useState('');
  const [volName, setVolName] = useState('');
  const [volPath, setVolPath] = useState('/app/data');
  const [volSize, setVolSize] = useState('4GiB');
  const [listenAddr, setListenAddr] = useState('127.0.0.1');
  const [listenPort, setListenPort] = useState('');
  const [targetPort, setTargetPort] = useState('');
  const [probeURL, setProbeURL] = useState('');
  const [startNow, setStartNow] = useState(true);
  const [deployMsg, setDeployMsg] = useState<{ type: 'ok' | 'err'; text: string } | null>(null);
  const [deploying, setDeploying] = useState(false);

  // Compose analyzer state
  const [composeName, setComposeName] = useState('demo-stack-draft');
  const [composeYAML, setComposeYAML] = useState(SAMPLE_COMPOSE);
  const [composeDotEnv, setComposeDotEnv] = useState('');
  const [composeProfiles, setComposeProfiles] = useState('');
  const [analysis, setAnalysis] = useState<ComposeAnalysisResult | null>(null);
  const [composeErr, setComposeErr] = useState('');
  const [savedPlans, setSavedPlans] = useState<ComposePlanRecord[]>([]);

  const loadRevisions = async () => {
    try {
      const res = await api.ociRevisions();
      setRevisions(res.revisions || []);
    } catch {
      /* ignore */
    }
  };

  const loadPlans = async () => {
    try {
      const res = await api.composePlans();
      setSavedPlans(res.plans || []);
    } catch {
      /* ignore */
    }
  };

  useEffect(() => {
    loadRevisions();
    loadPlans();
  }, []);

  const ociInstances = snapshots.flatMap((s) =>
    s.instances
      .filter((i) => i.workload_kind === 'oci')
      .map((inst) => ({ snapshot: s, inst }))
  );

  const handleSearchHub = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!searchQuery.trim()) return;
    setSearching(true);
    setDeployMsg(null);
    try {
      const res = await api.ociSearch(searchQuery);
      setSearchResults(res.results || []);
    } catch (err) {
      setDeployMsg({ type: 'err', text: err instanceof Error ? err.message : 'Search failed' });
    } finally {
      setSearching(false);
    }
  };

  const handleFetchTags = async (reg: string, repo: string) => {
    setRegistry(reg);
    setRepository(repo);
    setResolution(null);
    if (!appName) {
      const clean = repo.split('/').pop()?.replace(/[^a-z0-9-]/gi, '-').toLowerCase() || 'oci-app';
      setAppName(`${clean}-oci`);
    }
    try {
      const res = await api.ociTags(reg, repo);
      setTags(res.tags || []);
      if (res.tags && res.tags.length > 0) setTag(res.tags[0].name);
    } catch {
      setTags([]);
    }
  };

  const handleResolveDigest = async () => {
    setResolving(true);
    setResolution(null);
    setDeployMsg(null);
    try {
      const res = await api.ociResolve(registry, repository, tag, 'x86_64');
      setResolution(res);
    } catch (err) {
      setDeployMsg({ type: 'err', text: err instanceof Error ? err.message : 'Digest resolution failed' });
    } finally {
      setResolving(false);
    }
  };

  const handleDeploy = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!targetHostId) return;
    setDeploying(true);
    setDeployMsg(null);

    const env: Record<string, string> = {};
    envText
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l && l.includes('='))
      .forEach((l) => {
        const idx = l.indexOf('=');
        env[l.slice(0, idx).trim()] = l.slice(idx + 1).trim();
      });

    const volumes =
      volName.trim() && volPath.trim()
        ? [{ pool: 'local', volume_name: volName.trim(), mount_path: volPath.trim(), size: volSize.trim() || '4GiB', create_new: true }]
        : [];

    const ports =
      listenPort && targetPort
        ? [
            {
              name: 'http-proxy',
              protocol: 'tcp',
              listen_address: listenAddr.trim() || '127.0.0.1',
              listen_port: Number(listenPort),
              target_port: Number(targetPort),
            },
          ]
        : [];

    try {
      await api.ociDeploy(targetHostId, {
        project: 'default',
        name: appName.trim(),
        description: description.trim() || `OCI container ${registry}/${repository}:${tag}`,
        registry,
        repository,
        tag,
        manifest_digest: resolution?.platform_digest || resolution?.manifest_digest || '',
        profiles: ['default'],
        network,
        entrypoint: entrypoint.trim(),
        cpu_limit: cpuLimit.trim(),
        memory_limit: memLimit.trim(),
        env,
        volumes,
        ports,
        auto_start: true,
        start_now: startNow,
        probe_url: probeURL.trim(),
        config_files: configFiles.filter((f) => f.path.trim() !== ''),
      });
      setDeployMsg({ type: 'ok', text: `Deployed OCI container "${appName.trim()}" successfully.` });
      onRefreshInventory();
      loadRevisions();
      setTab('apps');
    } catch (err) {
      setDeployMsg({ type: 'err', text: err instanceof Error ? err.message : 'Deploy failed' });
    } finally {
      setDeploying(false);
    }
  };

  const handleRunProbe = async (revId: string) => {
    setProbingId(revId);
    try {
      await api.ociProbeRevision(revId);
      await loadRevisions();
    } finally {
      setProbingId(null);
    }
  };

  const handleAnalyzeCompose = async (save: boolean) => {
    setComposeErr('');
    try {
      const res = await api.composeAnalyze({
        name: composeName,
        host_id: targetHostId,
        project: 'default',
        raw_yaml: composeYAML,
        dotenv: composeDotEnv || undefined,
        active_profiles: composeProfiles
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        save,
      });
      setAnalysis(res.analysis);
      if (save) loadPlans();
    } catch (err) {
      setComposeErr(err instanceof Error ? err.message : 'Compose analysis failed');
    }
  };

  const selectedHostSnap = snapshots.find((s) => s.host.id === targetHostId) || snapshots[0];

  return (
    <div className="space-y-4">
      {/* Header & tabs */}
      <div className="bg-white border border-slate-200 rounded-lg p-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-xl font-bold text-slate-900 flex items-center gap-2">
              <Box className="w-5 h-5 text-cyan-600" />
              OCI / Docker Applications & Compose Planner
            </h1>
            <p className="text-xs text-slate-500">
              Native Incus 7.x OCI containers (no Docker daemon required) with digest pinning, independent
              volumes, readiness probes, and safe Compose plan analysis.
            </p>
          </div>
          {canOperate && tab !== 'deploy' && (
            <button
              onClick={() => setTab('deploy')}
              className="inline-flex items-center gap-1.5 px-3 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
            >
              <Plus className="w-4 h-4" /> Deploy OCI Container
            </button>
          )}
        </div>

        <div className="flex gap-6 border-t border-slate-200 mt-4 pt-2 -mb-4">
          {[
            { id: 'apps', label: `OCI Applications (${ociInstances.length})` },
            { id: 'deploy', label: 'Deploy & Registry Search' },
            { id: 'compose', label: `Docker Compose Analyzer (${savedPlans.length})` },
            { id: 'groups', label: 'Replica Groups & Scaling' },
            { id: 'routes', label: 'HTTP Routes & Health' },
            { id: 'registries', label: 'Private Registries' },
          ].map((t) => (
            <button
              key={t.id}
              onClick={() => setTab(t.id as typeof tab)}
              className={`pb-2.5 text-sm font-semibold border-b-2 transition cursor-pointer ${
                tab === t.id
                  ? 'border-cyan-600 text-cyan-900'
                  : 'border-transparent text-slate-500 hover:text-slate-800'
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {tab === 'routes' && <OCIHTTPRoutesPanel snapshots={snapshots} userRole={userRole} />}

      {/* TAB 1: Deployed OCI Apps & Revisions */}
      {tab === 'apps' && (
        <div className="space-y-4">
          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800">
              Discovered OCI Workloads (via volatile.container.oci)
            </div>
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-4 py-2">Application</th>
                  <th className="text-left px-4 py-2">Host</th>
                  <th className="text-left px-4 py-2">Process Status</th>
                  <th className="text-left px-4 py-2">Image / Entrypoint</th>
                  <th className="text-left px-4 py-2">Limits</th>
                  <th className="text-left px-4 py-2">Readiness Probe</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {ociInstances.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-4 py-8 text-center text-slate-400">
                      No OCI containers running yet. Click &ldquo;Deploy OCI Container&rdquo; to launch one.
                    </td>
                  </tr>
                ) : (
                  ociInstances.map(({ snapshot, inst }) => {
                    const rev = revisions.find(
                      (r) => r.host_id === snapshot.host.id && r.instance_name === inst.name
                    );
                    return (
                      <tr key={`${snapshot.host.id}/${inst.name}`} className="hover:bg-slate-50">
                        <td className="px-4 py-2.5">
                          <button
                            onClick={() => onOpenInstance(snapshot.host.id, inst)}
                            className="font-semibold text-cyan-800 hover:underline cursor-pointer"
                          >
                            {inst.name}
                          </button>
                        </td>
                        <td className="px-4 py-2.5 text-slate-600">{snapshot.host.name}</td>
                        <td className="px-4 py-2.5">
                          <span
                            className={`px-2 py-0.5 rounded-full font-semibold ${
                              inst.status === 'Running'
                                ? 'bg-emerald-100 text-emerald-800'
                                : 'bg-slate-200 text-slate-700'
                            }`}
                          >
                            {inst.status}
                          </span>
                        </td>
                        <td className="px-4 py-2.5 font-mono text-slate-700">
                          <div>{inst.expanded_config['image.description'] || rev?.repository || 'OCI image'}</div>
                          {rev?.manifest_digest && (
                            <div className="text-[10px] text-slate-400 truncate max-w-xs">
                              Pinned: {rev.manifest_digest}
                            </div>
                          )}
                        </td>
                        <td className="px-4 py-2.5">
                          {inst.expanded_config['limits.cpu'] || '∞'} vCPU · {inst.expanded_config['limits.memory'] || '∞'}
                        </td>
                        <td className="px-4 py-2.5">
                          {rev?.probe_url ? (
                            <div className="flex items-center gap-2">
                              <span
                                className={`px-2 py-0.5 rounded font-semibold ${
                                  rev.probe_status === 'ready'
                                    ? 'bg-emerald-100 text-emerald-800'
                                    : rev.probe_status === 'not_ready'
                                    ? 'bg-amber-100 text-amber-800'
                                    : 'bg-slate-100 text-slate-600'
                                }`}
                              >
                                {rev.probe_status === 'ready'
                                  ? 'Ready'
                                  : rev.probe_status === 'not_ready'
                                  ? `Not Ready (${rev.probe_detail})`
                                  : 'Unchecked'}
                              </span>
                              {canOperate && (
                                <button
                                  disabled={probingId === rev.id}
                                  onClick={() => handleRunProbe(rev.id)}
                                  className="inline-flex items-center gap-1 text-[11px] font-semibold text-teal-700 hover:underline cursor-pointer"
                                >
                                  <Activity className="w-3 h-3" /> Check
                                </button>
                              )}
                            </div>
                          ) : (
                            <span className="text-slate-400">No probe configured</span>
                          )}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          {revisions.length > 0 && (
            <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
              <div className="px-4 py-3 border-b border-slate-200 text-sm font-bold text-slate-800">
                Portal Deployment Revisions & Digest Provenance
              </div>
              <table className="w-full text-xs">
                <thead className="bg-slate-50 text-slate-600">
                  <tr>
                    <th className="text-left px-4 py-2">Instance</th>
                    <th className="text-left px-4 py-2">Source Image</th>
                    <th className="text-left px-4 py-2">Pinned Digest</th>
                    <th className="text-left px-4 py-2">Deployed By</th>
                    <th className="text-left px-4 py-2">When</th>
                    {canOperate && <th className="text-right px-4 py-2">Lifecycle</th>}
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {revisions.map((r) => (
                    <tr key={r.id}>
                      <td className="px-4 py-2 font-semibold text-slate-900">{r.instance_name}</td>
                      <td className="px-4 py-2 font-mono">
                        {r.registry}/{r.repository}:{r.tag}
                      </td>
                      <td className="px-4 py-2 font-mono text-[11px] text-slate-600 truncate max-w-xs">
                        {r.manifest_digest || 'Unpinned'}
                      </td>
                      <td className="px-4 py-2">{r.created_by}</td>
                      <td className="px-4 py-2 text-slate-500">{formatRelativeTime(r.created_at)}</td>
                      {canOperate && (
                        <td className="px-4 py-2 text-right whitespace-nowrap space-x-1.5">
                          <button
                            onClick={async () => {
                              if (!window.confirm(`Rollback ${r.instance_name} to ${r.repository}:${r.tag}? Custom data volumes will be preserved.`)) return;
                              await api.rollbackOCIRevision(r.id);
                              onRefreshInventory();
                            }}
                            className="px-2 py-0.5 rounded border border-amber-300 bg-amber-50 hover:bg-amber-100 text-amber-900 font-semibold text-[11px] cursor-pointer"
                            title="1-click rollback to this pinned revision"
                          >
                            Rollback
                          </button>
                          <button
                            onClick={async () => {
                              const newTag = window.prompt(`In-place upgrade/rebuild ${r.instance_name} (${r.repository}) to new tag:`, r.tag);
                              if (!newTag?.trim()) return;
                              await api.rollbackOCIRevision(r.id, { new_tag: newTag.trim() });
                              onRefreshInventory();
                            }}
                            className="px-2 py-0.5 rounded border border-cyan-300 bg-cyan-50 hover:bg-cyan-100 text-cyan-900 font-semibold text-[11px] cursor-pointer"
                            title="In-place upgrade/rebuild while preserving custom data volumes"
                          >
                            Upgrade / Rebuild
                          </button>
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* TAB 5: OCI Multi-Replica App Groups & Rolling Updates (SC01-SC09) */}
      {tab === 'groups' && (
        <div className="space-y-4 text-xs">
          {grpMsg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{grpMsg}</div>}
          {canOperate && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setGrpMsg('');
                try {
                  await api.createOCIAppGroup({
                    name: grpName.trim(),
                    host_id: grpHostId || snapshots[0]?.host.id,
                    repository: grpRepo.trim(),
                    tag: grpTag.trim(),
                    replicas: grpReplicas,
                    network: 'incusbr0',
                  });
                  setGrpName('');
                  setGrpMsg('OCI replica group created. Click Scale to launch replicas.');
                  loadGroups();
                } catch (err) {
                  setGrpMsg(err instanceof Error ? err.message : 'Create group failed');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-6 gap-2.5 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Group Name</label>
                <input required value={grpName} onChange={(e) => setGrpName(e.target.value)} placeholder="web-frontend" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Host</label>
                <select value={grpHostId || snapshots[0]?.host.id || ''} onChange={(e) => setGrpHostId(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded bg-white">
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>{s.host.name}</option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">OCI Repository</label>
                <input required value={grpRepo} onChange={(e) => setGrpRepo(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Tag</label>
                <input required value={grpTag} onChange={(e) => setGrpTag(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Replicas</label>
                <input type="number" min={1} max={20} value={grpReplicas} onChange={(e) => setGrpReplicas(Number(e.target.value))} className="w-full px-2.5 py-1.5 border border-slate-300 rounded" />
              </div>
              <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                + Create Group
              </button>
            </form>
          )}
          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-4 py-2">App Group</th>
                  <th className="text-left px-4 py-2">Image</th>
                  <th className="text-left px-4 py-2">Target Replicas</th>
                  {canOperate && <th className="text-right px-4 py-2">Scale &amp; Rolling Update</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {appGroups.length === 0 ? (
                  <tr><td colSpan={4} className="px-4 py-6 text-center text-slate-400">No multi-replica OCI app groups defined yet.</td></tr>
                ) : (
                  appGroups.map((g) => (
                    <tr key={g.id}>
                      <td className="px-4 py-2.5 font-semibold text-slate-900 font-mono">{g.name}</td>
                      <td className="px-4 py-2.5 font-mono text-cyan-800">{g.repository}:{g.tag}</td>
                      <td className="px-4 py-2.5 font-bold">{g.replicas}</td>
                      {canOperate && (
                        <td className="px-4 py-2.5 text-right whitespace-nowrap space-x-1.5">
                          <button
                            onClick={async () => {
                              const n = window.prompt(`Scale "${g.name}" to how many replicas (0-20)?`, String(g.replicas));
                              if (n === null) return;
                              await api.scaleOCIAppGroup(g.id, Number(n));
                              setGrpMsg(`Scaling "${g.name}" to ${n} replicas (see Recent Tasks).`);
                              loadGroups();
                              onRefreshInventory();
                            }}
                            className="px-2.5 py-1 rounded border border-teal-300 bg-teal-50 hover:bg-teal-100 text-teal-900 font-semibold cursor-pointer"
                          >
                            Scale
                          </button>
                          <button
                            onClick={async () => {
                              try {
                                const res = await api.reconcileOCIAppGroup(g.id, {
                                  auto_heal: true,
                                  min_replicas: 1,
                                  max_replicas: 10,
                                  target_mem_pct: 75,
                                });
                                setGrpMsg(
                                  `Reconciled "${g.name}": ${res.healed} stopped replica(s) restarted · ${res.running_replicas} running · avg RAM ${res.avg_mem_pct}% · HPA recommended: ${res.recommended_replicas} replica(s).`
                                );
                                onRefreshInventory();
                              } catch (err) {
                                setGrpMsg(err instanceof Error ? err.message : 'Reconcile failed');
                              }
                            }}
                            className="px-2.5 py-1 rounded border border-emerald-300 bg-emerald-50 hover:bg-emerald-100 text-emerald-900 font-semibold cursor-pointer"
                          >
                            Auto-Heal &amp; HPA Check
                          </button>
                          <button
                            onClick={async () => {
                              const vip = window.prompt(`Listen VIP / Host IP for "${g.name}" Load Balancer:`, '10.0.0.100');
                              if (!vip?.trim()) return;
                              const lp = Number(window.prompt('Listen Port (e.g. 80):', '80'));
                              const tp = Number(window.prompt('Container Target Port (e.g. 80):', '80'));
                              if (!lp || !tp) return;
                              try {
                                const res = await api.publishOCIAppGroupLB(g.id, {
                                  listen_address: vip.trim(),
                                  listen_port: lp,
                                  target_port: tp,
                                  protocol: 'tcp',
                                });
                                setGrpMsg(
                                  `Published "${g.name}" via ${res.method} on ${res.network} (${res.listen_address}:${lp} → ${res.backends.length} replica backend(s)).`
                                );
                              } catch (err) {
                                setGrpMsg(err instanceof Error ? err.message : 'Publish LB failed');
                              }
                            }}
                            className="px-2.5 py-1 rounded border border-indigo-300 bg-indigo-50 hover:bg-indigo-100 text-indigo-900 font-semibold cursor-pointer"
                          >
                            Publish LB
                          </button>
                          <button
                            onClick={async () => {
                              const nextTag = window.prompt(`Rolling update "${g.name}" (${g.repository}) to new tag:`, g.tag);
                              if (!nextTag?.trim()) return;
                              await api.rollingUpdateOCIAppGroup(g.id, nextTag.trim());
                              setGrpMsg(`Rolling update started for "${g.name}" → :${nextTag.trim()} (1-by-1 with readiness check).`);
                              loadGroups();
                              onRefreshInventory();
                            }}
                            className="px-2.5 py-1 rounded border border-cyan-300 bg-cyan-50 hover:bg-cyan-100 text-cyan-900 font-semibold cursor-pointer"
                          >
                            Rolling Update
                          </button>
                          <button
                            onClick={async () => {
                              if (window.confirm(`Delete app group definition "${g.name}"?`)) {
                                await api.deleteOCIAppGroup(g.id);
                                loadGroups();
                              }
                            }}
                            className="p-1 text-red-600 cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5 inline" />
                          </button>
                        </td>
                      )}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* TAB 4: Private Registries (RG02, RG03) */}
      {tab === 'registries' && (
        <div className="space-y-4 text-xs">
          {regMsg && <div className="bg-teal-50 border border-teal-200 text-teal-900 px-3.5 py-2 rounded">{regMsg}</div>}
          {isAdmin && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setRegMsg('');
                try {
                  await api.createOCIRegistry({
                    name: regName,
                    registry_url: regURL,
                    username: regUser,
                    password: regPass,
                    project_scope: regScope,
                  });
                  setRegName('');
                  setRegURL('');
                  setRegUser('');
                  setRegPass('');
                  setRegScope('');
                  setRegMsg('Private registry saved (credentials encrypted in AES-256-GCM vault).');
                  loadRegistries();
                } catch (err) {
                  setRegMsg(err instanceof Error ? err.message : 'Failed to save registry');
                }
              }}
              className="bg-white border border-slate-200 rounded-lg p-4 grid grid-cols-1 md:grid-cols-6 gap-2.5 items-end"
            >
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Name</label>
                <input required value={regName} onChange={(e) => setRegName(e.target.value)} placeholder="GitLab Private" className="w-full px-2.5 py-1.5 border border-slate-300 rounded" />
              </div>
              <div className="md:col-span-2">
                <label className="block font-semibold text-slate-600 mb-1">Registry URL</label>
                <input required value={regURL} onChange={(e) => setRegURL(e.target.value)} placeholder="https://registry.example.com" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Username</label>
                <input value={regUser} onChange={(e) => setRegUser(e.target.value)} className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Token / Password</label>
                <input type="password" value={regPass} onChange={(e) => setRegPass(e.target.value)} placeholder="••••••••" className="w-full px-2.5 py-1.5 border border-slate-300 rounded font-mono" />
              </div>
              <button type="submit" className="px-3 py-1.5 rounded bg-[#087363] hover:bg-[#065d51] text-white font-semibold cursor-pointer">
                + Save Registry
              </button>
            </form>
          )}
          <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
            <table className="w-full text-xs">
              <thead className="bg-slate-50 text-slate-600 border-b border-slate-200">
                <tr>
                  <th className="text-left px-4 py-2">Registry</th>
                  <th className="text-left px-4 py-2">Endpoint URL</th>
                  <th className="text-left px-4 py-2">Credentials</th>
                  <th className="text-left px-4 py-2">Project Scope</th>
                  {isAdmin && <th className="text-right px-4 py-2">Action</th>}
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {registries.length === 0 ? (
                  <tr><td colSpan={5} className="px-4 py-6 text-center text-slate-400">No private OCI registries registered yet.</td></tr>
                ) : (
                  registries.map((reg) => (
                    <tr key={reg.id}>
                      <td className="px-4 py-2.5 font-semibold text-slate-900">{reg.name}</td>
                      <td className="px-4 py-2.5 font-mono text-cyan-800">{reg.registry_url}</td>
                      <td className="px-4 py-2.5">
                        {reg.has_credentials ? (
                          <span className="px-2 py-0.5 rounded bg-emerald-100 text-emerald-800 font-semibold">
                            Vault Encrypted ({reg.username || 'token'})
                          </span>
                        ) : (
                          <span className="text-slate-400">Anonymous</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5 font-mono text-slate-600">{reg.project_scope || 'Global'}</td>
                      {isAdmin && (
                        <td className="px-4 py-2.5 text-right">
                          <button
                            onClick={async () => {
                              if (window.confirm(`Remove private registry "${reg.name}"?`)) {
                                await api.deleteOCIRegistry(reg.id);
                                loadRegistries();
                              }
                            }}
                            className="text-red-600 hover:text-red-800 p-1 cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </td>
                      )}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* TAB 2: Registry Search + Deploy Wizard */}
      {tab === 'deploy' && (
        <div className="grid grid-cols-1 xl:grid-cols-5 gap-4">
          {/* Left: Docker Hub Search */}
          <div className="xl:col-span-2 bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <h2 className="text-sm font-bold text-slate-900 flex items-center gap-2">
              <Search className="w-4 h-4 text-cyan-600" /> Search Docker Hub
            </h2>
            <form onSubmit={handleSearchHub} className="flex gap-2">
              <input
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                placeholder="e.g. nginx, postgres, uptime-kuma, redis..."
                className="flex-1 px-3 py-1.5 text-sm border border-slate-300 rounded-md"
              />
              <button
                type="submit"
                disabled={searching}
                className="px-3 py-1.5 text-xs font-semibold rounded-md bg-[#12354a] text-white cursor-pointer disabled:opacity-50"
              >
                {searching ? 'Searching...' : 'Search'}
              </button>
            </form>
            <p className="text-[11px] text-slate-500">
              You can also type any exact registry/repository (such as <code>ghcr.io</code>) directly in the wizard on the right.
            </p>

            <div className="divide-y divide-slate-100 max-h-[480px] overflow-y-auto border border-slate-200 rounded-md">
              {searchResults.length === 0 ? (
                <div className="p-6 text-center text-xs text-slate-400">
                  Enter a keyword above to browse Docker Hub images.
                </div>
              ) : (
                searchResults.map((r) => (
                  <button
                    key={r.repository}
                    type="button"
                    onClick={() => handleFetchTags('docker.io', r.repository)}
                    className="w-full text-left p-3 hover:bg-cyan-50/50 transition cursor-pointer"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="font-semibold text-xs text-slate-900">{r.repository}</span>
                      {r.is_official && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded bg-emerald-100 text-emerald-800 font-semibold">
                          Official
                        </span>
                      )}
                    </div>
                    <p className="text-[11px] text-slate-500 line-clamp-2 mt-0.5">{r.description || 'No description'}</p>
                    <div className="text-[10px] text-slate-400 mt-1">
                      ★ {r.star_count.toLocaleString()} · Pulls: {r.pull_count.toLocaleString()}
                    </div>
                  </button>
                ))
              )}
            </div>
          </div>

          {/* Right: Deploy Form with Digest Pinning */}
          <form onSubmit={handleDeploy} className="xl:col-span-3 bg-white border border-slate-200 rounded-lg p-5 space-y-4">
            <h2 className="text-sm font-bold text-slate-900 flex items-center gap-2">
              <Rocket className="w-4 h-4 text-teal-600" /> Deploy OCI Application Container
            </h2>

            {deployMsg && (
              <div
                className={`p-3 rounded text-xs border ${
                  deployMsg.type === 'ok'
                    ? 'bg-emerald-50 border-emerald-200 text-emerald-800'
                    : 'bg-red-50 border-red-200 text-red-800'
                }`}
              >
                {deployMsg.text}
              </div>
            )}

            {/* Step 1: Image & Digest Pinning */}
            <div className="p-3 bg-slate-50 rounded-lg border border-slate-200 space-y-3">
              <div className="text-xs font-bold text-slate-700">1. Image Source & Digest Pinning</div>
              <div className="grid grid-cols-1 md:grid-cols-3 gap-2.5">
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-1">Registry</label>
                  <input
                    value={registry}
                    onChange={(e) => setRegistry(e.target.value)}
                    className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded bg-white"
                  />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-1">Repository</label>
                  <input
                    required
                    value={repository}
                    onChange={(e) => setRepository(e.target.value)}
                    className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded bg-white"
                  />
                </div>
                <div>
                  <label className="block text-[11px] font-semibold text-slate-600 mb-1">Tag</label>
                  <input
                    required
                    list="oci-tag-options"
                    value={tag}
                    onChange={(e) => setTag(e.target.value)}
                    className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded bg-white"
                  />
                  <datalist id="oci-tag-options">
                    {tags.map((t) => (
                      <option key={t.name} value={t.name} />
                    ))}
                  </datalist>
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled={resolving}
                  onClick={handleResolveDigest}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-semibold rounded bg-cyan-700 hover:bg-cyan-800 text-white cursor-pointer disabled:opacity-50"
                >
                  <ShieldCheck className="w-3.5 h-3.5" />
                  {resolving ? 'Resolving...' : 'Resolve & Pin SHA-256 Digest'}
                </button>
                {resolution && (
                  <span
                    className={`text-xs font-semibold px-2 py-1 rounded ${
                      resolution.compatible
                        ? 'bg-emerald-100 text-emerald-800'
                        : 'bg-red-100 text-red-800'
                    }`}
                  >
                    {resolution.compatible
                      ? `Compatible (${resolution.target_os}/${resolution.target_arch}) · ${(resolution.platform_digest || resolution.manifest_digest).slice(0, 26)}…`
                      : resolution.error}
                  </span>
                )}
              </div>
            </div>

            {/* Step 2: Placement & Limits */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Target Host</label>
                <select
                  value={targetHostId}
                  onChange={(e) => setTargetHostId(e.target.value)}
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                >
                  {snapshots.map((s) => (
                    <option key={s.host.id} value={s.host.id}>
                      {s.host.name} ({s.host.environment_tag})
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Instance Name</label>
                <input
                  required
                  value={appName}
                  onChange={(e) => setAppName(e.target.value)}
                  placeholder="my-oci-app"
                  className="w-full px-3 py-1.5 text-sm border border-slate-300 rounded-md"
                />
              </div>
            </div>

            <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Network</label>
                <select
                  value={network}
                  onChange={(e) => setNetwork(e.target.value)}
                  className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                >
                  {(selectedHostSnap?.networks || []).map((n) => (
                    <option key={n.name} value={n.name}>
                      {n.name}
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">vCPU Limit</label>
                <input
                  value={cpuLimit}
                  onChange={(e) => setCpuLimit(e.target.value)}
                  className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">RAM Limit</label>
                <input
                  value={memLimit}
                  onChange={(e) => setMemLimit(e.target.value)}
                  className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                />
              </div>
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">Entrypoint (optional)</label>
                <input
                  value={entrypoint}
                  onChange={(e) => setEntrypoint(e.target.value)}
                  placeholder="Image default"
                  className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded-md"
                />
              </div>
            </div>

            {/* Step 3: Independent Volume & Port Publish */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div className="p-3 bg-slate-50 rounded border border-slate-200 space-y-2">
                <div className="text-xs font-bold text-slate-700">Independent Data Volume</div>
                <input
                  value={volName}
                  onChange={(e) => setVolName(e.target.value)}
                  placeholder="Volume name (e.g. app-data)"
                  className="w-full px-2.5 py-1 text-xs border border-slate-300 rounded bg-white"
                />
                <div className="grid grid-cols-2 gap-2">
                  <input
                    value={volPath}
                    onChange={(e) => setVolPath(e.target.value)}
                    placeholder="/app/data"
                    className="px-2.5 py-1 text-xs font-mono border border-slate-300 rounded bg-white"
                  />
                  <input
                    value={volSize}
                    onChange={(e) => setVolSize(e.target.value)}
                    placeholder="4GiB"
                    className="px-2.5 py-1 text-xs border border-slate-300 rounded bg-white"
                  />
                </div>
              </div>

              <div className="p-3 bg-slate-50 rounded border border-slate-200 space-y-2">
                <div className="text-xs font-bold text-slate-700">Port Publish via Proxy Device</div>
                <input
                  value={listenAddr}
                  onChange={(e) => setListenAddr(e.target.value)}
                  placeholder="Listen IP (default 127.0.0.1)"
                  className="w-full px-2.5 py-1 text-xs font-mono border border-slate-300 rounded bg-white"
                />
                <div className="grid grid-cols-2 gap-2">
                  <input
                    type="number"
                    value={listenPort}
                    onChange={(e) => setListenPort(e.target.value)}
                    placeholder="Host port (18080)"
                    className="px-2.5 py-1 text-xs border border-slate-300 rounded bg-white"
                  />
                  <input
                    type="number"
                    value={targetPort}
                    onChange={(e) => setTargetPort(e.target.value)}
                    placeholder="App port (8080)"
                    className="px-2.5 py-1 text-xs border border-slate-300 rounded bg-white"
                  />
                </div>
              </div>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs font-semibold text-slate-600 mb-1">
                  Environment Variables (KEY=VALUE per line)
                </label>
                <textarea
                  rows={3}
                  value={envText}
                  onChange={(e) => setEnvText(e.target.value)}
                  placeholder="PORT=8080&#10;NODE_ENV=production"
                  className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded-md"
                />
              </div>
              <div className="space-y-2">
                <div>
                  <label className="block text-xs font-semibold text-slate-600 mb-1">
                    HTTP Readiness Probe URL (optional)
                  </label>
                  <input
                    value={probeURL}
                    onChange={(e) => setProbeURL(e.target.value)}
                    placeholder="http://127.0.0.1:18080/health"
                    className="w-full px-2.5 py-1.5 text-xs font-mono border border-slate-300 rounded-md"
                  />
                </div>
                <div>
                  <label className="block text-xs font-semibold text-slate-600 mb-1">Description</label>
                  <input
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="Short purpose note"
                    className="w-full px-2.5 py-1.5 text-xs border border-slate-300 rounded-md"
                  />
                </div>
                <label className="flex items-center gap-2 text-xs font-medium text-slate-700 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={startNow}
                    onChange={(e) => setStartNow(e.target.checked)}
                  />
                  Start container immediately after creation
                </label>
              </div>
            </div>

            {/* Inline Config Files (AP07) */}
            <div className="p-3 bg-slate-50 border border-slate-200 rounded-lg space-y-2">
              <div className="flex items-center justify-between">
                <span className="text-xs font-bold text-slate-700">Inline Config Files (injected before container startup)</span>
                <button
                  type="button"
                  onClick={() => setConfigFiles((prev) => [...prev, { path: '/etc/app/config.yaml', mode: '0644', content: '' }])}
                  className="inline-flex items-center gap-1 px-2 py-0.5 rounded border border-slate-300 bg-white hover:bg-slate-100 text-[11px] font-semibold text-slate-700 cursor-pointer"
                >
                  <Plus className="w-3 h-3" /> Add Config File
                </button>
              </div>
              {configFiles.map((cf, idx) => (
                <div key={idx} className="bg-white border border-slate-200 rounded p-2.5 space-y-1.5">
                  <div className="flex gap-2 items-center">
                    <input
                      value={cf.path}
                      onChange={(e) =>
                        setConfigFiles((prev) => prev.map((x, i) => (i === idx ? { ...x, path: e.target.value } : x)))
                      }
                      placeholder="/etc/nginx/conf.d/default.conf"
                      className="flex-1 px-2 py-1 text-xs font-mono border border-slate-300 rounded"
                    />
                    <input
                      value={cf.mode}
                      onChange={(e) =>
                        setConfigFiles((prev) => prev.map((x, i) => (i === idx ? { ...x, mode: e.target.value } : x)))
                      }
                      placeholder="0644"
                      className="w-16 px-2 py-1 text-xs font-mono border border-slate-300 rounded"
                    />
                    <button
                      type="button"
                      onClick={() => setConfigFiles((prev) => prev.filter((_, i) => i !== idx))}
                      className="text-red-600 p-1 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                  <textarea
                    rows={3}
                    value={cf.content}
                    onChange={(e) =>
                      setConfigFiles((prev) => prev.map((x, i) => (i === idx ? { ...x, content: e.target.value } : x)))
                    }
                    placeholder="File contents..."
                    className="w-full px-2 py-1 text-xs font-mono border border-slate-300 rounded"
                  />
                </div>
              ))}
            </div>

            {canOperate ? (
              <button
                type="submit"
                disabled={deploying || (resolution !== null && !resolution.compatible)}
                className="inline-flex items-center gap-2 px-4 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white cursor-pointer"
              >
                <Rocket className="w-4 h-4" />
                {deploying ? 'Deploying...' : 'Deploy OCI Container'}
              </button>
            ) : (
              <div className="text-xs text-slate-500">Operator or Admin role required to deploy OCI workloads.</div>
            )}
          </form>
        </div>
      )}

      {/* TAB 3: Docker Compose Plan Analyzer (CP01–CP06, CP10) */}
      {tab === 'compose' && (
        <div className="grid grid-cols-1 xl:grid-cols-2 gap-4">
          <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
            <div className="flex items-center justify-between">
              <h2 className="text-sm font-bold text-slate-900 flex items-center gap-2">
                <FileCode2 className="w-4 h-4 text-teal-600" /> Docker Compose YAML Input
              </h2>
              <input
                value={composeName}
                onChange={(e) => setComposeName(e.target.value)}
                placeholder="Plan name"
                className="px-2.5 py-1 text-xs border border-slate-300 rounded-md w-48"
              />
            </div>
            <p className="text-xs text-slate-500">
              Non-destructive analysis: classifies every field as <strong>Pin</strong>, <strong>Translate</strong>,{' '}
              <strong>Confirm</strong>, or <strong>Block</strong> without creating any Incus resources.
            </p>
            <textarea
              rows={14}
              value={composeYAML}
              onChange={(e) => setComposeYAML(e.target.value)}
              className="w-full p-3 text-xs font-mono border border-slate-300 rounded-md bg-slate-50"
            />
            <div className="grid grid-cols-1 md:grid-cols-2 gap-2.5 text-xs">
              <div>
                <label className="block font-semibold text-slate-600 mb-1">.env Variables (optional)</label>
                <textarea
                  rows={3}
                  value={composeDotEnv}
                  onChange={(e) => setComposeDotEnv(e.target.value)}
                  placeholder={"APP_ENV=production\nDB_PASSWORD=secret"}
                  className="w-full p-2 text-xs font-mono border border-slate-300 rounded-md bg-white"
                />
              </div>
              <div>
                <label className="block font-semibold text-slate-600 mb-1">Active Compose Profiles (comma-separated)</label>
                <input
                  value={composeProfiles}
                  onChange={(e) => setComposeProfiles(e.target.value)}
                  placeholder="e.g. prod, monitoring"
                  className="w-full px-2.5 py-2 text-xs font-mono border border-slate-300 rounded-md bg-white"
                />
                <p className="text-[11px] text-slate-500 mt-1">
                  Substitutes <code className="font-mono">{'${VAR:-default}'}</code>, filters <code className="font-mono">profiles:</code>, and resolves inline <code className="font-mono">configs:</code>/<code className="font-mono">secrets:</code>.
                </p>
              </div>
            </div>
            {composeErr && (
              <div className="p-2.5 text-xs bg-red-50 border border-red-200 text-red-700 rounded">{composeErr}</div>
            )}
            <div className="flex gap-2">
              <button
                onClick={() => handleAnalyzeCompose(false)}
                className="px-4 py-2 text-xs font-semibold rounded-md bg-[#12354a] hover:bg-[#0d2738] text-white cursor-pointer"
              >
                Analyze Compose File
              </button>
              <button
                onClick={() => handleAnalyzeCompose(true)}
                className="inline-flex items-center gap-1.5 px-4 py-2 text-xs font-semibold rounded-md bg-[#087363] hover:bg-[#065d51] text-white cursor-pointer"
              >
                <Save className="w-3.5 h-3.5" /> Analyze & Save Plan
              </button>
            </div>
          </div>

          <div className="space-y-4">
            {analysis ? (
              <div className="bg-white border border-slate-200 rounded-lg p-4 space-y-3">
                <div className="flex items-center justify-between">
                  <h3 className="text-sm font-bold text-slate-900">Translation Plan Result</h3>
                  <span
                    className={`px-2.5 py-0.5 text-xs font-bold rounded-full uppercase ${
                      analysis.status === 'ready'
                        ? 'bg-emerald-100 text-emerald-800'
                        : analysis.status === 'needs_confirmation'
                        ? 'bg-amber-100 text-amber-800'
                        : 'bg-red-100 text-red-800'
                    }`}
                  >
                    {analysis.status.replace('_', ' ')}
                  </span>
                </div>

                <div className="grid grid-cols-4 gap-2 text-center text-xs">
                  <div className="p-2 rounded bg-cyan-50 text-cyan-900 font-bold">Pin: {analysis.summary.pin}</div>
                  <div className="p-2 rounded bg-emerald-50 text-emerald-900 font-bold">
                    Translate: {analysis.summary.translate}
                  </div>
                  <div className="p-2 rounded bg-amber-50 text-amber-900 font-bold">
                    Confirm: {analysis.summary.confirm}
                  </div>
                  <div className="p-2 rounded bg-red-50 text-red-900 font-bold">Block: {analysis.summary.block}</div>
                </div>

                <div className="max-h-80 overflow-auto border border-slate-200 rounded">
                  <table className="w-full text-xs">
                    <thead className="bg-slate-50 text-slate-600 sticky top-0">
                      <tr>
                        <th className="text-left px-3 py-1.5">Field Path</th>
                        <th className="text-left px-3 py-1.5">Decision</th>
                        <th className="text-left px-3 py-1.5">Translation / Blocker Reason</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-slate-100">
                      {analysis.findings.map((f, idx) => (
                        <tr key={idx}>
                          <td className="px-3 py-2 font-mono text-[11px] text-slate-800">
                            <div>{f.path}</div>
                            {f.value && <div className="text-slate-400">{f.value}</div>}
                          </td>
                          <td className="px-3 py-2">
                            <span
                              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded font-semibold uppercase text-[10px] ${
                                f.decision === 'block'
                                  ? 'bg-red-100 text-red-800'
                                  : f.decision === 'confirm'
                                  ? 'bg-amber-100 text-amber-800'
                                  : f.decision === 'pin'
                                  ? 'bg-cyan-100 text-cyan-800'
                                  : 'bg-emerald-100 text-emerald-800'
                              }`}
                            >
                              {f.decision === 'block' ? (
                                <XCircle className="w-3 h-3" />
                              ) : f.decision === 'confirm' ? (
                                <AlertTriangle className="w-3 h-3" />
                              ) : (
                                <CheckCircle2 className="w-3 h-3" />
                              )}
                              {f.decision}
                            </span>
                          </td>
                          <td className="px-3 py-2 text-slate-600">{f.reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            ) : (
              <div className="bg-white border border-slate-200 rounded-lg p-8 text-center text-xs text-slate-400">
                Click &ldquo;Analyze Compose File&rdquo; to generate a field-by-field Incus translation plan.
              </div>
            )}

            {/* Saved Plans */}
            {savedPlans.length > 0 && (
              <div className="bg-white border border-slate-200 rounded-lg overflow-hidden">
                <div className="px-4 py-2.5 border-b border-slate-200 text-xs font-bold text-slate-800">
                  Saved Compose Plans ({savedPlans.length})
                </div>
                <div className="divide-y divide-slate-100">
                  {savedPlans.map((p) => (
                    <div key={p.id} className="px-4 py-2.5 flex items-center justify-between text-xs hover:bg-slate-50">
                      <button
                        onClick={() => {
                          setComposeName(p.name);
                          setComposeYAML(p.raw_yaml);
                          setAnalysis(p.analysis);
                        }}
                        className="text-left cursor-pointer"
                      >
                        <div className="font-semibold text-slate-900">{p.name}</div>
                        <div className="text-[11px] text-slate-500">
                          {p.status} · by {p.created_by} · {formatRelativeTime(p.created_at)}
                        </div>
                      </button>
                      {canOperate && (
                        <div className="flex items-center gap-2">
                          <button
                            disabled={p.status === 'blocked'}
                            title={p.status === 'blocked' ? 'Resolve blocking findings first' : 'Execute stack in topological order'}
                            onClick={async () => {
                              if (!window.confirm(`Execute Compose plan "${p.name}" on host ${selectedHostSnap?.host.name}?`)) return;
                              setComposeErr('');
                              try {
                                const res = await api.executeComposePlan(p.id, targetHostId, 'default', network);
                                onRefreshInventory();
                                window.alert(`Deployed ${res.outcomes.length} service(s) successfully.`);
                              } catch (err) {
                                setComposeErr(err instanceof Error ? err.message : 'Execution failed');
                              }
                            }}
                            className="px-2.5 py-1 text-[11px] font-semibold rounded bg-[#087363] hover:bg-[#065d51] disabled:opacity-40 text-white cursor-pointer"
                          >
                            Execute
                          </button>
                          <button
                            onClick={async () => {
                              await api.deleteComposePlan(p.id);
                              loadPlans();
                            }}
                            className="text-red-500 hover:text-red-700 p-1 cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
};
