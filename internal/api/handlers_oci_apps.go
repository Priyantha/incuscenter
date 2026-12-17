package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

type ociRegistryRecord struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	RegistryURL    string    `json:"registry_url"`
	Username       string    `json:"username"`
	HasCredentials bool      `json:"has_credentials"`
	ProjectScope   string    `json:"project_scope"`
	CreatedAt      time.Time `json:"created_at"`
}

func (s *Server) handleListOCIRegistries(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, registry_url, username, encrypted_password, project_scope, created_at
		FROM oci_registries ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []ociRegistryRecord{}
	for rows.Next() {
		var rec ociRegistryRecord
		var encPass string
		if rows.Scan(&rec.ID, &rec.Name, &rec.RegistryURL, &rec.Username, &encPass, &rec.ProjectScope, &rec.CreatedAt) == nil {
			rec.HasCredentials = encPass != ""
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"registries": out})
}

func (s *Server) handleCreateOCIRegistry(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name         string `json:"name"`
		RegistryURL  string `json:"registry_url"`
		Username     string `json:"username"`
		Password     string `json:"password"`
		ProjectScope string `json:"project_scope"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.RegistryURL = strings.TrimRight(strings.TrimSpace(req.RegistryURL), "/")
	if req.Name == "" || req.RegistryURL == "" {
		writeError(w, http.StatusBadRequest, "name and registry_url are required")
		return
	}
	encPass := ""
	if strings.TrimSpace(req.Password) != "" {
		var err error
		encPass, err = s.vault.Encrypt([]byte(strings.TrimSpace(req.Password)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to encrypt registry credential")
			return
		}
	}
	hexID, _ := crypto.RandomHex(6)
	id := "reg-" + hexID
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO oci_registries (id, name, registry_url, username, encrypted_password, project_scope)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.RegistryURL, strings.TrimSpace(req.Username), encPass, strings.TrimSpace(req.ProjectScope))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "oci.registry.create", "oci_registry", req.Name, "success", map[string]any{
		"registry_url":  req.RegistryURL,
		"project_scope": req.ProjectScope,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) handleDeleteOCIRegistry(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM oci_registries WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "oci.registry.delete", "oci_registry", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleRollbackOrRebuildOCI performs a safe 1-click rollback (SC06) or in-place upgrade/rebuild (BE10)
// to a specific OCI revision or new tag/digest while preserving all attached custom data volumes (DN02).
func (s *Server) handleRollbackOrRebuildOCI(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	revID := r.PathValue("id")

	var req struct {
		NewTag            string `json:"new_tag,omitempty"`
		NewManifestDigest string `json:"new_manifest_digest,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	var hostID, project, instName, registry, repo, tag, digest, entrypoint, volumesJSON, portsJSON, probeURL string
	err := s.db.QueryRowContext(r.Context(), `
		SELECT host_id, project, instance_name, registry, repository, tag, manifest_digest,
		       entrypoint, volumes_json, ports_json, probe_url
		FROM oci_revisions WHERE id = ?
	`, revID).Scan(&hostID, &project, &instName, &registry, &repo, &tag, &digest, &entrypoint, &volumesJSON, &portsJSON, &probeURL)
	if err != nil {
		writeError(w, http.StatusNotFound, "OCI revision not found")
		return
	}

	targetTag := tag
	targetDigest := digest
	action := "oci.rollback"
	if strings.TrimSpace(req.NewTag) != "" {
		targetTag = strings.TrimSpace(req.NewTag)
		targetDigest = strings.TrimSpace(req.NewManifestDigest)
		action = "oci.rebuild"
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// Read current instance to preserve its live environment variables, limits, profiles and network!
	curInst, err := conn.GetInstance(r.Context(), project, instName)
	if err != nil {
		writeError(w, http.StatusNotFound, "current OCI instance not found on host: "+err.Error())
		return
	}

	env := map[string]string{}
	for k, v := range curInst.Config {
		if strings.HasPrefix(k, "environment.") {
			env[strings.TrimPrefix(k, "environment.")] = v
		}
	}
	var vols []incus.OCIVolumeMount
	_ = json.Unmarshal([]byte(volumesJSON), &vols)
	for i := range vols {
		// Never recreate existing custom volumes on rollback/rebuild — preserve persistent data (DN02)!
		vols[i].CreateNew = false
	}
	var ports []incus.OCIPortPublish
	_ = json.Unmarshal([]byte(portsJSON), &ports)

	spec := incus.OCIDeploySpec{
		Project:        project,
		Name:           instName,
		Description:    curInst.Description,
		Registry:       registry,
		Repository:     repo,
		Tag:            targetTag,
		ManifestDigest: targetDigest,
		Profiles:       curInst.Profiles,
		Network:        curInst.ExpandedDevices["eth0"]["network"],
		Entrypoint:     entrypoint,
		CPULimit:       curInst.Config["limits.cpu"],
		MemoryLimit:    curInst.Config["limits.memory"],
		Env:            env,
		Volumes:        vols,
		Ports:          ports,
		AutoStart:      curInst.Config["boot.autostart"] == "true",
		StartNow:       true,
		ProbeURL:       probeURL,
	}

	task, _ := s.tasks.Create(r.Context(), hostID, actor, action, project, "instance", fmt.Sprintf("%s → %s:%s", instName, repo, targetTag))

	go func(tID string, sp incus.OCIDeploySpec, u *auth.User) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()

		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 15, "Stopping existing OCI container (preserving custom volumes)...")
		}
		if sop, sErr := conn.UpdateInstanceState(ctx, sp.Project, sp.Name, "stop", false, 30); sErr == nil && sop != nil && sop.ID != "" {
			_, _ = conn.WaitOperation(ctx, sop.ID)
		}

		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 35, "Removing old container shell (custom volumes stay intact)...")
		}
		if dop, dErr := conn.DeleteInstance(ctx, sp.Project, sp.Name); dErr != nil {
			if tID != "" {
				s.tasks.Complete(ctx, tID, "", "failed", "delete old container: "+dErr.Error())
			}
			return
		} else if dop != nil && dop.ID != "" {
			if _, wErr := conn.WaitOperation(ctx, dop.ID); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, dop.ID, "failed", wErr.Error())
				}
				return
			}
		}

		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 60, fmt.Sprintf("Deploying %s:%s...", sp.Repository, sp.Tag))
		}
		cop, cErr := conn.CreateOCIInstance(ctx, sp)
		if cErr != nil {
			if tID != "" {
				s.tasks.Complete(ctx, tID, "", "failed", "recreate OCI container: "+cErr.Error())
			}
			return
		}
		opID := ""
		if cop != nil && cop.ID != "" {
			opID = cop.ID
			if _, wErr := conn.WaitOperation(ctx, cop.ID); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, opID, "failed", wErr.Error())
				}
				return
			}
		}

		// Record new revision row in SQLite
		newRevHex, _ := crypto.RandomHex(6)
		envKeys := make([]string, 0, len(sp.Env))
		for k := range sp.Env {
			envKeys = append(envKeys, k)
		}
		ekJSON, _ := json.Marshal(envKeys)
		_, _ = s.db.ExecContext(ctx, `
			INSERT INTO oci_revisions (id, host_id, project, instance_name, registry, repository, tag, manifest_digest, entrypoint, env_keys_json, volumes_json, ports_json, probe_url, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, "rev-"+newRevHex, hostID, sp.Project, sp.Name, sp.Registry, sp.Repository, sp.Tag, sp.ManifestDigest,
			sp.Entrypoint, string(ekJSON), volumesJSON, portsJSON, sp.ProbeURL, u.Username)

		s.collector.PollHost(ctx, hostID)
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Completed %s to %s:%s", action, sp.Repository, sp.Tag))
			s.tasks.Complete(ctx, tID, opID, "succeeded", "")
		}
		s.authSvc.RecordAudit(ctx, u, action, "instance", hostID+"/"+sp.Name, "success", map[string]any{
			"repository": sp.Repository,
			"tag":        sp.Tag,
			"digest":     sp.ManifestDigest,
		})
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), spec, actor)

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "action": action})
}
