package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// --- Guest Directory Listing, File Delete & File Download ---

func (s *Server) handleListInstanceDir(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	dirPath := r.URL.Query().Get("path")
	if dirPath == "" {
		dirPath = "/"
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	entries, isDir, err := hc.ListInstanceDirectory(r.Context(), project, name, dirPath)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if !isDir {
		writeJSON(w, http.StatusOK, map[string]any{"path": dirPath, "is_dir": false, "entries": []string{}})
		return
	}
	sort.Strings(entries)
	writeJSON(w, http.StatusOK, map[string]any{"path": dirPath, "is_dir": true, "entries": entries})
}

func (s *Server) handleDeleteInstanceFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	filePath := r.URL.Query().Get("path")
	if filePath == "" || filePath == "/" {
		writeError(w, http.StatusBadRequest, "valid non-root path is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteInstanceFile(r.Context(), project, name, filePath); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.file.delete", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"path": filePath})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleDownloadInstanceFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	filePath := r.URL.Query().Get("path")
	if filePath == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	data, _, err := conn.ReadInstanceFile(r.Context(), project, name, filePath)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, path.Base(filePath)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleUploadInstanceFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" || filePath == "/" {
		writeError(w, http.StatusBadRequest, "valid destination path is required")
		return
	}
	mode := r.URL.Query().Get("mode")
	if mode == "" {
		mode = "0644"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 64*1024*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read upload body: "+err.Error())
		return
	}
	if err := conn.WriteInstanceFile(r.Context(), project, name, filePath, data, mode); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.file.upload", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"path": filePath, "bytes": len(data)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "uploaded", "path": filePath, "bytes": len(data)})
}

// --- Instance Daemon / Hypervisor Logs (lxc.log, qemu.log, etc.) ---

func (s *Server) handleListInstanceLogs(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	files, err := hc.ListInstanceLogs(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	sort.Strings(files)
	writeJSON(w, http.StatusOK, map[string]any{"logs": files})
}

func (s *Server) handleGetInstanceLogFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	filename := r.PathValue("file")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	content, err := hc.GetInstanceLogFile(r.Context(), project, name, filename)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": filename, "content": content})
}

// --- Clone New Instance Directly from a Snapshot ---

func (s *Server) handleCloneFromSnapshot(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	snap := r.PathValue("snap")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var req struct {
		TargetName string `json:"target_name"`
		TargetPool string `json:"target_pool"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.TargetName = strings.TrimSpace(req.TargetName)
	if req.TargetName == "" {
		writeError(w, http.StatusBadRequest, "target_name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "snapshot.clone", project, "instance", fmt.Sprintf("%s/%s → %s", name, snap, req.TargetName))
	go func(tID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		op, err := hc.CloneFromSnapshot(ctx, project, name, snap, req.TargetName, req.TargetPool)
		if err != nil {
			s.tasks.Complete(ctx, tID, "", "failed", err.Error())
			return
		}
		if op != nil && op.ID != "" {
			if _, wErr := hc.WaitOperation(ctx, op.ID); wErr != nil {
				s.tasks.Complete(ctx, tID, op.ID, "failed", wErr.Error())
				return
			}
		}
		s.collector.PollHost(ctx, hostID)
		s.tasks.Complete(ctx, tID, "", "succeeded", "")
	}(task.ID)
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.clone", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"snapshot": snap, "target": req.TargetName})
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

// --- Export Backup with Compression Choice & Import / Restore Incus Backup Archive ---

func (s *Server) handleExportInstanceBackupWithOptions(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	compression := r.URL.Query().Get("compression") // gzip, zstd, xz, bzip2, none
	instanceOnly := r.URL.Query().Get("instance_only") == "true"

	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	backupName := fmt.Sprintf("ic-export-%d", time.Now().Unix())
	exp := time.Now().UTC().Add(2 * time.Hour)
	op, err := hc.CreateInstanceBackupWithOptions(r.Context(), project, name, backupName, instanceOnly, false, compression, &exp)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	rc, err := hc.DownloadInstanceBackup(r.Context(), project, name, backupName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer func() {
		rc.Close()
		dCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = hc.DeleteInstanceBackup(dCtx, project, name, backupName)
	}()

	ext := "tar.gz"
	switch compression {
	case "zstd":
		ext = "tar.zst"
	case "xz":
		ext = "tar.xz"
	case "bzip2":
		ext = "tar.bz2"
	case "none":
		ext = "tar"
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.backup.export", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"compression": compression})
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.%s"`, name, time.Now().UTC().Format("20060102"), ext))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (s *Server) handleImportInstanceBackupArchive(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	targetName := strings.TrimSpace(r.URL.Query().Get("name"))
	targetPool := strings.TrimSpace(r.URL.Query().Get("pool"))
	asCopy := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("copy")), "true") || r.URL.Query().Get("copy") == "1"

	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}

	op, err := hc.ImportInstanceBackupStreamWithOptions(r.Context(), project, targetName, targetPool, asCopy, r.Body)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.backup.import", "host", hostID, "success", map[string]any{"name": targetName, "pool": targetPool, "copy": asCopy})
	writeJSON(w, http.StatusCreated, map[string]any{"status": "imported", "name": targetName, "pool": targetPool, "copy": asCopy})
}
