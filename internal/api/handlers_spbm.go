package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

// --- Epic 3: Storage Policy Based Management (SPBM — Enforced Per-VM Storage Policies) ---

type storagePolicy struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Description        string    `json:"description"`
	Tier               string    `json:"tier"`
	RequiredDrivers    []string  `json:"required_drivers"`
	MinFreeGB          int       `json:"min_free_gb"`
	MaxIOPSRead        int       `json:"max_iops_read"`
	MaxIOPSWrite       int       `json:"max_iops_write"`
	MaxMBPSRead        int       `json:"max_mbps_read"`
	MaxMBPSWrite       int       `json:"max_mbps_write"`
	RequireEncryption  bool      `json:"require_encryption"`
	RequireReplication bool      `json:"require_replication"`
	Enforced           bool      `json:"enforced"`
	CreatedAt          time.Time `json:"created_at"`
}

type instanceStoragePolicyBinding struct {
	HostID        string    `json:"host_id"`
	Project       string    `json:"project"`
	InstanceName  string    `json:"instance_name"`
	PolicyID      string    `json:"policy_id"`
	PolicyName    string    `json:"policy_name,omitempty"`
	PoolName      string    `json:"pool_name,omitempty"`
	PoolDriver    string    `json:"pool_driver,omitempty"`
	Compliant     bool      `json:"compliant"`
	Violations    []string  `json:"violations"`
	LastCheckedAt time.Time `json:"last_checked_at"`
}

func (s *Server) registerSPBMRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/storage-policies", s.authSvc.RequireRole(auth.RoleViewer, s.handleListStoragePolicies))
	mux.HandleFunc("POST /api/v1/ops/storage-policies", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateStoragePolicy))
	mux.HandleFunc("DELETE /api/v1/ops/storage-policies/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteStoragePolicy))
	mux.HandleFunc("POST /api/v1/ops/storage-policies/assign", s.authSvc.RequireRole(auth.RoleOperator, s.handleAssignStoragePolicy))
	mux.HandleFunc("GET /api/v1/ops/storage-policies/compliance", s.authSvc.RequireRole(auth.RoleViewer, s.handleStoragePolicyCompliance))
}

func (s *Server) loadStoragePolicy(ctx context.Context, id string) (*storagePolicy, error) {
	var p storagePolicy
	var drvJ string
	var re, rr, enf int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, description, tier, required_drivers_json, min_free_gb, max_iops_read, max_iops_write, max_mbps_read, max_mbps_write, require_encryption, require_replication, enforced, created_at
		FROM storage_policies WHERE id = ?
	`, id).Scan(&p.ID, &p.Name, &p.Description, &p.Tier, &drvJ, &p.MinFreeGB, &p.MaxIOPSRead, &p.MaxIOPSWrite, &p.MaxMBPSRead, &p.MaxMBPSWrite, &re, &rr, &enf, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	p.RequireEncryption = re != 0
	p.RequireReplication = rr != 0
	p.Enforced = enf != 0
	_ = json.Unmarshal([]byte(drvJ), &p.RequiredDrivers)
	if p.RequiredDrivers == nil {
		p.RequiredDrivers = []string{}
	}
	return &p, nil
}

func (s *Server) handleListStoragePolicies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, description, tier, required_drivers_json, min_free_gb, max_iops_read, max_iops_write, max_mbps_read, max_mbps_write, require_encryption, require_replication, enforced, created_at
		FROM storage_policies ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []storagePolicy{}
	for rows.Next() {
		var p storagePolicy
		var drvJ string
		var re, rr, enf int
		if rows.Scan(&p.ID, &p.Name, &p.Description, &p.Tier, &drvJ, &p.MinFreeGB, &p.MaxIOPSRead, &p.MaxIOPSWrite, &p.MaxMBPSRead, &p.MaxMBPSWrite, &re, &rr, &enf, &p.CreatedAt) == nil {
			p.RequireEncryption = re != 0
			p.RequireReplication = rr != 0
			p.Enforced = enf != 0
			_ = json.Unmarshal([]byte(drvJ), &p.RequiredDrivers)
			if p.RequiredDrivers == nil {
				p.RequiredDrivers = []string{}
			}
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

func (s *Server) handleCreateStoragePolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req storagePolicy
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.Tier == "" {
		req.Tier = "silver-zfs"
	}
	if req.RequiredDrivers == nil {
		req.RequiredDrivers = []string{}
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	req.ID = "spbm-" + hex.EncodeToString(rnd[:])
	req.CreatedAt = time.Now().UTC()
	drvB, _ := json.Marshal(req.RequiredDrivers)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO storage_policies (id, name, description, tier, required_drivers_json, min_free_gb, max_iops_read, max_iops_write, max_mbps_read, max_mbps_write, require_encryption, require_replication, enforced, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, req.ID, req.Name, req.Description, req.Tier, string(drvB), req.MinFreeGB, req.MaxIOPSRead, req.MaxIOPSWrite, req.MaxMBPSRead, req.MaxMBPSWrite, b2i(req.RequireEncryption), b2i(req.RequireReplication), b2i(req.Enforced), req.CreatedAt)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "spbm.policy.create", "storage_policy", req.Name, "success", req)
	writeJSON(w, http.StatusCreated, map[string]any{"policy": req})
}

func (s *Server) handleDeleteStoragePolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM storage_policies WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "spbm.policy.delete", "storage_policy", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// evaluatePoolAgainstStoragePolicy checks whether a target storage pool satisfies an SPBM policy.
func evaluatePoolAgainstStoragePolicy(p *storagePolicy, pool *incus.StoragePool, hasReplication bool) (bool, []string) {
	var violations []string
	if pool == nil {
		return false, []string{"target storage pool not found in host inventory"}
	}
	if len(p.RequiredDrivers) > 0 {
		matched := false
		for _, d := range p.RequiredDrivers {
			if strings.EqualFold(strings.TrimSpace(d), strings.TrimSpace(pool.Driver)) {
				matched = true
				break
			}
		}
		if !matched {
			violations = append(violations, fmt.Sprintf("pool %q driver %q not in required drivers %v", pool.Name, pool.Driver, p.RequiredDrivers))
		}
	}
	if p.MinFreeGB > 0 && pool.SpaceTotal != nil && *pool.SpaceTotal > 0 {
		used := int64(0)
		if pool.SpaceUsed != nil {
			used = *pool.SpaceUsed
		}
		freeBytes := int64(0)
		if *pool.SpaceTotal > used {
			freeBytes = *pool.SpaceTotal - used
		}
		freeGB := float64(freeBytes) / (1024 * 1024 * 1024)
		if freeGB < float64(p.MinFreeGB) {
			violations = append(violations, fmt.Sprintf("pool %q free space %.1f GiB is below policy minimum %d GiB", pool.Name, freeGB, p.MinFreeGB))
		}
	}
	if p.RequireEncryption {
		enc := false
		if pool.Config != nil {
			for k, v := range pool.Config {
				kl := strings.ToLower(k)
				if (strings.Contains(kl, "encrypt") || strings.Contains(kl, "luks")) && (v == "true" || v == "1" || v == "on") {
					enc = true
					break
				}
			}
		}
		if !enc {
			violations = append(violations, fmt.Sprintf("pool %q does not advertise encryption enabled (required by policy %q)", pool.Name, p.Name))
		}
	}
	if p.RequireReplication && !hasReplication {
		violations = append(violations, fmt.Sprintf("instance has no active replication job (required by policy %q)", p.Name))
	}
	return len(violations) == 0, violations
}

// checkStoragePolicyForCreate enforces an optional StoragePolicyID during instance provisioning.
func (s *Server) checkStoragePolicyForCreate(ctx context.Context, hostID, project, instanceName, poolName, policyID string) (bool, string) {
	if strings.TrimSpace(policyID) == "" {
		return true, ""
	}
	if project == "" {
		project = "default"
	}
	p, err := s.loadStoragePolicy(ctx, policyID)
	if err != nil {
		return false, fmt.Sprintf("storage policy %q not found", policyID)
	}
	if !p.Enforced {
		return true, ""
	}
	snap, err := s.collector.GetHostSnapshot(ctx, hostID)
	if err != nil || snap == nil {
		return false, fmt.Sprintf("storage policy %q cannot be verified: host inventory unavailable", p.Name)
	}
	var targetPool *incus.StoragePool
	for i := range snap.StoragePools {
		if poolName == "" || strings.EqualFold(snap.StoragePools[i].Name, poolName) {
			targetPool = &snap.StoragePools[i]
			break
		}
	}
	return s.checkPoolPolicy(ctx, hostID, project, instanceName, targetPool, p)
}

func (s *Server) checkPoolPolicy(ctx context.Context, hostID, project, instanceName string, targetPool *incus.StoragePool, p *storagePolicy) (bool, string) {
	hasRepl := false
	if instanceName != "" {
		var cnt int
		if s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM replication_jobs WHERE source_host_id = ? AND source_project = ? AND instance_name = ? AND enabled = 1`, hostID, project, instanceName).Scan(&cnt) == nil && cnt > 0 {
			hasRepl = true
		}
	}
	ok, violations := evaluatePoolAgainstStoragePolicy(p, targetPool, hasRepl)
	if !ok {
		return false, fmt.Sprintf("provisioning blocked by SPBM policy %q: %s", p.Name, strings.Join(violations, "; "))
	}
	return true, ""
}

func (s *Server) handleAssignStoragePolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		PolicyID     string `json:"policy_id"`
		ApplyLimits  bool   `json:"apply_limits"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.HostID == "" || req.InstanceName == "" || req.PolicyID == "" {
		writeError(w, http.StatusBadRequest, "host_id, instance_name, and policy_id are required")
		return
	}
	p, err := s.loadStoragePolicy(r.Context(), req.PolicyID)
	if err != nil {
		writeError(w, http.StatusNotFound, "storage policy not found")
		return
	}

	// Evaluate compliance right away
	binding := s.evaluateInstanceStoragePolicy(r.Context(), req.HostID, req.Project, req.InstanceName, p)
	if p.Enforced && !binding.Compliant {
		writeError(w, http.StatusConflict, fmt.Sprintf("SPBM policy %q violated: %s", p.Name, strings.Join(binding.Violations, "; ")))
		return
	}

	// Optionally push IOPS/MBps caps onto the instance's root disk device via Incus API
	appliedLimits := map[string]string{}
	if req.ApplyLimits && (p.MaxIOPSRead > 0 || p.MaxIOPSWrite > 0 || p.MaxMBPSRead > 0 || p.MaxMBPSWrite > 0) {
		if conn, _, cErr := s.collector.GetConnector(r.Context(), req.HostID); cErr == nil {
			if inst, gErr := conn.GetInstance(r.Context(), req.Project, req.InstanceName); gErr == nil && inst != nil {
				rootDev := map[string]string{}
				for k, v := range inst.ExpandedDevices["root"] {
					rootDev[k] = v
				}
				if p.MaxIOPSRead > 0 {
					rootDev["limits.read"] = fmt.Sprintf("%diops", p.MaxIOPSRead)
					appliedLimits["limits.read"] = rootDev["limits.read"]
				} else if p.MaxMBPSRead > 0 {
					rootDev["limits.read"] = fmt.Sprintf("%dMiB", p.MaxMBPSRead)
					appliedLimits["limits.read"] = rootDev["limits.read"]
				}
				if p.MaxIOPSWrite > 0 {
					rootDev["limits.write"] = fmt.Sprintf("%diops", p.MaxIOPSWrite)
					appliedLimits["limits.write"] = rootDev["limits.write"]
				} else if p.MaxMBPSWrite > 0 {
					rootDev["limits.write"] = fmt.Sprintf("%dMiB", p.MaxMBPSWrite)
					appliedLimits["limits.write"] = rootDev["limits.write"]
				}
				if len(appliedLimits) > 0 {
					_, _ = conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, incus.InstanceConfigPatch{Devices: map[string]map[string]string{"root": rootDev}})
				}
			}
		}
	}

	vB, _ := json.Marshal(binding.Violations)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO instance_storage_policies (host_id, project, instance_name, policy_id, compliant, violations_json, last_checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET
			policy_id = excluded.policy_id,
			compliant = excluded.compliant,
			violations_json = excluded.violations_json,
			last_checked_at = excluded.last_checked_at
	`, req.HostID, req.Project, req.InstanceName, req.PolicyID, b2i(binding.Compliant), string(vB), time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "spbm.assign", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"policy_id": req.PolicyID, "compliant": binding.Compliant, "applied_limits": appliedLimits,
	})
	writeJSON(w, http.StatusOK, map[string]any{"binding": binding, "applied_limits": appliedLimits})
}

func (s *Server) evaluateInstanceStoragePolicy(ctx context.Context, hostID, project, instName string, p *storagePolicy) instanceStoragePolicyBinding {
	b := instanceStoragePolicyBinding{
		HostID: hostID, Project: project, InstanceName: instName,
		PolicyID: p.ID, PolicyName: p.Name, Compliant: true,
		Violations: []string{}, LastCheckedAt: time.Now().UTC(),
	}
	snap, err := s.collector.GetHostSnapshot(ctx, hostID)
	if err != nil || snap == nil {
		b.Compliant = false
		b.Violations = []string{"host inventory unavailable"}
		return b
	}
	poolName := findInstanceRootPool(snap, project, instName)
	b.PoolName = poolName
	var pool *incus.StoragePool
	for i := range snap.StoragePools {
		if poolName == "" || strings.EqualFold(snap.StoragePools[i].Name, poolName) {
			pool = &snap.StoragePools[i]
			b.PoolName = pool.Name
			b.PoolDriver = pool.Driver
			break
		}
	}
	hasRepl := false
	var cnt int
	if s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM replication_jobs WHERE source_host_id = ? AND source_project = ? AND instance_name = ? AND enabled = 1`, hostID, project, instName).Scan(&cnt) == nil && cnt > 0 {
		hasRepl = true
	}
	b.Compliant, b.Violations = evaluatePoolAgainstStoragePolicy(p, pool, hasRepl)
	return b
}

func findInstanceRootPool(snap *collector.HostSnapshot, project, instName string) string {
	for _, inst := range snap.Instances {
		ip := inst.Project
		if ip == "" {
			ip = "default"
		}
		if ip == project && inst.Name == instName {
			if root, ok := inst.ExpandedDevices["root"]; ok {
				return root["pool"]
			}
		}
	}
	return ""
}

func (s *Server) handleStoragePolicyCompliance(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT host_id, project, instance_name, policy_id FROM instance_storage_policies ORDER BY instance_name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type ref struct{ h, pr, name, pid string }
	var refs []ref
	for rows.Next() {
		var x ref
		if rows.Scan(&x.h, &x.pr, &x.name, &x.pid) == nil {
			refs = append(refs, x)
		}
	}
	out := make([]instanceStoragePolicyBinding, 0, len(refs))
	compliantCnt := 0
	for _, x := range refs {
		p, pErr := s.loadStoragePolicy(r.Context(), x.pid)
		if pErr != nil {
			continue
		}
		b := s.evaluateInstanceStoragePolicy(r.Context(), x.h, x.pr, x.name, p)
		if b.Compliant {
			compliantCnt++
		}
		vB, _ := json.Marshal(b.Violations)
		_, _ = s.db.ExecContext(r.Context(), `UPDATE instance_storage_policies SET compliant = ?, violations_json = ?, last_checked_at = ? WHERE host_id = ? AND project = ? AND instance_name = ?`,
			b2i(b.Compliant), string(vB), b.LastCheckedAt, x.h, x.pr, x.name)
		out = append(out, b)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bindings":        out,
		"total":           len(out),
		"compliant_count": compliantCnt,
		"all_compliant":   compliantCnt == len(out),
	})
}
