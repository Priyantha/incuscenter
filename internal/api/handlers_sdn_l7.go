package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/outbound"
)

// SDN L7 Load Balancer (HTTP/HTTPS host + path routing with active backend health probes and Caddy/nginx rendering) (SD06, DN10).

var (
	reL7Name     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,62}$`)
	reL7Hostname = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)
	reL7Path     = regexp.MustCompile(`^/[a-zA-Z0-9._~:/?#\[\]@!$&'()*+,;=%-]*$`)
)

type SDNL7Backend struct {
	ID             string `json:"id"`
	LBID           string `json:"lb_id"`
	TargetURL      string `json:"target_url"`
	Weight         int    `json:"weight"`
	Healthy        bool   `json:"healthy"`
	LastStatusCode int    `json:"last_status_code"`
	LastLatencyMs  int64  `json:"last_latency_ms"`
	LastError      string `json:"last_error"`
	LastCheckedAt  string `json:"last_checked_at"`
	CreatedAt      string `json:"created_at"`
}

type SDNL7LoadBalancer struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	VPCID             string         `json:"vpc_id"`
	Hostname          string         `json:"hostname"`
	PathPrefix        string         `json:"path_prefix"`
	ListenPort        int            `json:"listen_port"`
	TLSEnabled        bool           `json:"tls_enabled"`
	HealthPath        string         `json:"health_path"`
	HealthIntervalSec int            `json:"health_interval_sec"`
	Status            string         `json:"status"`
	Description       string         `json:"description"`
	HealthyCount      int            `json:"healthy_count"`
	TotalBackends     int            `json:"total_backends"`
	Backends          []SDNL7Backend `json:"backends"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
}

func (s *Server) registerSDNL7Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sdn/l7-lb", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSDNL7))
	mux.HandleFunc("POST /api/v1/sdn/l7-lb", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSDNL7))
	mux.HandleFunc("DELETE /api/v1/sdn/l7-lb/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteSDNL7))
	mux.HandleFunc("POST /api/v1/sdn/l7-lb/{id}/backends", s.authSvc.RequireRole(auth.RoleOperator, s.handleAddSDNL7Backend))
	mux.HandleFunc("DELETE /api/v1/sdn/l7-lb/{id}/backends/{backendId}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteSDNL7Backend))
	mux.HandleFunc("POST /api/v1/sdn/l7-lb/{id}/probe", s.authSvc.RequireRole(auth.RoleOperator, s.handleProbeSDNL7))
	mux.HandleFunc("GET /api/v1/sdn/l7-lb/{id}/render", s.authSvc.RequireRole(auth.RoleViewer, s.handleRenderSDNL7))
}

func (s *Server) loadSDNL7Backends(lbID string) []SDNL7Backend {
	out := make([]SDNL7Backend, 0)
	rows, err := s.db.Query(`
		SELECT id, lb_id, target_url, weight, healthy, last_status_code, last_latency_ms,
		       last_error, COALESCE(last_checked_at, ''), created_at
		FROM sdn_l7_backends
		WHERE lb_id = ?
		ORDER BY created_at ASC
	`, lbID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b SDNL7Backend
		var h int
		if rows.Scan(&b.ID, &b.LBID, &b.TargetURL, &b.Weight, &h, &b.LastStatusCode, &b.LastLatencyMs, &b.LastError, &b.LastCheckedAt, &b.CreatedAt) == nil {
			b.Healthy = h == 1
			out = append(out, b)
		}
	}
	return out
}

func (s *Server) handleListSDNL7(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT id, name, vpc_id, hostname, path_prefix, listen_port, tls_enabled,
		       health_path, health_interval_sec, status, description, created_at, updated_at
		FROM sdn_l7_load_balancers
		ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]SDNL7LoadBalancer, 0)
	for rows.Next() {
		var lb SDNL7LoadBalancer
		var tls int
		if rows.Scan(&lb.ID, &lb.Name, &lb.VPCID, &lb.Hostname, &lb.PathPrefix, &lb.ListenPort, &tls,
			&lb.HealthPath, &lb.HealthIntervalSec, &lb.Status, &lb.Description, &lb.CreatedAt, &lb.UpdatedAt) == nil {
			lb.TLSEnabled = tls == 1
			lb.Backends = s.loadSDNL7Backends(lb.ID)
			lb.TotalBackends = len(lb.Backends)
			for _, b := range lb.Backends {
				if b.Healthy {
					lb.HealthyCount++
				}
			}
			out = append(out, lb)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"load_balancers": out})
}

func (s *Server) handleCreateSDNL7(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string   `json:"name"`
		VPCID             string   `json:"vpc_id"`
		Hostname          string   `json:"hostname"`
		PathPrefix        string   `json:"path_prefix"`
		ListenPort        int      `json:"listen_port"`
		TLSEnabled        *bool    `json:"tls_enabled"`
		HealthPath        string   `json:"health_path"`
		HealthIntervalSec int      `json:"health_interval_sec"`
		Description       string   `json:"description"`
		Backends          []string `json:"backends"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Hostname = strings.TrimSpace(req.Hostname)
	req.PathPrefix = strings.TrimSpace(req.PathPrefix)
	req.HealthPath = strings.TrimSpace(req.HealthPath)
	if !reL7Name.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "invalid load balancer name")
		return
	}
	if !reL7Hostname.MatchString(req.Hostname) {
		writeError(w, http.StatusBadRequest, "invalid hostname")
		return
	}
	if req.PathPrefix == "" {
		req.PathPrefix = "/"
	}
	if !reL7Path.MatchString(req.PathPrefix) {
		writeError(w, http.StatusBadRequest, "invalid path_prefix")
		return
	}
	if req.HealthPath == "" {
		req.HealthPath = "/health"
	}
	if !reL7Path.MatchString(req.HealthPath) {
		writeError(w, http.StatusBadRequest, "invalid health_path")
		return
	}
	if req.ListenPort <= 0 {
		req.ListenPort = 443
	}
	if req.ListenPort > 65535 {
		writeError(w, http.StatusBadRequest, "listen_port must be 1..65535")
		return
	}
	if req.HealthIntervalSec <= 0 {
		req.HealthIntervalSec = 30
	}
	tlsEnabled := true
	if req.TLSEnabled != nil {
		tlsEnabled = *req.TLSEnabled
	}

	// Validate all initial backend URLs against SSRF (link-local / cloud metadata blocked).
	cleanBackends := make([]string, 0, len(req.Backends))
	for _, b := range req.Backends {
		u, err := validateL7BackendURL(b)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid backend URL "+b+": "+err.Error())
			return
		}
		cleanBackends = append(cleanBackends, u)
	}

	id := "l7-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	tlsInt := 0
	if tlsEnabled {
		tlsInt = 1
	}

	if _, err := s.db.Exec(`
		INSERT INTO sdn_l7_load_balancers
			(id, name, vpc_id, hostname, path_prefix, listen_port, tls_enabled,
			 health_path, health_interval_sec, status, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'unknown', ?, ?, ?)
	`, id, req.Name, req.VPCID, req.Hostname, req.PathPrefix, req.ListenPort, tlsInt,
		req.HealthPath, req.HealthIntervalSec, req.Description, now, now); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "L7 load balancer name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	for _, bURL := range cleanBackends {
		bid := "l7b-" + v07RandomHex(6)
		_, _ = s.db.Exec(`
			INSERT INTO sdn_l7_backends (id, lb_id, target_url, weight, healthy, created_at)
			VALUES (?, ?, ?, 100, 0, ?)
		`, bid, id, bURL, now)
	}

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.l7.create", "sdn_l7_lb", id, "success", map[string]any{"name": req.Name, "hostname": req.Hostname})
	backends := s.loadSDNL7Backends(id)
	writeJSON(w, http.StatusCreated, SDNL7LoadBalancer{
		ID:                id,
		Name:              req.Name,
		VPCID:             req.VPCID,
		Hostname:          req.Hostname,
		PathPrefix:        req.PathPrefix,
		ListenPort:        req.ListenPort,
		TLSEnabled:        tlsEnabled,
		HealthPath:        req.HealthPath,
		HealthIntervalSec: req.HealthIntervalSec,
		Status:            "unknown",
		Description:       req.Description,
		TotalBackends:     len(backends),
		Backends:          backends,
		CreatedAt:         now,
		UpdatedAt:         now,
	})
}

func (s *Server) handleDeleteSDNL7(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.db.Exec(`DELETE FROM sdn_l7_load_balancers WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "L7 load balancer not found")
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.l7.delete", "sdn_l7_lb", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleAddSDNL7Backend(w http.ResponseWriter, r *http.Request) {
	lbID := r.PathValue("id")
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sdn_l7_load_balancers WHERE id = ?`, lbID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "L7 load balancer not found")
		return
	}
	var req struct {
		TargetURL string `json:"target_url"`
		Weight    int    `json:"weight"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	cleanURL, err := validateL7BackendURL(req.TargetURL)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid target_url: "+err.Error())
		return
	}
	if req.Weight <= 0 {
		req.Weight = 100
	}
	bid := "l7b-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`
		INSERT INTO sdn_l7_backends (id, lb_id, target_url, weight, healthy, created_at)
		VALUES (?, ?, ?, ?, 0, ?)
	`, bid, lbID, cleanURL, req.Weight, now); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "backend target_url already registered on this load balancer")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, SDNL7Backend{
		ID:        bid,
		LBID:      lbID,
		TargetURL: cleanURL,
		Weight:    req.Weight,
		Healthy:   false,
		CreatedAt: now,
	})
}

func (s *Server) handleDeleteSDNL7Backend(w http.ResponseWriter, r *http.Request) {
	lbID := r.PathValue("id")
	backendID := r.PathValue("backendId")
	res, err := s.db.Exec(`DELETE FROM sdn_l7_backends WHERE id = ? AND lb_id = ?`, backendID, lbID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "backend not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": backendID})
}

// handleProbeSDNL7 executes real HTTP health checks against each registered backend,
// persists status/latency/errors, and updates the overall LB health status.
func (s *Server) handleProbeSDNL7(w http.ResponseWriter, r *http.Request) {
	lbID := r.PathValue("id")
	var healthPath string
	if err := s.db.QueryRow(`SELECT health_path FROM sdn_l7_load_balancers WHERE id = ?`, lbID).Scan(&healthPath); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "L7 load balancer not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	backends := s.loadSDNL7Backends(lbID)
	client := &http.Client{
		Timeout: 4 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if err := outbound.Check(req.URL.String()); err != nil {
				return err
			}
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			return nil
		},
	}

	now := time.Now().UTC().Format(time.RFC3339)
	healthyCnt := 0
	for i := range backends {
		probeURL := strings.TrimRight(backends[i].TargetURL, "/") + healthPath
		if err := outbound.Check(probeURL); err != nil {
			backends[i].Healthy = false
			backends[i].LastStatusCode = 0
			backends[i].LastLatencyMs = 0
			backends[i].LastError = "blocked by outbound SSRF policy: " + err.Error()
			backends[i].LastCheckedAt = now
		} else {
			t0 := time.Now()
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, probeURL, nil)
			if err != nil {
				backends[i].Healthy = false
				backends[i].LastError = err.Error()
			} else {
				resp, err := client.Do(req)
				backends[i].LastLatencyMs = time.Since(t0).Milliseconds()
				backends[i].LastCheckedAt = now
				if err != nil {
					backends[i].Healthy = false
					backends[i].LastStatusCode = 0
					backends[i].LastError = err.Error()
				} else {
					_ = resp.Body.Close()
					backends[i].LastStatusCode = resp.StatusCode
					if resp.StatusCode >= 200 && resp.StatusCode < 400 {
						backends[i].Healthy = true
						backends[i].LastError = ""
						healthyCnt++
					} else {
						backends[i].Healthy = false
						backends[i].LastError = fmt.Sprintf("unhealthy HTTP %d", resp.StatusCode)
					}
				}
			}
		}

		hInt := 0
		if backends[i].Healthy {
			hInt = 1
		}
		_, _ = s.db.Exec(`
			UPDATE sdn_l7_backends
			SET healthy = ?, last_status_code = ?, last_latency_ms = ?, last_error = ?, last_checked_at = ?
			WHERE id = ?
		`, hInt, backends[i].LastStatusCode, backends[i].LastLatencyMs, backends[i].LastError, now, backends[i].ID)
	}

	lbStatus := "unknown"
	if len(backends) > 0 {
		switch {
		case healthyCnt == len(backends):
			lbStatus = "healthy"
		case healthyCnt > 0:
			lbStatus = "degraded"
		default:
			lbStatus = "down"
		}
	}
	_, _ = s.db.Exec(`UPDATE sdn_l7_load_balancers SET status = ?, updated_at = ? WHERE id = ?`, lbStatus, now, lbID)

	writeJSON(w, http.StatusOK, map[string]any{
		"id":             lbID,
		"status":         lbStatus,
		"healthy_count":  healthyCnt,
		"total_backends": len(backends),
		"backends":       backends,
	})
}

// handleRenderSDNL7 generates a Caddyfile or nginx upstream block containing ONLY healthy backends.
// Returns 409 Conflict if 0 backends are healthy so dead endpoints are never silently published.
func (s *Server) handleRenderSDNL7(w http.ResponseWriter, r *http.Request) {
	lbID := r.PathValue("id")
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "caddy"
	}
	if format != "caddy" && format != "nginx" {
		writeError(w, http.StatusBadRequest, "format must be caddy or nginx")
		return
	}

	var name, hostname, pathPrefix, healthPath string
	var listenPort, tlsInt int
	if err := s.db.QueryRow(`
		SELECT name, hostname, path_prefix, listen_port, tls_enabled, health_path
		FROM sdn_l7_load_balancers WHERE id = ?
	`, lbID).Scan(&name, &hostname, &pathPrefix, &listenPort, &tlsInt, &healthPath); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "L7 load balancer not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	backends := s.loadSDNL7Backends(lbID)
	healthy := make([]SDNL7Backend, 0, len(backends))
	for _, b := range backends {
		if b.Healthy {
			healthy = append(healthy, b)
		}
	}
	if len(healthy) == 0 {
		writeError(w, http.StatusConflict, "no healthy backends available; run health probe first or restore unhealthy backends")
		return
	}

	var rendered string
	if format == "caddy" {
		scheme := "https://"
		if tlsInt == 0 {
			scheme = "http://"
		}
		targets := make([]string, 0, len(healthy))
		for _, b := range healthy {
			targets = append(targets, b.TargetURL)
		}
		handlePath := strings.TrimRight(pathPrefix, "/") + "*"
		if handlePath == "*" {
			handlePath = "/*"
		}
		rendered = fmt.Sprintf("%s%s:%d {\n  handle %s {\n    reverse_proxy %s {\n      health_uri %s\n    }\n  }\n}\n",
			scheme, hostname, listenPort, handlePath, strings.Join(targets, " "), healthPath)
	} else {
		var ups strings.Builder
		upsName := "ic_l7_" + sanitizeSlug(name)
		ups.WriteString(fmt.Sprintf("upstream %s {\n", upsName))
		for _, b := range healthy {
			u, _ := url.Parse(b.TargetURL)
			ups.WriteString(fmt.Sprintf("  server %s weight=%d;\n", u.Host, b.Weight))
		}
		ups.WriteString("}\n")
		sslFlag := ""
		if tlsInt == 1 {
			sslFlag = " ssl"
		}
		proxyScheme := "http"
		if strings.HasPrefix(healthy[0].TargetURL, "https://") {
			proxyScheme = "https"
		}
		rendered = fmt.Sprintf("%sserver {\n  listen %d%s;\n  server_name %s;\n  location %s {\n    proxy_pass %s://%s;\n  }\n}\n",
			ups.String(), listenPort, sslFlag, hostname, pathPrefix, proxyScheme, upsName)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":               lbID,
		"format":           format,
		"healthy_backends": len(healthy),
		"config":           rendered,
	})
}

func validateL7BackendURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty URL")
	}
	if strings.ContainsAny(raw, " \t\r\n{};") {
		return "", fmt.Errorf("contains disallowed characters")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("must be a valid http:// or https:// URL with host")
	}
	if err := outbound.Check(raw); err != nil {
		return "", err
	}
	return strings.TrimRight(raw, "/"), nil
}
