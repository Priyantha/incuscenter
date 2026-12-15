package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/smtp"
	"runtime"
	"sort"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
)

var serverStartedAt = time.Now().UTC()

// --- DRS Placement Scores & Admission Control (DR08, HA03) ---

type hostPlacementScore struct {
	HostID          string   `json:"host_id"`
	HostName        string   `json:"host_name"`
	Status          string   `json:"status"`
	Score           int      `json:"score"` // 0–100
	Recommended     bool     `json:"recommended"`
	CPUUsagePct     *float64 `json:"cpu_usage_pct"`
	MemFreeBytes    int64    `json:"mem_free_bytes"`
	MemTotalBytes   int64    `json:"mem_total_bytes"`
	StorageFreeByte int64    `json:"storage_free_bytes"`
	StorageTotalB   int64    `json:"storage_total_bytes"`
	WorkloadCount   int      `json:"workload_count"`
	Note            string   `json:"note"`
}

func (s *Server) computePlacementScores(ctx context.Context) ([]hostPlacementScore, error) {
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]hostPlacementScore, 0, len(snaps))
	for _, snap := range snaps {
		row := hostPlacementScore{
			HostID:        snap.Host.ID,
			HostName:      snap.Host.Name,
			Status:        snap.Host.Status,
			WorkloadCount: len(snap.Instances),
		}
		if snap.Host.Status != "online" {
			row.Score = 0
			row.Note = "Host unreachable — excluded from placement"
			out = append(out, row)
			continue
		}

		// Latest CPU % from SQLite metrics
		var cpuVal sql.NullFloat64
		_ = s.db.QueryRowContext(ctx, `SELECT cpu_pct FROM metric_samples_host WHERE host_id = ? ORDER BY ts DESC LIMIT 1`, snap.Host.ID).Scan(&cpuVal)
		cpuFreeRatio := 0.75
		if cpuVal.Valid {
			v := cpuVal.Float64
			row.CPUUsagePct = &v
			cpuFreeRatio = math.Max(0, math.Min(1, (100.0-v)/100.0))
		}

		memFreeRatio := 0.5
		if snap.Resources != nil && snap.Resources.Memory.Total > 0 {
			row.MemTotalBytes = snap.Resources.Memory.Total
			row.MemFreeBytes = snap.Resources.Memory.Total - snap.Resources.Memory.Used
			if row.MemFreeBytes < 0 {
				row.MemFreeBytes = 0
			}
			memFreeRatio = float64(row.MemFreeBytes) / float64(row.MemTotalBytes)
		}

		var stTotal, stUsed int64
		for _, p := range snap.StoragePools {
			if p.SpaceTotal != nil && p.SpaceUsed != nil {
				stTotal += *p.SpaceTotal
				stUsed += *p.SpaceUsed
			}
		}
		stFreeRatio := 0.5
		if stTotal > 0 {
			row.StorageTotalB = stTotal
			row.StorageFreeByte = stTotal - stUsed
			if row.StorageFreeByte < 0 {
				row.StorageFreeByte = 0
			}
			stFreeRatio = float64(row.StorageFreeByte) / float64(stTotal)
		}

		// Weighted DRS score: 45% RAM headroom, 35% CPU headroom, 20% Storage headroom
		score := int(math.Round((memFreeRatio*0.45 + cpuFreeRatio*0.35 + stFreeRatio*0.20) * 100.0))
		if score < 0 {
			score = 0
		}
		if score > 100 {
			score = 100
		}
		row.Score = score
		switch {
		case stFreeRatio < 0.12:
			row.Note = "Storage headroom critical (<12% free)"
		case memFreeRatio < 0.15:
			row.Note = "Memory headroom tight (<15% free)"
		case score >= 65:
			row.Note = "Healthy headroom (N+1 admission OK)"
		default:
			row.Note = "Moderate utilization"
		}
		out = append(out, row)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 0 && out[0].Score >= 40 && out[0].Status == "online" {
		out[0].Recommended = true
	}
	return out, nil
}

func (s *Server) handlePlacementScores(w http.ResponseWriter, r *http.Request) {
	scores, err := s.computePlacementScores(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scores": scores})
}

// --- Capacity & Growth Report (AL08, AL09) ---

func (s *Server) handleCapacityReport(w http.ResponseWriter, r *http.Request) {
	scores, err := s.computePlacementScores(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour).Unix()
	type capRow struct {
		hostPlacementScore
		AvgCPUPct7d     *float64 `json:"avg_cpu_pct_7d"`
		PeakCPUPct7d    *float64 `json:"peak_cpu_pct_7d"`
		SampleCount7d   int      `json:"sample_count_7d"`
		DaysTo90PctDisk *int     `json:"days_to_90pct_disk"`
	}
	report := make([]capRow, 0, len(scores))
	for _, sc := range scores {
		cr := capRow{hostPlacementScore: sc}
		var avgCPU, peakCPU sql.NullFloat64
		var cnt int
		_ = s.db.QueryRowContext(r.Context(), `
			SELECT AVG(cpu_pct), MAX(cpu_pct), COUNT(*)
			FROM metric_samples_host WHERE host_id = ? AND ts >= ?
		`, sc.HostID, cutoff).Scan(&avgCPU, &peakCPU, &cnt)
		cr.SampleCount7d = cnt
		if avgCPU.Valid {
			v := math.Round(avgCPU.Float64*10) / 10
			cr.AvgCPUPct7d = &v
		}
		if peakCPU.Valid {
			v := math.Round(peakCPU.Float64*10) / 10
			cr.PeakCPUPct7d = &v
		}
		// Estimate storage growth trend if at least 24h of samples exist
		var firstTS, lastTS int64
		var firstUsed, lastUsed, lastTotal sql.NullInt64
		_ = s.db.QueryRowContext(r.Context(), `SELECT ts, storage_used_bytes FROM metric_samples_host WHERE host_id = ? AND storage_used_bytes IS NOT NULL ORDER BY ts ASC LIMIT 1`, sc.HostID).Scan(&firstTS, &firstUsed)
		_ = s.db.QueryRowContext(r.Context(), `SELECT ts, storage_used_bytes, storage_total_bytes FROM metric_samples_host WHERE host_id = ? AND storage_used_bytes IS NOT NULL ORDER BY ts DESC LIMIT 1`, sc.HostID).Scan(&lastTS, &lastUsed, &lastTotal)
		if firstUsed.Valid && lastUsed.Valid && lastTotal.Valid && lastTotal.Int64 > 0 && (lastTS-firstTS) >= 86400 {
			bytesPerDay := float64(lastUsed.Int64-firstUsed.Int64) / (float64(lastTS-firstTS) / 86400.0)
			target90 := float64(lastTotal.Int64) * 0.90
			if bytesPerDay > 1<<20 && float64(lastUsed.Int64) < target90 {
				days := int(math.Round((target90 - float64(lastUsed.Int64)) / bytesPerDay))
				cr.DaysTo90PctDisk = &days
			}
		}
		report = append(report, cr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": time.Now().UTC(),
		"hosts":        report,
	})
}

// --- Appliance Health & Anonymized Diagnostics Bundle (VC01, OB08) ---

func (s *Server) handleApplianceHealth(w http.ResponseWriter, r *http.Request) {
	var hostSamples, instSamples, taskCount, auditCount, hostCount int
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM metric_samples_host`).Scan(&hostSamples)
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM metric_samples_instance`).Scan(&instSamples)
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM tasks`).Scan(&taskCount)
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM audit_logs`).Scan(&auditCount)
	_ = s.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM hosts`).Scan(&hostCount)

	var pageCount, pageSize int64
	_ = s.db.QueryRowContext(r.Context(), `PRAGMA page_count`).Scan(&pageCount)
	_ = s.db.QueryRowContext(r.Context(), `PRAGMA page_size`).Scan(&pageSize)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":                "healthy",
		"started_at":            serverStartedAt,
		"uptime_seconds":        int64(time.Since(serverStartedAt).Seconds()),
		"go_version":            runtime.Version(),
		"goroutines":            runtime.NumGoroutine(),
		"heap_alloc_bytes":      mem.HeapAlloc,
		"db_size_bytes":         pageCount * pageSize,
		"hosts_count":           hostCount,
		"host_metric_samples":   hostSamples,
		"inst_metric_samples":   instSamples,
		"tasks_count":           taskCount,
		"audit_entries_count":   auditCount,
	})
}

// handleDiagnosticsBundle streams a redacted support ZIP bundle containing no credentials or secrets (OB08).
func (s *Server) handleDiagnosticsBundle(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addJSON := func(name string, v any) {
		f, err := zw.Create(name)
		if err != nil {
			return
		}
		b, _ := json.MarshalIndent(v, "", "  ")
		_, _ = f.Write(b)
	}

	// 1. Appliance summary
	addJSON("appliance.json", map[string]any{
		"generated_at": time.Now().UTC(),
		"started_at":   serverStartedAt,
		"go_version":   runtime.Version(),
		"goroutines":   runtime.NumGoroutine(),
		"note":         "All credentials, session tokens, private keys, and environment secrets are excluded from this bundle.",
	})

	// 2. Sanitized hosts summary
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	hostSummaries := make([]map[string]any, 0, len(snaps))
	for _, sn := range snaps {
		hostSummaries = append(hostSummaries, map[string]any{
			"id":             sn.Host.ID,
			"name":           sn.Host.Name,
			"transport":      sn.Host.TransportType,
			"status":         sn.Host.Status,
			"incus_version":  sn.Host.IncusVersion,
			"last_error":     sn.Host.LastError,
			"instances":      len(sn.Instances),
			"storage_pools":  len(sn.StoragePools),
			"volumes":        len(sn.Volumes),
			"networks":       len(sn.Networks),
			"api_extensions": len(sn.Host.APIExtensions),
		})
	}
	addJSON("hosts_summary.json", hostSummaries)

	// 3. Recent tasks & placement scores
	tasks, _ := s.tasks.ListRecent(r.Context(), 100)
	addJSON("recent_tasks.json", tasks)
	scores, _ := s.computePlacementScores(r.Context())
	addJSON("placement_scores.json", scores)

	_ = zw.Close()
	filename := fmt.Sprintf("incuscenter-diagnostics-%s.zip", time.Now().UTC().Format("20060102-1504"))
	s.authSvc.RecordAudit(r.Context(), actor, "ops.diagnostics.download", "system", filename, "success", nil)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	_, _ = w.Write(buf.Bytes())
}

// --- OpenTofu / Terraform & CLI IaC Export (AU07) ---

func (s *Server) handleExportInstanceIaC(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	inst, err := conn.GetInstance(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	tfName := strings.ReplaceAll(strings.ReplaceAll(inst.Name, "-", "_"), ".", "_")
	var hcl strings.Builder
	fmt.Fprintf(&hcl, "resource \"incus_instance\" %q {\n", tfName)
	fmt.Fprintf(&hcl, "  name        = %q\n", inst.Name)
	if inst.Project != "" && inst.Project != "default" {
		fmt.Fprintf(&hcl, "  project     = %q\n", inst.Project)
	}
	fmt.Fprintf(&hcl, "  type        = %q\n", inst.Type)
	if inst.Description != "" {
		fmt.Fprintf(&hcl, "  description = %q\n", inst.Description)
	}
	if len(inst.Profiles) > 0 {
		quoted := make([]string, len(inst.Profiles))
		for i, p := range inst.Profiles {
			quoted[i] = fmt.Sprintf("%q", p)
		}
		fmt.Fprintf(&hcl, "  profiles    = [%s]\n", strings.Join(quoted, ", "))
	}

	// Config keys (skip volatile.*, mask secrets)
	var keys []string
	for k := range inst.Config {
		if !strings.HasPrefix(k, "volatile.") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		hcl.WriteString("\n  config = {\n")
		for _, k := range keys {
			val := inst.Config[k]
			upper := strings.ToUpper(k)
			if strings.Contains(upper, "PASSWORD") || strings.Contains(upper, "SECRET") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "KEY") {
				val = "REDACTED_USE_TF_VAR"
			}
			fmt.Fprintf(&hcl, "    %q = %q\n", k, val)
		}
		hcl.WriteString("  }\n")
	}

	// Devices
	var devNames []string
	for d := range inst.Devices {
		devNames = append(devNames, d)
	}
	sort.Strings(devNames)
	for _, dn := range devNames {
		d := inst.Devices[dn]
		fmt.Fprintf(&hcl, "\n  device {\n    name = %q\n    type = %q\n    properties = {\n", dn, d["type"])
		var pk []string
		for k := range d {
			if k != "type" {
				pk = append(pk, k)
			}
		}
		sort.Strings(pk)
		for _, k := range pk {
			fmt.Fprintf(&hcl, "      %q = %q\n", k, d[k])
		}
		hcl.WriteString("    }\n  }\n")
	}
	hcl.WriteString("}\n")

	cliFlag := ""
	if inst.Type == "virtual-machine" {
		cliFlag = " --vm"
	}
	cliCmd := fmt.Sprintf("incus launch images:debian/12/cloud %s%s", inst.Name, cliFlag)
	if cpu := inst.Config["limits.cpu"]; cpu != "" {
		cliCmd += fmt.Sprintf(" -c limits.cpu=%s", cpu)
	}
	if mem := inst.Config["limits.memory"]; mem != "" {
		cliCmd += fmt.Sprintf(" -c limits.memory=%s", mem)
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"hcl": hcl.String(),
		"cli": cliCmd,
	})
}

// --- SMTP Settings & Test Email (AD03, AL06) ---

type smtpConfigRecord struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
	FromAddress string `json:"from_address"`
	ToAddresses string `json:"to_addresses"`
	UseTLS      bool   `json:"use_tls"`
	encPassword string
}

func (s *Server) loadSMTPConfig(ctx context.Context) (*smtpConfigRecord, error) {
	cfg := &smtpConfigRecord{Port: 587, UseTLS: true}
	var en, tlsFlag int
	err := s.db.QueryRowContext(ctx, `
		SELECT enabled, host, port, username, encrypted_password, from_address, to_addresses, use_tls
		FROM smtp_config WHERE id = 1
	`).Scan(&en, &cfg.Host, &cfg.Port, &cfg.Username, &cfg.encPassword, &cfg.FromAddress, &cfg.ToAddresses, &tlsFlag)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.Enabled = en == 1
	cfg.UseTLS = tlsFlag == 1
	cfg.HasPassword = cfg.encPassword != ""
	return cfg, nil
}

func (s *Server) handleGetSMTPConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadSMTPConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"smtp": cfg})
}

func (s *Server) handleSaveSMTPConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		smtpConfigRecord
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	existing, _ := s.loadSMTPConfig(r.Context())
	encPass := ""
	if existing != nil {
		encPass = existing.encPassword
	}
	if strings.TrimSpace(req.Password) != "" {
		var err error
		encPass, err = s.vault.Encrypt([]byte(strings.TrimSpace(req.Password)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encrypt smtp password failed")
			return
		}
	}
	en, tlsFlag := 0, 0
	if req.Enabled {
		en = 1
	}
	if req.UseTLS {
		tlsFlag = 1
	}
	if req.Port <= 0 {
		req.Port = 587
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO smtp_config (id, enabled, host, port, username, encrypted_password, from_address, to_addresses, use_tls, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled, host = excluded.host, port = excluded.port,
			username = excluded.username, encrypted_password = excluded.encrypted_password,
			from_address = excluded.from_address, to_addresses = excluded.to_addresses,
			use_tls = excluded.use_tls, updated_at = CURRENT_TIMESTAMP
	`, en, strings.TrimSpace(req.Host), req.Port, strings.TrimSpace(req.Username), encPass,
		strings.TrimSpace(req.FromAddress), strings.TrimSpace(req.ToAddresses), tlsFlag)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "smtp.update", "smtp_config", req.Host, "success", nil)
	saved, _ := s.loadSMTPConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"smtp": saved})
}

func (s *Server) handleTestSMTP(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadSMTPConfig(r.Context())
	if err != nil || cfg.Host == "" || cfg.FromAddress == "" || cfg.ToAddresses == "" {
		writeError(w, http.StatusBadRequest, "SMTP host, from_address, and to_addresses must be configured first")
		return
	}
	var pass string
	if cfg.encPassword != "" {
		if plain, dErr := s.vault.Decrypt(cfg.encPassword); dErr == nil {
			pass = string(plain)
		}
	}
	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	toList := []string{}
	for _, part := range strings.Split(cfg.ToAddresses, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			toList = append(toList, trimmed)
		}
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: IncusCenter SMTP Test\r\n\r\nThis is a test notification from IncusCenter (%s).\r\n",
		cfg.FromAddress, strings.Join(toList, ", "), time.Now().UTC().Format(time.RFC3339))

	c, err := smtp.Dial(addr)
	if err != nil {
		writeError(w, http.StatusBadGateway, "SMTP dial failed: "+err.Error())
		return
	}
	defer c.Close()
	if cfg.UseTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
				writeError(w, http.StatusBadGateway, "STARTTLS failed: "+err.Error())
				return
			}
		}
	}
	if cfg.Username != "" && pass != "" {
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, pass, cfg.Host)); err != nil {
			writeError(w, http.StatusBadGateway, "SMTP auth failed: "+err.Error())
			return
		}
	}
	if err := c.Mail(cfg.FromAddress); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	for _, rcpt := range toList {
		if err := c.Rcpt(rcpt); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	wc, err := c.Data()
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_, _ = wc.Write([]byte(msg))
	_ = wc.Close()
	_ = c.Quit()
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent", "to": strings.Join(toList, ", ")})
}

// --- vApps / Ordered Boot Groups (OR09) ---

type vAppStep struct {
	HostID       string `json:"host_id"`
	Project      string `json:"project"`
	InstanceName string `json:"instance_name"`
	DelaySec     int    `json:"delay_sec"`
}

type vAppRecord struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Steps       []vAppStep `json:"steps"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (s *Server) handleListVApps(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, description, steps_json, created_at FROM vapps ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []vAppRecord{}
	for rows.Next() {
		var v vAppRecord
		var sj string
		if rows.Scan(&v.ID, &v.Name, &v.Description, &sj, &v.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(sj), &v.Steps)
			if v.Steps == nil {
				v.Steps = []vAppStep{}
			}
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"vapps": out})
}

func (s *Server) handleCreateVApp(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name        string     `json:"name"`
		Description string     `json:"description"`
		Steps       []vAppStep `json:"steps"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Steps) == 0 {
		writeError(w, http.StatusBadRequest, "name and at least one startup step are required")
		return
	}
	hexID, _ := crypto.RandomHex(6)
	id := "vapp-" + hexID
	sj, _ := json.Marshal(req.Steps)
	if _, err := s.db.ExecContext(r.Context(), `INSERT INTO vapps (id, name, description, steps_json) VALUES (?, ?, ?, ?)`,
		id, req.Name, strings.TrimSpace(req.Description), string(sj)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "vapp.create", "vapp", req.Name, "success", map[string]any{"steps": len(req.Steps)})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteVApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM vapps WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRunVAppAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	action := r.PathValue("action") // "start" or "stop"
	if action != "start" && action != "stop" {
		writeError(w, http.StatusBadRequest, "action must be start or stop")
		return
	}
	var name, sj string
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, steps_json FROM vapps WHERE id = ?`, id).Scan(&name, &sj); err != nil {
		writeError(w, http.StatusNotFound, "vApp not found")
		return
	}
	var steps []vAppStep
	_ = json.Unmarshal([]byte(sj), &steps)
	if action == "stop" {
		// Reverse startup order on graceful shutdown (OR09)
		for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
			steps[i], steps[j] = steps[j], steps[i]
		}
	}
	task, _ := s.tasks.Create(r.Context(), "vapp", actor, "vapp."+action, "default", "vapp", name)
	go func(tID string, seq []vAppStep) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		for idx, st := range seq {
			pct := int(math.Round(float64(idx+1) / float64(len(seq)) * 95.0))
			if tID != "" {
				s.tasks.UpdateProgress(ctx, tID, pct, fmt.Sprintf("Step %d/%d: %s %s", idx+1, len(seq), action, st.InstanceName))
			}
			conn, _, err := s.collector.GetConnector(ctx, st.HostID)
			if err != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, "", "failed", fmt.Sprintf("step %s: %v", st.InstanceName, err))
				}
				return
			}
			proj := st.Project
			if proj == "" {
				proj = "default"
			}
			if op, err := conn.UpdateInstanceState(ctx, proj, st.InstanceName, action, false, 30); err == nil && op != nil && op.ID != "" {
				_, _ = conn.WaitOperation(ctx, op.ID)
			}
			if st.DelaySec > 0 && idx < len(seq)-1 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Duration(st.DelaySec) * time.Second):
				}
			}
		}
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("vApp %s %sed (%d steps)", name, action, len(seq)))
			s.tasks.Complete(ctx, tID, "", "succeeded", "")
		}
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), steps)
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}
