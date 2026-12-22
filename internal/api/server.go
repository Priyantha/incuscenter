// Package api exposes the IncusCenter REST API with RBAC enforcement, ETag conflict handling,
// durable task tracking, and embedded SPA static serving.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/alerts"
	"incuscenter/internal/auth"
	"incuscenter/internal/billing"
	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
	"incuscenter/internal/federation"
	"incuscenter/internal/ha"
	"incuscenter/internal/incus"
	"incuscenter/internal/migrate"
	"incuscenter/internal/notifications"
	"incuscenter/internal/oci"
	"incuscenter/internal/sysbackup"
)

// Server wires HTTP routes for the REST API and embedded frontend.
type Server struct {
	db            *sql.DB
	vault         *crypto.Vault
	authSvc       *auth.Service
	collector     *collector.Manager
	tasks         *TaskStore
	ociClient     *oci.Client
	alertEval     *alerts.Evaluator
	repl          *migrate.ReplicationScheduler
	sysBackup     *sysbackup.Manager
	notif         *notifications.Engine
	billing       *billing.Engine
	fed           *federation.Engine
	haCoord       *ha.Coordinator
	controlSlot   *ha.Slot
	oidcTransport http.RoundTripper
	devOrigin     string
	staticFS      fs.FS
}

// NewServer constructs an API Server.
func NewServer(db *sql.DB, vault *crypto.Vault, authSvc *auth.Service, col *collector.Manager, alertEval *alerts.Evaluator, repl *migrate.ReplicationScheduler, sysBackup *sysbackup.Manager, devOrigin string, staticFS fs.FS) *Server {
	return &Server{
		db:        db,
		vault:     vault,
		authSvc:   authSvc,
		collector: col,
		tasks:     NewTaskStore(db),
		ociClient: oci.NewClient(),
		alertEval: alertEval,
		repl:      repl,
		sysBackup: sysBackup,
		notif:     notifications.NewEngine(db, vault),
		billing:   billing.NewEngine(db),
		fed:       federation.NewEngine(db, vault),
		devOrigin: devOrigin,
		staticFS:  staticFS,
	}
}

// NotifEngine returns the notification engine for background worker startup and alert hooks.
func (s *Server) NotifEngine() *notifications.Engine {
	return s.notif
}

// BillingEngine returns the hourly metering & billing engine.
func (s *Server) BillingEngine() *billing.Engine {
	return s.billing
}

// FederationEngine returns the optional Hub/Provider federation engine.
func (s *Server) FederationEngine() *federation.Engine {
	return s.fed
}

// SetHACoordinator attaches the Control-Plane HA leader-election coordinator.
func (s *Server) SetHACoordinator(coord *ha.Coordinator) {
	s.haCoord = coord
}

// Handler returns the configured HTTP handler with CORS and security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Auth & initial setup
	mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	mux.HandleFunc("POST /api/v1/auth/setup", s.handleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.authSvc.RequireAuthenticated(s.handleLogout))
	s.registerPhase24Routes(mux)
	s.registerPhase25Routes(mux)
	s.registerPhase26Routes(mux)
	s.registerPhase27Routes(mux)
	s.registerPhase28Routes(mux)
	s.registerPhase29Routes(mux)
	mux.HandleFunc("GET /api/v1/auth/oidc/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetOIDCConfig))
	mux.HandleFunc("PUT /api/v1/auth/oidc/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateOIDCConfig))
	mux.HandleFunc("GET /api/v1/auth/oidc/login", s.handleOIDCLogin)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handleOIDCCallback)

	// Users, sessions & audit (RBAC)
	mux.HandleFunc("GET /api/v1/users", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListUsers))
	mux.HandleFunc("POST /api/v1/users", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateUser))
	mux.HandleFunc("PUT /api/v1/users/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateUser))
	mux.HandleFunc("PUT /api/v1/users/{id}/oidc-sub", s.authSvc.RequireRole(auth.RoleAdmin, s.handleBindUserOIDCSub))
	mux.HandleFunc("GET /api/v1/sessions", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListSessions))
	mux.HandleFunc("DELETE /api/v1/sessions/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRevokeSession))
	mux.HandleFunc("GET /api/v1/audit", s.authSvc.RequireRole(auth.RoleViewer, s.handleListAudit))

	// Hosts
	mux.HandleFunc("GET /api/v1/hosts", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHosts))
	mux.HandleFunc("POST /api/v1/hosts/probe", s.authSvc.RequireRole(auth.RoleAdmin, s.handleProbeHost))
	mux.HandleFunc("POST /api/v1/hosts", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateHost))
	mux.HandleFunc("PUT /api/v1/hosts/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateHost))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteHost))
	mux.HandleFunc("POST /api/v1/hosts/{id}/sync", s.authSvc.RequireRole(auth.RoleOperator, s.handleSyncHost))

	// Inventory & instances
	mux.HandleFunc("GET /api/v1/inventory", s.authSvc.RequireRole(auth.RoleViewer, s.handleInventory))
	// Instance lifecycle stays minimum-role viewer on purpose. A global viewer may
	// hold a scoped operator grant in user_grants. Each handler must call
	// HasObjectRole(operator) before it touches the host. Raising these routes
	// to RoleOperator would make that grant dead.
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetInstance))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/state", s.authSvc.RequireRole(auth.RoleViewer, s.handleInstanceState))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/instances/{name}/config", s.authSvc.RequireRole(auth.RoleViewer, s.handleInstanceConfig))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/instances/{name}", s.authSvc.RequireRole(auth.RoleViewer, s.handleDeleteInstance))

	// Metrics & tasks
	mux.HandleFunc("GET /api/v1/hosts/{id}/metrics", s.authSvc.RequireRole(auth.RoleViewer, s.handleHostMetrics))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/metrics", s.authSvc.RequireRole(auth.RoleViewer, s.handleInstanceMetrics))
	mux.HandleFunc("GET /api/v1/tasks", s.authSvc.RequireRole(auth.RoleViewer, s.handleListTasks))

	// Phase 2: OCI Registry, App Deployments & Docker Compose Analysis
	mux.HandleFunc("GET /api/v1/oci/search", s.authSvc.RequireRole(auth.RoleViewer, s.handleOCISearch))
	mux.HandleFunc("GET /api/v1/oci/tags", s.authSvc.RequireRole(auth.RoleViewer, s.handleOCITags))
	mux.HandleFunc("POST /api/v1/oci/resolve", s.authSvc.RequireRole(auth.RoleViewer, s.handleOCIResolve))
	mux.HandleFunc("GET /api/v1/oci/revisions", s.authSvc.RequireRole(auth.RoleViewer, s.handleListOCIRevisions))
	mux.HandleFunc("POST /api/v1/hosts/{id}/oci/deploy", s.authSvc.RequireRole(auth.RoleOperator, s.handleOCIDeploy))
	mux.HandleFunc("POST /api/v1/oci/revisions/{id}/probe", s.authSvc.RequireRole(auth.RoleOperator, s.handleProbeOCIRevision))
	mux.HandleFunc("POST /api/v1/compose/analyze", s.authSvc.RequireRole(auth.RoleViewer, s.handleAnalyzeCompose))
	mux.HandleFunc("GET /api/v1/compose/plans", s.authSvc.RequireRole(auth.RoleViewer, s.handleListComposePlans))
	mux.HandleFunc("DELETE /api/v1/compose/plans/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteComposePlan))
	mux.HandleFunc("POST /api/v1/compose/plans/{id}/execute", s.authSvc.RequireRole(auth.RoleOperator, s.handleExecuteComposePlan))

	// Phase 3: Snapshots, Interactive WebSocket Console & Alerts
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/snapshots", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSnapshots))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/snapshots", s.authSvc.RequireRole(auth.RoleViewer, s.handleCreateSnapshot))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/snapshots/{snap}/restore", s.authSvc.RequireRole(auth.RoleViewer, s.handleRestoreSnapshot))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/instances/{name}/snapshots/{snap}", s.authSvc.RequireRole(auth.RoleViewer, s.handleDeleteSnapshot))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/exec", s.authSvc.RequireRole(auth.RoleOperator, s.handleInstanceExecWS))

	mux.HandleFunc("GET /api/v1/alerts/rules", s.authSvc.RequireRole(auth.RoleViewer, s.handleListAlertRules))
	mux.HandleFunc("POST /api/v1/alerts/rules", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateAlertRule))
	mux.HandleFunc("DELETE /api/v1/alerts/rules/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteAlertRule))
	mux.HandleFunc("GET /api/v1/alerts/events", s.authSvc.RequireRole(auth.RoleViewer, s.handleListAlertEvents))
	mux.HandleFunc("POST /api/v1/alerts/events/{id}/ack", s.authSvc.RequireRole(auth.RoleOperator, s.handleAckAlertEvent))

	// vMotion / Workload Migration (native cluster + IncusCenter SSH/mTLS relay)
	mux.HandleFunc("POST /api/v1/migrations/preflight", s.authSvc.RequireRole(auth.RoleOperator, s.handleMigrationPreflight))
	mux.HandleFunc("POST /api/v1/migrations/execute", s.authSvc.RequireRole(auth.RoleOperator, s.handleMigrationExecute))

	// Phase 4: VM/LXC Provisioning, Images, Storage Volumes, Serial/VGA Console, Backups & Scheduled Replication
	mux.HandleFunc("GET /api/v1/hosts/{id}/images", s.authSvc.RequireRole(auth.RoleViewer, s.handleListImages))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/images/{fingerprint}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteImage))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances", s.authSvc.RequireRole(auth.RoleViewer, s.handleCreateInstance))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateStorageVolume))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{name}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteStorageVolume))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/console/log", s.authSvc.RequireRole(auth.RoleOperator, s.handleGetConsoleLog))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/console/ws", s.authSvc.RequireRole(auth.RoleOperator, s.handleInstanceSerialConsoleWS))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/console/vga-session", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateVGASession))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/console/vga-ws", s.authSvc.RequireRole(auth.RoleOperator, s.handleVGAChannelWS))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/backup/export", s.authSvc.RequireRole(auth.RoleOperator, s.handleExportInstanceBackup))
	mux.HandleFunc("GET /api/v1/replication/jobs", s.authSvc.RequireRole(auth.RoleViewer, s.handleListReplicationJobs))
	mux.HandleFunc("POST /api/v1/replication/jobs", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateReplicationJob))
	mux.HandleFunc("DELETE /api/v1/replication/jobs/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteReplicationJob))
	mux.HandleFunc("POST /api/v1/replication/jobs/{id}/run", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunReplicationJob))

	// Phase 5: P1 Pilot Completion (Rename, Volume Backup, Task Cancel, Profile Impact, Live Events, Effective RBAC, System Self-Backup)
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/rename", s.authSvc.RequireRole(auth.RoleOperator, s.handleRenameInstance))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/custom/{name}/backup/export", s.authSvc.RequireRole(auth.RoleOperator, s.handleExportVolumeBackup))
	mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.authSvc.RequireRole(auth.RoleOperator, s.handleCancelTask))
	mux.HandleFunc("POST /api/v1/hosts/{id}/profiles/{name}/impact", s.authSvc.RequireRole(auth.RoleViewer, s.handleProfileImpact))
	mux.HandleFunc("GET /api/v1/auth/effective-permissions", s.authSvc.RequireRole(auth.RoleViewer, s.handleEffectivePermissions))
	mux.HandleFunc("GET /api/v1/events/stream", s.authSvc.RequireRole(auth.RoleViewer, s.handleEventsStream))
	mux.HandleFunc("POST /api/v1/system/backup/download", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSystemBackupDownload))
	mux.HandleFunc("GET /api/v1/system/backup/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetSystemBackupConfig))
	mux.HandleFunc("PUT /api/v1/system/backup/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveSystemBackupConfig))
	mux.HandleFunc("POST /api/v1/system/backup/run", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRunSystemBackupNow))

	// Phase 6: Tags & Categories, Projects/Quotas, Publish Template, Guest Files & Bulk Actions
	mux.HandleFunc("GET /api/v1/tags/categories", s.authSvc.RequireRole(auth.RoleViewer, s.handleListTagCategories))
	mux.HandleFunc("POST /api/v1/tags/categories", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateTagCategory))
	mux.HandleFunc("DELETE /api/v1/tags/categories/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteTagCategory))
	mux.HandleFunc("POST /api/v1/tags", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateTag))
	mux.HandleFunc("DELETE /api/v1/tags/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteTag))
	mux.HandleFunc("GET /api/v1/tags/assignments", s.authSvc.RequireRole(auth.RoleViewer, s.handleListTagAssignments))
	mux.HandleFunc("POST /api/v1/tags/assign", s.authSvc.RequireRole(auth.RoleOperator, s.handleAssignTag))
	mux.HandleFunc("DELETE /api/v1/tags/assign", s.authSvc.RequireRole(auth.RoleOperator, s.handleUnassignTag))
	mux.HandleFunc("POST /api/v1/hosts/{id}/projects", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateProject))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/projects/{name}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateProject))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/projects/{name}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteProject))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/publish", s.authSvc.RequireRole(auth.RoleOperator, s.handlePublishInstanceTemplate))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/files", s.authSvc.RequireRole(auth.RoleOperator, s.handleReadInstanceFile))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/files", s.authSvc.RequireRole(auth.RoleOperator, s.handleWriteInstanceFile))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/bulk", s.authSvc.RequireRole(auth.RoleOperator, s.handleBulkInstanceAction))

	// Phase 7: Storage Pools, Volume Resize, Networks/Leases/Forwards/ACLs & Cluster Maintenance
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateStoragePool))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/storage-pools/{pool}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteStoragePool))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{name}/resize", s.authSvc.RequireRole(auth.RoleOperator, s.handleResizeStorageVolume))
	mux.HandleFunc("POST /api/v1/hosts/{id}/networks", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateNetwork))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/networks/{name}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteNetwork))
	mux.HandleFunc("GET /api/v1/hosts/{id}/networks/{name}/leases", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNetworkLeases))
	mux.HandleFunc("GET /api/v1/hosts/{id}/networks/{name}/forwards", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNetworkForwards))
	mux.HandleFunc("POST /api/v1/hosts/{id}/networks/{name}/forwards", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateNetworkForward))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/networks/{name}/forwards/{listen}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteNetworkForward))
	mux.HandleFunc("GET /api/v1/hosts/{id}/network-acls", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNetworkACLs))
	mux.HandleFunc("POST /api/v1/hosts/{id}/network-acls", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateNetworkACL))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/network-acls/{name}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteNetworkACL))
	mux.HandleFunc("POST /api/v1/hosts/{id}/cluster/join-token", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateClusterJoinToken))
	mux.HandleFunc("POST /api/v1/hosts/{id}/cluster/members/{member}/state", s.authSvc.RequireRole(auth.RoleAdmin, s.handleClusterMemberState))

	// Phase 8: OCI Private Registries (Vault), 1-Click Rollback & In-Place Rebuild
	mux.HandleFunc("GET /api/v1/oci/registries", s.authSvc.RequireRole(auth.RoleViewer, s.handleListOCIRegistries))
	mux.HandleFunc("POST /api/v1/oci/registries", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateOCIRegistry))
	mux.HandleFunc("DELETE /api/v1/oci/registries/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteOCIRegistry))
	mux.HandleFunc("POST /api/v1/oci/revisions/{id}/rollback", s.authSvc.RequireRole(auth.RoleOperator, s.handleRollbackOrRebuildOCI))

	// Phase 9: DRS Placement Scores, Capacity Report, Appliance Health, Diagnostics Bundle, IaC Export, SMTP & vApps
	mux.HandleFunc("GET /api/v1/ops/placement-scores", s.authSvc.RequireRole(auth.RoleViewer, s.handlePlacementScores))
	mux.HandleFunc("GET /api/v1/ops/capacity-report", s.authSvc.RequireRole(auth.RoleViewer, s.handleCapacityReport))
	mux.HandleFunc("GET /api/v1/ops/appliance-health", s.authSvc.RequireRole(auth.RoleViewer, s.handleApplianceHealth))
	mux.HandleFunc("POST /api/v1/ops/diagnostics/bundle", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDiagnosticsBundle))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/iac", s.authSvc.RequireRole(auth.RoleViewer, s.handleExportInstanceIaC))
	mux.HandleFunc("GET /api/v1/settings/smtp", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetSMTPConfig))
	mux.HandleFunc("PUT /api/v1/settings/smtp", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveSMTPConfig))
	mux.HandleFunc("POST /api/v1/settings/smtp/test", s.authSvc.RequireRole(auth.RoleAdmin, s.handleTestSMTP))
	mux.HandleFunc("GET /api/v1/vapps", s.authSvc.RequireRole(auth.RoleViewer, s.handleListVApps))
	mux.HandleFunc("POST /api/v1/vapps", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateVApp))
	mux.HandleFunc("DELETE /api/v1/vapps/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteVApp))
	mux.HandleFunc("POST /api/v1/vapps/{id}/{action}", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunVAppAction))

	// Phase 10: Optional Enterprise Integration Adapters (Redfish BMC, Kubernetes, TrueNAS SCALE, LINSTOR)
	mux.HandleFunc("GET /api/v1/integrations", s.authSvc.RequireRole(auth.RoleViewer, s.handleListIntegrations))
	mux.HandleFunc("POST /api/v1/integrations", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateIntegration))
	mux.HandleFunc("DELETE /api/v1/integrations/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteIntegration))
	mux.HandleFunc("GET /api/v1/integrations/{id}/query", s.authSvc.RequireRole(auth.RoleOperator, s.handleQueryIntegration))

	// Phase 11 & 12: Hardware Passthrough Inventory, OCI Scaling/Rolling Updates, Fleet Drift, Self-Service Catalog & API Explorer
	mux.HandleFunc("GET /api/v1/hosts/{id}/hardware-devices", s.authSvc.RequireRole(auth.RoleViewer, s.handleHostHardwareDevices))
	mux.HandleFunc("GET /api/v1/oci/groups", s.authSvc.RequireRole(auth.RoleViewer, s.handleListOCIAppGroups))
	mux.HandleFunc("POST /api/v1/oci/groups", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateOCIAppGroup))
	mux.HandleFunc("DELETE /api/v1/oci/groups/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteOCIAppGroup))
	mux.HandleFunc("POST /api/v1/oci/groups/{id}/scale", s.authSvc.RequireRole(auth.RoleOperator, s.handleScaleOCIAppGroup))
	mux.HandleFunc("POST /api/v1/oci/groups/{id}/rolling-update", s.authSvc.RequireRole(auth.RoleOperator, s.handleRollingUpdateOCIAppGroup))
	mux.HandleFunc("GET /api/v1/ops/compliance-drift", s.authSvc.RequireRole(auth.RoleViewer, s.handleHostComplianceDrift))
	mux.HandleFunc("GET /api/v1/catalog/blueprints", s.authSvc.RequireRole(auth.RoleViewer, s.handleSelfServiceCatalog))
	mux.HandleFunc("GET /api/v1/ops/api-explorer", s.authSvc.RequireRole(auth.RoleViewer, s.handleAPIExplorerSpec))

	// Phase 13: ISO Upload (VM02), Incus S3 Storage Buckets (ST10), OVN Peers/LBs & BGP (SD04, SD06, SD07)
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/isos", s.authSvc.RequireRole(auth.RoleOperator, s.handleUploadISOVolume))
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage-pools/{pool}/buckets", s.authSvc.RequireRole(auth.RoleViewer, s.handleListStorageBuckets))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/buckets", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateStorageBucket))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/storage-pools/{pool}/buckets/{bucket}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteStorageBucket))
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage-pools/{pool}/buckets/{bucket}/keys", s.authSvc.RequireRole(auth.RoleOperator, s.handleListStorageBucketKeys))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/buckets/{bucket}/keys", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateStorageBucketKey))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/storage-pools/{pool}/buckets/{bucket}/keys/{key}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteStorageBucketKey))
	mux.HandleFunc("GET /api/v1/hosts/{id}/networks/{name}/peers", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNetworkPeers))
	mux.HandleFunc("POST /api/v1/hosts/{id}/networks/{name}/peers", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateNetworkPeer))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/networks/{name}/peers/{peer}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteNetworkPeer))
	mux.HandleFunc("GET /api/v1/hosts/{id}/networks/{name}/load-balancers", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNetworkLoadBalancers))
	mux.HandleFunc("POST /api/v1/hosts/{id}/networks/{name}/load-balancers", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateNetworkLoadBalancer))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/networks/{name}/load-balancers/{listen}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteNetworkLoadBalancer))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/bgp", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePatchHostBGP))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/networks/{name}/bgp", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePatchNetworkBGP))

	// Phase 14: VM Image Import (OVF / OVA / VMDK / QCOW2 / RAW)
	mux.HandleFunc("GET /api/v1/hosts/{id}/import/capabilities", s.authSvc.RequireRole(auth.RoleViewer, s.handleImportCapabilities))
	mux.HandleFunc("POST /api/v1/hosts/{id}/import/vm", s.authSvc.RequireRole(auth.RoleOperator, s.handleImportVM))

	// Phase 15: Scoped RBAC Grants (ID04/ID05), Volume Copy (ST06), Cluster Groups/Failure Domains (CL05/06/09),
	// TLS Cert Expiry (SE02), Datastoreclusters (SP01-SP03), Guest Updates & Scripts (GS05/GS09),
	// Image Distribution (IM05/IM07), Settings/Retention/Update Planner/Config Export (VC03/VC04/AD02)
	mux.HandleFunc("GET /api/v1/rbac/grants", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListUserGrants))
	mux.HandleFunc("POST /api/v1/rbac/grants", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateUserGrant))
	mux.HandleFunc("DELETE /api/v1/rbac/grants/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteUserGrant))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/custom/{name}/copy", s.authSvc.RequireRole(auth.RoleOperator, s.handleCopyStorageVolume))
	mux.HandleFunc("GET /api/v1/hosts/{id}/cluster/groups", s.authSvc.RequireRole(auth.RoleViewer, s.handleListClusterGroups))
	mux.HandleFunc("POST /api/v1/hosts/{id}/cluster/groups", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateClusterGroup))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/cluster/groups/{group}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteClusterGroup))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/cluster/members/{member}/failure-domain", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePatchClusterFailureDomain))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/cluster/members/{member}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteClusterMember))
	mux.HandleFunc("GET /api/v1/hosts/{id}/certificates", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHostCertificates))
	mux.HandleFunc("GET /api/v1/storage/pool-groups", s.authSvc.RequireRole(auth.RoleViewer, s.handleListStoragePoolGroups))
	mux.HandleFunc("POST /api/v1/storage/pool-groups", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateStoragePoolGroup))
	mux.HandleFunc("DELETE /api/v1/storage/pool-groups/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteStoragePoolGroup))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/guest-updates", s.authSvc.RequireRole(auth.RoleOperator, s.handleGuestUpdates))
	// Script bodies are executable and may embed secrets. Listing them is an operator action.
	mux.HandleFunc("GET /api/v1/guest-scripts", s.authSvc.RequireRole(auth.RoleOperator, s.handleListGuestScripts))
	mux.HandleFunc("POST /api/v1/guest-scripts", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateGuestScript))
	mux.HandleFunc("DELETE /api/v1/guest-scripts/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteGuestScript))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/run-script/{scriptId}", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunGuestScript))
	mux.HandleFunc("POST /api/v1/hosts/{id}/images/{fingerprint}/distribute", s.authSvc.RequireRole(auth.RoleOperator, s.handleDistributeImage))
	mux.HandleFunc("GET /api/v1/ops/settings", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetAppSettings))
	mux.HandleFunc("PUT /api/v1/ops/settings", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveAppSettings))
	mux.HandleFunc("GET /api/v1/ops/update-check", s.authSvc.RequireRole(auth.RoleViewer, s.handleUpdatePlannerCheck))
	mux.HandleFunc("GET /api/v1/ops/config-bundle", s.authSvc.RequireRole(auth.RoleAdmin, s.handleExportConfigBundle))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/traffic-classes", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePatchHostTrafficClasses))

	// Phase 16: P3 Group 1 (API Tokens, Webhooks, Tag Sync, Governance Policies, Affinity, Forecast, Showback, Leases, DR Runbooks, OCI Self-Heal/HPA, Redfish Power)
	mux.HandleFunc("GET /api/v1/auth/tokens", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListAPITokens))
	mux.HandleFunc("POST /api/v1/auth/tokens", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateAPIToken))
	mux.HandleFunc("DELETE /api/v1/auth/tokens/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleRevokeAPIToken))
	mux.HandleFunc("GET /api/v1/webhooks", s.authSvc.RequireRole(auth.RoleViewer, s.handleListWebhooks))
	mux.HandleFunc("POST /api/v1/webhooks", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateWebhook))
	mux.HandleFunc("DELETE /api/v1/webhooks/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteWebhook))
	mux.HandleFunc("POST /api/v1/webhooks/{id}/test", s.authSvc.RequireRole(auth.RoleAdmin, s.handleTestWebhook))
	mux.HandleFunc("POST /api/v1/tags/sync", s.authSvc.RequireRole(auth.RoleOperator, s.handleSyncTagsToHosts))
	mux.HandleFunc("GET /api/v1/policies/governance", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetGovernancePolicies))
	mux.HandleFunc("PUT /api/v1/policies/governance", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveGovernancePolicies))
	// Deprecated legacy affinity routes: canonical API is /api/v1/ops/placement-affinity.
	deprecatedAffinity := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Link", `</api/v1/ops/placement-affinity>; rel="successor-version"`)
			next(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/ops/affinity-rules", s.authSvc.RequireRole(auth.RoleViewer, deprecatedAffinity(s.handleListAffinityRules)))
	mux.HandleFunc("POST /api/v1/ops/affinity-rules", s.authSvc.RequireRole(auth.RoleOperator, deprecatedAffinity(s.handleCreateAffinityRule)))
	mux.HandleFunc("DELETE /api/v1/ops/affinity-rules/{id}", s.authSvc.RequireRole(auth.RoleOperator, deprecatedAffinity(s.handleDeleteAffinityRule)))
	mux.HandleFunc("GET /api/v1/ops/capacity-forecast", s.authSvc.RequireRole(auth.RoleViewer, s.handleCapacityForecast))
	mux.HandleFunc("GET /api/v1/ops/showback", s.authSvc.RequireRole(auth.RoleViewer, s.handleShowbackReport))
	mux.HandleFunc("GET /api/v1/ops/leases", s.authSvc.RequireRole(auth.RoleViewer, s.handleListWorkloadLeases))
	mux.HandleFunc("POST /api/v1/ops/leases", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateWorkloadLease))
	mux.HandleFunc("DELETE /api/v1/ops/leases/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteWorkloadLease))
	mux.HandleFunc("POST /api/v1/ops/leases/enforce", s.authSvc.RequireRole(auth.RoleAdmin, s.handleEnforceExpiredLeases))
	mux.HandleFunc("GET /api/v1/dr/runbooks", s.authSvc.RequireRole(auth.RoleViewer, s.handleListDRRunbooks))
	mux.HandleFunc("POST /api/v1/dr/runbooks", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateDRRunbook))
	mux.HandleFunc("DELETE /api/v1/dr/runbooks/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteDRRunbook))
	mux.HandleFunc("POST /api/v1/dr/runbooks/{id}/execute", s.authSvc.RequireRole(auth.RoleOperator, s.handleExecuteDRRunbook))
	mux.HandleFunc("POST /api/v1/oci/groups/{id}/reconcile", s.authSvc.RequireRole(auth.RoleOperator, s.handleReconcileOCIAppGroup))
	mux.HandleFunc("POST /api/v1/integrations/{id}/redfish/power", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRedfishPowerAction))

	// Phase 17: Host OS Config (HO06), Host Services & Firewall + Fleet Policies (HO07), Redfish Boot/Firmware/Power History (HO09/HO10), Dqlite Quorum Recovery (CL10), PCI Hardware Profiles (GP02)
	mux.HandleFunc("GET /api/v1/hosts/{id}/os-config", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetHostOSConfig))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/os-config", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePatchHostOSConfig))
	mux.HandleFunc("GET /api/v1/hosts/{id}/os-services", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHostServices))
	mux.HandleFunc("POST /api/v1/hosts/{id}/os-services/{unit}/action", s.authSvc.RequireRole(auth.RoleAdmin, s.handleHostServiceAction))
	mux.HandleFunc("GET /api/v1/hosts/{id}/os-firewall", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetHostFirewall))
	mux.HandleFunc("POST /api/v1/hosts/{id}/os-firewall/rules", s.authSvc.RequireRole(auth.RoleAdmin, s.handleAddHostFirewallRule))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/os-firewall/rules", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateHostFirewallRule))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/os-firewall/rules", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteHostFirewallRule))
	mux.HandleFunc("GET /api/v1/fleet/service-policies", s.authSvc.RequireRole(auth.RoleViewer, s.handleListFleetServicePolicies))
	mux.HandleFunc("POST /api/v1/fleet/service-policies", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateFleetServicePolicy))
	mux.HandleFunc("DELETE /api/v1/fleet/service-policies/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteFleetServicePolicy))
	mux.HandleFunc("POST /api/v1/fleet/service-policies/audit", s.authSvc.RequireRole(auth.RoleOperator, s.handleAuditOrEnforceFleetServices))
	mux.HandleFunc("GET /api/v1/fleet/firewall-rules", s.authSvc.RequireRole(auth.RoleViewer, s.handleListFleetFirewallRules))
	mux.HandleFunc("POST /api/v1/fleet/firewall-rules", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateFleetFirewallRule))
	mux.HandleFunc("DELETE /api/v1/fleet/firewall-rules/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteFleetFirewallRule))
	mux.HandleFunc("POST /api/v1/fleet/firewall-rules/enforce", s.authSvc.RequireRole(auth.RoleAdmin, s.handleEnforceFleetFirewall))
	mux.HandleFunc("POST /api/v1/integrations/{id}/redfish/boot", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRedfishBootOverride))
	mux.HandleFunc("GET /api/v1/integrations/{id}/redfish/firmware", s.authSvc.RequireRole(auth.RoleViewer, s.handleRedfishFirmwareInventory))
	mux.HandleFunc("POST /api/v1/integrations/{id}/redfish/firmware-update", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRedfishFirmwareUpdate))
	mux.HandleFunc("POST /api/v1/integrations/{id}/redfish/power-sample", s.authSvc.RequireRole(auth.RoleOperator, s.handleRedfishSamplePower))
	mux.HandleFunc("GET /api/v1/integrations/{id}/redfish/power-history", s.authSvc.RequireRole(auth.RoleViewer, s.handleRedfishPowerHistory))
	mux.HandleFunc("GET /api/v1/hosts/{id}/cluster/quorum-status", s.authSvc.RequireRole(auth.RoleAdmin, s.handleClusterQuorumStatus))
	mux.HandleFunc("POST /api/v1/hosts/{id}/cluster/quorum-recover", s.authSvc.RequireRole(auth.RoleAdmin, s.handleClusterQuorumRecover))
	mux.HandleFunc("GET /api/v1/hosts/{id}/hardware-profiles", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHardwareProfiles))
	mux.HandleFunc("POST /api/v1/hosts/{id}/hardware-profiles", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateHardwareProfile))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/hardware-profiles/{name}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteHardwareProfile))

	// Phase 18: Template Versioning & Approval (IM06/IM10), Consistent Snapshot Hooks (SN06), Placement Restrictions (DR03),
	// CPU EVC Matrix (DR04), DRS Rebalancer (DR07), HA/Fencing/Proactive/ControlPlane (HA01/02/07/08/09),
	// Storage DRS & Compatibility (SP04/SP09), Backup Protection (BK07), Code Capture (AU03)
	mux.HandleFunc("GET /api/v1/images/versions", s.authSvc.RequireRole(auth.RoleViewer, s.handleListTemplateVersions))
	mux.HandleFunc("POST /api/v1/images/versions", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateTemplateVersion))
	mux.HandleFunc("POST /api/v1/images/versions/{id}/approve", s.authSvc.RequireRole(auth.RoleAdmin, s.handleApproveTemplateVersion))
	mux.HandleFunc("DELETE /api/v1/images/versions/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteTemplateVersion))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/snapshot-hooks", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetSnapshotHooks))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/instances/{name}/snapshot-hooks", s.authSvc.RequireRole(auth.RoleOperator, s.handleSaveSnapshotHooks))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/consistent-snapshot", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateConsistentSnapshot))
	mux.HandleFunc("GET /api/v1/ops/placement-restrictions", s.authSvc.RequireRole(auth.RoleViewer, s.handleListPlacementRestrictions))
	mux.HandleFunc("POST /api/v1/ops/placement-restrictions", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreatePlacementRestriction))
	mux.HandleFunc("DELETE /api/v1/ops/placement-restrictions/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeletePlacementRestriction))
	mux.HandleFunc("GET /api/v1/ops/cpu-evc-matrix", s.authSvc.RequireRole(auth.RoleViewer, s.handleCPUEVCMatrix))
	mux.HandleFunc("POST /api/v1/ops/drs/rebalance", s.authSvc.RequireRole(auth.RoleOperator, s.handleDRSRebalance))
	mux.HandleFunc("GET /api/v1/ha/policies", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHAPolicies))
	mux.HandleFunc("PUT /api/v1/ha/policies", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveHAPolicy))
	mux.HandleFunc("POST /api/v1/ha/evaluate", s.authSvc.RequireRole(auth.RoleOperator, s.handleHAEvaluate))
	mux.HandleFunc("POST /api/v1/ha/fence/{hostId}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleHAFenceHost))
	mux.HandleFunc("POST /api/v1/ha/proactive-check", s.authSvc.RequireRole(auth.RoleOperator, s.handleHAProactiveCheck))
	mux.HandleFunc("GET /api/v1/ha/control-plane", s.authSvc.RequireRole(auth.RoleViewer, s.handleControlPlaneHAStatus))
	mux.HandleFunc("GET /api/v1/storage/drs/recommendations", s.authSvc.RequireRole(auth.RoleViewer, s.handleStorageDRSRecommendations))
	mux.HandleFunc("GET /api/v1/storage/compatibility", s.authSvc.RequireRole(auth.RoleViewer, s.handleStorageCompatibilityMatrix))
	mux.HandleFunc("GET /api/v1/backups/protection-overview", s.authSvc.RequireRole(auth.RoleViewer, s.handleBackupProtectionOverview))
	mux.HandleFunc("POST /api/v1/backups/protect-all", s.authSvc.RequireRole(auth.RoleOperator, s.handleBulkProtectInstances))
	mux.HandleFunc("GET /api/v1/ops/code-capture", s.authSvc.RequireRole(auth.RoleViewer, s.handleCodeCapture))

	// Phase 19: OCI App Group LB Publish (DN09), HTTP Reverse Proxy & TLS Routes (DN10), Log Forwarding (BE04), OCI Crash-Loop Diagnostics (BE06)
	mux.HandleFunc("POST /api/v1/oci/groups/{id}/publish-lb", s.authSvc.RequireRole(auth.RoleOperator, s.handlePublishOCIAppGroupLB))
	mux.HandleFunc("GET /api/v1/oci/http-routes", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHTTPRoutes))
	mux.HandleFunc("POST /api/v1/oci/http-routes", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateHTTPRoute))
	mux.HandleFunc("DELETE /api/v1/oci/http-routes/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteHTTPRoute))
	mux.HandleFunc("GET /api/v1/oci/http-routes/config", s.authSvc.RequireRole(auth.RoleViewer, s.handleGenerateHTTPRouteConfig))
	mux.HandleFunc("POST /api/v1/oci/http-routes/deploy", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeployHTTPRouteConfig))
	mux.HandleFunc("GET /api/v1/ops/log-forwarders", s.authSvc.RequireRole(auth.RoleViewer, s.handleListLogForwarders))
	mux.HandleFunc("POST /api/v1/ops/log-forwarders", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateLogForwarder))
	mux.HandleFunc("DELETE /api/v1/ops/log-forwarders/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteLogForwarder))
	mux.HandleFunc("POST /api/v1/ops/log-forwarders/{id}/apply", s.authSvc.RequireRole(auth.RoleAdmin, s.handleApplyLogForwarder))
	mux.HandleFunc("GET /api/v1/oci/health-diagnostics", s.authSvc.RequireRole(auth.RoleViewer, s.handleOCIHealthDiagnostics))

	// Phase 20: Guest Directory Browser, Instance Logs Viewer, Clone from Snapshot, Backup Import & Compression Options
	// Guest filesystem and hypervisor logs stay minimum-role viewer so a scoped
	// operator grant can pass the gate. Handlers enforce HasObjectRole(operator).
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/files/list", s.authSvc.RequireRole(auth.RoleViewer, s.handleListInstanceDir))
	mux.HandleFunc("DELETE /api/v1/hosts/{id}/instances/{name}/files", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteInstanceFile))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/files/download", s.authSvc.RequireRole(auth.RoleViewer, s.handleDownloadInstanceFile))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/files/upload", s.authSvc.RequireRole(auth.RoleOperator, s.handleUploadInstanceFile))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/logs", s.authSvc.RequireRole(auth.RoleViewer, s.handleListInstanceLogs))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/logs/{file}", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetInstanceLogFile))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/snapshots/{snap}/clone", s.authSvc.RequireRole(auth.RoleOperator, s.handleCloneFromSnapshot))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/backup/export-custom", s.authSvc.RequireRole(auth.RoleOperator, s.handleExportInstanceBackupWithOptions))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/import-backup", s.authSvc.RequireRole(auth.RoleOperator, s.handleImportInstanceBackupArchive))

	// Phase 22: Direct VMware ESXi / vCenter → Incus VM Migrator (govmomi)
	mux.HandleFunc("GET /api/v1/vmware/sources", s.authSvc.RequireRole(auth.RoleViewer, s.handleListVMwareSources))
	mux.HandleFunc("POST /api/v1/vmware/sources", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateVMwareSource))
	mux.HandleFunc("DELETE /api/v1/vmware/sources/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteVMwareSource))
	mux.HandleFunc("GET /api/v1/vmware/sources/{id}/vms", s.authSvc.RequireRole(auth.RoleViewer, s.handleListVMwareVMs))
	mux.HandleFunc("POST /api/v1/vmware/sources/{id}/migrate", s.authSvc.RequireRole(auth.RoleOperator, s.handleMigrateVMwareVM))

	// Phase 31: Proxmox VE Backup Import + Instance OS Rebuild & Blank ISO VM
	mux.HandleFunc("GET /api/v1/proxmox/imports", s.authSvc.RequireRole(auth.RoleViewer, s.handleListProxmoxImports))
	mux.HandleFunc("POST /api/v1/proxmox/inspect", s.authSvc.RequireRole(auth.RoleOperator, s.handleInspectProxmoxBackup))
	mux.HandleFunc("POST /api/v1/proxmox/import", s.authSvc.RequireRole(auth.RoleOperator, s.handleExecuteProxmoxImport))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/rebuild", s.authSvc.RequireRole(auth.RoleOperator, s.handleRebuildInstance))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/blank-iso-vm", s.authSvc.RequireRole(auth.RoleOperator, s.handleLaunchBlankISOVM))

	// Phase 32: Automated Backup Checksum Verification, Test-Restore & Encrypted Backup Export
	mux.HandleFunc("GET /api/v1/backups/verify-policies", s.authSvc.RequireRole(auth.RoleViewer, s.handleListBackupVerifyPolicies))
	mux.HandleFunc("POST /api/v1/backups/verify-policies", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateBackupVerifyPolicy))
	mux.HandleFunc("DELETE /api/v1/backups/verify-policies/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteBackupVerifyPolicy))
	mux.HandleFunc("GET /api/v1/backups/verifications", s.authSvc.RequireRole(auth.RoleViewer, s.handleListBackupVerifications))
	mux.HandleFunc("POST /api/v1/backups/verify-now", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunBackupVerifyNow))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/backup/export-encrypted", s.authSvc.RequireRole(auth.RoleOperator, s.handleExportEncryptedBackup))

	// Phase 33: Shared SSH Key & Script Library + Batch Execution
	mux.HandleFunc("GET /api/v1/automation/ssh-keys", s.authSvc.RequireRole(auth.RoleViewer, s.handleListAutomationSSHKeys))
	mux.HandleFunc("POST /api/v1/automation/ssh-keys", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateAutomationSSHKey))
	mux.HandleFunc("DELETE /api/v1/automation/ssh-keys/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteAutomationSSHKey))
	mux.HandleFunc("POST /api/v1/automation/ssh-keys/{id}/deploy", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeployAutomationSSHKey))
	mux.HandleFunc("GET /api/v1/automation/scripts", s.authSvc.RequireRole(auth.RoleOperator, s.handleListAutomationScripts))
	mux.HandleFunc("POST /api/v1/automation/scripts", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateAutomationScript))
	mux.HandleFunc("DELETE /api/v1/automation/scripts/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteAutomationScript))
	mux.HandleFunc("POST /api/v1/automation/scripts/{id}/execute", s.authSvc.RequireRole(auth.RoleOperator, s.handleExecuteAutomationScript))
	mux.HandleFunc("GET /api/v1/automation/runs", s.authSvc.RequireRole(auth.RoleOperator, s.handleListAutomationRuns))

	// Phase 34: Monthly Traffic Quotas (GB/TB) & NAT Port Forwarding
	mux.HandleFunc("GET /api/v1/traffic/quotas", s.authSvc.RequireRole(auth.RoleViewer, s.handleListTrafficQuotas))
	mux.HandleFunc("PUT /api/v1/traffic/quotas", s.authSvc.RequireRole(auth.RoleOperator, s.handleSaveTrafficQuota))
	mux.HandleFunc("DELETE /api/v1/traffic/quotas/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteTrafficQuota))
	mux.HandleFunc("POST /api/v1/traffic/evaluate", s.authSvc.RequireRole(auth.RoleOperator, s.handleEvaluateTrafficQuotas))
	mux.HandleFunc("GET /api/v1/port-forwards", s.authSvc.RequireRole(auth.RoleViewer, s.handleListPortForwards))
	mux.HandleFunc("POST /api/v1/port-forwards", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreatePortForward))
	mux.HandleFunc("DELETE /api/v1/port-forwards/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeletePortForward))

	// Phase 35: 1-Click Self-Update (OTA) with SHA-256 Verification & Rollback
	mux.HandleFunc("GET /api/v1/ops/ota/status", s.authSvc.RequireRole(auth.RoleAdmin, s.handleOTAStatus))
	mux.HandleFunc("POST /api/v1/ops/ota/apply", s.authSvc.RequireRole(auth.RoleAdmin, s.handleOTAApply))
	mux.HandleFunc("POST /api/v1/ops/ota/rollback", s.authSvc.RequireRole(auth.RoleAdmin, s.handleOTARollback))

	// Dual-Stack IPAM (OVH / Hetzner / Scaleway / Leaseweb / Standard) + Cooldown Timers
	mux.HandleFunc("GET /api/v1/ipam/providers", s.authSvc.RequireRole(auth.RoleViewer, s.handleListIPAMProviders))
	mux.HandleFunc("GET /api/v1/ipam/pools", s.authSvc.RequireRole(auth.RoleViewer, s.handleListIPAMPools))
	mux.HandleFunc("POST /api/v1/ipam/pools", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateIPAMPool))
	mux.HandleFunc("DELETE /api/v1/ipam/pools/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteIPAMPool))
	mux.HandleFunc("GET /api/v1/ipam/pools/{id}/allocations", s.authSvc.RequireRole(auth.RoleViewer, s.handleListIPAMAllocations))
	mux.HandleFunc("POST /api/v1/ipam/pools/{id}/ips", s.authSvc.RequireRole(auth.RoleOperator, s.handleAddIPAMEntry))
	mux.HandleFunc("POST /api/v1/ipam/pools/{id}/allocate", s.authSvc.RequireRole(auth.RoleOperator, s.handleAllocateIPAM))
	mux.HandleFunc("POST /api/v1/ipam/allocations/{id}/release", s.authSvc.RequireRole(auth.RoleOperator, s.handleReleaseIPAM))

	// CSP Enterprise: Tamper-Evident Audit Verification, Self-Service Plan Resize & Host Overcommit Ratios
	mux.HandleFunc("GET /api/v1/audit/verify-chain", s.authSvc.RequireRole(auth.RoleViewer, s.handleVerifyAuditChain))
	mux.HandleFunc("POST /api/v1/tenant/instances/{hostId}/{name}/resize", s.authSvc.RequireTenantOrRole(auth.RoleOperator, false, s.handleTenantResizeInstance))
	mux.HandleFunc("GET /api/v1/ops/overcommit", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHostOvercommit))
	mux.HandleFunc("PUT /api/v1/ops/overcommit/{hostId}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveHostOvercommit))

	// vSphere-Parity: Native cluster.rebalance.*, Affinity/Anti-Affinity Rules & N+1 HA Admission Control
	mux.HandleFunc("GET /api/v1/hosts/{id}/cluster/rebalance-config", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetClusterRebalanceConfig))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/cluster/rebalance-config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateClusterRebalanceConfig))
	mux.HandleFunc("GET /api/v1/ops/placement-affinity", s.authSvc.RequireRole(auth.RoleViewer, s.handleListPlacementAffinityRules))
	mux.HandleFunc("POST /api/v1/ops/placement-affinity", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreatePlacementAffinityRule))
	mux.HandleFunc("DELETE /api/v1/ops/placement-affinity/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeletePlacementAffinityRule))
	mux.HandleFunc("GET /api/v1/ha/admission-control", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetHAAdmissionControl))
	mux.HandleFunc("PUT /api/v1/ha/admission-control/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveHAAdmissionConfig))

	// Strategic Enterprise Epics: vLCM Rolling Upgrades, Host Profiles, SPBM, Continuous DRS & Live vMotion
	s.registerVLCMRoutes(mux)
	s.registerHostProfileRoutes(mux)
	s.registerSPBMRoutes(mux)
	s.registerContinuousDRSRoutes(mux)

	// v0.6.0 Epics: Control-Plane HA, Live Storage vMotion, Hierarchical Resource Pools & Advanced Storage DRS
	s.registerControlPlaneHARoutes(mux)
	s.registerStorageVMotionRoutes(mux)
	s.registerResourcePoolRoutes(mux)
	s.registerStorageDRSRoutes(mux)

	// v0.7.0 Epics: NSX/OVN Tenant VPCs & Microsegmentation, L7 Load Balancing, VCF Operations (Rightsizing/What-If/Log Correlation) & Managed Kubernetes Lifecycle
	s.registerSDNVPCRoutes(mux)
	s.registerSDNL7Routes(mux)
	s.registerVCFOpsRoutes(mux)
	s.registerK8sLifecycleRoutes(mux)
	s.registerV080Routes(mux)
	s.registerIncus78Routes(mux)
	s.registerV010Routes(mux)

	// Healthcheck
	mux.HandleFunc("GET /api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "ts": time.Now().UTC()})
	})

	// Embedded SPA fallback
	mux.HandleFunc("/", s.handleSPA)

	return s.withMiddleware(mux)
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		origin := r.Header.Get("Origin")
		if origin != "" && s.devOrigin != "" && origin == s.devOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, If-Match")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if r.Body != nil && !allowsLargeBody(r.URL.Path) {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		if !s.allowControlRequest(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allowsLargeBody skips the 1 MiB JSON cap for routes that stream disk images or backup archives.
func allowsLargeBody(p string) bool {
	return strings.Contains(p, "/import") || strings.Contains(p, "/isos") || strings.Contains(p, "/proxmox/") || strings.Contains(p, "/images/upload")
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if s.staticFS == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("IncusCenter API running. Build the frontend with `npm run build` inside frontend/ to serve the UI here."))
		return
	}

	clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	if _, err := fs.Stat(s.staticFS, clean); err != nil {
		clean = "index.html"
	}
	data, err := fs.ReadFile(s.staticFS, clean)
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("IncusCenter API running. Frontend bundle not built yet."))
		return
	}

	switch {
	case strings.HasSuffix(clean, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(clean, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(clean, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(clean, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(clean, ".json"):
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := s.authSvc.HasUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hasUsers {
		writeJSON(w, http.StatusOK, map[string]any{
			"setup_required": true,
			"authenticated":  false,
		})
		return
	}
	oidcCfg, _ := s.loadOIDCConfig(r.Context())
	oidcEnabled := oidcCfg != nil && oidcCfg.Enabled && oidcCfg.IssuerURL != "" && oidcCfg.ClientID != ""
	oidcProvider := ""
	if oidcCfg != nil {
		oidcProvider = oidcCfg.ProviderName
	}

	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil || cookie.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"setup_required":     false,
			"authenticated":      false,
			"oidc_enabled":       oidcEnabled,
			"oidc_provider_name": oidcProvider,
		})
		return
	}
	user, _, err := s.authSvc.ValidateSession(r.Context(), cookie.Value)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"setup_required":     false,
			"authenticated":      false,
			"oidc_enabled":       oidcEnabled,
			"oidc_provider_name": oidcProvider,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required":     false,
		"authenticated":      true,
		"user":               user,
		"oidc_enabled":       oidcEnabled,
		"oidc_provider_name": oidcProvider,
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	hasUsers, err := s.authSvc.HasUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if hasUsers {
		writeError(w, http.StatusConflict, "initial setup already completed")
		return
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	user, err := s.authSvc.CreateUser(r.Context(), req.Username, req.DisplayName, req.Password, auth.RoleAdmin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, token, _, err := s.authSvc.Authenticate(r.Context(), user.Username, req.Password, clientIP(r), r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.SetSessionCookie(w, token)
	s.authSvc.RecordAudit(r.Context(), user, "auth.setup", "user", user.Username, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ip := clientIP(r)
	if locked, retryAfter := s.authSvc.CheckLoginThrottle(req.Username, ip); locked {
		s.authSvc.RecordAudit(r.Context(), nil, "auth.login.throttled", "user", req.Username, "throttled", map[string]string{"ip": ip})
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, auth.ErrLoginThrottled.Error())
		return
	}
	user, err := s.authSvc.VerifyCredentials(r.Context(), req.Username, req.Password)
	if err != nil {
		lockedNow, failCount := s.authSvc.RecordLoginFailure(req.Username, ip)
		s.authSvc.RecordAudit(r.Context(), nil, "auth.login", "user", req.Username, "failed", map[string]any{"ip": ip, "failures": failCount, "locked": lockedNow})
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	s.authSvc.ResetLoginThrottle(req.Username, ip)
	if user.TOTPEnabled {
		challenge, err := s.createTOTPChallenge(r.Context(), user.ID, "verify", "", clientIP(r), 5*time.Minute)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"totp_required":   true,
			"challenge_token": challenge,
		})
		return
	}
	if s.isTOTPRequiredLocal(r.Context()) {
		secret, err := auth.GenerateTOTPSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		challenge, err := s.createTOTPChallenge(r.Context(), user.ID, "enroll", secret, clientIP(r), 10*time.Minute)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"totp_enrollment_required": true,
			"challenge_token":          challenge,
			"secret":                   secret,
			"otpauth_uri":              auth.BuildOTPAuthURI(auth.TOTPIssuer, user.Username, secret),
		})
		return
	}
	token, _, err := s.authSvc.IssueSession(r.Context(), user, clientIP(r), r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.SetSessionCookie(w, token)
	s.authSvc.RecordAudit(r.Context(), user, "auth.login", "user", user.Username, "success", map[string]string{"ip": clientIP(r)})
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	sid := auth.SessionIDFromContext(r.Context())
	_ = s.authSvc.RevokeSession(r.Context(), sid)
	s.authSvc.ClearSessionCookie(w)
	s.authSvc.RecordAudit(r.Context(), user, "auth.logout", "session", sid, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.authSvc.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Username    string    `json:"username"`
		DisplayName string    `json:"display_name"`
		Password    string    `json:"password"`
		Role        auth.Role `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	u, err := s.authSvc.CreateUser(r.Context(), req.Username, req.DisplayName, req.Password, req.Role)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "user.create", "user", u.Username, "success", map[string]any{"role": u.Role})
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		DisplayName string    `json:"display_name"`
		Role        auth.Role `json:"role"`
		IsActive    bool      `json:"is_active"`
		Password    string    `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	u, err := s.authSvc.UpdateUser(r.Context(), id, req.DisplayName, req.Role, req.IsActive, req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "user.update", "user", u.Username, "success", map[string]any{"role": u.Role, "is_active": u.IsActive})
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Server) handleBindUserOIDCSub(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		OIDCSub string `json:"oidc_sub"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	sub := strings.TrimSpace(req.OIDCSub)
	if len(sub) > 512 {
		writeError(w, http.StatusBadRequest, "oidc_sub is too long")
		return
	}
	if err := s.authSvc.SetUserOIDCSub(r.Context(), id, sub); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		if errors.Is(err, auth.ErrOIDCSubTaken) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "user.oidc_sub", "user", strconv.FormatInt(id, 10), "success", map[string]any{"bound": sub != ""})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "oidc_sub": sub})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.authSvc.ListSessions(r.Context(), auth.SessionIDFromContext(r.Context()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	sid := r.PathValue("id")
	if err := s.authSvc.RevokeSession(r.Context(), sid); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "session.revoke", "session", sid, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.authSvc.ListAudit(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (s *Server) handleListHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.collector.ListHosts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

type hostCreateRequest struct {
	HostID                string                `json:"host_id,omitempty"`
	Name                  string                `json:"name"`
	Location              string                `json:"location"`
	EnvironmentTag        string                `json:"environment_tag"`
	Description           string                `json:"description"`
	TransportType         incus.TransportType   `json:"transport_type"`
	Endpoint              string                `json:"endpoint"`
	SSHUser               string                `json:"ssh_user"`
	SSHHostKeyFingerprint string                `json:"ssh_host_key_fingerprint"`
	TLSCertFingerprint    string                `json:"tls_cert_fingerprint"`
	SocketPath            string                `json:"socket_path"`
	PollIntervalSec       int                   `json:"poll_interval_sec"`
	Enabled               *bool                 `json:"enabled,omitempty"`
	Credentials           incus.HostCredentials `json:"credentials"`
}

func (s *Server) handleProbeHost(w http.ResponseWriter, r *http.Request) {
	var req hostCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	creds := req.Credentials
	if req.HostID != "" && creds == (incus.HostCredentials{}) {
		if stored, err := s.collector.GetHostCredentials(r.Context(), req.HostID); err == nil {
			creds = stored
		}
	}
	host := incus.HostRecord{
		Name:                  req.Name,
		TransportType:         req.TransportType,
		Endpoint:              req.Endpoint,
		SSHUser:               req.SSHUser,
		SSHHostKeyFingerprint: req.SSHHostKeyFingerprint,
		TLSCertFingerprint:    req.TLSCertFingerprint,
		SocketPath:            req.SocketPath,
	}
	res := incus.ProbeHost(r.Context(), host, creds)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCreateHost(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req hostCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Endpoint) == "" {
		writeError(w, http.StatusBadRequest, "name and endpoint are required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	h, err := s.collector.CreateHost(r.Context(), incus.HostRecord{
		Name:                  strings.TrimSpace(req.Name),
		Location:              strings.TrimSpace(req.Location),
		EnvironmentTag:        strings.TrimSpace(req.EnvironmentTag),
		Description:           strings.TrimSpace(req.Description),
		TransportType:         req.TransportType,
		Endpoint:              strings.TrimSpace(req.Endpoint),
		SSHUser:               strings.TrimSpace(req.SSHUser),
		SSHHostKeyFingerprint: strings.TrimSpace(req.SSHHostKeyFingerprint),
		TLSCertFingerprint:    strings.TrimSpace(req.TLSCertFingerprint),
		SocketPath:            strings.TrimSpace(req.SocketPath),
		PollIntervalSec:       req.PollIntervalSec,
		Enabled:               enabled,
	}, req.Credentials)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Trigger immediate poll in background with a detached context so it completes after HTTP response.
	go func(hostID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		s.collector.PollHost(ctx, hostID)
	}(h.ID)
	s.authSvc.RecordAudit(r.Context(), actor, "host.create", "host", h.Name, "success", map[string]any{
		"transport": h.TransportType,
		"endpoint":  h.Endpoint,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"host": h})
}

func (s *Server) handleUpdateHost(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req hostCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Name) == "" || strings.TrimSpace(req.Endpoint) == "" {
		writeError(w, http.StatusBadRequest, "name and endpoint are required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	h, err := s.collector.UpdateHost(r.Context(), id, incus.HostRecord{
		Name:                  strings.TrimSpace(req.Name),
		Location:              strings.TrimSpace(req.Location),
		EnvironmentTag:        strings.TrimSpace(req.EnvironmentTag),
		Description:           strings.TrimSpace(req.Description),
		TransportType:         req.TransportType,
		Endpoint:              strings.TrimSpace(req.Endpoint),
		SSHUser:               strings.TrimSpace(req.SSHUser),
		SSHHostKeyFingerprint: strings.TrimSpace(req.SSHHostKeyFingerprint),
		TLSCertFingerprint:    strings.TrimSpace(req.TLSCertFingerprint),
		SocketPath:            strings.TrimSpace(req.SocketPath),
		PollIntervalSec:       req.PollIntervalSec,
		Enabled:               enabled,
	}, req.Credentials)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.Enabled {
		go func(hostID string) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			s.collector.PollHost(ctx, hostID)
		}(h.ID)
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.update", "host", h.Name, "success", map[string]any{
		"host_id":   h.ID,
		"transport": h.TransportType,
		"endpoint":  h.Endpoint,
		"enabled":   h.Enabled,
	})
	writeJSON(w, http.StatusOK, map[string]any{"host": h})
}

func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.collector.DeleteHost(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.delete", "host", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleSyncHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.collector.PollHost(r.Context(), id)
	snap, err := s.collector.GetHostSnapshot(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleInventory(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.collector.GetAllSnapshots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hosts":        snaps,
		"generated_at": time.Now().UTC(),
	})
}

func (s *Server) handleGetInstance(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	inst, err := conn.GetInstance(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if profiles, err := conn.ListProfiles(r.Context(), project); err == nil {
		inst.ConfigOrigins = incus.ComputeConfigOrigins(inst, profiles)
	}
	// Incus 7.8 authorization_view_sensitive parity: strip sensitive keys for read-only viewers.
	actor := auth.UserFromContext(r.Context())
	sensitiveRedacted := 0
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		sensitiveRedacted = sanitizeInstanceSensitiveConfig(inst)
	}
	writeJSON(w, http.StatusOK, map[string]any{"instance": inst, "sensitive_keys_redacted": sensitiveRedacted})
}

func (s *Server) handleInstanceState(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	var req struct {
		Project string `json:"project"`
		Action  string `json:"action"` // start, stop, restart, freeze, unfreeze
		Force   bool   `json:"force"`
		Timeout int    `json:"timeout"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, req.Project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	allowed := map[string]bool{"start": true, "stop": true, "restart": true, "freeze": true, "unfreeze": true}
	if !allowed[req.Action] {
		writeError(w, http.StatusBadRequest, "unsupported state action")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	actionLabel := "instance." + req.Action
	if req.Force {
		actionLabel += ".force"
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, actionLabel, req.Project, "instance", name)

	op, err := conn.UpdateInstanceState(r.Context(), req.Project, name, req.Action, req.Force, req.Timeout)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, actionLabel, "instance", hostID+"/"+req.Project+"/"+name, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil && opID != "" {
		s.tasks.SetOperationID(r.Context(), task.ID, opID)
	}
	if err := waitAndVerifyOperation(r.Context(), conn, op); err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "failed", err.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, actionLabel, "instance", hostID+"/"+req.Project+"/"+name, "failed", map[string]any{"error": err.Error(), "operation_id": opID})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, actionLabel, "instance", hostID+"/"+req.Project+"/"+name, "success", map[string]any{"force": req.Force, "operation_id": opID})
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "operation": op})
}

// waitAndVerifyOperation waits for an async Incus operation to reach a terminal state and returns an error on Failure/Cancelled.
func waitAndVerifyOperation(ctx context.Context, conn incus.Connector, op *incus.Operation) error {
	if op == nil || op.ID == "" {
		return nil
	}
	if strings.EqualFold(op.Status, "Success") {
		return nil
	}
	if strings.EqualFold(op.Status, "Failure") || strings.EqualFold(op.Status, "Cancelled") {
		if op.Err != "" {
			return fmt.Errorf("%s", op.Err)
		}
		return fmt.Errorf("incus operation %s ended with status %s", op.ID, op.Status)
	}
	done, err := conn.WaitOperation(ctx, op.ID)
	if err != nil {
		return err
	}
	if done != nil {
		if done.Err != "" {
			return fmt.Errorf("%s", done.Err)
		}
		if strings.EqualFold(done.Status, "Failure") || strings.EqualFold(done.Status, "Cancelled") {
			return fmt.Errorf("incus operation %s ended with status %s", op.ID, done.Status)
		}
	}
	return nil
}

func (s *Server) handleInstanceConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}

	var patch incus.InstanceConfigPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if ifMatch := r.Header.Get("If-Match"); ifMatch != "" && patch.ETag == "" {
		patch.ETag = ifMatch
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	task, _ := s.tasks.Create(r.Context(), hostID, actor, "instance.configure", project, "instance", name)
	updated, err := conn.UpdateInstanceConfig(r.Context(), project, name, patch)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		status := http.StatusBadGateway
		if errors.Is(err, incus.ErrConflict) {
			status = http.StatusConflict
		}
		s.authSvc.RecordAudit(r.Context(), actor, "instance.configure", "instance", hostID+"/"+project+"/"+name, "failed", map[string]any{"error": err.Error()})
		writeError(w, status, err.Error())
		return
	}

	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, "", "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.configure", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"keys": patch.Config, "root_quota": patch.RootQuota})
	writeJSON(w, http.StatusOK, map[string]any{"instance": updated, "task": task})
}

func (s *Server) handleDeleteInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "instance.delete", project, "instance", name)
	op, err := conn.DeleteInstance(r.Context(), project, name)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		status := http.StatusBadGateway
		if errors.Is(err, incus.ErrProtected) {
			status = http.StatusConflict
		}
		s.authSvc.RecordAudit(r.Context(), actor, "instance.delete", "instance", hostID+"/"+project+"/"+name, "failed", map[string]any{"error": err.Error()})
		writeError(w, status, err.Error())
		return
	}

	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.delete", "instance", hostID+"/"+project+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

func (s *Server) handleHostMetrics(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	since := parseRangeParam(r.URL.Query().Get("range"))
	points, err := s.collector.QueryHostMetrics(r.Context(), hostID, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host_id": hostID,
		"range":   r.URL.Query().Get("range"),
		"points":  points,
	})
}

func (s *Server) handleInstanceMetrics(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	since := parseRangeParam(r.URL.Query().Get("range"))
	points, err := s.collector.QueryInstanceMetrics(r.Context(), hostID, project, name, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host_id":  hostID,
		"project":  project,
		"instance": name,
		"range":    r.URL.Query().Get("range"),
		"points":   points,
	})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tasks, err := s.tasks.ListRecent(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func parseRangeParam(raw string) time.Duration {
	switch raw {
	case "15m":
		return 15 * time.Minute
	case "6h":
		return 6 * time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	default:
		return time.Hour
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// ReconcileInterruptedTasks resolves any tasks left in 'pending' or 'running' state after a control-plane restart
// by querying their Incus operation_id for a real terminal status, or marking them 'unknown' if orphaned.
func (s *Server) ReconcileInterruptedTasks(ctx context.Context) int {
	rows, err := s.db.QueryContext(ctx, `SELECT id, host_id, COALESCE(operation_id, ''),action FROM tasks WHERE status IN ('pending', 'running')`)
	if err != nil {
		return 0
	}
	type pendingTask struct {
		id, hostID, opID, action string
	}
	var list []pendingTask
	for rows.Next() {
		var pt pendingTask
		if rows.Scan(&pt.id, &pt.hostID, &pt.opID, &pt.action) == nil {
			list = append(list, pt)
		}
	}
	_ = rows.Close()

	reconciled := 0
	for _, pt := range list {
		if pt.action == "instance.storage_vmotion" {
			s.tasks.Complete(ctx, pt.id, pt.opID, "unknown", "interrupted storage move: verify pool, member and guest state before retrying")
			reconciled++
			continue
		}
		if pt.opID == "" {
			s.tasks.Complete(ctx, pt.id, "", "unknown", "interrupted by control-plane restart before Incus operation ID was recorded")
			reconciled++
			continue
		}
		conn, _, err := s.collector.GetConnector(ctx, pt.hostID)
		if err != nil {
			s.tasks.Complete(ctx, pt.id, pt.opID, "unknown", "host unavailable during restart reconciliation: "+err.Error())
			reconciled++
			continue
		}
		op, err := conn.GetOperation(ctx, pt.opID)
		if err != nil || op == nil {
			s.tasks.Complete(ctx, pt.id, pt.opID, "unknown", "Incus operation no longer present after restart")
			reconciled++
			continue
		}
		switch strings.ToLower(op.Status) {
		case "success":
			s.tasks.Complete(ctx, pt.id, pt.opID, "succeeded", "")
		case "failure", "cancelled":
			msg := op.Err
			if msg == "" {
				msg = "operation ended with status " + op.Status
			}
			s.tasks.Complete(ctx, pt.id, pt.opID, "failed", msg)
		default:
			// Still running on Incus: wait for completion in background.
			if done, wErr := conn.WaitOperation(ctx, pt.opID); wErr != nil {
				s.tasks.Complete(ctx, pt.id, pt.opID, "failed", wErr.Error())
			} else if done != nil && (strings.EqualFold(done.Status, "Failure") || strings.EqualFold(done.Status, "Cancelled") || done.Err != "") {
				s.tasks.Complete(ctx, pt.id, pt.opID, "failed", firstNonEmptyStr(done.Err, done.Status))
			} else {
				s.tasks.Complete(ctx, pt.id, pt.opID, "succeeded", "")
			}
		}
		reconciled++
	}
	return reconciled
}
