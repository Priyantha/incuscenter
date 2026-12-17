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

// --- Hardware Passthrough Inventory & Exclusivity Check (GP01, GP04, HW09, HO04) ---

func (s *Server) handleHostHardwareDevices(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	snap, err := s.collector.GetHostSnapshot(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// Build PCI address -> instance ownership map so UI blocks double-assigning exclusive devices (GP01).
	pciOwner := map[string]string{}
	for _, inst := range snap.Instances {
		for _, dev := range inst.ExpandedDevices {
			if addr := dev["pci"]; addr != "" {
				pciOwner[addr] = inst.Name
			}
			if addr := dev["address"]; addr != "" && dev["type"] == "pci" {
				pciOwner[addr] = inst.Name
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"resources": snap.Resources,
		"pci_owner": pciOwner,
	})
}

// --- OCI Multi-Replica App Groups & Rolling Updates (SC01-SC09) ---

type ociAppGroup struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	HostID         string            `json:"host_id"`
	Project        string            `json:"project"`
	Registry       string            `json:"registry"`
	Repository     string            `json:"repository"`
	Tag            string            `json:"tag"`
	ManifestDigest string            `json:"manifest_digest"`
	Replicas       int               `json:"replicas"`
	Network        string            `json:"network"`
	CPULimit       string            `json:"cpu_limit"`
	MemoryLimit    string            `json:"memory_limit"`
	ProbeURL       string            `json:"probe_url"`
	Env            map[string]string `json:"env"`
	CreatedAt      time.Time         `json:"created_at"`
}

func (s *Server) handleListOCIAppGroups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, host_id, project, registry, repository, tag, manifest_digest,
		       replicas, network, cpu_limit, memory_limit, probe_url, env_json, created_at
		FROM oci_app_groups ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []ociAppGroup{}
	for rows.Next() {
		var g ociAppGroup
		var envJSON string
		if rows.Scan(&g.ID, &g.Name, &g.HostID, &g.Project, &g.Registry, &g.Repository, &g.Tag,
			&g.ManifestDigest, &g.Replicas, &g.Network, &g.CPULimit, &g.MemoryLimit, &g.ProbeURL,
			&envJSON, &g.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(envJSON), &g.Env)
			if g.Env == nil {
				g.Env = map[string]string{}
			}
			out = append(out, g)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out})
}

func (s *Server) handleCreateOCIAppGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var g ociAppGroup
	if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	g.Name = strings.TrimSpace(g.Name)
	g.Repository = strings.TrimSpace(g.Repository)
	if g.Name == "" || g.HostID == "" || g.Repository == "" {
		writeError(w, http.StatusBadRequest, "name, host_id, and repository are required")
		return
	}
	if g.Project == "" {
		g.Project = "default"
	}
	if g.Registry == "" {
		g.Registry = "docker.io"
	}
	if g.Tag == "" {
		g.Tag = "latest"
	}
	if g.Replicas < 1 {
		g.Replicas = 2
	}
	if g.Replicas > 20 {
		g.Replicas = 20
	}
	hexID, _ := crypto.RandomHex(6)
	g.ID = "grp-" + hexID
	envJSON, _ := json.Marshal(g.Env)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO oci_app_groups (id, name, host_id, project, registry, repository, tag, manifest_digest, replicas, network, cpu_limit, memory_limit, probe_url, env_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, g.ID, g.Name, g.HostID, g.Project, g.Registry, g.Repository, g.Tag, g.ManifestDigest,
		g.Replicas, g.Network, g.CPULimit, g.MemoryLimit, g.ProbeURL, string(envJSON))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "oci.group.create", "oci_group", g.Name, "success", map[string]any{"replicas": g.Replicas})
	writeJSON(w, http.StatusCreated, map[string]any{"group": g})
}

func (s *Server) handleDeleteOCIAppGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM oci_app_groups WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) loadOCIAppGroup(ctx context.Context, id string) (*ociAppGroup, error) {
	var g ociAppGroup
	var envJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, host_id, project, registry, repository, tag, manifest_digest,
		       replicas, network, cpu_limit, memory_limit, probe_url, env_json, created_at
		FROM oci_app_groups WHERE id = ?
	`, id).Scan(&g.ID, &g.Name, &g.HostID, &g.Project, &g.Registry, &g.Repository, &g.Tag,
		&g.ManifestDigest, &g.Replicas, &g.Network, &g.CPULimit, &g.MemoryLimit, &g.ProbeURL,
		&envJSON, &g.CreatedAt)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(envJSON), &g.Env)
	return &g, nil
}

// handleScaleOCIAppGroup reconciles replica containers <name>-1..N on the target host (SC01-SC03).
func (s *Server) handleScaleOCIAppGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Replicas int `json:"replicas"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Replicas < 0 || req.Replicas > 20 {
		writeError(w, http.StatusBadRequest, "replicas must be between 0 and 20")
		return
	}
	g, err := s.loadOCIAppGroup(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "app group not found")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE oci_app_groups SET replicas = ? WHERE id = ?`, req.Replicas, id)
	task, _ := s.tasks.Create(r.Context(), g.HostID, actor, "oci.group.scale", g.Project, "oci_group", fmt.Sprintf("%s → %d replicas", g.Name, req.Replicas))

	go func(tID string, grp ociAppGroup, desired int) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()

		existing, _ := conn.ListInstances(ctx, grp.Project)
		have := map[string]bool{}
		for _, inst := range existing {
			if strings.HasPrefix(inst.Name, grp.Name+"-") {
				have[inst.Name] = true
			}
		}

		// Scale UP: create missing replicas 1..desired
		for i := 1; i <= desired; i++ {
			rName := fmt.Sprintf("%s-%d", grp.Name, i)
			if have[rName] {
				delete(have, rName)
				continue
			}
			if tID != "" {
				s.tasks.UpdateProgress(ctx, tID, 30, fmt.Sprintf("Launching replica %s (%d/%d)", rName, i, desired))
			}
			op, cErr := conn.CreateOCIInstance(ctx, incus.OCIDeploySpec{
				Project:        grp.Project,
				Name:           rName,
				Description:    fmt.Sprintf("Replica %d of OCI group %s", i, grp.Name),
				Registry:       grp.Registry,
				Repository:     grp.Repository,
				Tag:            grp.Tag,
				ManifestDigest: grp.ManifestDigest,
				Profiles:       []string{"default"},
				Network:        grp.Network,
				CPULimit:       grp.CPULimit,
				MemoryLimit:    grp.MemoryLimit,
				Env:            grp.Env,
				AutoStart:      true,
				StartNow:       true,
			})
			if cErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, "", "failed", fmt.Sprintf("replica %s: %v", rName, cErr))
				}
				return
			}
			if op != nil && op.ID != "" {
				if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
					if tID != "" {
						s.tasks.Complete(ctx, tID, op.ID, "failed", wErr.Error())
					}
					return
				}
			}
		}

		// Scale DOWN: stop & remove excess replicas
		for extra := range have {
			if tID != "" {
				s.tasks.UpdateProgress(ctx, tID, 80, "Removing excess replica "+extra)
			}
			if sop, err := conn.UpdateInstanceState(ctx, grp.Project, extra, "stop", false, 20); err == nil && sop != nil && sop.ID != "" {
				_, _ = conn.WaitOperation(ctx, sop.ID)
			}
			if dop, err := conn.DeleteInstance(ctx, grp.Project, extra); err == nil && dop != nil && dop.ID != "" {
				_, _ = conn.WaitOperation(ctx, dop.ID)
			}
		}

		s.collector.PollHost(ctx, grp.HostID)
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Scaled %s to %d replicas", grp.Name, desired))
			s.tasks.Complete(ctx, tID, "", "succeeded", "")
		}
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), *g, req.Replicas)

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

// handleRollingUpdateOCIAppGroup updates replicas one-by-one with health checks (SC04-SC06).
func (s *Server) handleRollingUpdateOCIAppGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Tag            string `json:"tag"`
		ManifestDigest string `json:"manifest_digest"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Tag) == "" {
		writeError(w, http.StatusBadRequest, "new tag is required")
		return
	}
	g, err := s.loadOCIAppGroup(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "app group not found")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE oci_app_groups SET tag = ?, manifest_digest = ? WHERE id = ?`,
		strings.TrimSpace(req.Tag), strings.TrimSpace(req.ManifestDigest), id)
	task, _ := s.tasks.Create(r.Context(), g.HostID, actor, "oci.group.rolling_update", g.Project, "oci_group", fmt.Sprintf("%s → :%s", g.Name, req.Tag))

	go func(tID string, grp ociAppGroup, newTag, newDigest string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		for i := 1; i <= grp.Replicas; i++ {
			rName := fmt.Sprintf("%s-%d", grp.Name, i)
			pct := int(float64(i) / float64(grp.Replicas) * 90.0)
			if tID != "" {
				s.tasks.UpdateProgress(ctx, tID, pct, fmt.Sprintf("Rolling update replica %d/%d (%s → :%s)", i, grp.Replicas, rName, newTag))
			}
			if sop, err := conn.UpdateInstanceState(ctx, grp.Project, rName, "stop", false, 20); err == nil && sop != nil && sop.ID != "" {
				_, _ = conn.WaitOperation(ctx, sop.ID)
			}
			if dop, err := conn.DeleteInstance(ctx, grp.Project, rName); err == nil && dop != nil && dop.ID != "" {
				_, _ = conn.WaitOperation(ctx, dop.ID)
			}
			op, cErr := conn.CreateOCIInstance(ctx, incus.OCIDeploySpec{
				Project:        grp.Project,
				Name:           rName,
				Description:    fmt.Sprintf("Replica %d of OCI group %s", i, grp.Name),
				Registry:       grp.Registry,
				Repository:     grp.Repository,
				Tag:            newTag,
				ManifestDigest: newDigest,
				Profiles:       []string{"default"},
				Network:        grp.Network,
				CPULimit:       grp.CPULimit,
				MemoryLimit:    grp.MemoryLimit,
				Env:            grp.Env,
				AutoStart:      true,
				StartNow:       true,
			})
			if cErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, "", "failed", fmt.Sprintf("rolling update halted at %s: %v", rName, cErr))
				}
				return
			}
			if op != nil && op.ID != "" {
				if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
					if tID != "" {
						s.tasks.Complete(ctx, tID, op.ID, "failed", wErr.Error())
					}
					return
				}
			}
			// Verify replica is actually Running before moving to next replica (SC04)
			time.Sleep(2 * time.Second)
			if inst, gErr := conn.GetInstance(ctx, grp.Project, rName); gErr != nil || inst.Status != "Running" {
				if tID != "" {
					s.tasks.Complete(ctx, tID, "", "failed", fmt.Sprintf("replica %s failed readiness check after update — halting rollout", rName))
				}
				return
			}
		}
		s.collector.PollHost(ctx, grp.HostID)
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Rolling update complete (%d replicas on :%s)", grp.Replicas, newTag))
			s.tasks.Complete(ctx, tID, "", "succeeded", "")
		}
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), *g, strings.TrimSpace(req.Tag), strings.TrimSpace(req.ManifestDigest))

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}
