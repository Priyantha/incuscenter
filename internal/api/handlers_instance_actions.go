package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
	"incuscenter/internal/sysbackup"
)

// handleRenameInstance renames an Incus instance after checking name validity (VM08).
func (s *Server) handleRenameInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	oldName := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var req struct {
		NewName string `json:"new_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.NewName = strings.TrimSpace(req.NewName)
	if req.NewName == "" || req.NewName == oldName {
		writeError(w, http.StatusBadRequest, "a different new_name is required")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "instance.rename", project, "instance", oldName+" → "+req.NewName)
	op, err := conn.RenameInstance(r.Context(), project, oldName, req.NewName)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil && op.ID != "" {
		opID = op.ID
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, opID, "failed", wErr.Error())
			}
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.rename", "instance", hostID+"/"+project+"/"+oldName, "success", map[string]any{
		"new_name": req.NewName,
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "renamed", "new_name": req.NewName, "task": task})
}

// handleExportVolumeBackup exports an independent custom storage volume as a compressed tarball (BK02).
func (s *Server) handleExportVolumeBackup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	name := r.PathValue("name")
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "" {
		project = "default"
	}
	volumeOnly := r.URL.Query().Get("volume_only") == "true"

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	backupName := fmt.Sprintf("incuscenter-vol-%d", time.Now().UTC().Unix())
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "volume.backup.export", project, "volume", pool+"/"+name)
	op, err := conn.CreateVolumeBackup(r.Context(), project, pool, name, backupName, volumeOnly)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, err := conn.WaitOperation(r.Context(), op.ID); err != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, op.ID, "failed", err.Error())
			}
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = conn.DeleteVolumeBackup(ctx, project, pool, name, backupName)
	}()

	rc, err := conn.DownloadVolumeBackup(r.Context(), project, pool, name, backupName)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer rc.Close()

	filename := fmt.Sprintf("volume-%s-%s-%s.tar.gz", pool, name, time.Now().UTC().Format("20060102-1504"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	n, err := io.Copy(w, rc)
	if err != nil {
		if task != nil {
			s.tasks.Complete(context.Background(), task.ID, "", "failed", err.Error())
		}
		return
	}
	if task != nil {
		s.tasks.UpdateProgress(context.Background(), task.ID, 100, fmt.Sprintf("Exported %d MiB (%s)", n>>20, filename))
		s.tasks.Complete(context.Background(), task.ID, "", "succeeded", "")
	}
	s.authSvc.RecordAudit(context.Background(), actor, "volume.backup.export", "volume", hostID+"/"+pool+"/"+name, "success", map[string]any{"bytes": n})
}

// handleCancelTask cancels a running Incus operation linked to a portal task (OB03).
func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	taskID := r.PathValue("id")
	var hostID, opID, status string
	err := s.db.QueryRowContext(r.Context(), `SELECT host_id, COALESCE(operation_id,''), status FROM tasks WHERE id = ?`, taskID).Scan(&hostID, &opID, &status)
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if status != "running" && status != "pending" {
		writeError(w, http.StatusConflict, "task is not running")
		return
	}
	if opID != "" {
		if conn, _, cErr := s.collector.GetConnector(r.Context(), hostID); cErr == nil {
			if err := conn.CancelOperation(r.Context(), opID); err != nil {
				writeError(w, http.StatusBadGateway, "incus cancel operation failed: "+err.Error())
				return
			}
		}
	}
	s.tasks.Complete(r.Context(), taskID, opID, "cancelled", "Cancelled by "+actor.Username)
	s.authSvc.RecordAudit(r.Context(), actor, "task.cancel", "task", taskID, "success", map[string]any{"operation_id": opID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

// handleProfileImpact previews which instances on a host would be affected by changing a profile key (IC04).
func (s *Server) handleProfileImpact(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	profileName := r.PathValue("name")
	var req struct {
		ConfigKey string `json:"config_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	snap, err := s.collector.GetHostSnapshot(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	type impactRow struct {
		InstanceName   string `json:"instance_name"`
		Project        string `json:"project"`
		Status         string `json:"status"`
		ProfileOrder   string `json:"profile_order"`
		LocalOverride  bool   `json:"local_override"`
		EffectiveValue string `json:"effective_value"`
	}
	var affected []impactRow
	for _, inst := range snap.Instances {
		uses := false
		for _, p := range inst.Profiles {
			if p == profileName {
				uses = true
				break
			}
		}
		if !uses {
			continue
		}
		localOverride := false
		effVal := ""
		if req.ConfigKey != "" {
			_, localOverride = inst.Config[req.ConfigKey]
			effVal = inst.ExpandedConfig[req.ConfigKey]
		}
		affected = append(affected, impactRow{
			InstanceName:   inst.Name,
			Project:        inst.Project,
			Status:         inst.Status,
			ProfileOrder:   strings.Join(inst.Profiles, " → "),
			LocalOverride:  localOverride,
			EffectiveValue: effVal,
		})
	}
	if affected == nil {
		affected = []impactRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profile":        profileName,
		"config_key":     req.ConfigKey,
		"affected_count": len(affected),
		"affected":       affected,
	})
}

// handleEffectivePermissions returns a transparent RBAC matrix for the currently logged-in user (ID08).
func (s *Server) handleEffectivePermissions(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	isAdmin := u.Role == auth.RoleAdmin
	isOp := isAdmin || u.Role == auth.RoleOperator
	writeJSON(w, http.StatusOK, map[string]any{
		"user": u,
		"permissions": map[string]bool{
			"inventory.read":        true,
			"metrics.read":          true,
			"audit.read":            true,
			"instance.power":        isOp,
			"instance.configure":    isOp,
			"instance.create":       isOp,
			"instance.migrate":      isOp,
			"instance.console":      isOp,
			"snapshots.manage":      isOp,
			"volumes.manage":        isOp,
			"oci.deploy":            isOp,
			"replication.manage":    isOp,
			"hosts.manage":          isAdmin,
			"users_rbac.manage":     isAdmin,
			"oidc.manage":           isAdmin,
			"alerts_rules.manage":   isAdmin,
			"system_backup.manage":  isAdmin,
		},
	})
}

// handleEventsStream streams live Incus lifecycle/operation events from connected hosts over SSE (OB05, AU04).
func (s *Server) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ctx := r.Context()
	eventsCh := make(chan map[string]any, 32)

	hosts, _ := s.collector.ListHosts(ctx)
	for _, h := range hosts {
		if !h.Enabled || h.TransportType == incus.TransportDemo {
			continue
		}
		conn, _, err := s.collector.GetConnector(ctx, h.ID)
		if err != nil {
			continue
		}
		httpConn, ok := conn.(*incus.HTTPConnector)
		if !ok {
			continue
		}
		go func(hostID, hostName string, hc *incus.HTTPConnector) {
			ws, err := hc.SubscribeEvents(ctx)
			if err != nil {
				return
			}
			defer ws.Close()
			go func() {
				<-ctx.Done()
				_ = ws.Close()
			}()
			for {
				_, raw, err := ws.ReadMessage()
				if err != nil {
					return
				}
				var ev map[string]any
				if json.Unmarshal(raw, &ev) == nil {
					ev["host_id"] = hostID
					ev["host_name"] = hostName
					select {
					case eventsCh <- ev:
					default:
					}
				}
			}
		}(h.ID, h.Name, httpConn)
	}

	fmt.Fprintf(w, "event: connected\ndata: {\"ts\":\"%s\"}\n\n", time.Now().UTC().Format(time.RFC3339))
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprintf(w, ": heartbeat %d\n\n", time.Now().Unix())
			flusher.Flush()
		case ev := <-eventsCh:
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: incus\ndata: %s\n\n", string(b))
			flusher.Flush()
		}
	}
}

// --- System Self-Backup Endpoints (VC09) ---

func (s *Server) handleSystemBackupDownload(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	data, filename, err := s.sysBackup.CreateCompressedSnapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "system.backup.download", "system", filename, "success", map[string]any{"bytes": len(data)})
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	_, _ = w.Write(data)
}

func (s *Server) handleGetSystemBackupConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.sysBackup.GetConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": cfg})
}

func (s *Server) handleSaveSystemBackupConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		sysbackup.Config
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	saved, err := s.sysBackup.SaveConfig(r.Context(), req.Config, req.Secret)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "system.backup.config", "system", saved.DestinationType, "success", map[string]any{
		"enabled":        saved.Enabled,
		"interval_hours": saved.IntervalHours,
	})
	writeJSON(w, http.StatusOK, map[string]any{"config": saved})
}

func (s *Server) handleRunSystemBackupNow(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	dest, size, err := s.sysBackup.RunScheduledBackup(r.Context())
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), actor, "system.backup.run", "system", dest, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "system.backup.run", "system", dest, "success", map[string]any{"bytes": size})
	cfg, _ := s.sysBackup.GetConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"destination": dest, "size_bytes": size, "config": cfg})
}
