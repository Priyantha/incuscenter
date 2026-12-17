package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/proxmox"
)

// --- Feature 1: Proxmox VE Backup Import (.tar.gz / .tar / .vma / .conf) ---

type proxmoxImportRecord struct {
	ID            string                 `json:"id"`
	Filename      string                 `json:"filename"`
	SourceFormat  string                 `json:"source_format"`
	WorkloadType  string                 `json:"workload_type"`
	TargetHostID  string                 `json:"target_host_id"`
	TargetProject string                 `json:"target_project"`
	TargetName    string                 `json:"target_name"`
	Status        string                 `json:"status"`
	Message       string                 `json:"message"`
	Preview       *proxmox.ImportPreview `json:"preview,omitempty"`
	CreatedBy     string                 `json:"created_by"`
	CreatedAt     time.Time              `json:"created_at"`
}

func (s *Server) handleListProxmoxImports(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, filename, source_format, workload_type, target_host_id, target_project, target_name, status, message, preview_json, created_by, created_at
		FROM proxmox_imports ORDER BY created_at DESC LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []proxmoxImportRecord{}
	for rows.Next() {
		var rec proxmoxImportRecord
		var prevJSON string
		if rows.Scan(&rec.ID, &rec.Filename, &rec.SourceFormat, &rec.WorkloadType, &rec.TargetHostID, &rec.TargetProject, &rec.TargetName, &rec.Status, &rec.Message, &prevJSON, &rec.CreatedBy, &rec.CreatedAt) == nil {
			if prevJSON != "" && prevJSON != "{}" {
				var p proxmox.ImportPreview
				if json.Unmarshal([]byte(prevJSON), &p) == nil {
					rec.Preview = &p
				}
			}
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"imports": out})
}

func (s *Server) handleInspectProxmoxBackup(w http.ResponseWriter, r *http.Request) {
	var filename string
	var data []byte

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "parse multipart form: "+err.Error())
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			writeError(w, http.StatusBadRequest, "missing 'file' upload")
			return
		}
		defer f.Close()
		filename = hdr.Filename
		// Read up to 32 MiB for inspection (VMA headers & LXC configs sit near the start or inside tar).
		data, err = io.ReadAll(io.LimitReader(f, 32<<20))
		if err != nil {
			writeError(w, http.StatusBadRequest, "read upload: "+err.Error())
			return
		}
	} else {
		var req struct {
			Filename  string `json:"filename"`
			RawConfig string `json:"raw_config"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		filename = strings.TrimSpace(req.Filename)
		if filename == "" {
			filename = "pct.conf"
		}
		data = []byte(req.RawConfig)
	}

	preview, err := proxmox.InspectArchive(filename, data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preview": preview})
}

func (s *Server) handleExecuteProxmoxImport(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())

	var (
		targetHostID  string
		targetProject string
		targetName    string
		targetPool    string
		targetNet     string
		overrideImage string
		workloadType  string
		vcpu          int
		memoryMB      int
		rootDiskGB    int
		startNow      bool
		filename      string
		rawConfig     string
		uploadedBytes []byte
	)

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(256 << 20); err != nil {
			writeError(w, http.StatusBadRequest, "parse multipart form: "+err.Error())
			return
		}
		targetHostID = strings.TrimSpace(r.FormValue("target_host_id"))
		targetProject = strings.TrimSpace(r.FormValue("target_project"))
		targetName = strings.TrimSpace(r.FormValue("target_name"))
		targetPool = strings.TrimSpace(r.FormValue("target_pool"))
		targetNet = strings.TrimSpace(r.FormValue("target_network"))
		overrideImage = strings.TrimSpace(r.FormValue("image_alias"))
		workloadType = strings.TrimSpace(r.FormValue("workload_type"))
		vcpu, _ = strconv.Atoi(r.FormValue("vcpu"))
		memoryMB, _ = strconv.Atoi(r.FormValue("memory_mb"))
		rootDiskGB, _ = strconv.Atoi(r.FormValue("root_disk_gb"))
		startNow = r.FormValue("start_now") == "true" || r.FormValue("start_now") == "1"
		rawConfig = r.FormValue("raw_config")
		if f, hdr, err := r.FormFile("file"); err == nil {
			filename = hdr.Filename
			uploadedBytes, _ = io.ReadAll(io.LimitReader(f, 256<<20))
			_ = f.Close()
		}
	} else {
		var req struct {
			TargetHostID  string `json:"target_host_id"`
			TargetProject string `json:"target_project"`
			TargetName    string `json:"target_name"`
			TargetPool    string `json:"target_pool"`
			TargetNetwork string `json:"target_network"`
			ImageAlias    string `json:"image_alias"`
			WorkloadType  string `json:"workload_type"`
			VCPU          int    `json:"vcpu"`
			MemoryMB      int    `json:"memory_mb"`
			RootDiskGB    int    `json:"root_disk_gb"`
			StartNow      bool   `json:"start_now"`
			Filename      string `json:"filename"`
			RawConfig     string `json:"raw_config"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		targetHostID = strings.TrimSpace(req.TargetHostID)
		targetProject = strings.TrimSpace(req.TargetProject)
		targetName = strings.TrimSpace(req.TargetName)
		targetPool = strings.TrimSpace(req.TargetPool)
		targetNet = strings.TrimSpace(req.TargetNetwork)
		overrideImage = strings.TrimSpace(req.ImageAlias)
		workloadType = strings.TrimSpace(req.WorkloadType)
		vcpu = req.VCPU
		memoryMB = req.MemoryMB
		rootDiskGB = req.RootDiskGB
		startNow = req.StartNow
		filename = strings.TrimSpace(req.Filename)
		rawConfig = req.RawConfig
	}

	if targetHostID == "" {
		writeError(w, http.StatusBadRequest, "target_host_id is required")
		return
	}
	if targetProject == "" {
		targetProject = "default"
	}
	if filename == "" {
		filename = "proxmox.conf"
	}

	var preview *proxmox.ImportPreview
	var err error
	if len(uploadedBytes) > 0 {
		preview, err = proxmox.InspectArchive(filename, uploadedBytes)
	} else if strings.TrimSpace(rawConfig) != "" {
		preview, err = proxmox.InspectArchive(filename, []byte(rawConfig))
	} else {
		preview = &proxmox.ImportPreview{
			Filename:       filename,
			SourceFormat:   "manual",
			WorkloadType:   "container",
			SuggestedName:  targetName,
			VCPU:           2,
			MemoryMB:       1024,
			RootDiskGB:     10,
			Architecture:   "x86_64",
			SuggestedImage: "images:ubuntu/26.04",
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "inspect Proxmox backup: "+err.Error())
		return
	}
	if targetName == "" {
		targetName = preview.SuggestedName
	}
	if workloadType == "" {
		workloadType = preview.WorkloadType
	}
	if vcpu <= 0 {
		vcpu = preview.VCPU
	}
	if memoryMB <= 0 {
		memoryMB = preview.MemoryMB
	}
	if rootDiskGB <= 0 {
		rootDiskGB = preview.RootDiskGB
	}

	conn, _, err := s.collector.GetConnector(r.Context(), targetHostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	importID, _ := crypto.RandomHex(8)
	prevBytes, _ := json.Marshal(preview)
	actorName := "system"
	if actor != nil {
		actorName = actor.Username
	}
	_, _ = s.db.ExecContext(r.Context(), `
		INSERT INTO proxmox_imports (id, filename, source_format, workload_type, target_host_id, target_project, target_name, status, message, preview_json, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'running', 'Importing from Proxmox VE...', ?, ?)
	`, importID, filename, preview.SourceFormat, workloadType, targetHostID, targetProject, targetName, string(prevBytes), actorName)

	incusType := "container"
	if workloadType == "vm" || workloadType == "virtual-machine" {
		incusType = "virtual-machine"
	}

	var uploadedFingerprint string
	cleanupOnErr := func(errMsg string) {
		if uploadedFingerprint != "" {
			_, _ = conn.DeleteImage(r.Context(), targetProject, uploadedFingerprint)
		}
		_, _ = s.db.ExecContext(r.Context(), `UPDATE proxmox_imports SET status='failed', message=?, finished_at=? WHERE id=?`, errMsg, time.Now().UTC(), importID)
	}

	// If a real LXC vzdump .tar.gz / .tar was uploaded onto a live HTTPConnector, convert and import rootfs natively!
	lowerFile := strings.ToLower(filename)
	if incusType == "container" && len(uploadedBytes) > 0 && (strings.HasSuffix(lowerFile, ".tar.gz") || strings.HasSuffix(lowerFile, ".tgz") || strings.HasSuffix(lowerFile, ".tar")) {
		if hc, ok := conn.(*incus.HTTPConnector); ok {
			tmpDir, tmpErr := os.MkdirTemp("", "incuscenter-pve-*")
			if tmpErr == nil {
				defer os.RemoveAll(tmpDir)
				imgPath := filepath.Join(tmpDir, "incus-image.tar.gz")
				outFile, cErr := os.Create(imgPath)
				if cErr == nil {
					isGz := strings.HasSuffix(lowerFile, ".gz") || strings.HasSuffix(lowerFile, ".tgz")
					_, convErr := proxmox.ConvertLXCBackupToIncusImage(bytes.NewReader(uploadedBytes), isGz, outFile, preview.Architecture, "Imported from Proxmox "+filename)
					_ = outFile.Close()
					if convErr == nil {
						if inFile, oErr := os.Open(imgPath); oErr == nil {
							alias := fmt.Sprintf("proxmox-%s-%d", targetName, time.Now().Unix())
							op, impErr := hc.ImportImageStream(r.Context(), targetProject, "application/gzip", alias, inFile)
							_ = inFile.Close()
							if impErr != nil {
								cleanupOnErr("upload converted Proxmox image: " + impErr.Error())
								writeError(w, http.StatusBadGateway, "upload converted Proxmox image: "+impErr.Error())
								return
							}
							if op != nil && op.ID != "" {
								if doneOp, wErr := hc.WaitOperation(r.Context(), op.ID); wErr == nil && doneOp != nil && len(doneOp.Metadata) > 0 {
									var imMeta struct {
										Fingerprint string `json:"fingerprint"`
									}
									if json.Unmarshal(doneOp.Metadata, &imMeta) == nil {
										uploadedFingerprint = imMeta.Fingerprint
									}
								}
							}
						}
					}
				}
			}
		}
	}

	spec := incus.InstanceCreateSpec{
		Project:     targetProject,
		Name:        targetName,
		Description: fmt.Sprintf("Imported from Proxmox VE (%s)", filename),
		Type:        incusType,
		Profiles:    []string{"default"},
		Pool:        targetPool,
		RootSize:    fmt.Sprintf("%dGiB", rootDiskGB),
		Network:     targetNet,
		CPULimit:    strconv.Itoa(vcpu),
		MemoryLimit: fmt.Sprintf("%dMiB", memoryMB),
		StartNow:    startNow,
	}
	if incusType == "virtual-machine" && !preview.UEFI {
		sb := false
		spec.SecureBoot = &sb
	}
	if uploadedFingerprint != "" {
		spec.SourceType = "local"
		spec.ImageFingerprint = uploadedFingerprint
	} else {
		spec.SourceType = "remote"
		spec.RemoteServer = "https://images.linuxcontainers.org"
		img := overrideImage
		if img == "" {
			img = preview.SuggestedImage
		}
		spec.RemoteAlias = strings.TrimPrefix(img, "images:")
	}

	op, err := conn.CreateInstance(r.Context(), spec)
	if err != nil {
		cleanupOnErr("create instance: " + err.Error())
		writeError(w, http.StatusBadGateway, "create instance from Proxmox backup: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			cleanupOnErr("wait instance creation: " + wErr.Error())
			writeError(w, http.StatusBadGateway, "wait instance creation: "+wErr.Error())
			return
		}
	}

	msg := fmt.Sprintf("Successfully imported %s (%s, %d vCPU, %d MiB RAM, %d GiB disk) onto %s/%s",
		targetName, incusType, vcpu, memoryMB, rootDiskGB, targetHostID, targetProject)
	if uploadedFingerprint != "" {
		msg += " using converted Proxmox rootfs archive"
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE proxmox_imports SET status='succeeded', message=?, finished_at=? WHERE id=?`, msg, time.Now().UTC(), importID)
	s.collector.PollHost(r.Context(), targetHostID)
	s.authSvc.RecordAudit(r.Context(), actor, "proxmox.import", "instance", targetHostID+"/"+targetProject+"/"+targetName, "success", map[string]any{
		"filename":      filename,
		"source_format": preview.SourceFormat,
		"workload_type": incusType,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"import_id": importID,
		"status":    "succeeded",
		"message":   msg,
		"preview":   preview,
	})
}

// --- Feature 2: Instance OS Rebuild & Blank KVM VM from ISO ---

type instanceRebuilder interface {
	RebuildInstance(ctx context.Context, project, name, remoteServer, remoteAlias, fingerprint string) (*incus.Operation, error)
}

func (s *Server) handleRebuildInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}

	var req struct {
		Project      string `json:"project"`
		RemoteServer string `json:"remote_server"`
		RemoteAlias  string `json:"remote_alias"`
		Fingerprint  string `json:"fingerprint"`
		ForceStop    bool   `json:"force_stop"`
		StartAfter   bool   `json:"start_after"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project != "" {
		project = req.Project
	}
	req.RemoteAlias = strings.TrimPrefix(strings.TrimSpace(req.RemoteAlias), "images:")
	req.Fingerprint = strings.TrimSpace(req.Fingerprint)
	if req.RemoteAlias == "" && req.Fingerprint == "" {
		writeError(w, http.StatusBadRequest, "remote_alias or fingerprint is required")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	reb, ok := conn.(instanceRebuilder)
	if !ok {
		writeError(w, http.StatusNotImplemented, "connector does not support instance rebuild")
		return
	}

	// Verify instance state; optionally stop first if requested.
	inst, err := conn.GetInstance(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	wasRunning := strings.EqualFold(inst.Status, "Running")
	if wasRunning {
		if !req.ForceStop {
			writeError(w, http.StatusConflict, "instance is currently running; enable force_stop or stop the instance first")
			return
		}
		if stopOp, sErr := conn.UpdateInstanceState(r.Context(), project, name, "stop", true, 30); sErr == nil && stopOp != nil && stopOp.ID != "" {
			_, _ = conn.WaitOperation(r.Context(), stopOp.ID)
		}
	}

	op, err := reb.RebuildInstance(r.Context(), project, name, req.RemoteServer, req.RemoteAlias, req.Fingerprint)
	if err != nil {
		writeError(w, http.StatusBadGateway, "rebuild instance: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, "wait rebuild operation: "+wErr.Error())
			return
		}
	}

	if req.StartAfter {
		if startOp, sErr := conn.UpdateInstanceState(r.Context(), project, name, "start", false, 30); sErr == nil && startOp != nil && startOp.ID != "" {
			_, _ = conn.WaitOperation(r.Context(), startOp.ID)
		}
	}

	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.rebuild", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{
		"remote_alias": req.RemoteAlias,
		"fingerprint":  req.Fingerprint,
		"start_after":  req.StartAfter,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "rebuilt",
		"instance":     name,
		"project":      project,
		"image":        firstNonEmptyStr(req.RemoteAlias, req.Fingerprint),
		"started":      req.StartAfter,
		"preserved_ip": true,
	})
}

func (s *Server) handleLaunchBlankISOVM(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")

	var req struct {
		Project     string `json:"project"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Pool        string `json:"pool"`
		ISOPool     string `json:"iso_pool"`
		ISOVolume   string `json:"iso_volume"`
		RootSize    string `json:"root_size"`
		RootDiskBus string `json:"root_disk_bus"`
		Network     string `json:"network"`
		CPULimit    string `json:"cpu_limit"`
		MemoryLimit string `json:"memory_limit"`
		SecureBoot  bool   `json:"secure_boot"`
		StartNow    bool   `json:"start_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.ISOVolume = strings.TrimSpace(req.ISOVolume)
	if req.Name == "" || req.ISOVolume == "" {
		writeError(w, http.StatusBadRequest, "name and iso_volume are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.RootSize == "" {
		req.RootSize = "40GiB"
	}
	if req.CPULimit == "" {
		req.CPULimit = "2"
	}
	if req.MemoryLimit == "" {
		req.MemoryLimit = "4GiB"
	}
	if req.ISOPool == "" {
		req.ISOPool = req.Pool
	}
	if req.RootDiskBus == "" {
		req.RootDiskBus = "virtio-scsi"
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	sb := req.SecureBoot
	spec := incus.InstanceCreateSpec{
		Project:     req.Project,
		Name:        req.Name,
		Description: firstNonEmptyStr(strings.TrimSpace(req.Description), "Blank KVM VM booted from ISO: "+req.ISOVolume),
		Type:        "virtual-machine",
		SourceType:  "none",
		Profiles:    []string{"default"},
		Pool:        req.Pool,
		RootSize:    req.RootSize,
		RootDiskBus: req.RootDiskBus,
		Network:     req.Network,
		CPULimit:    req.CPULimit,
		MemoryLimit: req.MemoryLimit,
		SecureBoot:  &sb,
		ISOPool:     req.ISOPool,
		ISOVolume:   req.ISOVolume,
		StartNow:    req.StartNow,
	}
	op, err := conn.CreateInstance(r.Context(), spec)
	if err != nil {
		writeError(w, http.StatusBadGateway, "launch blank ISO VM: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, "wait blank ISO VM creation: "+wErr.Error())
			return
		}
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.blank_iso_vm", "instance", hostID+"/"+req.Project+"/"+req.Name, "success", map[string]any{
		"iso_pool":    req.ISOPool,
		"iso_volume":  req.ISOVolume,
		"secure_boot": req.SecureBoot,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":     "created",
		"name":       req.Name,
		"project":    req.Project,
		"iso_volume": req.ISOVolume,
		"started":    req.StartNow,
	})
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
