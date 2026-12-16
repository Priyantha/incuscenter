package notifications

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
)

func TestQuietHoursDeferral(t *testing.T) {
	// Overnight window 22:00 -> 07:00 UTC
	at23 := time.Date(2026, 12, 16, 23, 15, 0, 0, time.UTC)
	next := NextDeliveryTime(at23, "22:00", "07:00")
	want := time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("overnight quiet: got %v, want %v", next, want)
	}

	at14 := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	if !NextDeliveryTime(at14, "22:00", "07:00").Equal(at14) {
		t.Fatalf("outside quiet hours should send immediately")
	}

	// Same-day window 12:00 -> 14:00 UTC
	at1230 := time.Date(2026, 12, 16, 12, 30, 0, 0, time.UTC)
	want2 := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	if !NextDeliveryTime(at1230, "12:00", "14:00").Equal(want2) {
		t.Fatalf("same-day quiet: got %v, want %v", NextDeliveryTime(at1230, "12:00", "14:00"), want2)
	}
}

func TestDispatchHTTPConnectorsAndOutbox(t *testing.T) {
	var hits int
	var lastSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if sig := r.Header.Get("X-IncusCenter-Signature"); sig != "" {
			lastSig = sig
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	key := make([]byte, 32)
	vault, _ := crypto.NewVault(key)
	eng := NewEngine(sqlDB, vault)
	ctx := context.Background()

	payload := OutboxPayload{
		Category:  "alerts",
		Severity:  "critical",
		Title:     "Host Down",
		Message:   "incus01 unreachable",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	// Verify all 10 HTTP-based connectors dispatch cleanly against mock HTTP server.
	cases := []struct {
		chType string
		cfg    map[string]string
	}{
		{"webhook", map[string]string{"url": srv.URL, "secret": "s3cr3t"}},
		{"discord", map[string]string{"webhook_url": srv.URL}},
		{"slack", map[string]string{"webhook_url": srv.URL}},
		{"teams", map[string]string{"webhook_url": srv.URL}},
		{"telegram", map[string]string{"api_base": srv.URL, "bot_token": "tok", "chat_id": "123"}},
		{"matrix", map[string]string{"homeserver_url": srv.URL, "room_id": "!room:example.org", "access_token": "tok"}},
		{"rocketchat", map[string]string{"webhook_url": srv.URL}},
		{"gotify", map[string]string{"server_url": srv.URL, "app_token": "tok"}},
		{"ntfy", map[string]string{"server_url": srv.URL, "topic": "incus-alerts", "token": "tok"}},
		{"pushover", map[string]string{"api_url": srv.URL, "api_token": "tok", "user_key": "usr"}},
	}
	for _, tc := range cases {
		if err := eng.Dispatch(ctx, tc.chType, tc.cfg, payload); err != nil {
			t.Fatalf("Dispatch(%s) failed: %v", tc.chType, err)
		}
	}
	if hits != len(cases) {
		t.Fatalf("expected %d HTTP hits, got %d", len(cases), hits)
	}
	if lastSig == "" {
		t.Fatal("expected HMAC-SHA256 signature header on webhook")
	}

	// Test channel save + masking + subscription + Notify + Outbox processing + Inbox read.
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO users (username, display_name, password_hash, role) VALUES ('admin', 'Admin', 'x', 'admin')`)
	if err != nil {
		t.Fatal(err)
	}
	ch, err := eng.SaveChannel(ctx, Channel{
		Name:        "Ops Webhook",
		ChannelType: "webhook",
		Config:      map[string]string{"url": srv.URL, "secret": "topsecret"},
		Enabled:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Config["secret"] != "••••••••" {
		t.Fatalf("expected masked secret, got %q", ch.Config["secret"])
	}
	if err := eng.SaveSubscription(ctx, Subscription{
		UserID:      1,
		Category:    "alerts",
		MinSeverity: "warning",
		ChannelIDs:  []string{ch.ID},
		Enabled:     true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Notify(ctx, EventInput{
		Category: "alerts",
		Severity: "critical",
		Title:    "Pool Full",
		Message:  "local pool at 92%",
	}); err != nil {
		t.Fatal(err)
	}

	inbox, unread, err := eng.ListInbox(ctx, 1, "", "", false, 20)
	if err != nil || len(inbox) != 1 || unread != 1 {
		t.Fatalf("expected 1 unread inbox item, got len=%d unread=%d err=%v", len(inbox), unread, err)
	}
	eng.ProcessOutbox(ctx, 10)
	outbox, err := eng.ListOutbox(ctx, 10)
	if err != nil || len(outbox) != 1 || outbox[0].Status != "sent" {
		t.Fatalf("expected 1 sent outbox entry, got %+v err=%v", outbox, err)
	}
	if err := eng.MarkAllRead(ctx, 1); err != nil {
		t.Fatal(err)
	}
	_, unreadAfter, _ := eng.ListInbox(ctx, 1, "", "", false, 20)
	if unreadAfter != 0 {
		t.Fatalf("expected 0 unread after MarkAllRead, got %d", unreadAfter)
	}
}
