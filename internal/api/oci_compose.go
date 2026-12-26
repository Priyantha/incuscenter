package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/compose"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/outbound"
)

// OCIRevisionRecord stores immutable provenance and readiness probe status for a deployed OCI app (RG07, BE05).
type OCIRevisionRecord struct {
	ID               string          `json:"id"`
	HostID           string          `json:"host_id"`
	Project          string          `json:"project"`
	InstanceName     string          `json:"instance_name"`
	Registry         string          `json:"registry"`
	Repository       string          `json:"repository"`
	Tag              string          `json:"tag"`
	ManifestDigest   string          `json:"manifest_digest"`
	Platform         string          `json:"platform"`
	IncusFingerprint string          `json:"incus_fingerprint"`
	Entrypoint       string          `json:"entrypoint"`
	EnvKeys          []string        `json:"env_keys"`
	Volumes          json.RawMessage `json:"volumes"`
	Ports            json.RawMessage `json:"ports"`
	ProbeURL         string          `json:"probe_url"`
	ProbeStatus      string          `json:"probe_status"` // "ready", "not_ready", "unknown"
	ProbeCheckedAt   *time.Time      `json:"probe_checked_at,omitempty"`
	ProbeDetail      string          `json:"probe_detail"`
	CreatedBy        string          `json:"created_by"`
	CreatedAt        time.Time       `json:"created_at"`
}

// ComposePlanRecord stores a saved Docker Compose analysis plan (CP01–CP06).
type ComposePlanRecord struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	HostID    string          `json:"host_id"`
	Project   string          `json:"project"`
	RawYAML   string          `json:"raw_yaml"`
	Analysis  json.RawMessage `json:"analysis"`
	Status    string          `json:"status"`
	CreatedBy string          `json:"created_by"`
	CreatedAt time.Time       `json:"created_at"`
}

func (s *Server) handleOCISearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	results, err := s.ociClient.SearchDockerHub(r.Context(), q, 15)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleOCITags(w http.ResponseWriter, r *http.Request) {
	registry := r.URL.Query().Get("registry")
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if repo == "" {
		writeError(w, http.StatusBadRequest, "repo query parameter is required")
		return
	}
	tags, err := s.ociClient.ListTags(r.Context(), registry, repo, 25)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (s *Server) handleOCIResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Registry   string `json:"registry"`
		Repository string `json:"repository"`
		Tag        string `json:"tag"`
		TargetArch string `json:"target_arch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Repository) == "" {
		writeError(w, http.StatusBadRequest, "repository is required")
		return
	}
	res, err := s.ociClient.ResolveManifestDigest(r.Context(), req.Registry, req.Repository, req.Tag, req.TargetArch)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOCIDeploy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")

	var spec incus.OCIDeploySpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	spec.Name = strings.TrimSpace(spec.Name)
	spec.Repository = strings.TrimSpace(spec.Repository)
	if spec.Name == "" || spec.Repository == "" {
		writeError(w, http.StatusBadRequest, "name and repository are required")
		return
	}
	spec.ProbeURL = strings.TrimSpace(spec.ProbeURL)
	if spec.ProbeURL != "" {
		if err := outbound.Check(spec.ProbeURL); err != nil {
			writeError(w, http.StatusBadRequest, "probe_url blocked by outbound SSRF policy: "+err.Error())
			return
		}
	}
	if spec.Project == "" {
		spec.Project = "default"
	}
	if spec.Registry == "" {
		spec.Registry = "docker.io"
	}
	if spec.Tag == "" {
		spec.Tag = "latest"
	}

	conn, hostRec, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// Verify host advertises instance_oci extension (AU01).
	if len(hostRec.APIExtensions) > 0 {
		hasOCI := false
		for _, ext := range hostRec.APIExtensions {
			if ext == "instance_oci" {
				hasOCI = true
				break
			}
		}
		if !hasOCI {
			writeError(w, http.StatusConflict, "target Incus host does not advertise the 'instance_oci' API extension")
			return
		}
	}

	task, _ := s.tasks.Create(r.Context(), hostID, actor, "oci.deploy", spec.Project, "instance", spec.Name)
	wantStartAfterConfig := spec.StartNow && len(spec.ConfigFiles) > 0
	if wantStartAfterConfig {
		spec.StartNow = false
	}
	op, err := conn.CreateOCIInstance(r.Context(), spec)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "oci.deploy", "instance", hostID+"/"+spec.Project+"/"+spec.Name, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	if len(spec.ConfigFiles) > 0 {
		if op != nil && op.ID != "" {
			_, _ = conn.WaitOperation(r.Context(), op.ID)
		}
		for _, cf := range spec.ConfigFiles {
			if strings.TrimSpace(cf.Path) == "" {
				continue
			}
			mode := cf.Mode
			if mode == "" {
				mode = "0644"
			}
			_ = conn.WriteInstanceFile(r.Context(), spec.Project, spec.Name, strings.TrimSpace(cf.Path), []byte(cf.Content), mode)
		}
		if wantStartAfterConfig {
			_, _ = conn.UpdateInstanceState(r.Context(), spec.Project, spec.Name, "start", false, 30)
		}
	}

	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}

	// Record OCI revision metadata (store env keys only, never secret values — AP08).
	revID, _ := crypto.RandomHex(8)
	envKeys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		envKeys = append(envKeys, k)
	}
	envKeysJSON, _ := json.Marshal(envKeys)
	volsJSON, _ := json.Marshal(spec.Volumes)
	portsJSON, _ := json.Marshal(spec.Ports)

	_, _ = s.db.ExecContext(r.Context(), `
		INSERT INTO oci_revisions
			(id, host_id, project, instance_name, registry, repository, tag, manifest_digest,
			 platform, entrypoint, env_keys_json, volumes_json, ports_json, probe_url, probe_status, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'linux/amd64', ?, ?, ?, ?, ?, 'unknown', ?)
	`, "rev-"+revID, hostID, spec.Project, spec.Name, spec.Registry, spec.Repository, spec.Tag,
		spec.ManifestDigest, spec.Entrypoint, string(envKeysJSON), string(volsJSON), string(portsJSON),
		strings.TrimSpace(spec.ProbeURL), actor.Username)

	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "oci.deploy", "instance", hostID+"/"+spec.Project+"/"+spec.Name, "success", map[string]any{
		"image":  fmt.Sprintf("%s/%s:%s", spec.Registry, spec.Repository, spec.Tag),
		"digest": spec.ManifestDigest,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"revision_id": "rev-" + revID,
		"task":        task,
		"operation":   op,
	})
}

func (s *Server) handleListOCIRevisions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, instance_name, registry, repository, tag, manifest_digest,
		       platform, incus_fingerprint, entrypoint, env_keys_json, volumes_json, ports_json,
		       probe_url, probe_status, probe_checked_at, probe_detail, created_by, created_at
		FROM oci_revisions
		ORDER BY created_at DESC
		LIMIT 100
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []OCIRevisionRecord
	for rows.Next() {
		var rec OCIRevisionRecord
		var envRaw, volRaw, portRaw string
		var checked sql.NullTime
		if err := rows.Scan(&rec.ID, &rec.HostID, &rec.Project, &rec.InstanceName,
			&rec.Registry, &rec.Repository, &rec.Tag, &rec.ManifestDigest,
			&rec.Platform, &rec.IncusFingerprint, &rec.Entrypoint, &envRaw, &volRaw, &portRaw,
			&rec.ProbeURL, &rec.ProbeStatus, &checked, &rec.ProbeDetail, &rec.CreatedBy, &rec.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		_ = json.Unmarshal([]byte(envRaw), &rec.EnvKeys)
		if rec.EnvKeys == nil {
			rec.EnvKeys = []string{}
		}
		rec.Volumes = json.RawMessage(volRaw)
		rec.Ports = json.RawMessage(portRaw)
		if checked.Valid {
			t := checked.Time
			rec.ProbeCheckedAt = &t
		}
		out = append(out, rec)
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": out})
}

// handleProbeOCIRevision executes an HTTP readiness probe independent of Incus Running state (BE05).
func (s *Server) handleProbeOCIRevision(w http.ResponseWriter, r *http.Request) {
	revID := r.PathValue("id")
	var probeURL string
	if err := s.db.QueryRowContext(r.Context(), `SELECT probe_url FROM oci_revisions WHERE id = ?`, revID).Scan(&probeURL); err != nil {
		writeError(w, http.StatusNotFound, "revision not found")
		return
	}
	probeURL = strings.TrimSpace(probeURL)
	if probeURL == "" {
		writeError(w, http.StatusBadRequest, "no readiness probe URL configured for this application")
		return
	}
	if err := outbound.Check(probeURL); err != nil {
		writeError(w, http.StatusBadRequest, "probe_url blocked by outbound SSRF policy: "+err.Error())
		return
	}

	probeCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			return outbound.Check(req.URL.String())
		},
	}
	now := time.Now().UTC()
	status := "ready"
	detail := ""
	resp, err := client.Do(req)
	if err != nil {
		status = "not_ready"
		detail = err.Error()
	} else {
		defer resp.Body.Close()
		detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			status = "not_ready"
		}
	}

	_, _ = s.db.ExecContext(r.Context(), `
		UPDATE oci_revisions SET probe_status = ?, probe_checked_at = ?, probe_detail = ? WHERE id = ?
	`, status, now, detail, revID)

	writeJSON(w, http.StatusOK, map[string]any{
		"revision_id": revID,
		"status":      status,
		"detail":      detail,
		"checked_at":  now,
	})
}

func (s *Server) handleAnalyzeCompose(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name           string   `json:"name"`
		HostID         string   `json:"host_id"`
		Project        string   `json:"project"`
		RawYAML        string   `json:"raw_yaml"`
		DotEnv         string   `json:"dotenv"`
		ActiveProfiles []string `json:"active_profiles"`
		Save           bool     `json:"save"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	analysis, err := compose.AnalyzeWithOptions(req.RawYAML, compose.Options{
		DotEnv:         req.DotEnv,
		ActiveProfiles: req.ActiveProfiles,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var savedID string
	if req.Save {
		id, _ := crypto.RandomHex(8)
		savedID = "plan-" + id
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = "compose-plan-" + time.Now().Format("20060102-1504")
		}
		if req.Project == "" {
			req.Project = "default"
		}
		analysisJSON, _ := json.Marshal(analysis)
		_, err = s.db.ExecContext(r.Context(), `
			INSERT INTO compose_plans (id, name, host_id, project, raw_yaml, analysis_json, status, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, savedID, name, req.HostID, req.Project, req.RawYAML, string(analysisJSON), analysis.Status, actor.Username)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.authSvc.RecordAudit(r.Context(), actor, "compose.plan.save", "compose_plan", savedID, "success", map[string]any{
			"name":   name,
			"status": analysis.Status,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"plan_id":  savedID,
		"analysis": analysis,
	})
}

func (s *Server) handleListComposePlans(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, host_id, project, raw_yaml, analysis_json, status, created_by, created_at
		FROM compose_plans
		ORDER BY created_at DESC
		LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	var out []ComposePlanRecord
	for rows.Next() {
		var p ComposePlanRecord
		var analysisRaw string
		if err := rows.Scan(&p.ID, &p.Name, &p.HostID, &p.Project, &p.RawYAML, &analysisRaw, &p.Status, &p.CreatedBy, &p.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		p.Analysis = json.RawMessage(analysisRaw)
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": out})
}

func (s *Server) handleDeleteComposePlan(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM compose_plans WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "compose.plan.delete", "compose_plan", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
