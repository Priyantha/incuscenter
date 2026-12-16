package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/db"
)

func TestAuthLifecycleAndRBAC(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()

	svc := NewService(conn, time.Hour, false)
	ctx := context.Background()

	has, err := svc.HasUsers(ctx)
	if err != nil || has {
		t.Fatalf("expected empty user table, got has=%v err=%v", has, err)
	}

	admin, err := svc.CreateUser(ctx, "admin", "Administrator", "AdminPass123!", RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser admin: %v", err)
	}
	viewer, err := svc.CreateUser(ctx, "viewer", "Read Only", "ViewerPass123!", RoleViewer)
	if err != nil {
		t.Fatalf("CreateUser viewer: %v", err)
	}

	_, viewerToken, viewerSessID, err := svc.Authenticate(ctx, viewer.Username, "ViewerPass123!", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("Authenticate viewer: %v", err)
	}
	_, adminToken, _, err := svc.Authenticate(ctx, admin.Username, "AdminPass123!", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("Authenticate admin: %v", err)
	}

	operatorHandler := svc.RequireRole(RoleOperator, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Viewer must be denied on operator endpoint (ID03/ID08).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/instances/stop", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: viewerToken})
	rec := httptest.NewRecorder()
	operatorHandler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer should get 403, got %d", rec.Code)
	}

	// Admin must be allowed.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/instances/stop", nil)
	req2.AddCookie(&http.Cookie{Name: SessionCookieName, Value: adminToken})
	rec2 := httptest.NewRecorder()
	operatorHandler(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("admin should get 200, got %d", rec2.Code)
	}

	// Revoking viewer session must invalidate immediately (ID07).
	if err := svc.RevokeSession(ctx, viewerSessID); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if _, _, err := svc.ValidateSession(ctx, viewerToken); err == nil {
		t.Fatal("revoked session should fail validation")
	}

	// Audit log must contain the denied RBAC attempt (OB06).
	audits, err := svc.ListAudit(ctx, 10)
	if err != nil || len(audits) == 0 {
		t.Fatalf("expected audit log entry for RBAC denial, got len=%d err=%v", len(audits), err)
	}
	if audits[0].Action != "rbac.denied" {
		t.Fatalf("expected rbac.denied audit, got %q", audits[0].Action)
	}
}

func TestAPITokenBearerAuth(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()

	svc := NewService(conn, time.Hour, false)
	ctx := context.Background()

	admin, err := svc.CreateUser(ctx, "admin", "Administrator", "AdminPass123!", RoleAdmin)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	raw, info, err := svc.CreateAPIToken(ctx, admin, "CI Token", RoleOperator, 30)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	if raw == "" || info.ID == "" {
		t.Fatalf("expected non-empty token and id")
	}

	opHandler := svc.RequireRole(RoleOperator, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	adminHandler := svc.RequireRole(RoleAdmin, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Operator token passes operator endpoint
	req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	req.Header.Set("Authorization", "Bearer "+raw)
	rec := httptest.NewRecorder()
	opHandler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("operator token should get 200, got %d", rec.Code)
	}

	// Operator token is forbidden on admin endpoint
	reqAdmin := httptest.NewRequest(http.MethodPost, "/api/v1/admin", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+raw)
	recAdmin := httptest.NewRecorder()
	adminHandler(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusForbidden {
		t.Fatalf("operator token on admin endpoint should get 403, got %d", recAdmin.Code)
	}

	// Revoke token -> unauthorized
	if err := svc.RevokeAPIToken(ctx, info.ID); err != nil {
		t.Fatalf("RevokeAPIToken: %v", err)
	}
	recRevoked := httptest.NewRecorder()
	opHandler(recRevoked, req)
	if recRevoked.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token should get 401, got %d", recRevoked.Code)
	}
}
