package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

type Tenant struct {
	ID           int64           `json:"id"`
	Slug         string          `json:"slug"`
	Name         string          `json:"name"`
	Status       string          `json:"status"`
	ContactEmail string          `json:"contact_email"`
	Notes        string          `json:"notes"`
	CreatedAt    time.Time       `json:"created_at"`
	Quotas       *TenantQuotas   `json:"quotas,omitempty"`
	Usage        *TenantUsage    `json:"usage,omitempty"`
	ProjectCount int             `json:"project_count,omitempty"`
	UserCount    int             `json:"user_count,omitempty"`
}

type TenantProjectBinding struct {
	ID                  string    `json:"id"`
	TenantID            int64     `json:"tenant_id"`
	HostID              string    `json:"host_id"`
	HostName            string    `json:"host_name,omitempty"`
	IncusProject        string    `json:"incus_project"`
	AllowedStoragePools []string  `json:"allowed_storage_pools"`
	AllowedNetworks     []string  `json:"allowed_networks"`
	CreatedAt           time.Time `json:"created_at"`
}

type TenantQuotas struct {
	TenantID        int64 `json:"tenant_id"`
	MaxInstances    int   `json:"max_instances"`
	MaxVCPU         int   `json:"max_vcpu"`
	MaxMemoryMB     int   `json:"max_memory_mb"`
	MaxDiskGB       int   `json:"max_disk_gb"`
	MaxSnapshots    int   `json:"max_snapshots"`
	MaxBackups      int   `json:"max_backups"`
	MaxPublicIPs    int   `json:"max_public_ips"`
	AllowVMs        bool  `json:"allow_vms"`
	AllowContainers bool  `json:"allow_containers"`
	AllowOCI        bool  `json:"allow_oci"`
	AllowOVN        bool  `json:"allow_ovn"`
}

type TenantUsage struct {
	Instances int `json:"instances"`
	VCPU      int `json:"vcpu"`
	MemoryMB  int `json:"memory_mb"`
	DiskGB    int `json:"disk_gb"`
}

type TenantScope struct {
	Tenant   Tenant
	Projects []TenantProjectBinding
	Quotas   TenantQuotas
}

type ServiceCatalogItem struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Category          string    `json:"category"` // iaas, caas, paas, vps
	Description       string    `json:"description"`
	WorkloadType      string    `json:"workload_type"` // vm, container, oci, compose
	ImageSource       string    `json:"image_source"`
	ComposeYAML       string    `json:"compose_yaml,omitempty"`
	VCPU              int       `json:"vcpu"`
	MemoryMB          int       `json:"memory_mb"`
	DiskGB            int       `json:"disk_gb"`
	MonthlyPriceCents int       `json:"monthly_price_cents"`
	HourlyPriceCents  int       `json:"hourly_price_cents"`
	Enabled           bool      `json:"enabled"`
	CreatedAt         time.Time `json:"created_at"`
}

func (s *Server) registerPhase26Routes(mux *http.ServeMux) {
	// Provider Admin: Tenant & Catalog management
	mux.HandleFunc("GET /api/v1/tenants", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListTenants))
	mux.HandleFunc("POST /api/v1/tenants", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateTenant))
	mux.HandleFunc("PUT /api/v1/tenants/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateTenant))
	mux.HandleFunc("DELETE /api/v1/tenants/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteTenant))
	mux.HandleFunc("PUT /api/v1/tenants/{id}/quotas", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateTenantQuotas))
	mux.HandleFunc("GET /api/v1/tenants/{id}/projects", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListTenantProjects))
	mux.HandleFunc("POST /api/v1/tenants/{id}/projects", s.authSvc.RequireRole(auth.RoleAdmin, s.handleBindTenantProject))
	mux.HandleFunc("DELETE /api/v1/tenants/{id}/projects/{bindingId}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUnbindTenantProject))
	mux.HandleFunc("GET /api/v1/tenants/{id}/users", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListTenantUsers))
	mux.HandleFunc("POST /api/v1/tenants/{id}/users", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateTenantUser))
	mux.HandleFunc("PUT /api/v1/tenants/{id}/users/{userId}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateTenantUser))
	mux.HandleFunc("DELETE /api/v1/tenants/{id}/users/{userId}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteTenantUser))

	// Service Catalog (readable by all authenticated users, writable by global admin)
	mux.HandleFunc("GET /api/v1/catalog", s.authSvc.RequireAuthenticated(s.handleListCatalog))
	mux.HandleFunc("POST /api/v1/catalog", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveCatalogItem))
	mux.HandleFunc("DELETE /api/v1/catalog/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteCatalogItem))

	// Tenant Self-Service Portal (strictly isolated to caller's TenantScope)
	mux.HandleFunc("GET /api/v1/tenant/me", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, false, s.handleTenantMe))
	mux.HandleFunc("POST /api/v1/tenant/deploy", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, false, s.handleTenantDeploy))
	mux.HandleFunc("POST /api/v1/tenant/instances/{hostId}/{project}/{name}/state", s.authSvc.RequireTenantOrRole(auth.RoleOperator, false, s.handleTenantInstanceState))
	mux.HandleFunc("DELETE /api/v1/tenant/instances/{hostId}/{project}/{name}", s.authSvc.RequireTenantOrRole(auth.RoleOperator, false, s.handleTenantDeleteInstance))

	// Tenant Team, Invitations & Per-Tenant OIDC (tenant_admin or global admin)
	mux.HandleFunc("GET /api/v1/tenant/team", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleTenantTeam))
	mux.HandleFunc("POST /api/v1/tenant/invitations", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleCreateTenantInvitation))
	mux.HandleFunc("DELETE /api/v1/tenant/invitations/{id}", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleDeleteTenantInvitation))
	mux.HandleFunc("GET /api/v1/tenant/oidc", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleListTenantOIDC))
	mux.HandleFunc("POST /api/v1/tenant/oidc", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleSaveTenantOIDC))
	mux.HandleFunc("DELETE /api/v1/tenant/oidc/{id}", s.authSvc.RequireTenantOrRole(auth.RoleAdmin, true, s.handleDeleteTenantOIDC))

	// Public invite preview & acceptance
	mux.HandleFunc("GET /api/v1/auth/invite/{token}", s.handlePreviewInvite)
	mux.HandleFunc("POST /api/v1/auth/invite/{token}/accept", s.handleAcceptInvite)
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)

func (s *Server) loadTenantScope(ctx context.Context, tenantID int64) (*TenantScope, error) {
	var t Tenant
	err := s.db.QueryRowContext(ctx,
		`SELECT id, slug, name, status, contact_email, notes, created_at FROM tenants WHERE id = ?`, tenantID,
	).Scan(&t.ID, &t.Slug, &t.Name, &t.Status, &t.ContactEmail, &t.Notes, &t.CreatedAt)
	if err != nil {
		return nil, errors.New("tenant not found")
	}
	if t.Status != "active" {
		return nil, errors.New("tenant account is suspended")
	}
	q := s.loadTenantQuotas(ctx, tenantID)
	projects, err := s.listTenantProjectBindings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return &TenantScope{Tenant: t, Projects: projects, Quotas: q}, nil
}

func (s *Server) loadTenantQuotas(ctx context.Context, tenantID int64) TenantQuotas {
	q := TenantQuotas{
		TenantID:        tenantID,
		MaxInstances:    10,
		MaxVCPU:         16,
		MaxMemoryMB:     32768,
		MaxDiskGB:       250,
		MaxSnapshots:    50,
		MaxBackups:      20,
		MaxPublicIPs:    4,
		AllowVMs:        true,
		AllowContainers: true,
		AllowOCI:        true,
		AllowOVN:        false,
	}
	var aVM, aCT, aOCI, aOVN int
	err := s.db.QueryRowContext(ctx, `
		SELECT max_instances, max_vcpu, max_memory_mb, max_disk_gb, max_snapshots, max_backups, max_public_ips,
		       allow_vms, allow_containers, allow_oci, allow_ovn
		FROM tenant_quotas WHERE tenant_id = ?
	`, tenantID).Scan(
		&q.MaxInstances, &q.MaxVCPU, &q.MaxMemoryMB, &q.MaxDiskGB, &q.MaxSnapshots, &q.MaxBackups, &q.MaxPublicIPs,
		&aVM, &aCT, &aOCI, &aOVN,
	)
	if err == nil {
		q.AllowVMs = aVM == 1
		q.AllowContainers = aCT == 1
		q.AllowOCI = aOCI == 1
		q.AllowOVN = aOVN == 1
	}
	return q
}

func (s *Server) listTenantProjectBindings(ctx context.Context, tenantID int64) ([]TenantProjectBinding, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT tp.id, tp.tenant_id, tp.host_id, COALESCE(h.name, tp.host_id), tp.incus_project,
		       tp.allowed_storage_pools_json, tp.allowed_networks_json, tp.created_at
		FROM tenant_projects tp
		LEFT JOIN hosts h ON h.id = tp.host_id
		WHERE tp.tenant_id = ?
		ORDER BY tp.created_at ASC
	`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TenantProjectBinding
	for rows.Next() {
		var b TenantProjectBinding
		var poolsJSON, netsJSON string
		if err := rows.Scan(&b.ID, &b.TenantID, &b.HostID, &b.HostName, &b.IncusProject, &poolsJSON, &netsJSON, &b.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(poolsJSON), &b.AllowedStoragePools)
		_ = json.Unmarshal([]byte(netsJSON), &b.AllowedNetworks)
		if b.AllowedStoragePools == nil {
			b.AllowedStoragePools = []string{}
		}
		if b.AllowedNetworks == nil {
			b.AllowedNetworks = []string{}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (sc *TenantScope) CanAccessProject(hostID, project string) bool {
	if sc == nil {
		return false
	}
	for _, p := range sc.Projects {
		if p.HostID == hostID && p.IncusProject == project {
			return true
		}
	}
	return false
}

func parseLimitInt(v string, fallback int) int {
	v = strings.TrimSpace(v)
	if v == "" {
		return fallback
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return fallback
}

func parseMemoryLimitMB(v string) int {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" {
		return 1024
	}
	mult := 1.0
	for _, suf := range []struct {
		s string
		m float64
	}{
		{"GIB", 1024}, {"GB", 1024}, {"G", 1024},
		{"MIB", 1}, {"MB", 1}, {"M", 1},
		{"TIB", 1024 * 1024}, {"TB", 1024 * 1024},
	} {
		if strings.HasSuffix(v, suf.s) {
			v = strings.TrimSpace(strings.TrimSuffix(v, suf.s))
			mult = suf.m
			break
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		return int(f * mult)
	}
	return 1024
}

func parseDiskLimitGB(v string) int {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" {
		return 10
	}
	mult := 1.0
	for _, suf := range []struct {
		s string
		m float64
	}{
		{"TIB", 1024}, {"TB", 1024},
		{"GIB", 1}, {"GB", 1}, {"G", 1},
		{"MIB", 1.0 / 1024.0}, {"MB", 1.0 / 1024.0},
	} {
		if strings.HasSuffix(v, suf.s) {
			v = strings.TrimSpace(strings.TrimSuffix(v, suf.s))
			mult = suf.m
			break
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		res := int(f * mult)
		if res < 1 {
			return 1
		}
		return res
	}
	return 10
}

func (s *Server) computeTenantUsage(ctx context.Context, sc *TenantScope) (TenantUsage, []map[string]any) {
	var usage TenantUsage
	var instances []map[string]any
	if s.collector == nil || sc == nil {
		return usage, instances
	}
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return usage, instances
	}
	for _, snap := range snaps {
		for _, inst := range snap.Instances {
			if !sc.CanAccessProject(snap.Host.ID, inst.Project) {
				continue
			}
			usage.Instances++
			vcpu := parseLimitInt(inst.ExpandedConfig["limits.cpu"], 1)
			memMB := parseMemoryLimitMB(inst.ExpandedConfig["limits.memory"])
			diskGB := 10
			if rootDev, ok := inst.ExpandedDevices["root"]; ok {
				diskGB = parseDiskLimitGB(rootDev["size"])
			}
			usage.VCPU += vcpu
			usage.MemoryMB += memMB
			usage.DiskGB += diskGB

			// Sanitized instance view (never leaks provider SSH/host details).
			var ips []string
			if inst.State != nil {
				for iface, netInfo := range inst.State.Network {
					if iface == "lo" {
						continue
					}
					for _, a := range netInfo.Addresses {
						if a.Scope == "global" {
							ips = append(ips, a.Address)
						}
					}
				}
			}
			instances = append(instances, map[string]any{
				"host_id":       snap.Host.ID,
				"host_region":   snap.Host.Location,
				"project":       inst.Project,
				"name":          inst.Name,
				"status":        inst.Status,
				"workload_kind": inst.WorkloadKind,
				"type":          inst.Type,
				"vcpu":          vcpu,
				"memory_mb":     memMB,
				"disk_gb":       diskGB,
				"ip_addresses":  ips,
				"created_at":    inst.CreatedAt,
			})
		}
	}
	return usage, instances
}

func (s *Server) checkTenantQuota(sc *TenantScope, cur TenantUsage, workloadType string, addVCPU, addMemMB, addDiskGB int) error {
	q := sc.Quotas
	switch strings.ToLower(workloadType) {
	case "vm", "virtual-machine":
		if !q.AllowVMs {
			return errors.New("virtual machines are not enabled on your tenant plan")
		}
	case "oci", "compose":
		if !q.AllowOCI {
			return errors.New("OCI/Compose workloads are not enabled on your tenant plan")
		}
	default:
		if !q.AllowContainers {
			return errors.New("containers are not enabled on your tenant plan")
		}
	}
	if cur.Instances+1 > q.MaxInstances {
		return fmt.Errorf("You have reached your tenant limit of %d instance(s) (%d/%d in use). Delete an existing workload or contact your provider to increase your quota.", q.MaxInstances, cur.Instances, q.MaxInstances)
	}
	if cur.VCPU+addVCPU > q.MaxVCPU {
		return fmt.Errorf("This deployment requires %d vCPU, which exceeds your remaining tenant quota (%d/%d vCPU in use).", addVCPU, cur.VCPU, q.MaxVCPU)
	}
	if cur.MemoryMB+addMemMB > q.MaxMemoryMB {
		return fmt.Errorf("This deployment requires %d MiB RAM, which exceeds your remaining tenant quota (%d/%d MiB in use).", addMemMB, cur.MemoryMB, q.MaxMemoryMB)
	}
	if cur.DiskGB+addDiskGB > q.MaxDiskGB {
		return fmt.Errorf("This deployment requires %d GiB storage, which exceeds your remaining tenant quota (%d/%d GiB in use).", addDiskGB, cur.DiskGB, q.MaxDiskGB)
	}
	return nil
}

// --- Provider Admin Handlers ---

func (s *Server) handleListTenants(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT t.id, t.slug, t.name, t.status, t.contact_email, t.notes, t.created_at,
		       (SELECT COUNT(*) FROM tenant_projects tp WHERE tp.tenant_id = t.id),
		       (SELECT COUNT(*) FROM users u WHERE u.tenant_id = t.id)
		FROM tenants t ORDER BY t.name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []Tenant{}
	for rows.Next() {
		var t Tenant
		if err := rows.Scan(&t.ID, &t.Slug, &t.Name, &t.Status, &t.ContactEmail, &t.Notes, &t.CreatedAt, &t.ProjectCount, &t.UserCount); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		q := s.loadTenantQuotas(r.Context(), t.ID)
		t.Quotas = &q
		if sc, err := s.loadTenantScope(r.Context(), t.ID); err == nil {
			u, _ := s.computeTenantUsage(r.Context(), sc)
			t.Usage = &u
		}
		out = append(out, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"tenants": out})
}

func (s *Server) handleCreateTenant(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		ContactEmail string `json:"contact_email"`
		Notes        string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Slug = strings.ToLower(strings.TrimSpace(req.Slug))
	req.Name = strings.TrimSpace(req.Name)
	if !slugRe.MatchString(req.Slug) {
		writeError(w, http.StatusBadRequest, "slug must be 2-41 lowercase alphanumeric characters or hyphens")
		return
	}
	if req.Name == "" {
		req.Name = req.Slug
	}
	var id int64
	err := s.db.QueryRowContext(r.Context(),
		`INSERT INTO tenants (slug, name, contact_email, notes) VALUES (?, ?, ?, ?) RETURNING id`,
		req.Slug, req.Name, strings.TrimSpace(req.ContactEmail), strings.TrimSpace(req.Notes),
	).Scan(&id)
	if err != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("create tenant failed: %v", err))
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `INSERT OR IGNORE INTO tenant_quotas (tenant_id) VALUES (?)`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.create", "tenant", req.Slug, "success", map[string]any{"id": id})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "slug": req.Slug, "name": req.Name})
}

func (s *Server) handleUpdateTenant(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	var req struct {
		Name         string `json:"name"`
		Status       string `json:"status"`
		ContactEmail string `json:"contact_email"`
		Notes        string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Status != "active" && req.Status != "suspended" {
		req.Status = "active"
	}
	_, err = s.db.ExecContext(r.Context(),
		`UPDATE tenants SET name = ?, status = ?, contact_email = ?, notes = ? WHERE id = ?`,
		strings.TrimSpace(req.Name), req.Status, strings.TrimSpace(req.ContactEmail), strings.TrimSpace(req.Notes), id,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.update", "tenant", strconv.FormatInt(id, 10), "success", map[string]any{"status": req.Status})
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated"})
}

func (s *Server) handleDeleteTenant(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM users WHERE tenant_id = ?`, id)
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM tenants WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.delete", "tenant", strconv.FormatInt(id, 10), "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleUpdateTenantQuotas(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	var q TenantQuotas
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO tenant_quotas (tenant_id, max_instances, max_vcpu, max_memory_mb, max_disk_gb, max_snapshots, max_backups, max_public_ips, allow_vms, allow_containers, allow_oci, allow_ovn, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(tenant_id) DO UPDATE SET
			max_instances = excluded.max_instances,
			max_vcpu = excluded.max_vcpu,
			max_memory_mb = excluded.max_memory_mb,
			max_disk_gb = excluded.max_disk_gb,
			max_snapshots = excluded.max_snapshots,
			max_backups = excluded.max_backups,
			max_public_ips = excluded.max_public_ips,
			allow_vms = excluded.allow_vms,
			allow_containers = excluded.allow_containers,
			allow_oci = excluded.allow_oci,
			allow_ovn = excluded.allow_ovn,
			updated_at = CURRENT_TIMESTAMP
	`, id, q.MaxInstances, q.MaxVCPU, q.MaxMemoryMB, q.MaxDiskGB, q.MaxSnapshots, q.MaxBackups, q.MaxPublicIPs,
		b2i(q.AllowVMs), b2i(q.AllowContainers), b2i(q.AllowOCI), b2i(q.AllowOVN))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.quotas.update", "tenant", strconv.FormatInt(id, 10), "success", q)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleListTenantProjects(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	projects, err := s.listTenantProjectBindings(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if projects == nil {
		projects = []TenantProjectBinding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

// handleBindTenantProject binds an existing Incus project OR provisions a new Incus project on the target host.
func (s *Server) handleBindTenantProject(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	var req struct {
		HostID              string   `json:"host_id"`
		IncusProject        string   `json:"incus_project"`
		CreateIncusProject  bool     `json:"create_incus_project"`
		AllowedStoragePools []string `json:"allowed_storage_pools"`
		AllowedNetworks     []string `json:"allowed_networks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.IncusProject = strings.TrimSpace(req.IncusProject)
	if req.HostID == "" || req.IncusProject == "" {
		writeError(w, http.StatusBadRequest, "host_id and incus_project are required")
		return
	}

	if req.CreateIncusProject && s.collector != nil {
		conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("host connector unavailable: %v", err))
			return
		}
		q := s.loadTenantQuotas(r.Context(), tenantID)
		projCfg := map[string]string{
			"features.images":          "true",
			"features.profiles":        "true",
			"features.storage.volumes": "true",
			"limits.instances":         strconv.Itoa(q.MaxInstances),
			"limits.cpu":               strconv.Itoa(q.MaxVCPU),
			"limits.memory":            fmt.Sprintf("%dMiB", q.MaxMemoryMB),
		}
		if err := conn.CreateProject(r.Context(), req.IncusProject, fmt.Sprintf("Tenant #%d isolated project", tenantID), projCfg); err != nil {
			writeError(w, http.StatusBadGateway, fmt.Sprintf("failed to provision Incus project %q: %v", req.IncusProject, err))
			return
		}
	}

	if req.AllowedStoragePools == nil {
		req.AllowedStoragePools = []string{}
	}
	if req.AllowedNetworks == nil {
		req.AllowedNetworks = []string{}
	}
	poolsJSON, _ := json.Marshal(req.AllowedStoragePools)
	netsJSON, _ := json.Marshal(req.AllowedNetworks)
	bid, _ := crypto.RandomHex(6)
	bindingID := "tp-" + bid
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project, allowed_storage_pools_json, allowed_networks_json)
		VALUES (?, ?, ?, ?, ?, ?)
	`, bindingID, tenantID, req.HostID, req.IncusProject, string(poolsJSON), string(netsJSON))
	if err != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("project already bound: %v", err))
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.project.bind", "tenant", strconv.FormatInt(tenantID, 10), "success", map[string]any{
		"host_id": req.HostID, "project": req.IncusProject, "provisioned": req.CreateIncusProject,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"id": bindingID, "provisioned": req.CreateIncusProject})
}

func (s *Server) handleUnbindTenantProject(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	bindingID := r.PathValue("bindingId")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM tenant_projects WHERE id = ?`, bindingID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.project.unbind", "tenant_project", bindingID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": bindingID})
}

func (s *Server) handleListTenantUsers(w http.ResponseWriter, r *http.Request) {
	tenantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, username, display_name, COALESCE(email, ''), role, is_active, COALESCE(totp_enabled, 0), created_at, last_login_at
		FROM users WHERE tenant_id = ? ORDER BY username ASC
	`, tenantID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []auth.User{}
	for rows.Next() {
		var u auth.User
		var role string
		var active, totp int
		var lastLogin sql.NullTime
		if rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &active, &totp, &u.CreatedAt, &lastLogin) == nil {
			u.Role = auth.Role(role)
			u.IsActive = active == 1
			u.TOTPEnabled = totp == 1
			tid := tenantID
			u.TenantID = &tid
			if lastLogin.Valid {
				t := lastLogin.Time
				u.LastLoginAt = &t
			}
			out = append(out, u)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (s *Server) handleUpdateTenantUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	userID, err := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	existing, err := s.authSvc.GetUser(r.Context(), userID)
	if err != nil || existing.TenantID == nil || *existing.TenantID != tenantID {
		writeError(w, http.StatusNotFound, "tenant user not found")
		return
	}
	var req struct {
		DisplayName string    `json:"display_name"`
		Email       string    `json:"email"`
		Role        auth.Role `json:"role"`
		IsActive    bool      `json:"is_active"`
		NewPassword string    `json:"new_password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !auth.IsTenantRole(req.Role) {
		req.Role = existing.Role
	}
	if req.DisplayName == "" {
		req.DisplayName = existing.DisplayName
	}
	if req.NewPassword != "" && len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}
	updated, err := s.authSvc.UpdateUser(r.Context(), userID, req.DisplayName, req.Role, req.IsActive, req.NewPassword)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE users SET email = ? WHERE id = ?`, strings.TrimSpace(strings.ToLower(req.Email)), userID)
	updated.Email = strings.TrimSpace(strings.ToLower(req.Email))
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.user.update", "user", updated.Username, "success", map[string]any{
		"tenant_id": tenantID, "role": req.Role, "is_active": req.IsActive, "password_changed": req.NewPassword != "",
	})
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}

func (s *Server) handleDeleteTenantUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	userID, err := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	existing, err := s.authSvc.GetUser(r.Context(), userID)
	if err != nil || existing.TenantID == nil || *existing.TenantID != tenantID {
		writeError(w, http.StatusNotFound, "tenant user not found")
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE user_id = ?`, userID)
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM users WHERE id = ? AND tenant_id = ?`, userID, tenantID)
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.user.delete", "user", existing.Username, "success", map[string]any{"tenant_id": tenantID})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": userID})
}

func (s *Server) handleCreateTenantUser(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tenantID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid tenant id")
		return
	}
	var req struct {
		Username    string    `json:"username"`
		DisplayName string    `json:"display_name"`
		Email       string    `json:"email"`
		Password    string    `json:"password"`
		Role        auth.Role `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !auth.IsTenantRole(req.Role) {
		req.Role = auth.RoleTenantUser
	}
	u, err := s.authSvc.CreateTenantUser(r.Context(), req.Username, req.DisplayName, req.Email, req.Password, req.Role, tenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.user.create", "user", u.Username, "success", map[string]any{"tenant_id": tenantID, "role": req.Role})
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

// --- Service Catalog ---

func (s *Server) seedDefaultCatalogIfEmpty(ctx context.Context) {
	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_catalog_items`).Scan(&cnt); err != nil || cnt > 0 {
		return
	}
	defaults := []ServiceCatalogItem{
		{ID: "cat-vps-s", Name: "VPS Small (Ubuntu 26.04 VM)", Category: "vps", Description: "2 vCPU · 4 GiB RAM · 40 GiB NVMe KVM Virtual Machine", WorkloadType: "vm", ImageSource: "images:ubuntu/26.04", VCPU: 2, MemoryMB: 4096, DiskGB: 40, MonthlyPriceCents: 1200, HourlyPriceCents: 2, Enabled: true},
		{ID: "cat-vps-m", Name: "VPS Medium (Debian 13 VM)", Category: "iaas", Description: "4 vCPU · 8 GiB RAM · 80 GiB NVMe KVM Virtual Machine", WorkloadType: "vm", ImageSource: "images:debian/13", VCPU: 4, MemoryMB: 8192, DiskGB: 80, MonthlyPriceCents: 2400, HourlyPriceCents: 4, Enabled: true},
		{ID: "cat-ct-dev", Name: "Linux Container (Ubuntu 26.04)", Category: "caas", Description: "2 vCPU · 2 GiB RAM · 20 GiB System Container", WorkloadType: "container", ImageSource: "images:ubuntu/26.04", VCPU: 2, MemoryMB: 2048, DiskGB: 20, MonthlyPriceCents: 600, HourlyPriceCents: 1, Enabled: true},
		{ID: "cat-paas-nginx", Name: "NGINX Web App (OCI)", Category: "paas", Description: "1 vCPU · 1 GiB RAM · 10 GiB Managed OCI Container", WorkloadType: "oci", ImageSource: "docker.io/library/nginx:alpine", VCPU: 1, MemoryMB: 1024, DiskGB: 10, MonthlyPriceCents: 400, HourlyPriceCents: 1, Enabled: true},
	}
	for _, d := range defaults {
		_, _ = s.db.ExecContext(ctx, `
			INSERT OR IGNORE INTO service_catalog_items (id, name, category, description, workload_type, image_source, compose_yaml, vcpu, memory_mb, disk_gb, monthly_price_cents, hourly_price_cents, enabled)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
		`, d.ID, d.Name, d.Category, d.Description, d.WorkloadType, d.ImageSource, d.ComposeYAML, d.VCPU, d.MemoryMB, d.DiskGB, d.MonthlyPriceCents, d.HourlyPriceCents)
	}
}

func (s *Server) handleListCatalog(w http.ResponseWriter, r *http.Request) {
	s.seedDefaultCatalogIfEmpty(r.Context())
	user := auth.UserFromContext(r.Context())
	q := `SELECT id, name, category, description, workload_type, image_source, compose_yaml, vcpu, memory_mb, disk_gb, monthly_price_cents, hourly_price_cents, enabled, created_at FROM service_catalog_items`
	if user != nil && auth.IsTenantRole(user.Role) {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY category ASC, monthly_price_cents ASC`
	rows, err := s.db.QueryContext(r.Context(), q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []ServiceCatalogItem{}
	for rows.Next() {
		var c ServiceCatalogItem
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.Category, &c.Description, &c.WorkloadType, &c.ImageSource, &c.ComposeYAML, &c.VCPU, &c.MemoryMB, &c.DiskGB, &c.MonthlyPriceCents, &c.HourlyPriceCents, &en, &c.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		c.Enabled = en == 1
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleSaveCatalogItem(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var c ServiceCatalogItem
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if c.ID == "" {
		id, _ := crypto.RandomHex(5)
		c.ID = "cat-" + id
	}
	en := 0
	if c.Enabled {
		en = 1
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO service_catalog_items (id, name, category, description, workload_type, image_source, compose_yaml, vcpu, memory_mb, disk_gb, monthly_price_cents, hourly_price_cents, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, category = excluded.category, description = excluded.description,
			workload_type = excluded.workload_type, image_source = excluded.image_source, compose_yaml = excluded.compose_yaml,
			vcpu = excluded.vcpu, memory_mb = excluded.memory_mb, disk_gb = excluded.disk_gb,
			monthly_price_cents = excluded.monthly_price_cents, hourly_price_cents = excluded.hourly_price_cents, enabled = excluded.enabled
	`, c.ID, c.Name, c.Category, c.Description, c.WorkloadType, c.ImageSource, c.ComposeYAML, c.VCPU, c.MemoryMB, c.DiskGB, c.MonthlyPriceCents, c.HourlyPriceCents, en)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "catalog.save", "catalog", c.Name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"item": c})
}

func (s *Server) handleDeleteCatalogItem(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM service_catalog_items WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "catalog.delete", "catalog", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// --- Tenant Self-Service Handlers (Zero-Leak Isolated) ---

func (s *Server) resolveTargetTenantID(r *http.Request) (int64, error) {
	user := auth.UserFromContext(r.Context())
	if user == nil {
		return 0, errors.New("unauthenticated")
	}
	if auth.IsTenantRole(user.Role) {
		if user.TenantID == nil || *user.TenantID <= 0 {
			return 0, errors.New("no tenant assigned")
		}
		return *user.TenantID, nil
	}
	// Global admin may inspect a specific tenant via ?tenant_id=
	if tidStr := r.URL.Query().Get("tenant_id"); tidStr != "" {
		return strconv.ParseInt(tidStr, 10, 64)
	}
	return 0, errors.New("tenant_id required")
}

func (s *Server) handleTenantMe(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	sc, err := s.loadTenantScope(r.Context(), tid)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	usage, instances := s.computeTenantUsage(r.Context(), sc)
	if instances == nil {
		instances = []map[string]any{}
	}
	// Sanitized project targets (no provider endpoint/SSH/host secrets).
	targets := make([]map[string]any, 0, len(sc.Projects))
	for _, p := range sc.Projects {
		targets = append(targets, map[string]any{
			"id":                    p.ID,
			"host_id":               p.HostID,
			"project":               p.IncusProject,
			"allowed_storage_pools": p.AllowedStoragePools,
			"allowed_networks":      p.AllowedNetworks,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant":    sc.Tenant,
		"quotas":    sc.Quotas,
		"usage":     usage,
		"projects":  targets,
		"instances": instances,
	})
}

func (s *Server) handleTenantDeploy(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	sc, err := s.loadTenantScope(r.Context(), tid)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var req struct {
		CatalogItemID string `json:"catalog_item_id"`
		HostID        string `json:"host_id"`
		Project       string `json:"project"`
		Name          string `json:"name"`
		VCPU          int    `json:"vcpu"`
		MemoryMB      int    `json:"memory_mb"`
		DiskGB        int    `json:"disk_gb"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.ToLower(strings.TrimSpace(req.Name))
	if req.Name == "" || !slugRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "valid instance name is required (lowercase alphanumeric/hyphens)")
		return
	}
	if !sc.CanAccessProject(req.HostID, req.Project) {
		writeError(w, http.StatusForbidden, "target host/project is outside your tenant scope")
		return
	}

	var cat ServiceCatalogItem
	var en int
	err = s.db.QueryRowContext(r.Context(), `
		SELECT id, name, category, workload_type, image_source, vcpu, memory_mb, disk_gb, enabled
		FROM service_catalog_items WHERE id = ?
	`, req.CatalogItemID).Scan(&cat.ID, &cat.Name, &cat.Category, &cat.WorkloadType, &cat.ImageSource, &cat.VCPU, &cat.MemoryMB, &cat.DiskGB, &en)
	if err != nil || en != 1 {
		writeError(w, http.StatusBadRequest, "catalog item not found or disabled")
		return
	}
	vcpu := cat.VCPU
	if req.VCPU > 0 {
		vcpu = req.VCPU
	}
	memMB := cat.MemoryMB
	if req.MemoryMB > 0 {
		memMB = req.MemoryMB
	}
	diskGB := cat.DiskGB
	if req.DiskGB > 0 {
		diskGB = req.DiskGB
	}

	usage, _ := s.computeTenantUsage(r.Context(), sc)
	if err := s.checkTenantQuota(sc, usage, cat.WorkloadType, vcpu, memMB, diskGB); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	// Enforce the exact same unified affinity & placement policies as regular instance creation.
	if snaps, sErr := s.collector.GetAllSnapshots(r.Context()); sErr == nil {
		if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, req.HostID, req.Name, req.Project); !allowed {
			writeError(w, http.StatusConflict, reason)
			return
		}
	}
	// Enforce the exact same N+1 HA Admission Control reserve check as regular instance creation.
	if okAdm, admReason := s.checkAdmissionForNewWorkload(r.Context(), req.HostID, vcpu, memMB); !okAdm {
		writeError(w, http.StatusConflict, admReason)
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var op *incus.Operation
	desc := fmt.Sprintf("Deployed by %s (%s) from catalog %s", user.Username, sc.Tenant.Slug, cat.Name)
	if cat.WorkloadType == "oci" {
		registry, repo, tag := parseOCIImageRef(cat.ImageSource)
		ociSpec := incus.OCIDeploySpec{
			Project:     req.Project,
			Name:        req.Name,
			Description: desc,
			Registry:    registry,
			Repository:  repo,
			Tag:         tag,
			Profiles:    []string{"default"},
			CPULimit:    strconv.Itoa(vcpu),
			MemoryLimit: fmt.Sprintf("%dMiB", memMB),
			AutoStart:   true,
			StartNow:    true,
		}
		op, err = conn.CreateOCIInstance(r.Context(), ociSpec)
	} else {
		instType := "container"
		if cat.WorkloadType == "vm" {
			instType = "virtual-machine"
		}
		spec := incus.InstanceCreateSpec{
			Project:      req.Project,
			Name:         req.Name,
			Description:  desc,
			Type:         instType,
			SourceType:   "remote",
			RemoteServer: "https://images.linuxcontainers.org",
			RemoteAlias:  strings.TrimPrefix(cat.ImageSource, "images:"),
			Profiles:     []string{"default"},
			RootSize:     fmt.Sprintf("%dGiB", diskGB),
			CPULimit:     strconv.Itoa(vcpu),
			MemoryLimit:  fmt.Sprintf("%dMiB", memMB),
			StartNow:     true,
		}
		op, err = conn.CreateInstance(r.Context(), spec)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("deploy failed: %v", err))
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	s.authSvc.RecordAudit(r.Context(), user, "tenant.deploy", "instance", req.Project+"/"+req.Name, "success", map[string]any{
		"tenant": sc.Tenant.Slug, "catalog": cat.ID, "vcpu": vcpu, "memory_mb": memMB, "disk_gb": diskGB,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "deploying", "operation_id": opID, "name": req.Name})
}

func (s *Server) handleTenantInstanceState(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	hostID := r.PathValue("hostId")
	project := r.PathValue("project")
	name := r.PathValue("name")
	if auth.IsTenantRole(user.Role) {
		if user.TenantID == nil {
			writeError(w, http.StatusForbidden, "no tenant assigned")
			return
		}
		sc, err := s.loadTenantScope(r.Context(), *user.TenantID)
		if err != nil || !sc.CanAccessProject(hostID, project) {
			writeError(w, http.StatusForbidden, "instance is outside your tenant scope")
			return
		}
	}
	var req struct {
		Action string `json:"action"`
		Force  bool   `json:"force"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	op, err := conn.UpdateInstanceState(r.Context(), project, name, req.Action, req.Force, 30)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	s.authSvc.RecordAudit(r.Context(), user, "tenant.instance."+req.Action, "instance", project+"/"+name, "success", nil)
	writeJSON(w, http.StatusAccepted, map[string]any{"operation_id": opID})
}

func (s *Server) handleTenantDeleteInstance(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	hostID := r.PathValue("hostId")
	project := r.PathValue("project")
	name := r.PathValue("name")
	if auth.IsTenantRole(user.Role) {
		if user.TenantID == nil {
			writeError(w, http.StatusForbidden, "no tenant assigned")
			return
		}
		sc, err := s.loadTenantScope(r.Context(), *user.TenantID)
		if err != nil || !sc.CanAccessProject(hostID, project) {
			writeError(w, http.StatusForbidden, "instance is outside your tenant scope")
			return
		}
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	op, err := conn.DeleteInstance(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	s.authSvc.RecordAudit(r.Context(), user, "tenant.instance.delete", "instance", project+"/"+name, "success", nil)
	writeJSON(w, http.StatusAccepted, map[string]any{"operation_id": opID})
}

// --- Tenant Team, Invitations & Per-Tenant OIDC ---

func (s *Server) handleTenantTeam(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	uRows, err := s.db.QueryContext(r.Context(),
		`SELECT id, username, display_name, COALESCE(email,''), role, is_active, COALESCE(totp_enabled,0), created_at FROM users WHERE tenant_id = ? ORDER BY username ASC`, tid,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer uRows.Close()
	members := []map[string]any{}
	for uRows.Next() {
		var id int64
		var uname, dname, email, role string
		var active, totp int
		var created time.Time
		if uRows.Scan(&id, &uname, &dname, &email, &role, &active, &totp, &created) == nil {
			members = append(members, map[string]any{
				"id": id, "username": uname, "display_name": dname, "email": email,
				"role": role, "is_active": active == 1, "totp_enabled": totp == 1, "created_at": created,
			})
		}
	}
	iRows, err := s.db.QueryContext(r.Context(),
		`SELECT id, email, role, invited_by, expires_at, accepted_at, created_at FROM tenant_invitations WHERE tenant_id = ? ORDER BY created_at DESC`, tid,
	)
	invites := []map[string]any{}
	if err == nil {
		defer iRows.Close()
		for iRows.Next() {
			var id, email, role, invBy string
			var exp, created time.Time
			var acc sql.NullTime
			if iRows.Scan(&id, &email, &role, &invBy, &exp, &acc, &created) == nil {
				m := map[string]any{"id": id, "email": email, "role": role, "invited_by": invBy, "expires_at": exp, "created_at": created}
				if acc.Valid {
					m["accepted_at"] = acc.Time
				}
				invites = append(invites, m)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members, "invitations": invites})
}

func (s *Server) handleCreateTenantInvitation(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var req struct {
		Email string    `json:"email"`
		Role  auth.Role `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	if req.Email == "" || !strings.Contains(req.Email, "@") {
		writeError(w, http.StatusBadRequest, "valid email is required")
		return
	}
	if !auth.IsTenantRole(req.Role) {
		req.Role = auth.RoleTenantUser
	}
	rawTok, _ := crypto.RandomHex(24)
	invID, _ := crypto.RandomHex(6)
	expires := time.Now().UTC().Add(72 * time.Hour)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO tenant_invitations (id, tenant_id, email, role, token_hash, invited_by, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, "inv-"+invID, tid, req.Email, string(req.Role), crypto.HashToken(rawTok), actor.Username, expires)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tenant.invite.create", "tenant", strconv.FormatInt(tid, 10), "success", map[string]any{"email": req.Email, "role": req.Role})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           "inv-" + invID,
		"invite_token": rawTok,
		"invite_url":   fmt.Sprintf("/?invite=%s", rawTok),
		"expires_at":   expires,
	})
}

func (s *Server) handleDeleteTenantInvitation(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM tenant_invitations WHERE id = ? AND tenant_id = ?`, r.PathValue("id"), tid)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": r.PathValue("id")})
}

func (s *Server) handlePreviewInvite(w http.ResponseWriter, r *http.Request) {
	tokHash := crypto.HashToken(strings.TrimSpace(r.PathValue("token")))
	var email, role, tenantName string
	var expires time.Time
	var accepted sql.NullTime
	err := s.db.QueryRowContext(r.Context(), `
		SELECT i.email, i.role, t.name, i.expires_at, i.accepted_at
		FROM tenant_invitations i
		JOIN tenants t ON t.id = i.tenant_id
		WHERE i.token_hash = ?
	`, tokHash).Scan(&email, &role, &tenantName, &expires, &accepted)
	if err != nil || accepted.Valid || time.Now().UTC().After(expires) {
		writeError(w, http.StatusNotFound, "invitation is invalid or expired")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"email": email, "role": role, "tenant_name": tenantName, "expires_at": expires})
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	tokHash := crypto.HashToken(strings.TrimSpace(r.PathValue("token")))
	var invID, email, role string
	var tenantID int64
	var expires time.Time
	var accepted sql.NullTime
	err := s.db.QueryRowContext(r.Context(), `
		SELECT id, tenant_id, email, role, expires_at, accepted_at
		FROM tenant_invitations WHERE token_hash = ?
	`, tokHash).Scan(&invID, &tenantID, &email, &role, &expires, &accepted)
	if err != nil || accepted.Valid || time.Now().UTC().After(expires) {
		writeError(w, http.StatusBadRequest, "invitation is invalid or expired")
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
	if len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}
	user, err := s.authSvc.CreateTenantUser(r.Context(), req.Username, req.DisplayName, email, req.Password, auth.Role(role), tenantID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE tenant_invitations SET accepted_at = CURRENT_TIMESTAMP WHERE id = ?`, invID)
	tok, _, err := s.authSvc.IssueSession(r.Context(), user, clientIP(r), r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.SetSessionCookie(w, tok)
	s.authSvc.RecordAudit(r.Context(), user, "tenant.invite.accept", "user", user.Username, "success", map[string]any{"tenant_id": tenantID})
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (s *Server) handleListTenantOIDC(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, issuer_url, client_id, scopes, default_role, enabled, created_at
		FROM tenant_oidc_providers WHERE tenant_id = ? ORDER BY name ASC
	`, tid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, issuer, cid, scopes, defRole string
		var en int
		var created time.Time
		if rows.Scan(&id, &name, &issuer, &cid, &scopes, &defRole, &en, &created) == nil {
			out = append(out, map[string]any{
				"id": id, "name": name, "issuer_url": issuer, "client_id": cid,
				"scopes": scopes, "default_role": defRole, "enabled": en == 1, "created_at": created,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handleSaveTenantOIDC(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var req struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		IssuerURL    string `json:"issuer_url"`
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Scopes       string `json:"scopes"`
		DefaultRole  string `json:"default_role"`
		Enabled      bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.ID == "" {
		id, _ := crypto.RandomHex(5)
		req.ID = "toidc-" + id
	}
	if req.Scopes == "" {
		req.Scopes = "openid profile email"
	}
	if req.DefaultRole != "tenant_admin" {
		req.DefaultRole = "tenant_user"
	}
	enc := ""
	if req.ClientSecret != "" {
		enc, _ = s.vault.Encrypt([]byte(req.ClientSecret))
	}
	en := 0
	if req.Enabled {
		en = 1
	}
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO tenant_oidc_providers (id, tenant_id, name, issuer_url, client_id, client_secret_enc, scopes, default_role, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, issuer_url = excluded.issuer_url, client_id = excluded.client_id,
			client_secret_enc = CASE WHEN excluded.client_secret_enc != '' THEN excluded.client_secret_enc ELSE tenant_oidc_providers.client_secret_enc END,
			scopes = excluded.scopes, default_role = excluded.default_role, enabled = excluded.enabled
	`, req.ID, tid, strings.TrimSpace(req.Name), strings.TrimSpace(req.IssuerURL), strings.TrimSpace(req.ClientID), enc, req.Scopes, req.DefaultRole, en)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": req.ID})
}

func (s *Server) handleDeleteTenantOIDC(w http.ResponseWriter, r *http.Request) {
	tid, err := s.resolveTargetTenantID(r)
	if err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM tenant_oidc_providers WHERE id = ? AND tenant_id = ?`, r.PathValue("id"), tid)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": r.PathValue("id")})
}

// parseOCIImageRef splits an OCI image reference (e.g. "docker.io/library/nginx:alpine" or "ghcr.io/org/app:v1")
// into a registry base URL, repository path, and tag for Incus's native OCI protocol.
func parseOCIImageRef(ref string) (registry, repo, tag string) {
	ref = strings.TrimSpace(ref)
	registry = "https://docker.io"
	tag = "latest"
	if ref == "" {
		return registry, "library/nginx", "alpine"
	}
	// Split tag (ignore port colon in registry hostname by looking after the last '/')
	lastSlash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > lastSlash {
		tag = ref[colon+1:]
		ref = ref[:colon]
	}
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) == 2 && (strings.Contains(parts[0], ".") || strings.Contains(parts[0], ":") || parts[0] == "localhost") {
		host := parts[0]
		if !strings.HasPrefix(host, "http://") && !strings.HasPrefix(host, "https://") {
			registry = "https://" + host
		} else {
			registry = host
		}
		repo = parts[1]
	} else {
		repo = ref
	}
	return registry, repo, tag
}
