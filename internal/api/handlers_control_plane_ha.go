package api

import (
	"context"
	"net/http"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/db"
	"incuscenter/internal/ha"
)

// --- v0.6.0 Epic 2: IncusCenter Control-Plane High Availability (Active/Standby) ---

func (s *Server) registerControlPlaneHARoutes(mux *http.ServeMux) {
	// Unauthenticated load-balancer readiness probe (200 on leader, 503 on standby).
	mux.HandleFunc("GET /api/v1/health/ha", s.handleHealthHA)
	mux.HandleFunc("GET /api/v1/ops/control-plane-ha", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetControlPlaneHA))
	mux.HandleFunc("POST /api/v1/ops/control-plane-ha/step-down", s.authSvc.RequireRole(auth.RoleAdmin, s.handleControlPlaneHAStepDown))
	mux.HandleFunc("POST /api/v1/ops/control-plane-ha/acquire", s.authSvc.RequireRole(auth.RoleAdmin, s.handleControlPlaneHAAcquire))
}

func (s *Server) isControlPlaneLeader() bool {
	if s.haCoord == nil {
		return s.controlSlot.Valid()
	}
	return s.controlSlot.Valid() && s.haCoord.IsLeader()
}

func (s *Server) handleHealthHA(w http.ResponseWriter, r *http.Request) {
	if s.haCoord == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "mode": "standalone"})
		return
	}
	snap := s.haCoord.Status(r.Context())
	if snap.IsLeader {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":      "leader",
			"node_id":     snap.NodeID,
			"lease_epoch": snap.LeaseEpoch,
		})
		return
	}
	leaderID, leaderEP := "", ""
	if snap.Lease != nil && !snap.Lease.Expired {
		leaderID = snap.Lease.HolderID
		leaderEP = snap.Lease.HolderEndpoint
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"status":          "standby",
		"node_id":         snap.NodeID,
		"leader_id":       leaderID,
		"leader_endpoint": leaderEP,
	})
}

func (s *Server) handleGetControlPlaneHA(w http.ResponseWriter, r *http.Request) {
	if s.haCoord == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"node_id":            "standalone",
			"role":               "standalone",
			"mode":               "standalone",
			"db_driver":          map[bool]string{true: "postgres", false: "sqlite"}[db.IsPostgres(s.db)],
			"is_leader":          true,
			"multi_node_capable": false,
			"peers":              []any{},
		})
		return
	}
	writeJSON(w, http.StatusOK, s.haCoord.Status(r.Context()))
}

func (s *Server) handleControlPlaneHAStepDown(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if s.haCoord == nil {
		writeError(w, http.StatusBadRequest, "control-plane HA coordinator is not initialized")
		return
	}
	if err := s.haCoord.StepDown(r.Context()); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.control_plane.step_down", "control_plane", s.haCoord.NodeID(), "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"stepped_down": true, "status": s.haCoord.Status(r.Context())})
}

func (s *Server) handleControlPlaneHAAcquire(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	if s.haCoord == nil {
		writeError(w, http.StatusBadRequest, "control-plane HA coordinator is not initialized")
		return
	}
	if s.haCoord.IsLeader() {
		writeError(w, http.StatusConflict, "lease already held")
		return
	}
	acquired, err := s.haCoord.TryAcquireOrRenew(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if !acquired {
		writeError(w, http.StatusConflict, "lease held by another node")
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.control_plane.acquire", "control_plane", s.haCoord.NodeID(), "success", map[string]any{"acquired": acquired})
	writeJSON(w, http.StatusOK, map[string]any{"acquired": acquired, "status": s.haCoord.Status(r.Context())})
}

func (s *Server) SetControlSlot(slot *ha.Slot) { s.controlSlot = slot }

func (s *Server) allowControlRequest(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if !strings.HasPrefix(path, "/api/") {
		return true
	}
	if !s.controlSlot.Valid() {
		writeError(w, 503, "control-plane lock lost")
		return false
	}
	if s.haCoord == nil {
		return true
	}
	switch r.Method + " " + path {
	case "GET /api/v1/health", "GET /api/v1/health/ha", "GET /api/v1/auth/status", "POST /api/v1/auth/login", "POST /api/v1/auth/login/totp", "POST /api/v1/auth/logout", "GET /api/v1/ops/control-plane-ha", "POST /api/v1/ops/control-plane-ha/acquire", "POST /api/v1/ops/control-plane-ha/step-down":
		return true
	}
	if s.haCoord.IsLeader() {
		return true
	}
	snap := s.haCoord.Status(r.Context())
	result := map[string]any{"error": "control_plane_standby", "status": "standby"}
	if l := snap.Lease; l != nil && !l.Expired {
		result["leader_id"] = l.HolderID
		result["leader_endpoint"] = l.HolderEndpoint
	}
	writeJSON(w, http.StatusServiceUnavailable, result)
	return false
}

func (s *Server) controlEpoch() int64 {
	if s.haCoord == nil {
		return 0
	}
	return s.haCoord.Epoch()
}

func (s *Server) ownsControlTerm(ctx context.Context, epoch int64) bool {
	return ctx.Err() == nil && s.controlSlot.Valid() && (s.haCoord == nil || s.haCoord.Owns(ctx, epoch))
}
