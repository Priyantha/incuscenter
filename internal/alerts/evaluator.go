// Package alerts evaluates threshold/duration alert rules (AL04–AL06),
// preserves acknowledgement state, and dispatches bounded webhook notifications.
package alerts

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
)

// Rule defines an alert condition with duration hysteresis (AL04).
type Rule struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Metric      string    `json:"metric"` // host_unreachable, host_cpu_pct, host_mem_pct, storage_pool_pct, instance_stopped
	Threshold   float64   `json:"threshold"`
	DurationSec int       `json:"duration_sec"`
	Severity    string    `json:"severity"` // warning, critical
	WebhookURL  string    `json:"webhook_url"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

// Event represents an active, acknowledged, or resolved alert incident (AL05).
type Event struct {
	ID         string     `json:"id"`
	RuleID     string     `json:"rule_id"`
	RuleName   string     `json:"rule_name,omitempty"`
	HostID     string     `json:"host_id"`
	TargetName string     `json:"target_name"`
	Severity   string     `json:"severity"`
	Status     string     `json:"status"` // firing, acknowledged, resolved
	Message    string     `json:"message"`
	ValueStr   string     `json:"value_str"`
	FiredAt    time.Time  `json:"fired_at"`
	AckedBy    string     `json:"acked_by,omitempty"`
	AckedAt    *time.Time `json:"acked_at,omitempty"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

// Evaluator runs periodically against collected host snapshots.
type Evaluator struct {
	db      *sql.DB
	http    *http.Client
	mu      sync.Mutex
	breach  map[string]time.Time // "ruleID|hostID|target" -> first breached timestamp
	onAlert func(ctx context.Context, ev Event)
}

// SetOnAlert registers a callback invoked whenever an alert fires or resolves.
func (e *Evaluator) SetOnAlert(fn func(ctx context.Context, ev Event)) {
	e.mu.Lock()
	e.onAlert = fn
	e.mu.Unlock()
}

// NewEvaluator creates an alert Evaluator backed by SQLite.
func NewEvaluator(db *sql.DB) *Evaluator {
	return &Evaluator{
		db:     db,
		http:   &http.Client{Timeout: 5 * time.Second},
		breach: make(map[string]time.Time),
	}
}

// SeedDefaultRules inserts sensible baseline rules if alert_rules is empty.
func (e *Evaluator) SeedDefaultRules(ctx context.Context) error {
	var count int
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM alert_rules`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	defaults := []Rule{
		{ID: "rule-host-down", Name: "Host Unreachable", Metric: "host_unreachable", Threshold: 1, DurationSec: 30, Severity: "critical", Enabled: true},
		{ID: "rule-zfs-80", Name: "Storage Pool Usage >= 80%", Metric: "storage_pool_pct", Threshold: 80, DurationSec: 60, Severity: "critical", Enabled: true},
		{ID: "rule-mem-90", Name: "Host Memory Usage >= 90%", Metric: "host_mem_pct", Threshold: 90, DurationSec: 120, Severity: "warning", Enabled: true},
	}
	for _, r := range defaults {
		if _, err := e.CreateRule(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

func (e *Evaluator) ListRules(ctx context.Context) ([]Rule, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, name, metric, threshold, duration_sec, severity, webhook_url, enabled, created_at
		FROM alert_rules ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var r Rule
		var en int
		if err := rows.Scan(&r.ID, &r.Name, &r.Metric, &r.Threshold, &r.DurationSec, &r.Severity, &r.WebhookURL, &en, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Enabled = en == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (e *Evaluator) CreateRule(ctx context.Context, r Rule) (*Rule, error) {
	if r.ID == "" {
		id, _ := crypto.RandomHex(6)
		r.ID = "rule-" + id
	}
	if r.DurationSec < 0 {
		r.DurationSec = 60
	}
	if r.Severity == "" {
		r.Severity = "warning"
	}
	en := 0
	if r.Enabled {
		en = 1
	}
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO alert_rules (id, name, metric, threshold, duration_sec, severity, webhook_url, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, r.ID, r.Name, r.Metric, r.Threshold, r.DurationSec, r.Severity, r.WebhookURL, en)
	if err != nil {
		return nil, err
	}
	r.CreatedAt = time.Now().UTC()
	return &r, nil
}

func (e *Evaluator) DeleteRule(ctx context.Context, id string) error {
	_, err := e.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
	return err
}

func (e *Evaluator) ListEvents(ctx context.Context, limit int) ([]Event, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := e.db.QueryContext(ctx, `
		SELECT e.id, e.rule_id, COALESCE(r.name, ''), e.host_id, e.target_name, e.severity,
		       e.status, e.message, e.value_str, e.fired_at, e.acked_by, e.acked_at, e.resolved_at
		FROM alert_events e
		LEFT JOIN alert_rules r ON r.id = e.rule_id
		ORDER BY CASE WHEN e.status = 'firing' THEN 0 WHEN e.status = 'acknowledged' THEN 1 ELSE 2 END, e.fired_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Event
	for rows.Next() {
		var ev Event
		var ackAt, resAt sql.NullTime
		if err := rows.Scan(&ev.ID, &ev.RuleID, &ev.RuleName, &ev.HostID, &ev.TargetName, &ev.Severity,
			&ev.Status, &ev.Message, &ev.ValueStr, &ev.FiredAt, &ev.AckedBy, &ackAt, &resAt); err != nil {
			return nil, err
		}
		if ackAt.Valid {
			t := ackAt.Time
			ev.AckedAt = &t
		}
		if resAt.Valid {
			t := resAt.Time
			ev.ResolvedAt = &t
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Acknowledge marks a firing alert as acknowledged without hiding the ongoing condition (AL05).
func (e *Evaluator) Acknowledge(ctx context.Context, eventID, username string) error {
	now := time.Now().UTC()
	_, err := e.db.ExecContext(ctx, `
		UPDATE alert_events SET status = 'acknowledged', acked_by = ?, acked_at = ?
		WHERE id = ? AND status = 'firing'
	`, username, now, eventID)
	return err
}

// Evaluate checks all enabled rules against the latest snapshots.
func (e *Evaluator) Evaluate(ctx context.Context, snapshots []collector.HostSnapshot) {
	rules, err := e.ListRules(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()

	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		for _, snap := range snapshots {
			switch rule.Metric {
			case "host_unreachable":
				breached := snap.Host.Status == "unreachable"
				e.processSignal(ctx, rule, snap.Host.ID, snap.Host.Name, breached,
					fmt.Sprintf("Host %s is unreachable: %s", snap.Host.Name, snap.Host.LastError),
					snap.Host.Status, now)

			case "host_mem_pct":
				if snap.Resources != nil && snap.Resources.Memory.Total > 0 {
					pct := (float64(snap.Resources.Memory.Used) / float64(snap.Resources.Memory.Total)) * 100.0
					breached := pct >= rule.Threshold
					e.processSignal(ctx, rule, snap.Host.ID, snap.Host.Name, breached,
						fmt.Sprintf("Host %s memory at %.1f%% (threshold %.0f%%)", snap.Host.Name, pct, rule.Threshold),
						fmt.Sprintf("%.1f%%", pct), now)
				}

			case "storage_pool_pct":
				for _, pool := range snap.StoragePools {
					if pool.SpaceTotal != nil && *pool.SpaceTotal > 0 && pool.SpaceUsed != nil {
						pct := (float64(*pool.SpaceUsed) / float64(*pool.SpaceTotal)) * 100.0
						breached := pct >= rule.Threshold
						target := fmt.Sprintf("%s/%s", snap.Host.Name, pool.Name)
						e.processSignal(ctx, rule, snap.Host.ID, target, breached,
							fmt.Sprintf("Storage pool %s on %s at %.1f%% (threshold %.0f%%)", pool.Name, snap.Host.Name, pct, rule.Threshold),
							fmt.Sprintf("%.1f%%", pct), now)
					}
				}

			case "instance_stopped":
				for _, inst := range snap.Instances {
					if inst.Protected { // only alert on protected production workloads
						breached := inst.Status != "Running"
						target := fmt.Sprintf("%s/%s", snap.Host.Name, inst.Name)
						e.processSignal(ctx, rule, snap.Host.ID, target, breached,
							fmt.Sprintf("Protected instance %s on %s is %s", inst.Name, snap.Host.Name, inst.Status),
							inst.Status, now)
					}
				}
			}
		}
	}
}

func (e *Evaluator) processSignal(ctx context.Context, rule Rule, hostID, target string, breached bool, message, valueStr string, now time.Time) {
	key := rule.ID + "|" + hostID + "|" + target

	e.mu.Lock()
	firstSeen, wasBreaching := e.breach[key]
	if breached {
		if !wasBreaching {
			e.breach[key] = now
			firstSeen = now
		}
	} else {
		delete(e.breach, key)
	}
	e.mu.Unlock()

	if !breached {
		// Auto-resolve any open incident for this (rule, host, target).
		res, _ := e.db.ExecContext(ctx, `
			UPDATE alert_events SET status = 'resolved', resolved_at = ?
			WHERE rule_id = ? AND host_id = ? AND target_name = ? AND status IN ('firing', 'acknowledged')
		`, now, rule.ID, hostID, target)
		if res != nil {
			if n, _ := res.RowsAffected(); n > 0 {
				e.mu.Lock()
				cb := e.onAlert
				e.mu.Unlock()
				if cb != nil {
					go cb(context.Background(), Event{
						RuleID:     rule.ID,
						RuleName:   rule.Name,
						HostID:     hostID,
						TargetName: target,
						Severity:   "info",
						Status:     "resolved",
						Message:    fmt.Sprintf("Resolved: %s (%s)", rule.Name, target),
						ValueStr:   valueStr,
						FiredAt:    now,
					})
				}
			}
		}
		return
	}

	// Enforce duration hysteresis so brief spikes never trigger false alerts (AL04).
	if now.Sub(firstSeen) < time.Duration(rule.DurationSec)*time.Second {
		return
	}

	// Check if an active or acknowledged event already exists.
	var existingID string
	err := e.db.QueryRowContext(ctx, `
		SELECT id FROM alert_events
		WHERE rule_id = ? AND host_id = ? AND target_name = ? AND status IN ('firing', 'acknowledged')
		LIMIT 1
	`, rule.ID, hostID, target).Scan(&existingID)
	if err == nil && existingID != "" {
		_, _ = e.db.ExecContext(ctx, `UPDATE alert_events SET message = ?, value_str = ? WHERE id = ?`, message, valueStr, existingID)
		return
	}

	id, _ := crypto.RandomHex(8)
	evID := "alrt-" + id
	_, err = e.db.ExecContext(ctx, `
		INSERT INTO alert_events (id, rule_id, host_id, target_name, severity, status, message, value_str, fired_at)
		VALUES (?, ?, ?, ?, ?, 'firing', ?, ?, ?)
	`, evID, rule.ID, hostID, target, rule.Severity, message, valueStr, now)
	ev := Event{
		ID:         evID,
		RuleID:     rule.ID,
		RuleName:   rule.Name,
		HostID:     hostID,
		TargetName: target,
		Severity:   rule.Severity,
		Status:     "firing",
		Message:    message,
		ValueStr:   valueStr,
		FiredAt:    now,
	}
	if err == nil && rule.WebhookURL != "" {
		go e.sendWebhook(rule.WebhookURL, ev)
	}
	if err == nil {
		e.mu.Lock()
		cb := e.onAlert
		e.mu.Unlock()
		if cb != nil {
			go cb(context.Background(), ev)
		}
	}
}

func (e *Evaluator) sendWebhook(url string, ev Event) {
	body, err := json.Marshal(map[string]any{
		"source": "incuscenter",
		"event":  ev,
	})
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.http.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}
