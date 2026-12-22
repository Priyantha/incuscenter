package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
	"incuscenter/internal/outbound"
)

// v0.10.0 Autonomous Background Schedulers & Unified Off-Host Backup/Restore Center.

var reMaintWindow = regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)-([01]\d|2[0-3]):([0-5]\d)$`)

func (s *Server) registerV010CenterRoutes(mux *http.ServeMux) {
	// Opt-In Autonomous Background Schedulers
	mux.HandleFunc("GET /api/v1/ops/schedulers", s.authSvc.RequireRole(auth.RoleViewer, s.handleListAutonomousSchedulers))
	mux.HandleFunc("POST /api/v1/ops/schedulers", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateAutonomousScheduler))
	mux.HandleFunc("DELETE /api/v1/ops/schedulers/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteAutonomousScheduler))
	mux.HandleFunc("POST /api/v1/ops/schedulers/{id}/run", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunAutonomousScheduler))
	mux.HandleFunc("POST /api/v1/ops/schedulers/{id}/reset-circuit", s.authSvc.RequireRole(auth.RoleOperator, s.handleResetSchedulerCircuit))

	// Unified Backup & Restore Center (VMs, LXC & OCI)
	mux.HandleFunc("GET /api/v1/backups/center", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetBackupCenter))
	mux.HandleFunc("POST /api/v1/backups/center/policies", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateOffHostBackupPolicy))
	mux.HandleFunc("DELETE /api/v1/backups/center/policies/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteOffHostBackupPolicy))
	mux.HandleFunc("POST /api/v1/backups/center/policies/{id}/run", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunOffHostBackupPolicy))
	mux.HandleFunc("POST /api/v1/backups/center/runs/{id}/restore-copy", s.authSvc.RequireRole(auth.RoleOperator, s.handleRestoreOffHostBackupAsCopy))
}

// inMaintenanceWindow reports whether now (UTC) falls inside a "HH:MM-HH:MM" window.
// An empty window means "always allowed".
func inMaintenanceWindow(window string, now time.Time) bool {
	window = strings.TrimSpace(window)
	if window == "" {
		return true
	}
	m := reMaintWindow.FindStringSubmatch(window)
	if len(m) != 5 {
		return false
	}
	sh, _ := strconv.Atoi(m[1])
	sm, _ := strconv.Atoi(m[2])
	eh, _ := strconv.Atoi(m[3])
	em, _ := strconv.Atoi(m[4])
	startMin := sh*60 + sm
	endMin := eh*60 + em
	u := now.UTC()
	curMin := u.Hour()*60 + u.Minute()
	if startMin <= endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Overnight window (e.g. 22:00-04:00)
	return curMin >= startMin || curMin < endMin
}

type autonomousSchedulerPolicy struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Kind                string     `json:"kind"` // compute_drs | ha_restart | image_sync
	HostID              string     `json:"host_id"`
	TargetHostIDs       []string   `json:"target_host_ids"`
	Alias               string     `json:"alias"`
	IntervalMinutes     int        `json:"interval_minutes"`
	MaintenanceWindow   string     `json:"maintenance_window"`
	MaxFailures         int        `json:"max_failures"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	CircuitOpen         bool       `json:"circuit_open"`
	FencingConfirmed    bool       `json:"fencing_confirmed"`
	Enabled             bool       `json:"enabled"`
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
	LastStatus          string     `json:"last_status"`
	LastMessage         string     `json:"last_message"`
	CreatedAt           time.Time  `json:"created_at"`
}

// StartV010AutonomousSchedulers launches leader-gated background loops for opt-in autonomous schedulers
// and scheduled off-host backup policies.
func (s *Server) StartV010AutonomousSchedulers(ctx context.Context) {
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
				s.tickAutonomousSchedulers(ctx)
				s.tickOffHostBackupPolicies(ctx)
			}
		}
	}()
}

func (s *Server) tickAutonomousSchedulers(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, interval_minutes, maintenance_window, circuit_open, last_run_at
		FROM autonomous_scheduler_policies WHERE enabled = 1 AND circuit_open = 0
	`)
	if err != nil {
		return
	}
	type due struct {
		id string
	}
	var toRun []due
	now := time.Now().UTC()
	for rows.Next() {
		var id, win string
		var interval, circuit int
		var lastRun sql.NullTime
		if rows.Scan(&id, &interval, &win, &circuit, &lastRun) != nil {
			continue
		}
		if circuit != 0 || !inMaintenanceWindow(win, now) {
			continue
		}
		if lastRun.Valid && time.Since(lastRun.Time) < time.Duration(interval)*time.Minute {
			continue
		}
		toRun = append(toRun, due{id: id})
	}
	_ = rows.Close()
	for _, d := range toRun {
		_, _, _ = s.executeAutonomousScheduler(ctx, nil, d.id, false)
	}
}

func (s *Server) tickOffHostBackupPolicies(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, interval_hours, last_run_at FROM offhost_backup_policies WHERE enabled = 1
	`)
	if err != nil {
		return
	}
	var dueIDs []string
	for rows.Next() {
		var id string
		var intervalH int
		var lastRun sql.NullTime
		if rows.Scan(&id, &intervalH, &lastRun) != nil {
			continue
		}
		if intervalH < 1 {
			intervalH = 24
		}
		if lastRun.Valid && time.Since(lastRun.Time) < time.Duration(intervalH)*time.Hour {
			continue
		}
		dueIDs = append(dueIDs, id)
	}
	_ = rows.Close()
	for _, id := range dueIDs {
		_, _, _ = s.executeOffHostBackupPolicy(ctx, nil, id)
	}
}

func (s *Server) handleListAutonomousSchedulers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, kind, host_id, target_host_ids_json, alias, interval_minutes, maintenance_window,
		       max_failures, consecutive_failures, circuit_open, fencing_confirmed, enabled,
		       last_run_at, last_status, last_message, created_at
		FROM autonomous_scheduler_policies ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []autonomousSchedulerPolicy{}
	for rows.Next() {
		var p autonomousSchedulerPolicy
		var targetsJSON string
		var circ, fence, en int
		var lastRun sql.NullTime
		if rows.Scan(&p.ID, &p.Name, &p.Kind, &p.HostID, &targetsJSON, &p.Alias, &p.IntervalMinutes, &p.MaintenanceWindow,
			&p.MaxFailures, &p.ConsecutiveFailures, &circ, &fence, &en, &lastRun, &p.LastStatus, &p.LastMessage, &p.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(targetsJSON), &p.TargetHostIDs)
			p.CircuitOpen = circ != 0
			p.FencingConfirmed = fence != 0
			p.Enabled = en != 0
			if lastRun.Valid {
				t := lastRun.Time
				p.LastRunAt = &t
			}
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedulers": out})
}

func (s *Server) handleCreateAutonomousScheduler(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name              string   `json:"name"`
		Kind              string   `json:"kind"`
		HostID            string   `json:"host_id"`
		TargetHostIDs     []string `json:"target_host_ids"`
		Alias             string   `json:"alias"`
		IntervalMinutes   int      `json:"interval_minutes"`
		MaintenanceWindow string   `json:"maintenance_window"`
		MaxFailures       int      `json:"max_failures"`
		FencingConfirmed  bool     `json:"fencing_confirmed"`
		Enabled           *bool    `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Kind = strings.TrimSpace(req.Kind)
	req.HostID = strings.TrimSpace(req.HostID)
	req.MaintenanceWindow = strings.TrimSpace(req.MaintenanceWindow)
	if req.Name == "" || req.HostID == "" {
		writeError(w, http.StatusBadRequest, "name and host_id are required")
		return
	}
	switch req.Kind {
	case "compute_drs", "ha_restart", "image_sync":
	default:
		writeError(w, http.StatusBadRequest, "kind must be compute_drs, ha_restart, or image_sync")
		return
	}
	if req.Kind == "image_sync" && (strings.TrimSpace(req.Alias) == "" || len(req.TargetHostIDs) == 0) {
		writeError(w, http.StatusBadRequest, "image_sync scheduler requires alias and target_host_ids")
		return
	}
	if req.MaintenanceWindow != "" && !reMaintWindow.MatchString(req.MaintenanceWindow) {
		writeError(w, http.StatusBadRequest, "maintenance_window must be empty or HH:MM-HH:MM (UTC)")
		return
	}
	if req.IntervalMinutes < 1 {
		req.IntervalMinutes = 60
	}
	if req.MaxFailures < 1 {
		req.MaxFailures = 3
	}
	enabled := 1
	if req.Enabled != nil && !*req.Enabled {
		enabled = 0
	}
	fence := 0
	if req.FencingConfirmed {
		fence = 1
	}
	targetsBytes, _ := json.Marshal(req.TargetHostIDs)
	id := fmt.Sprintf("sched-%d", time.Now().UTC().UnixNano())
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO autonomous_scheduler_policies
		(id, name, kind, host_id, target_host_ids_json, alias, interval_minutes, maintenance_window, max_failures, fencing_confirmed, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.Kind, req.HostID, string(targetsBytes), strings.TrimSpace(req.Alias), req.IntervalMinutes, req.MaintenanceWindow, req.MaxFailures, fence, enabled)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "scheduler.create", "scheduler", id, "success", map[string]any{"kind": req.Kind, "host_id": req.HostID})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "kind": req.Kind})
}

func (s *Server) handleDeleteAutonomousScheduler(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM autonomous_scheduler_policies WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "scheduler not found")
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "scheduler.delete", "scheduler", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleResetSchedulerCircuit(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	res, err := s.db.ExecContext(r.Context(), `
		UPDATE autonomous_scheduler_policies SET consecutive_failures = 0, circuit_open = 0, last_message = 'circuit reset by operator' WHERE id = ?
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "scheduler not found")
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "scheduler.circuit.reset", "scheduler", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "reset", "id": id})
}

func (s *Server) handleRunAutonomousScheduler(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	force := r.URL.Query().Get("force") == "true"
	code, payload, err := s.executeAutonomousScheduler(r.Context(), actor, id, force)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, code, payload)
}

func (s *Server) executeAutonomousScheduler(ctx context.Context, actor *auth.User, id string, force bool) (int, map[string]any, error) {
	var p autonomousSchedulerPolicy
	var targetsJSON string
	var circ, fence, en int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, kind, host_id, target_host_ids_json, alias, interval_minutes, maintenance_window,
		       max_failures, consecutive_failures, circuit_open, fencing_confirmed, enabled
		FROM autonomous_scheduler_policies WHERE id = ?
	`, id).Scan(&p.ID, &p.Name, &p.Kind, &p.HostID, &targetsJSON, &p.Alias, &p.IntervalMinutes, &p.MaintenanceWindow,
		&p.MaxFailures, &p.ConsecutiveFailures, &circ, &fence, &en)
	if err == sql.ErrNoRows {
		return http.StatusNotFound, nil, fmt.Errorf("scheduler not found")
	}
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	_ = json.Unmarshal([]byte(targetsJSON), &p.TargetHostIDs)
	p.CircuitOpen = circ != 0
	p.FencingConfirmed = fence != 0
	p.Enabled = en != 0

	if p.CircuitOpen {
		return http.StatusConflict, nil, fmt.Errorf("circuit breaker is open for scheduler %q after %d consecutive failures; reset circuit first", p.Name, p.ConsecutiveFailures)
	}
	if !force && !inMaintenanceWindow(p.MaintenanceWindow, time.Now().UTC()) {
		msg := fmt.Sprintf("skipped: outside maintenance window %s UTC", p.MaintenanceWindow)
		_, _ = s.db.ExecContext(ctx, `UPDATE autonomous_scheduler_policies SET last_run_at = CURRENT_TIMESTAMP, last_status = 'skipped', last_message = ? WHERE id = ?`, msg, p.ID)
		return http.StatusOK, map[string]any{"id": p.ID, "status": "skipped", "message": msg}, nil
	}

	recordOutcome := func(runErr error, okMsg string) (int, map[string]any, error) {
		if runErr != nil {
			nextFail := p.ConsecutiveFailures + 1
			nextCirc := 0
			if nextFail >= p.MaxFailures {
				nextCirc = 1
			}
			_, _ = s.db.ExecContext(ctx, `
				UPDATE autonomous_scheduler_policies
				SET last_run_at = CURRENT_TIMESTAMP, last_status = 'failed', last_message = ?, consecutive_failures = ?, circuit_open = ?
				WHERE id = ?
			`, runErr.Error(), nextFail, nextCirc, p.ID)
			s.authSvc.RecordAudit(ctx, actor, "scheduler.run", "scheduler", p.ID, "failed", map[string]any{"kind": p.Kind, "error": runErr.Error(), "circuit_open": nextCirc == 1})
			return http.StatusBadGateway, nil, runErr
		}
		_, _ = s.db.ExecContext(ctx, `
			UPDATE autonomous_scheduler_policies
			SET last_run_at = CURRENT_TIMESTAMP, last_status = 'ok', last_message = ?, consecutive_failures = 0
			WHERE id = ?
		`, okMsg, p.ID)
		s.authSvc.RecordAudit(ctx, actor, "scheduler.run", "scheduler", p.ID, "success", map[string]any{"kind": p.Kind, "message": okMsg})
		return http.StatusOK, map[string]any{"id": p.ID, "kind": p.Kind, "status": "ok", "message": okMsg}, nil
	}

	switch p.Kind {
	case "image_sync":
		var dbFP, dbDesc string
		if err := s.db.QueryRowContext(ctx, `SELECT fingerprint, description FROM image_library_aliases WHERE alias = ?`, p.Alias).Scan(&dbFP, &dbDesc); err != nil {
			return recordOutcome(fmt.Errorf("registered alias %q not found: %w", p.Alias, err), "")
		}
		srcConn, _, err := s.collector.GetConnector(ctx, p.HostID)
		if err != nil {
			return recordOutcome(fmt.Errorf("source host connector: %w", err), "")
		}
		srcHC, ok := srcConn.(*incus.HTTPConnector)
		if !ok {
			return recordOutcome(fmt.Errorf("source host requires HTTP connector"), "")
		}
		rc, ct, err := srcHC.ExportImageStream(ctx, "default", dbFP)
		if err != nil {
			return recordOutcome(fmt.Errorf("export alias %s: %w", p.Alias, err), "")
		}
		tmp, tErr := os.CreateTemp("", "incuscenter-sched-sync-*")
		if tErr != nil {
			_ = rc.Close()
			return recordOutcome(tErr, "")
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		nBytes, cpErr := io.Copy(tmp, rc)
		_ = rc.Close()
		_ = tmp.Close()
		if cpErr != nil || nBytes == 0 {
			return recordOutcome(fmt.Errorf("stream source image failed"), "")
		}
		aliases := []incus.ImageAliasSpec{{Name: p.Alias, Description: dbDesc}}
		synced := 0
		for _, dstID := range p.TargetHostIDs {
			dstConn, _, cErr := s.collector.GetConnector(ctx, dstID)
			if cErr != nil {
				return recordOutcome(fmt.Errorf("target %s: %w", dstID, cErr), "")
			}
			dstHC, ok := dstConn.(*incus.HTTPConnector)
			if !ok {
				return recordOutcome(fmt.Errorf("target %s requires HTTP connector", dstID), "")
			}
			f, oErr := os.Open(tmpPath)
			if oErr != nil {
				return recordOutcome(oErr, "")
			}
			op, uErr := dstHC.UploadImageWithAliases(ctx, "default", aliases, false, ct, f)
			_ = f.Close()
			if uErr != nil {
				return recordOutcome(fmt.Errorf("upload to %s: %w", dstID, uErr), "")
			}
			if op != nil && op.ID != "" {
				if _, wErr := dstHC.WaitOperation(ctx, op.ID); wErr != nil {
					return recordOutcome(fmt.Errorf("wait upload on %s: %w", dstID, wErr), "")
				}
			}
			synced++
		}
		return recordOutcome(nil, fmt.Sprintf("synced alias %q (%d bytes) to %d host(s)", p.Alias, nBytes, synced))

	case "compute_drs":
		conn, _, err := s.collector.GetConnector(ctx, p.HostID)
		if err != nil {
			return recordOutcome(fmt.Errorf("host connector: %w", err), "")
		}
		cms, err := conn.ListClusterMembers(ctx)
		if err != nil {
			return recordOutcome(fmt.Errorf("list cluster members: %w", err), "")
		}
		online := map[string]bool{}
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Online") {
				online[m.ServerName] = true
			}
		}
		snaps, _ := s.collector.GetAllSnapshots(ctx)
		var loads []computeHostLoad
		for _, snap := range snaps {
			mn := snap.Host.Name
			if snap.ServerInfo != nil && snap.ServerInfo.Environment.ServerName != "" {
				mn = snap.ServerInfo.Environment.ServerName
			}
			if !online[mn] {
				continue
			}
			if snap.Resources != nil && snap.Resources.Memory.Total > 0 {
				loads = append(loads, computeHostLoad{
					Name: mn, MemKnown: true,
					MemPct: float64(snap.Resources.Memory.Used) * 100.0 / float64(snap.Resources.Memory.Total),
				})
			} else {
				loads = append(loads, computeHostLoad{Name: mn, MemKnown: false})
			}
		}
		ok, reason, from, to := planComputeRebalance(loads)
		if !ok {
			return recordOutcome(nil, "evaluated only (no move needed): "+reason)
		}
		evalMsg := fmt.Sprintf("evaluated only (no automatic migration executed): %s (%s -> %s)", reason, from, to)
		_, _ = s.db.ExecContext(ctx, `
			UPDATE autonomous_scheduler_policies
			SET last_run_at = CURRENT_TIMESTAMP, last_status = 'evaluated_only', last_message = ?, consecutive_failures = 0
			WHERE id = ?
		`, evalMsg, p.ID)
		s.authSvc.RecordAudit(ctx, actor, "scheduler.run", "scheduler", p.ID, "success", map[string]any{"kind": p.Kind, "status": "evaluated_only", "message": evalMsg})
		return http.StatusOK, map[string]any{"id": p.ID, "kind": p.Kind, "status": "evaluated_only", "executed": false, "message": evalMsg}, nil

	case "ha_restart":
		if !p.FencingConfirmed {
			return recordOutcome(fmt.Errorf("ha_restart scheduler refused: fencing_confirmed is false"), "")
		}
		conn, _, err := s.collector.GetConnector(ctx, p.HostID)
		if err != nil {
			return recordOutcome(fmt.Errorf("host connector: %w", err), "")
		}
		// Only restart stopped shared-storage workloads that belong to an actually OFFLINE cluster member.
		// Never start intentionally stopped workloads sitting on Online members!
		cms, err := conn.ListClusterMembers(ctx)
		if err != nil {
			return recordOutcome(fmt.Errorf("list cluster members: %w", err), "")
		}
		// Only strictly "Offline" members qualify as failed hosts (never "Evacuated" or "Blocked").
		offlineMembers := map[string]bool{}
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Offline") {
				offlineMembers[m.ServerName] = true
			}
		}
		if len(offlineMembers) == 0 {
			return recordOutcome(nil, "no offline cluster members detected; 0 workloads restarted")
		}
		pools, err := conn.ListStoragePools(ctx)
		if err != nil {
			return recordOutcome(fmt.Errorf("list storage pools: %w", err), "")
		}
		poolDrivers := map[string]string{}
		for _, sp := range pools {
			poolDrivers[sp.Name] = sp.Driver
		}
		insts, err := conn.ListInstances(ctx, "default")
		if err != nil {
			return recordOutcome(fmt.Errorf("list instances: %w", err), "")
		}
		restarted := 0
		for _, inst := range insts {
			if !strings.EqualFold(inst.Status, "Stopped") {
				continue
			}
			// Strictly require the instance's recorded member location to be an offline cluster member.
			if inst.Location == "" || !offlineMembers[inst.Location] {
				continue
			}
			if _, shared, _ := verifyInstanceSharedStorage(ctx, conn, poolDrivers, "default", inst.Name); !shared {
				continue
			}
			op, sErr := conn.UpdateInstanceState(ctx, "default", inst.Name, "start", false, 60)
			if sErr != nil {
				return recordOutcome(fmt.Errorf("start %s: %w", inst.Name, sErr), "")
			}
			if op != nil && op.ID != "" {
				if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
					return recordOutcome(fmt.Errorf("wait start %s: %w", inst.Name, wErr), "")
				}
			}
			restarted++
		}
		return recordOutcome(nil, fmt.Sprintf("restarted %d stopped shared-storage workload(s) from %d offline member(s)", restarted, len(offlineMembers)))
	}
	return recordOutcome(fmt.Errorf("unsupported scheduler kind %q", p.Kind), "")
}

// --- Unified Backup & Restore Center (VMs, LXC & OCI) ---

type offHostBackupPolicy struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	HostID         string     `json:"host_id"`
	Project        string     `json:"project"`
	InstanceName   string     `json:"instance_name"`
	WorkloadKind   string     `json:"workload_kind"` // virtual-machine | container | oci
	TargetType     string     `json:"target_type"`   // local_dir | nfs_path | s3_compatible
	TargetPath     string     `json:"target_path"`
	S3Bucket       string     `json:"s3_bucket"`
	S3Prefix       string     `json:"s3_prefix"`
	IntervalHours  int        `json:"interval_hours"`
	RetentionCount int        `json:"retention_count"`
	Encrypt        bool       `json:"encrypt"`
	VerifyRestore  bool       `json:"verify_restore"`
	Enabled        bool       `json:"enabled"`
	LastRunAt      *time.Time `json:"last_run_at,omitempty"`
	LastStatus     string     `json:"last_status"`
	CreatedAt      time.Time  `json:"created_at"`
}

type offHostBackupRun struct {
	ID           string    `json:"id"`
	PolicyID     string    `json:"policy_id"`
	HostID       string    `json:"host_id"`
	Project      string    `json:"project"`
	InstanceName string    `json:"instance_name"`
	WorkloadKind string    `json:"workload_kind"`
	ArtifactPath string    `json:"artifact_path"`
	SHA256       string    `json:"sha256"`
	SizeBytes    int64     `json:"size_bytes"`
	Encrypted    bool      `json:"encrypted"`
	Verified     bool      `json:"verified"`
	Status       string    `json:"status"`
	Message      string    `json:"message"`
	CreatedAt    time.Time `json:"created_at"`
}

func validateOffHostDirPath(p string) error {
	p = strings.TrimSpace(p)
	if p == "" || !filepath.IsAbs(p) {
		return fmt.Errorf("target_path must be an absolute directory path")
	}
	if strings.Contains(p, "..") {
		return fmt.Errorf("target_path must not contain '..'")
	}
	clean := filepath.ToSlash(filepath.Clean(p))
	for _, blocked := range []string{"/etc", "/proc", "/sys", "/dev", "/bin", "/sbin", "/usr", "/boot", "/lib", "/root"} {
		if clean == blocked || strings.HasPrefix(clean, blocked+"/") {
			return fmt.Errorf("target_path %q is inside a protected system directory", p)
		}
	}
	return nil
}

// resolveAndValidateOffHostDir resolves symlinks on the nearest existing ancestor BEFORE
// creating any directory so a symlinked parent (e.g. /data -> /etc) can never cause MkdirAll
// to create directories inside protected system paths.
func resolveAndValidateOffHostDir(rawPath string) (string, error) {
	if err := validateOffHostDirPath(rawPath); err != nil {
		return "", err
	}
	clean := filepath.Clean(strings.TrimSpace(rawPath))
	// Walk upward until we hit an existing path component.
	cur := clean
	var missingParts []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		missingParts = append([]string{filepath.Base(cur)}, missingParts...)
		cur = parent
	}
	resolvedAncestor, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", fmt.Errorf("resolve ancestor symlinks: %w", err)
	}
	candidate := resolvedAncestor
	for _, part := range missingParts {
		candidate = filepath.Join(candidate, part)
	}
	if err := validateOffHostDirPath(candidate); err != nil {
		return "", fmt.Errorf("resolved symlink target rejected: %w", err)
	}
	return candidate, nil
}

func (s *Server) handleGetBackupCenter(w http.ResponseWriter, r *http.Request) {
	policies := []offHostBackupPolicy{}
	pRows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, host_id, project, instance_name, workload_kind, target_type, target_path,
		       s3_bucket, s3_prefix, interval_hours, retention_count, encrypt, verify_restore, enabled,
		       last_run_at, last_status, created_at
		FROM offhost_backup_policies ORDER BY created_at DESC
	`)
	if err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var p offHostBackupPolicy
			var enc, ver, en int
			var lastRun sql.NullTime
			if pRows.Scan(&p.ID, &p.Name, &p.HostID, &p.Project, &p.InstanceName, &p.WorkloadKind, &p.TargetType, &p.TargetPath,
				&p.S3Bucket, &p.S3Prefix, &p.IntervalHours, &p.RetentionCount, &enc, &ver, &en, &lastRun, &p.LastStatus, &p.CreatedAt) == nil {
				p.Encrypt = enc != 0
				p.VerifyRestore = ver != 0
				p.Enabled = en != 0
				if lastRun.Valid {
					t := lastRun.Time
					p.LastRunAt = &t
				}
				policies = append(policies, p)
			}
		}
	}

	runs := []offHostBackupRun{}
	rRows, err := s.db.QueryContext(r.Context(), `
		SELECT id, policy_id, host_id, project, instance_name, workload_kind, artifact_path,
		       sha256, size_bytes, encrypted, verified, status, message, created_at
		FROM offhost_backup_runs ORDER BY created_at DESC LIMIT 100
	`)
	if err == nil {
		defer rRows.Close()
		for rRows.Next() {
			var run offHostBackupRun
			var enc, ver int
			if rRows.Scan(&run.ID, &run.PolicyID, &run.HostID, &run.Project, &run.InstanceName, &run.WorkloadKind, &run.ArtifactPath,
				&run.SHA256, &run.SizeBytes, &enc, &ver, &run.Status, &run.Message, &run.CreatedAt) == nil {
				run.Encrypted = enc != 0
				run.Verified = ver != 0
				runs = append(runs, run)
			}
		}
	}

	vmCount, ctCount, ociCount := 0, 0, 0
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	for _, snap := range snaps {
		for _, inst := range snap.Instances {
			switch {
			case inst.WorkloadKind == incus.WorkloadOCI:
				ociCount++
			case inst.Type == "virtual-machine":
				vmCount++
			default:
				ctCount++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summary": map[string]any{
			"virtual_machines": vmCount,
			"containers":       ctCount,
			"oci_containers":   ociCount,
			"policies":         len(policies),
			"recent_runs":      len(runs),
		},
		"policies": policies,
		"runs":     runs,
	})
}

func (s *Server) handleCreateOffHostBackupPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name           string `json:"name"`
		HostID         string `json:"host_id"`
		Project        string `json:"project"`
		InstanceName   string `json:"instance_name"`
		WorkloadKind   string `json:"workload_kind"`
		TargetType     string `json:"target_type"`
		TargetPath     string `json:"target_path"`
		S3Bucket       string `json:"s3_bucket"`
		S3Prefix       string `json:"s3_prefix"`
		IntervalHours  int    `json:"interval_hours"`
		RetentionCount int    `json:"retention_count"`
		Encrypt        bool   `json:"encrypt"`
		VerifyRestore  bool   `json:"verify_restore"`
		Enabled        *bool  `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	if req.Project == "" {
		req.Project = "default"
	}
	if req.WorkloadKind == "" {
		req.WorkloadKind = "container"
	}
	if req.TargetType == "" {
		req.TargetType = "local_dir"
	}
	if req.Name == "" || req.HostID == "" || req.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "name, host_id, and instance_name are required")
		return
	}
	if req.Encrypt {
		writeError(w, http.StatusBadRequest, "off-host archive encryption is not yet supported on backup center policies; use /backup/export-encrypted for encrypted exports")
		return
	}
	if req.VerifyRestore {
		writeError(w, http.StatusBadRequest, "automated test-restore is managed via Backup Verification Policies (/api/v1/backups/verify/policies)")
		return
	}
	switch req.TargetType {
	case "local_dir", "nfs_path":
		if err := validateOffHostDirPath(req.TargetPath); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	case "s3_compatible":
		if err := outbound.Check(req.TargetPath); err != nil {
			writeError(w, http.StatusBadRequest, "invalid s3_compatible endpoint: "+err.Error())
			return
		}
		if strings.TrimSpace(req.S3Bucket) == "" {
			writeError(w, http.StatusBadRequest, "s3_bucket is required for s3_compatible target")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "target_type must be local_dir, nfs_path, or s3_compatible")
		return
	}
	if req.IntervalHours < 1 {
		req.IntervalHours = 24
	}
	if req.RetentionCount < 1 {
		req.RetentionCount = 7
	}
	enc, ver, en := 0, 0, 1
	if req.Encrypt {
		enc = 1
	}
	if req.VerifyRestore {
		ver = 1
	}
	if req.Enabled != nil && !*req.Enabled {
		en = 0
	}
	id := fmt.Sprintf("bpol-%d", time.Now().UTC().UnixNano())
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO offhost_backup_policies
		(id, name, host_id, project, instance_name, workload_kind, target_type, target_path, s3_bucket, s3_prefix, interval_hours, retention_count, encrypt, verify_restore, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.HostID, req.Project, req.InstanceName, req.WorkloadKind, req.TargetType, strings.TrimSpace(req.TargetPath),
		strings.TrimSpace(req.S3Bucket), strings.TrimSpace(req.S3Prefix), req.IntervalHours, req.RetentionCount, enc, ver, en)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.center.policy.create", "backup_policy", id, "success", map[string]any{
		"instance": req.InstanceName, "target_type": req.TargetType, "retention": req.RetentionCount,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "target_type": req.TargetType})
}

func (s *Server) handleDeleteOffHostBackupPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM offhost_backup_policies WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "backup policy not found")
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.center.policy.delete", "backup_policy", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleRunOffHostBackupPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	code, payload, err := s.executeOffHostBackupPolicy(r.Context(), actor, id)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, code, payload)
}

func (s *Server) executeOffHostBackupPolicy(ctx context.Context, actor *auth.User, policyID string) (int, map[string]any, error) {
	var p offHostBackupPolicy
	var enc, ver, en int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, host_id, project, instance_name, workload_kind, target_type, target_path,
		       s3_bucket, s3_prefix, interval_hours, retention_count, encrypt, verify_restore, enabled
		FROM offhost_backup_policies WHERE id = ?
	`, policyID).Scan(&p.ID, &p.Name, &p.HostID, &p.Project, &p.InstanceName, &p.WorkloadKind, &p.TargetType, &p.TargetPath,
		&p.S3Bucket, &p.S3Prefix, &p.IntervalHours, &p.RetentionCount, &enc, &ver, &en)
	if err == sql.ErrNoRows {
		return http.StatusNotFound, nil, fmt.Errorf("backup policy not found")
	}
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	if p.TargetType == "s3_compatible" {
		return http.StatusNotImplemented, nil, fmt.Errorf("s3_compatible direct SigV4 upload is not configured yet; mount the target via nfs_path or local_dir")
	}
	candidateDir, err := resolveAndValidateOffHostDir(p.TargetPath)
	if err != nil {
		return http.StatusBadRequest, nil, err
	}
	if err := os.MkdirAll(candidateDir, 0o750); err != nil {
		return http.StatusInternalServerError, nil, fmt.Errorf("prepare target directory: %w", err)
	}
	resolvedDir, err := filepath.EvalSymlinks(candidateDir)
	if err != nil {
		return http.StatusBadRequest, nil, fmt.Errorf("resolve target directory symlinks: %w", err)
	}
	if err := validateOffHostDirPath(resolvedDir); err != nil {
		return http.StatusBadRequest, nil, fmt.Errorf("resolved symlink target rejected: %w", err)
	}
	conn, _, err := s.collector.GetConnector(ctx, p.HostID)
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Errorf("host connector: %w", err)
	}
	backupName := fmt.Sprintf("ic-offhost-%d", time.Now().UTC().UnixNano())
	op, err := conn.CreateInstanceBackup(ctx, p.Project, p.InstanceName, backupName, false, true)
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Errorf("create instance backup: %w", err)
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
			return http.StatusBadGateway, nil, fmt.Errorf("wait instance backup: %w", wErr)
		}
	}
	defer func() {
		dCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = conn.DeleteInstanceBackup(dCtx, p.Project, p.InstanceName, backupName)
	}()

	rc, err := conn.DownloadInstanceBackup(ctx, p.Project, p.InstanceName, backupName)
	if err != nil {
		return http.StatusBadGateway, nil, fmt.Errorf("download instance backup: %w", err)
	}
	safeInst := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, p.InstanceName)
	artifactPath := filepath.Join(resolvedDir, fmt.Sprintf("%s-%s.tar.gz", safeInst, time.Now().UTC().Format("20060102T150405.000000000")))
	f, err := os.OpenFile(artifactPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		_ = rc.Close()
		return http.StatusInternalServerError, nil, fmt.Errorf("create archive file: %w", err)
	}
	h := sha256.New()
	sizeBytes, copyErr := io.Copy(io.MultiWriter(f, h), rc)
	_ = rc.Close()
	_ = f.Close()
	if copyErr != nil {
		_ = os.Remove(artifactPath)
		return http.StatusBadGateway, nil, fmt.Errorf("write backup archive: %w", copyErr)
	}
	sumHex := hex.EncodeToString(h.Sum(nil))
	runID := fmt.Sprintf("brun-%d", time.Now().UTC().UnixNano())
	// verified stays 0 because only the SHA-256 checksum was recorded, not a full test-restore.
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO offhost_backup_runs
		(id, policy_id, host_id, project, instance_name, workload_kind, artifact_path, sha256, size_bytes, encrypted, verified, status, message)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 'success', 'archived with SHA-256 checksum (no test-restore run)')
	`, runID, p.ID, p.HostID, p.Project, p.InstanceName, p.WorkloadKind, artifactPath, sumHex, sizeBytes)
	_, _ = s.db.ExecContext(ctx, `UPDATE offhost_backup_policies SET last_run_at = CURRENT_TIMESTAMP, last_status = 'success' WHERE id = ?`, p.ID)

	// Enforce retention_count: prune oldest completed archives on disk for this policy.
	pruned := []string{}
	if p.RetentionCount > 0 {
		oldRows, qErr := s.db.QueryContext(ctx, `
			SELECT id, artifact_path FROM offhost_backup_runs
			WHERE policy_id = ? AND status = 'success'
			ORDER BY created_at DESC, id DESC
		`, p.ID)
		if qErr == nil {
			idx := 0
			type oldRec struct{ id, path string }
			var toPrune []oldRec
			for oldRows.Next() {
				var oid, opath string
				if oldRows.Scan(&oid, &opath) == nil {
					idx++
					if idx > p.RetentionCount {
						toPrune = append(toPrune, oldRec{id: oid, path: opath})
					}
				}
			}
			_ = oldRows.Close()
			for _, rec := range toPrune {
				if rec.path != "" {
					_ = os.Remove(rec.path)
				}
				_, _ = s.db.ExecContext(ctx, `UPDATE offhost_backup_runs SET status = 'pruned', message = 'pruned by retention policy' WHERE id = ?`, rec.id)
				pruned = append(pruned, rec.id)
			}
		}
	}

	s.authSvc.RecordAudit(ctx, actor, "backup.center.run", "backup_policy", p.ID, "success", map[string]any{
		"run_id": runID, "size_bytes": sizeBytes, "sha256": sumHex, "pruned": len(pruned),
	})
	return http.StatusOK, map[string]any{
		"run_id":        runID,
		"policy_id":     p.ID,
		"artifact_path": artifactPath,
		"sha256":        sumHex,
		"size_bytes":    sizeBytes,
		"pruned":        pruned,
		"status":        "success",
	}, nil
}

// handleRestoreOffHostBackupAsCopy verifies the archived file's SHA-256 checksum on disk (fail-closed)
// and imports it into Incus as a new copy using Incus 7.8 X-Incus-copy: true.
func (s *Server) handleRestoreOffHostBackupAsCopy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	runID := r.PathValue("id")
	var req struct {
		TargetHostID  string `json:"target_host_id"`
		TargetProject string `json:"target_project"`
		TargetName    string `json:"target_name"`
		TargetPool    string `json:"target_pool"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	var run offHostBackupRun
	err := s.db.QueryRowContext(r.Context(), `
		SELECT id, policy_id, host_id, project, instance_name, artifact_path, sha256, status
		FROM offhost_backup_runs WHERE id = ?
	`, runID).Scan(&run.ID, &run.PolicyID, &run.HostID, &run.Project, &run.InstanceName, &run.ArtifactPath, &run.SHA256, &run.Status)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "backup run not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if run.Status != "success" || run.ArtifactPath == "" {
		writeError(w, http.StatusConflict, "backup artifact is no longer available (status: "+run.Status+")")
		return
	}
	// Verify SHA-256 on disk BEFORE streaming to Incus (fail-closed against corruption/tampering).
	fCheck, err := os.Open(run.ArtifactPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "backup archive missing on disk: "+err.Error())
		return
	}
	h := sha256.New()
	_, hashErr := io.Copy(h, fCheck)
	_ = fCheck.Close()
	if hashErr != nil {
		writeError(w, http.StatusInternalServerError, "checksum verification failed: "+hashErr.Error())
		return
	}
	actualSum := hex.EncodeToString(h.Sum(nil))
	if run.SHA256 != "" && actualSum != run.SHA256 {
		writeError(w, http.StatusConflict, fmt.Sprintf("archive SHA-256 mismatch (expected %s, got %s); restore aborted", run.SHA256, actualSum))
		return
	}

	targetHost := strings.TrimSpace(req.TargetHostID)
	if targetHost == "" {
		targetHost = run.HostID
	}
	targetProject := strings.TrimSpace(req.TargetProject)
	if targetProject == "" {
		targetProject = run.Project
	}
	targetName := strings.TrimSpace(req.TargetName)
	if targetName == "" {
		targetName = run.InstanceName + "-restore"
	}
	hc := s.getHTTPConnector(w, r, targetHost)
	if hc == nil {
		return
	}
	fStream, err := os.Open(run.ArtifactPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "open backup archive: "+err.Error())
		return
	}
	defer fStream.Close()
	op, err := hc.ImportInstanceBackupStreamWithOptions(r.Context(), targetProject, targetName, strings.TrimSpace(req.TargetPool), true, fStream)
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), actor, "backup.center.restore_copy", "backup_run", runID, "failed", map[string]any{"target": targetName, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "restore-as-copy failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			s.authSvc.RecordAudit(r.Context(), actor, "backup.center.restore_copy", "backup_run", runID, "failed", map[string]any{"target": targetName, "error": wErr.Error()})
			writeError(w, http.StatusBadGateway, "restore-as-copy operation failed: "+wErr.Error())
			return
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.center.restore_copy", "backup_run", runID, "success", map[string]any{
		"target_host": targetHost, "target_project": targetProject, "target_name": targetName, "sha256": actualSum,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":         "restored_as_copy",
		"run_id":         runID,
		"target_host_id": targetHost,
		"target_project": targetProject,
		"target_name":    targetName,
		"sha256":         actualSum,
	})
}
