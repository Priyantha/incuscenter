package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
	"incuscenter/internal/outbound"
)

const maxInstanceFileCopyBytes int64 = 16 * 1024 * 1024 // 16 MiB hard cap; fail closed with 413 above this

// Incus 7.8 Day-1 Feature Support:
// - network_type_routed (managed routed networks with ipv4.subnets/ipv6.subnets/parent/vlan/vrf)
// - backup_import_copy (X-Incus-copy: true, handled in handlers_backup_verify.go & handlers_guest_files_backups.go)
// - amd_sev_snp (security.sev.policy.snp, handled in InstanceCreateSpec & CreateInstance)
// - projects_restricted_migrations_servers & projects_restricted_networks_peers
// - authorization_view_sensitive (masking cloud-init.*, environment.*, systemd.credential.*, user.* for read-only viewers)
// - storage_volume_snapshot_state (GET /1.0/storage-pools/{pool}/volumes/{type}/{volume}/snapshots/{snap}/state)
// - logging_loki_tenant (logging.<name>.target.tenant)
// - instances_debug_repair_discard_bitmaps (POST /1.0/instances/{name}/debug/repair)
// - IncusOS native metrics (incusos_* from /1.0/metrics)

var (
	incus78Extensions = []string{
		"network_type_routed",
		"backup_import_copy",
		"amd_sev_snp",
		"projects_restricted_migrations_servers",
		"projects_restricted_networks_peers",
		"authorization_view_sensitive",
		"storage_volume_snapshot_state",
		"logging_loki_tenant",
		"instances_debug_repair_discard_bitmaps",
		"image_import_alias_description",
	}
	reLokiTargetName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$`)
	reNetName78      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,14}$`)
)

func (s *Server) registerIncus78Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/hosts/{id}/capabilities/7.8", s.authSvc.RequireRole(auth.RoleViewer, s.handleHostIncus78Capabilities))
	mux.HandleFunc("POST /api/v1/hosts/{id}/networks/routed", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateRoutedNetwork))
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/snapshots/{snap}/state", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetVolumeSnapshotState))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/repair", s.authSvc.RequireRole(auth.RoleOperator, s.handleRepairInstance))
	mux.HandleFunc("POST /api/v1/hosts/{id}/logging/loki", s.authSvc.RequireRole(auth.RoleAdmin, s.handleConfigureLokiLogging))
	mux.HandleFunc("PATCH /api/v1/hosts/{id}/projects/{name}/restrictions-78", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateProject78Restrictions))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/projects/{name}/restrictions-78", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateProject78Restrictions))
	mux.HandleFunc("GET /api/v1/hosts/{id}/instances/{name}/files/info", s.authSvc.RequireRole(auth.RoleOperator, s.handleGetInstanceFileInfo))
	mux.HandleFunc("POST /api/v1/hosts/{id}/instances/{name}/files/copy", s.authSvc.RequireRole(auth.RoleOperator, s.handleCopyInstanceFile))
	mux.HandleFunc("GET /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/files/info", s.authSvc.RequireRole(auth.RoleOperator, s.handleGetVolumeFileInfo))
	mux.HandleFunc("POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/files/copy", s.authSvc.RequireRole(auth.RoleOperator, s.handleCopyVolumeFile))
	mux.HandleFunc("POST /api/v1/hosts/{id}/images/upload", s.authSvc.RequireRole(auth.RoleOperator, s.handleUploadImageWithAliases))
	mux.HandleFunc("GET /api/v1/hosts/{id}/debug/locks", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetHostDebugLocks))
}

func isSensitiveIncusConfigKey(key string) bool {
	return strings.HasPrefix(key, "cloud-init.") ||
		strings.HasPrefix(key, "environment.") ||
		strings.HasPrefix(key, "systemd.credential.") ||
		strings.HasPrefix(key, "systemd.credential-binary.") ||
		strings.HasPrefix(key, "user.")
}

// sanitizeInstanceSensitiveConfig enforces Incus 7.8's authorization_view_sensitive boundary
// for read-only viewers so secrets in cloud-init.*, environment.*, systemd.credential.* and user.*
// are never disclosed to users without operator privileges on the instance.
func sanitizeInstanceSensitiveConfig(inst *incus.Instance) int {
	if inst == nil {
		return 0
	}
	redacted := 0
	for k := range inst.Config {
		if isSensitiveIncusConfigKey(k) {
			delete(inst.Config, k)
			redacted++
		}
	}
	for k := range inst.ExpandedConfig {
		if isSensitiveIncusConfigKey(k) {
			delete(inst.ExpandedConfig, k)
		}
	}
	if len(inst.ConfigOrigins) > 0 {
		filtered := inst.ConfigOrigins[:0]
		for _, co := range inst.ConfigOrigins {
			if !isSensitiveIncusConfigKey(co.Key) {
				filtered = append(filtered, co)
			}
		}
		inst.ConfigOrigins = filtered
	}
	return redacted
}

func (s *Server) handleHostIncus78Capabilities(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	info, err := conn.GetServerInfo(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	extSet := make(map[string]bool, len(info.APIExtensions))
	for _, e := range info.APIExtensions {
		extSet[e] = true
	}
	caps := make(map[string]bool, len(incus78Extensions))
	supportedCount := 0
	for _, ext := range incus78Extensions {
		ok := extSet[ext]
		caps[ext] = ok
		if ok {
			supportedCount++
		}
	}
	var incusOSMetrics map[string]float64
	if snap, sErr := s.collector.GetHostSnapshot(r.Context(), hostID); sErr == nil && snap != nil {
		incusOSMetrics = snap.IncusOSMetrics
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host_id":          hostID,
		"server_version":   info.Environment.ServerVersion,
		"supported_count":  supportedCount,
		"total_extensions": len(incus78Extensions),
		"extensions":       caps,
		"incus_os_metrics": incusOSMetrics,
	})
}

func (s *Server) handleCreateRoutedNetwork(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		IPv4Subnets string `json:"ipv4_subnets"`
		IPv6Subnets string `json:"ipv6_subnets"`
		Parent      string `json:"parent"`
		VLAN        string `json:"vlan"`
		VRF         string `json:"vrf"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.IPv4Subnets = strings.TrimSpace(req.IPv4Subnets)
	req.IPv6Subnets = strings.TrimSpace(req.IPv6Subnets)
	if !reNetName78.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "invalid network name (1..15 alphanumeric/._- chars)")
		return
	}
	if req.IPv4Subnets == "" && req.IPv6Subnets == "" {
		writeError(w, http.StatusBadRequest, "at least one of ipv4_subnets or ipv6_subnets is required for a routed network")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	clusterCfg := map[string]string{}
	memberCfg := map[string]string{}
	if req.IPv4Subnets != "" {
		clusterCfg["ipv4.subnets"] = req.IPv4Subnets
	}
	if req.IPv6Subnets != "" {
		clusterCfg["ipv6.subnets"] = req.IPv6Subnets
	}
	if strings.TrimSpace(req.Parent) != "" {
		memberCfg["parent"] = strings.TrimSpace(req.Parent)
	}
	if strings.TrimSpace(req.VLAN) != "" {
		memberCfg["vlan"] = strings.TrimSpace(req.VLAN)
	}
	if strings.TrimSpace(req.VRF) != "" {
		memberCfg["vrf"] = strings.TrimSpace(req.VRF)
	}

	// On a multi-node Incus cluster, routed networks require per-member (?target=<member>)
	// preparation followed by the cluster-wide commit.
	var clusterTargets []string
	if cms, mErr := conn.ListClusterMembers(r.Context()); mErr == nil && len(cms) > 1 {
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Online") {
				clusterTargets = append(clusterTargets, m.ServerName)
			}
		}
	}
	if len(clusterTargets) > 1 {
		hc, ok := conn.(*incus.HTTPConnector)
		if !ok {
			writeError(w, http.StatusNotImplemented, "cluster-wide routed network creation requires HTTP connector")
			return
		}
		for _, member := range clusterTargets {
			if err := hc.CreateNetworkForTarget(r.Context(), member, req.Name, "routed", "", memberCfg); err != nil {
				writeError(w, http.StatusBadGateway, fmt.Sprintf("prepare routed network on member %s failed: %v", member, err))
				return
			}
		}
		if err := hc.CreateNetworkForTarget(r.Context(), "", req.Name, "routed", strings.TrimSpace(req.Description), clusterCfg); err != nil {
			writeError(w, http.StatusBadGateway, "commit cluster-wide routed network failed: "+err.Error())
			return
		}
	} else {
		cfg := map[string]string{}
		for k, v := range clusterCfg {
			cfg[k] = v
		}
		for k, v := range memberCfg {
			cfg[k] = v
		}
		if err := conn.CreateNetwork(r.Context(), req.Name, "routed", strings.TrimSpace(req.Description), cfg); err != nil {
			writeError(w, http.StatusBadGateway, "create routed network failed: "+err.Error())
			return
		}
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "network.routed.create", "network", hostID+"/"+req.Name, "success", map[string]any{
		"ipv4_subnets":    req.IPv4Subnets,
		"ipv6_subnets":    req.IPv6Subnets,
		"cluster_members": clusterTargets,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":            req.Name,
		"type":            "routed",
		"cluster_members": clusterTargets,
		"config":          clusterCfg,
		"member_config":   memberCfg,
	})
}

func (s *Server) handleGetVolumeSnapshotState(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	volType := r.PathValue("type")
	volume := r.PathValue("volume")
	snap := r.PathValue("snap")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	state, err := hc.GetStorageVolumeSnapshotState(r.Context(), project, pool, volType, volume, snap)
	if err != nil {
		writeError(w, http.StatusBadGateway, "volume snapshot state failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool":     pool,
		"type":     volType,
		"volume":   volume,
		"snapshot": snap,
		"usage":    state.Usage,
	})
}

func (s *Server) handleRepairInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	var req struct {
		Project string `json:"project"`
		Action  string `json:"action"` // discard-bitmaps | rebuild-config-volume | rebuild-nvram
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	req.Action = strings.TrimSpace(req.Action)
	switch req.Action {
	case "discard-bitmaps", "rebuild-config-volume", "rebuild-nvram":
	default:
		writeError(w, http.StatusBadRequest, "action must be one of: discard-bitmaps, rebuild-config-volume, rebuild-nvram")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	op, err := hc.RepairInstance(r.Context(), req.Project, name, req.Action)
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), actor, "instance.repair", "instance", hostID+"/"+req.Project+"/"+name, "failed", map[string]any{"action": req.Action, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "instance repair failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			s.authSvc.RecordAudit(r.Context(), actor, "instance.repair", "instance", hostID+"/"+req.Project+"/"+name, "failed", map[string]any{"action": req.Action, "error": wErr.Error()})
			writeError(w, http.StatusBadGateway, "instance repair operation failed: "+wErr.Error())
			return
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.repair", "instance", hostID+"/"+req.Project+"/"+name, "success", map[string]any{"action": req.Action})
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "repaired",
		"instance": name,
		"action":   req.Action,
	})
}

func (s *Server) handleConfigureLokiLogging(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Tenant  string `json:"tenant"`
		Types   string `json:"types"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Address = strings.TrimSpace(req.Address)
	req.Tenant = strings.TrimSpace(req.Tenant)
	req.Types = strings.TrimSpace(req.Types)
	if !reLokiTargetName.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "invalid logging target name")
		return
	}
	if req.Address == "" || (!strings.HasPrefix(req.Address, "http://") && !strings.HasPrefix(req.Address, "https://")) {
		writeError(w, http.StatusBadRequest, "address must be an http:// or https:// Loki endpoint URL")
		return
	}
	if err := outbound.Check(req.Address); err != nil {
		writeError(w, http.StatusBadRequest, "Loki address blocked by outbound SSRF policy: "+err.Error())
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	prefix := fmt.Sprintf("logging.%s", req.Name)
	cfg := map[string]string{
		prefix + ".target.type":    "loki",
		prefix + ".target.address": req.Address,
	}
	if req.Tenant != "" {
		cfg[prefix+".target.tenant"] = req.Tenant
	}
	if req.Types != "" {
		cfg[prefix+".types"] = req.Types
	}
	if err := hc.PatchServerConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadGateway, "configure Loki logging failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.logging.loki", "host", hostID, "success", map[string]any{"target": req.Name, "tenant": req.Tenant})
	writeJSON(w, http.StatusOK, map[string]any{"status": "configured", "target": req.Name, "config": cfg})
}

func (s *Server) handleUpdateProject78Restrictions(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	projName := r.PathValue("name")
	var req struct {
		Description                 *string `json:"description,omitempty"`
		Restricted                  *bool   `json:"restricted,omitempty"`
		RestrictedMigrationsServers string  `json:"restricted_migrations_servers"`
		RestrictedNetworksPeers     string  `json:"restricted_networks_peers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	cfg := map[string]string{}
	if req.Restricted != nil {
		if *req.Restricted {
			cfg["restricted"] = "true"
		} else {
			cfg["restricted"] = "false"
		}
	}
	if v := strings.TrimSpace(req.RestrictedMigrationsServers); v != "" {
		cfg["restricted.migrations.servers"] = v
	}
	if v := strings.TrimSpace(req.RestrictedNetworksPeers); v != "" {
		cfg["restricted.networks.peers"] = v
	}
	var descPtr *string
	if req.Description != nil && strings.TrimSpace(*req.Description) != "" {
		d := strings.TrimSpace(*req.Description)
		descPtr = &d
	}
	if len(cfg) == 0 && descPtr == nil {
		writeError(w, http.StatusBadRequest, "at least one restriction key or description is required")
		return
	}
	// Use PATCH /1.0/projects/{name} so existing project limits, restrictions, and description are preserved.
	if err := hc.PatchProject(r.Context(), projName, descPtr, cfg); err != nil {
		writeError(w, http.StatusBadGateway, "patch project restrictions failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "project.restrictions.patch", "project", hostID+"/"+projName, "success", map[string]any{
		"keys": cfg,
	})
	writeJSON(w, http.StatusOK, map[string]any{"project": projName, "patched_config": cfg})
}

func (s *Server) handleGetInstanceFileInfo(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" || !strings.HasPrefix(filePath, "/") {
		writeError(w, http.StatusBadRequest, "absolute path query parameter is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	info, err := hc.GetInstanceFileInfo(r.Context(), project, name, filePath)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleCopyInstanceFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	srcHostID := r.PathValue("id")
	srcName := r.PathValue("name")
	var req struct {
		SourceProject    string `json:"source_project"`
		SourcePath       string `json:"source_path"`
		TargetHostID     string `json:"target_host_id"`
		TargetProject    string `json:"target_project"`
		TargetInstance   string `json:"target_instance"`
		TargetPath       string `json:"target_path"`
		Mode             string `json:"mode"`
		Recursive        bool   `json:"recursive"`
		PreserveSymlinks bool   `json:"preserve_symlinks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.SourceProject == "" {
		req.SourceProject = "default"
	}
	if req.TargetHostID == "" {
		req.TargetHostID = srcHostID
	}
	if req.TargetProject == "" {
		req.TargetProject = req.SourceProject
	}
	req.SourcePath = strings.TrimSpace(req.SourcePath)
	req.TargetInstance = strings.TrimSpace(req.TargetInstance)
	req.TargetPath = strings.TrimSpace(req.TargetPath)
	if !strings.HasPrefix(req.SourcePath, "/") || !strings.HasPrefix(req.TargetPath, "/") || req.TargetInstance == "" {
		writeError(w, http.StatusBadRequest, "absolute source_path, target_path, and target_instance are required")
		return
	}
	srcHC := s.getHTTPConnector(w, r, srcHostID)
	if srcHC == nil {
		return
	}
	dstConn, _, err := s.collector.GetConnector(r.Context(), req.TargetHostID)
	if err != nil {
		writeError(w, http.StatusNotFound, "target host: "+err.Error())
		return
	}
	// Pre-check type & size via HEAD /files so oversized files fail closed (413) before reading or writing.
	info, _ := srcHC.GetInstanceFileInfo(r.Context(), req.SourceProject, srcName, req.SourcePath)
	if info != nil && info.Type == "directory" {
		if !req.Recursive {
			writeError(w, http.StatusBadRequest, "source_path is a directory; set recursive=true to copy directories")
			return
		}
		dstHC := s.getHTTPConnector(w, r, req.TargetHostID)
		if dstHC == nil {
			return
		}
		copiedFiles, totalBytes, tooLarge, copyErr := copyInstanceDirectoryRecursive(r.Context(), srcHC, dstHC, req.SourceProject, srcName, req.TargetProject, req.TargetInstance, req.SourcePath, req.TargetPath, req.PreserveSymlinks, 0)
		if tooLarge {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("recursive directory copy exceeded %d byte / entry limit", maxInstanceFileCopyBytes))
			return
		}
		if copyErr != nil {
			writeError(w, http.StatusBadGateway, "recursive directory copy failed: "+copyErr.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "instance.file.copy", "instance", srcHostID+"/"+srcName, "success", map[string]any{
			"source_path": req.SourcePath, "target_instance": req.TargetInstance, "target_path": req.TargetPath,
			"recursive": true, "entries": copiedFiles, "bytes": totalBytes,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "copied", "recursive": true, "entries": copiedFiles, "bytes": totalBytes,
			"source_instance": srcName, "target_instance": req.TargetInstance, "target_path": req.TargetPath,
		})
		return
	}
	if info != nil && info.Type == "symlink" && req.PreserveSymlinks {
		dstHC := s.getHTTPConnector(w, r, req.TargetHostID)
		if dstHC == nil {
			return
		}
		targetData, tooLarge, err := srcHC.ReadInstanceFileBounded(r.Context(), req.SourceProject, srcName, req.SourcePath, 4096)
		if err != nil || tooLarge {
			writeError(w, http.StatusBadGateway, "read symlink target failed")
			return
		}
		if err := dstHC.WriteInstanceEntry(r.Context(), req.TargetProject, req.TargetInstance, req.TargetPath, "symlink", strings.TrimSpace(string(targetData)), "0777"); err != nil {
			writeError(w, http.StatusBadGateway, "write symlink failed: "+err.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "instance.file.copy", "instance", srcHostID+"/"+srcName, "success", map[string]any{
			"source_path": req.SourcePath, "target_instance": req.TargetInstance, "target_path": req.TargetPath, "symlink": true,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "copied", "type": "symlink", "symlink_target": strings.TrimSpace(string(targetData)),
			"source_instance": srcName, "target_instance": req.TargetInstance, "target_path": req.TargetPath,
		})
		return
	}
	if info != nil && info.Size > maxInstanceFileCopyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("source file size (%d bytes) exceeds %d byte copy limit", info.Size, maxInstanceFileCopyBytes))
		return
	}
	data, tooLarge, err := srcHC.ReadInstanceFileBounded(r.Context(), req.SourceProject, srcName, req.SourcePath, maxInstanceFileCopyBytes)
	if err != nil {
		writeError(w, http.StatusBadGateway, "read source file failed: "+err.Error())
		return
	}
	if tooLarge {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("source file exceeds %d byte copy limit; copy aborted without writing", maxInstanceFileCopyBytes))
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "0644"
	}
	if err := dstConn.WriteInstanceFile(r.Context(), req.TargetProject, req.TargetInstance, req.TargetPath, data, mode); err != nil {
		writeError(w, http.StatusBadGateway, "write target file failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.file.copy", "instance", srcHostID+"/"+srcName, "success", map[string]any{
		"source_path":     req.SourcePath,
		"target_host_id":  req.TargetHostID,
		"target_instance": req.TargetInstance,
		"target_path":     req.TargetPath,
		"bytes":           len(data),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "copied",
		"bytes":           len(data),
		"source_instance": srcName,
		"target_instance": req.TargetInstance,
		"target_path":     req.TargetPath,
	})
}

func (s *Server) handleGetHostDebugLocks(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	locks, err := hc.GetDebugLocks(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"host_id": hostID, "locks": locks})
}

func (s *Server) handleGetVolumeFileInfo(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	volType := r.PathValue("type")
	volume := r.PathValue("volume")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" || !strings.HasPrefix(filePath, "/") {
		writeError(w, http.StatusBadRequest, "absolute path query parameter is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	info, err := hc.GetVolumeFileInfo(r.Context(), project, pool, volType, volume, filePath)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleCopyVolumeFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	srcHostID := r.PathValue("id")
	srcPool := r.PathValue("pool")
	srcType := r.PathValue("type")
	srcVol := r.PathValue("volume")
	var req struct {
		SourceProject    string `json:"source_project"`
		SourcePath       string `json:"source_path"`
		TargetHostID     string `json:"target_host_id"`
		TargetProject    string `json:"target_project"`
		TargetPool       string `json:"target_pool"`
		TargetType       string `json:"target_type"`
		TargetVolume     string `json:"target_volume"`
		TargetPath       string `json:"target_path"`
		Mode             string `json:"mode"`
		Recursive        bool   `json:"recursive"`
		PreserveSymlinks bool   `json:"preserve_symlinks"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.SourceProject == "" {
		req.SourceProject = "default"
	}
	if req.TargetHostID == "" {
		req.TargetHostID = srcHostID
	}
	if req.TargetProject == "" {
		req.TargetProject = req.SourceProject
	}
	if req.TargetPool == "" {
		req.TargetPool = srcPool
	}
	if req.TargetType == "" {
		req.TargetType = srcType
	}
	req.SourcePath = strings.TrimSpace(req.SourcePath)
	req.TargetVolume = strings.TrimSpace(req.TargetVolume)
	req.TargetPath = strings.TrimSpace(req.TargetPath)
	if !strings.HasPrefix(req.SourcePath, "/") || !strings.HasPrefix(req.TargetPath, "/") || req.TargetVolume == "" {
		writeError(w, http.StatusBadRequest, "absolute source_path, target_path, and target_volume are required")
		return
	}
	srcHC := s.getHTTPConnector(w, r, srcHostID)
	if srcHC == nil {
		return
	}
	dstHC := s.getHTTPConnector(w, r, req.TargetHostID)
	if dstHC == nil {
		return
	}
	info, _ := srcHC.GetVolumeFileInfo(r.Context(), req.SourceProject, srcPool, srcType, srcVol, req.SourcePath)
	if info != nil && info.Type == "directory" {
		if !req.Recursive {
			writeError(w, http.StatusBadRequest, "source_path is a directory; set recursive=true to copy directories")
			return
		}
		copiedEntries, totalBytes, tooLarge, copyErr := copyVolumeDirectoryRecursive(r.Context(), srcHC, dstHC, req.SourceProject, srcPool, srcType, srcVol, req.TargetProject, req.TargetPool, req.TargetType, req.TargetVolume, req.SourcePath, req.TargetPath, req.PreserveSymlinks, 0)
		if tooLarge {
			writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("recursive volume directory copy exceeded %d byte / entry limit", maxInstanceFileCopyBytes))
			return
		}
		if copyErr != nil {
			writeError(w, http.StatusBadGateway, "recursive volume directory copy failed: "+copyErr.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.file.copy", "volume", srcHostID+"/"+srcPool+"/"+srcVol, "success", map[string]any{
			"source_path": req.SourcePath, "target_volume": req.TargetVolume, "target_path": req.TargetPath,
			"recursive": true, "entries": copiedEntries, "bytes": totalBytes,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "copied", "recursive": true, "entries": copiedEntries, "bytes": totalBytes,
			"source_volume": srcVol, "target_volume": req.TargetVolume, "target_path": req.TargetPath,
		})
		return
	}
	if info != nil && info.Type == "symlink" && req.PreserveSymlinks {
		targetData, tooLarge, lErr := srcHC.ReadVolumeFileBounded(r.Context(), req.SourceProject, srcPool, srcType, srcVol, req.SourcePath, 4096)
		if lErr != nil || tooLarge {
			writeError(w, http.StatusBadGateway, "read volume symlink target failed")
			return
		}
		if wErr := dstHC.WriteVolumeEntry(r.Context(), req.TargetProject, req.TargetPool, req.TargetType, req.TargetVolume, req.TargetPath, "symlink", strings.TrimSpace(string(targetData)), "0777"); wErr != nil {
			writeError(w, http.StatusBadGateway, "write volume symlink failed: "+wErr.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.file.copy", "volume", srcHostID+"/"+srcPool+"/"+srcVol, "success", map[string]any{
			"source_path": req.SourcePath, "target_volume": req.TargetVolume, "target_path": req.TargetPath, "symlink": true,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "copied", "type": "symlink", "symlink_target": strings.TrimSpace(string(targetData)),
			"source_volume": srcVol, "target_volume": req.TargetVolume, "target_path": req.TargetPath,
		})
		return
	}
	if info != nil && info.Size > maxInstanceFileCopyBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("source volume file size (%d bytes) exceeds %d byte copy limit", info.Size, maxInstanceFileCopyBytes))
		return
	}
	data, tooLarge, err := srcHC.ReadVolumeFileBounded(r.Context(), req.SourceProject, srcPool, srcType, srcVol, req.SourcePath, maxInstanceFileCopyBytes)
	if err != nil {
		writeError(w, http.StatusBadGateway, "read source volume file failed: "+err.Error())
		return
	}
	if tooLarge {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("source volume file exceeds %d byte copy limit; copy aborted without writing", maxInstanceFileCopyBytes))
		return
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "0644"
	}
	if err := dstHC.WriteVolumeFile(r.Context(), req.TargetProject, req.TargetPool, req.TargetType, req.TargetVolume, req.TargetPath, data, mode); err != nil {
		writeError(w, http.StatusBadGateway, "write target volume file failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.volume.file.copy", "volume", srcHostID+"/"+srcPool+"/"+srcVol, "success", map[string]any{
		"source_path":   req.SourcePath,
		"target_host":   req.TargetHostID,
		"target_pool":   req.TargetPool,
		"target_volume": req.TargetVolume,
		"target_path":   req.TargetPath,
		"bytes":         len(data),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "copied",
		"bytes":         len(data),
		"source_volume": srcVol,
		"target_volume": req.TargetVolume,
		"target_path":   req.TargetPath,
	})
}

func (s *Server) handleUploadImageWithAliases(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	project := strings.TrimSpace(r.URL.Query().Get("project"))
	if project == "" {
		project = "default"
	}
	aliasName := strings.TrimSpace(r.URL.Query().Get("alias"))
	aliasDesc := strings.TrimSpace(r.URL.Query().Get("alias_description"))
	public := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("public")), "true") || r.URL.Query().Get("public") == "1"

	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	var aliases []incus.ImageAliasSpec
	if aliasName != "" {
		aliases = append(aliases, incus.ImageAliasSpec{Name: aliasName, Description: aliasDesc})
	}
	ct := r.Header.Get("Content-Type")
	op, err := hc.UploadImageWithAliases(r.Context(), project, aliases, public, ct, r.Body)
	if err != nil {
		writeError(w, http.StatusBadGateway, "image upload failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, "image upload operation failed: "+wErr.Error())
			return
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "image.upload", "host", hostID, "success", map[string]any{
		"project":           project,
		"alias":             aliasName,
		"alias_description": aliasDesc,
		"public":            public,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":            "uploaded",
		"project":           project,
		"alias":             aliasName,
		"alias_description": aliasDesc,
		"public":            public,
	})
}
