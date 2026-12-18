package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/integrations"
	"incuscenter/internal/outbound"
)

// --- ID10: Scoped Personal / Machine API Tokens (Bearer) ---

func (s *Server) handleListAPITokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.authSvc.ListAPITokens(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name          string    `json:"name"`
		Role          auth.Role `json:"role"`
		ExpiresInDays int       `json:"expires_in_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	raw, info, err := s.authSvc.CreateAPIToken(r.Context(), actor, req.Name, req.Role, req.ExpiresInDays)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "auth.token.create", "api_token", info.Name, "success", map[string]any{"role": info.Role})
	writeJSON(w, http.StatusCreated, map[string]any{"token": raw, "info": info})
}

func (s *Server) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.authSvc.RevokeAPIToken(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "auth.token.revoke", "api_token", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// --- AU09: Outbound Webhooks & Event Orchestration ---

type webhookRecord struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	URL         string     `json:"url"`
	Events      string     `json:"events"`
	HasSecret   bool       `json:"has_secret"`
	Enabled     bool       `json:"enabled"`
	LastStatus  string     `json:"last_status"`
	LastFiredAt *time.Time `json:"last_fired_at,omitempty"`
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, url, events, secret_enc, enabled, last_status, last_fired_at
		FROM webhooks ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []webhookRecord{}
	for rows.Next() {
		var rec webhookRecord
		var sec []byte
		var enInt int
		var lf sql.NullTime
		if rows.Scan(&rec.ID, &rec.Name, &rec.URL, &rec.Events, &sec, &enInt, &rec.LastStatus, &lf) == nil {
			rec.HasSecret = len(sec) > 0
			rec.Enabled = enInt != 0
			if lf.Valid {
				rec.LastFiredAt = &lf.Time
			}
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out})
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		Events string `json:"events"`
		Secret string `json:"secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.URL = strings.TrimSpace(req.URL)
	if req.Name == "" || (!strings.HasPrefix(req.URL, "http://") && !strings.HasPrefix(req.URL, "https://")) {
		writeError(w, http.StatusBadRequest, "name and valid http(s):// url are required")
		return
	}
	if err := outbound.Check(req.URL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Events) == "" {
		req.Events = "*"
	}
	var secEnc string
	if req.Secret != "" {
		secEnc, _ = s.vault.Encrypt([]byte(req.Secret))
	}
	idHex, _ := crypto.RandomHex(6)
	id := "wh-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO webhooks (id, name, url, events, secret_enc, enabled) VALUES (?, ?, ?, ?, ?, 1)
	`, id, req.Name, req.URL, req.Events, secEnc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "webhook.create", "webhook", req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM webhooks WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, targetURL string
	var secEnc sql.NullString
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, url, secret_enc FROM webhooks WHERE id = ?`, id).Scan(&name, &targetURL, &secEnc); err != nil {
		writeError(w, http.StatusNotFound, "webhook not found")
		return
	}
	if err := outbound.Check(targetURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	payload, _ := json.Marshal(map[string]any{
		"event":     "incuscenter.test",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"webhook":   name,
		"message":   "Test event from IncusCenter outbound webhook dispatcher",
	})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "IncusCenter-Webhook/1.0")
	if secEnc.Valid && secEnc.String != "" {
		if plain, decErr := s.vault.Decrypt(secEnc.String); decErr == nil {
			mac := hmac.New(sha256.New, plain)
			mac.Write(payload)
			req.Header.Set("X-IncusCenter-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
	}
	client := &http.Client{
		Timeout: 8 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			return outbound.Check(req.URL.String())
		},
	}
	resp, err := client.Do(req)
	statusStr := "ok"
	if err != nil {
		statusStr = "error: " + err.Error()
		_, _ = s.db.ExecContext(r.Context(), `UPDATE webhooks SET last_status = ?, last_fired_at = CURRENT_TIMESTAMP WHERE id = ?`, statusStr, id)
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	statusStr = fmt.Sprintf("HTTP %d", resp.StatusCode)
	_, _ = s.db.ExecContext(r.Context(), `UPDATE webhooks SET last_status = ?, last_fired_at = CURRENT_TIMESTAMP WHERE id = ?`, statusStr, id)
	writeJSON(w, http.StatusOK, map[string]any{"status": statusStr, "code": resp.StatusCode})
}

// --- OR04: Sync Central Tags back to Incus Instance Metadata (user.incuscenter.tags) ---

func (s *Server) handleSyncTagsToHosts(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT ot.object_id, tc.name || ':' || t.name
		FROM object_tags ot
		JOIN tags t ON t.id = ot.tag_id
		JOIN tag_categories tc ON tc.id = t.category_id
		WHERE ot.object_type = 'instance'
		ORDER BY ot.object_id, tc.name, t.name
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	byObj := map[string][]string{}
	for rows.Next() {
		var objID, tagLabel string
		if rows.Scan(&objID, &tagLabel) == nil {
			byObj[objID] = append(byObj[objID], tagLabel)
		}
	}
	synced := 0
	var errs []string
	for objID, tags := range byObj {
		parts := strings.SplitN(objID, "/", 3)
		if len(parts) != 3 {
			continue
		}
		hostID, proj, instName := parts[0], parts[1], parts[2]
		conn, _, cErr := s.collector.GetConnector(r.Context(), hostID)
		if cErr != nil {
			errs = append(errs, objID+": "+cErr.Error())
			continue
		}
		_, uErr := conn.UpdateInstanceConfig(r.Context(), proj, instName, incus.InstanceConfigPatch{
			Config: map[string]string{"user.incuscenter.tags": strings.Join(tags, ",")},
		})
		if uErr != nil {
			errs = append(errs, objID+": "+uErr.Error())
			continue
		}
		synced++
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tags.sync", "tags", "fleet", "success", map[string]any{"synced": synced})
	writeJSON(w, http.StatusOK, map[string]any{"synced": synced, "errors": errs})
}

// --- RG09 / CA06: OCI Image Policy & Naming Policy ---

type governancePolicies struct {
	BlockLatestTag    bool     `json:"block_latest_tag"`
	AllowedRegistries []string `json:"allowed_registries"`
	DeniedImages      []string `json:"denied_images"`
	NamingRegex       string   `json:"naming_regex"`
}

func (s *Server) loadGovernancePolicies(ctx context.Context) governancePolicies {
	p := governancePolicies{
		AllowedRegistries: []string{},
		DeniedImages:      []string{},
	}
	var raw string
	if s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'governance_policies'`).Scan(&raw) == nil && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	return p
}

func (s *Server) handleGetGovernancePolicies(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"policies": s.loadGovernancePolicies(r.Context())})
}

func (s *Server) handleSaveGovernancePolicies(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var p governancePolicies
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if p.NamingRegex != "" {
		if _, err := regexp.Compile(p.NamingRegex); err != nil {
			writeError(w, http.StatusBadRequest, "invalid naming_regex: "+err.Error())
			return
		}
	}
	b, _ := json.Marshal(p)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO app_settings (key, value, updated_at) VALUES ('governance_policies', ?, CURRENT_TIMESTAMP)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP
	`, string(b))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "policies.governance.update", "system", "governance", "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"policies": p})
}

// --- DR05 / DR06: VM-Host Affinity & VM-VM Anti-Affinity Rules ---

type affinityRule struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	RuleType   string   `json:"rule_type"` // "host_affinity" or "anti_affinity"
	HostID     string   `json:"host_id"`
	Instances  []string `json:"instances"`
	Enabled    bool     `json:"enabled"`
	Compliant  bool     `json:"compliant"`
	Violations []string `json:"violations"`
}

func (s *Server) handleListAffinityRules(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, rule_type, host_id, instances_json, enabled FROM affinity_rules ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	instHost := map[string]string{}
	hostNames := map[string]string{}
	for _, sn := range snaps {
		hostNames[sn.Host.ID] = sn.Host.Name
		for _, inst := range sn.Instances {
			instHost[inst.Name] = sn.Host.ID
		}
	}

	out := []affinityRule{}
	for rows.Next() {
		var rule affinityRule
		var instJSON string
		var enInt int
		if rows.Scan(&rule.ID, &rule.Name, &rule.RuleType, &rule.HostID, &instJSON, &enInt) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(instJSON), &rule.Instances)
		rule.Enabled = enInt != 0
		rule.Compliant = true
		rule.Violations = []string{}

		if rule.Enabled {
			if rule.RuleType == "host_affinity" && rule.HostID != "" {
				for _, name := range rule.Instances {
					if actual, ok := instHost[name]; ok && actual != rule.HostID {
						rule.Compliant = false
						rule.Violations = append(rule.Violations, fmt.Sprintf("%s is on %s (must be on %s)", name, hostNames[actual], hostNames[rule.HostID]))
					}
				}
			} else if rule.RuleType == "anti_affinity" {
				byHost := map[string][]string{}
				for _, name := range rule.Instances {
					if actual, ok := instHost[name]; ok {
						byHost[actual] = append(byHost[actual], name)
					}
				}
				for hID, names := range byHost {
					if len(names) > 1 {
						rule.Compliant = false
						rule.Violations = append(rule.Violations, fmt.Sprintf("%s co-located on %s", strings.Join(names, " & "), hostNames[hID]))
					}
				}
			}
		}
		out = append(out, rule)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}

func (s *Server) handleCreateAffinityRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var rule affinityRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.Name == "" || (rule.RuleType != "host_affinity" && rule.RuleType != "anti_affinity") || len(rule.Instances) == 0 {
		writeError(w, http.StatusBadRequest, "name, rule_type (host_affinity|anti_affinity), and instances are required")
		return
	}
	idHex, _ := crypto.RandomHex(6)
	rule.ID = "aff-" + idHex
	ij, _ := json.Marshal(rule.Instances)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO affinity_rules (id, name, rule_type, host_id, instances_json, enabled) VALUES (?, ?, ?, ?, ?, 1)
	`, rule.ID, rule.Name, rule.RuleType, rule.HostID, string(ij))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "drs.affinity.create", "affinity_rule", rule.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": rule.ID})
}

func (s *Server) handleDeleteAffinityRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM affinity_rules WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- AL10: Capacity Forecasting ("Days Until Full" via Linear Regression on SQLite History) ---

func (s *Server) handleCapacityForecast(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type hostForecast struct {
		HostID            string   `json:"host_id"`
		HostName          string   `json:"host_name"`
		CurrentMemPct     float64  `json:"current_mem_pct"`
		MemDailyGrowthPct float64  `json:"mem_daily_growth_pct"`
		MemDaysUntilFull  *float64 `json:"mem_days_until_full"`
		SamplesAnalyzed   int      `json:"samples_analyzed"`
	}
	out := make([]hostForecast, 0, len(snaps))
	for _, sn := range snaps {
		hf := hostForecast{HostID: sn.Host.ID, HostName: sn.Host.Name}
		if sn.Resources != nil && sn.Resources.Memory.Total > 0 {
			hf.CurrentMemPct = math.Round(float64(sn.Resources.Memory.Used)*1000/float64(sn.Resources.Memory.Total)) / 10
		}
		rows, err := s.db.QueryContext(r.Context(), `
			SELECT ts, mem_used_bytes, mem_total_bytes
			FROM metric_samples_host
			WHERE host_id = ? AND mem_total_bytes > 0
			ORDER BY ts ASC
		`, sn.Host.ID)
		if err == nil {
			var xs, ys []float64
			var t0 time.Time
			for rows.Next() {
				var tsUnix, used, total int64
				if rows.Scan(&tsUnix, &used, &total) == nil && total > 0 {
					ts := time.Unix(tsUnix, 0).UTC()
					if t0.IsZero() {
						t0 = ts
					}
					xs = append(xs, ts.Sub(t0).Hours()/24.0)
					ys = append(ys, float64(used)*100.0/float64(total))
				}
			}
			rows.Close()
			hf.SamplesAnalyzed = len(xs)
			if len(xs) >= 5 {
				// Ordinary Least Squares slope (percentage points per day)
				var sumX, sumY, sumXY, sumXX float64
				n := float64(len(xs))
				for i := range xs {
					sumX += xs[i]
					sumY += ys[i]
					sumXY += xs[i] * ys[i]
					sumXX += xs[i] * xs[i]
				}
				denom := n*sumXX - sumX*sumX
				if denom > 1e-9 {
					slope := (n*sumXY - sumX*sumY) / denom
					hf.MemDailyGrowthPct = math.Round(slope*100) / 100
					if slope > 0.05 && hf.CurrentMemPct < 95 {
						days := math.Round(((95.0-hf.CurrentMemPct)/slope)*10) / 10
						hf.MemDaysUntilFull = &days
					}
				}
			}
		}
		out = append(out, hf)
	}
	writeJSON(w, http.StatusOK, map[string]any{"forecasts": out})
}

// --- OP08 / CA07: Cost & Showback Report ---

func (s *Server) handleShowbackReport(w http.ResponseWriter, r *http.Request) {
	rateCPU := 5.0
	rateRAM := 2.5
	rateDisk := 0.15
	currency := "EUR"
	if v, err := strconv.ParseFloat(r.URL.Query().Get("rate_cpu"), 64); err == nil && v >= 0 {
		rateCPU = v
	}
	if v, err := strconv.ParseFloat(r.URL.Query().Get("rate_ram"), 64); err == nil && v >= 0 {
		rateRAM = v
	}
	if v, err := strconv.ParseFloat(r.URL.Query().Get("rate_disk"), 64); err == nil && v >= 0 {
		rateDisk = v
	}

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	type row struct {
		HostName     string  `json:"host_name"`
		Project      string  `json:"project"`
		InstanceName string  `json:"instance_name"`
		VCPUs        float64 `json:"vcpus"`
		RAMGiB       float64 `json:"ram_gib"`
		DiskGiB      float64 `json:"disk_gib"`
		MonthlyCost  float64 `json:"monthly_cost"`
	}
	items := []row{}
	var grandTotal float64
	for _, sn := range snaps {
		for _, inst := range sn.Instances {
			vcpu := 1.0
			if raw := inst.ExpandedConfig["limits.cpu"]; raw != "" {
				if n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && n > 0 {
					vcpu = n
				}
			}
			ramGiB := 1.0
			if raw := inst.ExpandedConfig["limits.memory"]; raw != "" {
				ramGiB = parseSizeGiB(raw, 1.0)
			} else if inst.State != nil && inst.State.Memory.Usage > 0 {
				ramGiB = float64(inst.State.Memory.Usage) / (1024 * 1024 * 1024)
			}
			diskGiB := 10.0
			if root, ok := inst.ExpandedDevices["root"]; ok && root["size"] != "" {
				diskGiB = parseSizeGiB(root["size"], 10.0)
			} else if inst.State != nil && inst.State.Disk["root"].Usage > 0 {
				diskGiB = float64(inst.State.Disk["root"].Usage) / (1024 * 1024 * 1024)
			}
			cost := math.Round((vcpu*rateCPU+ramGiB*rateRAM+diskGiB*rateDisk)*100) / 100
			grandTotal += cost
			items = append(items, row{
				HostName:     sn.Host.Name,
				Project:      inst.Project,
				InstanceName: inst.Name,
				VCPUs:        math.Round(vcpu*10) / 10,
				RAMGiB:       math.Round(ramGiB*100) / 100,
				DiskGiB:      math.Round(diskGiB*100) / 100,
				MonthlyCost:  cost,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"currency":   currency,
		"rates":      map[string]float64{"cpu": rateCPU, "ram_gib": rateRAM, "disk_gib": rateDisk},
		"total_cost": math.Round(grandTotal*100) / 100,
		"workloads":  items,
	})
}

func parseSizeGiB(s string, fallback float64) float64 {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "TIB") || strings.HasSuffix(s, "TB"):
		mult = 1024
		s = strings.TrimRight(s, "TIB")
	case strings.HasSuffix(s, "GIB") || strings.HasSuffix(s, "GB") || strings.HasSuffix(s, "G"):
		mult = 1
		s = strings.TrimRight(s, "GIB")
	case strings.HasSuffix(s, "MIB") || strings.HasSuffix(s, "MB") || strings.HasSuffix(s, "M"):
		mult = 1.0 / 1024.0
		s = strings.TrimRight(s, "MIB")
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && v > 0 {
		return v * mult
	}
	return fallback
}

// --- CA05: Workload Leases ---

type workloadLease struct {
	ID             string    `json:"id"`
	HostID         string    `json:"host_id"`
	Project        string    `json:"project"`
	InstanceName   string    `json:"instance_name"`
	Owner          string    `json:"owner"`
	ExpiresAt      time.Time `json:"expires_at"`
	ActionOnExpiry string    `json:"action_on_expiry"`
	Status         string    `json:"status"`
}

func (s *Server) handleListWorkloadLeases(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, instance_name, owner, expires_at, action_on_expiry, status
		FROM workload_leases ORDER BY expires_at ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []workloadLease{}
	for rows.Next() {
		var l workloadLease
		if rows.Scan(&l.ID, &l.HostID, &l.Project, &l.InstanceName, &l.Owner, &l.ExpiresAt, &l.ActionOnExpiry, &l.Status) == nil {
			out = append(out, l)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"leases": out})
}

func (s *Server) handleCreateWorkloadLease(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID         string `json:"host_id"`
		Project        string `json:"project"`
		InstanceName   string `json:"instance_name"`
		DurationDays   int    `json:"duration_days"`
		ActionOnExpiry string `json:"action_on_expiry"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.HostID == "" || req.InstanceName == "" || req.DurationDays <= 0 {
		writeError(w, http.StatusBadRequest, "host_id, instance_name, and duration_days > 0 are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.ActionOnExpiry != "notify" {
		req.ActionOnExpiry = "stop"
	}
	idHex, _ := crypto.RandomHex(6)
	id := "lease-" + idHex
	exp := time.Now().UTC().Add(time.Duration(req.DurationDays) * 24 * time.Hour)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO workload_leases (id, host_id, project, instance_name, owner, expires_at, action_on_expiry, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'active')
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET expires_at = excluded.expires_at, action_on_expiry = excluded.action_on_expiry, status = 'active'
	`, id, req.HostID, req.Project, req.InstanceName, actor.Username, exp, req.ActionOnExpiry)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "lease.set", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{"expires_at": exp})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "expires_at": exp})
}

func (s *Server) handleDeleteWorkloadLease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM workload_leases WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleEnforceExpiredLeases(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, instance_name, action_on_expiry
		FROM workload_leases WHERE status = 'active' AND expires_at <= CURRENT_TIMESTAMP
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	enforced := 0
	for rows.Next() {
		var id, hostID, proj, inst, act string
		if rows.Scan(&id, &hostID, &proj, &inst, &act) != nil {
			continue
		}
		if act == "stop" {
			if conn, _, cErr := s.collector.GetConnector(r.Context(), hostID); cErr == nil {
				_, _ = conn.UpdateInstanceState(r.Context(), proj, inst, "stop", false, 30)
			}
		}
		_, _ = s.db.ExecContext(r.Context(), `UPDATE workload_leases SET status = 'expired' WHERE id = ?`, id)
		enforced++
	}
	s.authSvc.RecordAudit(r.Context(), actor, "lease.enforce", "system", "leases", "success", map[string]any{"enforced": enforced})
	writeJSON(w, http.StatusOK, map[string]any{"enforced": enforced})
}

// --- BK06: DR Failover Runbooks ---

type drStep struct {
	Project      string `json:"project"`
	InstanceName string `json:"instance_name"`
	DelaySec     int    `json:"delay_sec"`
}

type drRunbook struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Description  string     `json:"description"`
	TargetHostID string     `json:"target_host_id"`
	Steps        []drStep   `json:"steps"`
	LastRunAt    *time.Time `json:"last_run_at,omitempty"`
	LastStatus   string     `json:"last_status"`
}

func (s *Server) handleListDRRunbooks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, description, target_host_id, steps_json, last_run_at, last_status
		FROM dr_runbooks ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []drRunbook{}
	for rows.Next() {
		var rb drRunbook
		var sj string
		var lr sql.NullTime
		if rows.Scan(&rb.ID, &rb.Name, &rb.Description, &rb.TargetHostID, &sj, &lr, &rb.LastStatus) == nil {
			_ = json.Unmarshal([]byte(sj), &rb.Steps)
			if lr.Valid {
				rb.LastRunAt = &lr.Time
			}
			out = append(out, rb)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runbooks": out})
}

func (s *Server) handleCreateDRRunbook(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var rb drRunbook
	if err := json.NewDecoder(r.Body).Decode(&rb); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rb.Name = strings.TrimSpace(rb.Name)
	if rb.Name == "" || rb.TargetHostID == "" || len(rb.Steps) == 0 {
		writeError(w, http.StatusBadRequest, "name, target_host_id, and at least one step are required")
		return
	}
	idHex, _ := crypto.RandomHex(6)
	rb.ID = "dr-" + idHex
	sj, _ := json.Marshal(rb.Steps)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO dr_runbooks (id, name, description, target_host_id, steps_json) VALUES (?, ?, ?, ?, ?)
	`, rb.ID, rb.Name, rb.Description, rb.TargetHostID, string(sj))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "dr.runbook.create", "dr_runbook", rb.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": rb.ID})
}

func (s *Server) handleDeleteDRRunbook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM dr_runbooks WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleExecuteDRRunbook(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var name, targetHostID, sj string
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, target_host_id, steps_json FROM dr_runbooks WHERE id = ?`, id).Scan(&name, &targetHostID, &sj); err != nil {
		writeError(w, http.StatusNotFound, "DR runbook not found")
		return
	}
	var steps []drStep
	_ = json.Unmarshal([]byte(sj), &steps)
	conn, _, err := s.collector.GetConnector(r.Context(), targetHostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), targetHostID, actor, "dr.failover.runbook", "default", "dr_runbook", name)
	go func(tID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		for i, st := range steps {
			proj := st.Project
			if proj == "" {
				proj = "default"
			}
			s.tasks.UpdateProgress(ctx, tID, ((i+1)*100)/(len(steps)+1), fmt.Sprintf("Starting failover workload %s/%s...", proj, st.InstanceName))
			if op, sErr := conn.UpdateInstanceState(ctx, proj, st.InstanceName, "start", false, 30); sErr != nil {
				_, _ = s.db.ExecContext(ctx, `UPDATE dr_runbooks SET last_run_at = CURRENT_TIMESTAMP, last_status = ? WHERE id = ?`, "failed: "+sErr.Error(), id)
				s.tasks.Complete(ctx, tID, "", "failed", sErr.Error())
				return
			} else if op != nil && op.ID != "" {
				_, _ = conn.WaitOperation(ctx, op.ID)
			}
			if st.DelaySec > 0 && i < len(steps)-1 {
				time.Sleep(time.Duration(st.DelaySec) * time.Second)
			}
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE dr_runbooks SET last_run_at = CURRENT_TIMESTAMP, last_status = 'succeeded' WHERE id = ?`, id)
		s.collector.PollHost(ctx, targetHostID)
		s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("DR failover runbook %s completed (%d workloads started)", name, len(steps)))
		s.tasks.Complete(ctx, tID, "", "succeeded", "")
	}(task.ID)
	s.authSvc.RecordAudit(r.Context(), actor, "dr.runbook.execute", "dr_runbook", name, "success", nil)
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}

// --- SC07 / SC09: OCI Self-Healing & Auto-Scaling (HPA) Reconciler ---

func (s *Server) handleReconcileOCIAppGroup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		AutoHeal     bool    `json:"auto_heal"`
		MinReplicas  int     `json:"min_replicas"`
		MaxReplicas  int     `json:"max_replicas"`
		TargetMemPct float64 `json:"target_mem_pct"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	g, err := s.loadOCIAppGroup(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "OCI app group not found")
		return
	}
	snap, err := s.collector.GetHostSnapshot(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	healed := 0
	var avgMemPct float64
	running := 0
	for _, inst := range snap.Instances {
		if !strings.HasPrefix(inst.Name, g.Name+"-") {
			continue
		}
		if inst.Status != "Running" && req.AutoHeal {
			if _, sErr := conn.UpdateInstanceState(r.Context(), g.Project, inst.Name, "start", false, 30); sErr == nil {
				healed++
			}
		} else if inst.Status == "Running" {
			running++
			if inst.State != nil && inst.State.Memory.Usage > 0 {
				limGiB := parseSizeGiB(g.MemoryLimit, 0.5)
				if limGiB > 0 {
					avgMemPct += (float64(inst.State.Memory.Usage) / (limGiB * 1024 * 1024 * 1024)) * 100.0
				}
			}
		}
	}
	if running > 0 {
		avgMemPct = avgMemPct / float64(running)
	}
	recommended := g.Replicas
	if req.TargetMemPct > 0 && req.MaxReplicas > req.MinReplicas {
		if avgMemPct > req.TargetMemPct && g.Replicas < req.MaxReplicas {
			recommended = g.Replicas + 1
		} else if avgMemPct < req.TargetMemPct*0.4 && g.Replicas > req.MinReplicas {
			recommended = g.Replicas - 1
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "oci.group.reconcile", "oci_group", g.Name, "success", map[string]any{"healed": healed, "recommended_replicas": recommended})
	writeJSON(w, http.StatusOK, map[string]any{
		"healed":               healed,
		"running_replicas":     running,
		"avg_mem_pct":          math.Round(avgMemPct*10) / 10,
		"current_replicas":     g.Replicas,
		"recommended_replicas": recommended,
	})
}

// --- HO08: Active DMTF Redfish BMC Power Control ---

func (s *Server) handleRedfishPowerAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		ResetType string `json:"reset_type"` // On, GracefulShutdown, GracefulRestart, ForceRestart, ForceOff
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var kind, endpoint, username, caPEM string
	var secEnc sql.NullString
	var skipVerify int
	err := s.db.QueryRowContext(r.Context(), `
		SELECT kind, endpoint_url, username, encrypted_secret, ca_cert_pem, tls_skip_verify
		FROM enterprise_integrations WHERE id = ?
	`, id).Scan(&kind, &endpoint, &username, &secEnc, &caPEM, &skipVerify)
	if err != nil {
		writeError(w, http.StatusNotFound, "integration not found")
		return
	}
	if kind != "redfish" {
		writeError(w, http.StatusBadRequest, "power actions are only supported for Redfish BMC integrations")
		return
	}
	secret := ""
	if secEnc.Valid && secEnc.String != "" {
		if plain, decErr := s.vault.Decrypt(secEnc.String); decErr == nil {
			secret = string(plain)
		}
	}
	cfg := integrations.ClientConfig{
		EndpointURL:   endpoint,
		Username:      username,
		Secret:        secret,
		CACertPEM:     caPEM,
		TLSSkipVerify: skipVerify != 0,
	}
	if err := integrations.RedfishPowerAction(r.Context(), cfg, req.ResetType); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "redfish.power."+req.ResetType, "integration", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "reset_type": req.ResetType})
}
