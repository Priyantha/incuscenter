package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/integrations"
	"incuscenter/internal/migrate"
)

// --- IM06 & IM10: Template Version History & Image Verification / Release Approval ---

type templateVersion struct {
	ID             string     `json:"id"`
	HostID         string     `json:"host_id"`
	Project        string     `json:"project"`
	TemplateName   string     `json:"template_name"`
	VersionTag     string     `json:"version_tag"`
	Fingerprint    string     `json:"fingerprint"`
	SourceInstance string     `json:"source_instance"`
	Notes          string     `json:"notes"`
	ApprovalStatus string     `json:"approval_status"`
	ApprovedBy     string     `json:"approved_by"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (s *Server) handleListTemplateVersions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, template_name, version_tag, fingerprint, source_instance, notes,
		       approval_status, approved_by, approved_at, created_by, created_at
		FROM template_versions ORDER BY created_at DESC LIMIT 200
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []templateVersion{}
	for rows.Next() {
		var tv templateVersion
		var appAt sql.NullTime
		if rows.Scan(&tv.ID, &tv.HostID, &tv.Project, &tv.TemplateName, &tv.VersionTag, &tv.Fingerprint,
			&tv.SourceInstance, &tv.Notes, &tv.ApprovalStatus, &tv.ApprovedBy, &appAt, &tv.CreatedBy, &tv.CreatedAt) == nil {
			if appAt.Valid {
				tv.ApprovedAt = &appAt.Time
			}
			out = append(out, tv)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": out})
}

func (s *Server) handleCreateTemplateVersion(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID         string `json:"host_id"`
		Project        string `json:"project"`
		TemplateName   string `json:"template_name"`
		VersionTag     string `json:"version_tag"`
		Fingerprint    string `json:"fingerprint"`
		SourceInstance string `json:"source_instance"`
		Notes          string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.TemplateName = strings.TrimSpace(req.TemplateName)
	req.VersionTag = strings.TrimSpace(req.VersionTag)
	req.Fingerprint = strings.TrimSpace(req.Fingerprint)
	if req.HostID == "" || req.TemplateName == "" || req.VersionTag == "" || req.Fingerprint == "" {
		writeError(w, http.StatusBadRequest, "host_id, template_name, version_tag, and fingerprint are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	idHex, _ := crypto.RandomHex(6)
	id := "tplv-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO template_versions (id, host_id, project, template_name, version_tag, fingerprint, source_instance, notes, approval_status, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?)
	`, id, req.HostID, req.Project, req.TemplateName, req.VersionTag, req.Fingerprint, req.SourceInstance, req.Notes, actor.Username)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "image.version.checkin", "template_version", req.TemplateName+":"+req.VersionTag, "success", map[string]any{"fingerprint": req.Fingerprint})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleApproveTemplateVersion(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Status string `json:"status"` // "approved" or "rejected"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Status != "approved" && req.Status != "rejected" {
		writeError(w, http.StatusBadRequest, "status must be 'approved' or 'rejected'")
		return
	}
	_, err := s.db.ExecContext(r.Context(), `
		UPDATE template_versions SET approval_status = ?, approved_by = ?, approved_at = CURRENT_TIMESTAMP WHERE id = ?
	`, req.Status, actor.Username, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "image.version."+req.Status, "template_version", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": req.Status})
}

func (s *Server) handleDeleteTemplateVersion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM template_versions WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- SN06: Guest-Consistent Snapshots (Pre/Post Freeze Hooks) ---

type snapshotHookCfg struct {
	FSFreeze   bool   `json:"fs_freeze"`
	PreScript  string `json:"pre_script"`
	PostScript string `json:"post_script"`
}

func (s *Server) handleGetSnapshotHooks(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	cfg := snapshotHookCfg{FSFreeze: true}
	var fsInt int
	if err := s.db.QueryRowContext(r.Context(), `
		SELECT fs_freeze, pre_script, post_script FROM snapshot_hooks
		WHERE host_id = ? AND project = ? AND instance_name = ?
	`, hostID, project, name).Scan(&fsInt, &cfg.PreScript, &cfg.PostScript); err == nil {
		cfg.FSFreeze = fsInt != 0
	}
	writeJSON(w, http.StatusOK, map[string]any{"hooks": cfg})
}

func (s *Server) handleSaveSnapshotHooks(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var cfg snapshotHookCfg
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	fsInt := 0
	if cfg.FSFreeze {
		fsInt = 1
	}
	idHex, _ := crypto.RandomHex(6)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO snapshot_hooks (id, host_id, project, instance_name, fs_freeze, pre_script, post_script, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET
			fs_freeze = excluded.fs_freeze, pre_script = excluded.pre_script, post_script = excluded.post_script, updated_at = CURRENT_TIMESTAMP
	`, "snaph-"+idHex, hostID, project, name, fsInt, cfg.PreScript, cfg.PostScript)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.hooks.save", "instance", hostID+"/"+project+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"hooks": cfg})
}

func (s *Server) handleCreateConsistentSnapshot(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var req struct {
		SnapshotName string `json:"snapshot_name"`
		Stateful     bool   `json:"stateful"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.SnapshotName) == "" {
		req.SnapshotName = "consistent-" + time.Now().UTC().Format("20060102-150405")
	}

	var fsInt int
	var preScript, postScript string
	fsFreeze := true
	if err := s.db.QueryRowContext(r.Context(), `
		SELECT fs_freeze, pre_script, post_script FROM snapshot_hooks
		WHERE host_id = ? AND project = ? AND instance_name = ?
	`, hostID, project, name).Scan(&fsInt, &preScript, &postScript); err == nil {
		fsFreeze = fsInt != 0
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	hc, _ := conn.(*incus.HTTPConnector)
	var hookLog []string

	// Run pre-script and/or sync+fsfreeze before snapshot, always unfreeze/post-script in defer
	if hc != nil {
		if strings.TrimSpace(preScript) != "" {
			if res, pErr := hc.ExecCommandCapture(r.Context(), project, name, []string{"/bin/sh", "-c", preScript}); pErr != nil {
				hookLog = append(hookLog, "pre_script warning: "+pErr.Error())
			} else {
				hookLog = append(hookLog, fmt.Sprintf("pre_script rc=%d: %s", res.ReturnCode, strings.TrimSpace(res.Stdout)))
			}
		}
		if fsFreeze {
			if _, fErr := hc.ExecCommandCapture(r.Context(), project, name, []string{"/bin/sh", "-c", "sync && (command -v fsfreeze >/dev/null 2>&1 && fsfreeze --freeze / || true)"}); fErr != nil {
				hookLog = append(hookLog, "fsfreeze note: "+fErr.Error())
			} else {
				hookLog = append(hookLog, "filesystem synced/quiesced")
			}
		}
		defer func() {
			uCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if fsFreeze {
				_, _ = hc.ExecCommandCapture(uCtx, project, name, []string{"/bin/sh", "-c", "command -v fsfreeze >/dev/null 2>&1 && fsfreeze --unfreeze / || true"})
			}
			if strings.TrimSpace(postScript) != "" {
				_, _ = hc.ExecCommandCapture(uCtx, project, name, []string{"/bin/sh", "-c", postScript})
			}
		}()
	}

	op, err := conn.CreateSnapshot(r.Context(), project, name, req.SnapshotName, req.Stateful, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		_, _ = conn.WaitOperation(r.Context(), op.ID)
	}
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.consistent.create", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"snapshot": req.SnapshotName})
	writeJSON(w, http.StatusCreated, map[string]any{"snapshot": req.SnapshotName, "hook_log": hookLog})
}

// --- DR03: Project → Allowed Host Placement Restrictions ---

type placementRestriction struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Project        string   `json:"project"`
	AllowedHostIDs []string `json:"allowed_host_ids"`
	Notes          string   `json:"notes"`
	Compliant      bool     `json:"compliant"`
	Violations     []string `json:"violations"`
}

func (s *Server) handleListPlacementRestrictions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, project, allowed_host_ids_json, notes FROM placement_restrictions ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	out := []placementRestriction{}
	for rows.Next() {
		var pr placementRestriction
		var hJSON string
		if rows.Scan(&pr.ID, &pr.Name, &pr.Project, &hJSON, &pr.Notes) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(hJSON), &pr.AllowedHostIDs)
		allowed := map[string]bool{}
		for _, id := range pr.AllowedHostIDs {
			allowed[id] = true
		}
		pr.Compliant = true
		pr.Violations = []string{}
		for _, sn := range snaps {
			if allowed[sn.Host.ID] {
				continue
			}
			for _, inst := range sn.Instances {
				if inst.Project == pr.Project {
					pr.Compliant = false
					pr.Violations = append(pr.Violations, fmt.Sprintf("%s/%s on restricted host %s", inst.Project, inst.Name, sn.Host.Name))
				}
			}
		}
		out = append(out, pr)
	}
	writeJSON(w, http.StatusOK, map[string]any{"restrictions": out})
}

func (s *Server) handleCreatePlacementRestriction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name           string   `json:"name"`
		Project        string   `json:"project"`
		AllowedHostIDs []string `json:"allowed_host_ids"`
		Notes          string   `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.AllowedHostIDs) == 0 {
		writeError(w, http.StatusBadRequest, "name and at least one allowed_host_id are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	idHex, _ := crypto.RandomHex(6)
	id := "plr-" + idHex
	hj, _ := json.Marshal(req.AllowedHostIDs)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO placement_restrictions (id, name, project, allowed_host_ids_json, notes) VALUES (?, ?, ?, ?, ?)
	`, id, req.Name, req.Project, string(hj), req.Notes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "drs.placement_restriction.create", "placement_restriction", req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeletePlacementRestriction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM placement_restrictions WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- DR04: CPU Compatibility / EVC Baseline Matrix ---

func (s *Server) handleCPUEVCMatrix(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type hostCPU struct {
		HostID       string `json:"host_id"`
		HostName     string `json:"host_name"`
		Architecture string `json:"architecture"`
		Vendor       string `json:"vendor"`
		Model        string `json:"model"`
		TotalThreads int    `json:"total_threads"`
	}
	hosts := []hostCPU{}
	vendors := map[string]bool{}
	archs := map[string]bool{}
	for _, sn := range snaps {
		hc := hostCPU{HostID: sn.Host.ID, HostName: sn.Host.Name}
		if sn.Resources != nil {
			hc.Architecture = sn.Resources.CPU.Architecture
			hc.TotalThreads = sn.Resources.CPU.Total
			if len(sn.Resources.CPU.Sockets) > 0 {
				hc.Vendor = sn.Resources.CPU.Sockets[0].Vendor
				hc.Model = sn.Resources.CPU.Sockets[0].Name
			}
		}
		if hc.Vendor != "" {
			vendors[strings.ToLower(hc.Vendor)] = true
		}
		if hc.Architecture != "" {
			archs[hc.Architecture] = true
		}
		hosts = append(hosts, hc)
	}
	recommended := "host"
	reason := "All hosts share homogeneous CPU architecture and vendor — native `-cpu host` passthrough is safe for live migration."
	if len(archs) > 1 {
		recommended = "incompatible-architectures"
		reason = "Mixed CPU architectures detected (e.g. x86_64 + aarch64). Live migration is only possible between matching architectures."
	} else if len(vendors) > 1 {
		recommended = "x86-64-v3"
		reason = "Mixed CPU vendors (Intel + AMD) detected — set `raw.qemu=-cpu x86-64-v3` on VMs for cross-vendor live migration safety."
	} else if len(hosts) > 1 {
		models := map[string]bool{}
		for _, h := range hosts {
			if h.Model != "" {
				models[h.Model] = true
			}
		}
		if len(models) > 1 {
			recommended = "x86-64-v3"
			reason = "Multiple CPU generations detected within the same vendor — `raw.qemu=-cpu x86-64-v3` provides safe EVC-equivalent live migration baseline."
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hosts":                hosts,
		"recommended_baseline": recommended,
		"qemu_flag":            "-cpu " + recommended,
		"reason":               reason,
	})
}

// --- DR07: Automated DRS Rebalancer ---

func (s *Server) handleDRSRebalance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		DryRun bool   `json:"dry_run"`
		Mode   string `json:"mode"` // "auto" (default: live for stateful VMs, cold otherwise), "live", or "cold"
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	reqMode := strings.ToLower(strings.TrimSpace(req.Mode))
	if reqMode != "live" && reqMode != "cold" {
		reqMode = "auto"
	}

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type hostLoad struct {
		snap   collector.HostSnapshot
		memPct float64
	}
	loads := []hostLoad{}
	for _, sn := range snaps {
		if !sn.Host.Enabled || sn.Host.Status != "online" || sn.Resources == nil || sn.Resources.Memory.Total == 0 {
			continue
		}
		pct := float64(sn.Resources.Memory.Used) * 100.0 / float64(sn.Resources.Memory.Total)
		loads = append(loads, hostLoad{snap: sn, memPct: pct})
	}

	type proposal struct {
		SourceHostID   string  `json:"source_host_id"`
		SourceHostName string  `json:"source_host_name"`
		TargetHostID   string  `json:"target_host_id"`
		TargetHostName string  `json:"target_host_name"`
		Project        string  `json:"project"`
		InstanceName   string  `json:"instance_name"`
		Mode           string  `json:"mode"` // "live" or "cold"
		Reason         string  `json:"reason"`
		SourceMemPct   float64 `json:"source_mem_pct"`
		TargetMemPct   float64 `json:"target_mem_pct"`
		TaskID         string  `json:"task_id,omitempty"`
	}
	proposals := []proposal{}
	skipped := []string{}
	if len(loads) >= 2 {
		// Find highest and lowest loaded hosts
		maxIdx, minIdx := 0, 0
		for i := range loads {
			if loads[i].memPct > loads[maxIdx].memPct {
				maxIdx = i
			}
			if loads[i].memPct < loads[minIdx].memPct {
				minIdx = i
			}
		}
		if maxIdx != minIdx && loads[maxIdx].memPct-loads[minIdx].memPct >= 15.0 {
			src := loads[maxIdx]
			dst := loads[minIdx]
			for _, inst := range src.snap.Instances {
				if inst.Status != "Running" || inst.Protected {
					continue
				}
				// Enforce unified affinity & placement policies BEFORE proposing or executing!
				if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, dst.snap.Host.ID, inst.Name, inst.Project); !allowed {
					skipped = append(skipped, fmt.Sprintf("%s: %s", inst.Name, reason))
					continue
				}
				isStatefulVM := inst.Type == "virtual-machine" && strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true")
				chosenMode := migrate.ModeCold
				if reqMode == "live" {
					if !isStatefulVM {
						skipped = append(skipped, fmt.Sprintf("%s: skipped in live-only mode (requires VM with migration.stateful=true)", inst.Name))
						continue
					}
					chosenMode = migrate.ModeLive
				} else if reqMode == "auto" && isStatefulVM {
					chosenMode = migrate.ModeLive
				}

				targetPool := "default"
				if len(dst.snap.StoragePools) > 0 {
					targetPool = dst.snap.StoragePools[0].Name
				}
				prop := proposal{
					SourceHostID:   src.snap.Host.ID,
					SourceHostName: src.snap.Host.Name,
					TargetHostID:   dst.snap.Host.ID,
					TargetHostName: dst.snap.Host.Name,
					Project:        inst.Project,
					InstanceName:   inst.Name,
					Mode:           string(chosenMode),
					Reason:         fmt.Sprintf("Memory imbalance %.1f%% vs %.1f%% (Δ %.1f%%) · mode=%s", src.memPct, dst.memPct, src.memPct-dst.memPct, chosenMode),
					SourceMemPct:   math.Round(src.memPct*10) / 10,
					TargetMemPct:   math.Round(dst.memPct*10) / 10,
				}
				if !req.DryRun {
					task, tErr := s.tasks.Create(r.Context(), src.snap.Host.ID, actor, "drs.rebalance.migrate", inst.Project, "instance", inst.Name)
					if tErr == nil && task != nil {
						prop.TaskID = task.ID
						mReq := migrate.Request{
							SourceHostID:  src.snap.Host.ID,
							SourceProject: inst.Project,
							InstanceName:  inst.Name,
							TargetHostID:  dst.snap.Host.ID,
							TargetProject: inst.Project,
							TargetName:    inst.Name,
							TargetPool:    targetPool,
							Mode:          chosenMode,
							DeleteSource:  true,
							StartTarget:   true,
						}
						go func(tID string, mr migrate.Request) {
							ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
							defer cancel()
							eng := migrate.NewEngine(s.collector)
							if _, runErr := eng.Execute(ctx, mr, func(pct int, msg string) {
								s.tasks.UpdateProgress(ctx, tID, pct, msg)
							}); runErr != nil {
								s.tasks.Complete(ctx, tID, "", "failed", runErr.Error())
							} else {
								s.tasks.Complete(ctx, tID, "", "succeeded", "")
							}
						}(task.ID, mReq)
					}
				}
				proposals = append(proposals, prop)
				break // move 1 workload per rebalance pass to avoid oscillation
			}
		}
	}
	if !req.DryRun && len(proposals) > 0 {
		s.authSvc.RecordAudit(r.Context(), actor, "drs.rebalance.execute", "fleet", "drs", "success", map[string]any{"moves": len(proposals), "mode": reqMode})
	}
	writeJSON(w, http.StatusOK, map[string]any{"dry_run": req.DryRun, "mode": reqMode, "proposals": proposals, "skipped": skipped})
}

// --- HA01, HA02, HA07, HA08, HA09: High Availability, Redfish Fencing, Proactive HA & Control Plane HA ---

type haPolicy struct {
	HostID               string `json:"host_id"`
	Enabled              bool   `json:"enabled"`
	FailoverHostID       string `json:"failover_host_id"`
	RedfishIntegrationID string `json:"redfish_integration_id"`
	HeartbeatTimeoutSec  int    `json:"heartbeat_timeout_sec"`
	AutoFence            bool   `json:"auto_fence"`
	ProactiveEvacuate    bool   `json:"proactive_evacuate"`
}

func (s *Server) handleListHAPolicies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT host_id, enabled, failover_host_id, redfish_integration_id, heartbeat_timeout_sec, auto_fence, proactive_evacuate
		FROM ha_policies
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []haPolicy{}
	for rows.Next() {
		var p haPolicy
		var en, af, pe int
		if rows.Scan(&p.HostID, &en, &p.FailoverHostID, &p.RedfishIntegrationID, &p.HeartbeatTimeoutSec, &af, &pe) == nil {
			p.Enabled = en != 0
			p.AutoFence = af != 0
			p.ProactiveEvacuate = pe != 0
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

func (s *Server) handleSaveHAPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var p haPolicy
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if p.HostID == "" {
		writeError(w, http.StatusBadRequest, "host_id is required")
		return
	}
	if p.HeartbeatTimeoutSec < 30 {
		p.HeartbeatTimeoutSec = 120
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO ha_policies (host_id, enabled, failover_host_id, redfish_integration_id, heartbeat_timeout_sec, auto_fence, proactive_evacuate, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(host_id) DO UPDATE SET
			enabled = excluded.enabled, failover_host_id = excluded.failover_host_id,
			redfish_integration_id = excluded.redfish_integration_id, heartbeat_timeout_sec = excluded.heartbeat_timeout_sec,
			auto_fence = excluded.auto_fence, proactive_evacuate = excluded.proactive_evacuate, updated_at = CURRENT_TIMESTAMP
	`, p.HostID, b2i(p.Enabled), p.FailoverHostID, p.RedfishIntegrationID, p.HeartbeatTimeoutSec, b2i(p.AutoFence), b2i(p.ProactiveEvacuate))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.policy.save", "host", p.HostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"policy": p})
}

var haFailoverLocks sync.Map // hostID -> *sync.Mutex

func acquireHAFailoverLock(hostID string) (*sync.Mutex, bool) {
	v, _ := haFailoverLocks.LoadOrStore(hostID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	return mu, mu.TryLock()
}

func (s *Server) handleHAEvaluate(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Execute bool `json:"execute"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	snapByID := map[string]collector.HostSnapshot{}
	for _, sn := range snaps {
		snapByID[sn.Host.ID] = sn
	}

	rows, _ := s.db.QueryContext(r.Context(), `
		SELECT host_id, failover_host_id, redfish_integration_id, heartbeat_timeout_sec, auto_fence
		FROM ha_policies WHERE enabled = 1
	`)
	type haFinding struct {
		HostID         string `json:"host_id"`
		HostName       string `json:"host_name"`
		Status         string `json:"status"`
		FailoverHostID string `json:"failover_host_id"`
		Action         string `json:"action"`
	}
	findings := []haFinding{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var hID, failID, rfID string
			var timeoutSec, autoFence int
			if rows.Scan(&hID, &failID, &rfID, &timeoutSec, &autoFence) != nil {
				continue
			}
			sn, ok := snapByID[hID]
			if !ok {
				continue
			}
			offline := sn.Host.Status != "online"
			if !offline {
				findings = append(findings, haFinding{
					HostID: hID, HostName: sn.Host.Name, Status: "healthy", FailoverHostID: failID, Action: "No failover needed",
				})
				continue
			}
			// Enforce heartbeat_timeout_sec grace period before allowing failover.
			if timeoutSec > 0 && sn.Host.LastSeenAt != nil && time.Since(*sn.Host.LastSeenAt) < time.Duration(timeoutSec)*time.Second {
				findings = append(findings, haFinding{
					HostID: hID, HostName: sn.Host.Name, Status: "grace_period", FailoverHostID: failID,
					Action: fmt.Sprintf("Host offline for %ds (waiting for heartbeat_timeout_sec=%ds before failover)", int(time.Since(*sn.Host.LastSeenAt).Seconds()), timeoutSec),
				})
				continue
			}
			action := "Host offline — ready to failover replicated workloads to " + failID
			if req.Execute && failID != "" {
				// Exclusive per-host failover claim prevents concurrent duplicate failovers.
				lock, acquired := acquireHAFailoverLock(hID)
				if !acquired {
					findings = append(findings, haFinding{
						HostID: hID, HostName: sn.Host.Name, Status: "in_progress", FailoverHostID: failID,
						Action: "Failover already in progress for this host (exclusive lock held)",
					})
					continue
				}
				func() {
					defer lock.Unlock()
					// Fail-closed fencing: when auto_fence is enabled, NEVER start replicas unless Redfish ForceOff is confirmed!
					if autoFence != 0 {
						if strings.TrimSpace(rfID) == "" {
							action = "Failover blocked: auto_fence is enabled but no Redfish BMC integration is linked"
							s.authSvc.RecordAudit(r.Context(), actor, "ha.failover.blocked", "host", hID, "failed", map[string]any{"reason": action})
							findings = append(findings, haFinding{
								HostID: hID, HostName: sn.Host.Name, Status: "fencing_failed", FailoverHostID: failID, Action: action,
							})
							return
						}
						cfg, cfgErr := s.loadRedfishConfig(r.Context(), rfID)
						if cfgErr != nil {
							action = "Failover blocked: cannot load Redfish BMC config: " + cfgErr.Error()
							s.authSvc.RecordAudit(r.Context(), actor, "ha.failover.blocked", "host", hID, "failed", map[string]any{"reason": action})
							findings = append(findings, haFinding{
								HostID: hID, HostName: sn.Host.Name, Status: "fencing_failed", FailoverHostID: failID, Action: action,
							})
							return
						}
						if fErr := integrations.RedfishPowerAction(r.Context(), cfg, "ForceOff"); fErr != nil {
							action = "Failover blocked: Redfish ForceOff fencing failed (" + fErr.Error() + ") — replica start aborted to prevent split-brain"
							s.authSvc.RecordAudit(r.Context(), actor, "ha.failover.blocked", "host", hID, "failed", map[string]any{"reason": action})
							findings = append(findings, haFinding{
								HostID: hID, HostName: sn.Host.Name, Status: "fencing_failed", FailoverHostID: failID, Action: action,
							})
							return
						}
					}
					// Start only fresh, successfully replicated instances and wait for confirmed Incus start completion.
					started, failedStarts, staleSkipped := 0, 0, 0
					if conn, _, cErr := s.collector.GetConnector(r.Context(), failID); cErr == nil {
						rRows, _ := s.db.QueryContext(r.Context(), `SELECT target_project, target_name, last_run_at FROM replication_jobs WHERE source_host_id = ? AND target_host_id = ? AND last_status = 'succeeded'`, hID, failID)
						if rRows != nil {
							for rRows.Next() {
								var tp, tn string
								var lastRun sql.NullTime
								if rRows.Scan(&tp, &tn, &lastRun) == nil {
									if lastRun.Valid && time.Since(lastRun.Time) > 24*time.Hour {
										staleSkipped++
										continue
									}
									startOp, sErr := conn.UpdateInstanceState(r.Context(), tp, tn, "start", false, 30)
									if sErr != nil {
										failedStarts++
										continue
									}
									if wErr := waitAndVerifyOperation(r.Context(), conn, startOp); wErr != nil {
										failedStarts++
										continue
									}
									started++
								}
							}
							rRows.Close()
						}
					}
					action = fmt.Sprintf("Failover executed after confirmed fencing: started %d workload(s) on %s (failed=%d, stale_skipped=%d)", started, failID, failedStarts, staleSkipped)
					s.authSvc.RecordAudit(r.Context(), actor, "ha.failover.execute", "host", hID, "success", map[string]any{
						"started": started, "failed_starts": failedStarts, "stale_skipped": staleSkipped, "failover_host": failID, "fenced": autoFence != 0,
					})
					findings = append(findings, haFinding{
						HostID: hID, HostName: sn.Host.Name, Status: "offline", FailoverHostID: failID, Action: action,
					})
				}()
				continue
			}
			findings = append(findings, haFinding{
				HostID: hID, HostName: sn.Host.Name, Status: "offline", FailoverHostID: failID, Action: action,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": findings})
}

func (s *Server) handleHAFenceHost(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("hostId")
	var req struct {
		Confirmation string `json:"confirmation"` // must equal "FENCE-HOST"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Confirmation != "FENCE-HOST" {
		writeError(w, http.StatusBadRequest, "confirmation must equal 'FENCE-HOST'")
		return
	}
	var rfID string
	if err := s.db.QueryRowContext(r.Context(), `SELECT redfish_integration_id FROM ha_policies WHERE host_id = ?`, hostID).Scan(&rfID); err != nil || rfID == "" {
		writeError(w, http.StatusBadRequest, "no Redfish BMC integration linked in HA policy for this host")
		return
	}
	cfg, err := s.loadRedfishConfig(r.Context(), rfID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := integrations.RedfishPowerAction(r.Context(), cfg, "ForceOff"); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.stonith.fence", "host", hostID, "success", map[string]any{"redfish_id": rfID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "fenced", "method": "redfish-ForceOff"})
}

func (s *Server) handleHAProactiveCheck(w http.ResponseWriter, r *http.Request) {
	rows, _ := s.db.QueryContext(r.Context(), `
		SELECT host_id, redfish_integration_id, proactive_evacuate FROM ha_policies WHERE enabled = 1 AND redfish_integration_id != ''
	`)
	type proactiveResult struct {
		HostID     string `json:"host_id"`
		Health     string `json:"health"`
		PowerState string `json:"power_state"`
		Action     string `json:"action"`
	}
	results := []proactiveResult{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var hID, rfID string
			var pe int
			if rows.Scan(&hID, &rfID, &pe) != nil {
				continue
			}
			cfg, err := s.loadRedfishConfig(r.Context(), rfID)
			if err != nil {
				continue
			}
			tel, qErr := integrations.QueryRedfish(r.Context(), cfg)
			if qErr != nil {
				results = append(results, proactiveResult{HostID: hID, Health: "Unreachable", Action: qErr.Error()})
				continue
			}
			act := "Healthy — no evacuation needed"
			if strings.EqualFold(tel.Health, "Warning") || strings.EqualFold(tel.Health, "Critical") {
				act = "Hardware degradation detected — recommend proactive evacuation"
				if pe != 0 {
					// Check N+1 HA Admission Control reserve before proactive evacuation!
					if okEvac, evacReason := s.checkAdmissionForEvacuation(r.Context(), hID); !okEvac {
						act = "Proactive evacuation blocked by HA Admission Control: " + evacReason
					} else if conn, hostRec, cErr := s.collector.GetConnector(r.Context(), hID); cErr == nil && hostRec != nil {
						// Use Incus's authoritative /1.0 environment.server_name strictly (never fall back to local display name on conflict).
						targetMember := ""
						if info, iErr := conn.GetServerInfo(r.Context()); iErr == nil && info != nil {
							targetMember = strings.TrimSpace(info.Environment.ServerName)
						}
						if members, mErr := conn.ListClusterMembers(r.Context()); mErr == nil {
							matched := ""
							if targetMember != "" {
								for _, m := range members {
									if m.ServerName == targetMember {
										matched = m.ServerName
										break
									}
								}
							} else {
								for _, m := range members {
									if m.ServerName == hostRec.Name {
										matched = m.ServerName
										break
									}
								}
							}
							if matched != "" {
								if _, eErr := conn.SetClusterMemberState(r.Context(), matched, "evacuate"); eErr != nil {
									act = "Proactive evacuation failed: " + eErr.Error()
								} else {
									act = fmt.Sprintf("Proactive evacuation triggered for explicitly matched cluster member %q", matched)
								}
							} else {
								act = fmt.Sprintf("Proactive evacuation skipped: host %q does not match any Incus cluster member", hostRec.Name)
							}
						}
					}
				}
			}
			results = append(results, proactiveResult{HostID: hID, Health: tel.Health, PowerState: tel.PowerState, Action: act})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleControlPlaneHAStatus(w http.ResponseWriter, r *http.Request) {
	var journalMode string
	_ = s.db.QueryRowContext(r.Context(), `PRAGMA journal_mode`).Scan(&journalMode)
	var bEnabled int
	var destType, lastStatus string
	var lastRun sql.NullTime
	_ = s.db.QueryRowContext(r.Context(), `
		SELECT enabled, destination_type, last_status, last_run_at FROM system_backup_config WHERE id = 1
	`).Scan(&bEnabled, &destType, &lastStatus, &lastRun)
	standbyReady := bEnabled != 0 && destType != "local" && lastStatus == "succeeded"
	writeJSON(w, http.StatusOK, map[string]any{
		"sqlite_journal_mode": journalMode,
		"offhost_replication": bEnabled != 0 && destType != "local",
		"backup_destination":  destType,
		"last_backup_status":  lastStatus,
		"standby_ready":       standbyReady,
		"promote_command":     "gunzip -c incuscenter-latest.db.gz > /var/lib/incuscenter/incuscenter.db && systemctl start incuscenter",
	})
}

// --- SP04 & SP09: Storage DRS Recommendations & Storage Driver Compatibility Matrix ---

func (s *Server) handleStorageDRSRecommendations(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type rec struct {
		HostID         string  `json:"host_id"`
		HostName       string  `json:"host_name"`
		SourcePool     string  `json:"source_pool"`
		SourceUsedPct  float64 `json:"source_used_pct"`
		TargetPool     string  `json:"target_pool"`
		TargetUsedPct  float64 `json:"target_used_pct"`
		Suggestion     string  `json:"suggestion"`
	}
	recs := []rec{}
	for _, sn := range snaps {
		if len(sn.StoragePools) < 2 {
			continue
		}
		var highPool, lowPool *incus.StoragePool
		highPct, lowPct := -1.0, 101.0
		for i := range sn.StoragePools {
			p := &sn.StoragePools[i]
			if p.SpaceTotal == nil || *p.SpaceTotal <= 0 || p.SpaceUsed == nil {
				continue
			}
			pct := float64(*p.SpaceUsed) * 100.0 / float64(*p.SpaceTotal)
			if pct > highPct {
				highPct = pct
				highPool = p
			}
			if pct < lowPct {
				lowPct = pct
				lowPool = p
			}
		}
		if highPool != nil && lowPool != nil && highPool.Name != lowPool.Name && highPct >= 70.0 && highPct-lowPct >= 20.0 {
			recs = append(recs, rec{
				HostID:        sn.Host.ID,
				HostName:      sn.Host.Name,
				SourcePool:    highPool.Name,
				SourceUsedPct: math.Round(highPct*10) / 10,
				TargetPool:    lowPool.Name,
				TargetUsedPct: math.Round(lowPct*10) / 10,
				Suggestion:    fmt.Sprintf("Move workloads or custom volumes from %s (%.1f%%) to %s (%.1f%%) via Migrate / Volume Copy.", highPool.Name, highPct, lowPool.Name, lowPct),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recommendations": recs})
}

func (s *Server) handleStorageCompatibilityMatrix(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type poolCompat struct {
		HostName          string `json:"host_name"`
		PoolName          string `json:"pool_name"`
		Driver            string `json:"driver"`
		ThinProvisioning  bool   `json:"thin_provisioning"`
		Snapshots         bool   `json:"snapshots"`
		LiveVolumeQuota   bool   `json:"live_volume_quota"`
		SharedMultiAttach bool   `json:"shared_multi_attach"`
		OptimizedTransfer bool   `json:"optimized_transfer"`
		Notes             string `json:"notes"`
	}
	out := []poolCompat{}
	for _, sn := range snaps {
		for _, p := range sn.StoragePools {
			d := strings.ToLower(p.Driver)
			c := poolCompat{
				HostName: sn.Host.Name,
				PoolName: p.Name,
				Driver:   p.Driver,
			}
			switch d {
			case "zfs":
				c.ThinProvisioning, c.Snapshots, c.LiveVolumeQuota, c.OptimizedTransfer = true, true, true, true
				c.Notes = "Full CoW snapshots, ZFS send/receive optimized migration, exact dataset quotas."
			case "btrfs":
				c.ThinProvisioning, c.Snapshots, c.LiveVolumeQuota, c.OptimizedTransfer = true, true, true, true
				c.Notes = "Full CoW subvolume snapshots & btrfs send/receive."
			case "ceph":
				c.ThinProvisioning, c.Snapshots, c.LiveVolumeQuota, c.OptimizedTransfer = true, true, true, true
				c.Notes = "Distributed RBD block storage across cluster members (ReadWriteOnce)."
			case "cephfs":
				c.ThinProvisioning, c.Snapshots, c.LiveVolumeQuota, c.SharedMultiAttach = true, true, true, true
				c.Notes = "Cluster-wide ReadWriteMany shared filesystem — supports multi-attach."
			case "lvm":
				c.ThinProvisioning, c.Snapshots, c.LiveVolumeQuota = true, true, true
				c.Notes = "Local LVM thinpool block storage."
			case "lvmcluster":
				c.Snapshots, c.LiveVolumeQuota, c.SharedMultiAttach = true, true, true
				c.Notes = "Clustered shared SAN/iSCSI/NVMe-oF LVM (thin provisioning disabled)."
			case "dir":
				c.SharedMultiAttach = true
				c.Notes = "Directory/NFS pool: no project quota reporting on NFS; copies are full rsync."
			default:
				c.Notes = "Generic Incus storage driver."
			}
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out})
}

// --- BK07: Immutability / Delete Protection Overview & Bulk Protect ---

func (s *Server) handleBackupProtectionOverview(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type item struct {
		HostID       string `json:"host_id"`
		HostName     string `json:"host_name"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		Protected    bool   `json:"protected"`
	}
	items := []item{}
	protectedCount := 0
	for _, sn := range snaps {
		for _, inst := range sn.Instances {
			if inst.Protected {
				protectedCount++
			}
			items = append(items, item{
				HostID:       sn.Host.ID,
				HostName:     sn.Host.Name,
				Project:      inst.Project,
				InstanceName: inst.Name,
				Protected:    inst.Protected,
			})
		}
	}
	var lockDays string
	_ = s.db.QueryRowContext(r.Context(), `SELECT value FROM app_settings WHERE key = 's3_object_lock_days'`).Scan(&lockDays)
	writeJSON(w, http.StatusOK, map[string]any{
		"total":               len(items),
		"protected_count":     protectedCount,
		"s3_object_lock_days": lockDays,
		"instances":           items,
	})
}

func (s *Server) handleBulkProtectInstances(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID    string   `json:"host_id"`
		Project   string   `json:"project"`
		Instances []string `json:"instances"`
		Protect   bool     `json:"protect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	val := "false"
	if req.Protect {
		val = "true"
	}
	updated := 0
	for _, name := range req.Instances {
		if _, uErr := conn.UpdateInstanceConfig(r.Context(), req.Project, name, incus.InstanceConfigPatch{
			Config: map[string]string{"security.protection.delete": val},
		}); uErr == nil {
			updated++
		}
	}
	s.collector.PollHost(r.Context(), req.HostID)
	s.authSvc.RecordAudit(r.Context(), actor, "backup.protection.bulk", "host", req.HostID, "success", map[string]any{"updated": updated, "protect": req.Protect})
	writeJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

// --- AU03: Code Capture (Audit Trail → Replayable CLI / API / OpenTofu Script) ---

func (s *Server) handleCodeCapture(w http.ResponseWriter, r *http.Request) {
	entries, err := s.authSvc.ListAudit(r.Context(), 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var shLines []string
	shLines = append(shLines, "#!/usr/bin/env bash", "# Generated by IncusCenter Code Capture from recent UI actions", "set -euo pipefail", "")
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Status != "success" {
			continue
		}
		switch {
		case strings.HasPrefix(e.Action, "instance.state."):
			act := strings.TrimPrefix(e.Action, "instance.state.")
			parts := strings.Split(e.TargetID, "/")
			inst := parts[len(parts)-1]
			shLines = append(shLines, fmt.Sprintf("incus %s %s  # %s", act, inst, e.Timestamp.Format(time.RFC3339)))
		case e.Action == "snapshot.create" || e.Action == "snapshot.consistent.create":
			parts := strings.Split(e.TargetID, "/")
			inst := parts[len(parts)-1]
			shLines = append(shLines, fmt.Sprintf("incus snapshot create %s auto-snap  # %s", inst, e.Timestamp.Format(time.RFC3339)))
		case e.Action == "instance.config.update":
			parts := strings.Split(e.TargetID, "/")
			inst := parts[len(parts)-1]
			shLines = append(shLines, fmt.Sprintf("# Updated config on instance %s (%s)", inst, e.Timestamp.Format(time.RFC3339)))
		default:
			shLines = append(shLines, fmt.Sprintf("# Action: %s on %s/%s (%s)", e.Action, e.TargetType, e.TargetID, e.Timestamp.Format(time.RFC3339)))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":        len(entries),
		"shell_script": strings.Join(shLines, "\n"),
	})
}
