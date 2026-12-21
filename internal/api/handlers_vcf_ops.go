package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// VCF Operations: Per-VM Rightsizing & Reclamation (OP09, H3), What-If Capacity & Failure Simulator (AL10, H2),
// and Centralized Correlated Log/Event Timeline (OP06, H4).

type RightsizingRecommendation struct {
	HostID             string  `json:"host_id"`
	Project            string  `json:"project"`
	InstanceName       string  `json:"instance_name"`
	WorkloadKind       string  `json:"workload_kind"`
	Action             string  `json:"action"` // "upsize", "downsize", "reclaim_review", "optimal", "insufficient_data"
	Confidence         string  `json:"confidence"`
	WindowHours        int     `json:"window_hours"`
	SampleCount        int     `json:"sample_count"`
	AvgCPUPct          float64 `json:"avg_cpu_pct"`
	PeakCPUPct         float64 `json:"peak_cpu_pct"`
	AvgMemUsedMB       float64 `json:"avg_mem_used_mb"`
	PeakMemUsedMB      float64 `json:"peak_mem_used_mb"`
	MemLimitMB         float64 `json:"mem_limit_mb"`
	PeakMemPct         float64 `json:"peak_mem_pct"`
	AvgDiskIOPS        float64 `json:"avg_disk_iops"`
	AvgNetBps          float64 `json:"avg_net_bps"`
	RecommendedMemMB   int64   `json:"recommended_mem_mb,omitempty"`
	ReclaimableMemMB   int64   `json:"reclaimable_mem_mb"`
	RequiresApproval   bool    `json:"requires_approval"`
	Reason             string  `json:"reason"`
	ExpectedEffect     string  `json:"expected_effect"`
}

type WhatIfRequest struct {
	HostID              string   `json:"host_id,omitempty"`
	AddWorkloadsCount   int      `json:"add_workloads_count"`
	WorkloadVCPU        int      `json:"workload_vcpu"`
	WorkloadMemoryMB    int64    `json:"workload_memory_mb"`
	WorkloadDiskGB      int64    `json:"workload_disk_gb"`
	SimulateFailedHosts []string `json:"simulate_failed_hosts"`
	ForecastDays        int      `json:"forecast_days"`
	WindowHours         int      `json:"window_hours"`
}

type WhatIfHostProjection struct {
	HostID              string  `json:"host_id"`
	HostName            string  `json:"host_name"`
	SimulatedFailed     bool    `json:"simulated_failed"`
	MemTotalMB          int64   `json:"mem_total_mb"`
	MemUsedMB           int64   `json:"mem_used_mb"`
	MemAfterMB          int64   `json:"mem_after_mb"`
	MemPctAfter         float64 `json:"mem_pct_after"`
	VCPUTotal              int     `json:"vcpu_total"`
	VCPUOvercommitRatio    float64 `json:"vcpu_overcommit_ratio"`
	VCPUUsed               int     `json:"vcpu_used"`
	VCPUAfter              int     `json:"vcpu_after"`
	VCPUPctAfter           float64 `json:"vcpu_pct_after"`
	VCPUEnforced           bool    `json:"vcpu_enforced"`
	UnboundedVCPUWorkloads int     `json:"unbounded_vcpu_workloads"`
	StorageTotalGB      float64 `json:"storage_total_gb"`
	StorageUsedGB       float64 `json:"storage_used_gb"`
	StoragePctAfter     float64 `json:"storage_pct_after"`
	Fits                bool    `json:"fits"`
}

type WhatIfResponse struct {
	Feasible              bool                   `json:"feasible"`
	WindowHours           int                    `json:"window_hours"`
	ForecastDays          int                    `json:"forecast_days"`
	SampleCount           int                    `json:"sample_count"`
	Confidence            string                 `json:"confidence"`
	SurvivingHosts        int                    `json:"surviving_hosts"`
	FailedHosts           int                    `json:"failed_hosts"`
	AddedMemoryMB         int64                  `json:"added_memory_mb"`
	AddedVCPU             int                    `json:"added_vcpu"`
	AddedDiskGB           int64                  `json:"added_disk_gb"`
	ClusterMemPctBefore   float64                `json:"cluster_mem_pct_before"`
	ClusterMemPctAfter    float64                `json:"cluster_mem_pct_after"`
	DailyMemGrowthMB      float64                `json:"daily_mem_growth_mb"`
	DaysUntil90PctMemory  *int                   `json:"days_until_90pct_memory"`
	ExpectedEffect        string                 `json:"expected_effect"`
	Warnings              []string               `json:"warnings"`
	Hosts                 []WhatIfHostProjection `json:"hosts"`
}

type CorrelatedLogEntry struct {
	Timestamp string `json:"ts"`
	Source    string `json:"source"` // "task", "audit", "alert"
	ID        string `json:"id"`
	HostID    string `json:"host_id"`
	Project   string `json:"project,omitempty"`
	Target    string `json:"target"`
	Actor     string `json:"actor,omitempty"`
	Action    string `json:"action"`
	Status    string `json:"status"`
	Severity  string `json:"severity,omitempty"`
	Summary   string `json:"summary"`
}

func (s *Server) registerVCFOpsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/rightsizing", s.authSvc.RequireRole(auth.RoleViewer, s.handleRightsizing))
	mux.HandleFunc("POST /api/v1/ops/whatif", s.authSvc.RequireRole(auth.RoleViewer, s.handleWhatIfCapacity))
	mux.HandleFunc("GET /api/v1/ops/logs/correlate", s.authSvc.RequireRole(auth.RoleViewer, s.handleCorrelateLogs))
}

func (s *Server) handleRightsizing(w http.ResponseWriter, r *http.Request) {
	windowHours := 168 // 7 days default
	if v := strings.TrimSpace(r.URL.Query().Get("window_hours")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 2160 {
			windowHours = n
		}
	}
	minSamples := 5
	if v := strings.TrimSpace(r.URL.Query().Get("min_samples")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 500 {
			minSamples = n
		}
	}
	hostFilter := strings.TrimSpace(r.URL.Query().Get("host_id"))
	sinceTS := time.Now().Add(-time.Duration(windowHours) * time.Hour).Unix()

	query := `
		SELECT host_id, project, instance_name, workload_kind,
		       COUNT(cpu_pct) AS cpu_cnt,
		       COUNT(mem_used_bytes) AS mem_cnt,
		       COUNT(disk_read_iops) AS disk_cnt,
		       COUNT(net_rx_bps) AS net_cnt,
		       AVG(cpu_pct),
		       MAX(cpu_pct),
		       AVG(mem_used_bytes),
		       MAX(mem_used_bytes),
		       MAX(mem_limit_bytes),
		       AVG(disk_read_iops + disk_write_iops),
		       AVG(net_rx_bps + net_tx_bps)
		FROM metric_samples_instance
		WHERE ts >= ?
	`
	args := []any{sinceTS}
	if hostFilter != "" {
		query += ` AND host_id = ?`
		args = append(args, hostFilter)
	}
	query += ` GROUP BY host_id, project, instance_name, workload_kind ORDER BY host_id, project, instance_name`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	recs := make([]RightsizingRecommendation, 0)
	var totalReclaimableMB int64
	counts := map[string]int{"upsize": 0, "downsize": 0, "reclaim_review": 0, "optimal": 0, "insufficient_data": 0}

	for rows.Next() {
		var rec RightsizingRecommendation
		var cpuCnt, memCnt, diskCnt, netCnt int
		var avgCPU, peakCPU, avgMemB, peakMemB, limMemB, avgDisk, avgNet sql.NullFloat64
		if err := rows.Scan(
			&rec.HostID, &rec.Project, &rec.InstanceName, &rec.WorkloadKind,
			&cpuCnt, &memCnt, &diskCnt, &netCnt,
			&avgCPU, &peakCPU, &avgMemB, &peakMemB, &limMemB, &avgDisk, &avgNet,
		); err != nil {
			continue
		}
		rec.WindowHours = windowHours
		// Only rows with real non-NULL CPU and RAM measurements count as valid samples (never treat NULL as 0).
		validSamples := cpuCnt
		if memCnt < validSamples {
			validSamples = memCnt
		}
		rec.SampleCount = validSamples
		if avgCPU.Valid {
			rec.AvgCPUPct = round2(avgCPU.Float64)
		}
		if peakCPU.Valid {
			rec.PeakCPUPct = round2(peakCPU.Float64)
		}
		if avgMemB.Valid {
			rec.AvgMemUsedMB = round2(avgMemB.Float64 / (1024 * 1024))
		}
		if peakMemB.Valid {
			rec.PeakMemUsedMB = round2(peakMemB.Float64 / (1024 * 1024))
		}
		if limMemB.Valid {
			rec.MemLimitMB = round2(limMemB.Float64 / (1024 * 1024))
		}
		if diskCnt > 0 && avgDisk.Valid {
			rec.AvgDiskIOPS = round2(avgDisk.Float64)
		}
		if netCnt > 0 && avgNet.Valid {
			rec.AvgNetBps = round2(avgNet.Float64)
		}
		if rec.MemLimitMB > 0 && peakMemB.Valid {
			rec.PeakMemPct = round2((rec.PeakMemUsedMB / rec.MemLimitMB) * 100.0)
		}

		// Confidence derived from real non-NULL sample coverage (AL10).
		switch {
		case validSamples < minSamples:
			rec.Confidence = "low"
		case validSamples < minSamples*4:
			rec.Confidence = "medium"
		default:
			rec.Confidence = "high"
		}

		if validSamples < minSamples {
			rec.Action = "insufficient_data"
			rec.RequiresApproval = false
			rec.Reason = fmt.Sprintf("only %d valid CPU/RAM samples in %dh window (minimum %d required; NULL rows excluded)", validSamples, windowHours, minSamples)
			rec.ExpectedEffect = "collect additional non-NULL telemetry before changing allocation"
		} else if rec.PeakCPUPct >= 85 || rec.PeakMemPct >= 88 {
			rec.Action = "upsize"
			rec.RequiresApproval = true
			if rec.MemLimitMB > 0 {
				rec.RecommendedMemMB = int64(math.Ceil(rec.MemLimitMB*1.35/256.0)) * 256
			}
			rec.Reason = fmt.Sprintf("sustained high demand (peak CPU %.1f%%, peak RAM %.1f%%)", rec.PeakCPUPct, rec.PeakMemPct)
			rec.ExpectedEffect = fmt.Sprintf("reduces contention risk; target RAM %d MiB", rec.RecommendedMemMB)
		} else if diskCnt >= minSamples && netCnt >= minSamples && rec.PeakCPUPct < 2.0 && rec.AvgDiskIOPS < 1.0 && rec.AvgNetBps < 1024 && rec.PeakMemPct < 25.0 {
			// OP09: Never flag solely on CPU or missing I/O telemetry; require real non-NULL CPU, RAM, Disk IOPS and Network samples.
			rec.Action = "reclaim_review"
			rec.RequiresApproval = true
			if rec.MemLimitMB > 0 {
				rec.ReclaimableMemMB = int64(rec.MemLimitMB)
				totalReclaimableMB += rec.ReclaimableMemMB
			}
			rec.Reason = fmt.Sprintf("near-zero CPU (%.1f%%), disk I/O (%.1f IOPS) and network (%.0f B/s) across %d valid samples", rec.PeakCPUPct, rec.AvgDiskIOPS, rec.AvgNetBps, validSamples)
			rec.ExpectedEffect = fmt.Sprintf("manual review required before stopping/reclaiming up to %d MiB RAM", rec.ReclaimableMemMB)
		} else if rec.MemLimitMB >= 1024 && rec.PeakMemPct > 0 && rec.PeakMemPct < 35.0 && rec.PeakCPUPct < 35.0 {
			rec.Action = "downsize"
			rec.RequiresApproval = true
			targetMB := int64(math.Ceil((rec.PeakMemUsedMB*1.5)/256.0)) * 256
			if targetMB < 512 {
				targetMB = 512
			}
			if float64(targetMB) < rec.MemLimitMB {
				rec.RecommendedMemMB = targetMB
				rec.ReclaimableMemMB = int64(rec.MemLimitMB) - targetMB
				totalReclaimableMB += rec.ReclaimableMemMB
			}
			rec.Reason = fmt.Sprintf("over-provisioned (peak RAM %.1f%% of %.0f MiB, peak CPU %.1f%%)", rec.PeakMemPct, rec.MemLimitMB, rec.PeakCPUPct)
			rec.ExpectedEffect = fmt.Sprintf("reclaims %d MiB RAM while keeping 50%% headroom above peak", rec.ReclaimableMemMB)
		} else {
			rec.Action = "optimal"
			rec.RequiresApproval = false
			rec.Reason = fmt.Sprintf("balanced utilization (peak CPU %.1f%%, peak RAM %.1f%%)", rec.PeakCPUPct, rec.PeakMemPct)
			rec.ExpectedEffect = "no allocation change recommended"
		}

		counts[rec.Action]++
		recs = append(recs, rec)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"window_hours":         windowHours,
		"min_samples":          minSamples,
		"summary":              counts,
		"total_reclaimable_mb": totalReclaimableMB,
		"recommendations":      recs,
	})
}

func (s *Server) handleWhatIfCapacity(w http.ResponseWriter, r *http.Request) {
	var req WhatIfRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.ForecastDays <= 0 || req.ForecastDays > 365 {
		req.ForecastDays = 30
	}
	if req.WindowHours <= 0 || req.WindowHours > 2160 {
		req.WindowHours = 168
	}
	if req.AddWorkloadsCount < 0 {
		req.AddWorkloadsCount = 0
	}
	if req.WorkloadVCPU < 0 || req.WorkloadMemoryMB < 0 || req.WorkloadDiskGB < 0 {
		writeError(w, http.StatusBadRequest, "workload resource values must be non-negative")
		return
	}

	failedSet := map[string]bool{}
	for _, h := range req.SimulateFailedHosts {
		failedSet[strings.TrimSpace(h)] = true
	}

	hostQuery := `SELECT id, name FROM hosts WHERE status != 'disabled'`
	var hostArgs []any
	if req.HostID != "" {
		hostQuery += ` AND id = ?`
		hostArgs = append(hostArgs, req.HostID)
	}
	hRows, err := s.db.Query(hostQuery, hostArgs...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer hRows.Close()

	type hostMeta struct {
		id   string
		name string
	}
	var hostList []hostMeta
	for hRows.Next() {
		var hm hostMeta
		if hRows.Scan(&hm.id, &hm.name) == nil {
			hostList = append(hostList, hm)
		}
	}

	sinceTS := time.Now().Add(-time.Duration(req.WindowHours) * time.Hour).Unix()
	projections := make([]WhatIfHostProjection, 0, len(hostList))
	var totalMemBefore, usedMemBefore int64
	var survivingMemTotal, survivingMemUsed int64
	var failedMemToRecover int64
	var failedStorageToRecoverGB float64
	var failedVCPUToRecover int
	var survivingCount, failedCount, totalSamples int
	var totalDailyGrowthMB float64

	for _, hm := range hostList {
		var memUsedB, memTotalB, storUsedB, storTotalB sql.NullInt64
		_ = s.db.QueryRow(`
			SELECT mem_used_bytes, mem_total_bytes, storage_used_bytes, storage_total_bytes
			FROM metric_samples_host
			WHERE host_id = ?
			ORDER BY ts DESC LIMIT 1
		`, hm.id).Scan(&memUsedB, &memTotalB, &storUsedB, &storTotalB)

		memTotalMB := memTotalB.Int64 / (1024 * 1024)
		memUsedMB := memUsedB.Int64 / (1024 * 1024)
		storTotalGB := round2(float64(storTotalB.Int64) / (1024 * 1024 * 1024))
		storUsedGB := round2(float64(storUsedB.Int64) / (1024 * 1024 * 1024))

		// Resolve physical CPU cores, allocated vCPUs, and host overcommit policy for vCPU feasibility enforcement.
		cpuRatio := 1.0
		_ = s.db.QueryRow(`SELECT cpu_ratio FROM host_overcommit_policies WHERE host_id = ?`, hm.id).Scan(&cpuRatio)
		if cpuRatio <= 0 {
			cpuRatio = 1.0
		}
		physCores := 0
		allocVCPU := 0
		unboundedVCPU := 0
		if snap, sErr := s.collector.GetHostSnapshot(r.Context(), hm.id); sErr == nil && snap != nil {
			if snap.Resources != nil && snap.Resources.CPU.Total > 0 {
				physCores = int(snap.Resources.CPU.Total)
			}
			for _, inst := range snap.Instances {
				if !strings.EqualFold(inst.Status, "Running") {
					continue
				}
				v := parseInstanceVCPU(inst.ExpandedConfig["limits.cpu"])
				if v <= 0 {
					v = parseInstanceVCPU(inst.Config["limits.cpu"])
				}
				if v <= 0 {
					// Without limits.cpu, a container can consume all host cores and a VM uses
					// Incus/QEMU default allocation. Never silently pretend it is a tight 1-vCPU limit:
					// track it explicitly as unbounded and reserve conservative host cores when known.
					unboundedVCPU++
					if strings.EqualFold(inst.Type, "virtual-machine") {
						v = 1
					} else if physCores > 0 {
						v = physCores
					}
				}
				allocVCPU += v
			}
		}
		effectiveVCPUTotal := int(math.Floor(float64(physCores) * cpuRatio))

		// Estimate daily memory growth trend via first vs last sample in window.
		var firstTS, lastTS, sampleCnt int64
		var firstMem, lastMem sql.NullInt64
		_ = s.db.QueryRow(`SELECT COUNT(*), COALESCE(MIN(ts),0), COALESCE(MAX(ts),0) FROM metric_samples_host WHERE host_id = ? AND ts >= ?`, hm.id, sinceTS).Scan(&sampleCnt, &firstTS, &lastTS)
		totalSamples += int(sampleCnt)
		if sampleCnt >= 2 && lastTS > firstTS {
			_ = s.db.QueryRow(`SELECT mem_used_bytes FROM metric_samples_host WHERE host_id = ? AND ts = ? LIMIT 1`, hm.id, firstTS).Scan(&firstMem)
			_ = s.db.QueryRow(`SELECT mem_used_bytes FROM metric_samples_host WHERE host_id = ? AND ts = ? LIMIT 1`, hm.id, lastTS).Scan(&lastMem)
			elapsedDays := float64(lastTS-firstTS) / 86400.0
			if elapsedDays >= 0.01 {
				deltaMB := float64(lastMem.Int64-firstMem.Int64) / (1024 * 1024)
				totalDailyGrowthMB += deltaMB / elapsedDays
			}
		}

		isFailed := failedSet[hm.id] || failedSet[hm.name]
		totalMemBefore += memTotalMB
		usedMemBefore += memUsedMB
		if isFailed {
			failedCount++
			failedMemToRecover += memUsedMB
			failedStorageToRecoverGB += storUsedGB
			failedVCPUToRecover += allocVCPU
		} else {
			survivingCount++
			survivingMemTotal += memTotalMB
			survivingMemUsed += memUsedMB
		}

		projections = append(projections, WhatIfHostProjection{
			HostID:              hm.id,
			HostName:            hm.name,
			SimulatedFailed:     isFailed,
			MemTotalMB:          memTotalMB,
			MemUsedMB:           memUsedMB,
			MemAfterMB:          memUsedMB,
			VCPUTotal:              effectiveVCPUTotal,
			VCPUOvercommitRatio:    round2(cpuRatio),
			VCPUUsed:               allocVCPU,
			VCPUAfter:              allocVCPU,
			VCPUEnforced:           effectiveVCPUTotal > 0,
			UnboundedVCPUWorkloads: unboundedVCPU,
			StorageTotalGB:      storTotalGB,
			StorageUsedGB:       storUsedGB,
			Fits:                !isFailed,
		})
	}

	addedMemMB := int64(req.AddWorkloadsCount) * req.WorkloadMemoryMB
	addedVCPU := req.AddWorkloadsCount * req.WorkloadVCPU
	addedDiskGB := int64(req.AddWorkloadsCount) * req.WorkloadDiskGB
	extraDemandMemMB := addedMemMB + failedMemToRecover
	if totalDailyGrowthMB > 0 {
		extraDemandMemMB += int64(math.Round(totalDailyGrowthMB * float64(req.ForecastDays)))
	}
	extraDemandStorageGB := float64(addedDiskGB) + failedStorageToRecoverGB
	extraDemandVCPU := addedVCPU + failedVCPUToRecover

	warnings := make([]string, 0)
	feasible := true

	if survivingCount == 0 {
		feasible = false
		warnings = append(warnings, "no surviving hosts remain after simulated failures")
	} else {
		// Distribute added + failed-host demand greedily onto surviving hosts proportional to available free RAM/vCPU/storage.
		var survivingIdx []int
		for i := range projections {
			if projections[i].SimulatedFailed {
				projections[i].MemAfterMB = 0
				projections[i].MemPctAfter = 0
				projections[i].VCPUAfter = 0
				projections[i].VCPUPctAfter = 0
				projections[i].StoragePctAfter = 0
				projections[i].Fits = false
			} else {
				survivingIdx = append(survivingIdx, i)
			}
		}
		// 1. Greedy RAM placement.
		remMem := extraDemandMemMB
		sort.Slice(survivingIdx, func(a, b int) bool {
			freeA := projections[survivingIdx[a]].MemTotalMB - projections[survivingIdx[a]].MemAfterMB
			freeB := projections[survivingIdx[b]].MemTotalMB - projections[survivingIdx[b]].MemAfterMB
			return freeA > freeB
		})
		for _, idx := range survivingIdx {
			if remMem <= 0 {
				break
			}
			free := projections[idx].MemTotalMB - projections[idx].MemAfterMB
			if free > 0 {
				take := remMem
				if take > free {
					take = free
				}
				projections[idx].MemAfterMB += take
				remMem -= take
			}
		}
		if remMem > 0 {
			projections[survivingIdx[0]].MemAfterMB += remMem
		}

		// 2. Greedy vCPU placement against effective vCPU capacity (physical cores * cpu_overcommit_ratio).
		remVCPU := extraDemandVCPU
		sort.Slice(survivingIdx, func(a, b int) bool {
			freeA := projections[survivingIdx[a]].VCPUTotal - projections[survivingIdx[a]].VCPUAfter
			freeB := projections[survivingIdx[b]].VCPUTotal - projections[survivingIdx[b]].VCPUAfter
			return freeA > freeB
		})
		for _, idx := range survivingIdx {
			if remVCPU <= 0 {
				break
			}
			if !projections[idx].VCPUEnforced {
				continue
			}
			free := projections[idx].VCPUTotal - projections[idx].VCPUAfter
			if free > 0 {
				take := remVCPU
				if take > free {
					take = free
				}
				projections[idx].VCPUAfter += take
				remVCPU -= take
			}
		}
		if remVCPU > 0 {
			overflowIdx := -1
			for _, idx := range survivingIdx {
				if projections[idx].VCPUEnforced {
					overflowIdx = idx
					break
				}
			}
			if overflowIdx >= 0 {
				projections[overflowIdx].VCPUAfter += remVCPU
			} else {
				projections[survivingIdx[0]].VCPUAfter += remVCPU
			}
		}

		// 3. Greedy storage placement.
		remStorage := extraDemandStorageGB
		sort.Slice(survivingIdx, func(a, b int) bool {
			freeA := projections[survivingIdx[a]].StorageTotalGB - projections[survivingIdx[a]].StorageUsedGB
			freeB := projections[survivingIdx[b]].StorageTotalGB - projections[survivingIdx[b]].StorageUsedGB
			return freeA > freeB
		})
		addedPerHostStor := make(map[int]float64, len(survivingIdx))
		for _, idx := range survivingIdx {
			if remStorage <= 0 {
				break
			}
			free := projections[idx].StorageTotalGB - projections[idx].StorageUsedGB
			if free > 0 {
				take := remStorage
				if take > free {
					take = free
				}
				addedPerHostStor[idx] += take
				remStorage -= take
			}
		}
		if remStorage > 0 {
			addedPerHostStor[survivingIdx[0]] += remStorage
		}

		enforcedSurvivingCount := 0
		for _, idx := range survivingIdx {
			if projections[idx].VCPUEnforced {
				enforcedSurvivingCount++
			}
		}
		for _, idx := range survivingIdx {
			if projections[idx].UnboundedVCPUWorkloads > 0 {
				warnings = append(warnings, fmt.Sprintf("host %s has %d running workload(s) without limits.cpu; vCPU headroom is conservative/approximate", projections[idx].HostName, projections[idx].UnboundedVCPUWorkloads))
			}
			if projections[idx].MemTotalMB > 0 {
				projections[idx].MemPctAfter = round2((float64(projections[idx].MemAfterMB) / float64(projections[idx].MemTotalMB)) * 100.0)
				if projections[idx].MemAfterMB > projections[idx].MemTotalMB {
					projections[idx].Fits = false
					feasible = false
					warnings = append(warnings, fmt.Sprintf("host %s exceeds 100%% RAM (%.1f%%)", projections[idx].HostName, projections[idx].MemPctAfter))
				} else if projections[idx].MemPctAfter >= 90.0 {
					warnings = append(warnings, fmt.Sprintf("host %s exceeds 90%% RAM threshold (%.1f%%)", projections[idx].HostName, projections[idx].MemPctAfter))
				}
			}
			if projections[idx].VCPUEnforced {
				projections[idx].VCPUPctAfter = round2((float64(projections[idx].VCPUAfter) / float64(projections[idx].VCPUTotal)) * 100.0)
				if projections[idx].VCPUAfter > projections[idx].VCPUTotal {
					projections[idx].Fits = false
					feasible = false
					warnings = append(warnings, fmt.Sprintf("host %s exceeds 100%% effective vCPU capacity (%d/%d vCPU, %.1f%%)", projections[idx].HostName, projections[idx].VCPUAfter, projections[idx].VCPUTotal, projections[idx].VCPUPctAfter))
				} else if projections[idx].VCPUPctAfter >= 90.0 {
					warnings = append(warnings, fmt.Sprintf("host %s exceeds 90%% effective vCPU threshold (%.1f%%)", projections[idx].HostName, projections[idx].VCPUPctAfter))
				}
			} else if extraDemandVCPU > 0 {
				if enforcedSurvivingCount == 0 {
					// Fail-closed: if NO surviving host has a known physical CPU core count,
					// we cannot claim vCPU feasibility.
					projections[idx].Fits = false
					feasible = false
					warnings = append(warnings, fmt.Sprintf("host %s has unknown physical CPU core count; cannot verify vCPU feasibility for +%d vCPU demand", projections[idx].HostName, extraDemandVCPU))
				} else {
					warnings = append(warnings, fmt.Sprintf("host %s has unknown physical CPU core count; vCPU demand was placed on hosts with verified core counts", projections[idx].HostName))
				}
			}
			if projections[idx].StorageTotalGB > 0 {
				projections[idx].StoragePctAfter = round2(((projections[idx].StorageUsedGB + addedPerHostStor[idx]) / projections[idx].StorageTotalGB) * 100.0)
				if projections[idx].StoragePctAfter > 95.0 {
					projections[idx].Fits = false
					feasible = false
					warnings = append(warnings, fmt.Sprintf("host %s exceeds 95%% storage capacity (%.1f%%)", projections[idx].HostName, projections[idx].StoragePctAfter))
				}
			}
		}
	}

	var beforePct, afterPct float64
	if totalMemBefore > 0 {
		beforePct = round2((float64(usedMemBefore) / float64(totalMemBefore)) * 100.0)
	}
	if survivingMemTotal > 0 {
		afterPct = round2((float64(survivingMemUsed+extraDemandMemMB) / float64(survivingMemTotal)) * 100.0)
	}

	var daysUntil90 *int
	if totalDailyGrowthMB > 1.0 && survivingMemTotal > 0 {
		thresholdMB := float64(survivingMemTotal) * 0.90
		currentMB := float64(survivingMemUsed + addedMemMB + failedMemToRecover)
		if currentMB >= thresholdMB {
			z := 0
			daysUntil90 = &z
		} else {
			d := int(math.Ceil((thresholdMB - currentMB) / totalDailyGrowthMB))
			daysUntil90 = &d
		}
	}

	confidence := "low"
	if totalSamples >= 20 {
		confidence = "high"
	} else if totalSamples >= 5 {
		confidence = "medium"
	}

	effect := fmt.Sprintf("Cluster RAM moves from %.1f%% to %.1f%% across %d surviving host(s) (+%d workloads, %d simulated failure(s), %d-day trend)",
		beforePct, afterPct, survivingCount, req.AddWorkloadsCount, failedCount, req.ForecastDays)

	writeJSON(w, http.StatusOK, WhatIfResponse{
		Feasible:             feasible,
		WindowHours:          req.WindowHours,
		ForecastDays:         req.ForecastDays,
		SampleCount:          totalSamples,
		Confidence:           confidence,
		SurvivingHosts:       survivingCount,
		FailedHosts:          failedCount,
		AddedMemoryMB:        addedMemMB,
		AddedVCPU:            addedVCPU,
		AddedDiskGB:          addedDiskGB,
		ClusterMemPctBefore:  beforePct,
		ClusterMemPctAfter:   afterPct,
		DailyMemGrowthMB:     round2(totalDailyGrowthMB),
		DaysUntil90PctMemory: daysUntil90,
		ExpectedEffect:       effect,
		Warnings:             warnings,
		Hosts:                projections,
	})
}

func (s *Server) handleCorrelateLogs(w http.ResponseWriter, r *http.Request) {
	hostFilter := strings.TrimSpace(r.URL.Query().Get("host_id"))
	targetFilter := strings.TrimSpace(r.URL.Query().Get("target"))
	taskID := strings.TrimSpace(r.URL.Query().Get("task_id"))
	limit := 100
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 500 {
			limit = n
		}
	}

	entries := make([]CorrelatedLogEntry, 0, limit)

	// 1. Tasks
	tQuery := `SELECT id, host_id, project, target_name, username, action, status, error_message, created_at FROM tasks WHERE 1=1`
	var tArgs []any
	if hostFilter != "" {
		tQuery += ` AND host_id = ?`
		tArgs = append(tArgs, hostFilter)
	}
	if targetFilter != "" {
		tQuery += ` AND target_name LIKE ?`
		tArgs = append(tArgs, "%"+targetFilter+"%")
	}
	if taskID != "" {
		tQuery += ` AND id = ?`
		tArgs = append(tArgs, taskID)
	}
	tQuery += ` ORDER BY created_at DESC LIMIT ?`
	tArgs = append(tArgs, limit)

	if rows, err := s.db.Query(tQuery, tArgs...); err == nil {
		for rows.Next() {
			var e CorrelatedLogEntry
			var errMsg string
			if rows.Scan(&e.ID, &e.HostID, &e.Project, &e.Target, &e.Actor, &e.Action, &e.Status, &errMsg, &e.Timestamp) == nil {
				e.Source = "task"
				e.Summary = e.Action + " on " + e.Target + " (" + e.Status + ")"
				if errMsg != "" {
					e.Summary += ": " + errMsg
				}
				entries = append(entries, e)
			}
		}
		_ = rows.Close()
	}

	// 2. Audit logs (skip if filtering exclusively by task_id unless target/details match)
	aQuery := `SELECT id, ts, username, action, target_type, target_id, details_json, status FROM audit_logs WHERE 1=1`
	var aArgs []any
	if hostFilter != "" {
		aQuery += ` AND (target_id LIKE ? OR details_json LIKE ?)`
		aArgs = append(aArgs, "%"+hostFilter+"%", "%"+hostFilter+"%")
	}
	if targetFilter != "" {
		aQuery += ` AND (target_id LIKE ? OR details_json LIKE ?)`
		aArgs = append(aArgs, "%"+targetFilter+"%", "%"+targetFilter+"%")
	}
	if taskID != "" {
		aQuery += ` AND details_json LIKE ?`
		aArgs = append(aArgs, "%"+taskID+"%")
	}
	aQuery += ` ORDER BY ts DESC LIMIT ?`
	aArgs = append(aArgs, limit)

	if rows, err := s.db.Query(aQuery, aArgs...); err == nil {
		for rows.Next() {
			var id int64
			var ts, actor, action, tType, tID, details, status string
			if rows.Scan(&id, &ts, &actor, &action, &tType, &tID, &details, &status) == nil {
				entries = append(entries, CorrelatedLogEntry{
					Timestamp: ts,
					Source:    "audit",
					ID:        fmt.Sprintf("audit-%d", id),
					Target:    tID,
					Actor:     actor,
					Action:    action,
					Status:    status,
					Summary:   fmt.Sprintf("%s %s/%s (%s)", actor, tType, tID, status),
				})
			}
		}
		_ = rows.Close()
	}

	// 3. Alert events
	alQuery := `SELECT id, host_id, target_name, severity, status, message, fired_at FROM alert_events WHERE 1=1`
	var alArgs []any
	if hostFilter != "" {
		alQuery += ` AND host_id = ?`
		alArgs = append(alArgs, hostFilter)
	}
	if targetFilter != "" {
		alQuery += ` AND (target_name LIKE ? OR message LIKE ?)`
		alArgs = append(alArgs, "%"+targetFilter+"%", "%"+targetFilter+"%")
	}
	if taskID != "" {
		alQuery += ` AND message LIKE ?`
		alArgs = append(alArgs, "%"+taskID+"%")
	}
	alQuery += ` ORDER BY fired_at DESC LIMIT ?`
	alArgs = append(alArgs, limit)

	if rows, err := s.db.Query(alQuery, alArgs...); err == nil {
		for rows.Next() {
			var e CorrelatedLogEntry
			if rows.Scan(&e.ID, &e.HostID, &e.Target, &e.Severity, &e.Status, &e.Summary, &e.Timestamp) == nil {
				e.Source = "alert"
				e.Action = "alert." + e.Severity
				entries = append(entries, e)
			}
		}
		_ = rows.Close()
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Timestamp > entries[j].Timestamp
	})
	if len(entries) > limit {
		entries = entries[:limit]
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"count":   len(entries),
		"entries": entries,
	})
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func parseInstanceVCPU(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	// Handle pinned CPU list syntax like "0,1" or "0-3".
	count := 0
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			lo, err1 := strconv.Atoi(strings.TrimSpace(bounds[0]))
			hi, err2 := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err1 == nil && err2 == nil && hi >= lo {
				count += hi - lo + 1
			}
		} else if _, err := strconv.Atoi(part); err == nil {
			count++
		}
	}
	return count
}
