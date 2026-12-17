package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// --- Tamper-Evident Hash-Chained Audit Log Verification ---

func (s *Server) handleVerifyAuditChain(w http.ResponseWriter, r *http.Request) {
	rep, err := s.authSvc.VerifyAuditChain(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// --- Self-Service Plan Upgrade / Downgrade (Online Resize) ---

func (s *Server) handleTenantResizeInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if actor == nil {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	hostID := r.PathValue("hostId")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}

	var req struct {
		Project       string `json:"project"`
		CatalogItemID string `json:"catalog_item_id"`
		VCPU          int    `json:"vcpu"`
		MemoryMB      int    `json:"memory_mb"`
		DiskGB        int    `json:"disk_gb"`
		NICLimitMbit  int    `json:"nic_limit_mbit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project != "" {
		project = req.Project
	}

	// Enforce tenant isolation when called by a tenant user/admin.
	if auth.IsTenantRole(actor.Role) {
		var tid int64
		if actor.TenantID != nil {
			tid = *actor.TenantID
		}
		var bound int
		if err := s.db.QueryRowContext(r.Context(), `
			SELECT COUNT(*) FROM tenant_projects WHERE tenant_id = ? AND host_id = ? AND incus_project = ?
		`, tid, hostID, project).Scan(&bound); err != nil || bound == 0 {
			writeError(w, http.StatusForbidden, "you do not have permission to resize instances in this project")
			return
		}
	}

	planName := "Custom Plan"
	var monthlyCents int
	if strings.TrimSpace(req.CatalogItemID) != "" {
		var vcpu, memMB, diskGB int
		err := s.db.QueryRowContext(r.Context(), `
			SELECT name, vcpu, memory_mb, disk_gb, monthly_price_cents
			FROM service_catalog_items WHERE id = ? AND enabled = 1
		`, strings.TrimSpace(req.CatalogItemID)).Scan(&planName, &vcpu, &memMB, &diskGB, &monthlyCents)
		if err != nil {
			writeError(w, http.StatusNotFound, "catalog plan not found or disabled")
			return
		}
		req.VCPU = vcpu
		req.MemoryMB = memMB
		req.DiskGB = diskGB
	}

	if req.VCPU <= 0 || req.MemoryMB <= 0 {
		writeError(w, http.StatusBadRequest, "catalog_item_id or valid vcpu & memory_mb are required")
		return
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

	// Check aggregate tenant quota limits (accounting for ALL other workloads owned by this tenant).
	if auth.IsTenantRole(actor.Role) && actor.TenantID != nil && *actor.TenantID > 0 {
		if sc, scErr := s.loadTenantScope(r.Context(), *actor.TenantID); scErr == nil {
			usage, _ := s.computeTenantUsage(r.Context(), sc)
			curCPU, _ := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"]))
			if curCPU <= 0 {
				curCPU = 1
			}
			curMemMB := parseMemMB(inst.ExpandedConfig["limits.memory"])
			curDiskGB := parseDiskSizeGB(inst.Devices["root"]["size"])
			if curDiskGB == 0 {
				curDiskGB = parseDiskSizeGB(inst.ExpandedDevices["root"]["size"])
			}
			newTotalCPU := usage.VCPU - curCPU + req.VCPU
			if newTotalCPU < req.VCPU {
				newTotalCPU = req.VCPU
			}
			newTotalMem := usage.MemoryMB - curMemMB + req.MemoryMB
			if newTotalMem < req.MemoryMB {
				newTotalMem = req.MemoryMB
			}
			newTotalDisk := usage.DiskGB - curDiskGB + req.DiskGB
			if newTotalDisk < req.DiskGB {
				newTotalDisk = req.DiskGB
			}
			if sc.Quotas.MaxVCPU > 0 && newTotalCPU > sc.Quotas.MaxVCPU {
				writeError(w, http.StatusForbidden, fmt.Sprintf("resize would bring tenant total to %d vCPU (quota: %d vCPU)", newTotalCPU, sc.Quotas.MaxVCPU))
				return
			}
			if sc.Quotas.MaxMemoryMB > 0 && newTotalMem > sc.Quotas.MaxMemoryMB {
				writeError(w, http.StatusForbidden, fmt.Sprintf("resize would bring tenant total to %d MiB RAM (quota: %d MiB)", newTotalMem, sc.Quotas.MaxMemoryMB))
				return
			}
			if sc.Quotas.MaxDiskGB > 0 && req.DiskGB > curDiskGB && newTotalDisk > sc.Quotas.MaxDiskGB {
				writeError(w, http.StatusForbidden, fmt.Sprintf("resize would bring tenant total to %d GiB disk (quota: %d GiB)", newTotalDisk, sc.Quotas.MaxDiskGB))
				return
			}
		}
	}

	cfgPatch := map[string]string{
		"limits.cpu":                    strconv.Itoa(req.VCPU),
		"limits.memory":                 fmt.Sprintf("%dMiB", req.MemoryMB),
		"user.incuscenter.plan_name":    planName,
		"user.incuscenter.resized_at":   time.Now().UTC().Format(time.RFC3339),
	}
	if req.CatalogItemID != "" {
		cfgPatch["user.incuscenter.plan_id"] = req.CatalogItemID
	}

	patch := incus.InstanceConfigPatch{
		Config: cfgPatch,
	}

	// Only grow root disk safely; never destructively shrink a live root filesystem.
	diskNote := "unchanged"
	if req.DiskGB > 0 {
		curGB := parseDiskSizeGB(inst.Devices["root"]["size"])
		if curGB == 0 {
			curGB = parseDiskSizeGB(inst.ExpandedDevices["root"]["size"])
		}
		if req.DiskGB >= curGB {
			sz := fmt.Sprintf("%dGiB", req.DiskGB)
			patch.RootQuota = &sz
			diskNote = fmt.Sprintf("resized to %dGiB", req.DiskGB)
		} else {
			diskNote = fmt.Sprintf("kept at %dGiB (live disk shrink skipped for data safety)", curGB)
		}
	}

	if req.NICLimitMbit > 0 {
		rate := fmt.Sprintf("%dMbit", req.NICLimitMbit)
		eth0 := map[string]string{"type": "nic", "name": "eth0"}
		if existing, ok := inst.Devices["eth0"]; ok {
			for k, v := range existing {
				eth0[k] = v
			}
		} else if existing, ok := inst.ExpandedDevices["eth0"]; ok {
			for k, v := range existing {
				eth0[k] = v
			}
		}
		eth0["limits.ingress"] = rate
		eth0["limits.egress"] = rate
		patch.Devices = map[string]map[string]string{"eth0": eth0}
	}

	updated, err := conn.UpdateInstanceConfig(r.Context(), project, name, patch)
	if err != nil {
		writeError(w, http.StatusBadGateway, "resize instance failed: "+err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.plan_resize", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{
		"plan":      planName,
		"vcpu":      req.VCPU,
		"memory_mb": req.MemoryMB,
		"disk_note": diskNote,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":              "resized",
		"plan_name":           planName,
		"vcpu":                req.VCPU,
		"memory_mb":           req.MemoryMB,
		"disk_note":           diskNote,
		"monthly_price_cents": monthlyCents,
		"instance":            updated,
	})
}

func parseDiskSizeGB(raw string) int {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 0
	}
	for _, suf := range []string{"GIB", "GB", "G"} {
		if strings.HasSuffix(s, suf) {
			if n, err := strconv.Atoi(strings.TrimSuffix(s, suf)); err == nil {
				return n
			}
		}
	}
	for _, suf := range []string{"TIB", "TB", "T"} {
		if strings.HasSuffix(s, suf) {
			if n, err := strconv.Atoi(strings.TrimSuffix(s, suf)); err == nil {
				return n * 1024
			}
		}
	}
	return 0
}

// --- Host Capacity Overcommit Ratios ---

type hostOvercommitView struct {
	HostID              string  `json:"host_id"`
	HostName            string  `json:"host_name"`
	PhysicalCPUs        int     `json:"physical_cpus"`
	PhysicalRAMGiB      float64 `json:"physical_ram_gib"`
	CPURatio            float64 `json:"cpu_ratio"`
	RAMRatio            float64 `json:"ram_ratio"`
	StorageRatio        float64 `json:"storage_ratio"`
	EffectiveVCPUs      int     `json:"effective_vcpus"`
	EffectiveRAMGiB     float64 `json:"effective_ram_gib"`
	AllocatedVCPUs      int     `json:"allocated_vcpus"`
	AllocatedRAMGiB     float64 `json:"allocated_ram_gib"`
	CPUAllocPercent     float64 `json:"cpu_alloc_percent"`
	RAMAllocPercent     float64 `json:"ram_alloc_percent"`
	Notes               string  `json:"notes"`
}

func (s *Server) handleListHostOvercommit(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.collector.GetAllSnapshots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type policyRow struct {
		cpu, ram, storage float64
		notes             string
	}
	policies := map[string]policyRow{}
	if rows, err := s.db.QueryContext(r.Context(), `SELECT host_id, cpu_ratio, ram_ratio, storage_ratio, notes FROM host_overcommit_policies`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var hid, notes string
			var cr, rr, sr float64
			if rows.Scan(&hid, &cr, &rr, &sr, &notes) == nil {
				policies[hid] = policyRow{cpu: cr, ram: rr, storage: sr, notes: notes}
			}
		}
	}

	out := make([]hostOvercommitView, 0, len(snaps))
	for _, sn := range snaps {
		pol := policyRow{cpu: 1.0, ram: 1.0, storage: 1.0}
		if p, ok := policies[sn.Host.ID]; ok {
			pol = p
		}
		physCPU := 0
		physRAMGiB := 0.0
		if sn.Resources != nil {
			physCPU = int(sn.Resources.CPU.Total)
			physRAMGiB = float64(sn.Resources.Memory.Total) / (1024 * 1024 * 1024)
		}
		if physCPU == 0 {
			physCPU = 4
		}

		allocCPU := 0
		allocRAMMB := 0
		for _, inst := range sn.Instances {
			if c, err := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"])); err == nil && c > 0 {
				allocCPU += c
			} else {
				allocCPU += 1
			}
			allocRAMMB += parseMemMB(inst.ExpandedConfig["limits.memory"])
		}
		allocRAMGiB := float64(allocRAMMB) / 1024.0

		effCPU := int(math.Round(float64(physCPU) * pol.cpu))
		effRAM := math.Round(physRAMGiB*pol.ram*10) / 10
		cpuPct := 0.0
		if effCPU > 0 {
			cpuPct = math.Round((float64(allocCPU)/float64(effCPU))*1000) / 10
		}
		ramPct := 0.0
		if effRAM > 0 {
			ramPct = math.Round((allocRAMGiB/effRAM)*1000) / 10
		}

		out = append(out, hostOvercommitView{
			HostID:          sn.Host.ID,
			HostName:        sn.Host.Name,
			PhysicalCPUs:    physCPU,
			PhysicalRAMGiB:  math.Round(physRAMGiB*10) / 10,
			CPURatio:        pol.cpu,
			RAMRatio:        pol.ram,
			StorageRatio:    pol.storage,
			EffectiveVCPUs:  effCPU,
			EffectiveRAMGiB: effRAM,
			AllocatedVCPUs:  allocCPU,
			AllocatedRAMGiB: math.Round(allocRAMGiB*10) / 10,
			CPUAllocPercent: cpuPct,
			RAMAllocPercent: ramPct,
			Notes:           pol.notes,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": out})
}

func (s *Server) handleSaveHostOvercommit(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("hostId")
	var req struct {
		CPURatio     float64 `json:"cpu_ratio"`
		RAMRatio     float64 `json:"ram_ratio"`
		StorageRatio float64 `json:"storage_ratio"`
		Notes        string  `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.CPURatio < 0.5 || req.CPURatio > 16.0 {
		writeError(w, http.StatusBadRequest, "cpu_ratio must be between 0.5 and 16.0")
		return
	}
	if req.RAMRatio < 0.5 || req.RAMRatio > 8.0 {
		writeError(w, http.StatusBadRequest, "ram_ratio must be between 0.5 and 8.0")
		return
	}
	if req.StorageRatio < 0.5 || req.StorageRatio > 8.0 {
		req.StorageRatio = 1.0
	}

	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO host_overcommit_policies (host_id, cpu_ratio, ram_ratio, storage_ratio, notes, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id) DO UPDATE SET
			cpu_ratio=excluded.cpu_ratio,
			ram_ratio=excluded.ram_ratio,
			storage_ratio=excluded.storage_ratio,
			notes=excluded.notes,
			updated_at=excluded.updated_at
	`, hostID, req.CPURatio, req.RAMRatio, req.StorageRatio, strings.TrimSpace(req.Notes), time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ops.overcommit.save", "host", hostID, "success", map[string]any{
		"cpu_ratio":     req.CPURatio,
		"ram_ratio":     req.RAMRatio,
		"storage_ratio": req.StorageRatio,
	})
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "host_id": hostID, "cpu_ratio": req.CPURatio, "ram_ratio": req.RAMRatio})
}

func parseMemMB(raw string) int {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return 1024
	}
	for _, suf := range []string{"GIB", "GB", "G"} {
		if strings.HasSuffix(s, suf) {
			if n, err := strconv.Atoi(strings.TrimSuffix(s, suf)); err == nil {
				return n * 1024
			}
		}
	}
	for _, suf := range []string{"MIB", "MB", "M"} {
		if strings.HasSuffix(s, suf) {
			if n, err := strconv.Atoi(strings.TrimSuffix(s, suf)); err == nil {
				return n
			}
		}
	}
	return 1024
}
