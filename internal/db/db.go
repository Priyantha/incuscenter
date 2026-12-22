// Package db manages the pure-Go SQLite database in WAL mode and runs schema migrations.
package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Open initializes a SQLite database with WAL mode, foreign keys, and schema migrations.
func Open(path string) (*sql.DB, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)", path)
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite handles concurrent readers best with a single writer or bounded pool.
	conn.SetMaxOpenConns(4)
	conn.SetMaxIdleConns(4)
	conn.SetConnMaxLifetime(30 * time.Minute)

	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	if err := migrate(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}

	return conn, nil
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('admin', 'operator', 'viewer', 'tenant_admin', 'tenant_user')),
	is_active INTEGER NOT NULL DEFAULT 1,
	totp_enabled INTEGER NOT NULL DEFAULT 0,
	totp_secret_enc TEXT NOT NULL DEFAULT '',
	totp_enrolled_at DATETIME,
	tenant_id INTEGER,
	email TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_login_at DATETIME
);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at DATETIME NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	ip_address TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS hosts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	location TEXT NOT NULL DEFAULT 'OVH',
	environment_tag TEXT NOT NULL DEFAULT 'production',
	description TEXT NOT NULL DEFAULT '',
	transport_type TEXT NOT NULL CHECK(transport_type IN ('ssh_unix', 'mtls', 'demo')),
	endpoint TEXT NOT NULL,
	ssh_user TEXT NOT NULL DEFAULT '',
	ssh_host_key_fingerprint TEXT NOT NULL DEFAULT '',
	tls_cert_fingerprint TEXT NOT NULL DEFAULT '',
	encrypted_credentials TEXT NOT NULL DEFAULT '',
	socket_path TEXT NOT NULL DEFAULT '/var/lib/incus/unix.socket',
	api_extensions_json TEXT NOT NULL DEFAULT '[]',
	incus_version TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'unknown',
	last_seen_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	poll_interval_sec INTEGER NOT NULL DEFAULT 15,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL UNIQUE,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	operation_id TEXT NOT NULL DEFAULT '',
	user_id INTEGER,
	username TEXT NOT NULL DEFAULT 'system',
	action TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	target_type TEXT NOT NULL,
	target_name TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled', 'unknown')),
	cancellable INTEGER NOT NULL DEFAULT 0,
	progress_json TEXT NOT NULL DEFAULT '{}',
	error_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tasks_host ON tasks(host_id, created_at DESC);

CREATE TABLE IF NOT EXISTS metric_samples_host (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	ts INTEGER NOT NULL,
	cpu_pct REAL,
	mem_used_bytes INTEGER,
	mem_total_bytes INTEGER,
	disk_read_iops REAL,
	disk_write_iops REAL,
	disk_read_bps REAL,
	disk_write_bps REAL,
	net_rx_bps REAL,
	net_tx_bps REAL,
	storage_used_bytes INTEGER,
	storage_total_bytes INTEGER
);
CREATE INDEX IF NOT EXISTS idx_metrics_host_ts ON metric_samples_host(host_id, ts);

CREATE TABLE IF NOT EXISTS metric_samples_instance (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	workload_kind TEXT NOT NULL CHECK(workload_kind IN ('vm', 'container', 'oci')),
	ts INTEGER NOT NULL,
	cpu_pct REAL,
	mem_used_bytes INTEGER,
	mem_limit_bytes INTEGER,
	disk_read_iops REAL,
	disk_write_iops REAL,
	disk_read_bps REAL,
	disk_write_bps REAL,
	net_rx_bps REAL,
	net_tx_bps REAL,
	root_used_bytes INTEGER
);
CREATE INDEX IF NOT EXISTS idx_metrics_inst_ts ON metric_samples_instance(host_id, project, instance_name, ts);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	user_id INTEGER,
	username TEXT NOT NULL,
	action TEXT NOT NULL,
	target_type TEXT NOT NULL,
	target_id TEXT NOT NULL,
	details_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL,
	prev_hash TEXT NOT NULL DEFAULT '',
	entry_hash TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_ts ON audit_logs(ts DESC);

CREATE TABLE IF NOT EXISTS oci_revisions (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	registry TEXT NOT NULL,
	repository TEXT NOT NULL,
	tag TEXT NOT NULL,
	manifest_digest TEXT NOT NULL DEFAULT '',
	platform TEXT NOT NULL DEFAULT 'linux/amd64',
	incus_fingerprint TEXT NOT NULL DEFAULT '',
	entrypoint TEXT NOT NULL DEFAULT '',
	env_keys_json TEXT NOT NULL DEFAULT '[]',
	volumes_json TEXT NOT NULL DEFAULT '[]',
	ports_json TEXT NOT NULL DEFAULT '[]',
	probe_url TEXT NOT NULL DEFAULT '',
	probe_status TEXT NOT NULL DEFAULT 'unknown',
	probe_checked_at DATETIME,
	probe_detail TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_oci_rev_host ON oci_revisions(host_id, project, instance_name);

CREATE TABLE IF NOT EXISTS compose_plans (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '',
	project TEXT NOT NULL DEFAULT 'default',
	raw_yaml TEXT NOT NULL,
	analysis_json TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('ready', 'needs_confirmation', 'blocked')),
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_compose_plans_created ON compose_plans(created_at DESC);

CREATE TABLE IF NOT EXISTS alert_rules (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	metric TEXT NOT NULL CHECK(metric IN ('host_unreachable', 'host_cpu_pct', 'host_mem_pct', 'storage_pool_pct', 'instance_stopped')),
	threshold REAL NOT NULL DEFAULT 0,
	duration_sec INTEGER NOT NULL DEFAULT 60,
	severity TEXT NOT NULL CHECK(severity IN ('warning', 'critical')),
	webhook_url TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS alert_events (
	id TEXT PRIMARY KEY,
	rule_id TEXT NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	target_name TEXT NOT NULL,
	severity TEXT NOT NULL,
	status TEXT NOT NULL CHECK(status IN ('firing', 'acknowledged', 'resolved')),
	message TEXT NOT NULL,
	value_str TEXT NOT NULL DEFAULT '',
	fired_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	acked_by TEXT NOT NULL DEFAULT '',
	acked_at DATETIME,
	resolved_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_alert_events_status ON alert_events(status, fired_at DESC);

CREATE TABLE IF NOT EXISTS replication_jobs (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	source_host_id TEXT NOT NULL,
	source_project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	target_host_id TEXT NOT NULL,
	target_project TEXT NOT NULL DEFAULT 'default',
	target_name TEXT NOT NULL,
	target_pool TEXT NOT NULL DEFAULT '',
	target_network TEXT NOT NULL DEFAULT '',
	instance_only INTEGER NOT NULL DEFAULT 0,
	interval_minutes INTEGER NOT NULL DEFAULT 1440,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'never',
	last_bytes INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS oidc_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	provider_name TEXT NOT NULL DEFAULT 'SSO (OIDC)',
	issuer_url TEXT NOT NULL DEFAULT '',
	client_id TEXT NOT NULL DEFAULT '',
	encrypted_client_secret TEXT NOT NULL DEFAULT '',
	redirect_url TEXT NOT NULL DEFAULT '',
	default_role TEXT NOT NULL DEFAULT 'viewer' CHECK(default_role IN ('admin', 'operator', 'viewer')),
	auto_create_users INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS system_backup_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	destination_type TEXT NOT NULL DEFAULT 'local' CHECK(destination_type IN ('local', 'sftp', 's3')),
	interval_hours INTEGER NOT NULL DEFAULT 24,
	keep_last INTEGER NOT NULL DEFAULT 14,
	local_path TEXT NOT NULL DEFAULT '/var/lib/incuscenter/backups',
	sftp_host TEXT NOT NULL DEFAULT '',
	sftp_user TEXT NOT NULL DEFAULT 'root',
	sftp_path TEXT NOT NULL DEFAULT '/var/backups/incuscenter',
	s3_endpoint TEXT NOT NULL DEFAULT '',
	s3_region TEXT NOT NULL DEFAULT 'us-east-1',
	s3_bucket TEXT NOT NULL DEFAULT '',
	s3_prefix TEXT NOT NULL DEFAULT 'incuscenter-backups/',
	s3_access_key TEXT NOT NULL DEFAULT '',
	encrypted_secret TEXT NOT NULL DEFAULT '',
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'never',
	last_file TEXT NOT NULL DEFAULT '',
	last_size_bytes INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tag_categories (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	cardinality TEXT NOT NULL DEFAULT 'single' CHECK(cardinality IN ('single', 'multi')),
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tags (
	id TEXT PRIMARY KEY,
	category_id TEXT NOT NULL REFERENCES tag_categories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	color TEXT NOT NULL DEFAULT '#0d9488',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(category_id, name)
);

CREATE TABLE IF NOT EXISTS object_tags (
	tag_id TEXT NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
	object_type TEXT NOT NULL,
	object_id TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (tag_id, object_type, object_id)
);
CREATE INDEX IF NOT EXISTS idx_object_tags_obj ON object_tags(object_type, object_id);

CREATE TABLE IF NOT EXISTS oci_registries (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	registry_url TEXT NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	encrypted_password TEXT NOT NULL DEFAULT '',
	project_scope TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS smtp_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	host TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 587,
	username TEXT NOT NULL DEFAULT '',
	encrypted_password TEXT NOT NULL DEFAULT '',
	from_address TEXT NOT NULL DEFAULT '',
	to_addresses TEXT NOT NULL DEFAULT '',
	use_tls INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS vapps (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	steps_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS enterprise_integrations (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL CHECK(kind IN ('redfish', 'kubernetes', 'truenas', 'linstor', 'ceph')),
	name TEXT NOT NULL UNIQUE,
	endpoint_url TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '',
	username TEXT NOT NULL DEFAULT '',
	encrypted_secret TEXT NOT NULL DEFAULT '',
	ca_cert_pem TEXT NOT NULL DEFAULT '',
	tls_skip_verify INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS oci_app_groups (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	registry TEXT NOT NULL DEFAULT 'docker.io',
	repository TEXT NOT NULL,
	tag TEXT NOT NULL DEFAULT 'latest',
	manifest_digest TEXT NOT NULL DEFAULT '',
	replicas INTEGER NOT NULL DEFAULT 2,
	network TEXT NOT NULL DEFAULT 'incusbr0',
	cpu_limit TEXT NOT NULL DEFAULT '1',
	memory_limit TEXT NOT NULL DEFAULT '512MiB',
	probe_url TEXT NOT NULL DEFAULT '',
	env_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_grants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	host_id TEXT NOT NULL DEFAULT '*',
	project TEXT NOT NULL DEFAULT '*',
	role TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(user_id, host_id, project),
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS storage_pool_groups (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	required_driver TEXT NOT NULL DEFAULT '',
	min_free_pct INTEGER NOT NULL DEFAULT 15,
	members_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS guest_scripts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	interpreter TEXT NOT NULL DEFAULT '/bin/sh',
	body TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS api_tokens (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	role TEXT NOT NULL,
	token_prefix TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at DATETIME,
	last_used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS webhooks (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	events TEXT NOT NULL DEFAULT '*',
	secret_enc BLOB,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_status TEXT NOT NULL DEFAULT 'never',
	last_fired_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS affinity_rules (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	rule_type TEXT NOT NULL, -- 'host_affinity' or 'anti_affinity'
	host_id TEXT NOT NULL DEFAULT '',
	instances_json TEXT NOT NULL DEFAULT '[]',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS workload_leases (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	owner TEXT NOT NULL,
	expires_at DATETIME NOT NULL,
	action_on_expiry TEXT NOT NULL DEFAULT 'stop', -- 'stop' or 'notify'
	status TEXT NOT NULL DEFAULT 'active',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, project, instance_name)
);

CREATE TABLE IF NOT EXISTS dr_runbooks (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	target_host_id TEXT NOT NULL,
	steps_json TEXT NOT NULL DEFAULT '[]',
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'never',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS fleet_service_policies (
	id TEXT PRIMARY KEY,
	service_name TEXT NOT NULL UNIQUE,
	desired_state TEXT NOT NULL DEFAULT 'active', -- 'active' or 'inactive'
	desired_enabled TEXT NOT NULL DEFAULT 'any',  -- 'enabled', 'disabled', or 'any'
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS fleet_firewall_rules (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	direction TEXT NOT NULL DEFAULT 'in',   -- 'in' or 'out'
	action TEXT NOT NULL DEFAULT 'allow',   -- 'allow' or 'deny'
	protocol TEXT NOT NULL DEFAULT 'tcp',   -- 'tcp', 'udp', 'any'
	port TEXT NOT NULL DEFAULT '',          -- e.g. '22', '443', '8000:8100'
	source_cidr TEXT NOT NULL DEFAULT '',   -- e.g. '10.0.0.0/8' or empty for any
	comment TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS metric_samples_power (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	integration_id TEXT NOT NULL,
	ts DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	watts REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_metric_samples_power_int_ts ON metric_samples_power(integration_id, ts DESC);

CREATE TABLE IF NOT EXISTS template_versions (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	template_name TEXT NOT NULL,
	version_tag TEXT NOT NULL,
	fingerprint TEXT NOT NULL,
	source_instance TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	approval_status TEXT NOT NULL DEFAULT 'pending', -- 'pending', 'approved', 'rejected'
	approved_by TEXT NOT NULL DEFAULT '',
	approved_at DATETIME,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS snapshot_hooks (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	fs_freeze INTEGER NOT NULL DEFAULT 1,
	pre_script TEXT NOT NULL DEFAULT '',
	post_script TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, project, instance_name)
);

CREATE TABLE IF NOT EXISTS placement_restrictions (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	project TEXT NOT NULL DEFAULT 'default',
	allowed_host_ids_json TEXT NOT NULL DEFAULT '[]',
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ha_policies (
	host_id TEXT PRIMARY KEY,
	enabled INTEGER NOT NULL DEFAULT 0,
	failover_host_id TEXT NOT NULL DEFAULT '',
	redfish_integration_id TEXT NOT NULL DEFAULT '',
	heartbeat_timeout_sec INTEGER NOT NULL DEFAULT 120,
	auto_fence INTEGER NOT NULL DEFAULT 0,
	proactive_evacuate INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS http_routes (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	domain TEXT NOT NULL UNIQUE,
	target_host_id TEXT NOT NULL,
	target_project TEXT NOT NULL DEFAULT 'default',
	target_instance TEXT NOT NULL,
	target_port INTEGER NOT NULL DEFAULT 80,
	enable_tls INTEGER NOT NULL DEFAULT 1,
	proxy_type TEXT NOT NULL DEFAULT 'caddy', -- 'caddy', 'nginx', 'traefik'
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS log_forwarders (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	target_type TEXT NOT NULL DEFAULT 'syslog', -- 'syslog' or 'loki'
	endpoint TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '', -- empty = all SSH hosts
	enabled INTEGER NOT NULL DEFAULT 1,
	last_status TEXT NOT NULL DEFAULT 'never',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS vmware_sources (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	url TEXT NOT NULL,
	username TEXT NOT NULL,
	password_enc TEXT NOT NULL DEFAULT '',
	insecure_tls INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS user_recovery_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	code_hash TEXT NOT NULL,
	used_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_recovery_codes_user ON user_recovery_codes(user_id);

CREATE TABLE IF NOT EXISTS totp_challenges (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	purpose TEXT NOT NULL CHECK(purpose IN ('verify', 'enroll')),
	pending_secret_enc TEXT NOT NULL DEFAULT '',
	expires_at DATETIME NOT NULL,
	ip_address TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_totp_challenges_expires ON totp_challenges(expires_at);

CREATE TABLE IF NOT EXISTS notification_channels (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	channel_type TEXT NOT NULL CHECK(channel_type IN (
		'smtp', 'webhook', 'discord', 'slack', 'teams',
		'telegram', 'matrix', 'rocketchat', 'gotify', 'ntfy', 'pushover'
	)),
	config_enc TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	rate_limit_per_min INTEGER NOT NULL DEFAULT 20,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS notification_subscriptions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	category TEXT NOT NULL,
	min_severity TEXT NOT NULL DEFAULT 'info',
	channel_ids_json TEXT NOT NULL DEFAULT '[]',
	quiet_hours_start TEXT NOT NULL DEFAULT '',
	quiet_hours_end TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(user_id, category)
);

CREATE TABLE IF NOT EXISTS notifications (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	category TEXT NOT NULL,
	severity TEXT NOT NULL DEFAULT 'info',
	title TEXT NOT NULL,
	message TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '',
	resource_type TEXT NOT NULL DEFAULT '',
	resource_name TEXT NOT NULL DEFAULT '',
	is_read INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_notifications_user_created ON notifications(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notifications_user_unread ON notifications(user_id, is_read);

CREATE TABLE IF NOT EXISTS notification_outbox (
	id TEXT PRIMARY KEY,
	channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
	notification_id TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending', 'sent', 'failed')),
	attempts INTEGER NOT NULL DEFAULT 0,
	next_retry_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	sent_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_notification_outbox_pending ON notification_outbox(status, next_retry_at);

CREATE TABLE IF NOT EXISTS tenants (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active', 'suspended')),
	contact_email TEXT NOT NULL DEFAULT '',
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tenant_projects (
	id TEXT PRIMARY KEY,
	tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
	incus_project TEXT NOT NULL,
	allowed_storage_pools_json TEXT NOT NULL DEFAULT '[]',
	allowed_networks_json TEXT NOT NULL DEFAULT '[]',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, incus_project)
);
CREATE INDEX IF NOT EXISTS idx_tenant_projects_tenant ON tenant_projects(tenant_id);

CREATE TABLE IF NOT EXISTS tenant_quotas (
	tenant_id INTEGER PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
	max_instances INTEGER NOT NULL DEFAULT 10,
	max_vcpu INTEGER NOT NULL DEFAULT 16,
	max_memory_mb INTEGER NOT NULL DEFAULT 32768,
	max_disk_gb INTEGER NOT NULL DEFAULT 250,
	max_snapshots INTEGER NOT NULL DEFAULT 50,
	max_backups INTEGER NOT NULL DEFAULT 20,
	max_public_ips INTEGER NOT NULL DEFAULT 4,
	allow_vms INTEGER NOT NULL DEFAULT 1,
	allow_containers INTEGER NOT NULL DEFAULT 1,
	allow_oci INTEGER NOT NULL DEFAULT 1,
	allow_ovn INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS tenant_invitations (
	id TEXT PRIMARY KEY,
	tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	email TEXT NOT NULL,
	role TEXT NOT NULL CHECK(role IN ('tenant_admin', 'tenant_user')),
	token_hash TEXT NOT NULL UNIQUE,
	invited_by TEXT NOT NULL DEFAULT '',
	expires_at DATETIME NOT NULL,
	accepted_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_tenant_invitations_tenant ON tenant_invitations(tenant_id);

CREATE TABLE IF NOT EXISTS tenant_oidc_providers (
	id TEXT PRIMARY KEY,
	tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	issuer_url TEXT NOT NULL,
	client_id TEXT NOT NULL,
	client_secret_enc TEXT NOT NULL DEFAULT '',
	scopes TEXT NOT NULL DEFAULT 'openid profile email',
	default_role TEXT NOT NULL DEFAULT 'tenant_user' CHECK(default_role IN ('tenant_admin', 'tenant_user')),
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS service_catalog_items (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	category TEXT NOT NULL DEFAULT 'iaas' CHECK(category IN ('iaas', 'caas', 'paas', 'vps')),
	description TEXT NOT NULL DEFAULT '',
	workload_type TEXT NOT NULL DEFAULT 'container' CHECK(workload_type IN ('vm', 'container', 'oci', 'compose')),
	image_source TEXT NOT NULL DEFAULT 'images:ubuntu/24.04',
	compose_yaml TEXT NOT NULL DEFAULT '',
	vcpu INTEGER NOT NULL DEFAULT 2,
	memory_mb INTEGER NOT NULL DEFAULT 2048,
	disk_gb INTEGER NOT NULL DEFAULT 20,
	monthly_price_cents INTEGER NOT NULL DEFAULT 0,
	hourly_price_cents INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS billing_rate_cards (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	currency TEXT NOT NULL DEFAULT 'EUR',
	vcpu_per_hour_cents REAL NOT NULL DEFAULT 1.0,
	ram_gb_per_hour_cents REAL NOT NULL DEFAULT 0.5,
	disk_gb_per_month_cents REAL NOT NULL DEFAULT 10.0,
	gpu_per_hour_cents REAL NOT NULL DEFAULT 50.0,
	public_ip_per_month_cents REAL NOT NULL DEFAULT 200.0,
	backup_gb_per_month_cents REAL NOT NULL DEFAULT 5.0,
	charge_stopped_compute INTEGER NOT NULL DEFAULT 0,
	is_default INTEGER NOT NULL DEFAULT 0,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS usage_ledger (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	period_hour TEXT NOT NULL,
	tenant_id INTEGER NOT NULL DEFAULT 0,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL,
	instance_name TEXT NOT NULL,
	workload_type TEXT NOT NULL DEFAULT 'container',
	status TEXT NOT NULL DEFAULT 'Running',
	vcpu_allocated INTEGER NOT NULL DEFAULT 1,
	ram_mb_allocated INTEGER NOT NULL DEFAULT 1024,
	disk_gb_allocated INTEGER NOT NULL DEFAULT 10,
	gpu_count INTEGER NOT NULL DEFAULT 0,
	cost_cents REAL NOT NULL DEFAULT 0,
	recorded_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(period_hour, host_id, project, instance_name)
);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_tenant_hour ON usage_ledger(tenant_id, period_hour);

CREATE TABLE IF NOT EXISTS invoices (
	id TEXT PRIMARY KEY,
	invoice_number TEXT NOT NULL UNIQUE,
	tenant_id INTEGER NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
	period_start TEXT NOT NULL,
	period_end TEXT NOT NULL,
	currency TEXT NOT NULL DEFAULT 'EUR',
	subtotal_cents INTEGER NOT NULL DEFAULT 0,
	tax_percent REAL NOT NULL DEFAULT 21.0,
	tax_cents INTEGER NOT NULL DEFAULT 0,
	total_cents INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'draft' CHECK(status IN ('draft', 'issued', 'paid', 'void')),
	issued_at DATETIME,
	due_at DATETIME,
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_invoices_tenant ON invoices(tenant_id, created_at DESC);

CREATE TABLE IF NOT EXISTS invoice_lines (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	invoice_id TEXT NOT NULL REFERENCES invoices(id) ON DELETE CASCADE,
	description TEXT NOT NULL,
	resource_type TEXT NOT NULL DEFAULT 'workload',
	quantity REAL NOT NULL DEFAULT 1,
	unit TEXT NOT NULL DEFAULT 'hours',
	unit_price_cents REAL NOT NULL DEFAULT 0,
	total_cents INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_invoice_lines_invoice ON invoice_lines(invoice_id);

CREATE TABLE IF NOT EXISTS federation_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	mode TEXT NOT NULL DEFAULT 'standalone' CHECK(mode IN ('standalone', 'hub', 'provider')),
	node_id TEXT NOT NULL DEFAULT '',
	node_name TEXT NOT NULL DEFAULT '',
	public_url TEXT NOT NULL DEFAULT '',
	region TEXT NOT NULL DEFAULT '',
	hub_url TEXT NOT NULL DEFAULT '',
	hub_public_key TEXT NOT NULL DEFAULT '',
	hub_fee_percent REAL NOT NULL DEFAULT 3.0,
	private_key_enc TEXT NOT NULL DEFAULT '',
	public_key TEXT NOT NULL DEFAULT '',
	registration_token_hash TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS federation_providers (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	region TEXT NOT NULL DEFAULT '',
	endpoint_url TEXT NOT NULL,
	public_key TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'online',
	manifest_json TEXT NOT NULL DEFAULT '{}',
	last_heartbeat_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS proxmox_imports (
	id TEXT PRIMARY KEY,
	filename TEXT NOT NULL,
	source_format TEXT NOT NULL,
	workload_type TEXT NOT NULL,
	target_host_id TEXT NOT NULL DEFAULT '',
	target_project TEXT NOT NULL DEFAULT 'default',
	target_name TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'inspected',
	message TEXT NOT NULL DEFAULT '',
	preview_json TEXT NOT NULL DEFAULT '{}',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME
);

CREATE TABLE IF NOT EXISTS backup_verify_policies (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	interval_hours INTEGER NOT NULL DEFAULT 168,
	test_restore INTEGER NOT NULL DEFAULT 1,
	target_pool TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS backup_verifications (
	id TEXT PRIMARY KEY,
	policy_id TEXT NOT NULL DEFAULT '',
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	backup_name TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	archive_entries INTEGER NOT NULL DEFAULT 0,
	integrity_ok INTEGER NOT NULL DEFAULT 0,
	test_restore INTEGER NOT NULL DEFAULT 0,
	restore_ok INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'running',
	message TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_backup_verifications_started ON backup_verifications(started_at DESC);

CREATE TABLE IF NOT EXISTS automation_ssh_keys (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	public_key TEXT NOT NULL,
	fingerprint TEXT NOT NULL DEFAULT '',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS automation_scripts (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	interpreter TEXT NOT NULL DEFAULT '/bin/sh',
	body TEXT NOT NULL,
	timeout_sec INTEGER NOT NULL DEFAULT 300,
	created_by TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS automation_runs (
	id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	ref_id TEXT NOT NULL DEFAULT '',
	ref_name TEXT NOT NULL DEFAULT '',
	target_count INTEGER NOT NULL DEFAULT 0,
	success_count INTEGER NOT NULL DEFAULT 0,
	failure_count INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'running',
	results_json TEXT NOT NULL DEFAULT '[]',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_automation_runs_created ON automation_runs(created_at DESC);

CREATE TABLE IF NOT EXISTS traffic_quotas (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	monthly_gb INTEGER NOT NULL DEFAULT 1000,
	direction TEXT NOT NULL DEFAULT 'both' CHECK(direction IN ('both', 'egress', 'ingress')),
	action TEXT NOT NULL DEFAULT 'warn' CHECK(action IN ('warn', 'stop', 'throttle')),
	throttle_mbit INTEGER NOT NULL DEFAULT 10,
	warn_percent INTEGER NOT NULL DEFAULT 80,
	enforced_month TEXT NOT NULL DEFAULT '',
	warned_month TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, project, instance_name)
);

CREATE TABLE IF NOT EXISTS traffic_usage (
	month TEXT NOT NULL,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	rx_bytes DOUBLE PRECISION NOT NULL DEFAULT 0,
	tx_bytes DOUBLE PRECISION NOT NULL DEFAULT 0,
	last_ts INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(month, host_id, project, instance_name)
);

CREATE TABLE IF NOT EXISTS port_forwards (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	protocol TEXT NOT NULL DEFAULT 'tcp' CHECK(protocol IN ('tcp', 'udp')),
	host_port INTEGER NOT NULL,
	guest_port INTEGER NOT NULL,
	listen_address TEXT NOT NULL DEFAULT '0.0.0.0',
	description TEXT NOT NULL DEFAULT '',
	device_name TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, protocol, listen_address, host_port)
);

CREATE TABLE IF NOT EXISTS ipam_pools (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	provider_profile TEXT NOT NULL DEFAULT 'standard',
	cidr TEXT NOT NULL,
	gateway TEXT NOT NULL DEFAULT '',
	ip_version INTEGER NOT NULL DEFAULT 4 CHECK(ip_version IN (4, 6)),
	host_id TEXT NOT NULL DEFAULT '',
	parent_interface TEXT NOT NULL DEFAULT 'eth0',
	incus_network TEXT NOT NULL DEFAULT 'incusbr0',
	cooldown_minutes INTEGER NOT NULL DEFAULT 60,
	dns_servers TEXT NOT NULL DEFAULT '1.1.1.1, 8.8.8.8',
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ipam_allocations (
	id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL REFERENCES ipam_pools(id) ON DELETE CASCADE,
	ip_address TEXT NOT NULL,
	vmac TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'free' CHECK(status IN ('free', 'allocated', 'cooldown', 'reserved')),
	host_id TEXT NOT NULL DEFAULT '',
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL DEFAULT '',
	tenant_id INTEGER NOT NULL DEFAULT 0,
	allocated_at DATETIME,
	released_at DATETIME,
	cooldown_until DATETIME,
	notes TEXT NOT NULL DEFAULT '',
	UNIQUE(pool_id, ip_address)
);
CREATE INDEX IF NOT EXISTS idx_ipam_alloc_pool_status ON ipam_allocations(pool_id, status);

CREATE TABLE IF NOT EXISTS host_overcommit_policies (
	host_id TEXT PRIMARY KEY,
	cpu_ratio REAL NOT NULL DEFAULT 1.0,
	ram_ratio REAL NOT NULL DEFAULT 1.0,
	storage_ratio REAL NOT NULL DEFAULT 1.0,
	notes TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS placement_affinity_rules (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL CHECK(kind IN ('vm_affinity', 'vm_anti_affinity', 'host_affinity', 'host_anti_affinity')),
	instances_json TEXT NOT NULL DEFAULT '[]',
	host_ids_json TEXT NOT NULL DEFAULT '[]',
	enforced INTEGER NOT NULL DEFAULT 1,
	enabled INTEGER NOT NULL DEFAULT 1,
	notes TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS ha_admission_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	reserved_host_failures INTEGER NOT NULL DEFAULT 1,
	cpu_reserve_pct INTEGER NOT NULL DEFAULT 15,
	ram_reserve_pct INTEGER NOT NULL DEFAULT 15,
	enforce_on_create INTEGER NOT NULL DEFAULT 0,
	enforce_on_evacuate INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS cluster_upgrade_runs (
	id TEXT PRIMARY KEY,
	cluster_host_id TEXT NOT NULL,
	strategy TEXT NOT NULL DEFAULT 'rolling_maintenance' CHECK(strategy IN ('incusos_update', 'rolling_maintenance', 'package_upgrade')),
	target_channel TEXT NOT NULL DEFAULT 'stable',
	members_json TEXT NOT NULL DEFAULT '[]',
	current_member TEXT NOT NULL DEFAULT '',
	current_step TEXT NOT NULL DEFAULT 'preflight',
	status TEXT NOT NULL DEFAULT 'running' CHECK(status IN ('running', 'paused', 'completed', 'failed', 'aborted')),
	dry_run INTEGER NOT NULL DEFAULT 0,
	log_json TEXT NOT NULL DEFAULT '[]',
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_cluster_upgrade_runs_created ON cluster_upgrade_runs(created_at DESC);

CREATE TABLE IF NOT EXISTS host_profiles (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	desired_incus_config_json TEXT NOT NULL DEFAULT '{}',
	required_networks_json TEXT NOT NULL DEFAULT '[]',
	required_storage_pools_json TEXT NOT NULL DEFAULT '[]',
	required_profiles_json TEXT NOT NULL DEFAULT '[]',
	attached_host_ids_json TEXT NOT NULL DEFAULT '[]',
	auto_remediate INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS host_profile_compliance (
	profile_id TEXT NOT NULL REFERENCES host_profiles(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	compliant INTEGER NOT NULL DEFAULT 0,
	drift_items_json TEXT NOT NULL DEFAULT '[]',
	checked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	remediated_at DATETIME,
	PRIMARY KEY(profile_id, host_id)
);

CREATE TABLE IF NOT EXISTS storage_policies (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	tier TEXT NOT NULL DEFAULT 'silver-zfs',
	required_drivers_json TEXT NOT NULL DEFAULT '[]',
	min_free_gb INTEGER NOT NULL DEFAULT 0,
	max_iops_read INTEGER NOT NULL DEFAULT 0,
	max_iops_write INTEGER NOT NULL DEFAULT 0,
	max_mbps_read INTEGER NOT NULL DEFAULT 0,
	max_mbps_write INTEGER NOT NULL DEFAULT 0,
	require_encryption INTEGER NOT NULL DEFAULT 0,
	require_replication INTEGER NOT NULL DEFAULT 0,
	enforced INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS instance_storage_policies (
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	policy_id TEXT NOT NULL REFERENCES storage_policies(id) ON DELETE CASCADE,
	compliant INTEGER NOT NULL DEFAULT 1,
	violations_json TEXT NOT NULL DEFAULT '[]',
	last_checked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(host_id, project, instance_name)
);

CREATE TABLE IF NOT EXISTS drs_scheduler_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	automation_level TEXT NOT NULL DEFAULT 'partially_automated' CHECK(automation_level IN ('manual', 'partially_automated', 'fully_automated')),
	interval_minutes INTEGER NOT NULL DEFAULT 15,
	migration_mode TEXT NOT NULL DEFAULT 'auto' CHECK(migration_mode IN ('live', 'auto', 'cold')),
	imbalance_threshold_pct INTEGER NOT NULL DEFAULT 15,
	max_migrations_per_cycle INTEGER NOT NULL DEFAULT 2,
	cooldown_minutes INTEGER NOT NULL DEFAULT 30,
	respect_ha_admission INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_summary TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS drs_run_history (
	id TEXT PRIMARY KEY,
	trigger_source TEXT NOT NULL DEFAULT 'scheduled',
	automation_level TEXT NOT NULL DEFAULT 'partially_automated',
	proposals_count INTEGER NOT NULL DEFAULT 0,
	executed_count INTEGER NOT NULL DEFAULT 0,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	details_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_drs_run_history_created ON drs_run_history(created_at DESC);

CREATE TABLE IF NOT EXISTS vmotion_guardrails_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	max_concurrent_per_host INTEGER NOT NULL DEFAULT 2,
	require_encrypted_transport INTEGER NOT NULL DEFAULT 1,
	cpu_baseline_mode TEXT NOT NULL DEFAULT 'warn' CHECK(cpu_baseline_mode IN ('off', 'warn', 'enforce')),
	evc_cpu_model TEXT NOT NULL DEFAULT 'x86-64-v3',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

// SchemaMigration represents a single forward-only versioned database migration.
type SchemaMigration struct {
	Version int
	Name    string
	Apply   func(conn *sql.DB) error
}

// schemaMigrations is the ordered, forward-only migration registry.
// IMPORTANT: schemaSQL (Version 1) is FROZEN. Never modify schemaSQL or reorder applied migrations;
// any future schema change MUST be appended as Version 3+ (and mirrored in migratePostgres).
var schemaMigrations = []SchemaMigration{
	{
		Version: 1,
		Name:    "0001_baseline_v0_5_schema",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(schemaSQL); err != nil {
				return err
			}
			return nil
		},
	},
	{
		Version: 2,
		Name:    "0002_legacy_columns_and_tenant_roles",
		Apply: func(conn *sql.DB) error {
			// Idempotent column additions for pre-v0.4 databases; ignore "duplicate column" only.
			alterStmts := []string{
				`ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0`,
				`ALTER TABLE users ADD COLUMN totp_secret_enc TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE users ADD COLUMN totp_enrolled_at DATETIME`,
				`ALTER TABLE users ADD COLUMN tenant_id INTEGER`,
				`ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE audit_logs ADD COLUMN prev_hash TEXT NOT NULL DEFAULT ''`,
				`ALTER TABLE audit_logs ADD COLUMN entry_hash TEXT NOT NULL DEFAULT ''`,
			}
			for _, stmt := range alterStmts {
				if _, err := conn.Exec(stmt); err != nil {
					msg := strings.ToLower(err.Error())
					if !strings.Contains(msg, "duplicate column") && !strings.Contains(msg, "already exists") {
						return fmt.Errorf("migration 0002 (%s): %w", stmt, err)
					}
				}
			}
			// Upgrade legacy SQLite users CHECK constraint if it doesn't yet permit tenant_admin/tenant_user.
			var tblSQL string
			if err := conn.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='users'`).Scan(&tblSQL); err == nil {
				if tblSQL != "" && !containsSubstring(tblSQL, "tenant_admin") {
					if err := upgradeUsersRoleConstraint(conn); err != nil {
						return err
					}
				}
			}
			return nil
		},
	},
	{
		Version: 3,
		Name:    "0003_users_oidc_sub",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(`ALTER TABLE users ADD COLUMN oidc_sub TEXT NOT NULL DEFAULT ''`); err != nil {
				msg := strings.ToLower(err.Error())
				if !strings.Contains(msg, "duplicate column") && !strings.Contains(msg, "already exists") {
					return fmt.Errorf("migration 0003: %w", err)
				}
			}
			return nil
		},
	},
	{
		Version: 4,
		Name:    "0004_v0_6_ha_resource_pools_sdrs",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(migration0004SQL); err != nil {
				return fmt.Errorf("migration 0004: %w", err)
			}
			return nil
		},
	},
	{Version: 5, Name: "0005_storage_moves", Apply: func(conn *sql.DB) error { _, err := conn.Exec(migration0005SQL); return err }},
	{Version: 6, Name: "0006_storage_drs_gain", Apply: func(conn *sql.DB) error {
		for name, def := range drsGainColumns {
			var n int
			if err := conn.QueryRow(`SELECT count(*) FROM pragma_table_info('storage_drs_config') WHERE name=?`, name).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				if _, err := conn.Exec("ALTER TABLE storage_drs_config ADD COLUMN " + name + " " + def); err != nil {
					return err
				}
			}
		}
		return nil
	}},
	{
		Version: 7,
		Name:    "0007_v0_7_sdn_ops_k8s",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(migration0007SQL); err != nil {
				return fmt.Errorf("migration 0007: %w", err)
			}
			return nil
		},
	},
	{
		Version: 8,
		Name:    "0008_v0_7_l7_lb_and_k8s_addons",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(migration0008SQL); err != nil {
				return fmt.Errorf("migration 0008: %w", err)
			}
			return nil
		},
	},
	{
		Version: 9,
		Name:    "0009_v0_8_parity",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(migration0009SQL); err != nil {
				return fmt.Errorf("migration 0009: %w", err)
			}
			if _, err := conn.Exec(`ALTER TABLE k8s_cluster_addons ADD COLUMN manifest_sha256 TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("migration 0009 addon digest column: %w", err)
			}
			return nil
		},
	},
	{
		Version: 10,
		Name:    "0010_v0_10_schedulers_and_backup_center",
		Apply: func(conn *sql.DB) error {
			if _, err := conn.Exec(migration0010SQL); err != nil {
				return fmt.Errorf("migration 0010: %w", err)
			}
			return nil
		},
	},
}

const migration0010SQL = `
CREATE TABLE IF NOT EXISTS autonomous_scheduler_policies (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	host_id TEXT NOT NULL,
	target_host_ids_json TEXT NOT NULL DEFAULT '[]',
	alias TEXT NOT NULL DEFAULT '',
	interval_minutes INTEGER NOT NULL DEFAULT 60,
	maintenance_window TEXT NOT NULL DEFAULT '',
	max_failures INTEGER NOT NULL DEFAULT 3,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	circuit_open INTEGER NOT NULL DEFAULT 0,
	fencing_confirmed INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'never',
	last_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS offhost_backup_policies (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	workload_kind TEXT NOT NULL DEFAULT 'container',
	target_type TEXT NOT NULL DEFAULT 'local_dir',
	target_path TEXT NOT NULL,
	s3_bucket TEXT NOT NULL DEFAULT '',
	s3_prefix TEXT NOT NULL DEFAULT '',
	interval_hours INTEGER NOT NULL DEFAULT 24,
	retention_count INTEGER NOT NULL DEFAULT 7,
	encrypt INTEGER NOT NULL DEFAULT 0,
	verify_restore INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT 'never',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS offhost_backup_runs (
	id TEXT PRIMARY KEY,
	policy_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	workload_kind TEXT NOT NULL DEFAULT 'container',
	artifact_path TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	encrypted INTEGER NOT NULL DEFAULT 0,
	verified INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'running',
	message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

const migration0008SQL = `
CREATE TABLE IF NOT EXISTS sdn_l7_load_balancers (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	vpc_id TEXT NOT NULL DEFAULT '',
	hostname TEXT NOT NULL,
	path_prefix TEXT NOT NULL DEFAULT '/',
	listen_port INTEGER NOT NULL DEFAULT 443,
	tls_enabled INTEGER NOT NULL DEFAULT 1,
	health_path TEXT NOT NULL DEFAULT '/health',
	health_interval_sec INTEGER NOT NULL DEFAULT 30,
	status TEXT NOT NULL DEFAULT 'unknown',
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS sdn_l7_backends (
	id TEXT PRIMARY KEY,
	lb_id TEXT NOT NULL REFERENCES sdn_l7_load_balancers(id) ON DELETE CASCADE,
	target_url TEXT NOT NULL,
	weight INTEGER NOT NULL DEFAULT 100,
	healthy INTEGER NOT NULL DEFAULT 0,
	last_status_code INTEGER NOT NULL DEFAULT 0,
	last_latency_ms INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	last_checked_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(lb_id, target_url)
);
CREATE INDEX IF NOT EXISTS idx_sdn_l7_backends_lb ON sdn_l7_backends(lb_id);

CREATE TABLE IF NOT EXISTS k8s_cluster_addons (
	id TEXT PRIMARY KEY,
	cluster_id TEXT NOT NULL REFERENCES k8s_managed_clusters(id) ON DELETE CASCADE,
	addon_name TEXT NOT NULL,
	category TEXT NOT NULL DEFAULT 'platform',
	version TEXT NOT NULL DEFAULT '',
	manifest_url TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'installing',
	status_message TEXT NOT NULL DEFAULT '',
	installed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(cluster_id, addon_name)
);
CREATE INDEX IF NOT EXISTS idx_k8s_cluster_addons_cluster ON k8s_cluster_addons(cluster_id);
`

const migration0009SQL = `
CREATE TABLE IF NOT EXISTS inventory_folders (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	parent_id TEXT NOT NULL DEFAULT '',
	location TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS inventory_folder_objects (
	id TEXT PRIMARY KEY,
	folder_id TEXT NOT NULL,
	host_id TEXT NOT NULL DEFAULT '',
	object_type TEXT NOT NULL,
	object_name TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(folder_id, host_id, object_type, object_name)
);

CREATE TABLE IF NOT EXISTS snapshot_schedules (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	interval_hours INTEGER NOT NULL DEFAULT 24,
	retain_count INTEGER NOT NULL DEFAULT 7,
	name_prefix TEXT NOT NULL DEFAULT 'sched',
	enabled INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	next_run_at DATETIME,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS dhcp_reservations (
	id TEXT PRIMARY KEY,
	host_id TEXT NOT NULL,
	network TEXT NOT NULL,
	mac TEXT NOT NULL,
	ipv4 TEXT NOT NULL,
	hostname TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, network, mac),
	UNIQUE(host_id, network, ipv4)
);

CREATE TABLE IF NOT EXISTS image_library_aliases (
	id TEXT PRIMARY KEY,
	alias TEXT NOT NULL UNIQUE,
	fingerprint TEXT NOT NULL,
	source_host_id TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS k8s_etcd_backups (
	id TEXT PRIMARY KEY,
	cluster_id TEXT NOT NULL,
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

const migration0007SQL = `
CREATE TABLE IF NOT EXISTS sdn_vpcs (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	tenant_id INTEGER NOT NULL DEFAULT 0,
	ovn_network TEXT NOT NULL DEFAULT '',
	ipv4_cidr TEXT NOT NULL DEFAULT '',
	ipv6_cidr TEXT NOT NULL DEFAULT '',
	uplink_network TEXT NOT NULL DEFAULT '',
	snat_enabled INTEGER NOT NULL DEFAULT 1,
	isolation_mode TEXT NOT NULL DEFAULT 'strict' CHECK(isolation_mode IN ('strict', 'peered')),
	status TEXT NOT NULL DEFAULT 'active',
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_sdn_vpcs_host_project ON sdn_vpcs(host_id, project);

CREATE TABLE IF NOT EXISTS sdn_vpc_peerings (
	id TEXT PRIMARY KEY,
	source_vpc_id TEXT NOT NULL REFERENCES sdn_vpcs(id) ON DELETE CASCADE,
	target_vpc_id TEXT NOT NULL REFERENCES sdn_vpcs(id) ON DELETE CASCADE,
	direction TEXT NOT NULL DEFAULT 'bidirectional' CHECK(direction IN ('bidirectional', 'egress_only')),
	allowed_cidrs TEXT NOT NULL DEFAULT '[]',
	action TEXT NOT NULL DEFAULT 'allow' CHECK(action IN ('allow', 'deny')),
	status TEXT NOT NULL DEFAULT 'active',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(source_vpc_id, target_vpc_id)
);

CREATE TABLE IF NOT EXISTS sdn_acl_rules (
	id TEXT PRIMARY KEY,
	vpc_id TEXT NOT NULL REFERENCES sdn_vpcs(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	direction TEXT NOT NULL DEFAULT 'ingress' CHECK(direction IN ('ingress', 'egress')),
	priority INTEGER NOT NULL DEFAULT 100,
	action TEXT NOT NULL DEFAULT 'allow' CHECK(action IN ('allow', 'drop', 'reject')),
	protocol TEXT NOT NULL DEFAULT 'any' CHECK(protocol IN ('any', 'tcp', 'udp', 'icmp')),
	source_cidr TEXT NOT NULL DEFAULT '0.0.0.0/0',
	destination_cidr TEXT NOT NULL DEFAULT '0.0.0.0/0',
	port_range TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_sdn_acl_rules_vpc ON sdn_acl_rules(vpc_id, direction, priority);

CREATE TABLE IF NOT EXISTS k8s_managed_clusters (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	tenant_id INTEGER NOT NULL DEFAULT 0,
	distro TEXT NOT NULL DEFAULT 'k3s' CHECK(distro IN ('k3s', 'talos')),
	k8s_version TEXT NOT NULL DEFAULT 'v1.31.4+k3s1',
	control_plane_count INTEGER NOT NULL DEFAULT 1,
	worker_count INTEGER NOT NULL DEFAULT 2,
	vm_cpu INTEGER NOT NULL DEFAULT 2,
	vm_memory_mb INTEGER NOT NULL DEFAULT 2048,
	vm_disk_gb INTEGER NOT NULL DEFAULT 20,
	network_name TEXT NOT NULL DEFAULT '',
	storage_pool TEXT NOT NULL DEFAULT '',
	cluster_group TEXT NOT NULL DEFAULT '',
	api_endpoint TEXT NOT NULL DEFAULT '',
	join_token_enc TEXT NOT NULL DEFAULT '',
	kubeconfig_enc TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'provisioning',
	status_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_k8s_managed_clusters_host ON k8s_managed_clusters(host_id, project);

CREATE TABLE IF NOT EXISTS k8s_managed_nodes (
	id TEXT PRIMARY KEY,
	cluster_id TEXT NOT NULL REFERENCES k8s_managed_clusters(id) ON DELETE CASCADE,
	instance_name TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'worker' CHECK(role IN ('control-plane', 'worker')),
	node_pool TEXT NOT NULL DEFAULT 'default',
	cluster_member TEXT NOT NULL DEFAULT '',
	k8s_version TEXT NOT NULL DEFAULT '',
	ip_address TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'provisioning',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(cluster_id, instance_name)
);
CREATE INDEX IF NOT EXISTS idx_k8s_managed_nodes_cluster ON k8s_managed_nodes(cluster_id, role);
`

var drsGainColumns = map[string]string{
	"min_iops_gain_absolute": "DOUBLE PRECISION NOT NULL DEFAULT 50",
	"min_iops_gain_pct":      "DOUBLE PRECISION NOT NULL DEFAULT 5",
}

const migration0005SQL = `
CREATE TABLE IF NOT EXISTS storage_moves (
 workload TEXT PRIMARY KEY, source_path TEXT NOT NULL, target_path TEXT NOT NULL,
 owner TEXT NOT NULL, reserved_bytes BIGINT NOT NULL, expires_at BIGINT NOT NULL, completed_at BIGINT NOT NULL DEFAULT 0
);
`

const migration0004SQL = `
CREATE TABLE IF NOT EXISTS ha_control_plane_leases (
	lease_name TEXT PRIMARY KEY,
	holder_id TEXT NOT NULL,
	holder_hostname TEXT NOT NULL DEFAULT '',
	holder_endpoint TEXT NOT NULL DEFAULT '',
	lease_epoch INTEGER NOT NULL DEFAULT 1,
	acquired_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	renewed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS ha_control_plane_peers (
	node_id TEXT PRIMARY KEY,
	hostname TEXT NOT NULL DEFAULT '',
	api_url TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL DEFAULT 'standby',
	version TEXT NOT NULL DEFAULT '',
	db_driver TEXT NOT NULL DEFAULT 'sqlite',
	last_heartbeat_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS resource_pools (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	parent_id TEXT NOT NULL DEFAULT '',
	host_id TEXT NOT NULL DEFAULT '',
	cpu_reservation INTEGER NOT NULL DEFAULT 0,
	cpu_limit INTEGER NOT NULL DEFAULT 0,
	cpu_shares INTEGER NOT NULL DEFAULT 1000,
	memory_reservation_mb INTEGER NOT NULL DEFAULT 0,
	memory_limit_mb INTEGER NOT NULL DEFAULT 0,
	memory_shares INTEGER NOT NULL DEFAULT 1000,
	expandable_reservation INTEGER NOT NULL DEFAULT 1,
	description TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS resource_pool_members (
	id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL,
	host_id TEXT NOT NULL,
	project TEXT NOT NULL DEFAULT 'default',
	instance_name TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(host_id, project, instance_name)
);
CREATE INDEX IF NOT EXISTS idx_resource_pool_members_pool ON resource_pool_members(pool_id);

CREATE TABLE IF NOT EXISTS storage_drs_config (
	id INTEGER PRIMARY KEY CHECK(id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	automation_level TEXT NOT NULL DEFAULT 'partially_automated' CHECK(automation_level IN ('manual', 'partially_automated', 'fully_automated')),
	interval_minutes INTEGER NOT NULL DEFAULT 30,
	space_threshold_pct INTEGER NOT NULL DEFAULT 80,
	imbalance_threshold_pct INTEGER NOT NULL DEFAULT 15,
	io_latency_threshold_iops INTEGER NOT NULL DEFAULT 500,
	max_migrations_per_cycle INTEGER NOT NULL DEFAULT 2,
	cooldown_minutes INTEGER NOT NULL DEFAULT 60,
	respect_spbm INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_summary TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS storage_drs_run_history (
	id TEXT PRIMARY KEY,
	trigger_source TEXT NOT NULL DEFAULT 'scheduled',
	automation_level TEXT NOT NULL DEFAULT 'partially_automated',
	proposals_count INTEGER NOT NULL DEFAULT 0,
	executed_count INTEGER NOT NULL DEFAULT 0,
	skipped_count INTEGER NOT NULL DEFAULT 0,
	details_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_storage_drs_run_history_created ON storage_drs_run_history(created_at DESC);
`

// SchemaVersion returns the highest applied migration version recorded in schema_migrations.
func SchemaVersion(conn *sql.DB) (int, error) {
	var ver sql.NullInt64
	if err := conn.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&ver); err != nil {
		return 0, err
	}
	if !ver.Valid {
		return 0, nil
	}
	return int(ver.Int64), nil
}

func migrate(conn *sql.DB) error {
	if _, err := conn.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	applied := map[int]bool{}
	rows, err := conn.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err == nil {
			applied[v] = true
		}
	}
	_ = rows.Close()

	for _, m := range schemaMigrations {
		if applied[m.Version] {
			continue
		}
		if err := m.Apply(conn); err != nil {
			return fmt.Errorf("apply migration %d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := conn.Exec(
			`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`,
			m.Version, m.Name,
		); err != nil {
			return fmt.Errorf("record migration %d (%s): %w", m.Version, m.Name, err)
		}
	}
	return nil
}

func containsSubstring(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func upgradeUsersRoleConstraint(conn *sql.DB) error {
	_, _ = conn.Exec(`PRAGMA foreign_keys = OFF`)
	defer func() { _, _ = conn.Exec(`PRAGMA foreign_keys = ON`) }()
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	stmts := []string{
		`CREATE TABLE users_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('admin', 'operator', 'viewer', 'tenant_admin', 'tenant_user')),
			is_active INTEGER NOT NULL DEFAULT 1,
			totp_enabled INTEGER NOT NULL DEFAULT 0,
			totp_secret_enc TEXT NOT NULL DEFAULT '',
			totp_enrolled_at DATETIME,
			tenant_id INTEGER,
			email TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			last_login_at DATETIME
		)`,
		`INSERT INTO users_new (id, username, display_name, password_hash, role, is_active, totp_enabled, totp_secret_enc, totp_enrolled_at, tenant_id, email, created_at, last_login_at)
		 SELECT id, username, display_name, password_hash, role, is_active, COALESCE(totp_enabled,0), COALESCE(totp_secret_enc,''), totp_enrolled_at, tenant_id, COALESCE(email,''), created_at, last_login_at FROM users`,
		`DROP TABLE users`,
		`ALTER TABLE users_new RENAME TO users`,
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("upgrade users table: %w", err)
		}
	}
	return tx.Commit()
}
