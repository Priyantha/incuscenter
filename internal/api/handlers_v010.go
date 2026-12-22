package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// v0.10.0 Backend Endpoints:
// - Multi-host Content Library image sync (POST /api/v1/images/library/sync)
// - Custom Storage Volume backup import (POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/custom/import-backup)
// - Virtual Hardware & CPU Topology editor (PUT /api/v1/hosts/{id}/instances/{name}/hardware)
// - Recursive directory & symlink copy helpers for instances and custom volumes

const (
	maxRecursiveCopyDepth   = 10
	maxRecursiveCopyEntries = 200
)

func (s *Server) registerV010Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/images/library/status", s.authSvc.RequireRole(auth.RoleViewer, s.handleImageLibrarySyncStatus))
	mux.HandleFunc("POST /api/v1/images/library/sync", s.authSvc.RequireRole(auth.RoleOperator, s.handleSyncImageLibrary))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/custom/import-backup", s.authSvc.RequireRole(auth.RoleOperator, s.handleImportVolumeBackupArchive))
	// Instance hardware stays minimum-role viewer on mux and enforces HasObjectRole(RoleOperator) for PUT
	// so scoped per-project/per-host operators can inspect and edit hardware on their granted instances.
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/hardware", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetInstanceHardware))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/instances/{name}/hardware", s.authSvc.RequireRole(auth.RoleViewer, s.handleUpdateInstanceHardware))
	s.registerV010CenterRoutes(mux)
}

// handleImageLibrarySyncStatus compares registered golden image aliases against images present on each online host.
func (s *Server) handleImageLibrarySyncStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT alias, fingerprint, source_host_id, description FROM image_library_aliases ORDER BY alias`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type aliasRow struct {
		Alias        string
		Fingerprint  string
		SourceHostID string
		Description  string
	}
	var aliases []aliasRow
	for rows.Next() {
		var a aliasRow
		if rows.Scan(&a.Alias, &a.Fingerprint, &a.SourceHostID, &a.Description) == nil {
			aliases = append(aliases, a)
		}
	}
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	hostImages := map[string]map[string]bool{}
	hostNames := map[string]string{}
	hostUnreachable := map[string]bool{}
	for _, snap := range snaps {
		hostNames[snap.Host.ID] = snap.Host.Name
		set := map[string]bool{}
		conn, _, cErr := s.collector.GetConnector(r.Context(), snap.Host.ID)
		if cErr != nil {
			hostUnreachable[snap.Host.ID] = true
			hostImages[snap.Host.ID] = set
			continue
		}
		imgs, iErr := conn.ListImages(r.Context(), "default")
		if iErr != nil {
			hostUnreachable[snap.Host.ID] = true
			hostImages[snap.Host.ID] = set
			continue
		}
		for _, img := range imgs {
			if img.Fingerprint != "" {
				set[img.Fingerprint] = true
			}
			for _, al := range img.Aliases {
				if al.Name != "" {
					set["alias:"+al.Name] = true
				}
			}
		}
		hostImages[snap.Host.ID] = set
	}
	type hostPresence struct {
		HostID   string `json:"host_id"`
		HostName string `json:"host_name"`
		Status   string `json:"status"` // "synced", "missing", or "unreachable"
	}
	type aliasStatus struct {
		Alias        string         `json:"alias"`
		Fingerprint  string         `json:"fingerprint"`
		SourceHostID string         `json:"source_host_id"`
		Description  string         `json:"description"`
		Hosts        []hostPresence `json:"hosts"`
	}
	out := make([]aliasStatus, 0, len(aliases))
	for _, a := range aliases {
		entry := aliasStatus{
			Alias: a.Alias, Fingerprint: a.Fingerprint, SourceHostID: a.SourceHostID, Description: a.Description,
		}
		for _, snap := range snaps {
			st := "missing"
			if hostUnreachable[snap.Host.ID] {
				st = "unreachable"
			} else if set := hostImages[snap.Host.ID]; set[a.Fingerprint] || set["alias:"+a.Alias] {
				st = "synced"
			}
			entry.Hosts = append(entry.Hosts, hostPresence{HostID: snap.Host.ID, HostName: hostNames[snap.Host.ID], Status: st})
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": out})
}

// handleGetInstanceHardware inspects current virtual hardware devices and CPU/UEFI/boot config from Incus.
func (s *Server) handleGetInstanceHardware(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleViewer) {
		writeError(w, http.StatusForbidden, "viewer role required on this host/project")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	inst, err := hc.GetInstance(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	hwConfig := map[string]string{}
	for _, k := range []string{"limits.cpu", "limits.cpu.nodes", "limits.cpu.allowance", "limits.cpu.priority", "security.secureboot", "security.csm", "boot.autostart"} {
		if v, ok := inst.Config[k]; ok {
			hwConfig[k] = v
		} else if v, ok := inst.ExpandedConfig[k]; ok {
			hwConfig[k] = v
		}
	}
	hwDevices := map[string]map[string]string{}
	for k, d := range inst.Devices {
		switch d["type"] {
		case "gpu", "pci", "usb", "tpm":
			hwDevices[k] = d
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance": name,
		"project":  project,
		"type":     inst.Type,
		"config":   hwConfig,
		"devices":  hwDevices,
	})
}

type stagedCopyEntry struct {
	kind    string // "directory", "symlink", "file"
	dstPath string
	mode    string
	data    []byte
}

func copyInstanceDirectoryRecursive(
	ctx context.Context,
	srcHC, dstHC *incus.HTTPConnector,
	srcProj, srcName, dstProj, dstName, srcDir, dstDir string,
	preserveSymlinks bool,
	depth int,
) (int, int64, bool, error) {
	// Phase 1: Stage and validate the entire tree in memory within the 16 MiB / 200-entry / depth-10 budget.
	// Zero writes occur on the target if any entry exceeds the limit (fail-closed 413).
	var totalBytes int64
	var staged []stagedCopyEntry
	var walk func(curSrc, curDst string, d int) (bool, error)
	walk = func(curSrc, curDst string, d int) (bool, error) {
		if d > maxRecursiveCopyDepth || len(staged) >= maxRecursiveCopyEntries {
			return true, nil
		}
		staged = append(staged, stagedCopyEntry{kind: "directory", dstPath: curDst, mode: "0755"})
		items, isDir, err := srcHC.ListInstanceDirectory(ctx, srcProj, srcName, curSrc)
		if err != nil {
			return false, err
		}
		if !isDir {
			return false, nil
		}
		for _, item := range items {
			if len(staged) >= maxRecursiveCopyEntries {
				return true, nil
			}
			childSrc := path.Join(curSrc, item)
			childDst := path.Join(curDst, item)
			info, _ := srcHC.GetInstanceFileInfo(ctx, srcProj, srcName, childSrc)
			if info != nil && info.Type == "directory" {
				if tooBig, wErr := walk(childSrc, childDst, d+1); tooBig || wErr != nil {
					return tooBig, wErr
				}
				continue
			}
			if info != nil && info.Type == "symlink" && preserveSymlinks {
				linkTarget, tooBig, lErr := srcHC.ReadInstanceFileBounded(ctx, srcProj, srcName, childSrc, 4096)
				if lErr != nil || tooBig {
					return tooBig, lErr
				}
				staged = append(staged, stagedCopyEntry{
					kind: "symlink", dstPath: childDst, mode: "0777",
					data: []byte(strings.TrimSpace(string(linkTarget))),
				})
				continue
			}
			rem := maxInstanceFileCopyBytes - totalBytes
			if rem < 0 {
				return true, nil
			}
			if info != nil && info.Size > rem {
				return true, nil
			}
			data, tooBig, rErr := srcHC.ReadInstanceFileBounded(ctx, srcProj, srcName, childSrc, rem)
			if rErr != nil {
				return false, rErr
			}
			if tooBig {
				return true, nil
			}
			mode := "0644"
			if info != nil && info.Mode != "" {
				mode = info.Mode
			}
			totalBytes += int64(len(data))
			staged = append(staged, stagedCopyEntry{kind: "file", dstPath: childDst, mode: mode, data: data})
		}
		return false, nil
	}
	tooLarge, err := walk(srcDir, dstDir, depth)
	if tooLarge || err != nil {
		return 0, 0, tooLarge, err
	}
	// Phase 2: Commit staged entries to destination.
	for _, e := range staged {
		switch e.kind {
		case "directory":
			if wErr := dstHC.WriteInstanceEntry(ctx, dstProj, dstName, e.dstPath, "directory", "", e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		case "symlink":
			if wErr := dstHC.WriteInstanceEntry(ctx, dstProj, dstName, e.dstPath, "symlink", string(e.data), e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		default:
			if wErr := dstHC.WriteInstanceFile(ctx, dstProj, dstName, e.dstPath, e.data, e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		}
	}
	return len(staged), totalBytes, false, nil
}

func copyVolumeDirectoryRecursive(
	ctx context.Context,
	srcHC, dstHC *incus.HTTPConnector,
	srcProj, srcPool, srcType, srcVol, dstProj, dstPool, dstType, dstVol, srcDir, dstDir string,
	preserveSymlinks bool,
	depth int,
) (int, int64, bool, error) {
	// Phase 1: Stage and validate the entire tree in memory before writing anything (fail-closed 413).
	var totalBytes int64
	var staged []stagedCopyEntry
	var walk func(curSrc, curDst string, d int) (bool, error)
	walk = func(curSrc, curDst string, d int) (bool, error) {
		if d > maxRecursiveCopyDepth || len(staged) >= maxRecursiveCopyEntries {
			return true, nil
		}
		staged = append(staged, stagedCopyEntry{kind: "directory", dstPath: curDst, mode: "0755"})
		items, isDir, err := srcHC.ListVolumeDirectory(ctx, srcProj, srcPool, srcType, srcVol, curSrc)
		if err != nil {
			return false, err
		}
		if !isDir {
			return false, nil
		}
		for _, item := range items {
			if len(staged) >= maxRecursiveCopyEntries {
				return true, nil
			}
			childSrc := path.Join(curSrc, item)
			childDst := path.Join(curDst, item)
			info, _ := srcHC.GetVolumeFileInfo(ctx, srcProj, srcPool, srcType, srcVol, childSrc)
			if info != nil && info.Type == "directory" {
				if tooBig, wErr := walk(childSrc, childDst, d+1); tooBig || wErr != nil {
					return tooBig, wErr
				}
				continue
			}
			if info != nil && info.Type == "symlink" && preserveSymlinks {
				linkTarget, tooBig, lErr := srcHC.ReadVolumeFileBounded(ctx, srcProj, srcPool, srcType, srcVol, childSrc, 4096)
				if lErr != nil || tooBig {
					return tooBig, lErr
				}
				staged = append(staged, stagedCopyEntry{
					kind: "symlink", dstPath: childDst, mode: "0777",
					data: []byte(strings.TrimSpace(string(linkTarget))),
				})
				continue
			}
			rem := maxInstanceFileCopyBytes - totalBytes
			if rem < 0 {
				return true, nil
			}
			if info != nil && info.Size > rem {
				return true, nil
			}
			data, tooBig, rErr := srcHC.ReadVolumeFileBounded(ctx, srcProj, srcPool, srcType, srcVol, childSrc, rem)
			if rErr != nil {
				return false, rErr
			}
			if tooBig {
				return true, nil
			}
			mode := "0644"
			if info != nil && info.Mode != "" {
				mode = info.Mode
			}
			totalBytes += int64(len(data))
			staged = append(staged, stagedCopyEntry{kind: "file", dstPath: childDst, mode: mode, data: data})
		}
		return false, nil
	}
	tooLarge, err := walk(srcDir, dstDir, depth)
	if tooLarge || err != nil {
		return 0, 0, tooLarge, err
	}
	// Phase 2: Commit staged entries to destination volume.
	for _, e := range staged {
		switch e.kind {
		case "directory":
			if wErr := dstHC.WriteVolumeEntry(ctx, dstProj, dstPool, dstType, dstVol, e.dstPath, "directory", "", e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		case "symlink":
			if wErr := dstHC.WriteVolumeEntry(ctx, dstProj, dstPool, dstType, dstVol, e.dstPath, "symlink", string(e.data), e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		default:
			if wErr := dstHC.WriteVolumeFile(ctx, dstProj, dstPool, dstType, dstVol, e.dstPath, e.data, e.mode); wErr != nil {
				return 0, 0, false, wErr
			}
		}
	}
	return len(staged), totalBytes, false, nil
}

// handleSyncImageLibrary exports a golden image from a source host (looked up by alias or fingerprint)
// to a temporary file on disk and uploads it with alias + description to all target hosts.
func (s *Server) handleSyncImageLibrary(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Alias         string   `json:"alias"`
		Fingerprint   string   `json:"fingerprint"`
		SourceHostID  string   `json:"source_host_id"`
		SourceProject string   `json:"source_project"`
		TargetHostIDs []string `json:"target_host_ids"`
		TargetProject string   `json:"target_project"`
		Public        bool     `json:"public"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Alias = strings.TrimSpace(req.Alias)
	req.Fingerprint = strings.TrimSpace(req.Fingerprint)
	req.SourceHostID = strings.TrimSpace(req.SourceHostID)
	if req.SourceProject == "" {
		req.SourceProject = "default"
	}
	if req.TargetProject == "" {
		req.TargetProject = req.SourceProject
	}
	description := ""
	if req.Alias != "" && (req.Fingerprint == "" || req.SourceHostID == "") {
		var dbFP, dbSrc, dbDesc string
		if err := s.db.QueryRow(`SELECT fingerprint, source_host_id, description FROM image_library_aliases WHERE alias = ?`, req.Alias).
			Scan(&dbFP, &dbSrc, &dbDesc); err == nil {
			if req.Fingerprint == "" {
				req.Fingerprint = dbFP
			}
			if req.SourceHostID == "" {
				req.SourceHostID = dbSrc
			}
			description = dbDesc
		}
	}
	if req.Fingerprint == "" || req.SourceHostID == "" || len(req.TargetHostIDs) == 0 {
		writeError(w, http.StatusBadRequest, "source_host_id, fingerprint (or registered alias), and at least one target_host_ids entry are required")
		return
	}

	srcHC := s.getHTTPConnector(w, r, req.SourceHostID)
	if srcHC == nil {
		return
	}
	rc, contentType, err := srcHC.ExportImageStream(r.Context(), req.SourceProject, req.Fingerprint)
	if err != nil {
		writeError(w, http.StatusBadGateway, "export source image failed: "+err.Error())
		return
	}
	tmp, err := os.CreateTemp("", "incuscenter-imgsync-*")
	if err != nil {
		_ = rc.Close()
		writeError(w, http.StatusInternalServerError, "create temp file failed: "+err.Error())
		return
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	sizeBytes, copyErr := io.Copy(tmp, rc)
	_ = rc.Close()
	_ = tmp.Close()
	if copyErr != nil || sizeBytes == 0 {
		writeError(w, http.StatusBadGateway, "read source image stream failed")
		return
	}

	var aliases []incus.ImageAliasSpec
	if req.Alias != "" {
		aliases = append(aliases, incus.ImageAliasSpec{Name: req.Alias, Description: description})
	}

	type targetResult struct {
		HostID string `json:"host_id"`
		Status string `json:"status"`
		Error  string `json:"error,omitempty"`
	}
	results := make([]targetResult, 0, len(req.TargetHostIDs))
	failed := 0
	for _, dstID := range req.TargetHostIDs {
		dstID = strings.TrimSpace(dstID)
		if dstID == "" {
			continue
		}
		dstConn, _, cErr := s.collector.GetConnector(r.Context(), dstID)
		if cErr != nil {
			failed++
			results = append(results, targetResult{HostID: dstID, Status: "failed", Error: cErr.Error()})
			continue
		}
		dstHC, ok := dstConn.(*incus.HTTPConnector)
		if !ok {
			failed++
			results = append(results, targetResult{HostID: dstID, Status: "failed", Error: "target host does not support HTTP image upload"})
			continue
		}
		f, oErr := os.Open(tmpPath)
		if oErr != nil {
			failed++
			results = append(results, targetResult{HostID: dstID, Status: "failed", Error: oErr.Error()})
			continue
		}
		op, uErr := dstHC.UploadImageWithAliases(r.Context(), req.TargetProject, aliases, req.Public, contentType, f)
		_ = f.Close()
		if uErr != nil {
			failed++
			results = append(results, targetResult{HostID: dstID, Status: "failed", Error: uErr.Error()})
			continue
		}
		if op != nil && op.ID != "" {
			if _, wErr := dstHC.WaitOperation(r.Context(), op.ID); wErr != nil {
				failed++
				results = append(results, targetResult{HostID: dstID, Status: "failed", Error: wErr.Error()})
				continue
			}
		}
		results = append(results, targetResult{HostID: dstID, Status: "synced"})
	}

	auditStatus := "success"
	httpCode := http.StatusOK
	if failed > 0 {
		auditStatus = "failed"
		httpCode = http.StatusBadGateway
	}
	s.authSvc.RecordAudit(r.Context(), actor, "image.library.sync", "image", req.Fingerprint, auditStatus, map[string]any{
		"alias":   req.Alias,
		"source":  req.SourceHostID,
		"targets": req.TargetHostIDs,
		"bytes":   sizeBytes,
		"failed":  failed,
	})
	writeJSON(w, httpCode, map[string]any{
		"alias":       req.Alias,
		"fingerprint": req.Fingerprint,
		"bytes":       sizeBytes,
		"results":     results,
	})
}

// handleImportVolumeBackupArchive streams a custom storage volume backup tarball into a pool (storage_volume_backup_import).
func (s *Server) handleImportVolumeBackupArchive(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	targetName := strings.TrimSpace(r.URL.Query().Get("name"))
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "" {
		project = "default"
	}

	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	op, err := hc.ImportVolumeBackupInProject(r.Context(), project, pool, targetName, r.Body)
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.backup.import", "storage_pool", hostID+"/"+pool, "failed", map[string]any{"name": targetName, "error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.backup.import", "storage_pool", hostID+"/"+pool, "failed", map[string]any{"name": targetName, "error": wErr.Error()})
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.backup.import", "storage_pool", hostID+"/"+pool, "success", map[string]any{"name": targetName})
	writeJSON(w, http.StatusCreated, map[string]any{"status": "imported", "pool": pool, "name": targetName})
}

// handleUpdateInstanceHardware patches VM/container virtual hardware devices (GPU/SR-IOV/MIG, PCI, USB, vTPM)
// and CPU topology / UEFI NVRAM / boot settings via PATCH /1.0/instances/{name}.
func (s *Server) handleUpdateInstanceHardware(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	var req struct {
		Project string `json:"project"`
		// CPU topology & security/boot config
		LimitsCPU          string `json:"limits_cpu,omitempty"`
		LimitsCPUNodes     string `json:"limits_cpu_nodes,omitempty"`
		LimitsCPUAllowance string `json:"limits_cpu_allowance,omitempty"`
		LimitsCPUPriority  string `json:"limits_cpu_priority,omitempty"`
		SecureBoot         *bool  `json:"secure_boot,omitempty"`
		SecurityCSM        *bool  `json:"security_csm,omitempty"`
		BootAutostart      *bool  `json:"boot_autostart,omitempty"`
		// Virtual hardware devices to attach/update
		GPU *struct {
			Name    string `json:"name"`
			PCI     string `json:"pci"`
			GPUType string `json:"gputype"` // physical | mdev | mig | sriov
			MIGCI   string `json:"mig_ci"`
			MIGGI   string `json:"mig_gi"`
		} `json:"gpu,omitempty"`
		PCI *struct {
			Name    string `json:"name"`
			Address string `json:"address"`
			ReBAR   *bool  `json:"rebar,omitempty"`
		} `json:"pci,omitempty"`
		USB *struct {
			Name      string `json:"name"`
			VendorID  string `json:"vendorid"`
			ProductID string `json:"productid"`
		} `json:"usb,omitempty"`
		EnableTPM     *bool    `json:"enable_tpm,omitempty"`
		RemoveDevices []string `json:"remove_devices,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, req.Project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "operator role required on this host/project to edit hardware")
		return
	}

	cfg := map[string]string{}
	if v := strings.TrimSpace(req.LimitsCPU); v != "" {
		cfg["limits.cpu"] = v
	}
	if v := strings.TrimSpace(req.LimitsCPUNodes); v != "" {
		cfg["limits.cpu.nodes"] = v
	}
	if v := strings.TrimSpace(req.LimitsCPUAllowance); v != "" {
		cfg["limits.cpu.allowance"] = v
	}
	if v := strings.TrimSpace(req.LimitsCPUPriority); v != "" {
		cfg["limits.cpu.priority"] = v
	}
	if req.SecureBoot != nil {
		if *req.SecureBoot {
			cfg["security.secureboot"] = "true"
		} else {
			cfg["security.secureboot"] = "false"
		}
	}
	if req.SecurityCSM != nil {
		if *req.SecurityCSM {
			cfg["security.csm"] = "true"
		} else {
			cfg["security.csm"] = "false"
		}
	}
	if req.BootAutostart != nil {
		if *req.BootAutostart {
			cfg["boot.autostart"] = "true"
		} else {
			cfg["boot.autostart"] = "false"
		}
	}

	devices := map[string]map[string]string{}
	if req.GPU != nil {
		dName := strings.TrimSpace(req.GPU.Name)
		if dName == "" {
			dName = "gpu0"
		}
		dev := map[string]string{"type": "gpu"}
		if v := strings.TrimSpace(req.GPU.GPUType); v != "" {
			dev["gputype"] = v
		}
		if v := strings.TrimSpace(req.GPU.PCI); v != "" {
			dev["pci"] = v
		}
		if v := strings.TrimSpace(req.GPU.MIGCI); v != "" {
			dev["mig.ci"] = v
		}
		if v := strings.TrimSpace(req.GPU.MIGGI); v != "" {
			dev["mig.gi"] = v
		}
		devices[dName] = dev
	}
	if req.PCI != nil && strings.TrimSpace(req.PCI.Address) != "" {
		dName := strings.TrimSpace(req.PCI.Name)
		if dName == "" {
			dName = "pci0"
		}
		dev := map[string]string{
			"type":    "pci",
			"address": strings.TrimSpace(req.PCI.Address),
		}
		if req.PCI.ReBAR != nil && *req.PCI.ReBAR {
			dev["pci.rebar"] = "true"
		}
		devices[dName] = dev
	}
	if req.USB != nil && (strings.TrimSpace(req.USB.VendorID) != "" || strings.TrimSpace(req.USB.ProductID) != "") {
		dName := strings.TrimSpace(req.USB.Name)
		if dName == "" {
			dName = "usb0"
		}
		dev := map[string]string{"type": "usb"}
		if v := strings.TrimSpace(req.USB.VendorID); v != "" {
			dev["vendorid"] = v
		}
		if v := strings.TrimSpace(req.USB.ProductID); v != "" {
			dev["productid"] = v
		}
		devices[dName] = dev
	}
	if req.EnableTPM != nil && *req.EnableTPM {
		devices["vtpm"] = map[string]string{"type": "tpm", "path": "/dev/tpm0"}
	}
	if len(cfg) == 0 && len(devices) == 0 && len(req.RemoveDevices) == 0 {
		writeError(w, http.StatusBadRequest, "no hardware config or device changes provided")
		return
	}

	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	op, err := hc.PatchInstanceHardware(r.Context(), req.Project, name, cfg, devices, req.RemoveDevices)
	if err != nil {
		writeError(w, http.StatusBadGateway, "update instance hardware failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, "update instance hardware operation failed: "+wErr.Error())
			return
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.hardware.update", "instance", hostID+"/"+req.Project+"/"+name, "success", map[string]any{
		"config_keys":     len(cfg),
		"devices":         len(devices),
		"removed_devices": req.RemoveDevices,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "updated",
		"instance":        name,
		"config":          cfg,
		"devices":         devices,
		"removed_devices": req.RemoveDevices,
	})
}
