package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

func (s *Server) registerPhase29Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/hosts/{id}/incusos/overview", s.authSvc.RequireRole(auth.RoleViewer, s.handleGetIncusOSOverview))
	mux.HandleFunc("POST /api/v1/hosts/{id}/incusos/update/check", s.authSvc.RequireRole(auth.RoleAdmin, s.handleTriggerIncusOSUpdateCheck))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/incusos/logging", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateIncusOSLogging))
	mux.HandleFunc("PUT /api/v1/hosts/{id}/incusos/network", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateIncusOSNetwork))
	mux.HandleFunc("POST /api/v1/hosts/{id}/incusos/applications/{name}/{action}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleIncusOSAppAction))
	mux.HandleFunc("POST /api/v1/hosts/{id}/incusos/power/{action}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleIncusOSPowerAction))
}

func (s *Server) getIncusOSClient(ctx context.Context, hostID string) (incus.IncusOSClient, error) {
	conn, _, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		return nil, err
	}
	client, ok := conn.(incus.IncusOSClient)
	if !ok {
		return nil, errors.New("connector does not support IncusOS /os/1.0 API")
	}
	return client, nil
}

func (s *Server) handleGetIncusOSOverview(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := client.DetectIncusOS(r.Context())
	if err != nil || info == nil || !info.IsIncusOS {
		writeJSON(w, http.StatusOK, map[string]any{"is_incus_os": false})
		return
	}
	upd, _ := client.GetIncusOSUpdate(r.Context())
	netCfg, _ := client.GetIncusOSNetwork(r.Context())
	stor, _ := client.GetIncusOSStorage(r.Context())
	sec, _ := client.GetIncusOSSecurity(r.Context())
	logCfg, _ := client.GetIncusOSLogging(r.Context())
	apps, _ := client.ListIncusOSApplications(r.Context())
	if apps == nil {
		apps = []incus.IncusOSApplication{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"is_incus_os":  true,
		"info":         info,
		"update":       upd,
		"network":      netCfg,
		"storage":      stor,
		"security":     sec,
		"logging":      logCfg,
		"applications": apps,
	})
}

func (s *Server) handleTriggerIncusOSUpdateCheck(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := client.TriggerIncusOSUpdateCheck(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "incusos.update.check", "host", hostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"result": res})
}

func (s *Server) handleUpdateIncusOSLogging(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var cfg map[string]any
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := client.UpdateIncusOSLogging(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "incusos.logging.update", "host", hostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleUpdateIncusOSNetwork(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var cfg map[string]any
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := client.UpdateIncusOSNetwork(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "incusos.network.update", "host", hostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleIncusOSAppAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	appName := r.PathValue("name")
	action := r.PathValue("action")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.IncusOSApplicationAction(r.Context(), appName, action); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "incusos.app."+action, "host", hostID+"/"+appName, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "application": appName, "action": action})
}

func (s *Server) handleIncusOSPowerAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	action := r.PathValue("action")
	client, err := s.getIncusOSClient(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := client.IncusOSPowerAction(r.Context(), action); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "incusos.power."+action, "host", hostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": action + "_initiated"})
}
