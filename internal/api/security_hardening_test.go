package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"incuscenter/internal/auth"
)

func TestSecurityHardeningOIDCAndSSHUser(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "sec_hardening")
	defer cleanup()
	ctx := context.Background()

	admin, err := authSvc.CreateUser(ctx, "sec-admin", "Admin", "AdminPass123!", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	adminTok, _, err := authSvc.IssueSession(ctx, admin, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: adminTok})
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 1. OIDC config validation: reject missing redirect_url, http issuer, wrong path, or non-loopback http redirect.
	badOIDCs := []map[string]any{
		{"enabled": true, "issuer_url": "https://idp.example.com", "client_id": "cid", "redirect_url": ""},
		{"enabled": true, "issuer_url": "http://idp.example.com", "client_id": "cid", "redirect_url": "https://app.example.com/api/v1/auth/oidc/callback"},
		{"enabled": true, "issuer_url": "https://idp.example.com", "client_id": "cid", "redirect_url": "http://app.example.com/api/v1/auth/oidc/callback"},
		{"enabled": true, "issuer_url": "https://idp.example.com", "client_id": "cid", "redirect_url": "https://app.example.com/wrong/path"},
	}
	for i, payload := range badOIDCs {
		rr := call(http.MethodPut, "/api/v1/auth/oidc/config", payload)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("bad OIDC case %d: got %d, want 400 (%s)", i, rr.Code, rr.Body.String())
		}
	}
	// Valid HTTPS OIDC config succeeds.
	if rr := call(http.MethodPut, "/api/v1/auth/oidc/config", map[string]any{
		"enabled": true, "issuer_url": "https://idp.example.com", "client_id": "cid",
		"redirect_url": "https://app.example.com/api/v1/auth/oidc/callback",
	}); rr.Code != http.StatusOK {
		t.Fatalf("valid OIDC config rejected: %d %s", rr.Code, rr.Body.String())
	}

	// 2. SSH key deploy rejects shell-injection target_user values.
	if _, err := srv.db.ExecContext(ctx, `INSERT INTO automation_ssh_keys (id, name, public_key, fingerprint, created_by) VALUES ('k1', 'test-key', 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest test@host', 'SHA256:test', 'sec-admin')`); err != nil {
		t.Fatal(err)
	}
	for _, badUser := range []string{"x;id;", "../root", "root && id", "UPPER"} {
		rr := call(http.MethodPost, "/api/v1/automation/ssh-keys/k1/deploy", map[string]any{
			"target_user": badUser,
			"targets":     []map[string]string{{"host_id": "h1", "project": "default", "instance_name": "vm1"}},
		})
		if rr.Code != http.StatusBadRequest {
			t.Errorf("bad target_user %q: got %d, want 400 (%s)", badUser, rr.Code, rr.Body.String())
		}
	}

	// 3. Metadata webhook URLs are rejected. Loopback is still allowed.
	if rr := call(http.MethodPost, "/api/v1/webhooks", map[string]any{
		"name": "meta", "url": "http://169.254.169.254/latest/meta-data",
	}); rr.Code != http.StatusBadRequest {
		t.Errorf("metadata webhook: got %d, want 400 (%s)", rr.Code, rr.Body.String())
	}

	// 4. Admin can bind an existing user to an OIDC subject, and cannot reuse it.
	if rr := call(http.MethodPut, "/api/v1/users/"+itoa(admin.ID)+"/oidc-sub", map[string]any{
		"oidc_sub": "idp|admin-subject",
	}); rr.Code != http.StatusOK {
		t.Fatalf("bind oidc_sub: got %d %s", rr.Code, rr.Body.String())
	}
	other, err := authSvc.CreateUser(ctx, "sec-other", "Other", "OtherPass123!", auth.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if rr := call(http.MethodPut, "/api/v1/users/"+itoa(other.ID)+"/oidc-sub", map[string]any{
		"oidc_sub": "idp|admin-subject",
	}); rr.Code != http.StatusConflict {
		t.Errorf("duplicate oidc_sub: got %d, want 409 (%s)", rr.Code, rr.Body.String())
	}

	// 5. JSON bodies over 1 MiB are refused.
	big := bytes.Repeat([]byte("a"), 1<<20+10)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(big))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("oversized body: got %d, want 400 (%s)", rr.Code, rr.Body.String())
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
