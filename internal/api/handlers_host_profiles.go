package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// --- Epic 2: Host Profiles (Desired State, Drift Detection & Auto-Remediation) ---

type hostProfile struct {
	ID                   string            `json:"id"`
	Name                 string            `json:"name"`
	Description          string            `json:"description"`
	DesiredIncusConfig   map[string]string `json:"desired_incus_config"`
	RequiredNetworks     []string          `json:"required_networks"`
	RequiredStoragePools []string          `json:"required_storage_pools"`
	RequiredProfiles     []string          `json:"required_profiles"`
	AttachedHostIDs      []string          `json:"attached_host_ids"`
	AutoRemediate        bool              `json:"auto_remediate"`
	CreatedAt            time.Time         `json:"created_at"`
	UpdatedAt            time.Time         `json:"updated_at"`
}

type hostDriftItem struct {
	Category string `json:"category"` // config_drift | missing_network | missing_storage_pool | missing_profile
	Key      string `json:"key"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Fixable  bool   `json:"fixable"`
}

type hostProfileComplianceResult struct {
	ProfileID    string          `json:"profile_id"`
	HostID       string          `json:"host_id"`
	HostName     string          `json:"host_name"`
	Compliant    bool            `json:"compliant"`
	DriftItems   []hostDriftItem `json:"drift_items"`
	CheckedAt    time.Time       `json:"checked_at"`
	RemediatedAt *time.Time      `json:"remediated_at,omitempty"`
}

func (s *Server) registerHostProfileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/host-profiles", s.authSvc.RequireRole(auth.RoleViewer, s.handleListHostProfiles))
	mux.HandleFunc("POST /api/v1/ops/host-profiles", s.authSvc.RequireRole(auth.RoleAdmin, s.handleCreateHostProfile))
	mux.HandleFunc("DELETE /api/v1/ops/host-profiles/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteHostProfile))
	mux.HandleFunc("POST /api/v1/ops/host-profiles/{id}/check", s.authSvc.RequireRole(auth.RoleOperator, s.handleCheckHostProfileCompliance))
	mux.HandleFunc("POST /api/v1/ops/host-profiles/{id}/remediate", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRemediateHostProfile))
}

func (s *Server) loadHostProfile(ctx context.Context, id string) (*hostProfile, error) {
	var p hostProfile
	var cfgJ, netJ, poolJ, profJ, hostJ string
	var ar int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, description, desired_incus_config_json, required_networks_json, required_storage_pools_json, required_profiles_json, attached_host_ids_json, auto_remediate, created_at, updated_at
		FROM host_profiles WHERE id = ?
	`, id).Scan(&p.ID, &p.Name, &p.Description, &cfgJ, &netJ, &poolJ, &profJ, &hostJ, &ar, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.AutoRemediate = ar != 0
	p.DesiredIncusConfig = map[string]string{}
	_ = json.Unmarshal([]byte(cfgJ), &p.DesiredIncusConfig)
	_ = json.Unmarshal([]byte(netJ), &p.RequiredNetworks)
	_ = json.Unmarshal([]byte(poolJ), &p.RequiredStoragePools)
	_ = json.Unmarshal([]byte(profJ), &p.RequiredProfiles)
	_ = json.Unmarshal([]byte(hostJ), &p.AttachedHostIDs)
	if p.RequiredNetworks == nil {
		p.RequiredNetworks = []string{}
	}
	if p.RequiredStoragePools == nil {
		p.RequiredStoragePools = []string{}
	}
	if p.RequiredProfiles == nil {
		p.RequiredProfiles = []string{}
	}
	if p.AttachedHostIDs == nil {
		p.AttachedHostIDs = []string{}
	}
	return &p, nil
}

func (s *Server) handleListHostProfiles(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, description, desired_incus_config_json, required_networks_json, required_storage_pools_json, required_profiles_json, attached_host_ids_json, auto_remediate, created_at, updated_at
		FROM host_profiles ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	profiles := []hostProfile{}
	for rows.Next() {
		var p hostProfile
		var cfgJ, netJ, poolJ, profJ, hostJ string
		var ar int
		if rows.Scan(&p.ID, &p.Name, &p.Description, &cfgJ, &netJ, &poolJ, &profJ, &hostJ, &ar, &p.CreatedAt, &p.UpdatedAt) == nil {
			p.AutoRemediate = ar != 0
			p.DesiredIncusConfig = map[string]string{}
			_ = json.Unmarshal([]byte(cfgJ), &p.DesiredIncusConfig)
			_ = json.Unmarshal([]byte(netJ), &p.RequiredNetworks)
			_ = json.Unmarshal([]byte(poolJ), &p.RequiredStoragePools)
			_ = json.Unmarshal([]byte(profJ), &p.RequiredProfiles)
			_ = json.Unmarshal([]byte(hostJ), &p.AttachedHostIDs)
			profiles = append(profiles, p)
		}
	}

	// Also return latest compliance records
	cRows, _ := s.db.QueryContext(r.Context(), `SELECT profile_id, host_id, compliant, drift_items_json, checked_at, remediated_at FROM host_profile_compliance`)
	compliance := []hostProfileComplianceResult{}
	if cRows != nil {
		defer cRows.Close()
		for cRows.Next() {
			var cr hostProfileComplianceResult
			var comp int
			var driftJ string
			if cRows.Scan(&cr.ProfileID, &cr.HostID, &comp, &driftJ, &cr.CheckedAt, &cr.RemediatedAt) == nil {
				cr.Compliant = comp != 0
				_ = json.Unmarshal([]byte(driftJ), &cr.DriftItems)
				compliance = append(compliance, cr)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": profiles, "compliance": compliance})
}

func (s *Server) handleCreateHostProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req hostProfile
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.DesiredIncusConfig == nil {
		req.DesiredIncusConfig = map[string]string{}
	}
	if req.RequiredNetworks == nil {
		req.RequiredNetworks = []string{}
	}
	if req.RequiredStoragePools == nil {
		req.RequiredStoragePools = []string{}
	}
	if req.RequiredProfiles == nil {
		req.RequiredProfiles = []string{}
	}
	if req.AttachedHostIDs == nil {
		req.AttachedHostIDs = []string{}
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	req.ID = "hprof-" + hex.EncodeToString(rnd[:])
	now := time.Now().UTC()
	cfgB, _ := json.Marshal(req.DesiredIncusConfig)
	netB, _ := json.Marshal(req.RequiredNetworks)
	poolB, _ := json.Marshal(req.RequiredStoragePools)
	profB, _ := json.Marshal(req.RequiredProfiles)
	hostB, _ := json.Marshal(req.AttachedHostIDs)

	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO host_profiles (id, name, description, desired_incus_config_json, required_networks_json, required_storage_pools_json, required_profiles_json, attached_host_ids_json, auto_remediate, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, req.ID, req.Name, req.Description, string(cfgB), string(netB), string(poolB), string(profB), string(hostB), b2i(req.AutoRemediate), now, now)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	req.CreatedAt, req.UpdatedAt = now, now
	s.authSvc.RecordAudit(r.Context(), actor, "host_profile.create", "host_profile", req.Name, "success", req)
	writeJSON(w, http.StatusCreated, map[string]any{"profile": req})
}

func (s *Server) handleDeleteHostProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM host_profiles WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "host_profile.delete", "host_profile", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) checkProfileAgainstHost(ctx context.Context, p *hostProfile, hostID string) hostProfileComplianceResult {
	res := hostProfileComplianceResult{
		ProfileID:  p.ID,
		HostID:     hostID,
		HostName:   hostID,
		Compliant:  true,
		DriftItems: []hostDriftItem{},
		CheckedAt:  time.Now().UTC(),
	}
	conn, hostRec, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		res.Compliant = false
		res.DriftItems = append(res.DriftItems, hostDriftItem{
			Category: "unreachable", Key: "connector", Expected: "online", Actual: err.Error(), Fixable: false,
		})
		return res
	}
	if hostRec != nil {
		res.HostName = hostRec.Name
	}

	// 1. Check desired Incus /1.0 config keys
	info, err := conn.GetServerInfo(ctx)
	if err != nil {
		res.Compliant = false
		res.DriftItems = append(res.DriftItems, hostDriftItem{
			Category: "unreachable", Key: "/1.0", Expected: "reachable", Actual: err.Error(), Fixable: false,
		})
		return res
	}
	keys := make([]string, 0, len(p.DesiredIncusConfig))
	for k := range p.DesiredIncusConfig {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		want := p.DesiredIncusConfig[k]
		got := ""
		if info.Config != nil {
			got = info.Config[k]
		}
		if got != want {
			res.Compliant = false
			res.DriftItems = append(res.DriftItems, hostDriftItem{
				Category: "config_drift", Key: k, Expected: want, Actual: got, Fixable: true,
			})
		}
	}

	// 2. Check required networks
	if len(p.RequiredNetworks) > 0 {
		nets, _ := conn.ListNetworks(ctx)
		netSet := map[string]bool{}
		for _, n := range nets {
			netSet[n.Name] = true
		}
		for _, reqNet := range p.RequiredNetworks {
			if !netSet[reqNet] {
				res.Compliant = false
				res.DriftItems = append(res.DriftItems, hostDriftItem{
					Category: "missing_network", Key: reqNet, Expected: "present", Actual: "missing", Fixable: false,
				})
			}
		}
	}

	// 3. Check required storage pools
	if len(p.RequiredStoragePools) > 0 {
		pools, _ := conn.ListStoragePools(ctx)
		poolSet := map[string]bool{}
		for _, sp := range pools {
			poolSet[sp.Name] = true
		}
		for _, reqPool := range p.RequiredStoragePools {
			if !poolSet[reqPool] {
				res.Compliant = false
				res.DriftItems = append(res.DriftItems, hostDriftItem{
					Category: "missing_storage_pool", Key: reqPool, Expected: "present", Actual: "missing", Fixable: false,
				})
			}
		}
	}

	// 4. Check required Incus profiles
	if len(p.RequiredProfiles) > 0 {
		profs, _ := conn.ListProfiles(ctx, "default")
		profSet := map[string]bool{}
		for _, pr := range profs {
			profSet[pr.Name] = true
		}
		for _, reqProf := range p.RequiredProfiles {
			if !profSet[reqProf] {
				res.Compliant = false
				res.DriftItems = append(res.DriftItems, hostDriftItem{
					Category: "missing_profile", Key: reqProf, Expected: "present", Actual: "missing", Fixable: true,
				})
			}
		}
	}

	driftB, _ := json.Marshal(res.DriftItems)
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO host_profile_compliance (profile_id, host_id, compliant, drift_items_json, checked_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(profile_id, host_id) DO UPDATE SET
			compliant = excluded.compliant,
			drift_items_json = excluded.drift_items_json,
			checked_at = excluded.checked_at
	`, p.ID, hostID, b2i(res.Compliant), string(driftB), res.CheckedAt)
	return res
}

func (s *Server) handleCheckHostProfileCompliance(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, err := s.loadHostProfile(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "host profile not found")
		return
	}
	targetHosts := p.AttachedHostIDs
	if len(targetHosts) == 0 {
		if hosts, hErr := s.collector.ListHosts(r.Context()); hErr == nil {
			for _, h := range hosts {
				if h.Enabled {
					targetHosts = append(targetHosts, h.ID)
				}
			}
		}
	}
	results := make([]hostProfileComplianceResult, 0, len(targetHosts))
	allCompliant := true
	for _, hid := range targetHosts {
		res := s.checkProfileAgainstHost(r.Context(), p, hid)
		if !res.Compliant {
			allCompliant = false
		}
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": p, "all_compliant": allCompliant, "results": results})
}

func (s *Server) handleRemediateHostProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	p, err := s.loadHostProfile(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "host profile not found")
		return
	}
	var req struct {
		HostIDs []string `json:"host_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	targets := req.HostIDs
	if len(targets) == 0 {
		targets = p.AttachedHostIDs
	}
	if len(targets) == 0 {
		if hosts, hErr := s.collector.ListHosts(r.Context()); hErr == nil {
			for _, h := range hosts {
				if h.Enabled {
					targets = append(targets, h.ID)
				}
			}
		}
	}

	type remOut struct {
		HostID     string                      `json:"host_id"`
		Applied    []string                    `json:"applied"`
		Errors     []string                    `json:"errors"`
		Compliance hostProfileComplianceResult `json:"compliance"`
	}
	out := make([]remOut, 0, len(targets))
	for _, hid := range targets {
		item := remOut{HostID: hid, Applied: []string{}, Errors: []string{}}
		before := s.checkProfileAgainstHost(r.Context(), p, hid)
		conn, _, cErr := s.collector.GetConnector(r.Context(), hid)
		if cErr != nil {
			item.Errors = append(item.Errors, cErr.Error())
			item.Compliance = before
			out = append(out, item)
			continue
		}
		patch := map[string]string{}
		for _, d := range before.DriftItems {
			if d.Category == "config_drift" {
				patch[d.Key] = d.Expected
			}
		}
		if len(patch) > 0 {
			if patcher, ok := conn.(interface {
				PatchServerConfig(context.Context, map[string]string) error
			}); ok {
				if pErr := patcher.PatchServerConfig(r.Context(), patch); pErr != nil {
					item.Errors = append(item.Errors, "patch server config: "+pErr.Error())
				} else {
					for k, v := range patch {
						item.Applied = append(item.Applied, fmt.Sprintf("config %s=%s", k, v))
					}
				}
			} else {
				item.Errors = append(item.Errors, "connector does not support PATCH /1.0 server config")
			}
		}
		for _, d := range before.DriftItems {
			if d.Category == "missing_profile" {
				if pm, ok := conn.(interface {
					CreateProfile(context.Context, string, string, string, map[string]string, map[string]map[string]string) error
				}); ok {
					if pErr := pm.CreateProfile(r.Context(), "default", d.Key, "Auto-remediated by Host Profile "+p.Name, map[string]string{}, map[string]map[string]string{}); pErr != nil {
						item.Errors = append(item.Errors, fmt.Sprintf("create profile %s: %v", d.Key, pErr))
					} else {
						item.Applied = append(item.Applied, "created profile "+d.Key)
					}
				}
			}
		}
		now := time.Now().UTC()
		after := s.checkProfileAgainstHost(r.Context(), p, hid)
		if len(item.Applied) > 0 {
			after.RemediatedAt = &now
			_, _ = s.db.ExecContext(r.Context(), `UPDATE host_profile_compliance SET remediated_at = ? WHERE profile_id = ? AND host_id = ?`, now, p.ID, hid)
		}
		item.Compliance = after
		out = append(out, item)
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host_profile.remediate", "host_profile", p.Name, "success", map[string]any{"targets": targets})
	writeJSON(w, http.StatusOK, map[string]any{"profile": p, "remediation": out})
}
