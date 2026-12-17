package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/federation"
)

func (s *Server) registerPhase28Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/federation/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetFederationConfig))
	mux.HandleFunc("PUT /api/v1/federation/config", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveFederationConfig))
	mux.HandleFunc("POST /api/v1/federation/hub/rotate-token", s.authSvc.RequireRole(auth.RoleAdmin, s.handleRotateFedRegToken))
	mux.HandleFunc("GET /api/v1/federation/hub/providers", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListFedProviders))
	mux.HandleFunc("DELETE /api/v1/federation/hub/providers/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteFedProvider))

	// Node-to-node endpoints authenticated by registration token or Ed25519 EdDSA JWT
	mux.HandleFunc("POST /api/v1/federation/hub/register", s.handleHubRegisterProvider)
	mux.HandleFunc("POST /api/v1/federation/hub/heartbeat", s.handleHubReceiveHeartbeat)

	// Provider actions triggered by admin
	mux.HandleFunc("POST /api/v1/federation/provider/join", s.authSvc.RequireRole(auth.RoleAdmin, s.handleProviderJoinHub))
	mux.HandleFunc("POST /api/v1/federation/provider/heartbeat", s.authSvc.RequireRole(auth.RoleAdmin, s.handleProviderHeartbeatNow))
}

func (s *Server) BuildLocalManifest(ctx context.Context) federation.ProviderManifest {
	cfg, _, _ := s.fed.EnsureConfig(ctx)
	region := "eu-west"
	if cfg != nil && cfg.Region != "" {
		region = cfg.Region
	}
	var hostCount, totalVCPU, totalMemGB, instCount int
	if s.collector != nil {
		if snaps, err := s.collector.GetAllSnapshots(ctx); err == nil {
			hostCount = len(snaps)
			for _, sn := range snaps {
				instCount += len(sn.Instances)
				if sn.Resources != nil {
					totalVCPU += sn.Resources.CPU.Total
					totalMemGB += int(sn.Resources.Memory.Total / (1024 * 1024 * 1024))
				}
			}
		}
	}
	var catPlans int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM service_catalog_items WHERE enabled = 1`).Scan(&catPlans)
	rc, _ := s.billing.GetDefaultRateCard(ctx)
	curr := rc.Currency
	if curr == "" {
		curr = "EUR"
	}
	return federation.ProviderManifest{
		Region:         region,
		HostCount:      hostCount,
		TotalVCPU:      totalVCPU,
		TotalMemoryGB:  totalMemGB,
		InstanceCount:  instCount,
		CatalogPlans:   catPlans,
		Currency:       curr,
		IncusCenterVer: BuildVersion,
		ReportedAt:     time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Server) handleGetFederationConfig(w http.ResponseWriter, r *http.Request) {
	cfg, _, err := s.fed.EnsureConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config":   cfg,
		"manifest": s.BuildLocalManifest(r.Context()),
	})
}

func (s *Server) handleSaveFederationConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Mode          string  `json:"mode"`
		NodeName      string  `json:"node_name"`
		PublicURL     string  `json:"public_url"`
		Region        string  `json:"region"`
		HubURL        string  `json:"hub_url"`
		HubFeePercent float64 `json:"hub_fee_percent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	cfg, err := s.fed.SaveConfig(r.Context(), req.Mode, req.NodeName, req.PublicURL, req.Region, req.HubURL, req.HubFeePercent)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "federation.config.save", "federation", cfg.Mode, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"config": cfg})
}

func (s *Server) handleRotateFedRegToken(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	tok, err := s.fed.RotateRegistrationToken(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "federation.hub.rotate_token", "federation", "hub", "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"registration_token": tok})
}

func (s *Server) handleListFedProviders(w http.ResponseWriter, r *http.Request) {
	providers, err := s.fed.ListProviders(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": providers})
}

func (s *Server) handleDeleteFedProvider(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.fed.DeleteProvider(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "federation.provider.delete", "provider", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleHubRegisterProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RegistrationToken string                      `json:"registration_token"`
		ProviderID        string                      `json:"provider_id"`
		Name              string                      `json:"name"`
		Region            string                      `json:"region"`
		EndpointURL       string                      `json:"endpoint_url"`
		PublicKey         string                      `json:"public_key"`
		Manifest          federation.ProviderManifest `json:"manifest"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	hubCfg, err := s.fed.RegisterProvider(r.Context(), req.RegistrationToken, req.ProviderID, req.Name, req.Region, req.EndpointURL, req.PublicKey, req.Manifest)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "registered",
		"hub_node_id":    hubCfg.NodeID,
		"hub_public_key": hubCfg.PublicKey,
	})
}

func (s *Server) handleHubReceiveHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProviderID string                      `json:"provider_id"`
		Manifest   federation.ProviderManifest `json:"manifest"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		writeError(w, http.StatusUnauthorized, "Bearer EdDSA JWT required")
		return
	}
	tok := strings.TrimSpace(authHdr[7:])
	if err := s.fed.ReceiveHeartbeat(r.Context(), req.ProviderID, tok, req.Manifest); err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleProviderJoinHub(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HubURL            string `json:"hub_url"`
		RegistrationToken string `json:"registration_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := s.fed.SelfRegisterWithHub(r.Context(), req.HubURL, req.RegistrationToken, s.BuildLocalManifest(r.Context())); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "federation.provider.join", "federation", req.HubURL, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "registered"})
}

func (s *Server) handleProviderHeartbeatNow(w http.ResponseWriter, r *http.Request) {
	if err := s.fed.SendHeartbeatToHub(r.Context(), s.BuildLocalManifest(r.Context())); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent"})
}
