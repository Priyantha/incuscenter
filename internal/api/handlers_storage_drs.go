package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// --- v0.6.0 Epic 4: Advanced Storage DRS (Space + I/O Balancing, Auto-Execution & Pool Evacuation) ---

type storageDRSConfig struct {
	Enabled                bool       `json:"enabled"`
	AutomationLevel        string     `json:"automation_level"` // manual | partially_automated | fully_automated
	IntervalMinutes        int        `json:"interval_minutes"`
	SpaceThresholdPct      int        `json:"space_threshold_pct"`
	ImbalanceThresholdPct  int        `json:"imbalance_threshold_pct"`
	IOLatencyThresholdIOPS int        `json:"io_latency_threshold_iops"`
	MaxMigrationsPerCycle  int        `json:"max_migrations_per_cycle"`
	CooldownMinutes        int        `json:"cooldown_minutes"`
	RespectSPBM            bool       `json:"respect_spbm"`
	LastRunAt              *time.Time `json:"last_run_at,omitempty"`
	LastSummary            string     `json:"last_summary"`
}

type storageDRSHistoryRecord struct {
	ID              string         `json:"id"`
	TriggerSource   string         `json:"trigger_source"`
	AutomationLevel string         `json:"automation_level"`
	ProposalsCount  int            `json:"proposals_count"`
	ExecutedCount   int            `json:"executed_count"`
	SkippedCount    int            `json:"skipped_count"`
	Details         map[string]any `json:"details"`
	CreatedAt       time.Time      `json:"created_at"`
}

func (s *Server) registerStorageDRSRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/storage-drs/config", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetStorageDRSConfig))
	mux.HandleFunc("PUT /api/v1/ops/storage-drs/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateStorageDRSConfig))
	mux.HandleFunc("POST /api/v1/ops/storage-drs/tick", s.authSvc.RequireRole(auth.RoleOperator, s.handleStorageDRSTick))
	mux.HandleFunc("GET /api/v1/ops/storage-drs/history", s.authSvc.RequireRole(auth.RoleViewer, s.handleListStorageDRSHistory))
	mux.HandleFunc("POST /api/v1/ops/storage-drs/evacuate-pool", s.authSvc.RequireRole(auth.RoleOperator, s.handleEvacuateStoragePool))
}

func (s *Server) loadStorageDRSConfig(ctx context.Context) storageDRSConfig {
	cfg := storageDRSConfig{
		Enabled:                false,
		AutomationLevel:        "partially_automated",
		IntervalMinutes:        30,
		SpaceThresholdPct:      80,
		ImbalanceThresholdPct:  15,
		IOLatencyThresholdIOPS: 500,
		MaxMigrationsPerCycle:  2,
		CooldownMinutes:        60,
		RespectSPBM:            true,
	}
	var en, spbm int
	var lastRun *time.Time
	if err := s.db.QueryRowContext(ctx, `
		SELECT enabled, automation_level, interval_minutes, space_threshold_pct, imbalance_threshold_pct,
		       io_latency_threshold_iops, max_migrations_per_cycle, cooldown_minutes, respect_spbm, last_run_at, last_summary
		FROM storage_drs_config WHERE id = 1
	`).Scan(&en, &cfg.AutomationLevel, &cfg.IntervalMinutes, &cfg.SpaceThresholdPct, &cfg.ImbalanceThresholdPct,
		&cfg.IOLatencyThresholdIOPS, &cfg.MaxMigrationsPerCycle, &cfg.CooldownMinutes, &spbm, &lastRun, &cfg.LastSummary); err == nil {
		cfg.Enabled = en != 0
		cfg.RespectSPBM = spbm != 0
		cfg.LastRunAt = lastRun
	}
	return cfg
}

func (s *Server) handleGetStorageDRSConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"config": s.loadStorageDRSConfig(r.Context())})
}

func (s *Server) handleUpdateStorageDRSConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req storageDRSConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.AutomationLevel != "manual" && req.AutomationLevel != "partially_automated" && req.AutomationLevel != "fully_automated" {
		req.AutomationLevel = "partially_automated"
	}
	if req.IntervalMinutes < 5 {
		req.IntervalMinutes = 5
	}
	if req.SpaceThresholdPct < 50 || req.SpaceThresholdPct > 98 {
		req.SpaceThresholdPct = 80
	}
	if req.ImbalanceThresholdPct < 5 || req.ImbalanceThresholdPct > 60 {
		req.ImbalanceThresholdPct = 15
	}
	if req.IOLatencyThresholdIOPS < 50 {
		req.IOLatencyThresholdIOPS = 500
	}
	if req.MaxMigrationsPerCycle < 1 || req.MaxMigrationsPerCycle > 10 {
		req.MaxMigrationsPerCycle = 2
	}
	if req.CooldownMinutes < 1 {
		req.CooldownMinutes = 30
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO storage_drs_config
		(id, enabled, automation_level, interval_minutes, space_threshold_pct, imbalance_threshold_pct,
		 io_latency_threshold_iops, max_migrations_per_cycle, cooldown_minutes, respect_spbm, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			automation_level = excluded.automation_level,
			interval_minutes = excluded.interval_minutes,
			space_threshold_pct = excluded.space_threshold_pct,
			imbalance_threshold_pct = excluded.imbalance_threshold_pct,
			io_latency_threshold_iops = excluded.io_latency_threshold_iops,
			max_migrations_per_cycle = excluded.max_migrations_per_cycle,
			cooldown_minutes = excluded.cooldown_minutes,
			respect_spbm = excluded.respect_spbm,
			updated_at = excluded.updated_at
	`, b2i(req.Enabled), req.AutomationLevel, req.IntervalMinutes, req.SpaceThresholdPct, req.ImbalanceThresholdPct,
		req.IOLatencyThresholdIOPS, req.MaxMigrationsPerCycle, req.CooldownMinutes, b2i(req.RespectSPBM), time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage_drs.config.update", "storage_drs", "global", "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": s.loadStorageDRSConfig(r.Context())})
}

func (s *Server) runStorageDRSCycle(ctx context.Context, trigger string) (storageDRSHistoryRecord, error) {
	cfg := s.loadStorageDRSConfig(ctx)
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return storageDRSHistoryRecord{}, err
	}

	type sdrsAction struct {
		HostID       string  `json:"host_id"`
		Project      string  `json:"project"`
		InstanceName string  `json:"instance_name"`
		SourcePool   string  `json:"source_pool"`
		TargetPool   string  `json:"target_pool"`
		Reason       string  `json:"reason"`
		TriggerKind  string  `json:"trigger_kind"` // space_threshold | space_imbalance | io_pressure
		DeltaPct     float64 `json:"delta_pct"`
		Status       string  `json:"status"` // recommended | executed | skipped
	}

	actions := []sdrsAction{}
	proposals, executed, skipped := 0, 0, 0

	// Query recent per-instance disk IOPS (read+write) from metric_samples_instance (last 10 minutes) for I/O pressure detection.
	iopsByInst := map[string]float64{}
	cutoff := time.Now().UTC().Add(-10 * time.Minute).Unix()
	if mRows, mErr := s.db.QueryContext(ctx, `
		SELECT host_id, project, instance_name, AVG(COALESCE(disk_read_iops, 0) + COALESCE(disk_write_iops, 0))
		FROM metric_samples_instance WHERE ts >= ? GROUP BY host_id, project, instance_name
	`, cutoff); mErr != nil {
		return storageDRSHistoryRecord{}, fmt.Errorf("read storage IOPS: %w", mErr)
	} else {
		defer mRows.Close()
		for mRows.Next() {
			var hid, proj, iname string
			var avgIOPS float64
			if err := mRows.Scan(&hid, &proj, &iname, &avgIOPS); err != nil {
				return storageDRSHistoryRecord{}, err
			} else {
				iopsByInst[hid+"/"+proj+"/"+iname] = avgIOPS
			}
		}
		if err := mRows.Err(); err != nil {
			return storageDRSHistoryRecord{}, err
		}
	}

	// Evaluate each online host's storage pools independently.
	for _, sn := range snaps {
		if proposals >= cfg.MaxMigrationsPerCycle {
			break
		}
		if sn.Host.Status != "online" || len(sn.StoragePools) < 2 {
			continue
		}
		type poolStat struct {
			name    string
			driver  string
			usedPct float64
			freeB   uint64
			iops    float64
		}
		var stats []poolStat
		poolIdx := map[string]int{}
		for _, p := range sn.StoragePools {
			if p.SpaceTotal == nil || *p.SpaceTotal <= 0 {
				continue
			}
			var usedB int64
			if p.SpaceUsed != nil {
				usedB = *p.SpaceUsed
			}
			usedPct := float64(usedB) / float64(*p.SpaceTotal) * 100.0
			var freeB uint64
			if *p.SpaceTotal > usedB {
				freeB = uint64(*p.SpaceTotal - usedB)
			}
			poolIdx[p.Name] = len(stats)
			stats = append(stats, poolStat{name: p.Name, driver: p.Driver, usedPct: usedPct, freeB: freeB})
		}
		if len(stats) < 2 {
			continue
		}
		// Aggregate IOPS per pool from resident instances.
		for _, inst := range sn.Instances {
			proj := inst.Project
			if proj == "" {
				proj = "default"
			}
			if rootDev, ok := inst.ExpandedDevices["root"]; ok {
				if idx, okP := poolIdx[rootDev["pool"]]; okP {
					stats[idx].iops += iopsByInst[sn.Host.ID+"/"+proj+"/"+inst.Name]
				}
			}
		}

		// Pick hottest source pool (by space or I/O) and coolest destination pool (lowest space utilization & below threshold).
		hotPool, coolPool := stats[0], stats[0]
		for _, st := range stats[1:] {
			if st.usedPct > hotPool.usedPct {
				hotPool = st
			}
			if st.usedPct < coolPool.usedPct {
				coolPool = st
			}
		}
		triggerKind := ""
		delta := hotPool.usedPct - coolPool.usedPct
		if hotPool.name != coolPool.name {
			if hotPool.usedPct >= float64(cfg.SpaceThresholdPct) && coolPool.usedPct < float64(cfg.SpaceThresholdPct) {
				triggerKind = "space_threshold"
			} else if delta >= float64(cfg.ImbalanceThresholdPct) {
				triggerKind = "space_imbalance"
			}
		}
		if triggerKind == "" {
			// Check I/O pressure imbalance across pools.
			ioHot, ioCool := stats[0], stats[0]
			for _, st := range stats[1:] {
				if st.iops > ioHot.iops {
					ioHot = st
				}
				if st.iops < ioCool.iops {
					ioCool = st
				}
			}
			if ioHot.name != ioCool.name && ioHot.iops >= float64(cfg.IOLatencyThresholdIOPS) && ioCool.usedPct < float64(cfg.SpaceThresholdPct) {
				hotPool, coolPool = ioHot, ioCool
				delta = ioHot.usedPct - ioCool.usedPct
				triggerKind = "io_pressure"
			}
		}
		if triggerKind == "" {
			continue
		}

		// Find candidate instances residing on hotPool.
		for _, inst := range sn.Instances {
			if proposals >= cfg.MaxMigrationsPerCycle {
				break
			}
			rootPool := ""
			if rootDev, ok := inst.ExpandedDevices["root"]; ok {
				rootPool = rootDev["pool"]
			}
			if rootPool != hotPool.name {
				continue
			}
			proj := inst.Project
			if proj == "" {
				proj = "default"
			}
			cdKey := sn.Host.ID + "/" + proj + "/" + inst.Name
			var last int64
			err := s.db.QueryRowContext(ctx, "SELECT completed_at FROM storage_moves WHERE workload=?", cdKey).Scan(&last)
			if err != nil && err != sql.ErrNoRows {
				return storageDRSHistoryRecord{}, err
			}
			if last > 0 && time.Since(time.Unix(last, 0)) < time.Duration(cfg.CooldownMinutes)*time.Minute {
				skipped++
				actions = append(actions, sdrsAction{
					HostID: sn.Host.ID, Project: proj, InstanceName: inst.Name,
					SourcePool: hotPool.name, TargetPool: coolPool.name, TriggerKind: triggerKind, DeltaPct: delta,
					Status: "skipped", Reason: fmt.Sprintf("within %dm storage DRS cooldown", cfg.CooldownMinutes),
				})
				continue
			}

			// Optional SPBM check if instance is bound to a storage policy.
			if cfg.RespectSPBM {
				var policyID string
				policyErr := s.db.QueryRowContext(ctx, `
					SELECT policy_id FROM instance_storage_policies
					WHERE host_id = ? AND project = ? AND instance_name = ? LIMIT 1
				`, sn.Host.ID, proj, inst.Name).Scan(&policyID)
				if policyErr != nil && policyErr != sql.ErrNoRows {
					return storageDRSHistoryRecord{}, policyErr
				}
				if policyID != "" {
					if okSP, reason := s.checkStoragePolicyForCreate(ctx, sn.Host.ID, proj, inst.Name, coolPool.name, policyID); !okSP {
						skipped++
						actions = append(actions, sdrsAction{
							HostID: sn.Host.ID, Project: proj, InstanceName: inst.Name,
							SourcePool: hotPool.name, TargetPool: coolPool.name, TriggerKind: triggerKind, DeltaPct: delta,
							Status: "skipped", Reason: "SPBM blocked: " + reason,
						})
						continue
					}
				}
			}

			proposals++
			reason := fmt.Sprintf("%s: %s (%.1f%%, %.0f IOPS) -> %s (%.1f%%, %.0f IOPS)",
				triggerKind, hotPool.name, hotPool.usedPct, hotPool.iops, coolPool.name, coolPool.usedPct, coolPool.iops)

			status := "recommended"
			if !strings.EqualFold(inst.Status, "Stopped") {
				reason += "; manual selection of another member or explicit shutdown required"
			}
			if cfg.AutomationLevel == "fully_automated" {
				request := storageRequest{HostID: sn.Host.ID, Project: proj, InstanceName: inst.Name, TargetPool: coolPool.name, expectedSource: hotPool.name}
				plan, e := s.planStorage(ctx, request)
				if e == nil {
					task, op, err := s.startMove(ctx, plan, nil)
					e = err
					if e == nil {
						e = s.verifyMove(plan, task, op)
					}
				}
				if e != nil {
					skipped++
					status = "skipped"
					reason += "; " + e.Error()
				} else {
					executed++
					status = "executed"
				}
			}
			actions = append(actions, sdrsAction{
				HostID: sn.Host.ID, Project: proj, InstanceName: inst.Name,
				SourcePool: hotPool.name, TargetPool: coolPool.name, TriggerKind: triggerKind, DeltaPct: delta,
				Status: status, Reason: reason,
			})
		}
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	recID := "sdrs-" + hex.EncodeToString(rnd[:])
	now := time.Now().UTC()
	details := map[string]any{"actions": actions}
	detB, _ := json.Marshal(details)
	summary := fmt.Sprintf("%d proposal(s), %d executed, %d skipped (level=%s)", proposals, executed, skipped, cfg.AutomationLevel)

	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO storage_drs_run_history (id, trigger_source, automation_level, proposals_count, executed_count, skipped_count, details_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, recID, trigger, cfg.AutomationLevel, proposals, executed, skipped, string(detB), now)
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO storage_drs_config
		(id, enabled, automation_level, interval_minutes, space_threshold_pct, imbalance_threshold_pct,
		 io_latency_threshold_iops, max_migrations_per_cycle, cooldown_minutes, respect_spbm, last_run_at, last_summary, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET last_run_at = excluded.last_run_at, last_summary = excluded.last_summary, updated_at = excluded.updated_at
	`, b2i(cfg.Enabled), cfg.AutomationLevel, cfg.IntervalMinutes, cfg.SpaceThresholdPct, cfg.ImbalanceThresholdPct,
		cfg.IOLatencyThresholdIOPS, cfg.MaxMigrationsPerCycle, cfg.CooldownMinutes, b2i(cfg.RespectSPBM), now, summary, now)

	return storageDRSHistoryRecord{
		ID: recID, TriggerSource: trigger, AutomationLevel: cfg.AutomationLevel,
		ProposalsCount: proposals, ExecutedCount: executed, SkippedCount: skipped,
		Details: details, CreatedAt: now,
	}, nil
}

// StartStorageDRS launches the background continuous Storage DRS optimization loop (leader-only under Control-Plane HA).
func (s *Server) StartStorageDRS(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !s.isControlPlaneLeader() {
					continue
				}
				cfg := s.loadStorageDRSConfig(ctx)
				if !cfg.Enabled {
					continue
				}
				if cfg.LastRunAt != nil && time.Since(*cfg.LastRunAt) < time.Duration(cfg.IntervalMinutes)*time.Minute {
					continue
				}
				if _, err := s.runStorageDRSCycle(ctx, "scheduled"); err != nil {
					log.Printf("storage DRS: %v", err)
				}
			}
		}
	}()
}

func (s *Server) handleStorageDRSTick(w http.ResponseWriter, r *http.Request) {
	rec, err := s.runStorageDRSCycle(r.Context(), "manual")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": rec})
}

func (s *Server) handleListStorageDRSHistory(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, trigger_source, automation_level, proposals_count, executed_count, skipped_count, details_json, created_at
		FROM storage_drs_run_history ORDER BY created_at DESC LIMIT 30
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []storageDRSHistoryRecord{}
	for rows.Next() {
		var rec storageDRSHistoryRecord
		var detJ string
		if rows.Scan(&rec.ID, &rec.TriggerSource, &rec.AutomationLevel, &rec.ProposalsCount, &rec.ExecutedCount, &rec.SkippedCount, &detJ, &rec.CreatedAt) == nil {
			rec.Details = map[string]any{}
			_ = json.Unmarshal([]byte(detJ), &rec.Details)
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": out})
}

// handleEvacuateStoragePool plans or executes moving all instances off a maintenance storage pool to peer pools on the same host.
func (s *Server) handleEvacuateStoragePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID     string `json:"host_id"`
		SourcePool string `json:"source_pool"`
		TargetPool string `json:"target_pool"` // optional: auto-selects pool with most free space if empty
		DryRun     bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.SourcePool = strings.TrimSpace(req.SourcePool)
	req.TargetPool = strings.TrimSpace(req.TargetPool)
	if req.HostID == "" || req.SourcePool == "" {
		writeError(w, http.StatusBadRequest, "host_id and source_pool are required")
		return
	}
	snap, err := s.collector.GetHostSnapshot(r.Context(), req.HostID)
	if err != nil || snap == nil {
		writeError(w, http.StatusNotFound, "host not found")
		return
	}
	// Resolve target pool if omitted (pick peer pool with highest free bytes).
	if req.TargetPool == "" {
		var bestFree uint64
		for _, p := range snap.StoragePools {
			if p.Name == req.SourcePool {
				continue
			}
			var freeB uint64
			if p.SpaceTotal != nil && p.SpaceUsed != nil && *p.SpaceTotal > *p.SpaceUsed {
				freeB = uint64(*p.SpaceTotal - *p.SpaceUsed)
			}
			if req.TargetPool == "" || freeB > bestFree {
				req.TargetPool = p.Name
				bestFree = freeB
			}
		}
	}
	if req.TargetPool == "" || req.TargetPool == req.SourcePool {
		writeError(w, http.StatusConflict, "no alternate target storage pool available on host "+req.HostID)
		return
	}

	type evacItem struct {
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		SourcePool   string `json:"source_pool"`
		TargetPool   string `json:"target_pool"`
		Status       string `json:"status"`
		Error        string `json:"error,omitempty"`
	}
	plan := []evacItem{}
	for _, inst := range snap.Instances {
		if rootDev, ok := inst.ExpandedDevices["root"]; ok && rootDev["pool"] == req.SourcePool {
			proj := inst.Project
			if proj == "" {
				proj = "default"
			}
			plan = append(plan, evacItem{
				Project: proj, InstanceName: inst.Name,
				SourcePool: req.SourcePool, TargetPool: req.TargetPool, Status: "planned",
			})
		}
	}

	epoch := s.storageEpoch()
	request := func(item evacItem) storageRequest {
		return storageRequest{HostID: req.HostID, Project: item.Project, InstanceName: item.InstanceName, TargetPool: req.TargetPool, expectedSource: req.SourcePool}
	}
	var bytes int64
	blocked := false
	for i, item := range plan {
		p, e := s.planStorage(r.Context(), request(item))
		if e == nil {
			if p.free-bytes < p.size {
				e = fmt.Errorf("insufficient cumulative capacity")
			} else {
				bytes += p.size
			}
		}
		if e != nil {
			plan[i].Status = "blocked"
			plan[i].Error = e.Error()
			blocked = true
		}
	}
	response := map[string]any{"ready": !blocked, "dry_run": req.DryRun, "target_pool": req.TargetPool, "workloads": plan, "total": len(plan), "required_bytes": bytes}
	if req.DryRun {
		writeJSON(w, 200, response)
		return
	}
	if blocked {
		response["error"] = "evacuation blocked; inspect workload preflight"
		writeJSON(w, 409, response)
		return
	}
	task, err := s.tasks.Create(r.Context(), req.HostID, actor, "storage_drs.evacuate_pool", "default", "storage_pool", req.SourcePool)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	response["task"] = task
	s.authSvc.RecordAudit(r.Context(), actor, "storage_drs.evacuate_pool", "storage_pool", req.HostID+"/"+req.SourcePool, "accepted", map[string]any{"task": task.ID, "total": len(plan)})
	writeJSON(w, 202, response)
	go func() {
		ctx := context.Background()
		moved := 0
		failures := []string{}
		for i, item := range plan {
			if !s.storageOwner(ctx, epoch) {
				failures = append(failures, "lost leadership; remaining moves cancelled")
				break
			}
			moveCtx, cancel := context.WithTimeout(ctx, storageTimeout)
			p, e := s.planStorage(moveCtx, request(item))
			if e == nil {
				p.epoch = epoch
				child, op, startErr := s.startMove(moveCtx, p, actor)
				e = startErr
				if e == nil {
					e = s.verifyMove(p, child, op)
				}
			}
			cancel()
			if e != nil {
				failures = append(failures, item.Project+"/"+item.InstanceName+": "+e.Error())
			} else {
				moved++
			}
			s.tasks.UpdateProgress(ctx, task.ID, 100*(i+1)/len(plan), fmt.Sprintf("%d of %d evacuated; processed %s/%s", moved, len(plan), item.Project, item.InstanceName))
		}
		status := "succeeded"
		if len(failures) > 0 {
			status = "failed"
		}
		s.tasks.Complete(ctx, task.ID, "", status, strings.Join(failures, "; "))
	}()
}
