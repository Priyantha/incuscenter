// Package notifications implements the 11-channel delivery engine (SMTP, Webhook, Discord,
// Slack, Microsoft Teams, Telegram, Matrix, Rocket.Chat, Gotify, ntfy, Pushover),
// outbox retries with rate limiting & quiet hours, per-user subscriptions, and in-app inbox.
package notifications

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/crypto"
	"incuscenter/internal/outbound"
)

// Supported channel types (11 connectors).
var ValidChannelTypes = map[string]bool{
	"smtp":       true,
	"webhook":    true,
	"discord":    true,
	"slack":      true,
	"teams":      true,
	"telegram":   true,
	"matrix":     true,
	"rocketchat": true,
	"gotify":     true,
	"ntfy":       true,
	"pushover":   true,
}

// Notification categories.
var ValidCategories = []string{
	"alerts",
	"host_health",
	"lifecycle",
	"backups",
	"security",
	"tasks",
}

type Channel struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	ChannelType     string            `json:"channel_type"`
	Config          map[string]string `json:"config"` // secrets masked on read
	Enabled         bool              `json:"enabled"`
	RateLimitPerMin int               `json:"rate_limit_per_min"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

type Subscription struct {
	ID              int64    `json:"id"`
	UserID          int64    `json:"user_id"`
	Category        string   `json:"category"`
	MinSeverity     string   `json:"min_severity"` // info, warning, critical
	ChannelIDs      []string `json:"channel_ids"`
	QuietHoursStart string   `json:"quiet_hours_start"` // "HH:MM" UTC or empty
	QuietHoursEnd   string   `json:"quiet_hours_end"`   // "HH:MM" UTC or empty
	Enabled         bool     `json:"enabled"`
}

type Notification struct {
	ID           string    `json:"id"`
	UserID       int64     `json:"user_id"`
	Category     string    `json:"category"`
	Severity     string    `json:"severity"`
	Title        string    `json:"title"`
	Message      string    `json:"message"`
	HostID       string    `json:"host_id,omitempty"`
	ResourceType string    `json:"resource_type,omitempty"`
	ResourceName string    `json:"resource_name,omitempty"`
	IsRead       bool      `json:"is_read"`
	CreatedAt    time.Time `json:"created_at"`
}

type EventInput struct {
	TargetUserID int64 // 0 = broadcast to subscribed users; >0 = own-action receipt for specific user
	Category     string
	Severity     string // info, warning, critical
	Title        string
	Message      string
	HostID       string
	ResourceType string
	ResourceName string
}

type OutboxPayload struct {
	Category     string `json:"category"`
	Severity     string `json:"severity"`
	Title        string `json:"title"`
	Message      string `json:"message"`
	HostID       string `json:"host_id,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceName string `json:"resource_name,omitempty"`
	Timestamp    string `json:"timestamp"`
}

type OutboxEntry struct {
	ID             string     `json:"id"`
	ChannelID      string     `json:"channel_id"`
	NotificationID string     `json:"notification_id"`
	Status         string     `json:"status"`
	Attempts       int        `json:"attempts"`
	LastError      string     `json:"last_error,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	SentAt         *time.Time `json:"sent_at,omitempty"`
}

type Engine struct {
	db    *sql.DB
	vault *crypto.Vault
	http  *http.Client

	rateMu  sync.Mutex
	rateWin map[string][]time.Time // channelID -> recent send timestamps
}

func NewEngine(db *sql.DB, vault *crypto.Vault) *Engine {
	return &Engine{
		db:    db,
		vault: vault,
		http: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				return outbound.Check(req.URL.String())
			},
		},
		rateWin: make(map[string][]time.Time),
	}
}

// Start runs the background outbox dispatcher until ctx is cancelled.
func (e *Engine) Start(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.ProcessOutbox(ctx, 25)
		}
	}
}

func severityRank(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "critical", "error":
		return 3
	case "warning", "warn":
		return 2
	default:
		return 1
	}
}

var secretConfigKeys = map[string]bool{
	"password":       true,
	"secret":         true,
	"token":          true,
	"bot_token":      true,
	"access_token":   true,
	"api_token":      true,
	"app_token":      true,
	"webhook_secret": true,
}

func maskConfig(cfg map[string]string) map[string]string {
	out := make(map[string]string, len(cfg))
	for k, v := range cfg {
		if secretConfigKeys[strings.ToLower(k)] && v != "" {
			out[k] = "••••••••"
		} else {
			out[k] = v
		}
	}
	return out
}

func (e *Engine) decodeChannelConfig(enc string) (map[string]string, error) {
	if enc == "" {
		return map[string]string{}, nil
	}
	raw, err := e.vault.Decrypt(enc)
	if err != nil {
		return nil, err
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]string{}
	}
	return m, nil
}

func (e *Engine) ListChannels(ctx context.Context) ([]Channel, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, name, channel_type, config_enc, enabled, rate_limit_per_min, created_at, updated_at
		FROM notification_channels ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		var enc string
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.ChannelType, &enc, &en, &c.RateLimitPerMin, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = en == 1
		cfg, _ := e.decodeChannelConfig(enc)
		c.Config = maskConfig(cfg)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (e *Engine) SaveChannel(ctx context.Context, c Channel) (*Channel, error) {
	c.Name = strings.TrimSpace(c.Name)
	c.ChannelType = strings.ToLower(strings.TrimSpace(c.ChannelType))
	if c.Name == "" {
		return nil, errors.New("channel name is required")
	}
	if !ValidChannelTypes[c.ChannelType] {
		return nil, fmt.Errorf("unsupported channel_type %q", c.ChannelType)
	}
	if c.RateLimitPerMin <= 0 {
		c.RateLimitPerMin = 20
	}
	if c.Config == nil {
		c.Config = map[string]string{}
	}
	for _, key := range []string{"url", "webhook_url", "server_url", "homeserver_url", "api_base", "api_url"} {
		if v := strings.TrimSpace(c.Config[key]); strings.Contains(v, "://") {
			if err := outbound.Check(v); err != nil {
				return nil, err
			}
		}
	}

	// Preserve existing secrets if masked placeholder was sent on edit.
	if c.ID != "" {
		var existingEnc string
		if err := e.db.QueryRowContext(ctx, `SELECT config_enc FROM notification_channels WHERE id = ?`, c.ID).Scan(&existingEnc); err == nil && existingEnc != "" {
			if existingCfg, err := e.decodeChannelConfig(existingEnc); err == nil {
				for k, v := range c.Config {
					if v == "••••••••" {
						c.Config[k] = existingCfg[k]
					}
				}
			}
		}
	} else {
		id, _ := crypto.RandomHex(6)
		c.ID = "ch-" + id
	}

	rawJSON, err := json.Marshal(c.Config)
	if err != nil {
		return nil, err
	}
	enc, err := e.vault.Encrypt(rawJSON)
	if err != nil {
		return nil, err
	}
	en := 0
	if c.Enabled {
		en = 1
	}

	_, err = e.db.ExecContext(ctx, `
		INSERT INTO notification_channels (id, name, channel_type, config_enc, enabled, rate_limit_per_min, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			channel_type = excluded.channel_type,
			config_enc = excluded.config_enc,
			enabled = excluded.enabled,
			rate_limit_per_min = excluded.rate_limit_per_min,
			updated_at = CURRENT_TIMESTAMP
	`, c.ID, c.Name, c.ChannelType, enc, en, c.RateLimitPerMin)
	if err != nil {
		return nil, err
	}
	c.Config = maskConfig(c.Config)
	c.UpdatedAt = time.Now().UTC()
	return &c, nil
}

func (e *Engine) DeleteChannel(ctx context.Context, id string) error {
	_, err := e.db.ExecContext(ctx, `DELETE FROM notification_channels WHERE id = ?`, id)
	return err
}

func (e *Engine) ListSubscriptions(ctx context.Context, userID int64) ([]Subscription, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, user_id, category, min_severity, channel_ids_json, quiet_hours_start, quiet_hours_end, enabled
		FROM notification_subscriptions WHERE user_id = ? ORDER BY category ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var chJSON string
		var en int
		if err := rows.Scan(&s.ID, &s.UserID, &s.Category, &s.MinSeverity, &chJSON, &s.QuietHoursStart, &s.QuietHoursEnd, &en); err != nil {
			return nil, err
		}
		s.Enabled = en == 1
		_ = json.Unmarshal([]byte(chJSON), &s.ChannelIDs)
		if s.ChannelIDs == nil {
			s.ChannelIDs = []string{}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (e *Engine) SaveSubscription(ctx context.Context, s Subscription) error {
	if s.Category == "" {
		return errors.New("category is required")
	}
	if s.MinSeverity == "" {
		s.MinSeverity = "info"
	}
	if s.ChannelIDs == nil {
		s.ChannelIDs = []string{}
	}
	chJSON, _ := json.Marshal(s.ChannelIDs)
	en := 0
	if s.Enabled {
		en = 1
	}
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO notification_subscriptions (user_id, category, min_severity, channel_ids_json, quiet_hours_start, quiet_hours_end, enabled, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(user_id, category) DO UPDATE SET
			min_severity = excluded.min_severity,
			channel_ids_json = excluded.channel_ids_json,
			quiet_hours_start = excluded.quiet_hours_start,
			quiet_hours_end = excluded.quiet_hours_end,
			enabled = excluded.enabled,
			updated_at = CURRENT_TIMESTAMP
	`, s.UserID, s.Category, s.MinSeverity, string(chJSON), s.QuietHoursStart, s.QuietHoursEnd, en)
	return err
}

func (e *Engine) ListInbox(ctx context.Context, userID int64, category, severity string, unreadOnly bool, limit int) ([]Notification, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var unreadCount int
	_ = e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE user_id = ? AND is_read = 0`, userID).Scan(&unreadCount)

	q := `SELECT id, user_id, category, severity, title, message, host_id, resource_type, resource_name, is_read, created_at
		  FROM notifications WHERE user_id = ?`
	args := []any{userID}
	if category != "" {
		q += ` AND category = ?`
		args = append(args, category)
	}
	if severity != "" {
		q += ` AND severity = ?`
		args = append(args, severity)
	}
	if unreadOnly {
		q += ` AND is_read = 0`
	}
	q += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, unreadCount, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		var rd int
		if err := rows.Scan(&n.ID, &n.UserID, &n.Category, &n.Severity, &n.Title, &n.Message, &n.HostID, &n.ResourceType, &n.ResourceName, &rd, &n.CreatedAt); err != nil {
			return nil, unreadCount, err
		}
		n.IsRead = rd == 1
		out = append(out, n)
	}
	return out, unreadCount, rows.Err()
}

func (e *Engine) MarkRead(ctx context.Context, userID int64, id string, read bool) error {
	v := 0
	if read {
		v = 1
	}
	_, err := e.db.ExecContext(ctx, `UPDATE notifications SET is_read = ? WHERE id = ? AND user_id = ?`, v, id, userID)
	return err
}

func (e *Engine) MarkAllRead(ctx context.Context, userID int64) error {
	_, err := e.db.ExecContext(ctx, `UPDATE notifications SET is_read = 1 WHERE user_id = ? AND is_read = 0`, userID)
	return err
}

// Notify records in-app notifications and enqueues external channel deliveries.
func (e *Engine) Notify(ctx context.Context, in EventInput) error {
	if in.Severity == "" {
		in.Severity = "info"
	}
	if in.Category == "" {
		in.Category = "alerts"
	}
	payload := OutboxPayload{
		Category:     in.Category,
		Severity:     in.Severity,
		Title:        in.Title,
		Message:      in.Message,
		HostID:       in.HostID,
		ResourceType: in.ResourceType,
		ResourceName: in.ResourceName,
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
	}
	payloadBytes, _ := json.Marshal(payload)

	// Direct own-action receipt for a specific user (always recorded in inbox).
	if in.TargetUserID > 0 {
		nid, _ := crypto.RandomHex(8)
		_, err := e.db.ExecContext(ctx, `
			INSERT INTO notifications (id, user_id, category, severity, title, message, host_id, resource_type, resource_name)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, "ntf-"+nid, in.TargetUserID, in.Category, in.Severity, in.Title, in.Message, in.HostID, in.ResourceType, in.ResourceName)
		return err
	}

	// Broadcast to users with matching subscriptions (or fallback: all active admins for critical alerts if nobody subscribed yet).
	rows, err := e.db.QueryContext(ctx, `
		SELECT user_id, min_severity, channel_ids_json, quiet_hours_start, quiet_hours_end
		FROM notification_subscriptions
		WHERE category = ? AND enabled = 1
	`, in.Category)
	if err != nil {
		return err
	}
	defer rows.Close()

	inRank := severityRank(in.Severity)
	notifiedUsers := map[int64]bool{}
	queuedChannels := map[string]bool{}
	now := time.Now().UTC()

	for rows.Next() {
		var uid int64
		var minSev, chJSON, qStart, qEnd string
		if err := rows.Scan(&uid, &minSev, &chJSON, &qStart, &qEnd); err != nil {
			continue
		}
		if inRank < severityRank(minSev) {
			continue
		}
		nid, _ := crypto.RandomHex(8)
		notifID := "ntf-" + nid
		_, _ = e.db.ExecContext(ctx, `
			INSERT INTO notifications (id, user_id, category, severity, title, message, host_id, resource_type, resource_name)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, notifID, uid, in.Category, in.Severity, in.Title, in.Message, in.HostID, in.ResourceType, in.ResourceName)
		notifiedUsers[uid] = true

		var chIDs []string
		_ = json.Unmarshal([]byte(chJSON), &chIDs)
		sendAt := NextDeliveryTime(now, qStart, qEnd)
		for _, chID := range chIDs {
			if chID == "" || queuedChannels[chID] {
				continue
			}
			queuedChannels[chID] = true
			oid, _ := crypto.RandomHex(8)
			_, _ = e.db.ExecContext(ctx, `
				INSERT INTO notification_outbox (id, channel_id, notification_id, payload_json, status, next_retry_at)
				VALUES (?, ?, ?, ?, 'pending', ?)
			`, "out-"+oid, chID, notifID, string(payloadBytes), sendAt.UTC().Format(time.RFC3339))
		}
	}

	// Always ensure active admins receive critical/warning alerts in their in-app inbox even before configuring subscriptions.
	if len(notifiedUsers) == 0 && inRank >= 2 {
		adminRows, err := e.db.QueryContext(ctx, `SELECT id FROM users WHERE role = 'admin' AND is_active = 1`)
		if err == nil {
			defer adminRows.Close()
			for adminRows.Next() {
				var uid int64
				if adminRows.Scan(&uid) == nil {
					nid, _ := crypto.RandomHex(8)
					_, _ = e.db.ExecContext(ctx, `
						INSERT INTO notifications (id, user_id, category, severity, title, message, host_id, resource_type, resource_name)
						VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
					`, "ntf-"+nid, uid, in.Category, in.Severity, in.Title, in.Message, in.HostID, in.ResourceType, in.ResourceName)
				}
			}
		}
	}
	return nil
}

// NextDeliveryTime defers delivery until quietEnd if now falls within [quietStart, quietEnd) UTC.
func NextDeliveryTime(now time.Time, quietStart, quietEnd string) time.Time {
	sMin, ok1 := parseHHMM(quietStart)
	eMin, ok2 := parseHHMM(quietEnd)
	if !ok1 || !ok2 || sMin == eMin {
		return now
	}
	curMin := now.UTC().Hour()*60 + now.UTC().Minute()
	inQuiet := false
	var targetDay time.Time
	if sMin < eMin {
		if curMin >= sMin && curMin < eMin {
			inQuiet = true
			targetDay = now.UTC()
		}
	} else {
		// Overnight quiet window (e.g. 22:00 -> 07:00)
		if curMin >= sMin {
			inQuiet = true
			targetDay = now.UTC().AddDate(0, 0, 1)
		} else if curMin < eMin {
			inQuiet = true
			targetDay = now.UTC()
		}
	}
	if !inQuiet {
		return now
	}
	return time.Date(targetDay.Year(), targetDay.Month(), targetDay.Day(), eMin/60, eMin%60, 0, 0, time.UTC)
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func (e *Engine) allowRate(channelID string, limitPerMin int) bool {
	if limitPerMin <= 0 {
		limitPerMin = 20
	}
	now := time.Now().UTC()
	cutoff := now.Add(-1 * time.Minute)
	e.rateMu.Lock()
	defer e.rateMu.Unlock()
	kept := e.rateWin[channelID][:0]
	for _, ts := range e.rateWin[channelID] {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= limitPerMin {
		e.rateWin[channelID] = kept
		return false
	}
	e.rateWin[channelID] = append(kept, now)
	return true
}

// ProcessOutbox drains up to batchSize due outbox items with exponential-backoff retries.
func (e *Engine) ProcessOutbox(ctx context.Context, batchSize int) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	rows, err := e.db.QueryContext(ctx, `
		SELECT o.id, o.channel_id, o.payload_json, o.attempts, c.channel_type, c.config_enc, c.enabled, c.rate_limit_per_min
		FROM notification_outbox o
		JOIN notification_channels c ON c.id = o.channel_id
		WHERE o.status = 'pending' AND o.next_retry_at <= ?
		ORDER BY o.created_at ASC
		LIMIT ?
	`, nowStr, batchSize)
	if err != nil {
		return
	}
	type job struct {
		id          string
		channelID   string
		payloadJSON string
		attempts    int
		channelType string
		configEnc   string
		enabled     bool
		rateLimit   int
	}
	var jobs []job
	for rows.Next() {
		var j job
		var en int
		if rows.Scan(&j.id, &j.channelID, &j.payloadJSON, &j.attempts, &j.channelType, &j.configEnc, &en, &j.rateLimit) == nil {
			j.enabled = en == 1
			jobs = append(jobs, j)
		}
	}
	rows.Close()

	backoff := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 1 * time.Hour}
	for _, j := range jobs {
		if !j.enabled {
			_, _ = e.db.ExecContext(ctx, `UPDATE notification_outbox SET status = 'failed', last_error = 'channel disabled' WHERE id = ?`, j.id)
			continue
		}
		if !e.allowRate(j.channelID, j.rateLimit) {
			continue
		}
		cfg, err := e.decodeChannelConfig(j.configEnc)
		if err != nil {
			_, _ = e.db.ExecContext(ctx, `UPDATE notification_outbox SET status = 'failed', last_error = ? WHERE id = ?`, err.Error(), j.id)
			continue
		}
		var payload OutboxPayload
		_ = json.Unmarshal([]byte(j.payloadJSON), &payload)
		err = e.Dispatch(ctx, j.channelType, cfg, payload)
		if err == nil {
			_, _ = e.db.ExecContext(ctx, `UPDATE notification_outbox SET status = 'sent', attempts = attempts + 1, sent_at = CURRENT_TIMESTAMP, last_error = '' WHERE id = ?`, j.id)
			continue
		}
		nextAttempt := j.attempts + 1
		if nextAttempt >= 5 {
			_, _ = e.db.ExecContext(ctx, `UPDATE notification_outbox SET status = 'failed', attempts = ?, last_error = ? WHERE id = ?`, nextAttempt, err.Error(), j.id)
		} else {
			wait := backoff[nextAttempt-1]
			_, _ = e.db.ExecContext(ctx, `UPDATE notification_outbox SET attempts = ?, next_retry_at = ?, last_error = ? WHERE id = ?`, nextAttempt, time.Now().UTC().Add(wait).Format(time.RFC3339), err.Error(), j.id)
		}
	}
}

func (e *Engine) TestChannel(ctx context.Context, channelID string) error {
	var chType, enc string
	if err := e.db.QueryRowContext(ctx, `SELECT channel_type, config_enc FROM notification_channels WHERE id = ?`, channelID).Scan(&chType, &enc); err != nil {
		return errors.New("channel not found")
	}
	cfg, err := e.decodeChannelConfig(enc)
	if err != nil {
		return err
	}
	return e.Dispatch(ctx, chType, cfg, OutboxPayload{
		Category:  "test",
		Severity:  "info",
		Title:     "IncusCenter Test Notification",
		Message:   "This is a test notification verifying your delivery channel configuration.",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
}

func (e *Engine) ListOutbox(ctx context.Context, limit int) ([]OutboxEntry, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, channel_id, notification_id, status, attempts, last_error, created_at, sent_at
		FROM notification_outbox ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxEntry
	for rows.Next() {
		var o OutboxEntry
		var sent sql.NullTime
		if err := rows.Scan(&o.ID, &o.ChannelID, &o.NotificationID, &o.Status, &o.Attempts, &o.LastError, &o.CreatedAt, &sent); err != nil {
			return nil, err
		}
		if sent.Valid {
			t := sent.Time
			o.SentAt = &t
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// Dispatch delivers a single notification payload to one of the 11 supported connectors.
func (e *Engine) Dispatch(ctx context.Context, channelType string, cfg map[string]string, p OutboxPayload) error {
	sevUpper := strings.ToUpper(p.Severity)
	summary := fmt.Sprintf("[%s] %s", sevUpper, p.Title)
	colorInt := 0x0d9488 // teal
	colorHex := "#0d9488"
	if p.Severity == "critical" {
		colorInt = 0xdc2626
		colorHex = "#dc2626"
	} else if p.Severity == "warning" {
		colorInt = 0xd97706
		colorHex = "#d97706"
	}

	switch channelType {
	case "smtp":
		return e.sendSMTP(cfg, summary, p.Message)

	case "webhook":
		target := strings.TrimSpace(cfg["url"])
		if target == "" {
			return errors.New("webhook url is required")
		}
		body, _ := json.Marshal(p)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if sec := strings.TrimSpace(cfg["secret"]); sec != "" {
			mac := hmac.New(sha256.New, []byte(sec))
			mac.Write(body)
			req.Header.Set("X-IncusCenter-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		return e.doHTTP(req)

	case "discord":
		target := strings.TrimSpace(cfg["webhook_url"])
		if target == "" {
			return errors.New("discord webhook_url is required")
		}
		body, _ := json.Marshal(map[string]any{
			"username": "IncusCenter",
			"embeds": []map[string]any{{
				"title":       summary,
				"description": p.Message,
				"color":       colorInt,
				"timestamp":   p.Timestamp,
			}},
		})
		return e.postJSON(ctx, target, body, nil)

	case "slack":
		target := strings.TrimSpace(cfg["webhook_url"])
		if target == "" {
			return errors.New("slack webhook_url is required")
		}
		body, _ := json.Marshal(map[string]any{
			"text": summary,
			"attachments": []map[string]any{{
				"color": colorHex,
				"title": p.Title,
				"text":  p.Message,
			}},
		})
		return e.postJSON(ctx, target, body, nil)

	case "teams":
		target := strings.TrimSpace(cfg["webhook_url"])
		if target == "" {
			return errors.New("teams webhook_url is required")
		}
		body, _ := json.Marshal(map[string]any{
			"@type":      "MessageCard",
			"@context":   "https://schema.org/extensions",
			"themeColor": strings.TrimPrefix(colorHex, "#"),
			"summary":    summary,
			"title":      summary,
			"text":       p.Message,
		})
		return e.postJSON(ctx, target, body, nil)

	case "telegram":
		botToken := strings.TrimSpace(cfg["bot_token"])
		chatID := strings.TrimSpace(cfg["chat_id"])
		if botToken == "" || chatID == "" {
			return errors.New("telegram bot_token and chat_id are required")
		}
		apiBase := strings.TrimRight(cfg["api_base"], "/")
		if apiBase == "" {
			apiBase = "https://api.telegram.org"
		}
		target := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, botToken)
		body, _ := json.Marshal(map[string]any{
			"chat_id": chatID,
			"text":    fmt.Sprintf("%s\n\n%s", summary, p.Message),
		})
		return e.postJSON(ctx, target, body, nil)

	case "matrix":
		hs := strings.TrimRight(strings.TrimSpace(cfg["homeserver_url"]), "/")
		roomID := strings.TrimSpace(cfg["room_id"])
		token := strings.TrimSpace(cfg["access_token"])
		if hs == "" || roomID == "" || token == "" {
			return errors.New("matrix homeserver_url, room_id, and access_token are required")
		}
		txnID, _ := crypto.RandomHex(8)
		target := fmt.Sprintf("%s/_matrix/client/v3/rooms/%s/send/m.room.message/%s", hs, url.PathEscape(roomID), txnID)
		body, _ := json.Marshal(map[string]any{
			"msgtype": "m.text",
			"body":    fmt.Sprintf("%s\n%s", summary, p.Message),
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		return e.doHTTP(req)

	case "rocketchat":
		target := strings.TrimSpace(cfg["webhook_url"])
		if target == "" {
			return errors.New("rocketchat webhook_url is required")
		}
		body, _ := json.Marshal(map[string]any{
			"text": summary,
			"attachments": []map[string]any{{
				"title": p.Title,
				"text":  p.Message,
				"color": colorHex,
			}},
		})
		return e.postJSON(ctx, target, body, nil)

	case "gotify":
		base := strings.TrimRight(strings.TrimSpace(cfg["server_url"]), "/")
		token := strings.TrimSpace(cfg["app_token"])
		if base == "" || token == "" {
			return errors.New("gotify server_url and app_token are required")
		}
		prio := 5
		if p.Severity == "critical" {
			prio = 9
		} else if p.Severity == "warning" {
			prio = 7
		}
		body, _ := json.Marshal(map[string]any{
			"title":    summary,
			"message":  p.Message,
			"priority": prio,
		})
		target := fmt.Sprintf("%s/message?token=%s", base, url.QueryEscape(token))
		return e.postJSON(ctx, target, body, nil)

	case "ntfy":
		base := strings.TrimRight(strings.TrimSpace(cfg["server_url"]), "/")
		topic := strings.TrimSpace(cfg["topic"])
		if base == "" {
			base = "https://ntfy.sh"
		}
		if topic == "" {
			return errors.New("ntfy topic is required")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+url.PathEscape(topic), strings.NewReader(p.Message))
		if err != nil {
			return err
		}
		req.Header.Set("Title", summary)
		prio := "default"
		if p.Severity == "critical" {
			prio = "urgent"
		} else if p.Severity == "warning" {
			prio = "high"
		}
		req.Header.Set("Priority", prio)
		if tok := strings.TrimSpace(cfg["token"]); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		return e.doHTTP(req)

	case "pushover":
		apiToken := strings.TrimSpace(cfg["api_token"])
		userKey := strings.TrimSpace(cfg["user_key"])
		if apiToken == "" || userKey == "" {
			return errors.New("pushover api_token and user_key are required")
		}
		endpoint := strings.TrimSpace(cfg["api_url"])
		if endpoint == "" {
			endpoint = "https://api.pushover.net/1/messages.json"
		}
		form := url.Values{}
		form.Set("token", apiToken)
		form.Set("user", userKey)
		form.Set("title", summary)
		form.Set("message", p.Message)
		if p.Severity == "critical" {
			form.Set("priority", "1")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return e.doHTTP(req)

	default:
		return fmt.Errorf("unsupported channel_type %q", channelType)
	}
}

func (e *Engine) postJSON(ctx context.Context, target string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return e.doHTTP(req)
}

func (e *Engine) doHTTP(req *http.Request) error {
	if err := outbound.Check(req.URL.String()); err != nil {
		return err
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
}

func (e *Engine) sendSMTP(cfg map[string]string, subject, body string) error {
	host := strings.TrimSpace(cfg["host"])
	port := strings.TrimSpace(cfg["port"])
	if port == "" {
		port = "587"
	}
	from := strings.TrimSpace(cfg["from"])
	to := strings.TrimSpace(cfg["to"])
	if host == "" || from == "" || to == "" {
		return errors.New("smtp host, from, and to are required")
	}
	addr := net.JoinHostPort(host, port)
	recipients := []string{}
	for _, r := range strings.Split(to, ",") {
		if r = strings.TrimSpace(r); r != "" {
			recipients = append(recipients, r)
		}
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n",
		from, strings.Join(recipients, ", "), subject, body)

	var auth smtp.Auth
	if user := strings.TrimSpace(cfg["username"]); user != "" {
		auth = smtp.PlainAuth("", user, cfg["password"], host)
	}
	if port == "465" {
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: host})
		if err != nil {
			return err
		}
		client, err := smtp.NewClient(conn, host)
		if err != nil {
			return err
		}
		defer client.Close()
		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
		if err := client.Mail(from); err != nil {
			return err
		}
		for _, rcpt := range recipients {
			if err := client.Rcpt(rcpt); err != nil {
				return err
			}
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(msg))
		_ = w.Close()
		return err
	}
	return smtp.SendMail(addr, auth, from, recipients, []byte(msg))
}
