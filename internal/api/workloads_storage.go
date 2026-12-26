package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// Popular remote LinuxContainers Simplestreams images for quick VM & LXC provisioning.
var defaultRemoteImages = []map[string]string{
	{"alias": "debian/12/cloud", "label": "Debian 12 (Bookworm · Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
	{"alias": "debian/13/cloud", "label": "Debian 13 (Trixie · Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
	{"alias": "ubuntu/24.04/cloud", "label": "Ubuntu 24.04 LTS (Noble · Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
	{"alias": "alpine/3.21/cloud", "label": "Alpine Linux 3.21 (Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
	{"alias": "rockylinux/9/cloud", "label": "Rocky Linux 9 (Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
	{"alias": "fedora/41/cloud", "label": "Fedora 41 (Cloud)", "server": "https://images.linuxcontainers.org", "supports": "both"},
}

func (s *Server) handleListImages(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	project := r.URL.Query().Get("project")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	imgs, err := conn.ListImages(r.Context(), project)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"images":         imgs,
		"remote_presets": defaultRemoteImages,
	})
}

func (s *Server) handleDeleteImage(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	fp := r.PathValue("fingerprint")
	project := r.URL.Query().Get("project")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	op, err := conn.DeleteImage(r.Context(), project, fp)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		_, _ = conn.WaitOperation(r.Context(), op.ID)
	}
	s.authSvc.RecordAudit(r.Context(), actor, "image.delete", "image", hostID+"/"+fp, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleCreateInstance(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var spec incus.InstanceCreateSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	spec.Name = strings.TrimSpace(spec.Name)
	if spec.Name == "" {
		writeError(w, http.StatusBadRequest, "instance name is required")
		return
	}
	if spec.Project == "" {
		spec.Project = "default"
	}
	if !s.authSvc.HasObjectRole(r.Context(), actor, hostID, spec.Project, auth.RoleOperator) {
		writeError(w, http.StatusForbidden, "insufficient permissions for this host/project (operator role or scoped grant required)")
		return
	}
	if spec.SourceType == "remote" && strings.TrimSpace(spec.RemoteAlias) == "" {
		writeError(w, http.StatusBadRequest, "remote image alias is required")
		return
	}
	if spec.SourceType == "local" && strings.TrimSpace(spec.ImageFingerprint) == "" {
		writeError(w, http.StatusBadRequest, "local image fingerprint is required")
		return
	}

	// Enforce unified affinity & placement policies before provisioning.
	if snaps, sErr := s.collector.GetAllSnapshots(r.Context()); sErr == nil {
		if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, hostID, spec.Name, spec.Project); !allowed {
			writeError(w, http.StatusConflict, reason)
			return
		}
	}
	// Enforce N+1 HA Admission Control reserve when enforce_on_create is enabled.
	addCPU, _ := strconv.Atoi(strings.TrimSpace(spec.CPULimit))
	addRAM := parseMemMB(spec.MemoryLimit)
	if okAdm, admReason := s.checkAdmissionForNewWorkload(r.Context(), hostID, addCPU, addRAM); !okAdm {
		writeError(w, http.StatusConflict, admReason)
		return
	}
	// Enforce Storage Policy Based Management (SPBM) when a storage_policy_id is attached.
	if okSPBM, spbmReason := s.checkStoragePolicyForCreate(r.Context(), hostID, spec.Project, spec.Name, spec.Pool, spec.StoragePolicyID); !okSPBM {
		writeError(w, http.StatusConflict, spbmReason)
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	task, err := s.tasks.Create(r.Context(), hostID, actor, "instance.create", spec.Project, "instance", spec.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.tasks.UpdateProgress(r.Context(), task.ID, 15, fmt.Sprintf("Creating %s %s", spec.Type, spec.Name))

	op, err := conn.CreateInstance(r.Context(), spec)
	if err != nil {
		s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		s.authSvc.RecordAudit(r.Context(), actor, "instance.create", "instance", hostID+"/"+spec.Name, "failed", map[string]any{"error": err.Error()})
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	opID := ""
	if op != nil {
		opID = op.ID
		if opID != "" {
			s.tasks.SetOperationID(r.Context(), task.ID, opID)
		}
	}

	go func(tID, oID, hID string, sp incus.InstanceCreateSpec, u *auth.User) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		if oID != "" {
			s.tasks.UpdateProgress(ctx, tID, 45, "Downloading image & provisioning root disk...")
			if wErr := waitAndVerifyOperation(ctx, conn, &incus.Operation{ID: oID}); wErr != nil {
				s.tasks.Complete(ctx, tID, oID, "failed", wErr.Error())
				s.authSvc.RecordAudit(ctx, u, "instance.create", "instance", hID+"/"+sp.Name, "failed", map[string]any{"error": wErr.Error()})
				return
			}
		}
		s.tasks.UpdateProgress(ctx, tID, 95, "Refreshing host inventory")
		s.collector.PollHost(ctx, hID)
		s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Provisioned %s %s", sp.Type, sp.Name))
		s.tasks.Complete(ctx, tID, oID, "succeeded", "")
		s.authSvc.RecordAudit(ctx, u, "instance.create", "instance", hID+"/"+sp.Name, "success", map[string]any{
			"type":        sp.Type,
			"source_type": sp.SourceType,
			"alias":       sp.RemoteAlias,
			"pool":        sp.Pool,
		})
	}(task.ID, opID, hostID, spec, actor)

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "operation": op})
}

func (s *Server) handleCreateStorageVolume(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	var req struct {
		Name        string `json:"name"`
		ContentType string `json:"content_type"` // filesystem or block
		Size        string `json:"size"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "volume name is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateStorageVolume(r.Context(), pool, req.Name, req.ContentType, req.Size, req.Description); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "volume.create", "volume", hostID+"/"+pool+"/"+req.Name, "success", map[string]any{
		"content_type": req.ContentType,
		"size":         req.Size,
	})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteStorageVolume(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	volType := r.PathValue("type")
	name := r.PathValue("name")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteStorageVolume(r.Context(), pool, volType, name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "volume.delete", "volume", hostID+"/"+pool+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleGetConsoleLog(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	logText, err := conn.GetConsoleLog(r.Context(), project, name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"log": logText})
}

// handleInstanceSerialConsoleWS proxies the native Incus serial/text console (/1.0/instances/{name}/console?type=console)
// to xterm.js over WebSocket (GS02).
func (s *Server) handleInstanceSerialConsoleWS(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	consoleType := r.URL.Query().Get("type")
	if consoleType != "vga" {
		consoleType = "console"
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	httpConn, ok := conn.(*incus.HTTPConnector)
	if !ok {
		writeError(w, http.StatusBadRequest, "serial/vga console requires a live SSH/mTLS Incus host")
		return
	}

	clientWS, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientWS.Close()

	ioWS, ctrlWS, opID, err := httpConn.OpenConsoleWebSockets(r.Context(), project, name, consoleType, 100, 30)
	if err != nil {
		_ = clientWS.WriteMessage(websocket.TextMessage, []byte("\r\n\x1b[31mConsole connection failed: "+err.Error()+"\x1b[0m\r\n"))
		return
	}
	defer ioWS.Close()
	if ctrlWS != nil {
		defer ctrlWS.Close()
	}

	s.authSvc.RecordAudit(r.Context(), actor, "instance.console."+consoleType, "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"operation_id": opID})

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			mt, data, rErr := ioWS.ReadMessage()
			if rErr != nil {
				_ = clientWS.Close()
				return
			}
			if mt == websocket.BinaryMessage || mt == websocket.TextMessage {
				if wErr := clientWS.WriteMessage(websocket.TextMessage, data); wErr != nil {
					return
				}
			}
		}
	}()

	for {
		mt, data, rErr := clientWS.ReadMessage()
		if rErr != nil {
			break
		}
		if consoleType == "console" && mt == websocket.TextMessage && strings.HasPrefix(string(data), `{"type":"resize"`) && ctrlWS != nil {
			var sz struct {
				Cols int `json:"cols"`
				Rows int `json:"rows"`
			}
			if json.Unmarshal(data, &sz) == nil && sz.Cols > 0 && sz.Rows > 0 {
				ctrlMsg, _ := json.Marshal(map[string]any{
					"command": "window-resize",
					"args": map[string]string{
						"width":  fmt.Sprintf("%d", sz.Cols),
						"height": fmt.Sprintf("%d", sz.Rows),
					},
				})
				_ = ctrlWS.WriteMessage(websocket.TextMessage, ctrlMsg)
				continue
			}
		}
		if wErr := ioWS.WriteMessage(websocket.BinaryMessage, data); wErr != nil {
			break
		}
	}
	<-done
}

// handleCreateVGASession allocates a single Incus SPICE/VGA console operation and returns its op+secret
// so the browser SPICE HTML5 client can open multiple channels (Main, Display, Inputs, Cursor) (GS03).
func (s *Server) handleCreateVGASession(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	opID, secretIO, secretCtrl, err := hc.CreateConsoleOperation(r.Context(), project, name, "vga", 1280, 800)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.console.vga", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{"operation_id": opID})
	writeJSON(w, http.StatusOK, map[string]string{
		"operation_id":   opID,
		"secret_io":      secretIO,
		"secret_control": secretCtrl,
	})
}

// handleVGAChannelWS proxies a single binary SPICE WebSocket channel to an active Incus VGA operation (GS03).
func (s *Server) handleVGAChannelWS(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	opID := strings.TrimSpace(r.URL.Query().Get("op"))
	secret := strings.TrimSpace(r.URL.Query().Get("secret"))
	if opID == "" || secret == "" {
		writeError(w, http.StatusBadRequest, "op and secret query parameters are required")
		return
	}
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}
	clientWS, err := vgaWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer clientWS.Close()

	incusWS, err := hc.DialOperationWebSocket(r.Context(), opID, secret)
	if err != nil {
		_ = clientWS.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "upstream VGA socket failed"),
			time.Now().Add(2*time.Second),
		)
		return
	}
	defer incusWS.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			mt, data, rErr := incusWS.ReadMessage()
			if rErr != nil {
				_ = clientWS.Close()
				return
			}
			if mt == websocket.BinaryMessage || mt == websocket.TextMessage {
				if wErr := clientWS.WriteMessage(mt, data); wErr != nil {
					return
				}
			}
		}
	}()
	for {
		mt, data, rErr := clientWS.ReadMessage()
		if rErr != nil {
			break
		}
		if mt == websocket.BinaryMessage || mt == websocket.TextMessage {
			if wErr := incusWS.WriteMessage(mt, data); wErr != nil {
				break
			}
		}
	}
	_ = incusWS.Close()
	<-done
}

// handleExportInstanceBackup creates an Incus tarball backup, streams it to the browser, and deletes the temporary backup (BK01).
func (s *Server) handleExportInstanceBackup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	instanceOnly := r.URL.Query().Get("instance_only") == "true"

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	backupName := fmt.Sprintf("incuscenter-export-%d", time.Now().UTC().Unix())
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "instance.backup.export", project, "instance", name)
	if task != nil {
		s.tasks.UpdateProgress(r.Context(), task.ID, 20, "Creating compressed Incus backup archive...")
	}

	op, err := conn.CreateInstanceBackup(r.Context(), project, name, backupName, instanceOnly, false)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, err := conn.WaitOperation(r.Context(), op.ID); err != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, op.ID, "failed", err.Error())
			}
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = conn.DeleteInstanceBackup(ctx, project, name, backupName)
	}()

	if task != nil {
		s.tasks.UpdateProgress(r.Context(), task.ID, 65, "Streaming backup archive to browser...")
	}
	rc, err := conn.DownloadInstanceBackup(r.Context(), project, name, backupName)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer rc.Close()

	filename := fmt.Sprintf("%s-%s.tar.gz", name, time.Now().UTC().Format("20060102-1504"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	n, copyErr := io.Copy(w, rc)
	if copyErr != nil {
		if task != nil {
			s.tasks.Complete(context.Background(), task.ID, "", "failed", copyErr.Error())
		}
		return
	}
	if task != nil {
		s.tasks.UpdateProgress(context.Background(), task.ID, 100, fmt.Sprintf("Exported %d MiB (%s)", n>>20, filename))
		s.tasks.Complete(context.Background(), task.ID, "", "succeeded", "")
	}
	s.authSvc.RecordAudit(context.Background(), actor, "instance.backup.export", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{
		"bytes":         n,
		"instance_only": instanceOnly,
	})
}
