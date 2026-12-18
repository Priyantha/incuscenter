package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// --- v0.6.0 Epic 3: Hierarchical Resource Pools (Reservations, Limits, Shares & Admission) ---

type resourcePoolMember struct {
	ID           string    `json:"id"`
	PoolID       string    `json:"pool_id"`
	HostID       string    `json:"host_id"`
	Project      string    `json:"project"`
	InstanceName string    `json:"instance_name"`
	VCPUs        int       `json:"vcpus"`
	MemoryMB     int       `json:"memory_mb"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
}

type resourcePool struct {
	ID                    string               `json:"id"`
	Name                  string               `json:"name"`
	ParentID              string               `json:"parent_id"`
	HostID                string               `json:"host_id"`
	CPUReservation        int                  `json:"cpu_reservation"`
	CPULimit              int                  `json:"cpu_limit"` // 0 = unlimited
	CPUShares             int                  `json:"cpu_shares"`
	MemoryReservationMB   int                  `json:"memory_reservation_mb"`
	MemoryLimitMB         int                  `json:"memory_limit_mb"` // 0 = unlimited
	MemoryShares          int                  `json:"memory_shares"`
	ExpandableReservation bool                 `json:"expandable_reservation"`
	Description           string               `json:"description"`
	CreatedAt             time.Time            `json:"created_at"`
	UpdatedAt             time.Time            `json:"updated_at"`
	UsedVCPUs             int                  `json:"used_vcpus"`
	UsedMemoryMB          int                  `json:"used_memory_mb"`
	MemberCount           int                  `json:"member_count"`
	Compliant             bool                 `json:"compliant"`
	Members               []resourcePoolMember `json:"members"`
}

func (s *Server) registerResourcePoolRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/resource-pools", s.authSvc.RequireRole(auth.RoleViewer, s.handleListResourcePools))
	mux.HandleFunc("POST /api/v1/ops/resource-pools", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateResourcePool))
	mux.HandleFunc("PUT /api/v1/ops/resource-pools/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateResourcePool))
	mux.HandleFunc("DELETE /api/v1/ops/resource-pools/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteResourcePool))
	mux.HandleFunc("POST /api/v1/ops/resource-pools/{id}/members", s.authSvc.RequireRole(auth.RoleOperator, s.handleAssignResourcePoolMember))
	mux.HandleFunc("DELETE /api/v1/ops/resource-pools/{id}/members/{memberId}", s.authSvc.RequireRole(auth.RoleOperator, s.handleRemoveResourcePoolMember))
}

func sharesToIncusCPUPriority(shares int) string {
	// Map vSphere-style shares (500=Low, 1000=Normal, 2000=High, up to 10000) to Incus limits.cpu.priority (0..10).
	switch {
	case shares <= 500:
		return "3"
	case shares <= 1000:
		return "5"
	case shares <= 2000:
		return "8"
	default:
		return "10"
	}
}

func (s *Server) loadResourcePoolsWithUsage(ctx context.Context) ([]resourcePool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, parent_id, host_id, cpu_reservation, cpu_limit, cpu_shares,
		       memory_reservation_mb, memory_limit_mb, memory_shares, expandable_reservation,
		       description, created_at, updated_at
		FROM resource_pools ORDER BY parent_id ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pools := []resourcePool{}
	byID := map[string]int{}
	for rows.Next() {
		var p resourcePool
		var exp int
		if rows.Scan(&p.ID, &p.Name, &p.ParentID, &p.HostID, &p.CPUReservation, &p.CPULimit, &p.CPUShares,
			&p.MemoryReservationMB, &p.MemoryLimitMB, &p.MemoryShares, &exp, &p.Description, &p.CreatedAt, &p.UpdatedAt) == nil {
			p.ExpandableReservation = exp != 0
			p.Members = []resourcePoolMember{}
			byID[p.ID] = len(pools)
			pools = append(pools, p)
		}
	}

	// Build live instance resource lookup from collector snapshots.
	type instRes struct {
		vcpus  int
		memMB  int
		status string
	}
	instMap := map[string]instRes{}
	if snaps, sErr := s.collector.GetAllSnapshots(ctx); sErr == nil {
		for _, sn := range snaps {
			for _, inst := range sn.Instances {
				proj := inst.Project
				if proj == "" {
					proj = "default"
				}
				vcpu, _ := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"]))
				if vcpu <= 0 {
					vcpu = 1
				}
				memMB := parseMemMB(inst.ExpandedConfig["limits.memory"])
				if memMB <= 0 {
					memMB = 512
				}
				instMap[sn.Host.ID+"/"+proj+"/"+inst.Name] = instRes{vcpus: vcpu, memMB: memMB, status: inst.Status}
			}
		}
	}

	mRows, err := s.db.QueryContext(ctx, `
		SELECT id, pool_id, host_id, project, instance_name, created_at
		FROM resource_pool_members ORDER BY created_at ASC
	`)
	if err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var m resourcePoolMember
			if mRows.Scan(&m.ID, &m.PoolID, &m.HostID, &m.Project, &m.InstanceName, &m.CreatedAt) == nil {
				if ir, ok := instMap[m.HostID+"/"+m.Project+"/"+m.InstanceName]; ok {
					m.VCPUs = ir.vcpus
					m.MemoryMB = ir.memMB
					m.Status = ir.status
				} else {
					m.VCPUs = 1
					m.MemoryMB = 512
					m.Status = "Unknown"
				}
				if idx, ok := byID[m.PoolID]; ok {
					pools[idx].Members = append(pools[idx].Members, m)
					pools[idx].MemberCount++
					pools[idx].UsedVCPUs += m.VCPUs
					pools[idx].UsedMemoryMB += m.MemoryMB
				}
			}
		}
	}

	// Roll up child pool usage into parent pools (up to depth 5 to guard against malformed trees).
	for depth := 0; depth < 5; depth++ {
		changed := false
		for i := range pools {
			if pools[i].ParentID == "" {
				continue
			}
			if pIdx, ok := byID[pools[i].ParentID]; ok && depth == 0 {
				pools[pIdx].UsedVCPUs += pools[i].UsedVCPUs
				pools[pIdx].UsedMemoryMB += pools[i].UsedMemoryMB
				pools[pIdx].MemberCount += pools[i].MemberCount
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	for i := range pools {
		cpuOK := pools[i].CPULimit == 0 || pools[i].UsedVCPUs <= pools[i].CPULimit
		memOK := pools[i].MemoryLimitMB == 0 || pools[i].UsedMemoryMB <= pools[i].MemoryLimitMB
		pools[i].Compliant = cpuOK && memOK
	}
	return pools, nil
}

func (s *Server) handleListResourcePools(w http.ResponseWriter, r *http.Request) {
	pools, err := s.loadResourcePoolsWithUsage(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": pools})
}

func (s *Server) validateParentReservationAdmission(ctx context.Context, parentID, excludePoolID string, cpuRes, memResMB int) error {
	if parentID == "" {
		return nil
	}
	var pCPULim, pCPURes, pMemLim, pMemRes, pExp int
	err := s.db.QueryRowContext(ctx, `
		SELECT cpu_limit, cpu_reservation, memory_limit_mb, memory_reservation_mb, expandable_reservation
		FROM resource_pools WHERE id = ?
	`, parentID).Scan(&pCPULim, &pCPURes, &pMemLim, &pMemRes, &pExp)
	if err != nil {
		return fmt.Errorf("parent resource pool %q not found", parentID)
	}
	if pExp != 0 {
		return nil
	}
	var sibCPU, sibMem int
	_ = s.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cpu_reservation), 0), COALESCE(SUM(memory_reservation_mb), 0)
		FROM resource_pools WHERE parent_id = ? AND id != ?
	`, parentID, excludePoolID).Scan(&sibCPU, &sibMem)
	if pCPURes > 0 && sibCPU+cpuRes > pCPURes {
		return fmt.Errorf("child CPU reservation (%d + %d) exceeds non-expandable parent reservation (%d vCPU)", sibCPU, cpuRes, pCPURes)
	}
	if pMemRes > 0 && sibMem+memResMB > pMemRes {
		return fmt.Errorf("child Memory reservation (%d + %d MiB) exceeds non-expandable parent reservation (%d MiB)", sibMem, memResMB, pMemRes)
	}
	return nil
}

func (s *Server) handleCreateResourcePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name                  string `json:"name"`
		ParentID              string `json:"parent_id"`
		HostID                string `json:"host_id"`
		CPUReservation        int    `json:"cpu_reservation"`
		CPULimit              int    `json:"cpu_limit"`
		CPUShares             int    `json:"cpu_shares"`
		MemoryReservationMB   int    `json:"memory_reservation_mb"`
		MemoryLimitMB         int    `json:"memory_limit_mb"`
		MemoryShares          int    `json:"memory_shares"`
		ExpandableReservation *bool  `json:"expandable_reservation"`
		Description           string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.CPUShares <= 0 {
		req.CPUShares = 1000
	}
	if req.MemoryShares <= 0 {
		req.MemoryShares = 1000
	}
	if req.CPULimit > 0 && req.CPUReservation > req.CPULimit {
		writeError(w, http.StatusBadRequest, "cpu_reservation cannot exceed cpu_limit")
		return
	}
	if req.MemoryLimitMB > 0 && req.MemoryReservationMB > req.MemoryLimitMB {
		writeError(w, http.StatusBadRequest, "memory_reservation_mb cannot exceed memory_limit_mb")
		return
	}
	if err := s.validateParentReservationAdmission(r.Context(), strings.TrimSpace(req.ParentID), "", req.CPUReservation, req.MemoryReservationMB); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	exp := true
	if req.ExpandableReservation != nil {
		exp = *req.ExpandableReservation
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	id := "rpool-" + hex.EncodeToString(rnd[:])
	now := time.Now().UTC()
	if _, err := s.db.ExecContext(r.Context(), `
		INSERT INTO resource_pools (id, name, parent_id, host_id, cpu_reservation, cpu_limit, cpu_shares,
			memory_reservation_mb, memory_limit_mb, memory_shares, expandable_reservation, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, strings.TrimSpace(req.ParentID), strings.TrimSpace(req.HostID),
		req.CPUReservation, req.CPULimit, req.CPUShares, req.MemoryReservationMB, req.MemoryLimitMB, req.MemoryShares,
		b2i(exp), strings.TrimSpace(req.Description), now, now); err != nil {
		writeError(w, http.StatusConflict, "create resource pool: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.create", "resource_pool", id, "success", map[string]any{"name": req.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name})
}

func (s *Server) handleUpdateResourcePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Name                  string `json:"name"`
		ParentID              string `json:"parent_id"`
		CPUReservation        int    `json:"cpu_reservation"`
		CPULimit              int    `json:"cpu_limit"`
		CPUShares             int    `json:"cpu_shares"`
		MemoryReservationMB   int    `json:"memory_reservation_mb"`
		MemoryLimitMB         int    `json:"memory_limit_mb"`
		MemoryShares          int    `json:"memory_shares"`
		ExpandableReservation bool   `json:"expandable_reservation"`
		Description           string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.ParentID) == id {
		writeError(w, http.StatusBadRequest, "a resource pool cannot be its own parent")
		return
	}
	if req.CPUShares <= 0 {
		req.CPUShares = 1000
	}
	if req.MemoryShares <= 0 {
		req.MemoryShares = 1000
	}
	if req.CPULimit > 0 && req.CPUReservation > req.CPULimit {
		writeError(w, http.StatusBadRequest, "cpu_reservation cannot exceed cpu_limit")
		return
	}
	if req.MemoryLimitMB > 0 && req.MemoryReservationMB > req.MemoryLimitMB {
		writeError(w, http.StatusBadRequest, "memory_reservation_mb cannot exceed memory_limit_mb")
		return
	}
	if err := s.validateParentReservationAdmission(r.Context(), strings.TrimSpace(req.ParentID), id, req.CPUReservation, req.MemoryReservationMB); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	res, err := s.db.ExecContext(r.Context(), `
		UPDATE resource_pools
		SET name = COALESCE(NULLIF(?, ''), name), parent_id = ?, cpu_reservation = ?, cpu_limit = ?, cpu_shares = ?,
		    memory_reservation_mb = ?, memory_limit_mb = ?, memory_shares = ?, expandable_reservation = ?, description = ?, updated_at = ?
		WHERE id = ?
	`, strings.TrimSpace(req.Name), strings.TrimSpace(req.ParentID), req.CPUReservation, req.CPULimit, req.CPUShares,
		req.MemoryReservationMB, req.MemoryLimitMB, req.MemoryShares, b2i(req.ExpandableReservation), strings.TrimSpace(req.Description), time.Now().UTC(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeError(w, http.StatusNotFound, "resource pool not found")
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.update", "resource_pool", id, "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "id": id})
}

func (s *Server) handleDeleteResourcePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var childCount int
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM resource_pools WHERE parent_id = ?`, id).Scan(&childCount)
	if childCount > 0 {
		writeError(w, http.StatusConflict, "cannot delete resource pool with active child pools")
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM resource_pool_members WHERE pool_id = ?`, id)
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM resource_pools WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.delete", "resource_pool", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleAssignResourcePoolMember(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	poolID := r.PathValue("id")
	var req struct {
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		ApplyLimits  bool   `json:"apply_limits"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	if req.HostID == "" || req.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "host_id and instance_name are required")
		return
	}

	pools, err := s.loadResourcePoolsWithUsage(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	byID := map[string]*resourcePool{}
	for i := range pools {
		byID[pools[i].ID] = &pools[i]
	}
	targetPool, ok := byID[poolID]
	if !ok {
		writeError(w, http.StatusNotFound, "resource pool not found")
		return
	}

	// Determine instance vCPU & RAM footprint for pool admission control.
	instVCPU, instMemMB := 1, 512
	if sn, sErr := s.collector.GetHostSnapshot(r.Context(), req.HostID); sErr == nil && sn != nil {
		for _, inst := range sn.Instances {
			p := inst.Project
			if p == "" {
				p = "default"
			}
			if inst.Name == req.InstanceName && p == req.Project {
				if c, _ := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"])); c > 0 {
					instVCPU = c
				}
				if m := parseMemMB(inst.ExpandedConfig["limits.memory"]); m > 0 {
					instMemMB = m
				}
				break
			}
		}
	}

	// Walk target pool and all ancestors to enforce hard CPU & Memory limits!
	cur := targetPool
	for depth := 0; cur != nil && depth < 6; depth++ {
		if cur.CPULimit > 0 && cur.UsedVCPUs+instVCPU > cur.CPULimit {
			writeError(w, http.StatusConflict, fmt.Sprintf("resource pool %q CPU limit exceeded (%d + %d > %d vCPU)", cur.Name, cur.UsedVCPUs, instVCPU, cur.CPULimit))
			return
		}
		if cur.MemoryLimitMB > 0 && cur.UsedMemoryMB+instMemMB > cur.MemoryLimitMB {
			writeError(w, http.StatusConflict, fmt.Sprintf("resource pool %q Memory limit exceeded (%d + %d > %d MiB)", cur.Name, cur.UsedMemoryMB, instMemMB, cur.MemoryLimitMB))
			return
		}
		if cur.ParentID == "" {
			break
		}
		cur = byID[cur.ParentID]
	}

	// Optionally apply relative CPU shares (limits.cpu.priority) & pool tag directly on Incus instance.
	enforcedOnIncus := false
	if req.ApplyLimits {
		if conn, _, cErr := s.collector.GetConnector(r.Context(), req.HostID); cErr == nil {
			patch := incus.InstanceConfigPatch{
				Config: map[string]string{
					"limits.cpu.priority":          sharesToIncusCPUPriority(targetPool.CPUShares),
					"user.incuscenter.resource_pool": targetPool.Name,
				},
			}
			if _, uErr := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, patch); uErr == nil {
				enforcedOnIncus = true
			}
		}
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	memberID := "rpm-" + hex.EncodeToString(rnd[:])
	if _, err := s.db.ExecContext(r.Context(), `
		INSERT INTO resource_pool_members (id, pool_id, host_id, project, instance_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET pool_id = excluded.pool_id
	`, memberID, poolID, req.HostID, req.Project, req.InstanceName, time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.assign", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"pool_id": poolID, "pool_name": targetPool.Name, "enforced_on_incus": enforcedOnIncus,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"assigned": true, "member_id": memberID, "pool_id": poolID, "enforced_on_incus": enforcedOnIncus,
		"cpu_priority": sharesToIncusCPUPriority(targetPool.CPUShares),
	})
}

func (s *Server) handleRemoveResourcePoolMember(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	poolID := r.PathValue("id")
	memberID := r.PathValue("memberId")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM resource_pool_members WHERE id = ? AND pool_id = ?`, memberID, poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.unassign", "resource_pool", poolID, "success", map[string]string{"member_id": memberID})
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}
