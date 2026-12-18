import type {
  AlertEvent,
  AlertRule,
  AuditEntry,
  AuthStatus,
  ComposeAnalysisResult,
  ComposePlanRecord,
  HostRecord,
  HostSnapshot,
  IncusImage,
  Instance,
  InstanceCreateSpec,
  MetricPoint,
  MigrationPreflightResult,
  MigrationRequest,
  OCIDigestResolution,
  OCIRevisionRecord,
  OCISearchResult,
  OCITagInfo,
  OIDCConfig,
  ProbeResult,
  RemoteImagePreset,
  ReplicationJob,
  Role,
  SessionInfo,
  Snapshot,
  SystemBackupConfig,
  TagAssignment,
  TagCategory,
  TaskRecord,
  TransportType,
  User,
} from './types';

async function request<T>(url: string, options: RequestInit = {}): Promise<T> {
  const res = await fetch(url, {
    credentials: 'include',
    headers: {
      'Content-Type': 'application/json',
      ...(options.headers || {}),
    },
    ...options,
  });
  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = { error: text };
    }
  }
  if (!res.ok) {
    const msg = (data as { error?: string })?.error || `HTTP ${res.status}`;
    throw new Error(msg);
  }
  return data as T;
}

export const api = {
  authStatus: () => request<AuthStatus>('/api/v1/auth/status'),
  setup: (username: string, display_name: string, password: string) =>
    request<{ user: User }>('/api/v1/auth/setup', {
      method: 'POST',
      body: JSON.stringify({ username, display_name, password }),
    }),
  login: (username: string, password: string) =>
    request<{
      user?: User;
      totp_required?: boolean;
      totp_enrollment_required?: boolean;
      challenge_token?: string;
      secret?: string;
      otpauth_uri?: string;
      recovery_codes?: string[];
    }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  loginTotp: (challenge_token: string, code: string) =>
    request<{ user: User; recovery_codes?: string[] }>('/api/v1/auth/login/totp', {
      method: 'POST',
      body: JSON.stringify({ challenge_token, code }),
    }),
  totpStatus: () =>
    request<{ totp_enabled: boolean; recovery_codes_remaining: number; require_totp_local: boolean; enrolled_at?: string }>(
      '/api/v1/auth/totp/status',
    ),
  totpEnrollStart: () =>
    request<{ challenge_token: string; secret: string; otpauth_uri: string }>('/api/v1/auth/totp/enroll/start', {
      method: 'POST',
    }),
  totpEnrollConfirm: (challenge_token: string, code: string) =>
    request<{ totp_enabled: boolean; recovery_codes: string[] }>('/api/v1/auth/totp/enroll/confirm', {
      method: 'POST',
      body: JSON.stringify({ challenge_token, code }),
    }),
  totpDisable: (payload: { code?: string; password?: string }) =>
    request<{ totp_enabled: boolean }>('/api/v1/auth/totp/disable', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  totpRegenerateRecovery: (code: string) =>
    request<{ recovery_codes: string[] }>('/api/v1/auth/totp/recovery-codes/regenerate', {
      method: 'POST',
      body: JSON.stringify({ code }),
    }),
  getTotpPolicy: () => request<{ require_totp_local: boolean }>('/api/v1/auth/totp/policy'),
  updateTotpPolicy: (require_totp_local: boolean) =>
    request<{ require_totp_local: boolean }>('/api/v1/auth/totp/policy', {
      method: 'PUT',
      body: JSON.stringify({ require_totp_local }),
    }),
  adminResetUserTotp: (userId: number) =>
    request<{ status: string; user_id: number }>(`/api/v1/users/${userId}/totp/reset`, { method: 'POST' }),
  logout: () => request<{ status: string }>('/api/v1/auth/logout', { method: 'POST' }),

  inventory: () => request<{ hosts: HostSnapshot[]; generated_at: string }>('/api/v1/inventory'),
  syncHost: (hostId: string) => request<HostSnapshot>(`/api/v1/hosts/${encodeURIComponent(hostId)}/sync`, { method: 'POST' }),

  probeHost: (payload: {
    name: string;
    transport_type: TransportType;
    endpoint: string;
    ssh_user?: string;
    ssh_host_key_fingerprint?: string;
    tls_cert_fingerprint?: string;
    socket_path?: string;
    credentials?: Record<string, string>;
  }) =>
    request<ProbeResult>('/api/v1/hosts/probe', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  createHost: (payload: {
    name: string;
    location: string;
    environment_tag: string;
    description: string;
    transport_type: TransportType;
    endpoint: string;
    ssh_user?: string;
    ssh_host_key_fingerprint?: string;
    tls_cert_fingerprint?: string;
    socket_path?: string;
    enabled?: boolean;
    credentials?: Record<string, string>;
  }) =>
    request<{ host: HostRecord }>('/api/v1/hosts', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  updateHost: (
    hostId: string,
    payload: {
      name: string;
      location: string;
      environment_tag: string;
      description: string;
      transport_type: TransportType;
      endpoint: string;
      ssh_user?: string;
      ssh_host_key_fingerprint?: string;
      tls_cert_fingerprint?: string;
      socket_path?: string;
      enabled?: boolean;
      credentials?: Record<string, string>;
    }
  ) =>
    request<{ host: HostRecord }>(`/api/v1/hosts/${encodeURIComponent(hostId)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  deleteHost: (hostId: string) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}`, { method: 'DELETE' }),

  getInstance: (hostId: string, name: string, project = 'default') =>
    request<{ instance: Instance }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}?project=${encodeURIComponent(project)}`
    ),

  instanceState: (hostId: string, name: string, project: string, action: string, force = false) =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/state`,
      {
        method: 'POST',
        body: JSON.stringify({ project, action, force, timeout: 30 }),
      }
    ),

  updateInstanceConfig: (
    hostId: string,
    name: string,
    project: string,
    patch: {
      description?: string;
      config?: Record<string, string>;
      unset_keys?: string[];
      root_quota?: string;
      devices?: Record<string, Record<string, string>>;
      remove_devices?: string[];
      etag?: string;
    }
  ) =>
    request<{ instance: Instance; task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/config?project=${encodeURIComponent(project)}`,
      {
        method: 'PUT',
        headers: patch.etag ? { 'If-Match': patch.etag } : {},
        body: JSON.stringify(patch),
      }
    ),

  deleteInstance: (hostId: string, name: string, project = 'default') =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}?project=${encodeURIComponent(project)}`,
      { method: 'DELETE' }
    ),

  hostMetrics: (hostId: string, range: string) =>
    request<{ points: MetricPoint[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/metrics?range=${encodeURIComponent(range)}`
    ),

  instanceMetrics: (hostId: string, name: string, project: string, range: string) =>
    request<{ points: MetricPoint[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/metrics?project=${encodeURIComponent(project)}&range=${encodeURIComponent(range)}`
    ),

  tasks: (limit = 40) => request<{ tasks: TaskRecord[] }>(`/api/v1/tasks?limit=${limit}`),
  users: () => request<{ users: User[] }>('/api/v1/users'),
  createUser: (username: string, display_name: string, password: string, role: Role) =>
    request<{ user: User }>('/api/v1/users', {
      method: 'POST',
      body: JSON.stringify({ username, display_name, password, role }),
    }),
  updateUser: (id: number, display_name: string, role: Role, is_active: boolean, password = '') =>
    request<{ user: User }>(`/api/v1/users/${id}`, {
      method: 'PUT',
      body: JSON.stringify({ display_name, role, is_active, password }),
    }),
  bindUserOIDCSub: (id: number, oidc_sub: string) =>
    request<{ id: number; oidc_sub: string }>(`/api/v1/users/${id}/oidc-sub`, {
      method: 'PUT',
      body: JSON.stringify({ oidc_sub }),
    }),
  sessions: () => request<{ sessions: SessionInfo[] }>('/api/v1/sessions'),
  revokeSession: (id: string) =>
    request<{ status: string }>(`/api/v1/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  audit: (limit = 100) => request<{ entries: AuditEntry[] }>(`/api/v1/audit?limit=${limit}`),

  // Phase 2: OCI Registry, App Deployments & Docker Compose Analysis
  ociSearch: (q: string) =>
    request<{ results: OCISearchResult[] }>(`/api/v1/oci/search?q=${encodeURIComponent(q)}`),
  ociTags: (registry: string, repo: string) =>
    request<{ tags: OCITagInfo[] }>(
      `/api/v1/oci/tags?registry=${encodeURIComponent(registry)}&repo=${encodeURIComponent(repo)}`
    ),
  ociResolve: (registry: string, repository: string, tag: string, target_arch = 'x86_64') =>
    request<OCIDigestResolution>('/api/v1/oci/resolve', {
      method: 'POST',
      body: JSON.stringify({ registry, repository, tag, target_arch }),
    }),
  ociRevisions: () => request<{ revisions: OCIRevisionRecord[] }>('/api/v1/oci/revisions'),
  ociDeploy: (hostId: string, spec: Record<string, unknown>) =>
    request<{ revision_id: string; task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/oci/deploy`,
      {
        method: 'POST',
        body: JSON.stringify(spec),
      }
    ),
  ociProbeRevision: (revId: string) =>
    request<{ revision_id: string; status: string; detail: string; checked_at: string }>(
      `/api/v1/oci/revisions/${encodeURIComponent(revId)}/probe`,
      { method: 'POST' }
    ),
  composeAnalyze: (payload: {
    name?: string;
    host_id?: string;
    project?: string;
    raw_yaml: string;
    dotenv?: string;
    active_profiles?: string[];
    save?: boolean;
  }) =>
    request<{ plan_id: string; analysis: ComposeAnalysisResult }>('/api/v1/compose/analyze', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  composePlans: () => request<{ plans: ComposePlanRecord[] }>('/api/v1/compose/plans'),
  deleteComposePlan: (id: string) =>
    request<{ status: string }>(`/api/v1/compose/plans/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  executeComposePlan: (id: string, host_id: string, project = 'default', network = 'incusbr0') =>
    request<{ status: string; outcomes: Array<{ order: number; service: string; status: string; error?: string }> }>(
      `/api/v1/compose/plans/${encodeURIComponent(id)}/execute`,
      { method: 'POST', body: JSON.stringify({ host_id, project, network }) }
    ),

  // Phase 3: Snapshots & Alerts
  listSnapshots: (hostId: string, name: string, project = 'default') =>
    request<{ snapshots: Snapshot[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshots?project=${encodeURIComponent(project)}`
    ),
  createSnapshot: (hostId: string, name: string, project: string, snapName: string, stateful: boolean, expires_days: number) =>
    request<{ snapshot: string; task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshots?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify({ name: snapName, stateful, expires_days }) }
    ),
  restoreSnapshot: (hostId: string, name: string, project: string, snap: string, stateful = false) =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshots/${encodeURIComponent(snap)}/restore?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify({ stateful }) }
    ),
  deleteSnapshot: (hostId: string, name: string, project: string, snap: string) =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshots/${encodeURIComponent(snap)}?project=${encodeURIComponent(project)}`,
      { method: 'DELETE' }
    ),

  alertRules: () => request<{ rules: AlertRule[] }>('/api/v1/alerts/rules'),
  createAlertRule: (rule: Partial<AlertRule>) =>
    request<{ rule: AlertRule }>('/api/v1/alerts/rules', { method: 'POST', body: JSON.stringify(rule) }),
  deleteAlertRule: (id: string) =>
    request<{ status: string }>(`/api/v1/alerts/rules/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  alertEvents: () => request<{ events: AlertEvent[] }>('/api/v1/alerts/events'),
  ackAlertEvent: (id: string) =>
    request<{ status: string }>(`/api/v1/alerts/events/${encodeURIComponent(id)}/ack`, { method: 'POST' }),

  // vMotion / Workload Migration
  migrationPreflight: (req: MigrationRequest) =>
    request<MigrationPreflightResult>('/api/v1/migrations/preflight', {
      method: 'POST',
      body: JSON.stringify(req),
    }),
  migrationExecute: (req: MigrationRequest) =>
    request<{ task: TaskRecord; preflight: MigrationPreflightResult }>('/api/v1/migrations/execute', {
      method: 'POST',
      body: JSON.stringify(req),
    }),

  // Phase 4: VM/LXC Provisioning, Images, Storage Volumes, Console Log, Replication & OIDC
  listImages: (hostId: string, project = 'default') =>
    request<{ images: IncusImage[]; remote_presets: RemoteImagePreset[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/images?project=${encodeURIComponent(project)}`
    ),
  deleteImage: (hostId: string, fingerprint: string, project = 'default') =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/images/${encodeURIComponent(fingerprint)}?project=${encodeURIComponent(project)}`,
      { method: 'DELETE' }
    ),
  createInstance: (hostId: string, spec: InstanceCreateSpec) =>
    request<{ task: TaskRecord }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances`, {
      method: 'POST',
      body: JSON.stringify(spec),
    }),
  createStorageVolume: (
    hostId: string,
    pool: string,
    payload: { name: string; content_type: string; size?: string; description?: string }
  ) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/volumes`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  deleteStorageVolume: (hostId: string, pool: string, volType: string, name: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/volumes/${encodeURIComponent(volType)}/${encodeURIComponent(name)}`,
      { method: 'DELETE' }
    ),
  getConsoleLog: (hostId: string, name: string, project = 'default') =>
    request<{ log: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/console/log?project=${encodeURIComponent(project)}`
    ),
  listReplicationJobs: () => request<{ jobs: ReplicationJob[] }>('/api/v1/replication/jobs'),
  createReplicationJob: (job: Partial<ReplicationJob>) =>
    request<{ job: ReplicationJob }>('/api/v1/replication/jobs', {
      method: 'POST',
      body: JSON.stringify(job),
    }),
  deleteReplicationJob: (id: string) =>
    request<{ status: string }>(`/api/v1/replication/jobs/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runReplicationJob: (id: string) =>
    request<{ task: TaskRecord }>(`/api/v1/replication/jobs/${encodeURIComponent(id)}/run`, { method: 'POST' }),
  getOIDCConfig: () => request<{ oidc: OIDCConfig }>('/api/v1/auth/oidc/config'),
  updateOIDCConfig: (payload: Partial<OIDCConfig> & { client_secret?: string }) =>
    request<{ oidc: OIDCConfig }>('/api/v1/auth/oidc/config', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  // Phase 5: P1 Pilot Completion (Rename, Task Cancel, Profile Impact, Self-Backup)
  renameInstance: (hostId: string, name: string, project: string, new_name: string) =>
    request<{ status: string; new_name: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/rename?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify({ new_name }) }
    ),
  cancelTask: (taskId: string) =>
    request<{ status: string }>(`/api/v1/tasks/${encodeURIComponent(taskId)}/cancel`, { method: 'POST' }),
  profileImpact: (hostId: string, profileName: string, config_key = '') =>
    request<{
      profile: string;
      affected_count: number;
      affected: Array<{
        instance_name: string;
        project: string;
        status: string;
        profile_order: string;
        local_override: boolean;
        effective_value: string;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/profiles/${encodeURIComponent(profileName)}/impact`, {
      method: 'POST',
      body: JSON.stringify({ config_key }),
    }),
  getSystemBackupConfig: () => request<{ config: SystemBackupConfig }>('/api/v1/system/backup/config'),
  saveSystemBackupConfig: (payload: Partial<SystemBackupConfig> & { secret?: string }) =>
    request<{ config: SystemBackupConfig }>('/api/v1/system/backup/config', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  runSystemBackupNow: () =>
    request<{ destination: string; size_bytes: number; config: SystemBackupConfig }>('/api/v1/system/backup/run', {
      method: 'POST',
    }),

  // Phase 6: Tags, Projects/Quotas, Templates, Guest Files & Bulk Actions
  listTagCategories: () => request<{ categories: TagCategory[] }>('/api/v1/tags/categories'),
  createTagCategory: (payload: { name: string; description?: string; cardinality: 'single' | 'multi' }) =>
    request<{ id: string }>('/api/v1/tags/categories', { method: 'POST', body: JSON.stringify(payload) }),
  deleteTagCategory: (id: string) =>
    request<{ status: string }>(`/api/v1/tags/categories/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  createTag: (payload: { category_id: string; name: string; color: string }) =>
    request<{ id: string }>('/api/v1/tags', { method: 'POST', body: JSON.stringify(payload) }),
  deleteTag: (id: string) =>
    request<{ status: string }>(`/api/v1/tags/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  listTagAssignments: (object_type?: string, object_id?: string) => {
    const qs = new URLSearchParams();
    if (object_type) qs.set('object_type', object_type);
    if (object_id) qs.set('object_id', object_id);
    return request<{ assignments: TagAssignment[] }>(`/api/v1/tags/assignments?${qs.toString()}`);
  },
  assignTag: (tag_id: string, object_type: string, object_id: string) =>
    request<{ status: string }>('/api/v1/tags/assign', {
      method: 'POST',
      body: JSON.stringify({ tag_id, object_type, object_id }),
    }),
  unassignTag: (tag_id: string, object_type: string, object_id: string) =>
    request<{ status: string }>('/api/v1/tags/assign', {
      method: 'DELETE',
      body: JSON.stringify({ tag_id, object_type, object_id }),
    }),
  createProject: (hostId: string, payload: { name: string; description?: string; config?: Record<string, string> }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/projects`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteProject: (hostId: string, name: string) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/projects/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),
  publishInstanceTemplate: (
    hostId: string,
    name: string,
    project: string,
    payload: { alias: string; description?: string; public?: boolean }
  ) =>
    request<{ task: TaskRecord; alias: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/publish?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  readInstanceFile: (hostId: string, name: string, project: string, path: string) =>
    request<{ type: 'directory' | 'file'; path: string; entries?: string[]; content?: string; size?: number }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/files?project=${encodeURIComponent(project)}&path=${encodeURIComponent(path)}`
    ),
  writeInstanceFile: async (hostId: string, name: string, project: string, path: string, content: string) => {
    const res = await fetch(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/files?project=${encodeURIComponent(project)}&path=${encodeURIComponent(path)}`,
      { method: 'POST', credentials: 'include', body: content }
    );
    if (!res.ok) throw new Error(await res.text());
    return res.json();
  },
  bulkInstanceAction: (hostId: string, payload: { project?: string; action: string; instances: string[] }) =>
    request<{ results: Array<{ instance: string; status: string; error?: string; task_id?: string }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/bulk`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  effectivePermissions: () => request<{ permissions: Record<string, boolean> }>('/api/v1/auth/effective-permissions'),

  // Phase 7: Storage Pools, Volume Resize, Networks/Leases/Forwards/ACLs & Cluster Maintenance
  createStoragePool: (hostId: string, payload: { name: string; driver: string; description?: string; config?: Record<string, string> }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  resizeStorageVolume: (hostId: string, pool: string, volType: string, name: string, size: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/volumes/${encodeURIComponent(volType)}/${encodeURIComponent(name)}/resize`,
      { method: 'PUT', body: JSON.stringify({ size }) }
    ),
  createNetwork: (hostId: string, payload: { name: string; type: string; description?: string; config?: Record<string, string> }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteNetwork: (hostId: string, name: string) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),
  listNetworkLeases: (hostId: string, network: string) =>
    request<{ leases: Array<{ hostname: string; hwaddr: string; address: string; type: string }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/leases`
    ),
  listNetworkForwards: (hostId: string, network: string) =>
    request<{
      forwards: Array<{
        listen_address: string;
        description: string;
        ports: Array<{ protocol: string; listen_port: string; target_port: string; target_address: string }>;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/forwards`),
  listNetworkACLs: (hostId: string) =>
    request<{ acls: Array<{ name: string; description: string; used_by?: string[] }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/network-acls`
    ),
  createNetworkACL: (hostId: string, payload: { name: string; description?: string }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/network-acls`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteNetworkACL: (hostId: string, name: string) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/network-acls/${encodeURIComponent(name)}`, {
      method: 'DELETE',
    }),
  createClusterJoinToken: (hostId: string, member_name: string) =>
    request<{ token: string; member_name: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/join-token`, {
      method: 'POST',
      body: JSON.stringify({ member_name }),
    }),
  setClusterMemberState: (hostId: string, member: string, action: 'evacuate' | 'restore') =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/members/${encodeURIComponent(member)}/state`,
      { method: 'POST', body: JSON.stringify({ action }) }
    ),

  // Phase 8: OCI Private Registries (Vault), Rollback & In-Place Upgrade
  listOCIRegistries: () =>
    request<{
      registries: Array<{
        id: string;
        name: string;
        registry_url: string;
        username: string;
        has_credentials: boolean;
        project_scope: string;
      }>;
    }>('/api/v1/oci/registries'),
  createOCIRegistry: (payload: {
    name: string;
    registry_url: string;
    username?: string;
    password?: string;
    project_scope?: string;
  }) => request<{ id: string }>('/api/v1/oci/registries', { method: 'POST', body: JSON.stringify(payload) }),
  deleteOCIRegistry: (id: string) =>
    request<{ status: string }>(`/api/v1/oci/registries/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  rollbackOCIRevision: (revId: string, payload?: { new_tag?: string; new_manifest_digest?: string }) =>
    request<{ task: TaskRecord; action: string }>(`/api/v1/oci/revisions/${encodeURIComponent(revId)}/rollback`, {
      method: 'POST',
      body: JSON.stringify(payload || {}),
    }),

  // Phase 9: DRS Placement, Capacity Report, Appliance Health, IaC Export, SMTP & vApps
  capacityReport: () =>
    request<{
      generated_at: string;
      hosts: Array<{
        host_id: string;
        host_name: string;
        status: string;
        score: number;
        recommended: boolean;
        cpu_usage_pct: number | null;
        mem_free_bytes: number;
        mem_total_bytes: number;
        storage_free_bytes: number;
        storage_total_bytes: number;
        workload_count: number;
        note: string;
        avg_cpu_pct_7d: number | null;
        peak_cpu_pct_7d: number | null;
        days_to_90pct_disk: number | null;
      }>;
    }>('/api/v1/ops/capacity-report'),
  applianceHealth: () =>
    request<{
      status: string;
      started_at: string;
      uptime_seconds: number;
      go_version: string;
      goroutines: number;
      heap_alloc_bytes: number;
      db_size_bytes: number;
      hosts_count: number;
      host_metric_samples: number;
      inst_metric_samples: number;
      tasks_count: number;
      audit_entries_count: number;
    }>('/api/v1/ops/appliance-health'),
  exportInstanceIaC: (hostId: string, name: string, project = 'default') =>
    request<{ hcl: string; cli: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/iac?project=${encodeURIComponent(project)}`
    ),
  getSMTPConfig: () =>
    request<{
      smtp: {
        enabled: boolean;
        host: string;
        port: number;
        username: string;
        has_password: boolean;
        from_address: string;
        to_addresses: string;
        use_tls: boolean;
      };
    }>('/api/v1/settings/smtp'),
  saveSMTPConfig: (payload: Record<string, unknown>) =>
    request<{ smtp: Record<string, unknown> }>('/api/v1/settings/smtp', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  testSMTP: () => request<{ status: string; to: string }>('/api/v1/settings/smtp/test', { method: 'POST' }),
  listVApps: () =>
    request<{
      vapps: Array<{
        id: string;
        name: string;
        description: string;
        steps: Array<{ host_id: string; project: string; instance_name: string; delay_sec: number }>;
      }>;
    }>('/api/v1/vapps'),
  createVApp: (payload: {
    name: string;
    description: string;
    steps: Array<{ host_id: string; project: string; instance_name: string; delay_sec: number }>;
  }) => request<{ id: string }>('/api/v1/vapps', { method: 'POST', body: JSON.stringify(payload) }),
  deleteVApp: (id: string) => request<{ status: string }>(`/api/v1/vapps/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runVAppAction: (id: string, action: 'start' | 'stop') =>
    request<{ task: TaskRecord }>(`/api/v1/vapps/${encodeURIComponent(id)}/${action}`, { method: 'POST' }),

  // Phase 10: Optional Enterprise Integration Adapters
  listIntegrations: () =>
    request<{
      integrations: Array<{
        id: string;
        kind: 'redfish' | 'kubernetes' | 'truenas' | 'linstor' | 'ceph';
        name: string;
        endpoint_url: string;
        host_id?: string;
        username?: string;
        has_secret: boolean;
        tls_skip_verify: boolean;
        enabled: boolean;
      }>;
    }>('/api/v1/integrations'),
  createIntegration: (payload: {
    kind: 'redfish' | 'kubernetes' | 'truenas' | 'linstor' | 'ceph';
    name: string;
    endpoint_url: string;
    host_id?: string;
    username?: string;
    secret?: string;
    ca_cert_pem?: string;
    tls_skip_verify?: boolean;
  }) => request<{ id: string }>('/api/v1/integrations', { method: 'POST', body: JSON.stringify(payload) }),
  deleteIntegration: (id: string) =>
    request<{ status: string }>(`/api/v1/integrations/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  queryIntegration: (id: string) =>
    request<{ kind: string; name: string; queried_at: string; telemetry: Record<string, unknown> }>(
      `/api/v1/integrations/${encodeURIComponent(id)}/query`
    ),

  // Phase 11 & 12: Hardware Passthrough, OCI Scaling/Rolling Updates, Drift, Self-Service Catalog & API Explorer
  hostHardwareDevices: (hostId: string) =>
    request<{ resources: Record<string, unknown>; pci_owner: Record<string, string> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/hardware-devices`
    ),
  listOCIAppGroups: () =>
    request<{
      groups: Array<{
        id: string;
        name: string;
        host_id: string;
        project: string;
        registry: string;
        repository: string;
        tag: string;
        replicas: number;
        network: string;
        cpu_limit: string;
        memory_limit: string;
      }>;
    }>('/api/v1/oci/groups'),
  createOCIAppGroup: (payload: Record<string, unknown>) =>
    request<{ group: Record<string, unknown> }>('/api/v1/oci/groups', { method: 'POST', body: JSON.stringify(payload) }),
  deleteOCIAppGroup: (id: string) =>
    request<{ status: string }>(`/api/v1/oci/groups/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  scaleOCIAppGroup: (id: string, replicas: number) =>
    request<{ task: TaskRecord }>(`/api/v1/oci/groups/${encodeURIComponent(id)}/scale`, {
      method: 'POST',
      body: JSON.stringify({ replicas }),
    }),
  rollingUpdateOCIAppGroup: (id: string, tag: string) =>
    request<{ task: TaskRecord }>(`/api/v1/oci/groups/${encodeURIComponent(id)}/rolling-update`, {
      method: 'POST',
      body: JSON.stringify({ tag }),
    }),
  complianceDrift: () =>
    request<{
      baseline_incus_version: string;
      hosts: Array<{
        host_id: string;
        host_name: string;
        incus_version: string;
        kernel_version: string;
        os_name: string;
        compliant: boolean;
        findings: Array<{ severity: string; code: string; message: string }>;
      }>;
    }>('/api/v1/ops/compliance-drift'),
  selfServiceCatalog: () =>
    request<{
      blueprints: Array<{
        id: string;
        name: string;
        category: string;
        kind: 'container' | 'virtual-machine' | 'oci';
        source_type?: string;
        alias?: string;
        registry?: string;
        repository?: string;
        tag?: string;
        cpu: string;
        memory: string;
        disk?: string;
        description: string;
      }>;
    }>('/api/v1/catalog/blueprints'),
  apiExplorerSpec: () =>
    request<{ current_role: string; endpoints: Array<{ method: string; path: string; role: string; summary: string }> }>(
      '/api/v1/ops/api-explorer'
    ),

  // Phase 13: ISO Upload (VM02), Incus S3 Storage Buckets (ST10), OVN Peers/LBs & BGP (SD04, SD06, SD07)
  uploadISOVolume: async (hostId: string, pool: string, name: string, file: File) => {
    const fd = new FormData();
    fd.append('name', name);
    fd.append('file', file);
    const res = await fetch(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/isos?name=${encodeURIComponent(name)}`,
      { method: 'POST', credentials: 'include', body: fd }
    );
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `Upload failed (${res.status})`);
    return data as { status: string; pool: string; name: string };
  },
  listStorageBuckets: (hostId: string, pool: string) =>
    request<{ buckets: Array<{ name: string; description?: string; size?: string; s3_url?: string; config?: Record<string, string> }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets`
    ),
  createStorageBucket: (hostId: string, pool: string, payload: { name: string; size?: string; description?: string }) =>
    request<{ bucket: { name: string; s3_url?: string } }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  deleteStorageBucket: (hostId: string, pool: string, bucket: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets/${encodeURIComponent(bucket)}`,
      { method: 'DELETE' }
    ),
  listStorageBucketKeys: (hostId: string, pool: string, bucket: string) =>
    request<{ keys: Array<{ name: string; role: string; description?: string; 'access-key'?: string; 'secret-key'?: string }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets/${encodeURIComponent(bucket)}/keys`
    ),
  createStorageBucketKey: (hostId: string, pool: string, bucket: string, payload: { name: string; role: 'admin' | 'read-only'; description?: string }) =>
    request<{ key: { name: string; role: string; 'access-key'?: string; 'secret-key'?: string } }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets/${encodeURIComponent(bucket)}/keys`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  deleteStorageBucketKey: (hostId: string, pool: string, bucket: string, keyName: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/buckets/${encodeURIComponent(bucket)}/keys/${encodeURIComponent(keyName)}`,
      { method: 'DELETE' }
    ),
  listNetworkPeers: (hostId: string, network: string) =>
    request<{ peers: Array<{ name: string; description?: string; target_project?: string; target_network?: string; status?: string }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/peers`
    ),
  createNetworkPeer: (hostId: string, network: string, payload: { name: string; target_project?: string; target_network: string; description?: string }) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/peers`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  deleteNetworkPeer: (hostId: string, network: string, peer: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/peers/${encodeURIComponent(peer)}`,
      { method: 'DELETE' }
    ),
  listNetworkLoadBalancers: (hostId: string, network: string) =>
    request<{
      load_balancers: Array<{
        listen_address: string;
        description?: string;
        backends?: Array<{ name: string; target_address: string; target_port?: string }>;
        ports?: Array<{ protocol: string; listen_port: string; target_backend: string[] }>;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/load-balancers`),
  createNetworkLoadBalancer: (
    hostId: string,
    network: string,
    payload: {
      listen_address: string;
      description?: string;
      backends: Array<{ name: string; target_address: string; target_port?: string }>;
      ports: Array<{ protocol: string; listen_port: string; target_backend: string[] }>;
    }
  ) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/load-balancers`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  deleteNetworkLoadBalancer: (hostId: string, network: string, listenAddr: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/load-balancers/${encodeURIComponent(listenAddr)}`,
      { method: 'DELETE' }
    ),
  patchHostBGP: (hostId: string, payload: { bgp_address?: string; bgp_asn?: string; bgp_routerid?: string }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/bgp`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  patchNetworkBGP: (hostId: string, network: string, payload: { peer_name: string; peer_address?: string; peer_asn?: string; remove?: boolean }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/networks/${encodeURIComponent(network)}/bgp`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  createVGASession: (hostId: string, name: string, project = 'default') =>
    request<{ operation_id: string; secret_io: string; secret_control: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/console/vga-session?project=${encodeURIComponent(project)}`,
      { method: 'POST' }
    ),
  importCapabilities: (hostId: string) =>
    request<{ qemu_img_available: boolean; supported_formats: string[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/import/capabilities`
    ),
  importVM: async (
    hostId: string,
    file: File,
    opts: {
      project?: string;
      name?: string;
      pool?: string;
      network?: string;
      cpu?: string;
      memory?: string;
      secure_boot?: boolean;
      start_now?: boolean;
      image_only?: boolean;
    }
  ) => {
    const fd = new FormData();
    if (opts.project) fd.append('project', opts.project);
    if (opts.name) fd.append('name', opts.name);
    if (opts.pool) fd.append('pool', opts.pool);
    if (opts.network) fd.append('network', opts.network);
    if (opts.cpu) fd.append('cpu', opts.cpu);
    if (opts.memory) fd.append('memory', opts.memory);
    fd.append('secure_boot', opts.secure_boot ? 'true' : 'false');
    fd.append('start_now', opts.start_now ? 'true' : 'false');
    fd.append('image_only', opts.image_only ? 'true' : 'false');
    fd.append('file', file);
    const res = await fetch(`/api/v1/hosts/${encodeURIComponent(hostId)}/import/vm`, {
      method: 'POST',
      credentials: 'include',
      body: fd,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `VM import failed (${res.status})`);
    return data as { task: TaskRecord; name: string };
  },

  // Phase 15: Scoped RBAC Grants, Volume Copy, Cluster Groups, Cert Expiry, Datastoreclusters, Guest Updates/Scripts, Image Distribute, Settings & Update Planner
  listUserGrants: () =>
    request<{ grants: Array<{ id: number; user_id: number; username: string; host_id: string; project: string; role: Role; created_at: string }> }>(
      '/api/v1/rbac/grants'
    ),
  createUserGrant: (payload: { user_id: number; host_id: string; project: string; role: Role }) =>
    request<{ status: string }>('/api/v1/rbac/grants', { method: 'POST', body: JSON.stringify(payload) }),
  deleteUserGrant: (id: number) =>
    request<{ status: string }>(`/api/v1/rbac/grants/${id}`, { method: 'DELETE' }),
  copyStorageVolume: (hostId: string, pool: string, name: string, payload: { target_pool: string; target_name: string; volume_only?: boolean }) =>
    request<{ status: string; target_pool: string; target_name: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/storage-pools/${encodeURIComponent(pool)}/volumes/custom/${encodeURIComponent(name)}/copy`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  listClusterGroups: (hostId: string) =>
    request<{ groups: Array<{ name: string; description?: string; members: string[] }> }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/groups`
    ),
  createClusterGroup: (hostId: string, payload: { name: string; description?: string; members: string[] }) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/groups`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteClusterGroup: (hostId: string, group: string) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/groups/${encodeURIComponent(group)}`, {
      method: 'DELETE',
    }),
  patchClusterFailureDomain: (hostId: string, member: string, failure_domain: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/members/${encodeURIComponent(member)}/failure-domain`,
      { method: 'PATCH', body: JSON.stringify({ failure_domain }) }
    ),
  deleteClusterMember: (hostId: string, member: string, force = false) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/members/${encodeURIComponent(member)}?force=${force ? 'true' : 'false'}`,
      { method: 'DELETE' }
    ),
  listHostCertificates: (hostId: string) =>
    request<{
      certificates: Array<{
        fingerprint: string;
        name: string;
        type: string;
        restricted: boolean;
        projects: string[];
        subject: string;
        not_after: string;
        days_remaining: number;
        expiring_soon: boolean;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/certificates`),
  listStoragePoolGroups: () =>
    request<{
      groups: Array<{
        id: string;
        name: string;
        description: string;
        required_driver: string;
        min_free_pct: number;
        members: Array<{ host_id: string; pool_name: string }>;
        total_bytes: number;
        used_bytes: number;
        compliant: boolean;
        violations: string[];
      }>;
    }>('/api/v1/storage/pool-groups'),
  createStoragePoolGroup: (payload: {
    name: string;
    description?: string;
    required_driver?: string;
    min_free_pct?: number;
    members: Array<{ host_id: string; pool_name: string }>;
  }) => request<{ id: string }>('/api/v1/storage/pool-groups', { method: 'POST', body: JSON.stringify(payload) }),
  deleteStoragePoolGroup: (id: string) =>
    request<{ status: string }>(`/api/v1/storage/pool-groups/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  guestUpdates: (hostId: string, name: string, project: string, action: 'check' | 'upgrade') =>
    request<{ return_code: number; stdout: string; stderr: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/guest-updates?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify({ action }) }
    ),
  listGuestScripts: () =>
    request<{ scripts: Array<{ id: string; name: string; description: string; interpreter: string; body: string; created_at: string }> }>(
      '/api/v1/guest-scripts'
    ),
  createGuestScript: (payload: { name: string; description?: string; interpreter?: string; body: string }) =>
    request<{ script: { id: string; name: string } }>('/api/v1/guest-scripts', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteGuestScript: (id: string) =>
    request<{ status: string }>(`/api/v1/guest-scripts/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  runGuestScript: (hostId: string, name: string, project: string, scriptId: string) =>
    request<{ return_code: number; stdout: string; stderr: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/run-script/${encodeURIComponent(scriptId)}?project=${encodeURIComponent(project)}`,
      { method: 'POST' }
    ),
  distributeImage: (hostId: string, fingerprint: string, payload: { project?: string; alias?: string; target_host_ids: string[] }) =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/images/${encodeURIComponent(fingerprint)}/distribute`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  getAppSettings: () => request<{ settings: Record<string, string> }>('/api/v1/ops/settings'),
  saveAppSettings: (settings: Record<string, string>) =>
    request<{ status: string }>('/api/v1/ops/settings', { method: 'PUT', body: JSON.stringify({ settings }) }),
  updatePlannerCheck: () =>
    request<{
      current_version: string;
      latest_version: string;
      update_available: boolean;
      release_url?: string;
      published_at?: string;
      notes?: string;
      error?: string;
    }>('/api/v1/ops/update-check'),
  exportConfigBundle: () => request<Record<string, unknown>>('/api/v1/ops/config-bundle'),
  patchHostTrafficClasses: (
    hostId: string,
    payload: {
      core_https_address?: string;
      core_metrics_address?: string;
      core_storage_buckets_address?: string;
      core_bgp_address?: string;
      core_dns_address?: string;
    }
  ) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/traffic-classes`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  // Phase 16: P3 Group 1 (API Tokens, Webhooks, Tag Sync, Governance Policies, Affinity, Forecast, Showback, Leases, DR Runbooks, OCI Self-Heal/HPA, Redfish Power)
  listAPITokens: () =>
    request<{
      tokens: Array<{
        id: string;
        user_id: string;
        username: string;
        name: string;
        role: 'admin' | 'operator' | 'viewer';
        prefix: string;
        last_used_at?: string;
        expires_at?: string;
        created_at: string;
      }>;
    }>('/api/v1/auth/tokens'),
  createAPIToken: (payload: { name: string; role: 'admin' | 'operator' | 'viewer'; expires_in_days?: number }) =>
    request<{ token: string; info: { id: string; name: string; prefix: string; role: string } }>('/api/v1/auth/tokens', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  revokeAPIToken: (id: string) =>
    request<{ status: string }>(`/api/v1/auth/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  listWebhooks: () =>
    request<{
      webhooks: Array<{
        id: string;
        name: string;
        url: string;
        events: string;
        has_secret: boolean;
        enabled: boolean;
        last_status: string;
        last_fired_at?: string;
      }>;
    }>('/api/v1/webhooks'),
  createWebhook: (payload: { name: string; url: string; events?: string; secret?: string }) =>
    request<{ id: string }>('/api/v1/webhooks', { method: 'POST', body: JSON.stringify(payload) }),
  deleteWebhook: (id: string) =>
    request<{ status: string }>(`/api/v1/webhooks/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testWebhook: (id: string) =>
    request<{ status: string; code: number }>(`/api/v1/webhooks/${encodeURIComponent(id)}/test`, { method: 'POST' }),

  syncTagsToHosts: () =>
    request<{ synced: number; errors?: string[] }>('/api/v1/tags/sync', { method: 'POST' }),

  getGovernancePolicies: () =>
    request<{
      policies: {
        block_latest_tag: boolean;
        allowed_registries: string[];
        denied_images: string[];
        naming_regex: string;
      };
    }>('/api/v1/policies/governance'),
  saveGovernancePolicies: (payload: {
    block_latest_tag: boolean;
    allowed_registries: string[];
    denied_images: string[];
    naming_regex: string;
  }) =>
    request<{ policies: unknown }>('/api/v1/policies/governance', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  listAffinityRules: () =>
    request<{
      rules: Array<{
        id: string;
        name: string;
        rule_type: 'host_affinity' | 'anti_affinity';
        host_id: string;
        instances: string[];
        enabled: boolean;
        compliant: boolean;
        violations: string[];
      }>;
    }>('/api/v1/ops/affinity-rules'),
  createAffinityRule: (payload: {
    name: string;
    rule_type: 'host_affinity' | 'anti_affinity';
    host_id?: string;
    instances: string[];
  }) =>
    request<{ id: string }>('/api/v1/ops/affinity-rules', { method: 'POST', body: JSON.stringify(payload) }),
  deleteAffinityRule: (id: string) =>
    request<{ status: string }>(`/api/v1/ops/affinity-rules/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  capacityForecast: () =>
    request<{
      forecasts: Array<{
        host_id: string;
        host_name: string;
        current_mem_pct: number;
        mem_daily_growth_pct: number;
        mem_days_until_full: number | null;
        samples_analyzed: number;
      }>;
    }>('/api/v1/ops/capacity-forecast'),

  showbackReport: (rates?: { rate_cpu?: number; rate_ram?: number; rate_disk?: number }) => {
    const qs = new URLSearchParams();
    if (rates?.rate_cpu !== undefined) qs.set('rate_cpu', String(rates.rate_cpu));
    if (rates?.rate_ram !== undefined) qs.set('rate_ram', String(rates.rate_ram));
    if (rates?.rate_disk !== undefined) qs.set('rate_disk', String(rates.rate_disk));
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return request<{
      currency: string;
      rates: { cpu: number; ram_gib: number; disk_gib: number };
      total_cost: number;
      workloads: Array<{
        host_name: string;
        project: string;
        instance_name: string;
        vcpus: number;
        ram_gib: number;
        disk_gib: number;
        monthly_cost: number;
      }>;
    }>(`/api/v1/ops/showback${suffix}`);
  },

  listWorkloadLeases: () =>
    request<{
      leases: Array<{
        id: string;
        host_id: string;
        project: string;
        instance_name: string;
        owner: string;
        expires_at: string;
        action_on_expiry: 'stop' | 'notify';
        status: string;
      }>;
    }>('/api/v1/ops/leases'),
  createWorkloadLease: (payload: {
    host_id: string;
    project?: string;
    instance_name: string;
    duration_days: number;
    action_on_expiry: 'stop' | 'notify';
  }) =>
    request<{ id: string; expires_at: string }>('/api/v1/ops/leases', { method: 'POST', body: JSON.stringify(payload) }),
  deleteWorkloadLease: (id: string) =>
    request<{ status: string }>(`/api/v1/ops/leases/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  enforceExpiredLeases: () =>
    request<{ enforced: number }>('/api/v1/ops/leases/enforce', { method: 'POST' }),

  listDRRunbooks: () =>
    request<{
      runbooks: Array<{
        id: string;
        name: string;
        description: string;
        target_host_id: string;
        steps: Array<{ project: string; instance_name: string; delay_sec: number }>;
        last_run_at?: string;
        last_status: string;
      }>;
    }>('/api/v1/dr/runbooks'),
  createDRRunbook: (payload: {
    name: string;
    description?: string;
    target_host_id: string;
    steps: Array<{ project: string; instance_name: string; delay_sec: number }>;
  }) =>
    request<{ id: string }>('/api/v1/dr/runbooks', { method: 'POST', body: JSON.stringify(payload) }),
  deleteDRRunbook: (id: string) =>
    request<{ status: string }>(`/api/v1/dr/runbooks/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  executeDRRunbook: (id: string) =>
    request<{ task: TaskRecord }>(`/api/v1/dr/runbooks/${encodeURIComponent(id)}/execute`, { method: 'POST' }),

  reconcileOCIAppGroup: (
    id: string,
    payload: { auto_heal: boolean; min_replicas: number; max_replicas: number; target_mem_pct: number }
  ) =>
    request<{
      healed: number;
      running_replicas: number;
      avg_mem_pct: number;
      current_replicas: number;
      recommended_replicas: number;
    }>(`/api/v1/oci/groups/${encodeURIComponent(id)}/reconcile`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  redfishPowerAction: (id: string, resetType: 'On' | 'GracefulShutdown' | 'GracefulRestart' | 'ForceRestart' | 'ForceOff') =>
    request<{ status: string; reset_type: string }>(`/api/v1/integrations/${encodeURIComponent(id)}/redfish/power`, {
      method: 'POST',
      body: JSON.stringify({ reset_type: resetType }),
    }),

  // Phase 17: Host OS Config, Host Services & Firewall, Fleet Policies, Redfish Boot/Firmware/Power History, Dqlite Quorum Recovery, PCI Hardware Profiles
  getHostOSConfig: (hostId: string) =>
    request<{
      hostname: string;
      timezone: string;
      ntp_enabled: boolean;
      ntp_synced: boolean;
      dns_servers: string[];
      sysctls: Record<string, string>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/os-config`),
  patchHostOSConfig: (
    hostId: string,
    payload: { hostname?: string; timezone?: string; ntp_enabled?: boolean; sysctls?: Record<string, string> }
  ) =>
    request<{ status: string; output?: string; error?: string; manual_command?: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/os-config`,
      { method: 'PATCH', body: JSON.stringify(payload) }
    ),
  listHostServices: (hostId: string) =>
    request<{
      services: Array<{ unit: string; load: string; active: string; sub: string; description: string }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/os-services`),
  hostServiceAction: (hostId: string, unit: string, action: 'start' | 'stop' | 'restart' | 'reload' | 'enable' | 'disable') =>
    request<{ status: string; output?: string; error?: string; manual_command?: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/os-services/${encodeURIComponent(unit)}/action`,
      { method: 'POST', body: JSON.stringify({ action }) }
    ),
  getHostFirewall: (hostId: string) =>
    request<{
      backend: string;
      raw: string;
      rules: Array<{
        id: string;
        label: string;
        delete_token: string;
        action?: 'allow' | 'deny';
        direction?: 'in' | 'out';
        protocol?: 'tcp' | 'udp' | 'any';
        port?: string;
        source_cidr?: string;
        name?: string;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/os-firewall`),
  addHostFirewallRule: (
    hostId: string,
    payload: {
      backend: string;
      name?: string;
      direction: 'in' | 'out';
      action: 'allow' | 'deny';
      protocol: 'tcp' | 'udp' | 'any';
      port?: string;
      source_cidr?: string;
    }
  ) =>
    request<{ status: string; output?: string; error?: string; manual_command?: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/os-firewall/rules`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  updateHostFirewallRule: (
    hostId: string,
    payload: {
      backend: string;
      delete_token: string;
      name?: string;
      direction: 'in' | 'out';
      action: 'allow' | 'deny';
      protocol: 'tcp' | 'udp' | 'any';
      port?: string;
      source_cidr?: string;
    }
  ) =>
    request<{ status: string; output?: string; error?: string; manual_command?: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/os-firewall/rules`,
      { method: 'PUT', body: JSON.stringify(payload) }
    ),
  deleteHostFirewallRule: (hostId: string, backend: string, deleteToken: string) =>
    request<{ status: string; output?: string; error?: string; manual_command?: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/os-firewall/rules`,
      { method: 'DELETE', body: JSON.stringify({ backend, delete_token: deleteToken }) }
    ),

  listFleetServicePolicies: () =>
    request<{
      policies: Array<{
        id: string;
        service_name: string;
        desired_state: 'active' | 'inactive';
        desired_enabled: 'enabled' | 'disabled' | 'any';
        description: string;
      }>;
    }>('/api/v1/fleet/service-policies'),
  createFleetServicePolicy: (payload: {
    service_name: string;
    desired_state: 'active' | 'inactive';
    desired_enabled?: 'enabled' | 'disabled' | 'any';
    description?: string;
  }) => request<{ id: string }>('/api/v1/fleet/service-policies', { method: 'POST', body: JSON.stringify(payload) }),
  deleteFleetServicePolicy: (id: string) =>
    request<{ status: string }>(`/api/v1/fleet/service-policies/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  auditFleetServices: (enforce: boolean, hostIds?: string[]) =>
    request<{
      results: Array<{
        host_id: string;
        host_name: string;
        service_name: string;
        desired: string;
        actual: string;
        compliant: boolean;
        remediated: boolean;
        error?: string;
      }>;
    }>('/api/v1/fleet/service-policies/audit', {
      method: 'POST',
      body: JSON.stringify({ enforce, host_ids: hostIds }),
    }),

  listFleetFirewallRules: () =>
    request<{
      rules: Array<{
        id: string;
        name: string;
        direction: 'in' | 'out';
        action: 'allow' | 'deny';
        protocol: 'tcp' | 'udp' | 'any';
        port: string;
        source_cidr: string;
        comment: string;
        enabled: boolean;
      }>;
    }>('/api/v1/fleet/firewall-rules'),
  createFleetFirewallRule: (payload: {
    name: string;
    direction: 'in' | 'out';
    action: 'allow' | 'deny';
    protocol: 'tcp' | 'udp' | 'any';
    port?: string;
    source_cidr?: string;
    comment?: string;
  }) => request<{ id: string }>('/api/v1/fleet/firewall-rules', { method: 'POST', body: JSON.stringify(payload) }),
  deleteFleetFirewallRule: (id: string) =>
    request<{ status: string }>(`/api/v1/fleet/firewall-rules/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  enforceFleetFirewall: (dryRun: boolean, hostIds?: string[]) =>
    request<{
      dry_run?: boolean;
      commands: string[];
      outcomes?: Array<{ host_id: string; host_name: string; applied: number; status: string; error?: string }>;
    }>('/api/v1/fleet/firewall-rules/enforce', {
      method: 'POST',
      body: JSON.stringify({ dry_run: dryRun, host_ids: hostIds }),
    }),

  redfishBootOverride: (
    id: string,
    target: 'None' | 'Pxe' | 'Cd' | 'Usb' | 'Hdd' | 'BiosSetup',
    enabled: 'Once' | 'Continuous' | 'Disabled'
  ) =>
    request<{ status: string; target: string; enabled: string }>(
      `/api/v1/integrations/${encodeURIComponent(id)}/redfish/boot`,
      { method: 'POST', body: JSON.stringify({ target, enabled }) }
    ),
  redfishFirmwareInventory: (id: string) =>
    request<{ firmware: Array<{ id: string; name: string; version: string; updateable: boolean; health: string }> }>(
      `/api/v1/integrations/${encodeURIComponent(id)}/redfish/firmware`
    ),
  redfishFirmwareUpdate: (id: string, imageURI: string) =>
    request<{ status: string }>(`/api/v1/integrations/${encodeURIComponent(id)}/redfish/firmware-update`, {
      method: 'POST',
      body: JSON.stringify({ image_uri: imageURI }),
    }),
  redfishSamplePower: (id: string) =>
    request<{ watts: number; ts: string }>(`/api/v1/integrations/${encodeURIComponent(id)}/redfish/power-sample`, {
      method: 'POST',
    }),
  redfishPowerHistory: (id: string) =>
    request<{
      samples: Array<{ ts: string; watts: number }>;
      avg_watts: number;
      monthly_kwh: number;
      monthly_co2_kg: number;
      monthly_cost_eur: number;
    }>(`/api/v1/integrations/${encodeURIComponent(id)}/redfish/power-history`),

  clusterQuorumStatus: (hostId: string) =>
    request<{ ssh_supported: boolean; database_output?: string; runbook: string[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/quorum-status`
    ),
  clusterQuorumRecover: (hostId: string, confirmation: string, survivingHostIds: string[]) =>
    request<{ status: string; logs: string[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/cluster/quorum-recover`,
      { method: 'POST', body: JSON.stringify({ confirmation, surviving_host_ids: survivingHostIds }) }
    ),

  listHardwareProfiles: (hostId: string, project = 'default') =>
    request<{
      profiles: Array<{
        name: string;
        description: string;
        devices: Record<string, Record<string, string>>;
        used_by: string[];
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/hardware-profiles?project=${encodeURIComponent(project)}`),
  createHardwareProfile: (
    hostId: string,
    payload: {
      project?: string;
      name: string;
      description?: string;
      devices: Array<{ name: string; type: 'pci' | 'gpu'; address: string }>;
    }
  ) =>
    request<{ name: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/hardware-profiles`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteHardwareProfile: (hostId: string, name: string, project = 'default') =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/hardware-profiles/${encodeURIComponent(name)}?project=${encodeURIComponent(project)}`,
      { method: 'DELETE' }
    ),

  // Phase 18: Template Versioning/Approval, Consistent Snapshot Hooks, Placement Restrictions, CPU EVC, DRS Rebalancer, HA/Fencing/Proactive/ControlPlane, Storage DRS/Compat, Backup Protection, Code Capture
  listTemplateVersions: () =>
    request<{
      versions: Array<{
        id: string;
        host_id: string;
        project: string;
        template_name: string;
        version_tag: string;
        fingerprint: string;
        source_instance: string;
        notes: string;
        approval_status: 'pending' | 'approved' | 'rejected';
        approved_by: string;
        approved_at?: string;
        created_by: string;
        created_at: string;
      }>;
    }>('/api/v1/images/versions'),
  createTemplateVersion: (payload: {
    host_id: string;
    project?: string;
    template_name: string;
    version_tag: string;
    fingerprint: string;
    source_instance?: string;
    notes?: string;
  }) => request<{ id: string }>('/api/v1/images/versions', { method: 'POST', body: JSON.stringify(payload) }),
  approveTemplateVersion: (id: string, status: 'approved' | 'rejected') =>
    request<{ status: string }>(`/api/v1/images/versions/${encodeURIComponent(id)}/approve`, {
      method: 'POST',
      body: JSON.stringify({ status }),
    }),
  deleteTemplateVersion: (id: string) =>
    request<{ status: string }>(`/api/v1/images/versions/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  getSnapshotHooks: (hostId: string, name: string, project = 'default') =>
    request<{ hooks: { fs_freeze: boolean; pre_script: string; post_script: string } }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshot-hooks?project=${encodeURIComponent(project)}`
    ),
  saveSnapshotHooks: (hostId: string, name: string, project: string, hooks: { fs_freeze: boolean; pre_script: string; post_script: string }) =>
    request<{ hooks: { fs_freeze: boolean; pre_script: string; post_script: string } }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshot-hooks?project=${encodeURIComponent(project)}`,
      { method: 'PUT', body: JSON.stringify(hooks) }
    ),
  createConsistentSnapshot: (hostId: string, name: string, project: string, snapshotName: string, stateful: boolean) =>
    request<{ snapshot: string; hook_log: string[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/consistent-snapshot?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify({ snapshot_name: snapshotName, stateful }) }
    ),

  listPlacementRestrictions: () =>
    request<{
      restrictions: Array<{
        id: string;
        name: string;
        project: string;
        allowed_host_ids: string[];
        notes: string;
        compliant: boolean;
        violations: string[];
      }>;
    }>('/api/v1/ops/placement-restrictions'),
  createPlacementRestriction: (payload: { name: string; project: string; allowed_host_ids: string[]; notes?: string }) =>
    request<{ id: string }>('/api/v1/ops/placement-restrictions', { method: 'POST', body: JSON.stringify(payload) }),
  deletePlacementRestriction: (id: string) =>
    request<{ status: string }>(`/api/v1/ops/placement-restrictions/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  cpuEVCMatrix: () =>
    request<{
      hosts: Array<{ host_id: string; host_name: string; architecture: string; vendor: string; model: string; total_threads: number }>;
      recommended_baseline: string;
      qemu_flag: string;
      reason: string;
    }>('/api/v1/ops/cpu-evc-matrix'),

  drsRebalance: (dryRun: boolean) =>
    request<{
      dry_run: boolean;
      proposals: Array<{
        source_host_id: string;
        source_host_name: string;
        target_host_id: string;
        target_host_name: string;
        project: string;
        instance_name: string;
        reason: string;
        source_mem_pct: number;
        target_mem_pct: number;
        task_id?: string;
      }>;
    }>('/api/v1/ops/drs/rebalance', { method: 'POST', body: JSON.stringify({ dry_run: dryRun }) }),

  listHAPolicies: () =>
    request<{
      policies: Array<{
        host_id: string;
        enabled: boolean;
        failover_host_id: string;
        redfish_integration_id: string;
        heartbeat_timeout_sec: number;
        auto_fence: boolean;
        proactive_evacuate: boolean;
      }>;
    }>('/api/v1/ha/policies'),
  saveHAPolicy: (payload: {
    host_id: string;
    enabled: boolean;
    failover_host_id: string;
    redfish_integration_id: string;
    heartbeat_timeout_sec: number;
    auto_fence: boolean;
    proactive_evacuate: boolean;
  }) => request<{ policy: unknown }>('/api/v1/ha/policies', { method: 'PUT', body: JSON.stringify(payload) }),
  haEvaluate: (execute: boolean) =>
    request<{ findings: Array<{ host_id: string; host_name: string; status: string; failover_host_id: string; action: string }> }>(
      '/api/v1/ha/evaluate',
      { method: 'POST', body: JSON.stringify({ execute }) }
    ),
  haFenceHost: (hostId: string, confirmation: string) =>
    request<{ status: string; method: string }>(`/api/v1/ha/fence/${encodeURIComponent(hostId)}`, {
      method: 'POST',
      body: JSON.stringify({ confirmation }),
    }),
  haProactiveCheck: () =>
    request<{ results: Array<{ host_id: string; health: string; power_state: string; action: string }> }>(
      '/api/v1/ha/proactive-check',
      { method: 'POST' }
    ),
  controlPlaneHAStatus: () =>
    request<{
      sqlite_journal_mode: string;
      offhost_replication: boolean;
      backup_destination: string;
      last_backup_status: string;
      standby_ready: boolean;
      promote_command: string;
    }>('/api/v1/ha/control-plane'),

  storageDRSRecommendations: () =>
    request<{
      recommendations: Array<{
        host_id: string;
        host_name: string;
        source_pool: string;
        source_used_pct: number;
        target_pool: string;
        target_used_pct: number;
        suggestion: string;
      }>;
    }>('/api/v1/storage/drs/recommendations'),
  storageCompatibility: () =>
    request<{
      pools: Array<{
        host_name: string;
        pool_name: string;
        driver: string;
        thin_provisioning: boolean;
        snapshots: boolean;
        live_volume_quota: boolean;
        shared_multi_attach: boolean;
        optimized_transfer: boolean;
        notes: string;
      }>;
    }>('/api/v1/storage/compatibility'),

  backupProtectionOverview: () =>
    request<{
      total: number;
      protected_count: number;
      s3_object_lock_days: string;
      instances: Array<{ host_id: string; host_name: string; project: string; instance_name: string; protected: boolean }>;
    }>('/api/v1/backups/protection-overview'),
  bulkProtectInstances: (hostId: string, project: string, instances: string[], protect: boolean) =>
    request<{ updated: number }>('/api/v1/backups/protect-all', {
      method: 'POST',
      body: JSON.stringify({ host_id: hostId, project, instances, protect }),
    }),

  codeCapture: () => request<{ count: number; shell_script: string }>('/api/v1/ops/code-capture'),

  // Phase 19: OCI App Group LB Publish, HTTP Reverse Proxy & TLS Routes, Log Forwarding, OCI Crash-Loop Diagnostics
  publishOCIAppGroupLB: (
    id: string,
    payload: { listen_address: string; listen_port: number; target_port: number; protocol?: 'tcp' | 'udp' }
  ) =>
    request<{ method: string; network: string; listen_address: string; backends: string[] }>(
      `/api/v1/oci/groups/${encodeURIComponent(id)}/publish-lb`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  listHTTPRoutes: () =>
    request<{
      routes: Array<{
        id: string;
        name: string;
        domain: string;
        target_host_id: string;
        target_project: string;
        target_instance: string;
        target_port: number;
        enable_tls: boolean;
        proxy_type: 'caddy' | 'nginx' | 'traefik';
        notes: string;
        resolved_ip?: string;
      }>;
    }>('/api/v1/oci/http-routes'),
  createHTTPRoute: (payload: {
    name?: string;
    domain: string;
    target_host_id: string;
    target_project?: string;
    target_instance: string;
    target_port: number;
    enable_tls: boolean;
    proxy_type?: 'caddy' | 'nginx' | 'traefik';
    notes?: string;
  }) => request<{ id: string }>('/api/v1/oci/http-routes', { method: 'POST', body: JSON.stringify(payload) }),
  deleteHTTPRoute: (id: string) =>
    request<{ status: string }>(`/api/v1/oci/http-routes/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  generateHTTPRouteConfig: (format: 'caddy' | 'nginx' | 'traefik') =>
    request<{ format: string; config: string; count: number }>(`/api/v1/oci/http-routes/config?format=${format}`),
  deployHTTPRouteConfig: (payload: {
    format: 'caddy' | 'nginx' | 'traefik';
    proxy_host_id: string;
    proxy_project?: string;
    proxy_instance: string;
    target_path: string;
    reload_command?: string;
  }) =>
    request<{ status: string; path: string; reload_output?: string }>('/api/v1/oci/http-routes/deploy', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  listLogForwarders: () =>
    request<{
      forwarders: Array<{
        id: string;
        name: string;
        target_type: 'syslog' | 'loki';
        endpoint: string;
        host_id: string;
        enabled: boolean;
        last_status: string;
      }>;
    }>('/api/v1/ops/log-forwarders'),
  createLogForwarder: (payload: { name: string; target_type: 'syslog' | 'loki'; endpoint: string; host_id?: string }) =>
    request<{ id: string }>('/api/v1/ops/log-forwarders', { method: 'POST', body: JSON.stringify(payload) }),
  deleteLogForwarder: (id: string) =>
    request<{ status: string }>(`/api/v1/ops/log-forwarders/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  applyLogForwarder: (id: string) =>
    request<{ status: string; applied?: number; errors?: string[] }>(
      `/api/v1/ops/log-forwarders/${encodeURIComponent(id)}/apply`,
      { method: 'POST' }
    ),

  ociHealthDiagnostics: () =>
    request<{
      diagnostics: Array<{
        host_id: string;
        host_name: string;
        project: string;
        instance_name: string;
        status: string;
        health: 'healthy' | 'degraded' | 'crash_loop_risk';
        processes: number;
        mem_pct: number;
        probe_status: string;
        reasons: string[];
      }>;
    }>('/api/v1/oci/health-diagnostics'),

  // Phase 20: Directory Browser, Instance Logs Viewer, Clone from Snapshot, Backup Import & Compression
  deleteInstanceFile: (hostId: string, name: string, project: string, filePath: string) =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/files?project=${encodeURIComponent(project)}&path=${encodeURIComponent(filePath)}`,
      { method: 'DELETE' }
    ),
  uploadInstanceFile: async (hostId: string, name: string, project: string, destPath: string, file: File) => {
    const res = await fetch(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/files/upload?project=${encodeURIComponent(project)}&path=${encodeURIComponent(destPath)}`,
      {
        method: 'POST',
        credentials: 'include',
        headers: { 'Content-Type': 'application/octet-stream' },
        body: file,
      }
    );
    if (!res.ok) throw new Error(await res.text());
    return res.json() as Promise<{ status: string; path: string; bytes: number }>;
  },
  listInstanceLogs: (hostId: string, name: string, project = 'default') =>
    request<{ logs: string[] }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/logs?project=${encodeURIComponent(project)}`
    ),
  getInstanceLogFile: (hostId: string, name: string, filename: string, project = 'default') =>
    request<{ file: string; content: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/logs/${encodeURIComponent(filename)}?project=${encodeURIComponent(project)}`
    ),
  cloneFromSnapshot: (
    hostId: string,
    name: string,
    snap: string,
    project: string,
    payload: { target_name: string; target_pool?: string }
  ) =>
    request<{ task: TaskRecord }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/instances/${encodeURIComponent(name)}/snapshots/${encodeURIComponent(snap)}/clone?project=${encodeURIComponent(project)}`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  importInstanceBackupArchive: async (
    hostId: string,
    file: File,
    opts: { project?: string; name?: string; pool?: string }
  ) => {
    const qs = new URLSearchParams();
    if (opts.project) qs.set('project', opts.project);
    if (opts.name) qs.set('name', opts.name);
    if (opts.pool) qs.set('pool', opts.pool);
    const res = await fetch(`/api/v1/hosts/${encodeURIComponent(hostId)}/instances/import-backup?${qs.toString()}`, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/octet-stream' },
      body: file,
    });
    if (!res.ok) {
      throw new Error(await res.text());
    }
    return res.json() as Promise<{ status: string; name: string; pool: string }>;
  },

  // Phase 22: Direct VMware ESXi / vCenter → Incus VM Migrator
  listVMwareSources: () =>
    request<{
      sources: Array<{
        id: string;
        name: string;
        url: string;
        username: string;
        insecure_tls: boolean;
        created_at: string;
      }>;
    }>('/api/v1/vmware/sources'),
  createVMwareSource: (payload: {
    name: string;
    url: string;
    username: string;
    password: string;
    insecure_tls: boolean;
  }) => request<{ id: string }>('/api/v1/vmware/sources', { method: 'POST', body: JSON.stringify(payload) }),
  deleteVMwareSource: (id: string) =>
    request<{ status: string }>(`/api/v1/vmware/sources/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  listVMwareVMs: (id: string) =>
    request<{
      vms: Array<{
        moref: string;
        name: string;
        power_state: string;
        guest_os: string;
        num_cpu: number;
        memory_mb: number;
        firmware: string;
        total_disk_gib: number;
        annotation: string;
      }>;
    }>(`/api/v1/vmware/sources/${encodeURIComponent(id)}/vms`),
  migrateVMwareVM: (
    sourceId: string,
    payload: {
      vm_moref: string;
      target_host_id: string;
      target_project?: string;
      target_name: string;
      target_pool: string;
      target_network?: string;
      disk_bus?: 'nvme' | 'virtio-scsi' | 'virtio-blk';
      secure_boot?: boolean;
      start_now?: boolean;
    }
  ) =>
    request<{ task: TaskRecord }>(`/api/v1/vmware/sources/${encodeURIComponent(sourceId)}/migrate`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Phase 25: 11-Channel Notification Engine & In-App Inbox
  notificationInbox: (params?: { category?: string; severity?: string; unread_only?: boolean; limit?: number }) => {
    const qs = new URLSearchParams();
    if (params?.category) qs.set('category', params.category);
    if (params?.severity) qs.set('severity', params.severity);
    if (params?.unread_only) qs.set('unread_only', 'true');
    if (params?.limit) qs.set('limit', String(params.limit));
    return request<{
      notifications: Array<{
        id: string;
        user_id: number;
        category: string;
        severity: string;
        title: string;
        message: string;
        host_id?: string;
        resource_type?: string;
        resource_name?: string;
        is_read: boolean;
        created_at: string;
      }>;
      unread_count: number;
      categories: string[];
    }>(`/api/v1/notifications/inbox?${qs.toString()}`);
  },
  markNotificationRead: (id: string, is_read = true) =>
    request<{ id: string; is_read: boolean }>(`/api/v1/notifications/inbox/${encodeURIComponent(id)}/read`, {
      method: 'POST',
      body: JSON.stringify({ is_read }),
    }),
  markAllNotificationsRead: () =>
    request<{ status: string }>('/api/v1/notifications/inbox/read-all', { method: 'POST' }),
  notificationSubscriptions: () =>
    request<{
      subscriptions: Array<{
        id: number;
        user_id: number;
        category: string;
        min_severity: string;
        channel_ids: string[];
        quiet_hours_start: string;
        quiet_hours_end: string;
        enabled: boolean;
      }>;
      categories: string[];
    }>('/api/v1/notifications/subscriptions'),
  saveNotificationSubscription: (payload: {
    category: string;
    min_severity: string;
    channel_ids: string[];
    quiet_hours_start: string;
    quiet_hours_end: string;
    enabled: boolean;
  }) =>
    request<{ status: string }>('/api/v1/notifications/subscriptions', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  notificationChannels: () =>
    request<{
      channels: Array<{
        id: string;
        name: string;
        channel_type: string;
        config?: Record<string, string>;
        enabled: boolean;
        rate_limit_per_min: number;
        created_at: string;
        updated_at: string;
      }>;
    }>('/api/v1/notifications/channels'),
  saveNotificationChannel: (payload: {
    id?: string;
    name: string;
    channel_type: string;
    config: Record<string, string>;
    enabled: boolean;
    rate_limit_per_min: number;
  }) =>
    request<{ channel: { id: string; name: string; channel_type: string } }>('/api/v1/notifications/channels', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteNotificationChannel: (id: string) =>
    request<{ deleted: string }>(`/api/v1/notifications/channels/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testNotificationChannel: (id: string) =>
    request<{ status: string }>(`/api/v1/notifications/channels/${encodeURIComponent(id)}/test`, { method: 'POST' }),
  notificationOutbox: () =>
    request<{
      outbox: Array<{
        id: string;
        channel_id: string;
        notification_id: string;
        status: string;
        attempts: number;
        last_error?: string;
        created_at: string;
        sent_at?: string;
      }>;
    }>('/api/v1/notifications/outbox'),

  // Phase 26: Multi-Tenancy, Service Catalog & Self-Service Portal
  tenants: () =>
    request<{
      tenants: Array<{
        id: number;
        slug: string;
        name: string;
        status: 'active' | 'suspended';
        contact_email: string;
        notes: string;
        created_at: string;
        project_count: number;
        user_count: number;
        quotas?: {
          tenant_id: number;
          max_instances: number;
          max_vcpu: number;
          max_memory_mb: number;
          max_disk_gb: number;
          max_snapshots: number;
          max_backups: number;
          max_public_ips: number;
          allow_vms: boolean;
          allow_containers: boolean;
          allow_oci: boolean;
          allow_ovn: boolean;
        };
        usage?: { instances: number; vcpu: number; memory_mb: number; disk_gb: number };
      }>;
    }>('/api/v1/tenants'),
  createTenant: (payload: { slug: string; name: string; contact_email?: string; notes?: string }) =>
    request<{ id: number; slug: string; name: string }>('/api/v1/tenants', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateTenant: (id: number, payload: { name: string; status: 'active' | 'suspended'; contact_email?: string; notes?: string }) =>
    request<{ status: string }>(`/api/v1/tenants/${id}`, { method: 'PUT', body: JSON.stringify(payload) }),
  deleteTenant: (id: number) => request<{ deleted: number }>(`/api/v1/tenants/${id}`, { method: 'DELETE' }),
  updateTenantQuotas: (
    id: number,
    payload: {
      max_instances: number;
      max_vcpu: number;
      max_memory_mb: number;
      max_disk_gb: number;
      max_snapshots: number;
      max_backups: number;
      max_public_ips: number;
      allow_vms: boolean;
      allow_containers: boolean;
      allow_oci: boolean;
      allow_ovn: boolean;
    },
  ) => request<{ status: string }>(`/api/v1/tenants/${id}/quotas`, { method: 'PUT', body: JSON.stringify(payload) }),
  tenantProjects: (id: number) =>
    request<{
      projects: Array<{
        id: string;
        tenant_id: number;
        host_id: string;
        host_name: string;
        incus_project: string;
        allowed_storage_pools: string[];
        allowed_networks: string[];
      }>;
    }>(`/api/v1/tenants/${id}/projects`),
  bindTenantProject: (
    id: number,
    payload: { host_id: string; incus_project: string; create_incus_project: boolean },
  ) =>
    request<{ id: string; provisioned: boolean }>(`/api/v1/tenants/${id}/projects`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  unbindTenantProject: (tenantId: number, bindingId: string) =>
    request<{ deleted: string }>(`/api/v1/tenants/${tenantId}/projects/${encodeURIComponent(bindingId)}`, {
      method: 'DELETE',
    }),
  createTenantUser: (
    tenantId: number,
    payload: { username: string; display_name: string; email?: string; password: string; role: 'tenant_admin' | 'tenant_user' },
  ) =>
    request<{ user: User }>(`/api/v1/tenants/${tenantId}/users`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  tenantUsers: (tenantId: number) => request<{ users: User[] }>(`/api/v1/tenants/${tenantId}/users`),
  updateTenantUser: (
    tenantId: number,
    userId: number,
    payload: { display_name: string; email: string; role: 'tenant_admin' | 'tenant_user'; is_active: boolean; new_password?: string },
  ) =>
    request<{ user: User }>(`/api/v1/tenants/${tenantId}/users/${userId}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteTenantUser: (tenantId: number, userId: number) =>
    request<{ deleted: number }>(`/api/v1/tenants/${tenantId}/users/${userId}`, { method: 'DELETE' }),
  catalog: () =>
    request<{
      items: Array<{
        id: string;
        name: string;
        category: 'iaas' | 'caas' | 'paas' | 'vps';
        description: string;
        workload_type: 'vm' | 'container' | 'oci' | 'compose';
        image_source: string;
        vcpu: number;
        memory_mb: number;
        disk_gb: number;
        monthly_price_cents: number;
        hourly_price_cents: number;
        enabled: boolean;
      }>;
    }>('/api/v1/catalog'),
  saveCatalogItem: (payload: {
    id?: string;
    name: string;
    category: 'iaas' | 'caas' | 'paas' | 'vps';
    description: string;
    workload_type: 'vm' | 'container' | 'oci' | 'compose';
    image_source: string;
    vcpu: number;
    memory_mb: number;
    disk_gb: number;
    monthly_price_cents: number;
    hourly_price_cents: number;
    enabled: boolean;
  }) => request<{ item: { id: string } }>('/api/v1/catalog', { method: 'POST', body: JSON.stringify(payload) }),
  deleteCatalogItem: (id: string) =>
    request<{ deleted: string }>(`/api/v1/catalog/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  tenantMe: () =>
    request<{
      tenant: { id: number; slug: string; name: string; status: string; contact_email: string };
      quotas: {
        max_instances: number;
        max_vcpu: number;
        max_memory_mb: number;
        max_disk_gb: number;
        allow_vms: boolean;
        allow_containers: boolean;
        allow_oci: boolean;
        allow_ovn: boolean;
      };
      usage: { instances: number; vcpu: number; memory_mb: number; disk_gb: number };
      projects: Array<{ id: string; host_id: string; project: string }>;
      instances: Array<{
        host_id: string;
        host_region: string;
        project: string;
        name: string;
        status: string;
        workload_kind: string;
        type: string;
        vcpu: number;
        memory_mb: number;
        disk_gb: number;
        ip_addresses?: string[];
        created_at: string;
      }>;
    }>('/api/v1/tenant/me'),
  tenantDeploy: (payload: {
    catalog_item_id: string;
    host_id: string;
    project: string;
    name: string;
    vcpu?: number;
    memory_mb?: number;
    disk_gb?: number;
  }) =>
    request<{ status: string; operation_id: string; name: string }>('/api/v1/tenant/deploy', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  tenantInstanceState: (hostId: string, project: string, name: string, action: string, force = false) =>
    request<{ operation_id: string }>(
      `/api/v1/tenant/instances/${encodeURIComponent(hostId)}/${encodeURIComponent(project)}/${encodeURIComponent(name)}/state`,
      { method: 'POST', body: JSON.stringify({ action, force }) },
    ),
  tenantDeleteInstance: (hostId: string, project: string, name: string) =>
    request<{ operation_id: string }>(
      `/api/v1/tenant/instances/${encodeURIComponent(hostId)}/${encodeURIComponent(project)}/${encodeURIComponent(name)}`,
      { method: 'DELETE' },
    ),
  tenantTeam: () =>
    request<{
      members: Array<{ id: number; username: string; display_name: string; email: string; role: string; is_active: boolean; totp_enabled: boolean }>;
      invitations: Array<{ id: string; email: string; role: string; invited_by: string; expires_at: string; accepted_at?: string }>;
    }>('/api/v1/tenant/team'),
  createTenantInvitation: (email: string, role: 'tenant_admin' | 'tenant_user') =>
    request<{ id: string; invite_token: string; invite_url: string; expires_at: string }>('/api/v1/tenant/invitations', {
      method: 'POST',
      body: JSON.stringify({ email, role }),
    }),
  deleteTenantInvitation: (id: string) =>
    request<{ deleted: string }>(`/api/v1/tenant/invitations/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  tenantOIDC: () =>
    request<{
      providers: Array<{ id: string; name: string; issuer_url: string; client_id: string; scopes: string; default_role: string; enabled: boolean }>;
    }>('/api/v1/tenant/oidc'),
  saveTenantOIDC: (payload: {
    id?: string;
    name: string;
    issuer_url: string;
    client_id: string;
    client_secret?: string;
    scopes?: string;
    default_role: 'tenant_admin' | 'tenant_user';
    enabled: boolean;
  }) => request<{ id: string }>('/api/v1/tenant/oidc', { method: 'POST', body: JSON.stringify(payload) }),
  deleteTenantOIDC: (id: string) =>
    request<{ deleted: string }>(`/api/v1/tenant/oidc/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  previewInvite: (token: string) =>
    request<{ email: string; role: string; tenant_name: string; expires_at: string }>(
      `/api/v1/auth/invite/${encodeURIComponent(token)}`,
    ),
  acceptInvite: (token: string, payload: { username: string; display_name: string; password: string }) =>
    request<{ user: User }>(`/api/v1/auth/invite/${encodeURIComponent(token)}/accept`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  // Phase 27: Hourly Usage Metering, Live Cost Estimator & Billing Engine
  billingRateCards: () =>
    request<{
      rate_cards: Array<{
        id: string;
        name: string;
        currency: string;
        vcpu_per_hour_cents: number;
        ram_gb_per_hour_cents: number;
        disk_gb_per_month_cents: number;
        gpu_per_hour_cents: number;
        public_ip_per_month_cents: number;
        backup_gb_per_month_cents: number;
        charge_stopped_compute: boolean;
        is_default: boolean;
      }>;
    }>('/api/v1/billing/rate-cards'),
  saveBillingRateCard: (payload: {
    id?: string;
    name: string;
    currency: string;
    vcpu_per_hour_cents: number;
    ram_gb_per_hour_cents: number;
    disk_gb_per_month_cents: number;
    gpu_per_hour_cents: number;
    public_ip_per_month_cents: number;
    backup_gb_per_month_cents: number;
    charge_stopped_compute: boolean;
    is_default: boolean;
  }) => request<{ rate_card: { id: string } }>('/api/v1/billing/rate-cards', { method: 'POST', body: JSON.stringify(payload) }),
  estimateBillingCost: (payload: { vcpu: number; memory_mb: number; disk_gb: number; gpu_count?: number; public_ips?: number }) =>
    request<{
      estimate: {
        currency: string;
        hourly_cents: number;
        monthly_cents: number;
        compute_hourly_cents: number;
        ram_hourly_cents: number;
        storage_hourly_cents: number;
        gpu_hourly_cents: number;
        ip_hourly_cents: number;
      };
      rate_card: string;
    }>('/api/v1/billing/estimate', { method: 'POST', body: JSON.stringify(payload) }),
  billingMeterNow: () =>
    request<{ recorded_samples: number; period_hour: string }>('/api/v1/billing/meter-now', { method: 'POST' }),
  billingUsage: (params?: { tenant_id?: number; from?: string; to?: string; limit?: number }) => {
    const qs = new URLSearchParams();
    if (params?.tenant_id) qs.set('tenant_id', String(params.tenant_id));
    if (params?.from) qs.set('from', params.from);
    if (params?.to) qs.set('to', params.to);
    if (params?.limit) qs.set('limit', String(params.limit));
    return request<{
      records: Array<{
        id: number;
        period_hour: string;
        tenant_id: number;
        host_id: string;
        project: string;
        instance_name: string;
        workload_type: string;
        status: string;
        vcpu_allocated: number;
        ram_mb_allocated: number;
        disk_gb_allocated: number;
        gpu_count: number;
        cost_cents: number;
      }>;
      total_cents: number;
      currency: string;
    }>(`/api/v1/billing/usage?${qs.toString()}`);
  },
  billingInvoices: (tenantId?: number) =>
    request<{
      invoices: Array<{
        id: string;
        invoice_number: string;
        tenant_id: number;
        tenant_name?: string;
        period_start: string;
        period_end: string;
        currency: string;
        subtotal_cents: number;
        tax_percent: number;
        tax_cents: number;
        total_cents: number;
        status: 'draft' | 'issued' | 'paid' | 'void';
        created_at: string;
      }>;
    }>(`/api/v1/billing/invoices${tenantId ? `?tenant_id=${tenantId}` : ''}`),
  generateBillingInvoice: (payload: {
    tenant_id: number;
    period_start: string;
    period_end: string;
    tax_percent: number;
    notes?: string;
  }) =>
    request<{ invoice: { id: string; invoice_number: string } }>('/api/v1/billing/invoices/generate', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateBillingInvoiceStatus: (id: string, status: 'draft' | 'issued' | 'paid' | 'void') =>
    request<{ id: string; status: string }>(`/api/v1/billing/invoices/${encodeURIComponent(id)}/status`, {
      method: 'PUT',
      body: JSON.stringify({ status }),
    }),

  // Phase 28: Optional Federation (Hub / Provider Mode)
  federationConfig: () =>
    request<{
      config: {
        mode: 'standalone' | 'hub' | 'provider';
        node_id: string;
        node_name: string;
        public_url: string;
        region: string;
        hub_url: string;
        hub_public_key?: string;
        hub_fee_percent: number;
        public_key: string;
        has_registration_token: boolean;
      };
      manifest: {
        region: string;
        host_count: number;
        total_vcpu: number;
        total_memory_gb: number;
        instance_count: number;
        catalog_plans: number;
        currency: string;
      };
    }>('/api/v1/federation/config'),
  saveFederationConfig: (payload: {
    mode: 'standalone' | 'hub' | 'provider';
    node_name: string;
    public_url: string;
    region: string;
    hub_url: string;
    hub_fee_percent: number;
  }) => request<{ config: unknown }>('/api/v1/federation/config', { method: 'PUT', body: JSON.stringify(payload) }),
  rotateFederationToken: () =>
    request<{ registration_token: string }>('/api/v1/federation/hub/rotate-token', { method: 'POST' }),
  federationProviders: () =>
    request<{
      providers: Array<{
        id: string;
        name: string;
        region: string;
        endpoint_url: string;
        status: string;
        manifest: { host_count: number; total_vcpu: number; total_memory_gb: number; instance_count: number; catalog_plans: number; currency: string };
        last_heartbeat_at?: string;
      }>;
    }>('/api/v1/federation/hub/providers'),
  deleteFederationProvider: (id: string) =>
    request<{ deleted: string }>(`/api/v1/federation/hub/providers/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  federationJoinHub: (hub_url: string, registration_token: string) =>
    request<{ status: string }>('/api/v1/federation/provider/join', {
      method: 'POST',
      body: JSON.stringify({ hub_url, registration_token }),
    }),
  federationHeartbeatNow: () =>
    request<{ status: string }>('/api/v1/federation/provider/heartbeat', { method: 'POST' }),

  // Phase 29: Native IncusOS (/os/1.0) Management API
  incusOSOverview: (hostId: string) =>
    request<{
      is_incus_os: boolean;
      info?: { is_incus_os: boolean; api_version?: string; os_version?: string; channel?: string };
      update?: Record<string, unknown>;
      network?: Record<string, unknown>;
      storage?: Record<string, unknown>;
      security?: Record<string, unknown>;
      logging?: Record<string, unknown>;
      applications?: Array<{
        name: string;
        version?: string;
        status?: string;
        initialized?: boolean;
        config?: Record<string, unknown>;
        state?: Record<string, unknown>;
      }>;
    }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/incusos/overview`),
  incusOSCheckUpdate: (hostId: string) =>
    request<{ result: Record<string, unknown> }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/incusos/update/check`, {
      method: 'POST',
    }),
  incusOSUpdateLogging: (hostId: string, cfg: Record<string, unknown>) =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/incusos/logging`, {
      method: 'PUT',
      body: JSON.stringify(cfg),
    }),
  incusOSAppAction: (hostId: string, appName: string, action: 'start' | 'restart' | 'check-update' | 'backup') =>
    request<{ status: string }>(
      `/api/v1/hosts/${encodeURIComponent(hostId)}/incusos/applications/${encodeURIComponent(appName)}/${encodeURIComponent(action)}`,
      { method: 'POST' },
    ),
  incusOSPowerAction: (hostId: string, action: 'reboot' | 'poweroff') =>
    request<{ status: string }>(`/api/v1/hosts/${encodeURIComponent(hostId)}/incusos/power/${action}`, {
      method: 'POST',
    }),
};

export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || Number.isNaN(bytes)) return 'Unknown';
  if (bytes === 0) return '0 B';
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  const v = bytes / Math.pow(1024, i);
  return `${v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2)} ${units[i]}`;
}

export function formatRate(bps: number | null | undefined): string {
  if (bps === null || bps === undefined || Number.isNaN(bps)) return 'Unknown';
  return `${formatBytes(bps)}/s`;
}

export function formatRelativeTime(iso?: string): string {
  if (!iso) return 'Never';
  const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (diffSec < 10) return 'just now';
  if (diffSec < 60) return `${diffSec}s ago`;
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return `${Math.floor(diffSec / 86400)}d ago`;
}
