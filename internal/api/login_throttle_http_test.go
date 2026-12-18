package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"incuscenter/internal/auth"
)

func TestLoginAndTOTPHTTP429Throttle(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "login_http_429")
	defer cleanup()
	ctx := context.Background()

	u, err := authSvc.CreateUser(ctx, "throttle-user", "Throttle User", "RightPass123!", auth.RoleOperator)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	postJSON := func(path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(body)
		req := httptest.NewRequest(http.MethodPost, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.42:54321"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 1. Password login: 5 failed attempts return 401, 6th returns 429 with Retry-After.
	for i := 0; i < 5; i++ {
		rr := postJSON("/api/v1/auth/login", map[string]string{"username": "throttle-user", "password": "wrong"})
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: got HTTP %d, want 401 (%s)", i+1, rr.Code, rr.Body.String())
		}
	}
	rr6 := postJSON("/api/v1/auth/login", map[string]string{"username": "throttle-user", "password": "RightPass123!"})
	if rr6.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: got HTTP %d, want 429 (%s)", rr6.Code, rr6.Body.String())
	}
	if rr6.Header().Get("Retry-After") == "" {
		t.Errorf("expected Retry-After header on 429 response")
	}

	// 2. TOTP second-factor throttle: 5 bad codes invalidate the challenge and return 429.
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	encSecret, err := srv.vault.Encrypt([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.ExecContext(ctx, `UPDATE users SET totp_enabled = 1, totp_secret_enc = ? WHERE id = ?`, encSecret, u.ID); err != nil {
		t.Fatal(err)
	}
	authSvc.ResetLoginThrottle("throttle-user", "198.51.100.42")
	rrLogin := postJSON("/api/v1/auth/login", map[string]string{"username": "throttle-user", "password": "RightPass123!"})
	if rrLogin.Code != http.StatusOK {
		t.Fatalf("expected 200 TOTP challenge, got %d %s", rrLogin.Code, rrLogin.Body.String())
	}
	var ch struct {
		ChallengeToken string `json:"challenge_token"`
	}
	_ = json.Unmarshal(rrLogin.Body.Bytes(), &ch)
	if ch.ChallengeToken == "" {
		t.Fatalf("missing challenge_token")
	}

	for i := 0; i < 4; i++ {
		rr := postJSON("/api/v1/auth/login/totp", map[string]string{"challenge_token": ch.ChallengeToken, "code": "000000"})
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("TOTP attempt %d: got %d, want 401 (%s)", i+1, rr.Code, rr.Body.String())
		}
	}
	rr5 := postJSON("/api/v1/auth/login/totp", map[string]string{"challenge_token": ch.ChallengeToken, "code": "000000"})
	if rr5.Code != http.StatusTooManyRequests {
		t.Fatalf("5th TOTP attempt: got %d, want 429 (%s)", rr5.Code, rr5.Body.String())
	}
	// Challenge must be revoked so reusing it fails with 401 expired.
	rrReuse := postJSON("/api/v1/auth/login/totp", map[string]string{"challenge_token": ch.ChallengeToken, "code": "000000"})
	if rrReuse.Code != http.StatusUnauthorized {
		t.Fatalf("reused revoked TOTP challenge: got %d, want 401 (%s)", rrReuse.Code, rrReuse.Body.String())
	}
}
