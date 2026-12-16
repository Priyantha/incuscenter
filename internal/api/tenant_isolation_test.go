package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/alerts"
	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
	"incuscenter/internal/migrate"
	"incuscenter/internal/sysbackup"
)

func TestCrossTenantSecurityIsolationAndQuotas(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "tenant_iso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	key := make([]byte, 32)
	vault, _ := crypto.NewVault(key)
	authSvc := auth.NewService(sqlDB, time.Hour, false)
	col := collector.NewManager(sqlDB, vault, 15*time.Second, 24*time.Hour)
	alertEval := alerts.NewEvaluator(sqlDB)
	repl := migrate.NewReplicationScheduler(sqlDB, col)
	sysBk := sysbackup.NewManager(sqlDB, vault)
	srv := NewServer(sqlDB, vault, authSvc, col, alertEval, repl, sysBk, "", nil)
	handler := srv.Handler()
	ctx := context.Background()

	// Seed a demo host & two isolated tenants (Tenant A -> proj-a, Tenant B -> proj-b).
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO hosts (id, name, transport_type, endpoint, status) VALUES ('host-1', 'incus01', 'demo', 'demo://incus01', 'online')`)
	if err != nil {
		t.Fatal(err)
	}
	resA, _ := sqlDB.ExecContext(ctx, `INSERT INTO tenants (slug, name, status) VALUES ('acme', 'Acme Corp', 'active')`)
	tidA, _ := resA.LastInsertId()
	resB, _ := sqlDB.ExecContext(ctx, `INSERT INTO tenants (slug, name, status) VALUES ('globex', 'Globex Inc', 'active')`)
	tidB, _ := resB.LastInsertId()

	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO tenant_quotas (tenant_id, max_instances, max_vcpu, max_memory_mb, max_disk_gb, allow_vms) VALUES (?, 1, 2, 2048, 20, 0)`, tidA)
	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO tenant_quotas (tenant_id) VALUES (?)`, tidB)
	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project) VALUES ('tp-a', ?, 'host-1', 'proj-acme')`, tidA)
	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project) VALUES ('tp-b', ?, 'host-1', 'proj-globex')`, tidB)

	userAdminA, err := authSvc.CreateTenantUser(ctx, "alice", "Alice", "alice@acme.test", "StrongPass123!", auth.RoleTenantAdmin, tidA)
	if err != nil {
		t.Fatal(err)
	}
	tokAdminA, _, err := authSvc.IssueSession(ctx, userAdminA, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	userRegularA, err := authSvc.CreateTenantUser(ctx, "bob", "Bob", "bob@acme.test", "StrongPass123!", auth.RoleTenantUser, tidA)
	if err != nil {
		t.Fatal(err)
	}
	tokUserA, _, err := authSvc.IssueSession(ctx, userRegularA, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		if token != "" {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		}
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 1. Default-deny: Tenant roles MUST receive 403 on all global provider/admin routes.
	forbiddenPaths := []struct {
		method string
		path   string
	}{
		{"GET", "/api/v1/inventory"},
		{"GET", "/api/v1/hosts"},
		{"GET", "/api/v1/users"},
		{"GET", "/api/v1/tenants"},
		{"GET", "/api/v1/audit"},
		{"GET", "/api/v1/fleet/firewall-rules"},
		{"GET", "/api/v1/notifications/channels"},
	}
	for _, fp := range forbiddenPaths {
		rr := doReq(fp.method, fp.path, tokAdminA, nil)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("tenant_admin on %s %s: got %d, want 403", fp.method, fp.path, rr.Code)
		}
	}

	// 2. Tenant A CAN access /api/v1/tenant/me and ONLY sees proj-acme (never proj-globex).
	rrMe := doReq("GET", "/api/v1/tenant/me", tokAdminA, nil)
	if rrMe.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tenant/me: got %d (%s)", rrMe.Code, rrMe.Body.String())
	}
	if bytes.Contains(rrMe.Body.Bytes(), []byte("proj-globex")) || bytes.Contains(rrMe.Body.Bytes(), []byte("Globex")) {
		t.Fatalf("cross-tenant leak detected in /api/v1/tenant/me: %s", rrMe.Body.String())
	}

	// 3. Cross-tenant action attempt: Tenant A tries to stop/delete an instance in Tenant B's project -> MUST be 403.
	rrCrossState := doReq("POST", "/api/v1/tenant/instances/host-1/proj-globex/victim-vm/state", tokAdminA, map[string]any{"action": "stop"})
	if rrCrossState.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant state action: got %d, want 403", rrCrossState.Code)
	}
	rrCrossDel := doReq("DELETE", "/api/v1/tenant/instances/host-1/proj-globex/victim-vm", tokAdminA, nil)
	if rrCrossDel.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant delete action: got %d, want 403", rrCrossDel.Code)
	}

	// 4. Quota Gate: Tenant A has allow_vms=0; attempting to deploy a VM catalog item -> MUST be 403.
	srv.seedDefaultCatalogIfEmpty(ctx)
	rrQuotaVM := doReq("POST", "/api/v1/tenant/deploy", tokAdminA, map[string]any{
		"catalog_item_id": "cat-vps-s",
		"host_id":         "host-1",
		"project":         "proj-acme",
		"name":            "blocked-vm",
	})
	if rrQuotaVM.Code != http.StatusForbidden {
		t.Fatalf("quota allow_vms=0 check: got %d (%s), want 403", rrQuotaVM.Code, rrQuotaVM.Body.String())
	}

	// 5. Role separation within tenant: tenant_user CANNOT access tenant_admin team/invite/OIDC endpoints.
	if rr := doReq("GET", "/api/v1/tenant/team", tokUserA, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant_user on /api/v1/tenant/team: got %d, want 403", rr.Code)
	}
	if rr := doReq("POST", "/api/v1/tenant/invitations", tokUserA, map[string]any{"email": "x@acme.test", "role": "tenant_user"}); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant_user on /api/v1/tenant/invitations: got %d, want 403", rr.Code)
	}

	// 6. Invite flow: tenant_admin creates invite -> public preview -> accept creates user bound to Tenant A.
	rrInv := doReq("POST", "/api/v1/tenant/invitations", tokAdminA, map[string]any{"email": "carol@acme.test", "role": "tenant_user"})
	if rrInv.Code != http.StatusCreated {
		t.Fatalf("create invitation: got %d (%s)", rrInv.Code, rrInv.Body.String())
	}
	var invResp struct {
		InviteToken string `json:"invite_token"`
	}
	_ = json.Unmarshal(rrInv.Body.Bytes(), &invResp)
	if invResp.InviteToken == "" {
		t.Fatal("expected non-empty invite_token")
	}
	if rrPrev := doReq("GET", "/api/v1/auth/invite/"+invResp.InviteToken, "", nil); rrPrev.Code != http.StatusOK {
		t.Fatalf("preview invite: got %d", rrPrev.Code)
	}
	rrAcc := doReq("POST", "/api/v1/auth/invite/"+invResp.InviteToken+"/accept", "", map[string]any{
		"username":     "carol",
		"display_name": "Carol",
		"password":     "CarolPass123!",
	})
	if rrAcc.Code != http.StatusCreated {
		t.Fatalf("accept invite: got %d (%s)", rrAcc.Code, rrAcc.Body.String())
	}
	carol, err := authSvc.GetUserByUsername(ctx, "carol")
	if err != nil || carol.TenantID == nil || *carol.TenantID != tidA || carol.Role != auth.RoleTenantUser {
		t.Fatalf("unexpected invited user: %+v err=%v", carol, err)
	}
}
