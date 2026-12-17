package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// --- Storage Pools & Volume Resize (ST02, ST05) ---

func (s *Server) handleCreateStoragePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Name        string            `json:"name"`
		Driver      string            `json:"driver"`
		Description string            `json:"description"`
		Config      map[string]string `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Driver = strings.TrimSpace(req.Driver)
	if req.Name == "" || req.Driver == "" {
		writeError(w, http.StatusBadRequest, "name and driver are required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateStoragePool(r.Context(), req.Name, req.Driver, req.Description, req.Config); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "storage_pool.create", "storage_pool", hostID+"/"+req.Name, "success", map[string]any{"driver": req.Driver})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteStoragePool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteStoragePool(r.Context(), pool); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "storage_pool.delete", "storage_pool", hostID+"/"+pool, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleResizeStorageVolume(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	pool := r.PathValue("pool")
	volType := r.PathValue("type")
	name := r.PathValue("name")
	var req struct {
		Size string `json:"size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.ResizeStorageVolume(r.Context(), pool, volType, name, req.Size); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "volume.resize", "volume", hostID+"/"+pool+"/"+name, "success", map[string]any{"size": req.Size})
	writeJSON(w, http.StatusOK, map[string]string{"status": "resized"})
}

// --- Networks, Leases (IPAM), Forwards (NAT) & ACLs (NW01-NW10, SD01-SD08) ---

func (s *Server) handleCreateNetwork(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Name        string            `json:"name"`
		Type        string            `json:"type"`
		Description string            `json:"description"`
		Config      map[string]string `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "network name is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateNetwork(r.Context(), req.Name, req.Type, req.Description, req.Config); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "network.create", "network", hostID+"/"+req.Name, "success", map[string]any{"type": req.Type})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteNetwork(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteNetwork(r.Context(), name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "network.delete", "network", hostID+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListNetworkLeases(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	leases, err := conn.ListNetworkLeases(r.Context(), name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"leases": leases})
}

func (s *Server) handleListNetworkForwards(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	fwds, err := conn.ListNetworkForwards(r.Context(), name)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"forwards": fwds})
}

func (s *Server) handleCreateNetworkForward(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	var fwd incus.NetworkForward
	if err := json.NewDecoder(r.Body).Decode(&fwd); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(fwd.ListenAddress) == "" {
		writeError(w, http.StatusBadRequest, "listen_address is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateNetworkForward(r.Context(), name, fwd); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.forward.create", "network", hostID+"/"+name, "success", map[string]any{"listen_address": fwd.ListenAddress})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteNetworkForward(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	listen := r.PathValue("listen")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteNetworkForward(r.Context(), name, listen); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network.forward.delete", "network", hostID+"/"+name, "success", map[string]any{"listen_address": listen})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListNetworkACLs(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	acls, err := conn.ListNetworkACLs(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"acls": acls})
}

func (s *Server) handleCreateNetworkACL(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var acl incus.NetworkACL
	if err := json.NewDecoder(r.Body).Decode(&acl); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(acl.Name) == "" {
		writeError(w, http.StatusBadRequest, "ACL name is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateNetworkACL(r.Context(), acl); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network_acl.create", "network_acl", hostID+"/"+acl.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleDeleteNetworkACL(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteNetworkACL(r.Context(), name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "network_acl.delete", "network_acl", hostID+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Cluster Join Token & Maintenance Mode (CL01, CL07, CL08) ---

func (s *Server) handleCreateClusterJoinToken(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		MemberName string `json:"member_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.MemberName = strings.TrimSpace(req.MemberName)
	if req.MemberName == "" {
		writeError(w, http.StatusBadRequest, "member_name is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	token, err := conn.CreateClusterJoinToken(r.Context(), req.MemberName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// Never log the one-time token itself in the audit trail (CL01).
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.join_token.create", "cluster_member", hostID+"/"+req.MemberName, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"token": token, "member_name": req.MemberName})
}

func (s *Server) handleClusterMemberState(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	member := r.PathValue("member")
	var req struct {
		Action string `json:"action"` // "evacuate" or "restore"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Action != "evacuate" && req.Action != "restore" {
		writeError(w, http.StatusBadRequest, "action must be 'evacuate' or 'restore'")
		return
	}
	if req.Action == "evacuate" {
		if ok, reason := s.checkAdmissionForEvacuation(r.Context(), hostID, member); !ok {
			writeError(w, http.StatusConflict, reason)
			return
		}
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "cluster."+req.Action, "default", "cluster_member", member)
	op, err := conn.SetClusterMemberState(r.Context(), member, req.Action)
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
	go func(tID, oID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		if oID != "" {
			if _, wErr := conn.WaitOperation(ctx, oID); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, oID, "failed", wErr.Error())
				}
				return
			}
		}
		s.collector.PollHost(ctx, hostID)
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Cluster member %s %sd", member, req.Action))
			s.tasks.Complete(ctx, tID, oID, "succeeded", "")
		}
		s.authSvc.RecordAudit(ctx, actor, "cluster."+req.Action, "cluster_member", hostID+"/"+member, "success", nil)
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), opID)
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}
