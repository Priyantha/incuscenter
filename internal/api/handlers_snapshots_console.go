package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"incuscenter/internal/alerts"
	"incuscenter/internal/auth"
	"incuscenter/internal/compose"
	"incuscenter/internal/incus"
)

// --- Snapshots (SN04, SN07, SN08, SN09) ---

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request) {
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
	snaps, err := conn.ListSnapshots(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func (s *Server) handleCreateSnapshot(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}

	var req struct {
		Name        string `json:"name"`
		Stateful    bool   `json:"stateful"`
		ExpiresDays int    `json:"expires_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var expiresAt *time.Time
	if req.ExpiresDays > 0 {
		t := time.Now().UTC().Add(time.Duration(req.ExpiresDays) * 24 * time.Hour)
		expiresAt = &t
	}
	snapName := strings.TrimSpace(req.Name)
	if snapName == "" {
		snapName = "snap-" + time.Now().UTC().Format("20060102-150405")
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	task, _ := s.tasks.Create(r.Context(), hostID, actor, "snapshot.create", project, "instance", name+"/"+snapName)
	op, err := conn.CreateSnapshot(r.Context(), project, name, snapName, req.Stateful, expiresAt)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "snapshot.create", "snapshot", hostID+"/"+name+"/"+snapName, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil && opID != "" {
		s.tasks.SetOperationID(r.Context(), task.ID, opID)
	}
	if wErr := waitAndVerifyOperation(r.Context(), conn, op); wErr != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "failed", wErr.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "snapshot.create", "snapshot", hostID+"/"+name+"/"+snapName, "failed", map[string]any{"error": wErr.Error()})
		writeError(w, http.StatusBadGateway, wErr.Error())
		return
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.create", "snapshot", hostID+"/"+name+"/"+snapName, "success", map[string]any{"stateful": req.Stateful})
	writeJSON(w, http.StatusCreated, map[string]any{"snapshot": snapName, "task": task})
}

func (s *Server) handleRestoreSnapshot(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	snap := r.PathValue("snap")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}

	var req struct {
		Stateful bool `json:"stateful"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "snapshot.restore", project, "instance", name+"/"+snap)
	op, err := conn.RestoreSnapshot(r.Context(), project, name, snap, req.Stateful)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "snapshot.restore", "snapshot", hostID+"/"+name+"/"+snap, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil && opID != "" {
		s.tasks.SetOperationID(r.Context(), task.ID, opID)
	}
	if wErr := waitAndVerifyOperation(r.Context(), conn, op); wErr != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "failed", wErr.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "snapshot.restore", "snapshot", hostID+"/"+name+"/"+snap, "failed", map[string]any{"error": wErr.Error()})
		writeError(w, http.StatusBadGateway, wErr.Error())
		return
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.restore", "snapshot", hostID+"/"+name+"/"+snap, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

func (s *Server) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	snap := r.PathValue("snap")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "snapshot.delete", project, "instance", name+"/"+snap)
	op, err := conn.DeleteSnapshot(r.Context(), project, name, snap)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	if task != nil && opID != "" {
		s.tasks.SetOperationID(r.Context(), task.ID, opID)
	}
	if wErr := waitAndVerifyOperation(r.Context(), conn, op); wErr != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "failed", wErr.Error())
		}
		s.authSvc.RecordAudit(r.Context(), actor, "snapshot.delete", "snapshot", hostID+"/"+name+"/"+snap, "failed", map[string]any{"error": wErr.Error()})
		writeError(w, http.StatusBadGateway, wErr.Error())
		return
	}
	if task != nil {
		s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
	}
	s.authSvc.RecordAudit(r.Context(), actor, "snapshot.delete", "snapshot", hostID+"/"+name+"/"+snap, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

// --- Interactive WebSocket Terminal Bridge (GS02, BE03, ID07) ---

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin: func(r *http.Request) bool {
		// Auth is enforced via HttpOnly session cookie (SameSite=Lax) before upgrade.
		return true
	},
}

// vgaWSUpgrader negotiates the "binary" subprotocol requested by spice-html5 / spice-client
// while still allowing plain WebSocket upgrades for the Incus VGA control channel.
var vgaWSUpgrader = websocket.Upgrader{
	ReadBufferSize:  65536,
	WriteBufferSize: 65536,
	Subprotocols:    []string{"binary"},
	CheckOrigin: func(r *http.Request) bool {
		return true
	},
}

func (s *Server) handleInstanceExecWS(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	shell := r.URL.Query().Get("shell")
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	clientWS, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientWS.Close()

	s.authSvc.RecordAudit(r.Context(), actor, "instance.console.open", "instance", hostID+"/"+project+"/"+name, "success", map[string]string{"shell": shell})

	httpConn, isLive := conn.(*incus.HTTPConnector)
	if !isLive {
		// Interactive simulated demo shell for local testing.
		s.serveDemoShell(clientWS, name)
		return
	}

	var cmd []string
	switch shell {
	case "/bin/sh":
		cmd = []string{"/bin/sh"}
	case "/bin/bash":
		cmd = []string{"/bin/bash"}
	default:
		cmd = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}
	}

	ioWS, ctrlWS, _, err := httpConn.OpenExecWebSockets(r.Context(), project, name, cmd, cols, rows)
	if err != nil {
		_ = clientWS.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mFailed to open console: "+err.Error()+"\x1b[0m\r\n"))
		return
	}
	defer ioWS.Close()
	if ctrlWS != nil {
		defer ctrlWS.Close()
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// Incus -> Browser
	go func() {
		defer wg.Done()
		for {
			mt, msg, err := ioWS.ReadMessage()
			if err != nil {
				_ = clientWS.Close()
				return
			}
			if mt == websocket.BinaryMessage || mt == websocket.TextMessage {
				if err := clientWS.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			}
		}
	}()

	// Browser -> Incus (supports JSON resize control frames {"type":"resize","cols":120,"rows":35})
	go func() {
		defer wg.Done()
		for {
			_, msg, err := clientWS.ReadMessage()
			if err != nil {
				_ = ioWS.Close()
				return
			}
			if len(msg) > 0 && msg[0] == '{' {
				var ctrl struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(msg, &ctrl) == nil && ctrl.Type == "resize" && ctrlWS != nil {
					resizePayload, _ := json.Marshal(map[string]any{
						"command": "window-resize",
						"args": map[string]string{
							"width":  strconv.Itoa(ctrl.Cols),
							"height": strconv.Itoa(ctrl.Rows),
						},
					})
					_ = ctrlWS.WriteMessage(websocket.TextMessage, resizePayload)
					continue
				}
			}
			if err := ioWS.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				return
			}
		}
	}()

	wg.Wait()
}

func (s *Server) serveDemoShell(ws *websocket.Conn, instanceName string) {
	prompt := fmt.Sprintf("root@%s:~# ", instanceName)
	_ = ws.WriteMessage(websocket.TextMessage, []byte(fmt.Sprintf("Connected to simulated Incus console (%s). Type 'help' or 'exit'.\r\n%s", instanceName, prompt)))
	var line strings.Builder
	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			return
		}
		if len(msg) > 0 && msg[0] == '{' && strings.Contains(string(msg), `"resize"`) {
			continue
		}
		for _, ch := range string(msg) {
			if ch == '\r' || ch == '\n' {
				cmd := strings.TrimSpace(line.String())
				line.Reset()
				_ = ws.WriteMessage(websocket.TextMessage, []byte("\r\n"))
				switch cmd {
				case "":
				case "exit":
					_ = ws.WriteMessage(websocket.TextMessage, []byte("logout\r\n"))
					return
				case "help":
					_ = ws.WriteMessage(websocket.TextMessage, []byte("Demo commands: hostname, uptime, uname -a, exit\r\n"))
				case "hostname":
					_ = ws.WriteMessage(websocket.TextMessage, []byte(instanceName+"\r\n"))
				case "uptime":
					_ = ws.WriteMessage(websocket.TextMessage, []byte(" 15:15:00 up 14 days, 3:21, 1 user, load average: 0.24, 0.19, 0.15\r\n"))
				case "uname -a":
					_ = ws.WriteMessage(websocket.TextMessage, []byte("Linux "+instanceName+" 6.14.0-22-generic #22-Ubuntu SMP x86_64 GNU/Linux\r\n"))
				default:
					_ = ws.WriteMessage(websocket.TextMessage, []byte("demo-sh: "+cmd+": simulated shell\r\n"))
				}
				_ = ws.WriteMessage(websocket.TextMessage, []byte(prompt))
			} else if ch == 127 || ch == '\b' {
				if line.Len() > 0 {
					cur := line.String()
					line.Reset()
					line.WriteString(cur[:len(cur)-1])
					_ = ws.WriteMessage(websocket.TextMessage, []byte("\b \b"))
				}
			} else {
				line.WriteRune(ch)
				_ = ws.WriteMessage(websocket.TextMessage, []byte(string(ch)))
			}
		}
	}
}

// --- Alerts & Rules (AL04, AL05, AL06) ---

func (s *Server) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.alertEval.ListRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleCreateAlertRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var rule alerts.Rule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(rule.Name) == "" || strings.TrimSpace(rule.Metric) == "" {
		writeError(w, http.StatusBadRequest, "name and metric are required")
		return
	}
	rule.Enabled = true
	created, err := s.alertEval.CreateRule(r.Context(), rule)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "alert.rule.create", "alert_rule", created.ID, "success", map[string]any{"name": created.Name, "metric": created.Metric})
	writeJSON(w, http.StatusCreated, map[string]any{"rule": created})
}

func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.alertEval.DeleteRule(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "alert.rule.delete", "alert_rule", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListAlertEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.alertEval.ListEvents(r.Context(), 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleAckAlertEvent(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.alertEval.Acknowledge(r.Context(), id, actor.Username); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "alert.ack", "alert_event", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "acknowledged"})
}

// --- Compose Stack Execution (CP07, CP08) ---

func (s *Server) handleExecuteComposePlan(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	planID := r.PathValue("id")

	var req struct {
		HostID  string `json:"host_id"`
		Project string `json:"project"`
		Network string `json:"network"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	var rawYAML, planHost, planProject, planName string
	err := s.db.QueryRowContext(r.Context(), `SELECT name, host_id, project, raw_yaml FROM compose_plans WHERE id = ?`, planID).
		Scan(&planName, &planHost, &planProject, &rawYAML)
	if err != nil {
		writeError(w, http.StatusNotFound, "compose plan not found")
		return
	}

	hostID := req.HostID
	if hostID == "" {
		hostID = planHost
	}
	project := req.Project
	if project == "" {
		project = planProject
	}
	network := req.Network
	if network == "" {
		network = "incusbr0"
	}

	steps, err := compose.BuildExecutionPlan(rawYAML, project, network)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	type stepOutcome struct {
		Order   int    `json:"order"`
		Service string `json:"service"`
		Status  string `json:"status"`
		Error   string `json:"error,omitempty"`
	}
	outcomes := make([]stepOutcome, 0, len(steps))

	for _, st := range steps {
		task, _ := s.tasks.Create(r.Context(), hostID, actor, "compose.deploy", project, "instance", st.Service)
		op, err := conn.CreateOCIInstance(r.Context(), st.Spec)
		if err != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
			}
			outcomes = append(outcomes, stepOutcome{Order: st.Order, Service: st.Service, Status: "failed", Error: err.Error()})
			s.authSvc.RecordAudit(r.Context(), actor, "compose.execute", "compose_plan", planID, "failed", map[string]any{"failed_service": st.Service, "error": err.Error()})
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":    fmt.Sprintf("execution halted at service %s: %v", st.Service, err),
				"outcomes": outcomes,
			})
			return
		}
		opID := ""
		if op != nil {
			opID = op.ID
		}
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, opID, "succeeded", "")
		}
		outcomes = append(outcomes, stepOutcome{Order: st.Order, Service: st.Service, Status: "succeeded"})
	}

	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "compose.execute", "compose_plan", planID, "success", map[string]any{"plan": planName, "services": len(steps)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "succeeded", "outcomes": outcomes})
}
