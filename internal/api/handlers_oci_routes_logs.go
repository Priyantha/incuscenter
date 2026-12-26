package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/outbound"
)

var reSafeDomain = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{1,250}$`)

// --- DN09: Publish OCI Multi-Replica App Group to Native Incus Load Balancer / Network Forward ---

func (s *Server) handlePublishOCIAppGroupLB(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		ListenAddress string `json:"listen_address"`
		ListenPort    int    `json:"listen_port"`
		TargetPort    int    `json:"target_port"`
		Protocol      string `json:"protocol"` // tcp or udp
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.ListenAddress = strings.TrimSpace(req.ListenAddress)
	if req.ListenAddress == "" || req.ListenPort <= 0 || req.TargetPort <= 0 {
		writeError(w, http.StatusBadRequest, "listen_address, listen_port, and target_port are required")
		return
	}
	if req.Protocol != "udp" {
		req.Protocol = "tcp"
	}

	g, err := s.loadOCIAppGroup(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "OCI app group not found")
		return
	}
	snap, err := s.collector.GetHostSnapshot(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// Collect live IPv4 addresses of all replicas matching <group>-*
	replicaIPs := []string{}
	for _, inst := range snap.Instances {
		if !strings.HasPrefix(inst.Name, g.Name+"-") {
			continue
		}
		if inst.State != nil {
			for ifName, netIf := range inst.State.Network {
				if ifName == "lo" {
					continue
				}
				for _, addr := range netIf.Addresses {
					if addr.Family == "inet" && addr.Scope == "global" && addr.Address != "" {
						replicaIPs = append(replicaIPs, addr.Address)
						break
					}
				}
			}
		}
	}
	if len(replicaIPs) == 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("no running replicas with IPv4 addresses found for group %q", g.Name))
		return
	}

	// Determine whether the group's network is OVN (supports native Load Balancer) or bridge (Network Forward)
	netType := "bridge"
	netName := g.Network
	if netName == "" {
		netName = "incusbr0"
	}
	for _, n := range snap.Networks {
		if n.Name == netName {
			netType = n.Type
			break
		}
	}

	conn, _, err := s.collector.GetConnector(r.Context(), g.HostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	method := "network_forward"
	if netType == "ovn" {
		if hc, ok := conn.(*incus.HTTPConnector); ok {
			backends := make([]incus.NetworkLoadBalancerBackend, 0, len(replicaIPs))
			backendNames := make([]string, 0, len(replicaIPs))
			for idx, ip := range replicaIPs {
				bName := fmt.Sprintf("%s-be-%d", g.Name, idx+1)
				backendNames = append(backendNames, bName)
				backends = append(backends, incus.NetworkLoadBalancerBackend{
					Name:          bName,
					TargetAddress: ip,
					TargetPort:    fmt.Sprintf("%d", req.TargetPort),
				})
			}
			lb := incus.NetworkLoadBalancer{
				ListenAddress: req.ListenAddress,
				Description:   fmt.Sprintf("IncusCenter OCI App Group %s", g.Name),
				Backends:      backends,
				Ports: []incus.NetworkLoadBalancerPort{
					{
						Protocol:      req.Protocol,
						ListenPort:    fmt.Sprintf("%d", req.ListenPort),
						TargetBackend: backendNames,
					},
				},
			}
			if err := hc.CreateNetworkLoadBalancer(r.Context(), netName, lb); err != nil {
				writeError(w, http.StatusBadGateway, "OVN load balancer creation failed: "+err.Error())
				return
			}
			method = "ovn_load_balancer"
		}
	} else {
		// Bridge network: create Network Forward targeting primary replica IP
		fwd := incus.NetworkForward{
			ListenAddress: req.ListenAddress,
			Description:   fmt.Sprintf("IncusCenter OCI App Group %s (%d replicas)", g.Name, len(replicaIPs)),
		}
		fwd.Ports = append(fwd.Ports, struct {
			Description   string `json:"description"`
			Protocol      string `json:"protocol"`
			ListenPort    string `json:"listen_port"`
			TargetPort    string `json:"target_port"`
			TargetAddress string `json:"target_address"`
		}{
			Description:   g.Name,
			Protocol:      req.Protocol,
			ListenPort:    fmt.Sprintf("%d", req.ListenPort),
			TargetPort:    fmt.Sprintf("%d", req.TargetPort),
			TargetAddress: replicaIPs[0],
		})
		if err := conn.CreateNetworkForward(r.Context(), netName, fwd); err != nil {
			writeError(w, http.StatusBadGateway, "network forward creation failed: "+err.Error())
			return
		}
	}

	s.authSvc.RecordAudit(r.Context(), actor, "oci.group.publish_lb", "oci_group", g.Name, "success", map[string]any{
		"method": method, "network": netName, "vip": req.ListenAddress, "backends": replicaIPs,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"method":         method,
		"network":        netName,
		"listen_address": req.ListenAddress,
		"backends":       replicaIPs,
	})
}

// --- DN10: HTTP Reverse Proxy & TLS Routing Manager (Caddy / Nginx / Traefik) ---

type httpRoute struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Domain         string    `json:"domain"`
	TargetHostID   string    `json:"target_host_id"`
	TargetProject  string    `json:"target_project"`
	TargetInstance string    `json:"target_instance"`
	TargetPort     int       `json:"target_port"`
	EnableTLS      bool      `json:"enable_tls"`
	ProxyType      string    `json:"proxy_type"`
	Notes          string    `json:"notes"`
	ResolvedIP     string    `json:"resolved_ip,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

func (s *Server) listResolvedHTTPRoutes(ctx context.Context) ([]httpRoute, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, domain, target_host_id, target_project, target_instance, target_port, enable_tls, proxy_type, notes, created_at
		FROM http_routes ORDER BY domain ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	snaps, _ := s.collector.GetAllSnapshots(ctx)
	ipLookup := map[string]string{}
	for _, sn := range snaps {
		for _, inst := range sn.Instances {
			if inst.State == nil {
				continue
			}
			for ifName, netIf := range inst.State.Network {
				if ifName == "lo" {
					continue
				}
				for _, addr := range netIf.Addresses {
					if addr.Family == "inet" && addr.Scope == "global" && addr.Address != "" {
						ipLookup[sn.Host.ID+"/"+inst.Project+"/"+inst.Name] = addr.Address
						break
					}
				}
			}
		}
	}

	out := []httpRoute{}
	for rows.Next() {
		var rt httpRoute
		var tlsInt int
		if rows.Scan(&rt.ID, &rt.Name, &rt.Domain, &rt.TargetHostID, &rt.TargetProject, &rt.TargetInstance, &rt.TargetPort, &tlsInt, &rt.ProxyType, &rt.Notes, &rt.CreatedAt) == nil {
			rt.EnableTLS = tlsInt != 0
			rt.ResolvedIP = ipLookup[rt.TargetHostID+"/"+rt.TargetProject+"/"+rt.TargetInstance]
			out = append(out, rt)
		}
	}
	return out, nil
}

func (s *Server) handleListHTTPRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := s.listResolvedHTTPRoutes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routes": routes})
}

func (s *Server) handleCreateHTTPRoute(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name           string `json:"name"`
		Domain         string `json:"domain"`
		TargetHostID   string `json:"target_host_id"`
		TargetProject  string `json:"target_project"`
		TargetInstance string `json:"target_instance"`
		TargetPort     int    `json:"target_port"`
		EnableTLS      bool   `json:"enable_tls"`
		ProxyType      string `json:"proxy_type"`
		Notes          string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Domain = strings.TrimSpace(req.Domain)
	if !reSafeDomain.MatchString(req.Domain) || req.TargetHostID == "" || req.TargetInstance == "" || req.TargetPort <= 0 {
		writeError(w, http.StatusBadRequest, "valid domain, target_host_id, target_instance, and target_port are required")
		return
	}
	if req.Name == "" {
		req.Name = req.Domain
	}
	if req.TargetProject == "" {
		req.TargetProject = "default"
	}
	if req.ProxyType != "nginx" && req.ProxyType != "traefik" {
		req.ProxyType = "caddy"
	}
	tlsInt := 0
	if req.EnableTLS {
		tlsInt = 1
	}
	idHex, _ := crypto.RandomHex(6)
	id := "rt-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO http_routes (id, name, domain, target_host_id, target_project, target_instance, target_port, enable_tls, proxy_type, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.Domain, req.TargetHostID, req.TargetProject, req.TargetInstance, req.TargetPort, tlsInt, req.ProxyType, req.Notes)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "http_route.create", "http_route", req.Domain, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteHTTPRoute(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM http_routes WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func renderProxyConfig(format string, routes []httpRoute) string {
	var b strings.Builder
	switch format {
	case "nginx":
		b.WriteString("# Generated by IncusCenter HTTP Reverse Proxy Manager\n")
		for _, rt := range routes {
			ip := rt.ResolvedIP
			if ip == "" {
				ip = rt.TargetInstance
			}
			b.WriteString(fmt.Sprintf("server {\n    listen %s;\n    server_name %s;\n", func() string {
				if rt.EnableTLS {
					return "443 ssl http2"
				}
				return "80"
			}(), rt.Domain))
			if rt.EnableTLS {
				b.WriteString(fmt.Sprintf("    ssl_certificate /etc/letsencrypt/live/%s/fullchain.pem;\n    ssl_certificate_key /etc/letsencrypt/live/%s/privkey.pem;\n", rt.Domain, rt.Domain))
			}
			b.WriteString(fmt.Sprintf("    location / {\n        proxy_pass http://%s:%d;\n        proxy_set_header Host $host;\n        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n        proxy_set_header X-Forwarded-Proto $scheme;\n    }\n}\n\n", ip, rt.TargetPort))
		}
	case "traefik":
		b.WriteString("# Generated by IncusCenter HTTP Reverse Proxy Manager (Traefik Dynamic Config)\nhttp:\n  routers:\n")
		for _, rt := range routes {
			key := strings.ReplaceAll(rt.Domain, ".", "-")
			b.WriteString(fmt.Sprintf("    %s:\n      rule: \"Host(`%s`)\"\n      service: %s-svc\n", key, rt.Domain, key))
			if rt.EnableTLS {
				b.WriteString("      tls:\n        certResolver: letsencrypt\n")
			}
		}
		b.WriteString("  services:\n")
		for _, rt := range routes {
			key := strings.ReplaceAll(rt.Domain, ".", "-")
			ip := rt.ResolvedIP
			if ip == "" {
				ip = rt.TargetInstance
			}
			b.WriteString(fmt.Sprintf("    %s-svc:\n      loadBalancer:\n        servers:\n          - url: \"http://%s:%d\"\n", key, ip, rt.TargetPort))
		}
	default: // caddy
		b.WriteString("# Generated by IncusCenter HTTP Reverse Proxy Manager (Caddyfile)\n")
		for _, rt := range routes {
			ip := rt.ResolvedIP
			if ip == "" {
				ip = rt.TargetInstance
			}
			scheme := ""
			if !rt.EnableTLS {
				scheme = "http://"
			}
			b.WriteString(fmt.Sprintf("%s%s {\n    reverse_proxy %s:%d\n}\n\n", scheme, rt.Domain, ip, rt.TargetPort))
		}
	}
	return b.String()
}

func (s *Server) handleGenerateHTTPRouteConfig(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format != "nginx" && format != "traefik" {
		format = "caddy"
	}
	routes, err := s.listResolvedHTTPRoutes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"format": format,
		"config": renderProxyConfig(format, routes),
		"count":  len(routes),
	})
}

func (s *Server) handleDeployHTTPRouteConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Format        string `json:"format"` // caddy, nginx, traefik
		ProxyHostID   string `json:"proxy_host_id"`
		ProxyProject  string `json:"proxy_project"`
		ProxyInstance string `json:"proxy_instance"`
		TargetPath    string `json:"target_path"`
		ReloadCommand string `json:"reload_command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.ProxyHostID == "" || req.ProxyInstance == "" || req.TargetPath == "" {
		writeError(w, http.StatusBadRequest, "proxy_host_id, proxy_instance, and target_path are required")
		return
	}
	if req.ProxyProject == "" {
		req.ProxyProject = "default"
	}
	routes, err := s.listResolvedHTTPRoutes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfgText := renderProxyConfig(req.Format, routes)
	conn, _, err := s.collector.GetConnector(r.Context(), req.ProxyHostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.WriteInstanceFile(r.Context(), req.ProxyProject, req.ProxyInstance, req.TargetPath, []byte(cfgText), "0644"); err != nil {
		writeError(w, http.StatusBadGateway, "write proxy config failed: "+err.Error())
		return
	}
	reloadOut := ""
	if strings.TrimSpace(req.ReloadCommand) != "" {
		if hc, ok := conn.(*incus.HTTPConnector); ok {
			if res, rErr := hc.ExecCommandCapture(r.Context(), req.ProxyProject, req.ProxyInstance, []string{"/bin/sh", "-c", req.ReloadCommand}); rErr == nil {
				reloadOut = strings.TrimSpace(res.Stdout + " " + res.Stderr)
			}
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "http_route.deploy", "instance", req.ProxyHostID+"/"+req.ProxyInstance, "success", map[string]any{"path": req.TargetPath, "routes": len(routes)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "deployed", "path": req.TargetPath, "reload_output": reloadOut})
}

// --- BE04: Log Forwarding (Syslog / Loki) ---

type logForwarder struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	TargetType string    `json:"target_type"` // syslog or loki
	Endpoint   string    `json:"endpoint"`
	HostID     string    `json:"host_id"`
	Enabled    bool      `json:"enabled"`
	LastStatus string    `json:"last_status"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Server) handleListLogForwarders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, target_type, endpoint, host_id, enabled, last_status, created_at
		FROM log_forwarders ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []logForwarder{}
	for rows.Next() {
		var lf logForwarder
		var enInt int
		if rows.Scan(&lf.ID, &lf.Name, &lf.TargetType, &lf.Endpoint, &lf.HostID, &enInt, &lf.LastStatus, &lf.CreatedAt) == nil {
			lf.Enabled = enInt != 0
			out = append(out, lf)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"forwarders": out})
}

func (s *Server) handleCreateLogForwarder(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name       string `json:"name"`
		TargetType string `json:"target_type"`
		Endpoint   string `json:"endpoint"`
		HostID     string `json:"host_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Endpoint = strings.TrimSpace(req.Endpoint)
	if req.Name == "" || req.Endpoint == "" {
		writeError(w, http.StatusBadRequest, "name and endpoint are required")
		return
	}
	if req.TargetType != "loki" {
		req.TargetType = "syslog"
	} else if err := outbound.Check(req.Endpoint); err != nil {
		writeError(w, http.StatusBadRequest, "loki endpoint blocked by outbound SSRF policy: "+err.Error())
		return
	}
	idHex, _ := crypto.RandomHex(6)
	id := "logf-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO log_forwarders (id, name, target_type, endpoint, host_id, enabled) VALUES (?, ?, ?, ?, ?, 1)
	`, id, req.Name, req.TargetType, req.Endpoint, req.HostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "log_forwarder.create", "log_forwarder", req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteLogForwarder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM log_forwarders WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleApplyLogForwarder(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var name, tType, endpoint, hostID string
	if err := s.db.QueryRowContext(r.Context(), `SELECT name, target_type, endpoint, host_id FROM log_forwarders WHERE id = ?`, id).Scan(&name, &tType, &endpoint, &hostID); err != nil {
		writeError(w, http.StatusNotFound, "log forwarder not found")
		return
	}

	if tType == "loki" {
		// Push a real test log batch to Grafana Loki /loki/api/v1/push
		pushURL := strings.TrimRight(strings.TrimSpace(endpoint), "/")
		if !strings.HasSuffix(pushURL, "/loki/api/v1/push") {
			pushURL += "/loki/api/v1/push"
		}
		if err := outbound.Check(pushURL); err != nil {
			writeError(w, http.StatusBadRequest, "loki endpoint blocked by outbound SSRF policy: "+err.Error())
			return
		}
		nowNs := fmt.Sprintf("%d", time.Now().UTC().UnixNano())
		payload, _ := json.Marshal(map[string]any{
			"streams": []map[string]any{
				{
					"stream": map[string]string{"app": "incuscenter", "forwarder": name},
					"values": [][]string{{nowNs, "IncusCenter log forwarding test event"}},
				},
			},
		})
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, pushURL, bytes.NewReader(payload))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		req.Header.Set("Content-Type", "application/json")
		lokiClient := &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return fmt.Errorf("too many redirects")
				}
				return outbound.Check(req.URL.String())
			},
		}
		resp, err := lokiClient.Do(req)
		if err != nil {
			_, _ = s.db.ExecContext(r.Context(), `UPDATE log_forwarders SET last_status = ? WHERE id = ?`, "error: "+err.Error(), id)
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		defer resp.Body.Close()
		st := fmt.Sprintf("Loki HTTP %d", resp.StatusCode)
		_, _ = s.db.ExecContext(r.Context(), `UPDATE log_forwarders SET last_status = ? WHERE id = ?`, st, id)
		writeJSON(w, http.StatusOK, map[string]any{"status": st})
		return
	}

	// Syslog: deploy /etc/rsyslog.d/90-incuscenter.conf via SSH to target host(s)
	safeEndpoint := regexp.MustCompile(`[^a-zA-Z0-9.:@_-]`).ReplaceAllString(endpoint, "")
	rsyslogLine := "*.* @@" + strings.TrimPrefix(strings.TrimPrefix(safeEndpoint, "tcp://"), "syslog://")
	if strings.HasPrefix(endpoint, "udp://") {
		rsyslogLine = "*.* @" + strings.TrimPrefix(safeEndpoint, "udp://")
	}
	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	applied := 0
	var errs []string
	for _, sn := range snaps {
		if hostID != "" && sn.Host.ID != hostID {
			continue
		}
		// Native IncusOS /os/1.0/system/logging support (no SSH required)
		if sn.IsIncusOS {
			if osClient, cErr := s.getIncusOSClient(r.Context(), sn.Host.ID); cErr == nil {
				proto := "tcp"
				addr := strings.TrimPrefix(strings.TrimPrefix(safeEndpoint, "tcp://"), "syslog://")
				if strings.HasPrefix(endpoint, "udp://") {
					proto = "udp"
					addr = strings.TrimPrefix(safeEndpoint, "udp://")
				} else if strings.HasPrefix(endpoint, "tls://") {
					proto = "tls"
					addr = strings.TrimPrefix(safeEndpoint, "tls://")
				}
				if uErr := osClient.UpdateIncusOSLogging(r.Context(), map[string]any{
					"config": map[string]any{"syslog": map[string]any{"address": addr, "protocol": proto, "log_level": "info"}},
				}); uErr != nil {
					errs = append(errs, sn.Host.Name+" (IncusOS): "+uErr.Error())
				} else {
					applied++
				}
				continue
			}
		}
		exec, eErr := s.getSSHExecutor(r.Context(), sn.Host.ID)
		if eErr != nil {
			continue
		}
		cmd := fmt.Sprintf("printf '%s\\n' | sudo -n tee /etc/rsyslog.d/90-incuscenter.conf >/dev/null && sudo -n systemctl restart rsyslog", rsyslogLine)
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		_, stderr, runErr := exec.ExecHostSSH(ctx, cmd)
		cancel()
		if runErr != nil {
			errs = append(errs, sn.Host.Name+": "+strings.TrimSpace(stderr+" "+runErr.Error()))
		} else {
			applied++
		}
	}
	st := fmt.Sprintf("Applied to %d host(s)", applied)
	if len(errs) > 0 {
		st += fmt.Sprintf(" (%d error)", len(errs))
	}
	_, _ = s.db.ExecContext(r.Context(), `UPDATE log_forwarders SET last_status = ? WHERE id = ?`, st, id)
	s.authSvc.RecordAudit(r.Context(), actor, "log_forwarder.apply", "log_forwarder", name, "success", map[string]any{"applied": applied})
	writeJSON(w, http.StatusOK, map[string]any{"status": st, "applied": applied, "errors": errs})
}

// --- BE06: OCI Crash-Loop Backoff & Restart Health Diagnostics ---

func (s *Server) handleOCIHealthDiagnostics(w http.ResponseWriter, r *http.Request) {
	snaps, _ := s.collector.GetAllSnapshots(r.Context())

	// Map latest probe status per host/project/instance
	probeByKey := map[string]string{}
	rows, _ := s.db.QueryContext(r.Context(), `
		SELECT host_id, project, instance_name, probe_status FROM oci_revisions ORDER BY created_at DESC
	`)
	if rows != nil {
		for rows.Next() {
			var h, p, n, st string
			if rows.Scan(&h, &p, &n, &st) == nil {
				k := h + "/" + p + "/" + n
				if _, exists := probeByKey[k]; !exists {
					probeByKey[k] = st
				}
			}
		}
		rows.Close()
	}

	type diag struct {
		HostID       string   `json:"host_id"`
		HostName     string   `json:"host_name"`
		Project      string   `json:"project"`
		InstanceName string   `json:"instance_name"`
		Status       string   `json:"status"`
		Health       string   `json:"health"` // healthy, degraded, crash_loop_risk
		Processes    int      `json:"processes"`
		MemPct       float64  `json:"mem_pct"`
		ProbeStatus  string   `json:"probe_status"`
		Reasons      []string `json:"reasons"`
	}
	out := []diag{}
	for _, sn := range snaps {
		for _, inst := range sn.Instances {
			if inst.WorkloadKind != incus.WorkloadOCI {
				continue
			}
			d := diag{
				HostID:       sn.Host.ID,
				HostName:     sn.Host.Name,
				Project:      inst.Project,
				InstanceName: inst.Name,
				Status:       inst.Status,
				Health:       "healthy",
				ProbeStatus:  probeByKey[sn.Host.ID+"/"+inst.Project+"/"+inst.Name],
				Reasons:      []string{},
			}
			if d.ProbeStatus == "" {
				d.ProbeStatus = "unknown"
			}
			if inst.State != nil {
				d.Processes = int(inst.State.Processes)
				if inst.State.Memory.Usage > 0 && inst.ExpandedConfig["limits.memory"] != "" {
					limGiB := parseSizeGiB(inst.ExpandedConfig["limits.memory"], 0)
					if limGiB > 0 {
						d.MemPct = float64(inst.State.Memory.Usage) / (limGiB * 1024 * 1024 * 1024) * 100.0
					}
				}
			}
			autoStart := inst.ExpandedConfig["boot.autostart"] == "true"
			if inst.Status != "Running" && autoStart {
				d.Health = "crash_loop_risk"
				d.Reasons = append(d.Reasons, "Stopped despite boot.autostart=true (possible crash-loop or OOM kill)")
			} else if inst.Status == "Running" && d.Processes == 0 {
				d.Health = "crash_loop_risk"
				d.Reasons = append(d.Reasons, "Running state but 0 active processes reported")
			}
			if d.ProbeStatus == "not_ready" {
				if d.Health == "healthy" {
					d.Health = "degraded"
				}
				d.Reasons = append(d.Reasons, "HTTP readiness probe is failing (not_ready)")
			}
			if d.MemPct >= 90.0 {
				if d.Health == "healthy" {
					d.Health = "degraded"
				}
				d.Reasons = append(d.Reasons, fmt.Sprintf("High memory pressure (%.1f%% of limit — OOM kill risk)", d.MemPct))
			}
			out = append(out, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"diagnostics": out})
}
