package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/integrations"
)

var (
	reSafeHostname = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,62}$`)
	reSafeTimezone = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)
	reSafeUnit     = regexp.MustCompile(`^[a-zA-Z0-9@_.-]{1,128}$`)
	reSafeSysctlK  = regexp.MustCompile(`^[a-z0-9_.-]{1,128}$`)
	reSafeSysctlV  = regexp.MustCompile(`^[a-zA-Z0-9_ .:/-]{1,128}$`)
	reSafePort     = regexp.MustCompile(`^[0-9]{1,5}(:[0-9]{1,5})?$`)
	reSafeCIDR     = regexp.MustCompile(`^[0-9a-fA-F.:/]{3,45}$`)
)

func (s *Server) getSSHExecutor(ctx context.Context, hostID string) (incus.HostSSHExecutor, error) {
	conn, _, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		return nil, err
	}
	exec, ok := conn.(incus.HostSSHExecutor)
	if !ok {
		return nil, fmt.Errorf("host %s does not support SSH OS management (requires ssh_unix transport)", hostID)
	}
	return exec, nil
}

// --- HO06: Host OS Configuration (Hostname, Timezone/NTP, DNS, Sysctl) ---

func (s *Server) handleGetHostOSConfig(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	script := `
echo "HOSTNAME=$(hostname -f 2>/dev/null || hostname)"
echo "TZ=$(timedatectl show -p Timezone --value 2>/dev/null || cat /etc/timezone 2>/dev/null || echo UTC)"
echo "NTP_ENABLED=$(timedatectl show -p NTP --value 2>/dev/null || echo unknown)"
echo "NTP_SYNCED=$(timedatectl show -p NTPSynchronized --value 2>/dev/null || echo unknown)"
echo "DNS=$(grep -E '^nameserver ' /etc/resolv.conf 2>/dev/null | awk '{print $2}' | paste -sd ',' -)"
echo "SYSCTL_IP_FORWARD=$(sysctl -n net.ipv4.ip_forward 2>/dev/null || echo '')"
echo "SYSCTL_SWAPPINESS=$(sysctl -n vm.swappiness 2>/dev/null || echo '')"
echo "SYSCTL_INOTIFY=$(sysctl -n fs.inotify.max_user_watches 2>/dev/null || echo '')"
echo "SYSCTL_SOMAXCONN=$(sysctl -n net.core.somaxconn 2>/dev/null || echo '')"
`
	out, stderr, err := exec.ExecHostSSH(ctx, script)
	if err != nil && strings.TrimSpace(out) == "" {
		writeError(w, http.StatusBadGateway, strings.TrimSpace(stderr+" "+err.Error()))
		return
	}
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.Index(line, "="); idx > 0 {
			kv[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
		}
	}
	dnsList := []string{}
	if kv["DNS"] != "" {
		for _, d := range strings.Split(kv["DNS"], ",") {
			if t := strings.TrimSpace(d); t != "" {
				dnsList = append(dnsList, t)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hostname":    kv["HOSTNAME"],
		"timezone":    kv["TZ"],
		"ntp_enabled": kv["NTP_ENABLED"] == "yes",
		"ntp_synced":  kv["NTP_SYNCED"] == "yes",
		"dns_servers": dnsList,
		"sysctls": map[string]string{
			"net.ipv4.ip_forward":        kv["SYSCTL_IP_FORWARD"],
			"vm.swappiness":              kv["SYSCTL_SWAPPINESS"],
			"fs.inotify.max_user_watches": kv["SYSCTL_INOTIFY"],
			"net.core.somaxconn":         kv["SYSCTL_SOMAXCONN"],
		},
	})
}

func (s *Server) handlePatchHostOSConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Hostname   string            `json:"hostname"`
		Timezone   string            `json:"timezone"`
		NTPEnabled *bool             `json:"ntp_enabled"`
		Sysctls    map[string]string `json:"sysctls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var cmds []string
	if req.Hostname != "" {
		if !reSafeHostname.MatchString(req.Hostname) {
			writeError(w, http.StatusBadRequest, "invalid hostname format")
			return
		}
		cmds = append(cmds, fmt.Sprintf("sudo -n hostnamectl set-hostname '%s'", req.Hostname))
	}
	if req.Timezone != "" {
		if !reSafeTimezone.MatchString(req.Timezone) {
			writeError(w, http.StatusBadRequest, "invalid timezone format")
			return
		}
		cmds = append(cmds, fmt.Sprintf("sudo -n timedatectl set-timezone '%s'", req.Timezone))
	}
	if req.NTPEnabled != nil {
		val := "false"
		if *req.NTPEnabled {
			val = "true"
		}
		cmds = append(cmds, fmt.Sprintf("sudo -n timedatectl set-ntp %s", val))
	}
	if len(req.Sysctls) > 0 {
		var persistLines []string
		for k, v := range req.Sysctls {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k == "" || v == "" {
				continue
			}
			if !reSafeSysctlK.MatchString(k) || !reSafeSysctlV.MatchString(v) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid sysctl %s=%s", k, v))
				return
			}
			cmds = append(cmds, fmt.Sprintf("sudo -n sysctl -w '%s=%s'", k, v))
			persistLines = append(persistLines, fmt.Sprintf("%s = %s", k, v))
		}
		if len(persistLines) > 0 {
			content := strings.Join(persistLines, "\\n")
			cmds = append(cmds, fmt.Sprintf("printf '%s\\n' | sudo -n tee /etc/sysctl.d/99-incuscenter.conf >/dev/null", content))
		}
	}
	if len(cmds) == 0 {
		writeError(w, http.StatusBadRequest, "no changes requested")
		return
	}
	fullCmd := strings.Join(cmds, " && ")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, stderr, err := exec.ExecHostSSH(ctx, fullCmd)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          strings.TrimSpace(stderr + " " + err.Error()),
			"manual_command": fullCmd,
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.os_config.update", "host", hostID, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "output": strings.TrimSpace(out)})
}

// --- HO07: Host Services (systemd) & Host Firewall (ufw/nftables) ---

type hostServiceInfo struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

func (s *Server) handleListHostServices(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	out, stderr, err := exec.ExecHostSSH(ctx, `systemctl list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null | head -n 120`)
	if err != nil && strings.TrimSpace(out) == "" {
		writeError(w, http.StatusBadGateway, strings.TrimSpace(stderr+" "+err.Error()))
		return
	}
	services := []hostServiceInfo{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		desc := ""
		if len(fields) > 4 {
			desc = strings.Join(fields[4:], " ")
		}
		services = append(services, hostServiceInfo{
			Unit:        fields[0],
			Load:        fields[1],
			Active:      fields[2],
			Sub:         fields[3],
			Description: desc,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": services})
}

func (s *Server) handleHostServiceAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	unit := r.PathValue("unit")
	var req struct {
		Action string `json:"action"` // start, stop, restart, reload, enable, disable
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	validActions := map[string]bool{"start": true, "stop": true, "restart": true, "reload": true, "enable": true, "disable": true}
	if !validActions[req.Action] || !reSafeUnit.MatchString(unit) {
		writeError(w, http.StatusBadRequest, "invalid unit name or action")
		return
	}
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cmd := fmt.Sprintf("sudo -n systemctl %s '%s'", req.Action, unit)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, stderr, err := exec.ExecHostSSH(ctx, cmd)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          strings.TrimSpace(stderr + " " + err.Error()),
			"manual_command": cmd,
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.service."+req.Action, "host_service", hostID+"/"+unit, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "output": strings.TrimSpace(out)})
}

func (s *Server) handleGetHostFirewall(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	script := `
if command -v ufw >/dev/null 2>&1 && (sudo -n ufw status 2>/dev/null | grep -qi "Status: active"); then
  echo "BACKEND=ufw"
  sudo -n ufw status numbered 2>&1 || true
elif command -v firewall-cmd >/dev/null 2>&1 && (sudo -n firewall-cmd --state 2>/dev/null | grep -qi "running"); then
  echo "BACKEND=firewalld"
  sudo -n firewall-cmd --list-all 2>&1 || true
elif command -v nft >/dev/null 2>&1; then
  echo "BACKEND=nftables"
  sudo -n nft -a list ruleset 2>&1 | head -n 160 || true
elif command -v ufw >/dev/null 2>&1; then
  echo "BACKEND=ufw"
  sudo -n ufw status numbered 2>&1 || ufw status 2>&1 || true
else
  echo "BACKEND=none"
  echo "Neither ufw, firewalld, nor nftables found in PATH."
fi
`
	out, stderr, err := exec.ExecHostSSH(ctx, script)
	if err != nil && strings.TrimSpace(out) == "" {
		writeError(w, http.StatusBadGateway, strings.TrimSpace(stderr+" "+err.Error()))
		return
	}
	backend := "unknown"
	var bodyLines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "BACKEND=") {
			backend = strings.TrimSpace(strings.TrimPrefix(line, "BACKEND="))
		} else {
			bodyLines = append(bodyLines, line)
		}
	}
	raw := strings.TrimSpace(strings.Join(bodyLines, "\n"))

	type parsedRule struct {
		ID          string `json:"id"`
		Label       string `json:"label"`
		DeleteToken string `json:"delete_token"`
		Action      string `json:"action"`
		Direction   string `json:"direction"`
		Protocol    string `json:"protocol"`
		Port        string `json:"port"`
		SourceCIDR  string `json:"source_cidr"`
		Name        string `json:"name"`
	}
	parsed := []parsedRule{}
	if backend == "ufw" {
		reUFW := regexp.MustCompile(`^\[\s*(\d+)\]\s+(.+)$`)
		rePortProto := regexp.MustCompile(`^([0-9:]+)(?:/(tcp|udp))?`)
		for _, line := range bodyLines {
			if m := reUFW.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				lbl := strings.TrimSpace(m[2])
				act, dir, proto, port, src, comment := "allow", "in", "any", "", "", ""
				if idx := strings.Index(lbl, "#"); idx >= 0 {
					comment = strings.TrimSpace(lbl[idx+1:])
					lblNoCmt := strings.TrimSpace(lbl[:idx])
					if strings.Contains(strings.ToUpper(lblNoCmt), "DENY") || strings.Contains(strings.ToUpper(lblNoCmt), "REJECT") {
						act = "deny"
					}
					if strings.Contains(strings.ToUpper(lblNoCmt), " OUT") {
						dir = "out"
					}
					fields := strings.Fields(lblNoCmt)
					if len(fields) > 0 {
						if pm := rePortProto.FindStringSubmatch(fields[0]); pm != nil {
							port = pm[1]
							if pm[2] != "" {
								proto = pm[2]
							}
						}
					}
					if len(fields) > 0 {
						last := fields[len(fields)-1]
						if last != "Anywhere" && last != "(v6)" && reSafeCIDR.MatchString(last) {
							src = last
						}
					}
				} else {
					if strings.Contains(strings.ToUpper(lbl), "DENY") || strings.Contains(strings.ToUpper(lbl), "REJECT") {
						act = "deny"
					}
					if strings.Contains(strings.ToUpper(lbl), " OUT") {
						dir = "out"
					}
					fields := strings.Fields(lbl)
					if len(fields) > 0 {
						if pm := rePortProto.FindStringSubmatch(fields[0]); pm != nil {
							port = pm[1]
							if pm[2] != "" {
								proto = pm[2]
							}
						}
						last := fields[len(fields)-1]
						if last != "Anywhere" && last != "(v6)" && reSafeCIDR.MatchString(last) {
							src = last
						}
					}
				}
				parsed = append(parsed, parsedRule{
					ID:          "ufw-" + m[1],
					Label:       lbl,
					DeleteToken: m[1],
					Action:      act,
					Direction:   dir,
					Protocol:    proto,
					Port:        port,
					SourceCIDR:  src,
					Name:        strings.TrimPrefix(comment, "IC:"),
				})
			}
		}
	} else if backend == "nftables" {
		var curFamily, curTable, curChain string
		reTable := regexp.MustCompile(`^table\s+(\S+)\s+(\S+)\s*\{`)
		reChain := regexp.MustCompile(`^\s*chain\s+(\S+)\s*\{`)
		reHandle := regexp.MustCompile(`^(.+?)\s+#\s*handle\s+(\d+)\s*$`)
		reDport := regexp.MustCompile(`\b(tcp|udp)\s+dport\s+([0-9-]+)`)
		reSaddr := regexp.MustCompile(`\bip6?\s+saddr\s+([0-9a-fA-F.:/]+)`)
		reCmt := regexp.MustCompile(`comment\s+"([^"]+)"`)
		for _, line := range bodyLines {
			if m := reTable.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				curFamily, curTable = m[1], m[2]
				continue
			}
			if m := reChain.FindStringSubmatch(line); m != nil {
				curChain = m[1]
				continue
			}
			if curFamily != "" && curTable != "" && curChain != "" {
				if m := reHandle.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
					expr := strings.TrimSpace(m[1])
					if strings.HasPrefix(expr, "type ") || strings.HasPrefix(expr, "policy ") {
						continue
					}
					act, dir, proto, port, src, cmt := "allow", "in", "any", "", "", ""
					if strings.Contains(expr, "drop") || strings.Contains(expr, "reject") {
						act = "deny"
					}
					if strings.Contains(strings.ToLower(curChain), "out") {
						dir = "out"
					}
					if dm := reDport.FindStringSubmatch(expr); dm != nil {
						proto = dm[1]
						port = strings.ReplaceAll(dm[2], "-", ":")
					}
					if sm := reSaddr.FindStringSubmatch(expr); sm != nil {
						src = sm[1]
					}
					if cm := reCmt.FindStringSubmatch(expr); cm != nil {
						cmt = strings.TrimPrefix(cm[1], "IC:")
					}
					parsed = append(parsed, parsedRule{
						ID:          fmt.Sprintf("nft-%s-%s-%s-%s", curFamily, curTable, curChain, m[2]),
						Label:       fmt.Sprintf("[%s %s/%s] %s", curFamily, curTable, curChain, expr),
						DeleteToken: fmt.Sprintf("%s|%s|%s|%s", curFamily, curTable, curChain, m[2]),
						Action:      act,
						Direction:   dir,
						Protocol:    proto,
						Port:        port,
						SourceCIDR:  src,
						Name:        cmt,
					})
				}
			}
		}
	} else if backend == "firewalld" {
		reFwdPort := regexp.MustCompile(`port="([0-9-]+)"\s+protocol="(tcp|udp)"`)
		reFwdSrc := regexp.MustCompile(`source address="([^"]+)"`)
		for _, line := range bodyLines {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "rule ") {
				act, proto, port, src := "allow", "tcp", "", ""
				if strings.Contains(t, "drop") || strings.Contains(t, "reject") {
					act = "deny"
				}
				if pm := reFwdPort.FindStringSubmatch(t); pm != nil {
					port = strings.ReplaceAll(pm[1], "-", ":")
					proto = pm[2]
				}
				if sm := reFwdSrc.FindStringSubmatch(t); sm != nil {
					src = sm[1]
				}
				parsed = append(parsed, parsedRule{
					ID:          fmt.Sprintf("fwd-rich-%d", len(parsed)+1),
					Label:       t,
					DeleteToken: "rich:" + t,
					Action:      act,
					Direction:   "in",
					Protocol:    proto,
					Port:        port,
					SourceCIDR:  src,
				})
			} else if strings.HasPrefix(t, "ports:") {
				for _, p := range strings.Fields(strings.TrimPrefix(t, "ports:")) {
					pp := strings.SplitN(p, "/", 2)
					portVal, protoVal := pp[0], "tcp"
					if len(pp) == 2 {
						protoVal = pp[1]
					}
					parsed = append(parsed, parsedRule{
						ID:          "fwd-port-" + p,
						Label:       "allow port " + p,
						DeleteToken: "port:" + p,
						Action:      "allow",
						Direction:   "in",
						Protocol:    protoVal,
						Port:        strings.ReplaceAll(portVal, "-", ":"),
					})
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"backend": backend,
		"raw":     raw,
		"rules":   parsed,
	})
}

func buildFirewalldCommand(rule fleetFirewallRule) string {
	act := "accept"
	if rule.Action == "deny" {
		act = "drop"
	}
	if rule.SourceCIDR == "" && rule.Action == "allow" && rule.Port != "" && (rule.Protocol == "tcp" || rule.Protocol == "udp") {
		p := strings.ReplaceAll(rule.Port, ":", "-")
		return fmt.Sprintf("sudo -n firewall-cmd --permanent --add-port=%s/%s && sudo -n firewall-cmd --reload", p, rule.Protocol)
	}
	var parts []string
	parts = append(parts, "rule family=\"ipv4\"")
	if rule.SourceCIDR != "" {
		parts = append(parts, fmt.Sprintf("source address=\"%s\"", rule.SourceCIDR))
	}
	if rule.Port != "" {
		proto := rule.Protocol
		if proto == "any" {
			proto = "tcp"
		}
		p := strings.ReplaceAll(rule.Port, ":", "-")
		parts = append(parts, fmt.Sprintf("port port=\"%s\" protocol=\"%s\"", p, proto))
	}
	parts = append(parts, act)
	return fmt.Sprintf("sudo -n firewall-cmd --permanent --add-rich-rule='%s' && sudo -n firewall-cmd --reload", strings.Join(parts, " "))
}

func buildNFTCommand(rule fleetFirewallRule) string {
	chain := "input"
	hook := "input"
	if rule.Direction == "out" {
		chain = "output"
		hook = "output"
	}
	verdict := "accept"
	if rule.Action == "deny" {
		verdict = "drop"
	}
	var expr []string
	if rule.SourceCIDR != "" {
		if strings.Contains(rule.SourceCIDR, ":") {
			expr = append(expr, "ip6 saddr "+rule.SourceCIDR)
		} else {
			expr = append(expr, "ip saddr "+rule.SourceCIDR)
		}
	}
	if rule.Port != "" {
		proto := rule.Protocol
		if proto == "any" {
			proto = "tcp"
		}
		p := strings.ReplaceAll(rule.Port, ":", "-")
		expr = append(expr, fmt.Sprintf("%s dport %s", proto, p))
	} else if rule.Protocol == "tcp" || rule.Protocol == "udp" {
		expr = append(expr, "meta l4proto "+rule.Protocol)
	}
	safeComment := regexp.MustCompile(`[^a-zA-Z0-9 _.-]`).ReplaceAllString(rule.Name, "")
	commentPart := ""
	if safeComment != "" {
		commentPart = fmt.Sprintf(` comment "IC:%s"`, safeComment)
	}
	expr = append(expr, verdict)
	setup := fmt.Sprintf("sudo -n nft add table inet incuscenter 2>/dev/null || true; sudo -n nft 'add chain inet incuscenter %s { type filter hook %s priority 0; policy accept; }' 2>/dev/null || true", chain, hook)
	return fmt.Sprintf("%s; sudo -n nft add rule inet incuscenter %s %s%s", setup, chain, strings.Join(expr, " "), commentPart)
}

func (s *Server) handleAddHostFirewallRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Backend    string `json:"backend"` // ufw, firewalld, nftables
		Name       string `json:"name"`
		Direction  string `json:"direction"`
		Action     string `json:"action"`
		Protocol   string `json:"protocol"`
		Port       string `json:"port"`
		SourceCIDR string `json:"source_cidr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Direction != "out" {
		req.Direction = "in"
	}
	if req.Action != "deny" {
		req.Action = "allow"
	}
	if req.Protocol != "udp" && req.Protocol != "any" {
		req.Protocol = "tcp"
	}
	req.Port = strings.TrimSpace(req.Port)
	req.SourceCIDR = strings.TrimSpace(req.SourceCIDR)
	if req.Port != "" && !reSafePort.MatchString(req.Port) {
		writeError(w, http.StatusBadRequest, "invalid port (use e.g. 22, 443, or 8000:8100)")
		return
	}
	if req.SourceCIDR != "" && !reSafeCIDR.MatchString(req.SourceCIDR) {
		writeError(w, http.StatusBadRequest, "invalid source_cidr")
		return
	}
	rule := fleetFirewallRule{
		Name:       strings.TrimSpace(req.Name),
		Direction:  req.Direction,
		Action:     req.Action,
		Protocol:   req.Protocol,
		Port:       req.Port,
		SourceCIDR: req.SourceCIDR,
	}
	var cmd string
	switch req.Backend {
	case "firewalld":
		cmd = buildFirewalldCommand(rule)
	case "nftables":
		cmd = buildNFTCommand(rule)
	default:
		cmd = buildUFWCommand(rule)
	}
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, stderr, runErr := exec.ExecHostSSH(ctx, cmd)
	if runErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          strings.TrimSpace(stderr + " " + runErr.Error()),
			"manual_command": cmd,
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.firewall.add", "host", hostID, "success", map[string]any{"backend": req.Backend, "port": req.Port, "action": req.Action})
	writeJSON(w, http.StatusOK, map[string]any{"status": "added", "output": strings.TrimSpace(out)})
}

func (s *Server) handleDeleteHostFirewallRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Backend     string `json:"backend"`
		DeleteToken string `json:"delete_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var cmd string
	switch req.Backend {
	case "ufw":
		if !regexp.MustCompile(`^\d{1,4}$`).MatchString(req.DeleteToken) {
			writeError(w, http.StatusBadRequest, "invalid ufw rule number")
			return
		}
		cmd = fmt.Sprintf("sudo -n ufw --force delete %s", req.DeleteToken)
	case "nftables":
		parts := strings.Split(req.DeleteToken, "|")
		if len(parts) != 4 || !regexp.MustCompile(`^[a-z0-9_-]+$`).MatchString(parts[0]) || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(parts[1]) || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(parts[2]) || !regexp.MustCompile(`^\d+$`).MatchString(parts[3]) {
			writeError(w, http.StatusBadRequest, "invalid nftables handle token")
			return
		}
		cmd = fmt.Sprintf("sudo -n nft delete rule %s %s %s handle %s", parts[0], parts[1], parts[2], parts[3])
	case "firewalld":
		if strings.HasPrefix(req.DeleteToken, "port:") {
			p := strings.TrimPrefix(req.DeleteToken, "port:")
			if !regexp.MustCompile(`^[0-9-]+/(tcp|udp)$`).MatchString(p) {
				writeError(w, http.StatusBadRequest, "invalid firewalld port token")
				return
			}
			cmd = fmt.Sprintf("sudo -n firewall-cmd --permanent --remove-port=%s && sudo -n firewall-cmd --reload", p)
		} else if strings.HasPrefix(req.DeleteToken, "rich:") {
			rr := strings.ReplaceAll(strings.TrimPrefix(req.DeleteToken, "rich:"), "'", "")
			cmd = fmt.Sprintf("sudo -n firewall-cmd --permanent --remove-rich-rule='%s' && sudo -n firewall-cmd --reload", rr)
		} else {
			writeError(w, http.StatusBadRequest, "unsupported firewalld delete token")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported firewall backend")
		return
	}

	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, stderr, runErr := exec.ExecHostSSH(ctx, cmd)
	if runErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          strings.TrimSpace(stderr + " " + runErr.Error()),
			"manual_command": cmd,
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.firewall.delete", "host", hostID, "success", map[string]any{"backend": req.Backend, "token": req.DeleteToken})
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "output": strings.TrimSpace(out)})
}

// handleUpdateHostFirewallRule safely replaces an existing firewall rule by adding the updated rule first,
// then removing the old rule (preventing accidental SSH lockouts if the new rule fails to apply).
func (s *Server) handleUpdateHostFirewallRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Backend     string `json:"backend"`
		DeleteToken string `json:"delete_token"`
		Name        string `json:"name"`
		Direction   string `json:"direction"`
		Action      string `json:"action"`
		Protocol    string `json:"protocol"`
		Port        string `json:"port"`
		SourceCIDR  string `json:"source_cidr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Direction != "out" {
		req.Direction = "in"
	}
	if req.Action != "deny" {
		req.Action = "allow"
	}
	if req.Protocol != "udp" && req.Protocol != "any" {
		req.Protocol = "tcp"
	}
	req.Port = strings.TrimSpace(req.Port)
	req.SourceCIDR = strings.TrimSpace(req.SourceCIDR)
	if req.Port != "" && !reSafePort.MatchString(req.Port) {
		writeError(w, http.StatusBadRequest, "invalid port (use e.g. 22, 443, or 8000:8100)")
		return
	}
	if req.SourceCIDR != "" && !reSafeCIDR.MatchString(req.SourceCIDR) {
		writeError(w, http.StatusBadRequest, "invalid source_cidr")
		return
	}
	rule := fleetFirewallRule{
		Name:       strings.TrimSpace(req.Name),
		Direction:  req.Direction,
		Action:     req.Action,
		Protocol:   req.Protocol,
		Port:       req.Port,
		SourceCIDR: req.SourceCIDR,
	}

	var addCmd, delCmd string
	switch req.Backend {
	case "ufw":
		if !regexp.MustCompile(`^\d{1,4}$`).MatchString(req.DeleteToken) {
			writeError(w, http.StatusBadRequest, "invalid ufw rule number")
			return
		}
		addCmd = buildUFWCommand(rule)
		delCmd = fmt.Sprintf("sudo -n ufw --force delete %s", req.DeleteToken)
	case "nftables":
		parts := strings.Split(req.DeleteToken, "|")
		if len(parts) != 4 || !regexp.MustCompile(`^[a-z0-9_-]+$`).MatchString(parts[0]) || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(parts[1]) || !regexp.MustCompile(`^[a-zA-Z0-9_-]+$`).MatchString(parts[2]) || !regexp.MustCompile(`^\d+$`).MatchString(parts[3]) {
			writeError(w, http.StatusBadRequest, "invalid nftables handle token")
			return
		}
		addCmd = buildNFTCommand(rule)
		delCmd = fmt.Sprintf("sudo -n nft delete rule %s %s %s handle %s", parts[0], parts[1], parts[2], parts[3])
	case "firewalld":
		addCmd = buildFirewalldCommand(rule)
		if strings.HasPrefix(req.DeleteToken, "port:") {
			p := strings.TrimPrefix(req.DeleteToken, "port:")
			if !regexp.MustCompile(`^[0-9-]+/(tcp|udp)$`).MatchString(p) {
				writeError(w, http.StatusBadRequest, "invalid firewalld port token")
				return
			}
			delCmd = fmt.Sprintf("sudo -n firewall-cmd --permanent --remove-port=%s && sudo -n firewall-cmd --reload", p)
		} else if strings.HasPrefix(req.DeleteToken, "rich:") {
			rr := strings.ReplaceAll(strings.TrimPrefix(req.DeleteToken, "rich:"), "'", "")
			delCmd = fmt.Sprintf("sudo -n firewall-cmd --permanent --remove-rich-rule='%s' && sudo -n firewall-cmd --reload", rr)
		} else {
			writeError(w, http.StatusBadRequest, "unsupported firewalld delete token")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "unsupported firewall backend")
		return
	}

	exec, err := s.getSSHExecutor(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fullCmd := addCmd + " && " + delCmd
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, stderr, runErr := exec.ExecHostSSH(ctx, fullCmd)
	if runErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":          strings.TrimSpace(stderr + " " + runErr.Error()),
			"manual_command": fullCmd,
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "host.firewall.update", "host", hostID, "success", map[string]any{"backend": req.Backend, "port": req.Port, "action": req.Action})
	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "output": strings.TrimSpace(out)})
}

// --- HO07 Fleet-Wide Service Policies ---

type fleetServicePolicy struct {
	ID             string `json:"id"`
	ServiceName    string `json:"service_name"`
	DesiredState   string `json:"desired_state"`   // active | inactive
	DesiredEnabled string `json:"desired_enabled"` // enabled | disabled | any
	Description    string `json:"description"`
}

func (s *Server) handleListFleetServicePolicies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, service_name, desired_state, desired_enabled, description
		FROM fleet_service_policies ORDER BY service_name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []fleetServicePolicy{}
	for rows.Next() {
		var p fleetServicePolicy
		if rows.Scan(&p.ID, &p.ServiceName, &p.DesiredState, &p.DesiredEnabled, &p.Description) == nil {
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

func (s *Server) handleCreateFleetServicePolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var p fleetServicePolicy
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	p.ServiceName = strings.TrimSpace(p.ServiceName)
	if !reSafeUnit.MatchString(p.ServiceName) {
		writeError(w, http.StatusBadRequest, "valid systemd service_name is required (e.g. incus.service)")
		return
	}
	if p.DesiredState != "inactive" {
		p.DesiredState = "active"
	}
	if p.DesiredEnabled != "enabled" && p.DesiredEnabled != "disabled" {
		p.DesiredEnabled = "any"
	}
	idHex, _ := crypto.RandomHex(6)
	p.ID = "fsp-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO fleet_service_policies (id, service_name, desired_state, desired_enabled, description)
		VALUES (?, ?, ?, ?, ?)
	`, p.ID, p.ServiceName, p.DesiredState, p.DesiredEnabled, p.Description)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "fleet.service_policy.create", "service_policy", p.ServiceName, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": p.ID})
}

func (s *Server) handleDeleteFleetServicePolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM fleet_service_policies WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleAuditOrEnforceFleetServices(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Enforce bool     `json:"enforce"`
		HostIDs []string `json:"host_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	rows, err := s.db.QueryContext(r.Context(), `SELECT id, service_name, desired_state, desired_enabled FROM fleet_service_policies`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var policies []fleetServicePolicy
	for rows.Next() {
		var p fleetServicePolicy
		if rows.Scan(&p.ID, &p.ServiceName, &p.DesiredState, &p.DesiredEnabled) == nil {
			policies = append(policies, p)
		}
	}
	rows.Close()

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	targetSet := map[string]bool{}
	for _, h := range req.HostIDs {
		targetSet[h] = true
	}

	type checkResult struct {
		HostID      string `json:"host_id"`
		HostName    string `json:"host_name"`
		ServiceName string `json:"service_name"`
		Desired     string `json:"desired"`
		Actual      string `json:"actual"`
		Compliant   bool   `json:"compliant"`
		Remediated  bool   `json:"remediated"`
		Error       string `json:"error,omitempty"`
	}
	results := []checkResult{}
	for _, sn := range snaps {
		if len(targetSet) > 0 && !targetSet[sn.Host.ID] {
			continue
		}
		exec, eErr := s.getSSHExecutor(r.Context(), sn.Host.ID)
		if eErr != nil {
			continue
		}
		for _, p := range policies {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			out, _, _ := exec.ExecHostSSH(ctx, fmt.Sprintf("systemctl is-active '%s' 2>/dev/null || true", p.ServiceName))
			cancel()
			actual := strings.TrimSpace(out)
			if actual == "" {
				actual = "unknown"
			}
			compliant := (p.DesiredState == "active" && actual == "active") || (p.DesiredState == "inactive" && actual != "active")
			remediated := false
			errMsg := ""
			if !compliant && req.Enforce {
				act := "start"
				if p.DesiredState == "inactive" {
					act = "stop"
				}
				ctx2, cancel2 := context.WithTimeout(r.Context(), 10*time.Second)
				_, stderr, rErr := exec.ExecHostSSH(ctx2, fmt.Sprintf("sudo -n systemctl %s '%s'", act, p.ServiceName))
				cancel2()
				if rErr != nil {
					errMsg = strings.TrimSpace(stderr + " " + rErr.Error())
				} else {
					remediated = true
					compliant = true
					actual = p.DesiredState
				}
			}
			results = append(results, checkResult{
				HostID:      sn.Host.ID,
				HostName:    sn.Host.Name,
				ServiceName: p.ServiceName,
				Desired:     p.DesiredState,
				Actual:      actual,
				Compliant:   compliant,
				Remediated:  remediated,
				Error:       errMsg,
			})
		}
	}
	if req.Enforce {
		s.authSvc.RecordAudit(r.Context(), actor, "fleet.service_policy.enforce", "fleet", "services", "success", map[string]any{"checks": len(results)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// --- HO07 Fleet-Wide Centralized Firewall Rules ---

type fleetFirewallRule struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Direction  string `json:"direction"`
	Action     string `json:"action"`
	Protocol   string `json:"protocol"`
	Port       string `json:"port"`
	SourceCIDR string `json:"source_cidr"`
	Comment    string `json:"comment"`
	Enabled    bool   `json:"enabled"`
}

func (s *Server) handleListFleetFirewallRules(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, direction, action, protocol, port, source_cidr, comment, enabled
		FROM fleet_firewall_rules ORDER BY created_at ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []fleetFirewallRule{}
	for rows.Next() {
		var rItem fleetFirewallRule
		var enInt int
		if rows.Scan(&rItem.ID, &rItem.Name, &rItem.Direction, &rItem.Action, &rItem.Protocol, &rItem.Port, &rItem.SourceCIDR, &rItem.Comment, &enInt) == nil {
			rItem.Enabled = enInt != 0
			out = append(out, rItem)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}

func (s *Server) handleCreateFleetFirewallRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var rule fleetFirewallRule
	if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rule.Name = strings.TrimSpace(rule.Name)
	rule.Port = strings.TrimSpace(rule.Port)
	rule.SourceCIDR = strings.TrimSpace(rule.SourceCIDR)
	if rule.Name == "" {
		writeError(w, http.StatusBadRequest, "rule name is required")
		return
	}
	if rule.Direction != "out" {
		rule.Direction = "in"
	}
	if rule.Action != "deny" {
		rule.Action = "allow"
	}
	if rule.Protocol != "udp" && rule.Protocol != "any" {
		rule.Protocol = "tcp"
	}
	if rule.Port != "" && !reSafePort.MatchString(rule.Port) {
		writeError(w, http.StatusBadRequest, "invalid port (use e.g. 22, 443, or 8000:8100)")
		return
	}
	if rule.SourceCIDR != "" && !reSafeCIDR.MatchString(rule.SourceCIDR) {
		writeError(w, http.StatusBadRequest, "invalid source_cidr")
		return
	}
	idHex, _ := crypto.RandomHex(6)
	rule.ID = "ffw-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO fleet_firewall_rules (id, name, direction, action, protocol, port, source_cidr, comment, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)
	`, rule.ID, rule.Name, rule.Direction, rule.Action, rule.Protocol, rule.Port, rule.SourceCIDR, rule.Comment)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "fleet.firewall.create", "firewall_rule", rule.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": rule.ID})
}

func (s *Server) handleDeleteFleetFirewallRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM fleet_firewall_rules WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func buildUFWCommand(rule fleetFirewallRule) string {
	parts := []string{"sudo -n ufw", rule.Action, rule.Direction}
	if rule.SourceCIDR != "" {
		parts = append(parts, "from", rule.SourceCIDR)
	} else {
		parts = append(parts, "from any")
	}
	if rule.Port != "" {
		parts = append(parts, "to any port", rule.Port)
	}
	if rule.Protocol != "any" {
		parts = append(parts, "proto", rule.Protocol)
	}
	safeComment := regexp.MustCompile(`[^a-zA-Z0-9 _.-]`).ReplaceAllString(rule.Name, "")
	if safeComment != "" {
		parts = append(parts, fmt.Sprintf("comment 'IC:%s'", safeComment))
	}
	return strings.Join(parts, " ")
}

func (s *Server) handleEnforceFleetFirewall(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostIDs []string `json:"host_ids"`
		DryRun  bool     `json:"dry_run"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, direction, action, protocol, port, source_cidr, comment
		FROM fleet_firewall_rules WHERE enabled = 1 ORDER BY created_at ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var rules []fleetFirewallRule
	for rows.Next() {
		var rItem fleetFirewallRule
		if rows.Scan(&rItem.ID, &rItem.Name, &rItem.Direction, &rItem.Action, &rItem.Protocol, &rItem.Port, &rItem.SourceCIDR, &rItem.Comment) == nil {
			rItem.Enabled = true
			rules = append(rules, rItem)
		}
	}
	rows.Close()

	var ufwCmds, fwdCmds, nftCmds []string
	for _, rule := range rules {
		ufwCmds = append(ufwCmds, buildUFWCommand(rule))
		fwdCmds = append(fwdCmds, buildFirewalldCommand(rule))
		nftCmds = append(nftCmds, buildNFTCommand(rule))
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{
			"dry_run":  true,
			"commands": ufwCmds,
			"by_backend": map[string][]string{
				"ufw":       ufwCmds,
				"firewalld": fwdCmds,
				"nftables":  nftCmds,
			},
		})
		return
	}

	snaps, _ := s.collector.GetAllSnapshots(r.Context())
	targetSet := map[string]bool{}
	for _, h := range req.HostIDs {
		targetSet[h] = true
	}

	type hostOutcome struct {
		HostID   string `json:"host_id"`
		HostName string `json:"host_name"`
		Applied  int    `json:"applied"`
		Status   string `json:"status"`
		Error    string `json:"error,omitempty"`
	}
	outcomes := []hostOutcome{}
	for _, sn := range snaps {
		if len(targetSet) > 0 && !targetSet[sn.Host.ID] {
			continue
		}
		exec, eErr := s.getSSHExecutor(r.Context(), sn.Host.ID)
		if eErr != nil {
			continue
		}
		if len(rules) == 0 {
			outcomes = append(outcomes, hostOutcome{HostID: sn.Host.ID, HostName: sn.Host.Name, Applied: 0, Status: "no_rules"})
			continue
		}
		script := fmt.Sprintf(`
if command -v ufw >/dev/null 2>&1 && (sudo -n ufw status 2>/dev/null | grep -qi "Status: active"); then
  %s
elif command -v firewall-cmd >/dev/null 2>&1 && (sudo -n firewall-cmd --state 2>/dev/null | grep -qi "running"); then
  %s
elif command -v nft >/dev/null 2>&1; then
  %s
elif command -v ufw >/dev/null 2>&1; then
  %s
else
  echo 'No supported firewall (ufw, firewalld, nftables) found' >&2; exit 2
fi
`, strings.Join(ufwCmds, " && "), strings.Join(fwdCmds, " && "), strings.Join(nftCmds, " && "), strings.Join(ufwCmds, " && "))
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		_, stderr, runErr := exec.ExecHostSSH(ctx, script)
		cancel()
		if runErr != nil {
			outcomes = append(outcomes, hostOutcome{
				HostID:   sn.Host.ID,
				HostName: sn.Host.Name,
				Applied:  0,
				Status:   "failed",
				Error:    strings.TrimSpace(stderr + " " + runErr.Error()),
			})
		} else {
			outcomes = append(outcomes, hostOutcome{
				HostID:   sn.Host.ID,
				HostName: sn.Host.Name,
				Applied:  len(rules),
				Status:   "enforced",
			})
		}
	}
	s.authSvc.RecordAudit(r.Context(), actor, "fleet.firewall.enforce", "fleet", "firewall", "success", map[string]any{"hosts": len(outcomes), "rules": len(rules)})
	writeJSON(w, http.StatusOK, map[string]any{"outcomes": outcomes, "commands": ufwCmds})
}

// --- HO09 & HO10: Redfish Boot Override, Firmware Inventory/Update & Power History ---

func (s *Server) loadRedfishConfig(ctx context.Context, id string) (integrations.ClientConfig, error) {
	var kind, endpoint, username, caPEM string
	var secEnc sql.NullString
	var skipVerify int
	err := s.db.QueryRowContext(ctx, `
		SELECT kind, endpoint_url, username, encrypted_secret, ca_cert_pem, tls_skip_verify
		FROM enterprise_integrations WHERE id = ?
	`, id).Scan(&kind, &endpoint, &username, &secEnc, &caPEM, &skipVerify)
	if err != nil {
		return integrations.ClientConfig{}, fmt.Errorf("integration not found")
	}
	if kind != "redfish" {
		return integrations.ClientConfig{}, fmt.Errorf("integration %s is not a Redfish BMC", id)
	}
	secret := ""
	if secEnc.Valid && secEnc.String != "" {
		if plain, decErr := s.vault.Decrypt(secEnc.String); decErr == nil {
			secret = string(plain)
		}
	}
	return integrations.ClientConfig{
		EndpointURL:   endpoint,
		Username:      username,
		Secret:        secret,
		CACertPEM:     caPEM,
		TLSSkipVerify: skipVerify != 0,
	}, nil
}

func (s *Server) handleRedfishBootOverride(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Target  string `json:"target"`  // Pxe, Cd, Usb, Hdd, BiosSetup, None
		Enabled string `json:"enabled"` // Once, Continuous, Disabled
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	cfg, err := s.loadRedfishConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := integrations.RedfishSetBootOverride(r.Context(), cfg, req.Target, req.Enabled); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "redfish.boot_override", "integration", id, "success", map[string]any{"target": req.Target, "enabled": req.Enabled})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated", "target": req.Target, "enabled": req.Enabled})
}

func (s *Server) handleRedfishFirmwareInventory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, err := s.loadRedfishConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := integrations.RedfishFirmwareInventory(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"firmware": items})
}

func (s *Server) handleRedfishFirmwareUpdate(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		ImageURI string `json:"image_uri"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	cfg, err := s.loadRedfishConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := integrations.RedfishSimpleUpdate(r.Context(), cfg, req.ImageURI); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "redfish.firmware.update", "integration", id, "success", map[string]any{"image_uri": req.ImageURI})
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "submitted"})
}

func (s *Server) handleRedfishSamplePower(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, err := s.loadRedfishConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	watts, err := integrations.RedfishSamplePowerWatts(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `INSERT INTO metric_samples_power (integration_id, watts) VALUES (?, ?)`, id, watts)
	writeJSON(w, http.StatusOK, map[string]any{"watts": watts, "ts": time.Now().UTC()})
}

func (s *Server) handleRedfishPowerHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT ts, watts FROM metric_samples_power
		WHERE integration_id = ?
		ORDER BY ts DESC LIMIT 200
	`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type point struct {
		TS    time.Time `json:"ts"`
		Watts float64   `json:"watts"`
	}
	pts := []point{}
	var sum float64
	for rows.Next() {
		var p point
		if rows.Scan(&p.TS, &p.Watts) == nil {
			pts = append(pts, p)
			sum += p.Watts
		}
	}
	// Reverse to chronological order
	for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
		pts[i], pts[j] = pts[j], pts[i]
	}
	avgWatts := 0.0
	if len(pts) > 0 {
		avgWatts = sum / float64(len(pts))
	}
	monthlyKWh := math.Round((avgWatts*24*30/1000.0)*10) / 10
	// Default EU average grid intensity ~0.28 kg CO2/kWh and 0.25 EUR/kWh
	monthlyCO2Kg := math.Round((monthlyKWh*0.28)*10) / 10
	monthlyCostEUR := math.Round((monthlyKWh*0.25)*100) / 100
	writeJSON(w, http.StatusOK, map[string]any{
		"samples":          pts,
		"avg_watts":        math.Round(avgWatts*10) / 10,
		"monthly_kwh":      monthlyKWh,
		"monthly_co2_kg":   monthlyCO2Kg,
		"monthly_cost_eur": monthlyCostEUR,
	})
}

// --- CL10: Dqlite Cluster Quorum Loss Emergency Recovery ---

func (s *Server) handleClusterQuorumStatus(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	exec, err := s.getSSHExecutor(r.Context(), hostID)
	runbook := []string{
		"1. On ALL surviving cluster nodes: sudo systemctl stop incus.service incus.socket",
		"2. On ONE chosen surviving database node: sudo incus admin cluster recover-from-quorum-loss",
		"3. Start the chosen leader first: sudo systemctl start incus.socket incus.service",
		"4. Start all remaining surviving nodes: sudo systemctl start incus.socket incus.service",
		"5. Remove permanently lost members: sudo incus admin cluster remove <dead-node> --force",
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ssh_supported": false,
			"runbook":       runbook,
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, stderr, _ := exec.ExecHostSSH(ctx, `sudo -n incus admin cluster list-database 2>&1 || true`)
	writeJSON(w, http.StatusOK, map[string]any{
		"ssh_supported":   true,
		"database_output": strings.TrimSpace(out + "\n" + stderr),
		"runbook":         runbook,
	})
}

func (s *Server) handleClusterQuorumRecover(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	leaderHostID := r.PathValue("id")
	var req struct {
		Confirmation      string   `json:"confirmation"` // must equal "RECOVER-QUORUM"
		SurvivingHostIDs  []string `json:"surviving_host_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Confirmation != "RECOVER-QUORUM" {
		writeError(w, http.StatusBadRequest, "confirmation must exactly equal 'RECOVER-QUORUM'")
		return
	}
	leaderExec, err := s.getSSHExecutor(r.Context(), leaderHostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var logs []string
	// Step 1: Stop incus on other surviving hosts first
	otherExecs := []incus.HostSSHExecutor{}
	for _, hID := range req.SurvivingHostIDs {
		if hID == "" || hID == leaderHostID {
			continue
		}
		if ex, eErr := s.getSSHExecutor(r.Context(), hID); eErr == nil {
			otherExecs = append(otherExecs, ex)
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			_, stderr, sErr := ex.ExecHostSSH(ctx, "sudo -n systemctl stop incus.service incus.socket")
			cancel()
			if sErr != nil {
				logs = append(logs, fmt.Sprintf("[%s] stop warning: %s %v", hID, strings.TrimSpace(stderr), sErr))
			} else {
				logs = append(logs, fmt.Sprintf("[%s] stopped incus.service & incus.socket", hID))
			}
		}
	}

	// Step 2: Stop incus on leader, run recover-from-quorum-loss, and start leader
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	out, stderr, recErr := leaderExec.ExecHostSSH(ctx,
		"sudo -n systemctl stop incus.service incus.socket && sudo -n incus admin cluster recover-from-quorum-loss --force-local 2>&1 || sudo -n incus admin cluster recover-from-quorum-loss 2>&1; sudo -n systemctl start incus.socket incus.service",
	)
	logs = append(logs, "[leader] "+strings.TrimSpace(out+" "+stderr))

	// Step 3: Start incus on other surviving nodes
	for i, ex := range otherExecs {
		ctx2, cancel2 := context.WithTimeout(r.Context(), 15*time.Second)
		_, stderr2, sErr := ex.ExecHostSSH(ctx2, "sudo -n systemctl start incus.socket incus.service")
		cancel2()
		if sErr != nil {
			logs = append(logs, fmt.Sprintf("[node-%d] start warning: %s %v", i+1, strings.TrimSpace(stderr2), sErr))
		} else {
			logs = append(logs, fmt.Sprintf("[node-%d] started incus.socket & incus.service", i+1))
		}
	}

	status := "success"
	if recErr != nil {
		status = "failed"
	}
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.quorum.recover", "host", leaderHostID, status, nil)
	if recErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": recErr.Error(), "logs": logs})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "recovered", "logs": logs})
}

// --- GP02: PCI / GPU Hardware Profile Groups ---

func (s *Server) handleListHardwareProfiles(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	profiles, err := conn.ListProfiles(r.Context(), project)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	hwProfiles := []incus.Profile{}
	for _, p := range profiles {
		hasHW := false
		for _, dev := range p.Devices {
			if dev["type"] == "pci" || dev["type"] == "gpu" || dev["type"] == "usb" {
				hasHW = true
				break
			}
		}
		if hasHW {
			hwProfiles = append(hwProfiles, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": hwProfiles})
}

func (s *Server) handleCreateHardwareProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Project     string `json:"project"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Devices     []struct {
			Name    string `json:"name"`
			Type    string `json:"type"` // "pci" or "gpu"
			Address string `json:"address"`
		} `json:"devices"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Devices) == 0 {
		writeError(w, http.StatusBadRequest, "profile name and at least one pci/gpu device are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	pm, ok := conn.(incus.ProfileManager)
	if !ok {
		writeError(w, http.StatusBadRequest, "connector does not support profile creation")
		return
	}
	devMap := map[string]map[string]string{}
	for i, d := range req.Devices {
		devName := strings.TrimSpace(d.Name)
		if devName == "" {
			devName = fmt.Sprintf("hw-%d", i+1)
		}
		if d.Type == "gpu" {
			devMap[devName] = map[string]string{"type": "gpu", "pci": strings.TrimSpace(d.Address)}
		} else {
			devMap[devName] = map[string]string{"type": "pci", "address": strings.TrimSpace(d.Address)}
		}
	}
	if err := pm.CreateProfile(r.Context(), req.Project, req.Name, req.Description, map[string]string{}, devMap); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "hardware_profile.create", "profile", hostID+"/"+req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"name": req.Name})
}

func (s *Server) handleDeleteHardwareProfile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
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
	pm, ok := conn.(incus.ProfileManager)
	if !ok {
		writeError(w, http.StatusBadRequest, "connector does not support profile deletion")
		return
	}
	if err := pm.DeleteProfile(r.Context(), project, name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "hardware_profile.delete", "profile", hostID+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
