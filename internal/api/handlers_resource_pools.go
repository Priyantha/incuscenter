package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"incuscenter/internal/db"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	return s.poolUsage(ctx, s.db)
}

type poolReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

var errCycle = errors.New("resource pool parent cycle")
var poolWrites sync.Mutex

func (s *Server) poolUsage(ctx context.Context, q poolReader) ([]resourcePool, error) {
	rows, err := q.QueryContext(ctx, `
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
		if err := rows.Scan(&p.ID, &p.Name, &p.ParentID, &p.HostID, &p.CPUReservation, &p.CPULimit, &p.CPUShares,
			&p.MemoryReservationMB, &p.MemoryLimitMB, &p.MemoryShares, &exp, &p.Description, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		} else {
			p.ExpandableReservation = exp != 0
			p.Members = []resourcePoolMember{}
			byID[p.ID] = len(pools)
			pools = append(pools, p)
		}
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Build live instance resource lookup from collector snapshots.
	type instRes struct {
		vcpus  int
		memMB  int
		status string
	}
	instMap := map[string]instRes{}
	if snaps, sErr := s.collector.GetAllSnapshots(ctx); sErr != nil {
		return nil, sErr
	} else {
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

	mRows, err := q.QueryContext(ctx, `
		SELECT id, pool_id, host_id, project, instance_name, created_at
		FROM resource_pool_members ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	} else {
		defer mRows.Close()
		for mRows.Next() {
			var m resourcePoolMember
			if err := mRows.Scan(&m.ID, &m.PoolID, &m.HostID, &m.Project, &m.InstanceName, &m.CreatedAt); err != nil {
				return nil, err
			} else {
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

	if err := mRows.Err(); err != nil {
		return nil, err
	}
	// Consume leaves first. Each node contributes exactly once.
	children := make([]int, len(pools))
	for _, p := range pools {
		if p.ParentID != "" {
			parent, ok := byID[p.ParentID]
			if !ok {
				return nil, fmt.Errorf("unknown parent %q", p.ParentID)
			}
			children[parent]++
		}
	}
	queue := []int{}
	for i, n := range children {
		if n == 0 {
			queue = append(queue, i)
		}
	}
	for i := 0; i < len(queue); i++ {
		child := pools[queue[i]]
		if child.ParentID == "" {
			continue
		}
		j := byID[child.ParentID]
		pools[j].UsedVCPUs += child.UsedVCPUs
		pools[j].UsedMemoryMB += child.UsedMemoryMB
		pools[j].MemberCount += child.MemberCount
		children[j]--
		if children[j] == 0 {
			queue = append(queue, j)
		}
	}
	if len(queue) != len(pools) {
		return nil, errCycle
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

// Serialize topology and membership changes before reading admission data.
func (s *Server) beginPoolWrite(ctx context.Context) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if db.IsPostgres(s.db) {
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(49632302)"); err != nil {
			tx.Rollback()
			return nil, err
		}
	}
	return tx, nil
}

// Validate the proposed tree inside the transaction, including reparenting
// and upserts that replace a previous membership.
func (s *Server) commitPools(w http.ResponseWriter, r *http.Request, tx *sql.Tx) bool {
	pools, err := s.poolUsage(r.Context(), tx)
	if err != nil {
		code := 409
		if errors.Is(err, errCycle) {
			code = 400
		}
		writeError(w, code, err.Error())
		return false
	}
	cpu, mem := map[string]int{}, map[string]int{}
	for _, p := range pools {
		cpu[p.ParentID] += p.CPUReservation
		mem[p.ParentID] += p.MemoryReservationMB
	}
	for _, p := range pools {
		if !p.Compliant || p.CPULimit > 0 && cpu[p.ID] > p.CPULimit || p.MemoryLimitMB > 0 && mem[p.ID] > p.MemoryLimitMB ||
			!p.ExpandableReservation && (p.CPUReservation > 0 && cpu[p.ID] > p.CPUReservation || p.MemoryReservationMB > 0 && mem[p.ID] > p.MemoryReservationMB) {
			writeError(w, 409, fmt.Sprintf("resource pool %q exceeds CPU or memory limit or reservation", p.Name))
			return false
		}
	}
	if err = tx.Commit(); err != nil {
		writeError(w, 500, err.Error())
		return false
	}
	return true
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
	if req.CPULimit < 0 || req.MemoryLimitMB < 0 || req.CPUReservation < 0 || req.MemoryReservationMB < 0 {
		writeError(w, 400, "negative resource value")
		return
	}
	poolWrites.Lock()
	defer poolWrites.Unlock()
	tx, txErr := s.beginPoolWrite(r.Context())
	if txErr != nil {
		writeError(w, 500, txErr.Error())
		return
	}
	defer tx.Rollback()
	exp := true
	if req.ExpandableReservation != nil {
		exp = *req.ExpandableReservation
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	id := "rpool-" + hex.EncodeToString(rnd[:])
	now := time.Now().UTC()
	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO resource_pools (id, name, parent_id, host_id, cpu_reservation, cpu_limit, cpu_shares,
			memory_reservation_mb, memory_limit_mb, memory_shares, expandable_reservation, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, strings.TrimSpace(req.ParentID), strings.TrimSpace(req.HostID),
		req.CPUReservation, req.CPULimit, req.CPUShares, req.MemoryReservationMB, req.MemoryLimitMB, req.MemoryShares,
		b2i(exp), strings.TrimSpace(req.Description), now, now); err != nil {
		writeError(w, http.StatusConflict, "create resource pool: "+err.Error())
		return
	}
	if !s.commitPools(w, r, tx) {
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
	if req.CPULimit < 0 || req.MemoryLimitMB < 0 || req.CPUReservation < 0 || req.MemoryReservationMB < 0 {
		writeError(w, 400, "negative resource value")
		return
	}
	poolWrites.Lock()
	defer poolWrites.Unlock()
	tx, txErr := s.beginPoolWrite(r.Context())
	if txErr != nil {
		writeError(w, 500, txErr.Error())
		return
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(r.Context(), `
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
	if !s.commitPools(w, r, tx) {
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.update", "resource_pool", id, "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "id": id})
}

func (s *Server) handleDeleteResourcePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	poolWrites.Lock()
	defer poolWrites.Unlock()
	tx, txErr := s.beginPoolWrite(r.Context())
	if txErr != nil {
		writeError(w, 500, txErr.Error())
		return
	}
	defer tx.Rollback()
	var childCount int
	_ = tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM resource_pools WHERE parent_id = ?`, id).Scan(&childCount)
	if childCount > 0 {
		writeError(w, http.StatusConflict, "cannot delete resource pool with active child pools")
		return
	}
	_, _ = tx.ExecContext(r.Context(), `DELETE FROM resource_pool_members WHERE pool_id = ?`, id)
	_, err := tx.ExecContext(r.Context(), `DELETE FROM resource_pools WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, 500, err.Error())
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

	poolWrites.Lock()
	defer poolWrites.Unlock()
	tx, txErr := s.beginPoolWrite(r.Context())
	if txErr != nil {
		writeError(w, 500, txErr.Error())
		return
	}
	defer tx.Rollback()
	pools, err := s.poolUsage(r.Context(), tx)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	var targetPool *resourcePool
	for i := range pools {
		if pools[i].ID == poolID {
			targetPool = &pools[i]
		}
	}
	if targetPool == nil {
		writeError(w, 404, "resource pool not found")
		return
	}
	if targetPool.HostID != "" && targetPool.HostID != req.HostID {
		writeError(w, 409, "host outside resource pool")
		return
	}
	found := false
	if snap, e := s.collector.GetHostSnapshot(r.Context(), req.HostID); e == nil && snap != nil {
		for _, inst := range snap.Instances {
			if inst.Name == req.InstanceName && (inst.Project == req.Project || inst.Project == "" && req.Project == "default") {
				found = true
			}
		}
	}
	if !found {
		writeError(w, 409, "workload inventory unavailable")
		return
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	memberID := "rpm-" + hex.EncodeToString(rnd[:])
	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO resource_pool_members (id, pool_id, host_id, project, instance_name, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET pool_id = excluded.pool_id
	`, memberID, poolID, req.HostID, req.Project, req.InstanceName, time.Now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.QueryRowContext(r.Context(), "SELECT id FROM resource_pool_members WHERE host_id=? AND project=? AND instance_name=?", req.HostID, req.Project, req.InstanceName).Scan(&memberID); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if !s.commitPools(w, r, tx) {
		return
	}
	// Optionally apply relative CPU shares (limits.cpu.priority) & pool tag directly on Incus instance.
	enforcedOnIncus := false
	if req.ApplyLimits {
		if conn, _, cErr := s.collector.GetConnector(r.Context(), req.HostID); cErr == nil {
			patch := incus.InstanceConfigPatch{
				Config: map[string]string{
					"limits.cpu.priority":            sharesToIncusCPUPriority(targetPool.CPUShares),
					"user.incuscenter.resource_pool": targetPool.Name,
				},
			}
			if _, uErr := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, patch); uErr == nil {
				enforcedOnIncus = true
			}
		}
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
	poolWrites.Lock()
	defer poolWrites.Unlock()
	tx, txErr := s.beginPoolWrite(r.Context())
	if txErr != nil {
		writeError(w, 500, txErr.Error())
		return
	}
	defer tx.Rollback()
	memberID := r.PathValue("memberId")
	_, err := tx.ExecContext(r.Context(), `DELETE FROM resource_pool_members WHERE id = ? AND pool_id = ?`, memberID, poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "resource_pool.unassign", "resource_pool", poolID, "success", map[string]string{"member_id": memberID})
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}
