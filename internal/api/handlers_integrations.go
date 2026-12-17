package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/integrations"
)

type integrationRecord struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"` // redfish, kubernetes, truenas, linstor
	Name          string    `json:"name"`
	EndpointURL   string    `json:"endpoint_url"`
	HostID        string    `json:"host_id,omitempty"`
	Username      string    `json:"username,omitempty"`
	HasSecret     bool      `json:"has_secret"`
	TLSSkipVerify bool      `json:"tls_skip_verify"`
	Enabled       bool      `json:"enabled"`
	CreatedAt     time.Time `json:"created_at"`
	encSecret     string
	caCertPEM     string
}

func (s *Server) handleListIntegrations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, kind, name, endpoint_url, host_id, username, encrypted_secret, ca_cert_pem, tls_skip_verify, enabled, created_at
		FROM enterprise_integrations ORDER BY kind, name
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []integrationRecord{}
	for rows.Next() {
		var rec integrationRecord
		var skip, en int
		if rows.Scan(&rec.ID, &rec.Kind, &rec.Name, &rec.EndpointURL, &rec.HostID, &rec.Username,
			&rec.encSecret, &rec.caCertPEM, &skip, &en, &rec.CreatedAt) == nil {
			rec.HasSecret = rec.encSecret != ""
			rec.TLSSkipVerify = skip == 1
			rec.Enabled = en == 1
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"integrations": out})
}

func (s *Server) handleCreateIntegration(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Kind          string `json:"kind"`
		Name          string `json:"name"`
		EndpointURL   string `json:"endpoint_url"`
		HostID        string `json:"host_id"`
		Username      string `json:"username"`
		Secret        string `json:"secret"`
		CACertPEM     string `json:"ca_cert_pem"`
		TLSSkipVerify bool   `json:"tls_skip_verify"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.EndpointURL = strings.TrimRight(strings.TrimSpace(req.EndpointURL), "/")
	if req.Name == "" || req.EndpointURL == "" {
		writeError(w, http.StatusBadRequest, "name and endpoint_url are required")
		return
	}
	if req.Kind != "redfish" && req.Kind != "kubernetes" && req.Kind != "truenas" && req.Kind != "linstor" && req.Kind != "ceph" {
		writeError(w, http.StatusBadRequest, "kind must be redfish, kubernetes, truenas, linstor, or ceph")
		return
	}
	encSec := ""
	if strings.TrimSpace(req.Secret) != "" {
		var err error
		encSec, err = s.vault.Encrypt([]byte(strings.TrimSpace(req.Secret)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encrypt secret failed")
			return
		}
	}
	skip := 0
	if req.TLSSkipVerify {
		skip = 1
	}
	hexID, _ := crypto.RandomHex(6)
	id := "int-" + hexID
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO enterprise_integrations (id, kind, name, endpoint_url, host_id, username, encrypted_secret, ca_cert_pem, tls_skip_verify, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
	`, id, req.Kind, req.Name, req.EndpointURL, strings.TrimSpace(req.HostID), strings.TrimSpace(req.Username),
		encSec, strings.TrimSpace(req.CACertPEM), skip)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "integration.create", "integration", req.Kind+"/"+req.Name, "success", map[string]any{
		"endpoint_url": req.EndpointURL,
	})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteIntegration(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM enterprise_integrations WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "integration.delete", "integration", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleQueryIntegration(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var rec integrationRecord
	var skip, en int
	err := s.db.QueryRowContext(r.Context(), `
		SELECT id, kind, name, endpoint_url, host_id, username, encrypted_secret, ca_cert_pem, tls_skip_verify, enabled
		FROM enterprise_integrations WHERE id = ?
	`, id).Scan(&rec.ID, &rec.Kind, &rec.Name, &rec.EndpointURL, &rec.HostID, &rec.Username,
		&rec.encSecret, &rec.caCertPEM, &skip, &en)
	if err != nil {
		writeError(w, http.StatusNotFound, "integration not found")
		return
	}
	var secret string
	if rec.encSecret != "" {
		if plain, dErr := s.vault.Decrypt(rec.encSecret); dErr == nil {
			secret = string(plain)
		}
	}
	cfg := integrations.ClientConfig{
		EndpointURL:   rec.EndpointURL,
		Username:      rec.Username,
		Secret:        secret,
		CACertPEM:     rec.caCertPEM,
		TLSSkipVerify: skip == 1,
	}

	var data any
	switch rec.Kind {
	case "redfish":
		data, err = integrations.QueryRedfish(r.Context(), cfg)
	case "kubernetes":
		data, err = integrations.QueryKubernetes(r.Context(), cfg)
	case "truenas":
		data, err = integrations.QueryTrueNAS(r.Context(), cfg)
	case "linstor":
		data, err = integrations.QueryLINSTOR(r.Context(), cfg)
	case "ceph":
		data, err = integrations.QueryCeph(r.Context(), cfg)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":       rec.Kind,
		"name":       rec.Name,
		"queried_at": time.Now().UTC(),
		"telemetry":  data,
	})
}
