package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/notifications"
)

// --- Feature 5: Monthly Traffic Quotas (GB/TB) & NAT Port Forwarding ---

type trafficQuotaView struct {
	ID            string    `json:"id"`
	HostID        string    `json:"host_id"`
	Project       string    `json:"project"`
	InstanceName  string    `json:"instance_name"`
	MonthlyGB     int64     `json:"monthly_gb"`
	Direction     string    `json:"direction"`
	Action        string    `json:"action"`
	ThrottleMbit  int       `json:"throttle_mbit"`
	WarnPercent   int       `json:"warn_percent"`
	Month         string    `json:"month"`
	RxGB          float64   `json:"rx_gb"`
	TxGB          float64   `json:"tx_gb"`
	UsedGB        float64   `json:"used_gb"`
	UsedPercent   float64   `json:"used_percent"`
	Status        string    `json:"status"` // ok | warning | exceeded
	EnforcedMonth string    `json:"enforced_month"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Server) computeInstanceMonthlyTrafficGB(ctx context.Context, month, hostID, project, instanceName string) (rxGB, txGB float64) {
	// 1. Check accumulated traffic_usage table (e.g., persisted counters or simulated usage).
	var rxB, txB float64
	if err := s.db.QueryRowContext(ctx, `SELECT rx_bytes, tx_bytes FROM traffic_usage WHERE month=? AND host_id=? AND project=? AND instance_name=?`,
		month, hostID, project, instanceName).Scan(&rxB, &txB); err == nil {
		rxGB += rxB / (1024 * 1024 * 1024)
		txGB += txB / (1024 * 1024 * 1024)
	}
	// 2. Integrate live metric_samples_instance (net_rx_bps / net_tx_bps) for the current calendar month.
	startOfMonth, err := time.Parse("2006-01", month)
	if err == nil {
		var sumRx, sumTx float64
		if err := s.db.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(net_rx_bps), 0), COALESCE(SUM(net_tx_bps), 0)
			FROM metric_samples_instance
			WHERE host_id=? AND project=? AND instance_name=? AND ts >= ?
		`, hostID, project, instanceName, startOfMonth.Unix()).Scan(&sumRx, &sumTx); err == nil {
			// Each sample represents ~15s poll interval (bytes/sec * 15s).
			rxGB += (sumRx * 15.0) / (1024 * 1024 * 1024)
			txGB += (sumTx * 15.0) / (1024 * 1024 * 1024)
		}
	}
	return math.Round(rxGB*1000) / 1000, math.Round(txGB*1000) / 1000
}

func (s *Server) handleListTrafficQuotas(w http.ResponseWriter, r *http.Request) {
	month := time.Now().UTC().Format("2006-01")
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, instance_name, monthly_gb, direction, action, throttle_mbit, warn_percent, enforced_month, created_at
		FROM traffic_quotas ORDER BY host_id ASC, instance_name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []trafficQuotaView{}
	for rows.Next() {
		var q trafficQuotaView
		if rows.Scan(&q.ID, &q.HostID, &q.Project, &q.InstanceName, &q.MonthlyGB, &q.Direction, &q.Action, &q.ThrottleMbit, &q.WarnPercent, &q.EnforcedMonth, &q.CreatedAt) == nil {
			q.Month = month
			q.RxGB, q.TxGB = s.computeInstanceMonthlyTrafficGB(r.Context(), month, q.HostID, q.Project, q.InstanceName)
			switch q.Direction {
			case "egress":
				q.UsedGB = q.TxGB
			case "ingress":
				q.UsedGB = q.RxGB
			default:
				q.UsedGB = math.Round((q.RxGB+q.TxGB)*1000) / 1000
			}
			if q.MonthlyGB > 0 {
				q.UsedPercent = math.Round((q.UsedGB/float64(q.MonthlyGB))*1000) / 10
			}
			q.Status = "ok"
			if q.UsedPercent >= 100 {
				q.Status = "exceeded"
			} else if q.UsedPercent >= float64(q.WarnPercent) {
				q.Status = "warning"
			}
			out = append(out, q)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"month": month, "quotas": out})
}

func (s *Server) handleSaveTrafficQuota(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		MonthlyGB    int64  `json:"monthly_gb"`
		Direction    string `json:"direction"`
		Action       string `json:"action"`
		ThrottleMbit int    `json:"throttle_mbit"`
		WarnPercent  int    `json:"warn_percent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	if req.HostID == "" || req.InstanceName == "" || req.MonthlyGB <= 0 {
		writeError(w, http.StatusBadRequest, "host_id, instance_name, and monthly_gb > 0 are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.Direction != "egress" && req.Direction != "ingress" {
		req.Direction = "both"
	}
	if req.Action != "stop" && req.Action != "throttle" {
		req.Action = "warn"
	}
	if req.ThrottleMbit <= 0 {
		req.ThrottleMbit = 10
	}
	if req.WarnPercent <= 0 || req.WarnPercent >= 100 {
		req.WarnPercent = 80
	}

	id, _ := crypto.RandomHex(8)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO traffic_quotas (id, host_id, project, instance_name, monthly_gb, direction, action, throttle_mbit, warn_percent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_id, project, instance_name) DO UPDATE SET
			monthly_gb=excluded.monthly_gb,
			direction=excluded.direction,
			action=excluded.action,
			throttle_mbit=excluded.throttle_mbit,
			warn_percent=excluded.warn_percent
	`, id, req.HostID, req.Project, req.InstanceName, req.MonthlyGB, req.Direction, req.Action, req.ThrottleMbit, req.WarnPercent)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "traffic.quota.save", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"monthly_gb": req.MonthlyGB,
		"action":     req.Action,
	})
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "monthly_gb": req.MonthlyGB, "action": req.Action})
}

func (s *Server) handleDeleteTrafficQuota(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM traffic_quotas WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "traffic.quota.delete", "traffic_quota", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleEvaluateTrafficQuotas(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		// Optional: inject test/recorded usage bytes for a specific instance before evaluation
		HostID       string  `json:"host_id"`
		Project      string  `json:"project"`
		InstanceName string  `json:"instance_name"`
		AddGB        float64 `json:"add_gb"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	month := time.Now().UTC().Format("2006-01")
	if req.HostID != "" && req.InstanceName != "" && req.AddGB > 0 {
		if req.Project == "" {
			req.Project = "default"
		}
		bytesAdd := req.AddGB * 1024 * 1024 * 1024
		_, _ = s.db.ExecContext(r.Context(), `
			INSERT INTO traffic_usage (month, host_id, project, instance_name, rx_bytes, tx_bytes, last_ts)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(month, host_id, project, instance_name) DO UPDATE SET
				rx_bytes = traffic_usage.rx_bytes + excluded.rx_bytes,
				tx_bytes = traffic_usage.tx_bytes + excluded.tx_bytes,
				last_ts = excluded.last_ts
		`, month, req.HostID, req.Project, req.InstanceName, bytesAdd*0.3, bytesAdd*0.7, time.Now().Unix())
	}

	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, host_id, project, instance_name, monthly_gb, direction, action, throttle_mbit, warn_percent, enforced_month, warned_month
		FROM traffic_quotas
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	type evalAction struct {
		Instance string  `json:"instance"`
		UsedGB   float64 `json:"used_gb"`
		LimitGB  int64   `json:"limit_gb"`
		Outcome  string  `json:"outcome"`
	}
	actions := []evalAction{}

	for rows.Next() {
		var id, hostID, project, instName, dir, action, enfMonth, warnMonth string
		var limitGB int64
		var throttleMbit, warnPct int
		if rows.Scan(&id, &hostID, &project, &instName, &limitGB, &dir, &action, &throttleMbit, &warnPct, &enfMonth, &warnMonth) != nil {
			continue
		}
		rxGB, txGB := s.computeInstanceMonthlyTrafficGB(r.Context(), month, hostID, project, instName)
		used := rxGB + txGB
		if dir == "egress" {
			used = txGB
		} else if dir == "ingress" {
			used = rxGB
		}
		pct := (used / float64(limitGB)) * 100.0
		outcome := "ok"

		if pct >= 100.0 && enfMonth != month {
			outcome = "enforced:" + action
			conn, _, cErr := s.collector.GetConnector(r.Context(), hostID)
			if cErr == nil {
				switch action {
				case "stop":
					if op, sErr := conn.UpdateInstanceState(r.Context(), project, instName, "stop", true, 30); sErr == nil && op != nil && op.ID != "" {
						_, _ = conn.WaitOperation(r.Context(), op.ID)
					}
				case "throttle":
					rate := fmt.Sprintf("%dMbit", throttleMbit)
					_, _ = conn.UpdateInstanceConfig(r.Context(), project, instName, incus.InstanceConfigPatch{
						Config: map[string]string{
							"user.incuscenter.traffic_throttled": rate,
						},
					})
				}
			}
			_, _ = s.db.ExecContext(r.Context(), `UPDATE traffic_quotas SET enforced_month=? WHERE id=?`, month, id)
			if s.notif != nil {
				_ = s.notif.Notify(r.Context(), notifications.EventInput{
					Category:     "alerts",
					Severity:     "critical",
					Title:        fmt.Sprintf("Traffic quota exceeded: %s (%.1f / %d GB)", instName, used, limitGB),
					Message:      fmt.Sprintf("Monthly traffic quota enforced with action=%s for %s/%s.", action, hostID, instName),
					HostID:       hostID,
					ResourceType: "instance",
					ResourceName: instName,
				})
			}
		} else if pct >= float64(warnPct) && warnMonth != month {
			outcome = "warned"
			_, _ = s.db.ExecContext(r.Context(), `UPDATE traffic_quotas SET warned_month=? WHERE id=?`, month, id)
			if s.notif != nil {
				_ = s.notif.Notify(r.Context(), notifications.EventInput{
					Category:     "alerts",
					Severity:     "warning",
					Title:        fmt.Sprintf("Traffic quota warning: %s (%.1f%%)", instName, pct),
					Message:      fmt.Sprintf("Instance %s used %.2f GB of %d GB monthly allowance.", instName, used, limitGB),
					HostID:       hostID,
					ResourceType: "instance",
					ResourceName: instName,
				})
			}
		}
		actions = append(actions, evalAction{Instance: hostID + "/" + instName, UsedGB: math.Round(used*100) / 100, LimitGB: limitGB, Outcome: outcome})
	}
	s.authSvc.RecordAudit(r.Context(), actor, "traffic.evaluate", "fleet", month, "success", map[string]any{"evaluated": len(actions)})
	writeJSON(w, http.StatusOK, map[string]any{"month": month, "evaluated": len(actions), "actions": actions})
}

// --- NAT Port Forwarding (Incus native proxy device) ---

type portForwardRecord struct {
	ID            string    `json:"id"`
	HostID        string    `json:"host_id"`
	Project       string    `json:"project"`
	InstanceName  string    `json:"instance_name"`
	Protocol      string    `json:"protocol"`
	HostPort      int       `json:"host_port"`
	GuestPort     int       `json:"guest_port"`
	ListenAddress string    `json:"listen_address"`
	Description   string    `json:"description"`
	DeviceName    string    `json:"device_name"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Server) handleListPortForwards(w http.ResponseWriter, r *http.Request) {
	hostFilter := strings.TrimSpace(r.URL.Query().Get("host_id"))
	instFilter := strings.TrimSpace(r.URL.Query().Get("instance_name"))

	q := `SELECT id, host_id, project, instance_name, protocol, host_port, guest_port, listen_address, description, device_name, created_at FROM port_forwards`
	var conds []string
	var args []any
	if hostFilter != "" {
		conds = append(conds, "host_id = ?")
		args = append(args, hostFilter)
	}
	if instFilter != "" {
		conds = append(conds, "instance_name = ?")
		args = append(args, instFilter)
	}
	if len(conds) > 0 {
		q += " WHERE " + strings.Join(conds, " AND ")
	}
	q += " ORDER BY host_id ASC, host_port ASC"

	rows, err := s.db.QueryContext(r.Context(), q, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []portForwardRecord{}
	for rows.Next() {
		var rec portForwardRecord
		if rows.Scan(&rec.ID, &rec.HostID, &rec.Project, &rec.InstanceName, &rec.Protocol, &rec.HostPort, &rec.GuestPort, &rec.ListenAddress, &rec.Description, &rec.DeviceName, &rec.CreatedAt) == nil {
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"forwards": out})
}

func (s *Server) handleCreatePortForward(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID        string `json:"host_id"`
		Project       string `json:"project"`
		InstanceName  string `json:"instance_name"`
		Protocol      string `json:"protocol"`
		ListenAddress string `json:"listen_address"`
		HostPort      int    `json:"host_port"`
		GuestPort     int    `json:"guest_port"`
		Description   string `json:"description"`
		PreserveSrcIP bool   `json:"preserve_src_ip"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	req.Protocol = strings.ToLower(strings.TrimSpace(req.Protocol))
	if req.Protocol != "udp" {
		req.Protocol = "tcp"
	}
	if req.ListenAddress == "" {
		req.ListenAddress = "0.0.0.0"
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.HostID == "" || req.InstanceName == "" || req.HostPort < 1 || req.HostPort > 65535 || req.GuestPort < 1 || req.GuestPort > 65535 {
		writeError(w, http.StatusBadRequest, "host_id, instance_name, and valid host_port/guest_port (1-65535) are required")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	devName := fmt.Sprintf("fwd-%s-%d", req.Protocol, req.HostPort)
	proxyDev := map[string]string{
		"type":    "proxy",
		"listen":  fmt.Sprintf("%s:%s:%d", req.Protocol, req.ListenAddress, req.HostPort),
		"connect": fmt.Sprintf("%s:127.0.0.1:%d", req.Protocol, req.GuestPort),
	}
	if req.PreserveSrcIP {
		// Incus native DNAT mode preserves the real client source IP when the instance has an IPv4 address.
		if inst, iErr := conn.GetInstance(r.Context(), req.Project, req.InstanceName); iErr == nil && inst != nil && inst.State != nil {
			for _, netIf := range inst.State.Network {
				for _, addr := range netIf.Addresses {
					if addr.Family == "inet" && addr.Scope == "global" && addr.Address != "" {
						proxyDev["connect"] = fmt.Sprintf("%s:%s:%d", req.Protocol, addr.Address, req.GuestPort)
						proxyDev["nat"] = "true"
						break
					}
				}
			}
		}
	}

	if _, err := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, incus.InstanceConfigPatch{
		Devices: map[string]map[string]string{devName: proxyDev},
	}); err != nil {
		writeError(w, http.StatusBadGateway, "attach Incus proxy device: "+err.Error())
		return
	}

	id, _ := crypto.RandomHex(8)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO port_forwards (id, host_id, project, instance_name, protocol, host_port, guest_port, listen_address, description, device_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.HostID, req.Project, req.InstanceName, req.Protocol, req.HostPort, req.GuestPort, req.ListenAddress, strings.TrimSpace(req.Description), devName)
	if err != nil {
		// Rollback proxy device if DB uniqueness fails
		_, _ = conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, incus.InstanceConfigPatch{RemoveDevices: []string{devName}})
		writeError(w, http.StatusConflict, "port forward already exists on this host/port: "+err.Error())
		return
	}

	s.authSvc.RecordAudit(r.Context(), actor, "network.port_forward.create", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"device": devName,
		"listen": proxyDev["listen"],
		"target": proxyDev["connect"],
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":          id,
		"device_name": devName,
		"listen":      proxyDev["listen"],
		"connect":     proxyDev["connect"],
	})
}

func (s *Server) handleDeletePortForward(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var hostID, project, instName, devName string
	if err := s.db.QueryRowContext(r.Context(), `SELECT host_id, project, instance_name, device_name FROM port_forwards WHERE id = ?`, id).
		Scan(&hostID, &project, &instName, &devName); err != nil {
		writeError(w, http.StatusNotFound, "port forward not found")
		return
	}
	if conn, _, err := s.collector.GetConnector(r.Context(), hostID); err == nil {
		_, _ = conn.UpdateInstanceConfig(r.Context(), project, instName, incus.InstanceConfigPatch{
			RemoveDevices: []string{devName},
		})
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM port_forwards WHERE id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "network.port_forward.delete", "instance", hostID+"/"+project+"/"+instName, "success", map[string]any{"device": devName})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
