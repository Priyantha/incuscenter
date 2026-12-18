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
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

// --- Epic 4: Continuous Background DRS Scheduler & Epic 5: Live vMotion ---

type drsSchedulerConfig struct {
	Enabled               bool       `json:"enabled"`
	AutomationLevel       string     `json:"automation_level"` // manual | partially_automated | fully_automated
	IntervalMinutes       int        `json:"interval_minutes"`
	MigrationMode         string     `json:"migration_mode"` // live | auto | cold
	ImbalanceThresholdPct int        `json:"imbalance_threshold_pct"`
	MaxMigrationsPerCycle int        `json:"max_migrations_per_cycle"`
	CooldownMinutes       int        `json:"cooldown_minutes"`
	RespectHAAdmission    bool       `json:"respect_ha_admission"`
	LastRunAt             *time.Time `json:"last_run_at,omitempty"`
	LastSummary           string     `json:"last_summary"`
}

type drsHistoryRecord struct {
	ID              string         `json:"id"`
	TriggerSource   string         `json:"trigger_source"`
	AutomationLevel string         `json:"automation_level"`
	ProposalsCount  int            `json:"proposals_count"`
	ExecutedCount   int            `json:"executed_count"`
	SkippedCount    int            `json:"skipped_count"`
	Details         map[string]any `json:"details"`
	CreatedAt       time.Time      `json:"created_at"`
}

var (
	drsCooldownMu       sync.Mutex
	drsLastMoved        = map[string]time.Time{} // "project/instance" -> last migration timestamp
	vmotionConcMu       sync.Mutex
	vmotionActiveByHost = map[string]int{} // hostID -> active live vMotion count
)

const maxConcurrentLiveVMotionsPerHost = 2

type vmotionGuardrailsConfig struct {
	MaxConcurrentPerHost      int    `json:"max_concurrent_per_host"`
	RequireEncryptedTransport bool   `json:"require_encrypted_transport"`
	CPUBaselineMode           string `json:"cpu_baseline_mode"` // off | warn | enforce
	EVCCPUModel               string `json:"evc_cpu_model"`     // x86-64-v2-AES | x86-64-v3 | x86-64-v4 | qemu64 | ""
}

func (s *Server) loadVMotionGuardrails(ctx context.Context) vmotionGuardrailsConfig {
	cfg := vmotionGuardrailsConfig{
		MaxConcurrentPerHost:      maxConcurrentLiveVMotionsPerHost,
		RequireEncryptedTransport: true,
		CPUBaselineMode:           "warn",
		EVCCPUModel:               "x86-64-v3",
	}
	var reqEnc int
	if err := s.db.QueryRowContext(ctx, `
		SELECT max_concurrent_per_host, require_encrypted_transport, cpu_baseline_mode, evc_cpu_model
		FROM vmotion_guardrails_config WHERE id = 1
	`).Scan(&cfg.MaxConcurrentPerHost, &reqEnc, &cfg.CPUBaselineMode, &cfg.EVCCPUModel); err == nil {
		cfg.RequireEncryptedTransport = reqEnc != 0
	}
	if cfg.MaxConcurrentPerHost < 1 || cfg.MaxConcurrentPerHost > 16 {
		cfg.MaxConcurrentPerHost = maxConcurrentLiveVMotionsPerHost
	}
	if cfg.CPUBaselineMode != "off" && cfg.CPUBaselineMode != "warn" && cfg.CPUBaselineMode != "enforce" {
		cfg.CPUBaselineMode = "warn"
	}
	return cfg
}

func (s *Server) registerContinuousDRSRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/drs/scheduler", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetDRSScheduler))
	mux.HandleFunc("PUT /api/v1/ops/drs/scheduler", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateDRSScheduler))
	mux.HandleFunc("POST /api/v1/ops/drs/scheduler/tick", s.authSvc.RequireRole(auth.RoleOperator, s.handleDRSSchedulerTick))
	mux.HandleFunc("GET /api/v1/ops/drs/history", s.authSvc.RequireRole(auth.RoleViewer, s.handleListDRSHistory))

	// Epic 5: Live vMotion & EVC CPU Baseline / Operational Guardrails
	mux.HandleFunc("GET /api/v1/ops/vmotion/guardrails", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetVMotionGuardrails))
	mux.HandleFunc("PUT /api/v1/ops/vmotion/guardrails", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateVMotionGuardrails))
	mux.HandleFunc("POST /api/v1/ops/vmotion/evc-apply", s.authSvc.RequireRole(auth.RoleOperator, s.handleApplyEVCCPUBaseline))
	mux.HandleFunc("POST /api/v1/migrations/live-vmotion", s.authSvc.RequireRole(auth.RoleOperator, s.handleLiveVMotion))
}

func (s *Server) handleGetVMotionGuardrails(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"guardrails": s.loadVMotionGuardrails(r.Context())})
}

func (s *Server) handleUpdateVMotionGuardrails(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req vmotionGuardrailsConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.MaxConcurrentPerHost < 1 || req.MaxConcurrentPerHost > 16 {
		req.MaxConcurrentPerHost = 2
	}
	if req.CPUBaselineMode != "off" && req.CPUBaselineMode != "warn" && req.CPUBaselineMode != "enforce" {
		req.CPUBaselineMode = "warn"
	}
	allowedModels := map[string]bool{"": true, "x86-64-v2-AES": true, "x86-64-v3": true, "x86-64-v4": true, "qemu64": true, "host": true}
	if !allowedModels[req.EVCCPUModel] {
		writeError(w, http.StatusBadRequest, "unsupported evc_cpu_model (allowed: x86-64-v2-AES, x86-64-v3, x86-64-v4, qemu64, host)")
		return
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO vmotion_guardrails_config (id, max_concurrent_per_host, require_encrypted_transport, cpu_baseline_mode, evc_cpu_model, updated_at)
		VALUES (1, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			max_concurrent_per_host = excluded.max_concurrent_per_host,
			require_encrypted_transport = excluded.require_encrypted_transport,
			cpu_baseline_mode = excluded.cpu_baseline_mode,
			evc_cpu_model = excluded.evc_cpu_model,
			updated_at = excluded.updated_at
	`, req.MaxConcurrentPerHost, b2i(req.RequireEncryptedTransport), req.CPUBaselineMode, req.EVCCPUModel, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "vmotion.guardrails.update", "cluster", "global", "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "guardrails": req})
}

func (s *Server) handleApplyEVCCPUBaseline(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		ProfileName  string `json:"profile_name"`
		EVCCPUModel  string `json:"evc_cpu_model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.EVCCPUModel == "" {
		req.EVCCPUModel = s.loadVMotionGuardrails(r.Context()).EVCCPUModel
	}
	if req.EVCCPUModel == "" {
		req.EVCCPUModel = "x86-64-v3"
	}
	allowedModels := map[string]bool{"x86-64-v2-AES": true, "x86-64-v3": true, "x86-64-v4": true, "qemu64": true, "host": true}
	if !allowedModels[req.EVCCPUModel] {
		writeError(w, http.StatusBadRequest, "unsupported evc_cpu_model")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	qemuFlag := "-cpu " + req.EVCCPUModel
	if req.InstanceName != "" {
		if _, uErr := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, incus.InstanceConfigPatch{
			Config: map[string]string{"raw.qemu": qemuFlag, "migration.stateful": "true"},
		}); uErr != nil {
			writeError(w, http.StatusBadGateway, uErr.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "vmotion.evc.apply", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]string{"raw.qemu": qemuFlag})
		writeJSON(w, http.StatusOK, map[string]any{"applied": true, "target": req.InstanceName, "raw_qemu": qemuFlag})
		return
	}
	if req.ProfileName == "" {
		req.ProfileName = "evc-" + strings.ToLower(req.EVCCPUModel)
	}
	pm, ok := conn.(interface {
		CreateProfile(context.Context, string, string, string, map[string]string, map[string]map[string]string) error
	})
	if !ok {
		writeError(w, http.StatusBadRequest, "connector does not support creating Incus profiles")
		return
	}
	if err := pm.CreateProfile(r.Context(), req.Project, req.ProfileName, "IncusCenter EVC CPU Baseline ("+req.EVCCPUModel+")", map[string]string{
		"raw.qemu":           qemuFlag,
		"migration.stateful": "true",
	}, map[string]map[string]string{}); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "vmotion.evc.profile", "profile", req.HostID+"/"+req.ProfileName, "success", map[string]string{"raw.qemu": qemuFlag})
	writeJSON(w, http.StatusCreated, map[string]any{"applied": true, "profile": req.ProfileName, "raw_qemu": qemuFlag})
}

func (s *Server) loadDRSSchedulerConfig(ctx context.Context) drsSchedulerConfig {
	cfg := drsSchedulerConfig{
		Enabled:               false,
		AutomationLevel:       "partially_automated",
		IntervalMinutes:       15,
		MigrationMode:         "auto",
		ImbalanceThresholdPct: 15,
		MaxMigrationsPerCycle: 2,
		CooldownMinutes:       30,
		RespectHAAdmission:    true,
	}
	var en, respHA int
	_ = s.db.QueryRowContext(ctx, `
		SELECT enabled, automation_level, interval_minutes, migration_mode, imbalance_threshold_pct, max_migrations_per_cycle, cooldown_minutes, respect_ha_admission, last_run_at, last_summary
		FROM drs_scheduler_config WHERE id = 1
	`).Scan(&en, &cfg.AutomationLevel, &cfg.IntervalMinutes, &cfg.MigrationMode, &cfg.ImbalanceThresholdPct, &cfg.MaxMigrationsPerCycle, &cfg.CooldownMinutes, &respHA, &cfg.LastRunAt, &cfg.LastSummary)
	cfg.Enabled = en != 0
	cfg.RespectHAAdmission = respHA != 0
	return cfg
}

func (s *Server) handleGetDRSScheduler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"config": s.loadDRSSchedulerConfig(r.Context())})
}

func (s *Server) handleUpdateDRSScheduler(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req drsSchedulerConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.AutomationLevel != "manual" && req.AutomationLevel != "partially_automated" && req.AutomationLevel != "fully_automated" {
		req.AutomationLevel = "partially_automated"
	}
	if req.MigrationMode != "live" && req.MigrationMode != "auto" && req.MigrationMode != "cold" {
		req.MigrationMode = "auto"
	}
	if req.IntervalMinutes < 1 {
		req.IntervalMinutes = 15
	}
	if req.ImbalanceThresholdPct < 5 || req.ImbalanceThresholdPct > 80 {
		req.ImbalanceThresholdPct = 15
	}
	if req.MaxMigrationsPerCycle < 1 || req.MaxMigrationsPerCycle > 10 {
		req.MaxMigrationsPerCycle = 2
	}
	if req.CooldownMinutes < 1 {
		req.CooldownMinutes = 30
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO drs_scheduler_config (id, enabled, automation_level, interval_minutes, migration_mode, imbalance_threshold_pct, max_migrations_per_cycle, cooldown_minutes, respect_ha_admission, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			automation_level = excluded.automation_level,
			interval_minutes = excluded.interval_minutes,
			migration_mode = excluded.migration_mode,
			imbalance_threshold_pct = excluded.imbalance_threshold_pct,
			max_migrations_per_cycle = excluded.max_migrations_per_cycle,
			cooldown_minutes = excluded.cooldown_minutes,
			respect_ha_admission = excluded.respect_ha_admission,
			updated_at = excluded.updated_at
	`, b2i(req.Enabled), req.AutomationLevel, req.IntervalMinutes, req.MigrationMode, req.ImbalanceThresholdPct, req.MaxMigrationsPerCycle, req.CooldownMinutes, b2i(req.RespectHAAdmission), time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "drs.scheduler.config", "cluster", "global", "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": s.loadDRSSchedulerConfig(r.Context())})
}

func (s *Server) runContinuousDRSCycle(ctx context.Context, trigger string) (drsHistoryRecord, error) {
	cfg := s.loadDRSSchedulerConfig(ctx)
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return drsHistoryRecord{}, err
	}

	type hostLoad struct {
		id, name, serverName string
		memPct               float64
		snapIdx              int
	}
	type drsAction struct {
		SourceHostID   string  `json:"source_host_id"`
		TargetHostID   string  `json:"target_host_id"`
		Project        string  `json:"project"`
		InstanceName   string  `json:"instance_name"`
		Mode           string  `json:"mode"`
		Status         string  `json:"status"` // recommended | executed | skipped
		Reason         string  `json:"reason"`
		ImbalanceDelta float64 `json:"imbalance_delta_pct"`
	}
	actions := []drsAction{}
	executed, skipped, proposals := 0, 0, 0

	// Partition hosts strictly per Incus cluster so DRS never proposes/executes intra-cluster migrations across separate clusters!
	clusterGroups := partitionSnapshotsByCluster(snaps)
	for _, groupSnaps := range clusterGroups {
		if proposals >= cfg.MaxMigrationsPerCycle {
			break
		}
		var loads []hostLoad
		for idx, sn := range groupSnaps {
			if sn.Host.Status != "online" || sn.Resources == nil || sn.Resources.Memory.Total == 0 {
				continue
			}
			srvName := sn.Host.Name
			if sn.ServerInfo != nil && strings.TrimSpace(sn.ServerInfo.Environment.ServerName) != "" {
				srvName = strings.TrimSpace(sn.ServerInfo.Environment.ServerName)
			}
			pct := float64(sn.Resources.Memory.Used) / float64(sn.Resources.Memory.Total) * 100.0
			loads = append(loads, hostLoad{id: sn.Host.ID, name: sn.Host.Name, serverName: srvName, memPct: pct, snapIdx: idx})
		}
		if len(loads) < 2 {
			continue
		}
		// Find highest and lowest loaded hosts within this cluster group
		maxH, minH := loads[0], loads[0]
		for _, l := range loads[1:] {
			if l.memPct > maxH.memPct {
				maxH = l
			}
			if l.memPct < minH.memPct {
				minH = l
			}
		}
		delta := maxH.memPct - minH.memPct
		if maxH.id != minH.id && delta >= float64(cfg.ImbalanceThresholdPct) {
			srcSnap := groupSnaps[maxH.snapIdx]
			for _, inst := range srcSnap.Instances {
				if proposals >= cfg.MaxMigrationsPerCycle {
					break
				}
				if !strings.EqualFold(inst.Status, "Running") {
					continue
				}
				proj := inst.Project
				if proj == "" {
					proj = "default"
				}
				// Check per-VM cooldown
				key := proj + "/" + inst.Name
				drsCooldownMu.Lock()
				lastMoved, hasMoved := drsLastMoved[key]
				drsCooldownMu.Unlock()
				if hasMoved && time.Since(lastMoved) < time.Duration(cfg.CooldownMinutes)*time.Minute {
					skipped++
					actions = append(actions, drsAction{
						SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
						Mode: cfg.MigrationMode, Status: "skipped",
						Reason: fmt.Sprintf("within %dm cooldown window", cfg.CooldownMinutes), ImbalanceDelta: delta,
					})
					continue
				}
				// Enforce placement affinity & project restrictions
				if allowed, reason := s.checkPlacementAllowed(ctx, snaps, minH.id, inst.Name, proj); !allowed {
					skipped++
					actions = append(actions, drsAction{
						SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
						Mode: cfg.MigrationMode, Status: "skipped", Reason: reason, ImbalanceDelta: delta,
					})
					continue
				}
				// Check live mode requirement
				stateful := strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true")
				useLive := cfg.MigrationMode == "live" || (cfg.MigrationMode == "auto" && stateful)
				if cfg.MigrationMode == "live" && !stateful {
					skipped++
					actions = append(actions, drsAction{
						SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
						Mode: "live", Status: "skipped", Reason: "migration.stateful is not enabled for live-only DRS mode", ImbalanceDelta: delta,
					})
					continue
				}
				// Check N+1 HA Admission Control on target host if enabled
				if cfg.RespectHAAdmission {
					icpu, _ := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"]))
					imem := parseMemMB(inst.ExpandedConfig["limits.memory"])
					if okAdm, admReason := s.checkAdmissionForNewWorkload(ctx, minH.id, icpu, imem); !okAdm {
						skipped++
						actions = append(actions, drsAction{
							SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
							Mode: cfg.MigrationMode, Status: "skipped", Reason: admReason, ImbalanceDelta: delta,
						})
						continue
					}
				}

				proposals++
				modeStr := "cold"
				if useLive {
					modeStr = "live"
				}
				if cfg.AutomationLevel == "fully_automated" {
					// Execute real intra-cluster migration using target member's Incus server_name
					if conn, _, cErr := s.collector.GetConnector(ctx, maxH.id); cErr == nil {
						if !s.isControlPlaneLeader() {
							return drsHistoryRecord{}, fmt.Errorf("lost leadership")
						}
						op, mErr := conn.MigrateInstanceIntraCluster(ctx, proj, inst.Name, minH.serverName, "", "", useLive, false)
						if mErr == nil {
							if wErr := waitAndVerifyOperation(ctx, conn, op); wErr == nil {
								executed++
								drsCooldownMu.Lock()
								drsLastMoved[key] = time.Now().UTC()
								drsCooldownMu.Unlock()
								actions = append(actions, drsAction{
									SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
									Mode: modeStr, Status: "executed",
									Reason: fmt.Sprintf("Auto-migrated (%s) on %.1f%% memory imbalance", modeStr, delta), ImbalanceDelta: delta,
								})
								continue
							}
						}
					}
				}
				actions = append(actions, drsAction{
					SourceHostID: maxH.id, TargetHostID: minH.id, Project: proj, InstanceName: inst.Name,
					Mode: modeStr, Status: "recommended",
					Reason: fmt.Sprintf("Recommended %s migration (Δ %.1f%% memory imbalance)", modeStr, delta), ImbalanceDelta: delta,
				})
			}
		}
	}

	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	recID := "drs-" + hex.EncodeToString(rnd[:])
	now := time.Now().UTC()
	details := map[string]any{"actions": actions}
	detB, _ := json.Marshal(details)
	summary := fmt.Sprintf("%d proposal(s), %d executed, %d skipped (level=%s)", proposals, executed, skipped, cfg.AutomationLevel)

	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO drs_run_history (id, trigger_source, automation_level, proposals_count, executed_count, skipped_count, details_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, recID, trigger, cfg.AutomationLevel, proposals, executed, skipped, string(detB), now)
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO drs_scheduler_config (id, enabled, automation_level, interval_minutes, migration_mode, imbalance_threshold_pct, max_migrations_per_cycle, cooldown_minutes, respect_ha_admission, last_run_at, last_summary, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET last_run_at = excluded.last_run_at, last_summary = excluded.last_summary, updated_at = excluded.updated_at
	`, b2i(cfg.Enabled), cfg.AutomationLevel, cfg.IntervalMinutes, cfg.MigrationMode, cfg.ImbalanceThresholdPct, cfg.MaxMigrationsPerCycle, cfg.CooldownMinutes, b2i(cfg.RespectHAAdmission), now, summary, now)

	return drsHistoryRecord{
		ID: recID, TriggerSource: trigger, AutomationLevel: cfg.AutomationLevel,
		ProposalsCount: proposals, ExecutedCount: executed, SkippedCount: skipped,
		Details: details, CreatedAt: now,
	}, nil
}

// StartContinuousDRS launches the background continuous DRS optimization loop.
func (s *Server) StartContinuousDRS(ctx context.Context) {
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
				cfg := s.loadDRSSchedulerConfig(ctx)
				if !cfg.Enabled {
					continue
				}
				if cfg.LastRunAt != nil && time.Since(*cfg.LastRunAt) < time.Duration(cfg.IntervalMinutes)*time.Minute {
					continue
				}
				_, _ = s.runContinuousDRSCycle(ctx, "scheduled")
			}
		}
	}()
}

func (s *Server) handleDRSSchedulerTick(w http.ResponseWriter, r *http.Request) {
	rec, err := s.runContinuousDRSCycle(r.Context(), "manual")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": rec})
}

func (s *Server) handleListDRSHistory(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, trigger_source, automation_level, proposals_count, executed_count, skipped_count, details_json, created_at
		FROM drs_run_history ORDER BY created_at DESC LIMIT 30
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []drsHistoryRecord{}
	for rows.Next() {
		var rec drsHistoryRecord
		var detJ string
		if rows.Scan(&rec.ID, &rec.TriggerSource, &rec.AutomationLevel, &rec.ProposalsCount, &rec.ExecutedCount, &rec.SkippedCount, &detJ, &rec.CreatedAt) == nil {
			rec.Details = map[string]any{}
			_ = json.Unmarshal([]byte(detJ), &rec.Details)
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": out})
}

// --- Epic 5: Live vMotion (Stateful Live QEMU VM Migration with Preflight, Affinity & Op Tracking) ---

func (s *Server) handleLiveVMotion(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		SourceHostID        string `json:"source_host_id"`
		TargetHostID        string `json:"target_host_id"`
		TargetClusterMember string `json:"target_cluster_member"`
		Project             string `json:"project"`
		InstanceName        string `json:"instance_name"`
		EnableStateful      bool   `json:"enable_stateful"`
		DryRun              bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.SourceHostID == "" || req.InstanceName == "" || (req.TargetHostID == "" && req.TargetClusterMember == "") {
		writeError(w, http.StatusBadRequest, "source_host_id, instance_name, and target_host_id or target_cluster_member are required")
		return
	}

	// Verify target host & cluster member consistency, existence, online status, CPU architecture & concurrency limits.
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	targetIDForChecks := strings.TrimSpace(req.TargetHostID)
	targetMember := strings.TrimSpace(req.TargetClusterMember)
	var srcSnap, dstSnap *collector.HostSnapshot
	for i := range snaps {
		if snaps[i].Host.ID == req.SourceHostID {
			srcSnap = &snaps[i]
		}
		if targetIDForChecks != "" && snaps[i].Host.ID == targetIDForChecks {
			dstSnap = &snaps[i]
		}
	}
	if targetIDForChecks != "" {
		if dstSnap == nil {
			msg := fmt.Sprintf("target host %q does not exist", targetIDForChecks)
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
				return
			}
			writeError(w, http.StatusNotFound, msg)
			return
		}
		if dstSnap.Host.Status != "online" {
			msg := fmt.Sprintf("target host %q is not online", targetIDForChecks)
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
				return
			}
			writeError(w, http.StatusConflict, msg)
			return
		}
		if targetMember == "" {
			targetMember = dstSnap.Host.Name
		} else if !strings.EqualFold(targetMember, dstSnap.Host.Name) {
			// Verify whether targetMember matches dstSnap by cluster member URL; if not, reject conflicting target info!
			matchedByURL := false
			epNorm := strings.ToLower(strings.TrimRight(strings.TrimSpace(dstSnap.Host.Endpoint), "/"))
			for _, cm := range dstSnap.ClusterMembers {
				if strings.EqualFold(cm.ServerName, targetMember) && strings.ToLower(strings.TrimRight(strings.TrimSpace(cm.URL), "/")) == epNorm {
					matchedByURL = true
					break
				}
			}
			if !matchedByURL {
				msg := fmt.Sprintf("conflicting target: target_host_id %q (%s) does not match target_cluster_member %q", targetIDForChecks, dstSnap.Host.Name, targetMember)
				if req.DryRun {
					writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
					return
				}
				writeError(w, http.StatusConflict, msg)
				return
			}
		}
		// Operational guardrail: verify CPU architecture compatibility (EVC / baseline safety).
		if srcSnap != nil && srcSnap.Resources != nil && dstSnap.Resources != nil {
			srcArch := strings.TrimSpace(srcSnap.Resources.CPU.Architecture)
			dstArch := strings.TrimSpace(dstSnap.Resources.CPU.Architecture)
			if srcArch != "" && dstArch != "" && !strings.EqualFold(srcArch, dstArch) {
				msg := fmt.Sprintf("CPU architecture mismatch: source=%s, target=%s — live migration requires compatible CPU architecture", srcArch, dstArch)
				if req.DryRun {
					writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
					return
				}
				writeError(w, http.StatusConflict, msg)
				return
			}
		}
		if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, targetIDForChecks, req.InstanceName, req.Project); !allowed {
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": reason})
				return
			}
			writeError(w, http.StatusConflict, reason)
			return
		}
	}

	conn, srcHostRec, err := s.collector.GetConnector(r.Context(), req.SourceHostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	// Verify cluster membership fail-closed: if cluster member inventory is unavailable (e.g. HTTP 503), block migration!
	members, mErr := conn.ListClusterMembers(r.Context())
	if mErr != nil {
		msg := fmt.Sprintf("unable to verify cluster member inventory on source host: %v", mErr)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
			return
		}
		writeError(w, http.StatusBadGateway, msg)
		return
	}
	if len(members) > 0 {
		foundMember := false
		onlineMember := false
		var matchedMemberURL string
		for _, m := range members {
			if strings.EqualFold(m.ServerName, targetMember) {
				foundMember = true
				onlineMember = strings.EqualFold(m.Status, "Online")
				matchedMemberURL = strings.TrimSpace(m.URL)
				break
			}
		}
		if !foundMember || !onlineMember {
			msg := fmt.Sprintf("target cluster member %q not found or offline in source cluster", targetMember)
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
				return
			}
			writeError(w, http.StatusNotFound, msg)
			return
		}
		// If caller only provided target_cluster_member (without target_host_id), resolve dstSnap & enforce placement affinity too!
		if targetIDForChecks == "" {
			normURL := strings.ToLower(strings.TrimRight(matchedMemberURL, "/"))
			for i := range snaps {
				if (normURL != "" && strings.ToLower(strings.TrimRight(strings.TrimSpace(snaps[i].Host.Endpoint), "/")) == normURL) ||
					(snaps[i].ServerInfo != nil && strings.EqualFold(strings.TrimSpace(snaps[i].ServerInfo.Environment.ServerName), targetMember)) {
					dstSnap = &snaps[i]
					targetIDForChecks = snaps[i].Host.ID
					break
				}
			}
			if targetIDForChecks != "" {
				if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, targetIDForChecks, req.InstanceName, req.Project); !allowed {
					if req.DryRun {
						writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": reason})
						return
					}
					writeError(w, http.StatusConflict, reason)
					return
				}
			}
		}
	} else if targetIDForChecks == "" {
		msg := fmt.Sprintf("cannot verify target cluster member %q: source host is not clustered or returned no members", targetMember)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": msg})
			return
		}
		writeError(w, http.StatusConflict, msg)
		return
	}
	guardrails := s.loadVMotionGuardrails(r.Context())
	encryptedTransport := srcHostRec != nil && (strings.HasPrefix(strings.ToLower(srcHostRec.Endpoint), "https://") || srcHostRec.TransportType == incus.TransportSSHUnix || srcHostRec.TransportType == incus.TransportDemo)
	if guardrails.RequireEncryptedTransport && !encryptedTransport {
		msg := fmt.Sprintf("live vMotion blocked by guardrail: source host endpoint %q is not TLS/SSH encrypted", srcHostRec.Endpoint)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "encrypted_transport": false, "blocker": msg})
			return
		}
		writeError(w, http.StatusConflict, msg)
		return
	}
	inst, err := conn.GetInstance(r.Context(), req.Project, req.InstanceName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "get instance: "+err.Error())
		return
	}
	if inst.Location != "" && strings.EqualFold(inst.Location, targetMember) {
		msg := fmt.Sprintf("instance %q is already running on target member %q", req.InstanceName, targetMember)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "stateful": strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true"), "blocker": msg})
			return
		}
		writeError(w, http.StatusConflict, msg)
		return
	}
	stateful := strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true")
	pinnedModel := extractQemuCPUModel(inst.ExpandedConfig["raw.qemu"])
	evcPinned := pinnedModel != "" && !strings.EqualFold(pinnedModel, "host")
	if evcPinned && guardrails.EVCCPUModel != "" && !strings.EqualFold(guardrails.EVCCPUModel, "host") {
		evcPinned = strings.EqualFold(pinnedModel, guardrails.EVCCPUModel)
	}
	var warnings []string
	if inst.Type != "virtual-machine" {
		warnings = append(warnings, "Live vMotion with zero-downtime memory transfer is intended for KVM virtual-machines; containers require CRIU.")
	}
	// Operational guardrail: EVC-equivalent CPU Vendor & Model compatibility check between source and target hosts.
	if guardrails.CPUBaselineMode != "off" && !evcPinned && srcSnap != nil && dstSnap != nil && srcSnap.Resources != nil && dstSnap.Resources != nil &&
		len(srcSnap.Resources.CPU.Sockets) > 0 && len(dstSnap.Resources.CPU.Sockets) > 0 {
		srcV, srcM := strings.TrimSpace(srcSnap.Resources.CPU.Sockets[0].Vendor), strings.TrimSpace(srcSnap.Resources.CPU.Sockets[0].Name)
		dstV, dstM := strings.TrimSpace(dstSnap.Resources.CPU.Sockets[0].Vendor), strings.TrimSpace(dstSnap.Resources.CPU.Sockets[0].Name)
		vendorDiff := srcV != "" && dstV != "" && !strings.EqualFold(srcV, dstV)
		modelDiff := srcM != "" && dstM != "" && !strings.EqualFold(srcM, dstM)
		if vendorDiff || modelDiff {
			evcMsg := fmt.Sprintf("CPU baseline mismatch (%s %s -> %s %s): VM raw.qemu -cpu=%q does not match required EVC baseline %q", srcV, srcM, dstV, dstM, pinnedModel, guardrails.EVCCPUModel)
			if guardrails.CPUBaselineMode == "enforce" {
				if req.DryRun {
					writeJSON(w, http.StatusOK, map[string]any{"ready": false, "stateful": stateful, "evc_baseline_pinned": false, "blocker": evcMsg})
					return
				}
				writeError(w, http.StatusConflict, evcMsg)
				return
			}
			warnings = append(warnings, evcMsg)
		}
	}
	if !stateful && !req.EnableStateful {
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{
				"ready": false, "stateful": false, "evc_baseline_pinned": evcPinned, "warnings": warnings,
				"blocker": "migration.stateful is false — set enable_stateful=true (requires VM restart if currently running) before live vMotion",
			})
			return
		}
		writeError(w, http.StatusConflict, "live vMotion requires migration.stateful=true on the VM (pass enable_stateful=true or enable in VM config)")
		return
	}

	targetConcKey := targetIDForChecks
	if targetConcKey == "" {
		targetConcKey = targetMember
	}

	if req.DryRun {
		vmotionConcMu.Lock()
		srcActive := vmotionActiveByHost[req.SourceHostID]
		dstActive := 0
		if targetConcKey != "" && targetConcKey != req.SourceHostID {
			dstActive = vmotionActiveByHost[targetConcKey]
		}
		vmotionConcMu.Unlock()
		ready := srcActive < guardrails.MaxConcurrentPerHost && dstActive < guardrails.MaxConcurrentPerHost
		blocker := ""
		if srcActive >= guardrails.MaxConcurrentPerHost {
			blocker = fmt.Sprintf("source host %s reached live vMotion concurrency limit (%d/%d)", req.SourceHostID, srcActive, guardrails.MaxConcurrentPerHost)
		} else if dstActive >= guardrails.MaxConcurrentPerHost {
			blocker = fmt.Sprintf("target host %s reached live vMotion concurrency limit (%d/%d)", targetConcKey, dstActive, guardrails.MaxConcurrentPerHost)
		}
		resp := map[string]any{
			"ready": ready, "stateful": stateful, "evc_baseline_pinned": evcPinned,
			"target_member": targetMember, "instance": inst.Name, "type": inst.Type, "warnings": warnings,
			"encrypted_transport": encryptedTransport, "active_migrations": srcActive, "target_active_migrations": dstActive,
			"concurrency_limit": guardrails.MaxConcurrentPerHost,
		}
		if blocker != "" {
			resp["blocker"] = blocker
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	// Operational guardrail: enforce configurable per-host live vMotion concurrency limit on BOTH source AND target host.
	vmotionConcMu.Lock()
	if vmotionActiveByHost[req.SourceHostID] >= guardrails.MaxConcurrentPerHost {
		vmotionConcMu.Unlock()
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("live vMotion concurrency limit (%d) reached on source host %s", guardrails.MaxConcurrentPerHost, req.SourceHostID))
		return
	}
	if targetConcKey != "" && targetConcKey != req.SourceHostID && vmotionActiveByHost[targetConcKey] >= guardrails.MaxConcurrentPerHost {
		vmotionConcMu.Unlock()
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("live vMotion concurrency limit (%d) reached on target host %s", guardrails.MaxConcurrentPerHost, targetConcKey))
		return
	}
	vmotionActiveByHost[req.SourceHostID]++
	if targetConcKey != "" && targetConcKey != req.SourceHostID {
		vmotionActiveByHost[targetConcKey]++
	}
	vmotionConcMu.Unlock()
	releaseSlot := func() {
		vmotionConcMu.Lock()
		if vmotionActiveByHost[req.SourceHostID] > 0 {
			vmotionActiveByHost[req.SourceHostID]--
		}
		if targetConcKey != "" && targetConcKey != req.SourceHostID && vmotionActiveByHost[targetConcKey] > 0 {
			vmotionActiveByHost[targetConcKey]--
		}
		vmotionConcMu.Unlock()
	}

	if !stateful && req.EnableStateful {
		if _, uErr := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, incus.InstanceConfigPatch{Config: map[string]string{"migration.stateful": "true"}}); uErr != nil {
			releaseSlot()
			writeError(w, http.StatusBadGateway, "failed enabling migration.stateful: "+uErr.Error())
			return
		}
	}

	task, taskErr := s.tasks.Create(r.Context(), req.SourceHostID, actor, "instance.live_vmotion", req.Project, "instance", req.InstanceName)
	if taskErr != nil {
		releaseSlot()
		writeError(w, 500, taskErr.Error())
		return
	}
	if !s.isControlPlaneLeader() {
		releaseSlot()
		s.tasks.Complete(r.Context(), task.ID, "", "failed", "lost leadership")
		writeError(w, 503, "lost leadership")
		return
	}
	op, err := conn.MigrateInstanceIntraCluster(r.Context(), req.Project, req.InstanceName, targetMember, "", "", true, false)
	if err != nil {
		releaseSlot()
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
		if task != nil && opID != "" {
			s.tasks.SetOperationID(r.Context(), task.ID, opID)
		}
	}

	go func(tID, oID string) {
		defer releaseSlot()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if oID != "" {
			if wErr := waitAndVerifyOperation(ctx, conn, &incus.Operation{ID: oID}); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, oID, "failed", wErr.Error())
				}
				return
			}
		}
		s.collector.PollHost(ctx, req.SourceHostID)
		if req.TargetHostID != "" {
			s.collector.PollHost(ctx, req.TargetHostID)
		}
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Live vMotion of %s -> %s completed", req.InstanceName, targetMember))
			s.tasks.Complete(ctx, tID, oID, "succeeded", "")
		}
	}(task.ID, opID)

	s.authSvc.RecordAudit(r.Context(), actor, "instance.live_vmotion", "instance", req.SourceHostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"target_member": targetMember, "live": true, "operation_id": opID,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "operation": op, "live": true, "target_member": targetMember})
}

// extractQemuCPUModel parses the base CPU model from a QEMU raw.qemu string (e.g. "-cpu x86-64-v3,+aes" -> "x86-64-v3").
func extractQemuCPUModel(rawQemu string) string {
	fields := strings.Fields(rawQemu)
	for i := 0; i < len(fields)-1; i++ {
		if fields[i] == "-cpu" {
			model := strings.TrimSpace(fields[i+1])
			if idx := strings.Index(model, ","); idx >= 0 {
				model = model[:idx]
			}
			return strings.TrimSpace(model)
		}
	}
	return ""
}
