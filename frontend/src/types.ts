// Shared TypeScript models matching the IncusCenter Go REST API.

export type Role = 'admin' | 'operator' | 'viewer' | 'tenant_admin' | 'tenant_user';
export type TransportType = 'ssh_unix' | 'mtls' | 'demo';
export type WorkloadKind = 'vm' | 'container' | 'oci';

export interface User {
  id: number;
  username: string;
  display_name: string;
  email?: string;
  role: Role;
  tenant_id?: number;
  is_active: boolean;
  totp_enabled?: boolean;
  oidc_sub?: string;
  created_at: string;
  last_login_at?: string;
}

export interface LoginResponse {
  user?: User;
  totp_required?: boolean;
  totp_enrollment_required?: boolean;
  challenge_token?: string;
  secret?: string;
  otpauth_uri?: string;
  recovery_codes?: string[];
}

export interface AuthStatus {
  setup_required: boolean;
  authenticated: boolean;
  user?: User;
  oidc_enabled?: boolean;
  oidc_provider_name?: string;
}

export interface SessionInfo {
  id: string;
  user_id: number;
  username: string;
  role: Role;
  ip_address: string;
  user_agent: string;
  created_at: string;
  expires_at: string;
  current: boolean;
}

export interface AuditEntry {
  id: number;
  ts: string;
  user_id?: number;
  username: string;
  action: string;
  target_type: string;
  target_id: string;
  details: Record<string, unknown>;
  status: string;
}

export interface HostRecord {
  id: string;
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
  api_extensions: string[];
  incus_version: string;
  status: string;
  last_seen_at?: string;
  last_error?: string;
  poll_interval_sec: number;
  enabled: boolean;
  created_at: string;
}

export interface HostResources {
  cpu: { architecture: string; total: number };
  memory: { used: number; total: number };
  storage: { total: number };
  network: { total: number };
  gpu?: {
    total: number;
    cards?: Array<{ driver?: string; vendor?: string; product?: string; pci_address: string }>;
  };
  pci?: {
    total: number;
    devices?: Array<{ driver?: string; vendor?: string; product?: string; pci_address: string; iommu_group: number }>;
  };
  usb?: {
    total: number;
    devices?: Array<{ vendor?: string; vendor_id: string; product?: string; product_id: string; bus_address: number }>;
  };
}

export interface ConfigOrigin {
  key: string;
  value: string;
  source: string;
}

export interface InstanceState {
  status: string;
  status_code: number;
  pid: number;
  processes: number;
  os_info?: {
    os?: string;
    os_version?: string;
    kernel_version?: string;
    hostname?: string;
    fqdn?: string;
  };
  cpu: { usage: number };
  memory: { usage: number; usage_peak: number; total: number; swap_usage: number };
  disk?: Record<string, { usage: number; total: number }>;
  network?: Record<
    string,
    {
      addresses: Array<{ family: string; address: string; netmask: string; scope: string }>;
      counters: { bytes_received: number; bytes_sent: number };
      hwaddr: string;
      state: string;
      type: string;
    }
  >;
}

export interface Instance {
  name: string;
  project: string;
  description: string;
  type: string;
  workload_kind: WorkloadKind;
  status: string;
  architecture: string;
  ephemeral: boolean;
  profiles: string[];
  config: Record<string, string>;
  expanded_config: Record<string, string>;
  devices: Record<string, Record<string, string>>;
  expanded_devices: Record<string, Record<string, string>>;
  created_at: string;
  last_used_at: string;
  location: string;
  etag: string;
  protected: boolean;
  config_origins?: ConfigOrigin[];
  state?: InstanceState;
}

export interface StoragePool {
  name: string;
  driver: string;
  description: string;
  status: string;
  config: Record<string, string>;
  space_total_bytes: number | null;
  space_used_bytes: number | null;
}

export interface StorageVolume {
  pool: string;
  name: string;
  type: string;
  content_type: string;
  description: string;
  config: Record<string, string>;
  used_by: string[];
  usage_bytes: number | null;
  quota_bytes: number | null;
  dependent: boolean;
}

export interface Network {
  name: string;
  type: string;
  managed: boolean;
  status: string;
  description: string;
  config: Record<string, string>;
  used_by: string[];
}

export interface Profile {
  name: string;
  description: string;
  config: Record<string, string>;
  devices: Record<string, Record<string, string>>;
  used_by: string[];
}

export interface ClusterMember {
  server_name: string;
  url: string;
  database: boolean;
  status: string;
  message: string;
  roles: string[];
  architecture: string;
  groups: string[];
}

export interface HostSnapshot {
  host: HostRecord;
  server_info?: {
    api_extensions: string[];
    environment: {
      os_name: string;
      os_version: string;
      kernel_version: string;
      server_clustered?: boolean;
      server_name?: string;
      server_version: string;
      driver: string;
      storage: string;
    };
  };
  resources?: HostResources;
  cluster_members?: ClusterMember[];
  projects: Array<{ name: string; description: string }>;
  instances: Instance[];
  storage_pools: StoragePool[];
  volumes: StorageVolume[];
  networks: Network[];
  profiles: Profile[];
  collected_at?: string;
  error?: string;
  is_incus_os?: boolean;
  incus_os_version?: string;
  incus_os_metrics?: Record<string, number>;
}

export interface MetricPoint {
  ts: number;
  cpu_pct: number | null;
  mem_used_bytes: number | null;
  mem_total_bytes: number | null;
  disk_read_iops: number | null;
  disk_write_iops: number | null;
  disk_read_bps: number | null;
  disk_write_bps: number | null;
  net_rx_bps: number | null;
  net_tx_bps: number | null;
  storage_used_bytes?: number | null;
  storage_total_bytes?: number | null;
}

export interface TaskRecord {
  id: string;
  request_id: string;
  host_id: string;
  operation_id?: string;
  username: string;
  action: string;
  project: string;
  target_type: string;
  target_name: string;
  status: 'pending' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown';
  progress?: { pct?: number; message?: string } | Record<string, unknown>;
  error_message?: string;
  created_at: string;
  finished_at?: string;
}

export interface ProbeResult {
  reachable: boolean;
  incus_version?: string;
  os_name?: string;
  api_extensions_count: number;
  api_extensions?: string[];
  observed_fingerprint?: string;
  fingerprint_matched: boolean;
  error?: string;
}

export interface OCISearchResult {
  registry: string;
  repository: string;
  description: string;
  is_official: boolean;
  star_count: number;
  pull_count: number;
}

export interface OCITagInfo {
  name: string;
  last_updated?: string;
  full_size?: number;
}

export interface OCIDigestResolution {
  registry: string;
  repository: string;
  tag: string;
  manifest_digest: string;
  platform_digest: string;
  target_os: string;
  target_arch: string;
  compatible: boolean;
  available_archs: string[];
  media_type: string;
  error?: string;
}

export interface OCIRevisionRecord {
  id: string;
  host_id: string;
  project: string;
  instance_name: string;
  registry: string;
  repository: string;
  tag: string;
  manifest_digest: string;
  platform: string;
  incus_fingerprint: string;
  entrypoint: string;
  env_keys: string[];
  volumes: Array<{ pool: string; volume_name: string; mount_path: string; size?: string }>;
  ports: Array<{ protocol: string; listen_address: string; listen_port: number; target_port: number }>;
  probe_url: string;
  probe_status: 'ready' | 'not_ready' | 'unknown';
  probe_checked_at?: string;
  probe_detail: string;
  created_by: string;
  created_at: string;
}

export type ComposeDecision = 'pin' | 'translate' | 'confirm' | 'block';

export interface ComposeFinding {
  service: string;
  path: string;
  value: string;
  decision: ComposeDecision;
  reason: string;
}

export interface ComposeAnalysisResult {
  status: 'ready' | 'needs_confirmation' | 'blocked';
  services: Array<{
    name: string;
    image: string;
    entrypoint?: string;
    command?: string;
    volumes: string[];
    ports: string[];
    env_vars: string[];
  }>;
  named_volumes: string[];
  networks: string[];
  variables: string[];
  findings: ComposeFinding[];
  summary: { pin: number; translate: number; confirm: number; block: number };
}

export interface ComposePlanRecord {
  id: string;
  name: string;
  host_id: string;
  project: string;
  raw_yaml: string;
  analysis: ComposeAnalysisResult;
  status: 'ready' | 'needs_confirmation' | 'blocked';
  created_by: string;
  created_at: string;
}

export interface Snapshot {
  name: string;
  created_at: string;
  expires_at?: string;
  stateful: boolean;
  size_bytes: number;
}

export interface AlertRule {
  id: string;
  name: string;
  metric: 'host_unreachable' | 'host_cpu_pct' | 'host_mem_pct' | 'storage_pool_pct' | 'instance_stopped';
  threshold: number;
  duration_sec: number;
  severity: 'warning' | 'critical';
  webhook_url: string;
  enabled: boolean;
  created_at: string;
}

export interface AlertEvent {
  id: string;
  rule_id: string;
  rule_name?: string;
  host_id: string;
  target_name: string;
  severity: 'warning' | 'critical';
  status: 'firing' | 'acknowledged' | 'resolved';
  message: string;
  value_str: string;
  fired_at: string;
  acked_by?: string;
  acked_at?: string;
  resolved_at?: string;
}

export type MigrationMode = 'warm' | 'live' | 'cold';

export interface MigrationRequest {
  source_host_id: string;
  source_project: string;
  instance_name: string;
  target_host_id: string;
  target_member?: string;
  target_project: string;
  target_name: string;
  target_pool: string;
  target_network?: string;
  mode: MigrationMode;
  delete_source: boolean;
  instance_only: boolean;
  start_target: boolean;
  migrate_custom_volumes?: boolean;
  bandwidth_limit_mbps?: number;
}

export interface MigrationPreflightCheck {
  code: string;
  status: 'ok' | 'warn' | 'error';
  title: string;
  message: string;
}

export interface MigrationPreflightResult {
  ready: boolean;
  transport_path: 'cluster_native' | 'incuscenter_relay' | 'lxd_incus_archive_relay';
  storage_method: string;
  checks: MigrationPreflightCheck[];
}

export interface IncusImage {
  fingerprint: string;
  type: 'container' | 'virtual-machine';
  architecture: string;
  size: number;
  public: boolean;
  auto_update: boolean;
  properties: Record<string, string>;
  aliases?: Array<{ name: string; description: string }>;
  created_at: string;
  uploaded_at: string;
  last_used_at: string;
}

export interface RemoteImagePreset {
  alias: string;
  label: string;
  server: string;
  supports: string;
}

export interface InstanceCreateSpec {
  project: string;
  name: string;
  description: string;
  type: 'container' | 'virtual-machine';
  source_type: 'remote' | 'local' | 'none';
  image_fingerprint?: string;
  remote_server?: string;
  remote_alias?: string;
  profiles: string[];
  pool: string;
  root_size?: string;
  root_disk_bus?: 'virtio-scsi' | 'virtio-blk' | 'nvme';
  network?: string;
  static_ipv4?: string;
  cpu_limit?: string;
  memory_limit?: string;
  cloud_init_user_data?: string;
  ssh_authorized_key?: string;
  secure_boot?: boolean;
  security_sev?: boolean;
  security_sev_es?: boolean;
  security_sev_snp?: boolean;
  stateful_migration?: boolean;
  iso_pool?: string;
  iso_volume?: string;
  start_now: boolean;
}

export interface ReplicationJob {
  id: string;
  name: string;
  source_host_id: string;
  source_project: string;
  instance_name: string;
  target_host_id: string;
  target_project: string;
  target_name: string;
  target_pool: string;
  target_network: string;
  instance_only: boolean;
  interval_minutes: number;
  enabled: boolean;
  last_run_at?: string;
  last_status: string;
  last_bytes: number;
  last_error?: string;
  created_at: string;
}

export interface OIDCConfig {
  enabled: boolean;
  provider_name: string;
  issuer_url: string;
  client_id: string;
  has_client_secret: boolean;
  redirect_url: string;
  default_role: Role;
  auto_create_users: boolean;
}

export interface SystemBackupConfig {
  enabled: boolean;
  destination_type: 'local' | 'sftp' | 's3';
  interval_hours: number;
  keep_last: number;
  local_path: string;
  sftp_host: string;
  sftp_user: string;
  sftp_path: string;
  s3_endpoint: string;
  s3_region: string;
  s3_bucket: string;
  s3_prefix: string;
  s3_access_key: string;
  has_secret: boolean;
  last_run_at?: string;
  last_status: string;
  last_file?: string;
  last_size_bytes: number;
  last_error?: string;
}

export interface TagItem {
  id: string;
  category_id: string;
  name: string;
  color: string;
}

export interface TagCategory {
  id: string;
  name: string;
  description: string;
  cardinality: 'single' | 'multi';
  tags: TagItem[];
}

export interface TagAssignment {
  tag_id: string;
  tag_name: string;
  color: string;
  category_id: string;
  category_name: string;
  object_type: string;
  object_id: string;
}
