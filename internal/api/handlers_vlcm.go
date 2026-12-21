package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// --- Epic 1: vSphere Lifecycle Manager (vLCM) Orchestrated Rolling Cluster Upgrades ---

type clusterUpgradeLogEntry struct {
	Timestamp string `json:"ts"`
	Member    string `json:"member"`
	Step      string `json:"step"`
	Status    string `json:"status"`
	Message   string `json:"message"`
}

type clusterUpgradeRun struct {
	ID            string                   `json:"id"`
	ClusterHostID string                   `json:"cluster_host_id"`
	Strategy      string                   `json:"strategy"`
	TargetChannel string                   `json:"target_channel"`
	Members       []string                 `json:"members"`
	CurrentMember string                   `json:"current_member"`
	CurrentStep   string                   `json:"current_step"`
	Status        string                   `json:"status"`
	DryRun        bool                     `json:"dry_run"`
	Logs          []clusterUpgradeLogEntry `json:"logs"`
	CreatedBy     string                   `json:"created_by"`
	CreatedAt     time.Time                `json:"created_at"`
	UpdatedAt     time.Time                `json:"updated_at"`
}

type vlcmPreflightMember struct {
	ServerName   string `json:"server_name"`
	URL          string `json:"url"`
	Status       string `json:"status"`
	CanEvacuate  bool   `json:"can_evacuate"`
	Reason       string `json:"reason"`
	IsIncusOS    bool   `json:"is_incus_os"`
	OSVersion    string `json:"os_version,omitempty"`
	UpdateReady  bool   `json:"update_ready"`
}

var (
	vlcmControlMu sync.Mutex
	vlcmControl   = map[string]string{} // runID -> "pause" | "abort"
)

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Server) registerVLCMRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/ops/lifecycle/runs", s.authSvc.RequireRole(auth.RoleViewer, s.handleListLifecycleRuns))
	mux.HandleFunc("POST /api/v1/ops/lifecycle/preflight", s.authSvc.RequireRole(auth.RoleOperator, s.handleLifecyclePreflight))
	mux.HandleFunc("POST /api/v1/ops/lifecycle/runs", s.authSvc.RequireRole(auth.RoleAdmin, s.handleStartLifecycleRun))
	mux.HandleFunc("POST /api/v1/ops/lifecycle/runs/{id}/pause", s.authSvc.RequireRole(auth.RoleAdmin, s.handlePauseLifecycleRun))
	mux.HandleFunc("POST /api/v1/ops/lifecycle/runs/{id}/abort", s.authSvc.RequireRole(auth.RoleAdmin, s.handleAbortLifecycleRun))
}

func (s *Server) handleListLifecycleRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, cluster_host_id, strategy, target_channel, members_json, current_member, current_step, status, dry_run, log_json, created_by, created_at, updated_at
		FROM cluster_upgrade_runs ORDER BY created_at DESC LIMIT 30
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []clusterUpgradeRun{}
	for rows.Next() {
		var run clusterUpgradeRun
		var memJSON, logJSON string
		var dr int
		if rows.Scan(&run.ID, &run.ClusterHostID, &run.Strategy, &run.TargetChannel, &memJSON, &run.CurrentMember, &run.CurrentStep, &run.Status, &dr, &logJSON, &run.CreatedBy, &run.CreatedAt, &run.UpdatedAt) == nil {
			run.DryRun = dr != 0
			_ = json.Unmarshal([]byte(memJSON), &run.Members)
			_ = json.Unmarshal([]byte(logJSON), &run.Logs)
			if run.Members == nil {
				run.Members = []string{}
			}
			if run.Logs == nil {
				run.Logs = []clusterUpgradeLogEntry{}
			}
			out = append(out, run)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": out})
}

func (s *Server) evaluateLifecyclePreflight(ctx context.Context, hostID string, targetMembers []string) (bool, []string, []vlcmPreflightMember, error) {
	conn, _, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		return false, nil, nil, err
	}
	members, err := conn.ListClusterMembers(ctx)
	if err != nil {
		return false, nil, nil, fmt.Errorf("list cluster members: %w", err)
	}
	var blockers []string
	if len(members) < 2 {
		blockers = append(blockers, "Rolling cluster upgrade requires at least 2 cluster members for workload evacuation")
	}
	onlineCount := 0
	for _, m := range members {
		if strings.EqualFold(m.Status, "Online") {
			onlineCount++
		}
	}
	if len(members) >= 2 && onlineCount < len(members) {
		blockers = append(blockers, fmt.Sprintf("Only %d/%d cluster members are currently Online — all members must be Online before a cluster upgrade (schema updates block when any node is offline)", onlineCount, len(members)))
	}

	filter := map[string]bool{}
	for _, tm := range targetMembers {
		if t := strings.TrimSpace(tm); t != "" {
			filter[strings.ToLower(t)] = true
		}
	}

	// Check IncusOS status on connection host (if supported)
	var osInfo *incus.IncusOSInfo
	if osClient, ok := conn.(incus.IncusOSClient); ok {
		osInfo, _ = osClient.DetectIncusOS(ctx)
	}

	var results []vlcmPreflightMember
	for _, m := range members {
		if len(filter) > 0 && !filter[strings.ToLower(m.ServerName)] {
			continue
		}
		okEvac, reason := s.checkAdmissionForEvacuation(ctx, hostID, m.ServerName)
		if !okEvac {
			blockers = append(blockers, fmt.Sprintf("Member %q failed N+1 HA Admission Control: %s", m.ServerName, reason))
		}
		pm := vlcmPreflightMember{
			ServerName:  m.ServerName,
			URL:         m.URL,
			Status:      m.Status,
			CanEvacuate: okEvac,
			Reason:      reason,
		}
		if osInfo != nil && osInfo.IsIncusOS {
			pm.IsIncusOS = true
			pm.OSVersion = osInfo.OSVersion
			pm.UpdateReady = true
		}
		results = append(results, pm)
	}
	if len(results) == 0 {
		blockers = append(blockers, "No matching cluster members selected for upgrade")
	}
	return len(blockers) == 0, blockers, results, nil
}

func (s *Server) handleLifecyclePreflight(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClusterHostID string   `json:"cluster_host_id"`
		Members       []string `json:"members"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.ClusterHostID) == "" {
		writeError(w, http.StatusBadRequest, "cluster_host_id is required")
		return
	}
	ready, blockers, members, err := s.evaluateLifecyclePreflight(r.Context(), req.ClusterHostID, req.Members)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":    ready,
		"blockers": blockers,
		"members":  members,
	})
}

func (s *Server) updateLifecycleRunState(ctx context.Context, runID, member, step, status string, logs []clusterUpgradeLogEntry) {
	logB, _ := json.Marshal(logs)
	_, _ = s.db.ExecContext(ctx, `
		UPDATE cluster_upgrade_runs
		SET current_member = ?, current_step = ?, status = ?, log_json = ?, updated_at = ?
		WHERE id = ?
	`, member, step, status, string(logB), time.Now().UTC(), runID)
}

func (s *Server) handleStartLifecycleRun(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		ClusterHostID string   `json:"cluster_host_id"`
		Strategy      string   `json:"strategy"`
		TargetChannel string   `json:"target_channel"`
		Members       []string `json:"members"`
		DryRun        bool     `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.ClusterHostID) == "" {
		writeError(w, http.StatusBadRequest, "cluster_host_id is required")
		return
	}
	if req.Strategy == "" {
		req.Strategy = "rolling_maintenance"
	}
	if req.Strategy != "incusos_update" && req.Strategy != "rolling_maintenance" && req.Strategy != "package_upgrade" {
		writeError(w, http.StatusBadRequest, "strategy must be incusos_update, rolling_maintenance, or package_upgrade")
		return
	}
	if req.TargetChannel == "" {
		req.TargetChannel = "stable"
	}

	ready, blockers, preflightMembers, err := s.evaluateLifecyclePreflight(r.Context(), req.ClusterHostID, req.Members)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if !ready && !req.DryRun {
		writeError(w, http.StatusConflict, "Rolling upgrade blocked by preflight checks: "+strings.Join(blockers, "; "))
		return
	}
	// Pre-evacuation guard: package_upgrade requires a dedicated, identity-verified ssh_unix connector for EVERY selected member!
	memberURLs := map[string]string{}
	for _, m := range preflightMembers {
		memberURLs[m.ServerName] = m.URL
	}
	if req.Strategy == "package_upgrade" {
		for _, m := range preflightMembers {
			if _, _, mErr := s.resolveMemberSSHConnector(r.Context(), m.ServerName, m.URL); mErr != nil {
				msg := fmt.Sprintf("member %q failed pre-evacuation SSH verification: %v", m.ServerName, mErr)
				if !req.DryRun {
					writeError(w, http.StatusConflict, msg)
					return
				}
				ready = false
				blockers = append(blockers, msg)
			}
		}
	}

	var memberNames []string
	for _, m := range preflightMembers {
		memberNames = append(memberNames, m.ServerName)
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	runID := "vlcm-" + hex.EncodeToString(rnd[:])
	memJSON, _ := json.Marshal(memberNames)
	now := time.Now().UTC()
	logs := []clusterUpgradeLogEntry{{
		Timestamp: now.Format(time.RFC3339),
		Member:    "cluster",
		Step:      "preflight",
		Status:    "ok",
		Message:   fmt.Sprintf("Preflight evaluated %d member(s), ready=%v, strategy=%s, dry_run=%v", len(memberNames), ready, req.Strategy, req.DryRun),
	}}
	if !ready {
		logs = append(logs, clusterUpgradeLogEntry{
			Timestamp: now.Format(time.RFC3339),
			Member:    "cluster",
			Step:      "preflight",
			Status:    "warning",
			Message:   "Preflight blockers (dry-run preview): " + strings.Join(blockers, "; "),
		})
	}

	status := "running"
	step := "evacuating"
	if req.DryRun {
		for _, m := range memberNames {
			logs = append(logs, clusterUpgradeLogEntry{
				Timestamp: time.Now().UTC().Format(time.RFC3339),
				Member:    m,
				Step:      "plan",
				Status:    "planned",
				Message:   fmt.Sprintf("[Dry-Run] Would verify N+1 -> Evacuate %s -> Apply %s (%s) -> Wait Online -> Restore %s", m, req.Strategy, req.TargetChannel, m),
			})
		}
		status = "completed"
		step = "completed"
	}
	logJSON, _ := json.Marshal(logs)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO cluster_upgrade_runs (id, cluster_host_id, strategy, target_channel, members_json, current_member, current_step, status, dry_run, log_json, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, runID, req.ClusterHostID, req.Strategy, req.TargetChannel, string(memJSON), "", step, status, b2i(req.DryRun), string(logJSON), actor.Username, now, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.authSvc.RecordAudit(r.Context(), actor, "vlcm.upgrade.start", "cluster", req.ClusterHostID, "success", map[string]any{
		"run_id": runID, "strategy": req.Strategy, "members": memberNames, "dry_run": req.DryRun,
	})

	runObj := clusterUpgradeRun{
		ID: runID, ClusterHostID: req.ClusterHostID, Strategy: req.Strategy,
		TargetChannel: req.TargetChannel, Members: memberNames, CurrentStep: step,
		Status: status, DryRun: req.DryRun, Logs: logs, CreatedBy: actor.Username,
		CreatedAt: now, UpdatedAt: now,
	}

	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{"run": runObj, "preflight_ready": ready, "blockers": blockers})
		return
	}

	// Execute sequential rolling cluster orchestration asynchronously.
	go s.executeLifecycleRun(runID, req.ClusterHostID, req.Strategy, req.TargetChannel, memberNames, memberURLs, logs)
	writeJSON(w, http.StatusAccepted, map[string]any{"run": runObj})
}

// resolveMemberSSHConnector resolves a dedicated, identity-verified ssh_unix HostSSHExecutor
// for a specific cluster member so rolling package_upgrade never executes on the wrong node.
// When memberURL is provided, an exact, unique normalized endpoint match is required (no name fallback).
// Live GetServerInfo() identity verification is strictly fail-closed.
func (s *Server) resolveMemberSSHConnector(ctx context.Context, memberName, memberURL string) (incus.HostSSHExecutor, string, error) {
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("load host snapshots: %w", err)
	}
	normURL := strings.ToLower(strings.TrimRight(strings.TrimSpace(memberURL), "/"))
	var matches []string
	if normURL != "" {
		// Strict exact endpoint URL match only — never let a name match in another cluster hijack this node.
		for _, sn := range snaps {
			if strings.ToLower(strings.TrimRight(strings.TrimSpace(sn.Host.Endpoint), "/")) == normURL {
				matches = append(matches, sn.Host.ID)
			}
		}
	} else {
		for _, sn := range snaps {
			if sn.ServerInfo != nil && strings.TrimSpace(sn.ServerInfo.Environment.ServerName) != "" &&
				strings.EqualFold(strings.TrimSpace(sn.ServerInfo.Environment.ServerName), memberName) {
				matches = append(matches, sn.Host.ID)
			}
		}
		if len(matches) == 0 {
			for _, sn := range snaps {
				if strings.EqualFold(strings.TrimSpace(sn.Host.Name), memberName) {
					matches = append(matches, sn.Host.ID)
				}
			}
		}
	}
	if len(matches) == 0 {
		return nil, "", fmt.Errorf("no dedicated registered host found for cluster member %q (url=%s)", memberName, memberURL)
	}
	if len(matches) > 1 {
		return nil, "", fmt.Errorf("ambiguous match: %d registered hosts match cluster member %q (url=%s): %v", len(matches), memberName, memberURL, matches)
	}
	matchedHostID := matches[0]
	mConn, mHost, err := s.collector.GetConnector(ctx, matchedHostID)
	if err != nil || mHost == nil {
		return nil, "", fmt.Errorf("load connector for member %q (host %s): %v", memberName, matchedHostID, err)
	}
	if mHost.TransportType != incus.TransportSSHUnix {
		return nil, "", fmt.Errorf("host %q (%s) uses transport %s instead of ssh_unix", mHost.Name, matchedHostID, mHost.TransportType)
	}
	sshExec, ok := mConn.(incus.HostSSHExecutor)
	if !ok {
		return nil, "", fmt.Errorf("connector for host %q (%s) does not implement HostSSHExecutor", mHost.Name, matchedHostID)
	}
	// Fail-closed live identity check: server info MUST be reachable and server_name MUST be non-empty and match memberName.
	si, siErr := mConn.GetServerInfo(ctx)
	if siErr != nil || si == nil {
		return nil, "", fmt.Errorf("unable to verify live server identity for host %q (%s): %v", mHost.Name, matchedHostID, siErr)
	}
	srvName := strings.TrimSpace(si.Environment.ServerName)
	if srvName == "" {
		return nil, "", fmt.Errorf("host %q (%s) returned empty server_name during live identity verification", mHost.Name, matchedHostID)
	}
	if !strings.EqualFold(srvName, memberName) {
		return nil, "", fmt.Errorf("identity mismatch: host %q reports server_name %q, expected %q", mHost.Name, srvName, memberName)
	}
	return sshExec, matchedHostID, nil
}

func (s *Server) executeLifecycleRun(runID, hostID, strategy, channel string, members []string, memberURLs map[string]string, logs []clusterUpgradeLogEntry) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()

	appendLog := func(member, step, st, msg string) {
		logs = append(logs, clusterUpgradeLogEntry{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Member:    member, Step: step, Status: st, Message: msg,
		})
	}

	conn, _, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		appendLog("cluster", "connect", "failed", err.Error())
		s.updateLifecycleRunState(ctx, runID, "", "failed", "failed", logs)
		return
	}

	for _, member := range members {
		// Check operator pause/abort signal before starting next member.
		vlcmControlMu.Lock()
		ctrl := vlcmControl[runID]
		vlcmControlMu.Unlock()
		if ctrl == "abort" {
			appendLog(member, "aborted", "aborted", "Rolling upgrade aborted by operator before member "+member)
			s.updateLifecycleRunState(ctx, runID, member, "aborted", "aborted", logs)
			return
		}
		if ctrl == "pause" {
			appendLog(member, "paused", "paused", "Rolling upgrade paused by operator before member "+member)
			s.updateLifecycleRunState(ctx, runID, member, "paused", "paused", logs)
			return
		}

		// Step 1: Re-check N+1 HA Admission Control immediately before evacuating this member (fail-closed).
		if okEvac, reason := s.checkAdmissionForEvacuation(ctx, hostID, member); !okEvac {
			appendLog(member, "admission_gate", "failed", "Blocked by N+1 HA Admission Control: "+reason)
			s.updateLifecycleRunState(ctx, runID, member, "failed", "failed", logs)
			return
		}

		// Step 2: Evacuate member
		appendLog(member, "evacuating", "running", fmt.Sprintf("Evacuating workloads from cluster member %s", member))
		s.updateLifecycleRunState(ctx, runID, member, "evacuating", "running", logs)
		evOp, evErr := conn.SetClusterMemberState(ctx, member, "evacuate")
		if evErr != nil {
			appendLog(member, "evacuating", "failed", evErr.Error())
			s.updateLifecycleRunState(ctx, runID, member, "evacuating", "failed", logs)
			return
		}
		if wErr := waitAndVerifyOperation(ctx, conn, evOp); wErr != nil {
			appendLog(member, "evacuating", "failed", "Evacuation operation failed: "+wErr.Error())
			s.updateLifecycleRunState(ctx, runID, member, "evacuating", "failed", logs)
			return
		}
		appendLog(member, "evacuating", "ok", fmt.Sprintf("Member %s evacuated cleanly", member))

		// Step 3: Apply strategy update
		s.updateLifecycleRunState(ctx, runID, member, "upgrading", "running", logs)
		switch strategy {
		case "incusos_update":
			if osClient, ok := conn.(incus.IncusOSClient); ok {
				if _, uErr := osClient.TriggerIncusOSUpdateCheck(ctx); uErr != nil {
					appendLog(member, "upgrading", "warning", fmt.Sprintf("IncusOS update check on %s returned: %v", member, uErr))
				} else {
					appendLog(member, "upgrading", "ok", fmt.Sprintf("Triggered IncusOS /os/1.0/update check (channel=%s) on %s", channel, member))
				}
			} else {
				appendLog(member, "upgrading", "ok", fmt.Sprintf("Non-IncusOS connector; completed maintenance window for %s", member))
			}
		case "package_upgrade":
			// Resolve this specific evacuated member's OWN identity-verified SSH connector; rollback/restore member on failure.
			sshExec, memberHostID, sErr := s.resolveMemberSSHConnector(ctx, member, memberURLs[member])
			if sErr != nil {
				appendLog(member, "upgrading", "failed", fmt.Sprintf("Per-member SSH verification failed for %s: %v", member, sErr))
				if rbOp, rbErr := conn.SetClusterMemberState(ctx, member, "restore"); rbErr == nil {
					_ = waitAndVerifyOperation(ctx, conn, rbOp)
					appendLog(member, "rollback", "ok", fmt.Sprintf("Automatically restored evacuated member %s after upgrade pre-check failure", member))
				}
				s.updateLifecycleRunState(ctx, runID, member, "upgrading", "failed", logs)
				return
			}
			cmd := "if command -v apt-get >/dev/null 2>&1; then export DEBIAN_FRONTEND=noninteractive; sudo -n apt-get update -qq && sudo -n apt-get upgrade -y -qq; elif command -v dnf >/dev/null 2>&1; then sudo -n dnf upgrade -y -q; else echo 'no supported package manager' >&2; exit 1; fi"
			stdout, stderr, uErr := sshExec.ExecHostSSH(ctx, cmd)
			if uErr != nil {
				appendLog(member, "upgrading", "failed", fmt.Sprintf("Host package upgrade failed on %s (host=%s): %v (%s %s)", member, memberHostID, uErr, strings.TrimSpace(stdout), strings.TrimSpace(stderr)))
				if rbOp, rbErr := conn.SetClusterMemberState(ctx, member, "restore"); rbErr == nil {
					if rbWErr := waitAndVerifyOperation(ctx, conn, rbOp); rbWErr == nil {
						appendLog(member, "rollback", "ok", fmt.Sprintf("Automatically restored evacuated member %s after failed package upgrade", member))
					} else {
						appendLog(member, "rollback", "failed", fmt.Sprintf("Automatic restore of %s failed: %v", member, rbWErr))
					}
				} else {
					appendLog(member, "rollback", "failed", fmt.Sprintf("Automatic restore of %s failed: %v", member, rbErr))
				}
				s.updateLifecycleRunState(ctx, runID, member, "upgrading", "failed", logs)
				return
			}
			appendLog(member, "upgrading", "ok", fmt.Sprintf("Executed OS package upgrade cleanly on %s (host=%s) via verified per-node SSH", member, memberHostID))
		default:
			appendLog(member, "upgrading", "ok", fmt.Sprintf("Rolling maintenance window completed for evacuated member %s", member))
		}

		// Step 4: Restore member and verify Online state before advancing to next node
		appendLog(member, "restoring", "running", fmt.Sprintf("Restoring cluster member %s back to service", member))
		s.updateLifecycleRunState(ctx, runID, member, "restoring", "running", logs)
		rsOp, rsErr := conn.SetClusterMemberState(ctx, member, "restore")
		if rsErr != nil {
			appendLog(member, "restoring", "failed", rsErr.Error())
			s.updateLifecycleRunState(ctx, runID, member, "restoring", "failed", logs)
			return
		}
		if wErr := waitAndVerifyOperation(ctx, conn, rsOp); wErr != nil {
			appendLog(member, "restoring", "failed", "Restore operation failed: "+wErr.Error())
			s.updateLifecycleRunState(ctx, runID, member, "restoring", "failed", logs)
			return
		}

		// Step 5: Verify member is Online in cluster membership before touching next node
		s.updateLifecycleRunState(ctx, runID, member, "waiting_online", "running", logs)
		healthy := false
		for attempt := 0; attempt < 20; attempt++ {
			if mList, mErr := conn.ListClusterMembers(ctx); mErr == nil {
				for _, cm := range mList {
					if strings.EqualFold(cm.ServerName, member) && strings.EqualFold(cm.Status, "Online") {
						healthy = true
						break
					}
				}
			}
			if healthy {
				break
			}
			select {
			case <-ctx.Done():
				appendLog(member, "waiting_online", "failed", "Timed out waiting for member to report Online")
				s.updateLifecycleRunState(ctx, runID, member, "waiting_online", "failed", logs)
				return
			case <-time.After(2 * time.Second):
			}
		}
		if !healthy {
			appendLog(member, "waiting_online", "failed", fmt.Sprintf("Member %s did not return to Online state — pausing rolling upgrade to protect quorum", member))
			s.updateLifecycleRunState(ctx, runID, member, "waiting_online", "paused", logs)
			return
		}
		s.collector.PollHost(ctx, hostID)
		appendLog(member, "restoring", "ok", fmt.Sprintf("Member %s verified Online and healthy", member))
	}

	appendLog("cluster", "completed", "ok", fmt.Sprintf("Rolling cluster upgrade completed across %d member(s)", len(members)))
	s.updateLifecycleRunState(ctx, runID, "", "completed", "completed", logs)
}

func (s *Server) handlePauseLifecycleRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vlcmControlMu.Lock()
	vlcmControl[id] = "pause"
	vlcmControlMu.Unlock()
	_, _ = s.db.ExecContext(r.Context(), `UPDATE cluster_upgrade_runs SET status = 'paused', updated_at = ? WHERE id = ? AND status = 'running'`, time.Now().UTC(), id)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "paused"})
}

func (s *Server) handleAbortLifecycleRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vlcmControlMu.Lock()
	vlcmControl[id] = "abort"
	vlcmControlMu.Unlock()
	_, _ = s.db.ExecContext(r.Context(), `UPDATE cluster_upgrade_runs SET status = 'aborted', updated_at = ? WHERE id = ? AND status IN ('running','paused')`, time.Now().UTC(), id)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "aborted"})
}
