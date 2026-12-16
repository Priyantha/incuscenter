package api

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

// BuildVersion is injected at compile time via -ldflags "-X incuscenter/internal/api.BuildVersion=v0.3.0".
var BuildVersion = "dev"

// --- ID04 / ID05: Scoped Object Permissions (Per-Host / Per-Project RBAC Grants) ---

type userGrant struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Username  string    `json:"username"`
	HostID    string    `json:"host_id"`
	Project   string    `json:"project"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Server) handleListUserGrants(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT g.id, g.user_id, u.username, g.host_id, g.project, g.role, g.created_at
		FROM user_grants g
		JOIN users u ON u.id = g.user_id
		ORDER BY u.username ASC, g.host_id ASC, g.project ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []userGrant{}
	for rows.Next() {
		var g userGrant
		if rows.Scan(&g.ID, &g.UserID, &g.Username, &g.HostID, &g.Project, &g.Role, &g.CreatedAt) == nil {
			out = append(out, g)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

func (s *Server) handleCreateUserGrant(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		UserID  int64  `json:"user_id"`
		HostID  string `json:"host_id"`
		Project string `json:"project"`
		Role    string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.UserID <= 0 || !auth.ValidRole(auth.Role(req.Role)) {
		writeError(w, http.StatusBadRequest, "valid user_id and role (viewer|operator|admin) are required")
		return
	}
	if strings.TrimSpace(req.HostID) == "" {
		req.HostID = "*"
	}
	if strings.TrimSpace(req.Project) == "" {
		req.Project = "*"
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO user_grants (user_id, host_id, project, role)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, host_id, project) DO UPDATE SET role = excluded.role
	`, req.UserID, strings.TrimSpace(req.HostID), strings.TrimSpace(req.Project), req.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "rbac.grant.set", "user_grant", fmt.Sprintf("user:%d/%s/%s", req.UserID, req.HostID, req.Project), "success", map[string]any{"role": req.Role})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "saved"})
}

func (s *Server) handleDeleteUserGrant(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM user_grants WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "rbac.grant.delete", "user_grant", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- ST06: Copy Custom Storage Volume across Pools ---

func (s *Server) handleCopyStorageVolume(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	srcPool := r.PathValue("pool")
	srcName := r.PathValue("name")
	var req struct {
		TargetPool string `json:"target_pool"`
		TargetName string `json:"target_name"`
		VolumeOnly bool   `json:"volume_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.TargetPool = strings.TrimSpace(req.TargetPool)
	req.TargetName = strings.TrimSpace(req.TargetName)
	if req.TargetPool == "" {
		req.TargetPool = srcPool
	}
	if req.TargetName == "" {
		req.TargetName = srcName + "-copy"
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "volume.copy", "default", "volume", fmt.Sprintf("%s/%s → %s/%s", srcPool, srcName, req.TargetPool, req.TargetName))
	op, err := hc.CopyStorageVolume(r.Context(), srcPool, srcName, req.TargetPool, req.TargetName, req.VolumeOnly)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, op.ID, "failed", wErr.Error())
			}
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, "", "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "volume.copy", "volume", hostID+"/"+srcPool+"/"+srcName, "success", map[string]any{"target_pool": req.TargetPool, "target_name": req.TargetName})
	writeJSON(w, http.StatusCreated, map[string]any{"status": "copied", "target_pool": req.TargetPool, "target_name": req.TargetName})
}

// --- CL05, CL06, CL09: Cluster Groups, Failure Domains & Member Removal ---

func (s *Server) handleListClusterGroups(w http.ResponseWriter, r *http.Request) {
	hc := s.getHTTPConnector(w, r, r.PathValue("id"))
	if hc == nil {
		return
	}
	groups, err := hc.ListClusterGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if groups == nil {
		groups = []incus.ClusterGroup{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) handleCreateClusterGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var g incus.ClusterGroup
	if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		writeError(w, http.StatusBadRequest, "group name is required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.CreateClusterGroup(r.Context(), g); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.group.create", "cluster_group", hostID+"/"+g.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteClusterGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("group")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteClusterGroup(r.Context(), name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.group.delete", "cluster_group", hostID+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handlePatchClusterFailureDomain(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	member := r.PathValue("member")
	var req struct {
		FailureDomain string `json:"failure_domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.PatchClusterMemberFailureDomain(r.Context(), member, strings.TrimSpace(req.FailureDomain)); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.member.failure_domain", "cluster_member", hostID+"/"+member, "success", map[string]any{"failure_domain": req.FailureDomain})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteClusterMember(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	member := r.PathValue("member")
	force := r.URL.Query().Get("force") == "true"
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	if err := hc.DeleteClusterMember(r.Context(), member, force); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.member.remove", "cluster_member", hostID+"/"+member, "success", map[string]any{"force": force})
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

// --- SE02: Incus TLS Certificate Expiry Monitor ---

func (s *Server) handleListHostCertificates(w http.ResponseWriter, r *http.Request) {
	hc := s.getHTTPConnector(w, r, r.PathValue("id"))
	if hc == nil {
		return
	}
	certs, err := hc.ListCertificates(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	type certView struct {
		Fingerprint   string   `json:"fingerprint"`
		Name          string   `json:"name"`
		Type          string   `json:"type"`
		Restricted    bool     `json:"restricted"`
		Projects      []string `json:"projects"`
		Subject       string   `json:"subject"`
		NotAfter      string   `json:"not_after"`
		DaysRemaining int      `json:"days_remaining"`
		ExpiringSoon  bool     `json:"expiring_soon"`
	}
	out := make([]certView, 0, len(certs))
	now := time.Now().UTC()
	for _, c := range certs {
		v := certView{
			Fingerprint: c.Fingerprint,
			Name:        c.Name,
			Type:        c.Type,
			Restricted:  c.Restricted,
			Projects:    c.Projects,
		}
		if block, _ := pem.Decode([]byte(c.Certificate)); block != nil {
			if parsed, pErr := x509.ParseCertificate(block.Bytes); pErr == nil {
				v.Subject = parsed.Subject.String()
				v.NotAfter = parsed.NotAfter.UTC().Format(time.RFC3339)
				v.DaysRemaining = int(parsed.NotAfter.Sub(now).Hours() / 24)
				v.ExpiringSoon = v.DaysRemaining <= 30
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"certificates": out})
}

// --- SP01 / SP02 / SP03: Datastoreclusters (Storage Pool Groups) + Policy Compliance ---

type poolGroupMember struct {
	HostID   string `json:"host_id"`
	PoolName string `json:"pool_name"`
}

type storagePoolGroup struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	RequiredDriver string            `json:"required_driver"`
	MinFreePct     int               `json:"min_free_pct"`
	Members        []poolGroupMember `json:"members"`
	TotalBytes     int64             `json:"total_bytes"`
	UsedBytes      int64             `json:"used_bytes"`
	Compliant      bool              `json:"compliant"`
	Violations     []string          `json:"violations"`
}

func (s *Server) handleListStoragePoolGroups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, description, required_driver, min_free_pct, members_json FROM storage_pool_groups ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	poolIndex := map[string]incus.StoragePool{}
	for _, sn := range snaps {
		for _, p := range sn.StoragePools {
			poolIndex[sn.Host.ID+"/"+p.Name] = p
		}
	}

	out := []storagePoolGroup{}
	for rows.Next() {
		var g storagePoolGroup
		var membersJSON string
		if rows.Scan(&g.ID, &g.Name, &g.Description, &g.RequiredDriver, &g.MinFreePct, &membersJSON) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(membersJSON), &g.Members)
		g.Compliant = true
		g.Violations = []string{}
		for _, m := range g.Members {
			p, ok := poolIndex[m.HostID+"/"+m.PoolName]
			if !ok {
				g.Compliant = false
				g.Violations = append(g.Violations, fmt.Sprintf("%s/%s not found in inventory", m.HostID, m.PoolName))
				continue
			}
			if g.RequiredDriver != "" && !strings.EqualFold(p.Driver, g.RequiredDriver) {
				g.Compliant = false
				g.Violations = append(g.Violations, fmt.Sprintf("%s uses driver %s (policy requires %s)", p.Name, p.Driver, g.RequiredDriver))
			}
			if p.SpaceTotal != nil && p.SpaceUsed != nil && *p.SpaceTotal > 0 {
				g.TotalBytes += *p.SpaceTotal
				g.UsedBytes += *p.SpaceUsed
				freePct := int(((*p.SpaceTotal - *p.SpaceUsed) * 100) / *p.SpaceTotal)
				if freePct < g.MinFreePct {
					g.Compliant = false
					g.Violations = append(g.Violations, fmt.Sprintf("%s has %d%% free (policy min %d%%)", p.Name, freePct, g.MinFreePct))
				}
			}
		}
		out = append(out, g)
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out})
}

func (s *Server) handleCreateStoragePoolGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var g storagePoolGroup
	if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	g.Name = strings.TrimSpace(g.Name)
	if g.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if g.MinFreePct <= 0 {
		g.MinFreePct = 15
	}
	idHex, _ := crypto.RandomHex(6)
	g.ID = "spg-" + idHex
	mj, _ := json.Marshal(g.Members)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO storage_pool_groups (id, name, description, required_driver, min_free_pct, members_json)
		VALUES (?, ?, ?, ?, ?, ?)
	`, g.ID, g.Name, g.Description, strings.TrimSpace(g.RequiredDriver), g.MinFreePct, string(mj))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "storage.pool_group.create", "pool_group", g.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"id": g.ID})
}

func (s *Server) handleDeleteStoragePoolGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM storage_pool_groups WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "storage.pool_group.delete", "pool_group", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- GS05 / GS09: Guest OS Software Updates & Post-Deploy Script Library ---

func (s *Server) handleGuestUpdates(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var req struct {
		Action string `json:"action"` // "check" or "upgrade"
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Action != "upgrade" {
		req.Action = "check"
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	var script string
	if req.Action == "check" {
		script = `if command -v apt-get >/dev/null 2>&1; then apt-get update -qq && apt list --upgradable 2>/dev/null; elif command -v dnf >/dev/null 2>&1; then dnf check-update -q || true; elif command -v apk >/dev/null 2>&1; then apk update -q && apk version -l '<'; else echo "No supported package manager (apt/dnf/apk) found"; fi`
	} else {
		script = `if command -v apt-get >/dev/null 2>&1; then apt-get update -qq && apt-get upgrade -y; elif command -v dnf >/dev/null 2>&1; then dnf upgrade -y; elif command -v apk >/dev/null 2>&1; then apk upgrade; else echo "No supported package manager (apt/dnf/apk) found" >&2; exit 1; fi`
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	res, err := hc.ExecCommandCapture(ctx, project, name, []string{"/bin/sh", "-c", script})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "guest.updates."+req.Action, "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"rc": res.ReturnCode})
	writeJSON(w, http.StatusOK, res)
}

type guestScript struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Interpreter string    `json:"interpreter"`
	Body        string    `json:"body"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Server) handleListGuestScripts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, description, interpreter, body, created_at FROM guest_scripts ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []guestScript{}
	for rows.Next() {
		var sc guestScript
		if rows.Scan(&sc.ID, &sc.Name, &sc.Description, &sc.Interpreter, &sc.Body, &sc.CreatedAt) == nil {
			out = append(out, sc)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"scripts": out})
}

func (s *Server) handleCreateGuestScript(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var sc guestScript
	if err := json.NewDecoder(r.Body).Decode(&sc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	sc.Name = strings.TrimSpace(sc.Name)
	if sc.Name == "" || strings.TrimSpace(sc.Body) == "" {
		writeError(w, http.StatusBadRequest, "name and body are required")
		return
	}
	if sc.Interpreter == "" {
		sc.Interpreter = "/bin/sh"
	}
	idHex, _ := crypto.RandomHex(6)
	sc.ID = "scr-" + idHex
	_, err := s.db.ExecContext(r.Context(), `INSERT INTO guest_scripts (id, name, description, interpreter, body) VALUES (?, ?, ?, ?, ?)`,
		sc.ID, sc.Name, sc.Description, sc.Interpreter, sc.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "guest.script.create", "script", sc.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"script": sc})
}

func (s *Server) handleDeleteGuestScript(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM guest_scripts WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRunGuestScript(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	scriptID := r.PathValue("scriptId")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var sc guestScript
	if err := s.db.QueryRowContext(r.Context(), `SELECT id, name, interpreter, body FROM guest_scripts WHERE id = ?`, scriptID).
		Scan(&sc.ID, &sc.Name, &sc.Interpreter, &sc.Body); err != nil {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	res, err := hc.ExecCommandCapture(ctx, project, name, []string{sc.Interpreter, "-c", sc.Body})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "guest.script.run", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"script": sc.Name, "rc": res.ReturnCode})
	writeJSON(w, http.StatusOK, res)
}

// --- IM05 / IM07: Cross-Host Image Distribution ---

func (s *Server) handleDistributeImage(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	srcHostID := r.PathValue("id")
	fp := r.PathValue("fingerprint")
	var req struct {
		Project       string   `json:"project"`
		Alias         string   `json:"alias"`
		TargetHostIDs []string `json:"target_host_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if len(req.TargetHostIDs) == 0 {
		writeError(w, http.StatusBadRequest, "at least one target_host_id is required")
		return
	}
	srcHC := s.getHTTPConnector(w, r, srcHostID)
	if srcHC == nil {
		return
	}
	task, _ := s.tasks.Create(r.Context(), srcHostID, actor, "image.distribute", req.Project, "image", fp[:min(12, len(fp))])
	go func(tID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		for i, dstID := range req.TargetHostIDs {
			s.tasks.UpdateProgress(ctx, tID, (i*100)/len(req.TargetHostIDs), fmt.Sprintf("Streaming image to host %s...", dstID))
			dstConn, _, err := s.collector.GetConnector(ctx, dstID)
			if err != nil {
				s.tasks.Complete(ctx, tID, "", "failed", "target host "+dstID+": "+err.Error())
				return
			}
			dstHC, ok := dstConn.(*incus.HTTPConnector)
			if !ok {
				continue
			}
			rc, ct, err := srcHC.ExportImageStream(ctx, req.Project, fp)
			if err != nil {
				s.tasks.Complete(ctx, tID, "", "failed", "export image: "+err.Error())
				return
			}
			op, impErr := dstHC.ImportImageStream(ctx, req.Project, ct, req.Alias, rc)
			_ = rc.Close()
			if impErr != nil {
				s.tasks.Complete(ctx, tID, "", "failed", "import on "+dstID+": "+impErr.Error())
				return
			}
			if op != nil && op.ID != "" {
				if _, wErr := dstHC.WaitOperation(ctx, op.ID); wErr != nil {
					s.tasks.Complete(ctx, tID, op.ID, "failed", "wait import on "+dstID+": "+wErr.Error())
					return
				}
			}
		}
		s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Distributed image to %d host(s)", len(req.TargetHostIDs)))
		s.tasks.Complete(ctx, tID, "", "succeeded", "")
	}(task.ID)
	s.authSvc.RecordAudit(r.Context(), actor, "image.distribute", "image", srcHostID+"/"+fp[:min(12, len(fp))], "success", map[string]any{"targets": req.TargetHostIDs})
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

// --- VC03 / VC04 / AD02: Appliance Settings, Config Export/Import & GitHub Update Planner ---

func (s *Server) handleGetAppSettings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT key, value FROM app_settings`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	settings := map[string]string{
		"metric_retention_days": "7",
		"github_release_repo":   "Priyantha/incuscenter",
	}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			settings[k] = v
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
}

func (s *Server) handleSaveAppSettings(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Settings map[string]string `json:"settings"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if daysStr, ok := req.Settings["metric_retention_days"]; ok {
		d, err := strconv.Atoi(daysStr)
		if err != nil || d < 1 || d > 90 {
			writeError(w, http.StatusBadRequest, "metric_retention_days must be between 1 and 90")
			return
		}
	}
	for k, v := range req.Settings {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		_, _ = s.db.ExecContext(r.Context(), `
			INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP
		`, k, strings.TrimSpace(v))
	}
	s.authSvc.RecordAudit(r.Context(), actor, "settings.update", "system", "app_settings", "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) handleUpdatePlannerCheck(w http.ResponseWriter, r *http.Request) {
	repo := "Priyantha/incuscenter"
	_ = s.db.QueryRowContext(r.Context(), `SELECT value FROM app_settings WHERE key = 'github_release_repo'`).Scan(&repo)
	if strings.TrimSpace(repo) == "" {
		repo = "Priyantha/incuscenter"
	}
	client := &http.Client{Timeout: 8 * time.Second}
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "IncusCenter/"+BuildVersion)
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"current_version":  BuildVersion,
			"latest_version":   BuildVersion,
			"update_available": false,
			"error":            err.Error(),
		})
		return
	}
	defer resp.Body.Close()
	var gh struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&gh)
	latest := gh.TagName
	if latest == "" {
		latest = BuildVersion
	}
	isDev := BuildVersion == "dev" || strings.HasPrefix(BuildVersion, "dev-") || strings.Contains(BuildVersion, "-g")
	updateAvail := !isDev && latest != "" && latest != BuildVersion
	writeJSON(w, http.StatusOK, map[string]any{
		"current_version":  BuildVersion,
		"latest_version":   latest,
		"is_dev_build":     isDev,
		"update_available": updateAvail,
		"release_url":      gh.HTMLURL,
		"published_at":     gh.PublishedAt,
		"notes":            gh.Body,
	})
}

func (s *Server) handleExportConfigBundle(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	settings := map[string]string{}
	if rows, err := s.db.QueryContext(r.Context(), `SELECT key, value FROM app_settings`); err == nil {
		for rows.Next() {
			var k, v string
			if rows.Scan(&k, &v) == nil {
				settings[k] = v
			}
		}
		rows.Close()
	}
	rules := []map[string]any{}
	if rows, err := s.db.QueryContext(r.Context(), `SELECT name, metric, threshold, duration_sec, severity, enabled FROM alert_rules`); err == nil {
		for rows.Next() {
			var name, metric, sev string
			var thr float64
			var dur int
			var en bool
			if rows.Scan(&name, &metric, &thr, &dur, &sev, &en) == nil {
				rules = append(rules, map[string]any{"name": name, "metric": metric, "threshold": thr, "duration_sec": dur, "severity": sev, "enabled": en})
			}
		}
		rows.Close()
	}
	s.authSvc.RecordAudit(r.Context(), actor, "system.config.export", "system", "config_bundle", "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"schema_version": 1,
		"exported_at":    time.Now().UTC().Format(time.RFC3339),
		"version":        BuildVersion,
		"settings":       settings,
		"alert_rules":    rules,
	})
}

// --- NW07: Incus Traffic Classes / Service Listener Separation (core.*_address) ---

func (s *Server) handlePatchHostTrafficClasses(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		HTTPSAddress          *string `json:"core_https_address"`
		MetricsAddress        *string `json:"core_metrics_address"`
		StorageBucketsAddress *string `json:"core_storage_buckets_address"`
		BGPAddress            *string `json:"core_bgp_address"`
		DNSAddress            *string `json:"core_dns_address"`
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
	if req.HTTPSAddress != nil {
		cfg["core.https_address"] = strings.TrimSpace(*req.HTTPSAddress)
	}
	if req.MetricsAddress != nil {
		cfg["core.metrics_address"] = strings.TrimSpace(*req.MetricsAddress)
	}
	if req.StorageBucketsAddress != nil {
		cfg["core.storage_buckets_address"] = strings.TrimSpace(*req.StorageBucketsAddress)
	}
	if req.BGPAddress != nil {
		cfg["core.bgp_address"] = strings.TrimSpace(*req.BGPAddress)
	}
	if req.DNSAddress != nil {
		cfg["core.dns_address"] = strings.TrimSpace(*req.DNSAddress)
	}
	if len(cfg) == 0 {
		writeError(w, http.StatusBadRequest, "no traffic class listener fields provided")
		return
	}
	if err := hc.PatchServerBGP(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "host.traffic_classes.update", "host", hostID, "success", map[string]any{"keys": cfg})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}
