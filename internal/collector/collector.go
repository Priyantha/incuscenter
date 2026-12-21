// Package collector manages host connectors, caches live multi-host inventory,
// polls Incus /1.0/metrics into SQLite time-series tables, and enforces retention.
package collector

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

// HostSnapshot holds the most recent inventory collected for a single Incus host.
type HostSnapshot struct {
	Host               incus.HostRecord      `json:"host"`
	ServerInfo         *incus.ServerInfo     `json:"server_info,omitempty"`
	Resources          *incus.HostResources  `json:"resources,omitempty"`
	ClusterMembers     []incus.ClusterMember `json:"cluster_members,omitempty"`
	Projects           []incus.Project       `json:"projects"`
	IncompleteProjects []string              `json:"incomplete_projects,omitempty"`
	Instances          []incus.Instance      `json:"instances"`
	StoragePools       []incus.StoragePool   `json:"storage_pools"`
	Volumes            []incus.StorageVolume `json:"volumes"`
	Networks           []incus.Network       `json:"networks"`
	Profiles           []incus.Profile       `json:"profiles"`
	CollectedAt        *time.Time            `json:"collected_at,omitempty"`
	Error              string                `json:"error,omitempty"`
	IsIncusOS          bool               `json:"is_incus_os,omitempty"`
	IncusOSVersion     string             `json:"incus_os_version,omitempty"`
	IncusOSMetrics     map[string]float64 `json:"incus_os_metrics,omitempty"`
	// MetricsFailedMembers are online members whose /1.0/metrics?target= scrape
	// failed this poll. Their IOPS are withheld instead of treated as zero.
	MetricsFailedMembers []string `json:"metrics_failed_members,omitempty"`
}

// MetricPoint is a single time-series data point returned to the UI.
// Nullable fields serialize as JSON null so charts render gaps instead of fake zeros (AL03).
type MetricPoint struct {
	Timestamp         int64    `json:"ts"`
	CPUPct            *float64 `json:"cpu_pct"`
	MemUsedBytes      *int64   `json:"mem_used_bytes"`
	MemTotalBytes     *int64   `json:"mem_total_bytes"`
	DiskReadIOPS      *float64 `json:"disk_read_iops"`
	DiskWriteIOPS     *float64 `json:"disk_write_iops"`
	DiskReadBPS       *float64 `json:"disk_read_bps"`
	DiskWriteBPS      *float64 `json:"disk_write_bps"`
	NetRxBPS          *float64 `json:"net_rx_bps"`
	NetTxBPS          *float64 `json:"net_tx_bps"`
	StorageUsedBytes  *int64   `json:"storage_used_bytes,omitempty"`
	StorageTotalBytes *int64   `json:"storage_total_bytes,omitempty"`
}

type prevCounterRecord struct {
	ts   time.Time
	snap *incus.InstanceCounterSnapshot
}

// Manager coordinates host connectors, inventory snapshots, and periodic metric collection.
type Manager struct {
	db              *sql.DB
	vault           *crypto.Vault
	pollInterval    time.Duration
	metricRetention time.Duration
	demoOS          string

	mu           sync.RWMutex
	connectors   map[string]incus.Connector
	snapshots    map[string]*HostSnapshot
	prevCounters map[string]map[string]prevCounterRecord // hostID -> "project/name" -> prev
}

// NewManager initializes the collector Manager.
func NewManager(db *sql.DB, vault *crypto.Vault, pollInterval, metricRetention time.Duration) *Manager {
	return &Manager{
		db:              db,
		vault:           vault,
		pollInterval:    pollInterval,
		metricRetention: metricRetention,
		connectors:      make(map[string]incus.Connector),
		snapshots:       make(map[string]*HostSnapshot),
		prevCounters:    make(map[string]map[string]prevCounterRecord),
	}
}

// SetDemoOS configures the default simulated OS for demo hosts (ubuntu, debian, or incusos).
func (m *Manager) SetDemoOS(osName string) {
	m.mu.Lock()
	m.demoOS = strings.ToLower(strings.TrimSpace(osName))
	m.mu.Unlock()
}

// RegisterConnector injects a pre-built connector for a host ID (used for testing custom transports/SSH stubs).
func (m *Manager) RegisterConnector(hostID string, conn incus.Connector) {
	m.mu.Lock()
	m.connectors[hostID] = conn
	m.mu.Unlock()
}

// SeedDemoHosts inserts simulated incus01 and incus02 hosts if no hosts exist yet.
func (m *Manager) SeedDemoHosts(ctx context.Context) error {
	var count int
	if err := m.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	demoHosts := []incus.HostRecord{
		{
			ID:              "incus01-demo",
			Name:            "incus01.example.com",
			Location:        "DC-EU-West (Demo)",
			EnvironmentTag:  "production",
			Description:     "Simulated Incus 7.x LTS production host (system containers + OCI + VM)",
			TransportType:   incus.TransportDemo,
			Endpoint:        "demo://incus01.example.com",
			SocketPath:      "/var/lib/incus/unix.socket",
			PollIntervalSec: 15,
			Enabled:         true,
		},
		{
			ID:              "incus02-demo",
			Name:            "incus02.example.com",
			Location:        "DC-EU-West (Demo)",
			EnvironmentTag:  "staging",
			Description:     "Simulated Incus 7.x LTS staging host (system containers + OCI + VM)",
			TransportType:   incus.TransportDemo,
			Endpoint:        "demo://incus02.example.com",
			SocketPath:      "/var/lib/incus/unix.socket",
			PollIntervalSec: 15,
			Enabled:         true,
		},
	}

	for _, h := range demoHosts {
		if _, err := m.CreateHost(ctx, h, incus.HostCredentials{}); err != nil {
			return err
		}
		m.seedDemoHistory(ctx, h.ID, h.EnvironmentTag == "production-standby")
	}
	return nil
}

// Start begins background polling and retention cleanup until ctx is cancelled.
func (m *Manager) Start(ctx context.Context) {
	// Immediate first poll so data is ready right away.
	m.PollAll(ctx)

	ticker := time.NewTicker(m.pollInterval)
	cleanupTicker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	defer cleanupTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			m.CloseAll()
			return
		case <-ticker.C:
			m.PollAll(ctx)
		case <-cleanupTicker.C:
			m.cleanupOldMetrics(ctx)
		}
	}
}

// CloseAll closes all active host connectors cleanly.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, c := range m.connectors {
		_ = c.Close()
		delete(m.connectors, id)
	}
}

// ListHosts reads all configured hosts from SQLite.
func (m *Manager) ListHosts(ctx context.Context) ([]incus.HostRecord, error) {
	rows, err := m.db.QueryContext(ctx, `
		SELECT id, name, location, environment_tag, description, transport_type, endpoint,
		       ssh_user, ssh_host_key_fingerprint, tls_cert_fingerprint, encrypted_credentials,
		       socket_path, api_extensions_json, incus_version, status, last_seen_at, last_error,
		       poll_interval_sec, enabled, created_at
		FROM hosts ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var hosts []incus.HostRecord
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}

// GetHost fetches a single host by ID.
func (m *Manager) GetHost(ctx context.Context, id string) (*incus.HostRecord, error) {
	row := m.db.QueryRowContext(ctx, `
		SELECT id, name, location, environment_tag, description, transport_type, endpoint,
		       ssh_user, ssh_host_key_fingerprint, tls_cert_fingerprint, encrypted_credentials,
		       socket_path, api_extensions_json, incus_version, status, last_seen_at, last_error,
		       poll_interval_sec, enabled, created_at
		FROM hosts WHERE id = ?
	`, id)
	h, err := scanHost(row)
	if err != nil {
		return nil, err
	}
	return &h, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanHost(r rowScanner) (incus.HostRecord, error) {
	var h incus.HostRecord
	var transport, extJSON string
	var lastSeen sql.NullTime
	var enabled int
	if err := r.Scan(
		&h.ID, &h.Name, &h.Location, &h.EnvironmentTag, &h.Description,
		&transport, &h.Endpoint, &h.SSHUser, &h.SSHHostKeyFingerprint,
		&h.TLSCertFingerprint, &h.EncryptedCredentials, &h.SocketPath,
		&extJSON, &h.IncusVersion, &h.Status, &lastSeen, &h.LastError,
		&h.PollIntervalSec, &enabled, &h.CreatedAt,
	); err != nil {
		return h, err
	}
	h.TransportType = incus.TransportType(transport)
	h.Enabled = enabled == 1
	if lastSeen.Valid {
		t := lastSeen.Time
		h.LastSeenAt = &t
	}
	_ = json.Unmarshal([]byte(extJSON), &h.APIExtensions)
	if h.APIExtensions == nil {
		h.APIExtensions = []string{}
	}
	return h, nil
}

// CreateHost encrypts credentials, inserts the host into SQLite, and triggers an initial poll.
func (m *Manager) CreateHost(ctx context.Context, h incus.HostRecord, creds incus.HostCredentials) (*incus.HostRecord, error) {
	if h.ID == "" {
		id, err := crypto.RandomHex(8)
		if err != nil {
			return nil, err
		}
		h.ID = "host-" + id
	}
	if h.Location == "" {
		h.Location = "Default"
	}
	if h.EnvironmentTag == "" {
		h.EnvironmentTag = "production"
	}
	if h.SocketPath == "" {
		h.SocketPath = "/var/lib/incus/unix.socket"
	}
	if h.PollIntervalSec <= 0 {
		h.PollIntervalSec = 15
	}

	encCreds, err := m.encryptCreds(creds)
	if err != nil {
		return nil, err
	}
	enabledInt := 0
	if h.Enabled {
		enabledInt = 1
	}

	_, err = m.db.ExecContext(ctx, `
		INSERT INTO hosts (id, name, location, environment_tag, description, transport_type, endpoint,
		                   ssh_user, ssh_host_key_fingerprint, tls_cert_fingerprint, encrypted_credentials,
		                   socket_path, poll_interval_sec, enabled, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'unknown')
	`, h.ID, h.Name, h.Location, h.EnvironmentTag, h.Description, string(h.TransportType), h.Endpoint,
		h.SSHUser, h.SSHHostKeyFingerprint, h.TLSCertFingerprint, encCreds, h.SocketPath, h.PollIntervalSec, enabledInt)
	if err != nil {
		return nil, fmt.Errorf("insert host: %w", err)
	}
	return m.GetHost(ctx, h.ID)
}

// UpdateHost updates an existing host record, preserves existing credentials if none are supplied,
// and resets any cached connector so the updated settings take effect immediately.
func (m *Manager) UpdateHost(ctx context.Context, id string, h incus.HostRecord, creds incus.HostCredentials) (*incus.HostRecord, error) {
	existing, err := m.GetHost(ctx, id)
	if err != nil {
		return nil, err
	}
	if h.Location == "" {
		h.Location = "Default"
	}
	if h.EnvironmentTag == "" {
		h.EnvironmentTag = "production"
	}
	if h.SocketPath == "" {
		h.SocketPath = "/var/lib/incus/unix.socket"
	}
	if h.PollIntervalSec <= 0 {
		h.PollIntervalSec = existing.PollIntervalSec
		if h.PollIntervalSec <= 0 {
			h.PollIntervalSec = 15
		}
	}

	encCreds := existing.EncryptedCredentials
	if creds != (incus.HostCredentials{}) {
		encCreds, err = m.encryptCreds(creds)
		if err != nil {
			return nil, err
		}
	}

	enabledInt := 0
	if h.Enabled {
		enabledInt = 1
	}

	_, err = m.db.ExecContext(ctx, `
		UPDATE hosts
		SET name = ?, location = ?, environment_tag = ?, description = ?, transport_type = ?,
		    endpoint = ?, ssh_user = ?, ssh_host_key_fingerprint = ?, tls_cert_fingerprint = ?,
		    encrypted_credentials = ?, socket_path = ?, poll_interval_sec = ?, enabled = ?
		WHERE id = ?
	`, h.Name, h.Location, h.EnvironmentTag, h.Description, string(h.TransportType),
		h.Endpoint, h.SSHUser, h.SSHHostKeyFingerprint, h.TLSCertFingerprint,
		encCreds, h.SocketPath, h.PollIntervalSec, enabledInt, id)
	if err != nil {
		return nil, fmt.Errorf("update host: %w", err)
	}

	// Reset cached connector so updated endpoint/credentials are used on the next poll.
	m.mu.Lock()
	if c, ok := m.connectors[id]; ok {
		_ = c.Close()
		delete(m.connectors, id)
	}
	m.mu.Unlock()

	return m.GetHost(ctx, id)
}

// GetHostCredentials decrypts stored credentials for a host (used when probing during edits).
func (m *Manager) GetHostCredentials(ctx context.Context, id string) (incus.HostCredentials, error) {
	h, err := m.GetHost(ctx, id)
	if err != nil {
		return incus.HostCredentials{}, err
	}
	return m.decryptCreds(h.EncryptedCredentials)
}

// DeleteHost removes a host and closes its cached connector.
func (m *Manager) DeleteHost(ctx context.Context, id string) error {
	m.mu.Lock()
	if c, ok := m.connectors[id]; ok {
		_ = c.Close()
		delete(m.connectors, id)
	}
	delete(m.snapshots, id)
	delete(m.prevCounters, id)
	m.mu.Unlock()

	_, err := m.db.ExecContext(ctx, `DELETE FROM hosts WHERE id = ?`, id)
	return err
}

func (m *Manager) encryptCreds(creds incus.HostCredentials) (string, error) {
	if creds == (incus.HostCredentials{}) {
		return "", nil
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return "", err
	}
	return m.vault.Encrypt(raw)
}

func (m *Manager) decryptCreds(encoded string) (incus.HostCredentials, error) {
	var creds incus.HostCredentials
	if encoded == "" {
		return creds, nil
	}
	raw, err := m.vault.Decrypt(encoded)
	if err != nil {
		return creds, err
	}
	if err := json.Unmarshal(raw, &creds); err != nil {
		return creds, err
	}
	return creds, nil
}

// GetConnector returns or creates a Connector for the given host ID.
func (m *Manager) GetConnector(ctx context.Context, hostID string) (incus.Connector, *incus.HostRecord, error) {
	h, err := m.GetHost(ctx, hostID)
	if err != nil {
		return nil, nil, err
	}

	m.mu.RLock()
	conn, exists := m.connectors[hostID]
	m.mu.RUnlock()
	if exists {
		return conn, h, nil
	}

	var newConn incus.Connector
	switch h.TransportType {
	case incus.TransportDemo:
		demoOS := m.demoOS
		if idx := strings.Index(strings.ToLower(h.Endpoint), "os="); idx >= 0 {
			part := h.Endpoint[idx+3:]
			if amp := strings.IndexAny(part, "&/"); amp >= 0 {
				part = part[:amp]
			}
			if part != "" {
				demoOS = strings.ToLower(strings.TrimSpace(part))
			}
		}
		newConn = incus.NewDemoConnectorWithOS(h.Name, h.EnvironmentTag == "production" || h.EnvironmentTag == "production-standby", demoOS)
	case incus.TransportSSHUnix, incus.TransportMTLS:
		creds, err := m.decryptCreds(h.EncryptedCredentials)
		if err != nil {
			return nil, h, fmt.Errorf("decrypt host credentials: %w", err)
		}
		newConn, err = incus.NewHTTPConnector(*h, creds)
		if err != nil {
			return nil, h, err
		}
	default:
		return nil, h, fmt.Errorf("unknown transport %q", h.TransportType)
	}

	m.mu.Lock()
	m.connectors[hostID] = newConn
	m.mu.Unlock()
	return newConn, h, nil
}

// PollAll polls every enabled host concurrently.
func (m *Manager) PollAll(ctx context.Context) {
	hosts, err := m.ListHosts(ctx)
	if err != nil {
		log.Printf("collector: list hosts failed: %v", err)
		return
	}
	var wg sync.WaitGroup
	for _, h := range hosts {
		if !h.Enabled {
			continue
		}
		wg.Add(1)
		go func(host incus.HostRecord) {
			defer wg.Done()
			pollCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			m.PollHost(pollCtx, host.ID)
		}(h)
	}
	wg.Wait()
}

// PollHost refreshes inventory and metrics for a single host and persists time-series samples.
func (m *Manager) PollHost(ctx context.Context, hostID string) {
	conn, h, err := m.GetConnector(ctx, hostID)
	if err != nil {
		m.markHostError(ctx, hostID, err.Error())
		return
	}

	info, err := conn.GetServerInfo(ctx)
	if err != nil {
		m.markHostError(ctx, hostID, err.Error())
		return
	}

	prevSnap, _ := m.GetHostSnapshot(ctx, hostID)
	resources, _ := conn.GetResources(ctx)
	projects, _ := conn.ListProjects(ctx)
	var instances []incus.Instance
	var incompleteProjects []string
	if len(projects) > 0 {
		seenInst := map[string]bool{}
		for _, proj := range projects {
			pInsts, pErr := conn.ListInstances(ctx, proj.Name)
			if pErr != nil {
				incompleteProjects = append(incompleteProjects, proj.Name)
				// Preserve previously known instances for this project so a transient poll error
				// never drops measured tenant usage to zero and bypasses quotas.
				if prevSnap != nil {
					for _, oldInst := range prevSnap.Instances {
						oldProj := oldInst.Project
						if oldProj == "" {
							oldProj = "default"
						}
						if oldProj == proj.Name {
							key := oldProj + "/" + oldInst.Name
							if !seenInst[key] {
								seenInst[key] = true
								instances = append(instances, oldInst)
							}
						}
					}
				}
				continue
			}
			for _, inst := range pInsts {
				if inst.Project == "" {
					inst.Project = proj.Name
				}
				key := inst.Project + "/" + inst.Name
				if !seenInst[key] {
					seenInst[key] = true
					instances = append(instances, inst)
				}
			}
		}
	}
	if len(instances) == 0 && len(incompleteProjects) == 0 {
		instances, _ = conn.ListInstances(ctx, "")
	}
	pools, _ := conn.ListStoragePools(ctx)
	networks, _ := conn.ListNetworks(ctx)
	profiles, _ := conn.ListProfiles(ctx, "default")
	var clusterMembers []incus.ClusterMember
	if info.Environment.ServerClustered {
		if members, err := conn.ListClusterMembers(ctx); err == nil {
			clusterMembers = members
		}
	}

	var allVolumes []incus.StorageVolume
	for _, pool := range pools {
		if vols, err := conn.ListStorageVolumes(ctx, pool.Name); err == nil {
			allVolumes = append(allVolumes, vols...)
		}
	}

	// Fallback: backfill container/VM volume usage/quota from instance root disk state when available.
	instDiskByKey := make(map[string]struct{ used, total int64 }, len(instances))
	for _, inst := range instances {
		if inst.State != nil {
			if root, ok := inst.State.Disk["root"]; ok {
				proj := inst.Project
				if proj == "" {
					proj = "default"
				}
				instDiskByKey[proj+"/"+inst.Name] = struct{ used, total int64 }{used: root.Usage, total: root.Total}
			}
		}
	}
	for i := range allVolumes {
		if allVolumes[i].Type == "container" || allVolumes[i].Type == "virtual-machine" {
			proj := allVolumes[i].Project
			if proj == "" {
				proj = "default"
			}
			if d, ok := instDiskByKey[proj+"/"+allVolumes[i].Name]; ok {
				if allVolumes[i].UsageBytes == nil && d.used > 0 {
					u := d.used
					allVolumes[i].UsageBytes = &u
				}
				if allVolumes[i].QuotaBytes == nil && d.total > 0 {
					t := d.total
					allVolumes[i].QuotaBytes = &t
				}
			}
		}
	}

	// Enrich instances with config origins (OR10/IC03)
	for i := range instances {
		if len(instances[i].ConfigOrigins) == 0 {
			instances[i].ConfigOrigins = incus.ComputeConfigOrigins(&instances[i], profiles)
		}
	}

	now := time.Now().UTC()
	extBytes, _ := json.Marshal(info.APIExtensions)
	_, _ = m.db.ExecContext(ctx, `
		UPDATE hosts
		SET status = 'online', incus_version = ?, api_extensions_json = ?, last_seen_at = ?, last_error = ''
		WHERE id = ?
	`, info.Environment.ServerVersion, string(extBytes), now, hostID)

	h.Status = "online"
	h.IncusVersion = info.Environment.ServerVersion
	h.APIExtensions = info.APIExtensions
	h.LastSeenAt = &now
	h.LastError = ""

	var isIncusOS bool
	var incusOSVer string
	if osClient, ok := conn.(incus.IncusOSClient); ok {
		if osInfo, err := osClient.DetectIncusOS(ctx); err == nil && osInfo != nil && osInfo.IsIncusOS {
			isIncusOS = true
			incusOSVer = osInfo.OSVersion
		}
	}

	snap := &HostSnapshot{
		Host:               *h,
		ServerInfo:         info,
		Resources:          resources,
		ClusterMembers:     clusterMembers,
		Projects:           projects,
		IncompleteProjects: incompleteProjects,
		IsIncusOS:          isIncusOS,
		IncusOSVersion:     incusOSVer,
		Instances:          instances,
		StoragePools:       pools,
		Volumes:            allVolumes,
		Networks:           networks,
		Profiles:           profiles,
		CollectedAt:        &now,
	}

	m.mu.Lock()
	m.snapshots[hostID] = snap
	m.mu.Unlock()

	// Collect and store Prometheus metrics into SQLite.
	// On clustered Incus hosts, /1.0/metrics only emits metrics for the queried member unless ?target=<member> is passed.
	// Each member is parsed on its own. A workload that appears on two members during a live
	// move keeps the counters of the member that inventory says owns it; the copies are not added.
	var scrapes []metricScrape
	var failedMembers []string
	if len(clusterMembers) > 0 {
		if targeter, ok := conn.(interface {
			GetMetricsRawForTarget(context.Context, string) (string, error)
		}); ok {
			attempted := false
			for _, cm := range clusterMembers {
				if !strings.EqualFold(cm.Status, "Online") || strings.TrimSpace(cm.ServerName) == "" {
					continue
				}
				attempted = true
				part, mErr := targeter.GetMetricsRawForTarget(ctx, cm.ServerName)
				if mErr != nil {
					failedMembers = append(failedMembers, cm.ServerName)
					log.Printf("collector: metrics for host %s member %s: %v", hostID, cm.ServerName, mErr)
					continue
				}
				if part == "" {
					continue
				}
				scrapes = append(scrapes, metricScrape{member: cm.ServerName, raw: part})
			}
			if attempted {
				m.mu.Lock()
				snap.MetricsFailedMembers = failedMembers
				m.mu.Unlock()
			}
		}
	}
	if len(scrapes) == 0 && len(failedMembers) == 0 {
		if rm, err := conn.GetMetricsRaw(ctx); err == nil && rm != "" {
			scrapes = append(scrapes, metricScrape{raw: rm})
		}
	}
	if len(scrapes) > 0 {
		osMetrics := make(map[string]float64)
		for _, sc := range scrapes {
			for k, v := range incus.ParseIncusOSMetrics(sc.raw) {
				osMetrics[k] = v
			}
		}
		if len(osMetrics) > 0 {
			m.mu.Lock()
			if snap, ok := m.snapshots[hostID]; ok {
				snap.IncusOSMetrics = osMetrics
			}
			m.mu.Unlock()
		}
		m.ingestMetrics(ctx, hostID, now, resources, instances, pools, scrapes)
	}
}

func (m *Manager) markHostError(ctx context.Context, hostID, errMsg string) {
	_, _ = m.db.ExecContext(ctx, `UPDATE hosts SET status = 'unreachable', last_error = ? WHERE id = ?`, errMsg, hostID)
	m.mu.Lock()
	if snap, ok := m.snapshots[hostID]; ok {
		snap.Host.Status = "unreachable"
		snap.Host.LastError = errMsg
		snap.Error = errMsg
	}
	m.mu.Unlock()
}

// GetAllSnapshots returns the latest cached snapshot for every host (including unreachable ones with stale timestamps).
func (m *Manager) GetAllSnapshots(ctx context.Context) ([]HostSnapshot, error) {
	hosts, err := m.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]HostSnapshot, 0, len(hosts))
	for _, h := range hosts {
		if snap, ok := m.snapshots[h.ID]; ok {
			cp := *snap
			cp.Host = h
			out = append(out, cp)
		} else {
			out = append(out, HostSnapshot{
				Host:         h,
				Projects:     []incus.Project{},
				Instances:    []incus.Instance{},
				StoragePools: []incus.StoragePool{},
				Volumes:      []incus.StorageVolume{},
				Networks:     []incus.Network{},
				Profiles:     []incus.Profile{},
				Error:        h.LastError,
			})
		}
	}
	return out, nil
}

// GetHostSnapshot returns the latest cached snapshot for a single host.
func (m *Manager) GetHostSnapshot(ctx context.Context, hostID string) (*HostSnapshot, error) {
	h, err := m.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	snap, ok := m.snapshots[hostID]
	m.mu.RUnlock()
	if ok {
		cp := *snap
		cp.Host = *h
		return &cp, nil
	}
	return &HostSnapshot{
		Host:         *h,
		Projects:     []incus.Project{},
		Instances:    []incus.Instance{},
		StoragePools: []incus.StoragePool{},
		Volumes:      []incus.StorageVolume{},
		Networks:     []incus.Network{},
		Profiles:     []incus.Profile{},
		Error:        h.LastError,
	}, nil
}

// metricScrape is one member's /1.0/metrics body. Member is empty for a standalone host.
type metricScrape struct {
	member string
	raw    string
}

type parsedScrape struct {
	member string
	snaps  map[string]*incus.InstanceCounterSnapshot
}

// ownedCounter returns the series for the member that currently owns the workload.
// Counters seen on any other member during a live move are ignored, never added.
// An empty location is accepted only when exactly one member reported the workload.
func ownedCounter(location, key string, scrapes []parsedScrape) (string, *incus.InstanceCounterSnapshot) {
	location = strings.TrimSpace(location)
	if location != "" {
		for _, sc := range scrapes {
			if strings.EqualFold(sc.member, location) {
				if cur, ok := sc.snaps[key]; ok {
					return sc.member, cur
				}
			}
		}
		return "", nil
	}
	var member string
	var found *incus.InstanceCounterSnapshot
	n := 0
	for _, sc := range scrapes {
		if cur, ok := sc.snaps[key]; ok {
			n++
			member = sc.member
			found = cur
		}
	}
	if n == 1 {
		return member, found
	}
	return "", nil
}

func (m *Manager) ingestMetrics(ctx context.Context, hostID string, now time.Time, res *incus.HostResources, instances []incus.Instance, pools []incus.StoragePool, scrapes []metricScrape) {
	parsed := make([]parsedScrape, 0, len(scrapes))
	for _, sc := range scrapes {
		parsed = append(parsed, parsedScrape{member: sc.member, snaps: incus.ParsePrometheusMetrics(sc.raw)})
	}
	ts := now.Unix()

	instLookup := make(map[string]incus.Instance, len(instances))
	for _, inst := range instances {
		proj := inst.Project
		if proj == "" {
			proj = "default"
		}
		instLookup[proj+"/"+inst.Name] = inst
	}

	m.mu.Lock()
	prevMap := m.prevCounters[hostID]
	if prevMap == nil {
		prevMap = make(map[string]prevCounterRecord)
		m.prevCounters[hostID] = prevMap
	}

	var hostCPUSecDelta float64
	var hasCPU bool
	var hostReadIOPS, hostWriteIOPS, hostReadBPS, hostWriteBPS, hostNetRx, hostNetTx float64
	var hasDiskIOPS, hasDiskBPS, hasNet bool

	record := func(inst incus.Instance, member string, cur *incus.InstanceCounterSnapshot) {
		key := cur.Project + "/" + cur.Name
		prevKey := member + "/" + key
		prev, hasPrev := prevMap[prevKey]
		kind := inst.WorkloadKind
		if kind == "" {
			kind = incus.WorkloadContainer
		}
		var cpuPct, readIOPS, writeIOPS, readBPS, writeBPS, netRx, netTx *float64
		if hasPrev && prev.snap != nil {
			dt := now.Sub(prev.ts).Seconds()
			if dt > 0.5 {
				if cur.CPUSecondsTotal != nil && prev.snap.CPUSecondsTotal != nil {
					delta := *cur.CPUSecondsTotal - *prev.snap.CPUSecondsTotal
					if delta >= 0 {
						pct := (delta / dt) * 100.0
						cpuPct = &pct
						hostCPUSecDelta += delta
						hasCPU = true
					}
				}
				if cur.DiskReadsTotal != nil && prev.snap.DiskReadsTotal != nil {
					if r := rate(*cur.DiskReadsTotal, *prev.snap.DiskReadsTotal, dt); r != nil {
						readIOPS = r
						hostReadIOPS += *r
						hasDiskIOPS = true
					}
				}
				if cur.DiskWritesTotal != nil && prev.snap.DiskWritesTotal != nil {
					if r := rate(*cur.DiskWritesTotal, *prev.snap.DiskWritesTotal, dt); r != nil {
						writeIOPS = r
						hostWriteIOPS += *r
						hasDiskIOPS = true
					}
				}
				if cur.DiskReadBytes != nil && prev.snap.DiskReadBytes != nil {
					if r := rate(*cur.DiskReadBytes, *prev.snap.DiskReadBytes, dt); r != nil {
						readBPS = r
						hostReadBPS += *r
						hasDiskBPS = true
					}
				}
				if cur.DiskWriteBytes != nil && prev.snap.DiskWriteBytes != nil {
					if r := rate(*cur.DiskWriteBytes, *prev.snap.DiskWriteBytes, dt); r != nil {
						writeBPS = r
						hostWriteBPS += *r
						hasDiskBPS = true
					}
				}
				if cur.NetRxBytes != nil && prev.snap.NetRxBytes != nil {
					if r := rate(*cur.NetRxBytes, *prev.snap.NetRxBytes, dt); r != nil {
						netRx = r
						hostNetRx += *r
						hasNet = true
					}
				}
				if cur.NetTxBytes != nil && prev.snap.NetTxBytes != nil {
					if r := rate(*cur.NetTxBytes, *prev.snap.NetTxBytes, dt); r != nil {
						netTx = r
						hostNetTx += *r
						hasNet = true
					}
				}
			}
		}
		var memUsed, memLimit, rootUsed *int64
		if cur.MemTotalBytes != nil && cur.MemAvailBytes != nil {
			u := *cur.MemTotalBytes - *cur.MemAvailBytes
			if u < 0 {
				u = 0
			}
			memUsed = &u
			memLimit = cur.MemTotalBytes
		} else if inst.State != nil && inst.State.Memory.Usage > 0 {
			u := inst.State.Memory.Usage
			memUsed = &u
			if inst.State.Memory.Total > 0 {
				tot := inst.State.Memory.Total
				memLimit = &tot
			}
		}
		if inst.State != nil {
			if rootDisk, ok := inst.State.Disk["root"]; ok && rootDisk.Usage > 0 {
				u := rootDisk.Usage
				rootUsed = &u
			}
		}
		_, _ = m.db.ExecContext(ctx, `
			INSERT INTO metric_samples_instance
				(host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes,
				 disk_read_iops, disk_write_iops, disk_read_bps, disk_write_bps, net_rx_bps, net_tx_bps, root_used_bytes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, hostID, cur.Project, cur.Name, string(kind), ts, cpuPct, memUsed, memLimit,
			readIOPS, writeIOPS, readBPS, writeBPS, netRx, netTx, rootUsed)
	}

	if len(instLookup) == 0 {
		seen := map[string]int{}
		for _, sc := range parsed {
			for key := range sc.snaps {
				seen[key]++
			}
		}
		for key, n := range seen {
			if n != 1 {
				continue
			}
			for _, sc := range parsed {
				if cur, ok := sc.snaps[key]; ok {
					record(incus.Instance{Project: cur.Project, Name: cur.Name}, sc.member, cur)
				}
			}
		}
	} else {
		for key, inst := range instLookup {
			member, cur := ownedCounter(inst.Location, key, parsed)
			if cur == nil {
				continue
			}
			record(inst, member, cur)
		}
	}
	for _, sc := range parsed {
		for key, cur := range sc.snaps {
			prevMap[sc.member+"/"+key] = prevCounterRecord{ts: now, snap: cur}
		}
	}
	m.mu.Unlock()

	// Persist host aggregate sample.
	var hostCPUPct *float64
	if hasCPU && res != nil && res.CPU.Total > 0 {
		pct := math.Min(100.0, (hostCPUSecDelta/(m.pollInterval.Seconds()*float64(res.CPU.Total)))*100.0)
		hostCPUPct = &pct
	}
	var memUsed, memTotal, storageUsed, storageTotal *int64
	if res != nil && res.Memory.Total > 0 {
		u, t := res.Memory.Used, res.Memory.Total
		memUsed, memTotal = &u, &t
	}
	var sumSUsed, sumSTotal int64
	for _, p := range pools {
		if p.SpaceTotal != nil && p.SpaceUsed != nil {
			sumSUsed += *p.SpaceUsed
			sumSTotal += *p.SpaceTotal
		}
	}
	if sumSTotal > 0 {
		storageUsed, storageTotal = &sumSUsed, &sumSTotal
	}

	var rIOPS, wIOPS, rBPS, wBPS, nRx, nTx *float64
	if hasDiskIOPS {
		rIOPS, wIOPS = &hostReadIOPS, &hostWriteIOPS
	}
	if hasDiskBPS {
		rBPS, wBPS = &hostReadBPS, &hostWriteBPS
	}
	if hasNet {
		nRx, nTx = &hostNetRx, &hostNetTx
	}

	_, _ = m.db.ExecContext(ctx, `
		INSERT INTO metric_samples_host
			(host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes,
			 disk_read_iops, disk_write_iops, disk_read_bps, disk_write_bps,
			 net_rx_bps, net_tx_bps, storage_used_bytes, storage_total_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, hostID, ts, hostCPUPct, memUsed, memTotal, rIOPS, wIOPS, rBPS, wBPS, nRx, nTx, storageUsed, storageTotal)
}

func rate(cur, prev, dt float64) *float64 {
	if cur < prev || dt <= 0 {
		return nil
	}
	v := (cur - prev) / dt
	return &v
}

// QueryHostMetrics returns historical samples for a host over the requested lookback duration.
func (m *Manager) QueryHostMetrics(ctx context.Context, hostID string, since time.Duration) ([]MetricPoint, error) {
	cutoff := time.Now().UTC().Add(-since).Unix()
	rows, err := m.db.QueryContext(ctx, `
		SELECT ts, cpu_pct, mem_used_bytes, mem_total_bytes,
		       disk_read_iops, disk_write_iops, disk_read_bps, disk_write_bps,
		       net_rx_bps, net_tx_bps, storage_used_bytes, storage_total_bytes
		FROM metric_samples_host
		WHERE host_id = ? AND ts >= ?
		ORDER BY ts ASC
	`, hostID, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MetricPoint
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.Timestamp, &p.CPUPct, &p.MemUsedBytes, &p.MemTotalBytes,
			&p.DiskReadIOPS, &p.DiskWriteIOPS, &p.DiskReadBPS, &p.DiskWriteBPS,
			&p.NetRxBPS, &p.NetTxBPS, &p.StorageUsedBytes, &p.StorageTotalBytes); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// QueryInstanceMetrics returns historical samples for a single instance.
func (m *Manager) QueryInstanceMetrics(ctx context.Context, hostID, project, name string, since time.Duration) ([]MetricPoint, error) {
	if project == "" {
		project = "default"
	}
	cutoff := time.Now().UTC().Add(-since).Unix()
	rows, err := m.db.QueryContext(ctx, `
		SELECT ts, cpu_pct, mem_used_bytes, mem_limit_bytes,
		       disk_read_iops, disk_write_iops, disk_read_bps, disk_write_bps,
		       net_rx_bps, net_tx_bps, root_used_bytes
		FROM metric_samples_instance
		WHERE host_id = ? AND project = ? AND instance_name = ? AND ts >= ?
		ORDER BY ts ASC
	`, hostID, project, name, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MetricPoint
	for rows.Next() {
		var p MetricPoint
		if err := rows.Scan(&p.Timestamp, &p.CPUPct, &p.MemUsedBytes, &p.MemTotalBytes,
			&p.DiskReadIOPS, &p.DiskWriteIOPS, &p.DiskReadBPS, &p.DiskWriteBPS,
			&p.NetRxBPS, &p.NetTxBPS, &p.StorageUsedBytes); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Manager) cleanupOldMetrics(ctx context.Context) {
	cutoff := time.Now().UTC().Add(-m.metricRetention).Unix()
	_, _ = m.db.ExecContext(ctx, `DELETE FROM metric_samples_host WHERE ts < ?`, cutoff)
	_, _ = m.db.ExecContext(ctx, `DELETE FROM metric_samples_instance WHERE ts < ?`, cutoff)
}

// seedDemoHistory backfills 60 minutes of realistic samples for demo hosts so charts render immediately.
func (m *Manager) seedDemoHistory(ctx context.Context, hostID string, isProd bool) {
	giB := int64(1 << 30)
	now := time.Now().UTC()
	memTotal := 128 * giB
	storageTotal := 1200 * giB
	storageUsed := int64(132) * giB
	baseCPU := 16.0
	baseMem := 36 * giB
	if isProd {
		storageUsed = int64(748) * giB
		baseCPU = 28.0
		baseMem = 52 * giB
	}

	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()

	for i := 60; i >= 1; i-- {
		ts := now.Add(-time.Duration(i) * time.Minute).Unix()
		wave := math.Sin(float64(i) * 0.22)
		cpu := math.Max(3.0, baseCPU+wave*7.5)
		mem := baseMem + int64(wave*float64(2*giB))
		rIOPS := math.Max(10, 140+wave*55)
		wIOPS := math.Max(8, 95+wave*40)
		rBPS := rIOPS * 32 * 1024
		wBPS := wIOPS * 24 * 1024
		nRx := math.Max(200_000, (4.2+wave*1.8)*1024*1024)
		nTx := math.Max(150_000, (3.1+wave*1.4)*1024*1024)

		_, _ = tx.ExecContext(ctx, `
			INSERT INTO metric_samples_host
				(host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes,
				 disk_read_iops, disk_write_iops, disk_read_bps, disk_write_bps,
				 net_rx_bps, net_tx_bps, storage_used_bytes, storage_total_bytes)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, hostID, ts, cpu, mem, memTotal, rIOPS, wIOPS, rBPS, wBPS, nRx, nTx, storageUsed, storageTotal)
	}
	_ = tx.Commit()
}
