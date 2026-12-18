package api

import (
	"net/http"

	"incuscenter/internal/auth"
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
		return true
	}
	return s.haCoord.IsLeader()
}

func (s *Server) handleHealthHA(w http.ResponseWriter, r *http.Request) {
	if s.haCoord == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "leader", "mode": "standalone"})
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
	if snap.Lease != nil {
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
			"role":               "leader",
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
		writeError(w, http.StatusInternalServerError, err.Error())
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
	acquired, err := s.haCoord.TryAcquireOrRenew(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.control_plane.acquire", "control_plane", s.haCoord.NodeID(), "success", map[string]any{"acquired": acquired})
	writeJSON(w, http.StatusOK, map[string]any{"acquired": acquired, "status": s.haCoord.Status(r.Context())})
}
