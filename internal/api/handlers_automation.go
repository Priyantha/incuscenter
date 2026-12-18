package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

// --- Feature 4: Shared SSH Key & Script Library + Batch Runner ---

type automationSSHKey struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	PublicKey   string    `json:"public_key"`
	Fingerprint string    `json:"fingerprint"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type automationScript struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Interpreter string    `json:"interpreter"`
	Body        string    `json:"body"`
	TimeoutSec  int       `json:"timeout_sec"`
	CreatedBy   string    `json:"created_by"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type batchTarget struct {
	HostID       string `json:"host_id"`
	Project      string `json:"project"`
	InstanceName string `json:"instance_name"`
}

type batchTargetResult struct {
	HostID       string `json:"host_id"`
	Project      string `json:"project"`
	InstanceName string `json:"instance_name"`
	Success      bool   `json:"success"`
	ReturnCode   int    `json:"return_code"`
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	DurationMs   int64  `json:"duration_ms"`
}

type automationRunRecord struct {
	ID           string              `json:"id"`
	Kind         string              `json:"kind"` // ssh_key_deploy | script_exec
	RefID        string              `json:"ref_id"`
	RefName      string              `json:"ref_name"`
	TargetCount  int                 `json:"target_count"`
	SuccessCount int                 `json:"success_count"`
	FailureCount int                 `json:"failure_count"`
	Status       string              `json:"status"`
	Results      []batchTargetResult `json:"results"`
	CreatedBy    string              `json:"created_by"`
	CreatedAt    time.Time           `json:"created_at"`
	FinishedAt   *time.Time          `json:"finished_at,omitempty"`
}

type commandCapturer interface {
	ExecCommandCapture(ctx context.Context, project, name string, command []string) (*incus.ExecResult, error)
}

func (s *Server) handleListAutomationSSHKeys(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, public_key, fingerprint, created_by, created_at FROM automation_ssh_keys ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []automationSSHKey{}
	for rows.Next() {
		var k automationSSHKey
		if rows.Scan(&k.ID, &k.Name, &k.PublicKey, &k.Fingerprint, &k.CreatedBy, &k.CreatedAt) == nil {
			out = append(out, k)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ssh_keys": out})
}

func (s *Server) handleCreateAutomationSSHKey(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.PublicKey = strings.TrimSpace(req.PublicKey)
	if req.Name == "" || req.PublicKey == "" {
		writeError(w, http.StatusBadRequest, "name and public_key are required")
		return
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid OpenSSH public key: "+err.Error())
		return
	}
	fp := ssh.FingerprintSHA256(pub)
	id, _ := crypto.RandomHex(8)
	actorName := "system"
	if actor != nil {
		actorName = actor.Username
	}
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO automation_ssh_keys (id, name, public_key, fingerprint, created_by)
		VALUES (?, ?, ?, ?, ?)
	`, id, req.Name, req.PublicKey, fp, actorName)
	if err != nil {
		writeError(w, http.StatusConflict, "save SSH key failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "automation.ssh_key.create", "ssh_key", req.Name, "success", map[string]any{"fingerprint": fp})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "fingerprint": fp})
}

func (s *Server) handleDeleteAutomationSSHKey(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM automation_ssh_keys WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "automation.ssh_key.delete", "ssh_key", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

var validPOSIXUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func (s *Server) handleDeployAutomationSSHKey(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	keyID := r.PathValue("id")

	var keyName, pubKey string
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, public_key FROM automation_ssh_keys WHERE id = ?`, keyID).Scan(&keyName, &pubKey); err != nil {
		writeError(w, http.StatusNotFound, "SSH key not found")
		return
	}
	var req struct {
		Targets    []batchTarget `json:"targets"`
		TargetUser string        `json:"target_user"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(req.Targets) == 0 {
		writeError(w, http.StatusBadRequest, "at least one target instance is required")
		return
	}
	targetUser := strings.TrimSpace(req.TargetUser)
	if targetUser == "" {
		targetUser = "root"
	}
	if !validPOSIXUserRe.MatchString(targetUser) {
		writeError(w, http.StatusBadRequest, "invalid target_user: must match ^[a-z_][a-z0-9_-]{0,31}$")
		return
	}
	sshDir := "/root/.ssh"
	if targetUser != "root" {
		sshDir = "/home/" + targetUser + "/.ssh"
	}
	// Pass sshDir and pubKey strictly as positional arguments ($1, $2) — never interpolate into shell code.
	cmd := []string{
		"/bin/sh", "-c",
		`mkdir -p -- "$1" && chmod 700 -- "$1" && (grep -qxF -- "$2" "$1/authorized_keys" 2>/dev/null || printf '%s\n' "$2" >> "$1/authorized_keys") && chmod 600 -- "$1/authorized_keys"`,
		"_", sshDir, pubKey,
	}

	run := s.runBatchAcrossInstances(r.Context(), actor, "ssh_key_deploy", keyID, keyName, req.Targets, cmd, 30*time.Second)
	s.authSvc.RecordAudit(r.Context(), actor, "automation.ssh_key.deploy", "ssh_key", keyName, run.Status, map[string]any{"targets": run.TargetCount, "succeeded": run.SuccessCount})
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleListAutomationScripts(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, description, interpreter, body, timeout_sec, created_by, updated_at FROM automation_scripts ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []automationScript{}
	for rows.Next() {
		var sc automationScript
		if rows.Scan(&sc.ID, &sc.Name, &sc.Description, &sc.Interpreter, &sc.Body, &sc.TimeoutSec, &sc.CreatedBy, &sc.UpdatedAt) == nil {
			out = append(out, sc)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"scripts": out})
}

func (s *Server) handleCreateAutomationScript(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Interpreter string `json:"interpreter"`
		Body        string `json:"body"`
		TimeoutSec  int    `json:"timeout_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Body = strings.TrimSpace(req.Body)
	if req.Name == "" || req.Body == "" {
		writeError(w, http.StatusBadRequest, "name and body are required")
		return
	}
	if strings.TrimSpace(req.Interpreter) == "" {
		req.Interpreter = "/bin/sh"
	}
	if req.TimeoutSec <= 0 || req.TimeoutSec > 1800 {
		req.TimeoutSec = 120
	}
	id, _ := crypto.RandomHex(8)
	actorName := "system"
	if actor != nil {
		actorName = actor.Username
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO automation_scripts (id, name, description, interpreter, body, timeout_sec, created_by, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, strings.TrimSpace(req.Description), req.Interpreter, req.Body, req.TimeoutSec, actorName, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusConflict, "save script failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "automation.script.create", "script", req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name})
}

func (s *Server) handleDeleteAutomationScript(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM automation_scripts WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "automation.script.delete", "script", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleExecuteAutomationScript(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	scriptID := r.PathValue("id")

	var name, interp, body string
	var timeoutSec int
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, interpreter, body, timeout_sec FROM automation_scripts WHERE id = ?`, scriptID).Scan(&name, &interp, &body, &timeoutSec); err != nil {
		writeError(w, http.StatusNotFound, "script not found")
		return
	}
	var req struct {
		Targets []batchTarget `json:"targets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(req.Targets) == 0 {
		writeError(w, http.StatusBadRequest, "at least one target instance is required")
		return
	}
	if interp == "" {
		interp = "/bin/sh"
	}
	if timeoutSec <= 0 {
		timeoutSec = 120
	}
	cmd := []string{interp, "-c", body}
	run := s.runBatchAcrossInstances(r.Context(), actor, "script_exec", scriptID, name, req.Targets, cmd, time.Duration(timeoutSec)*time.Second)
	s.authSvc.RecordAudit(r.Context(), actor, "automation.script.execute", "script", name, run.Status, map[string]any{"targets": run.TargetCount, "succeeded": run.SuccessCount})
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleListAutomationRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, kind, ref_id, ref_name, target_count, success_count, failure_count, status, results_json, created_by, created_at, finished_at
		FROM automation_runs ORDER BY created_at DESC LIMIT 50
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []automationRunRecord{}
	for rows.Next() {
		var rec automationRunRecord
		var resJSON string
		var fin sql.NullTime
		if rows.Scan(&rec.ID, &rec.Kind, &rec.RefID, &rec.RefName, &rec.TargetCount, &rec.SuccessCount, &rec.FailureCount, &rec.Status, &resJSON, &rec.CreatedBy, &rec.CreatedAt, &fin) == nil {
			_ = json.Unmarshal([]byte(resJSON), &rec.Results)
			if rec.Results == nil {
				rec.Results = []batchTargetResult{}
			}
			if fin.Valid {
				t := fin.Time
				rec.FinishedAt = &t
			}
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (s *Server) runBatchAcrossInstances(ctx context.Context, actor *auth.User, kind, refID, refName string, targets []batchTarget, cmd []string, timeout time.Duration) *automationRunRecord {
	runID, _ := crypto.RandomHex(8)
	now := time.Now().UTC()
	actorName := "system"
	if actor != nil {
		actorName = actor.Username
	}
	results := make([]batchTargetResult, len(targets))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for i, tgt := range targets {
		if tgt.Project == "" {
			tgt.Project = "default"
		}
		wg.Add(1)
		go func(idx int, t batchTarget) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			start := time.Now()
			res := batchTargetResult{
				HostID:       t.HostID,
				Project:      t.Project,
				InstanceName: t.InstanceName,
			}
			tCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			conn, _, err := s.collector.GetConnector(tCtx, t.HostID)
			if err != nil {
				res.ReturnCode = -1
				res.Stderr = err.Error()
				res.DurationMs = time.Since(start).Milliseconds()
				results[idx] = res
				return
			}
			capConn, ok := conn.(commandCapturer)
			if !ok {
				res.ReturnCode = -1
				res.Stderr = "connector does not support command execution"
				res.DurationMs = time.Since(start).Milliseconds()
				results[idx] = res
				return
			}
			out, err := capConn.ExecCommandCapture(tCtx, t.Project, t.InstanceName, cmd)
			res.DurationMs = time.Since(start).Milliseconds()
			if err != nil {
				res.ReturnCode = -1
				res.Stderr = err.Error()
			} else if out != nil {
				res.ReturnCode = out.ReturnCode
				res.Stdout = out.Stdout
				res.Stderr = out.Stderr
				res.Success = out.ReturnCode == 0
			}
			results[idx] = res
		}(i, tgt)
	}
	wg.Wait()

	succ, fail := 0, 0
	for _, r := range results {
		if r.Success {
			succ++
		} else {
			fail++
		}
	}
	status := "succeeded"
	if fail > 0 && succ == 0 {
		status = "failed"
	} else if fail > 0 {
		status = "partial"
	}
	fin := time.Now().UTC()
	resBytes, _ := json.Marshal(results)
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO automation_runs (id, kind, ref_id, ref_name, target_count, success_count, failure_count, status, results_json, created_by, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, runID, kind, refID, refName, len(targets), succ, fail, status, string(resBytes), actorName, now, fin)

	return &automationRunRecord{
		ID:           runID,
		Kind:         kind,
		RefID:        refID,
		RefName:      refName,
		TargetCount:  len(targets),
		SuccessCount: succ,
		FailureCount: fail,
		Status:       status,
		Results:      results,
		CreatedBy:    actorName,
		CreatedAt:    now,
		FinishedAt:   &fin,
	}
}
