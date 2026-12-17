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
	"incuscenter/internal/incus"
	"incuscenter/internal/migrate"
	"incuscenter/internal/sysbackup"
)

func newTestAPIServer(t *testing.T, name string) (*Server, *auth.Service, http.Handler, func()) {
	t.Helper()
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), name+".db"))
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	vault, _ := crypto.NewVault(key)
	authSvc := auth.NewService(sqlDB, time.Hour, false)
	col := collector.NewManager(sqlDB, vault, 15*time.Second, 24*time.Hour)
	alertEval := alerts.NewEvaluator(sqlDB)
	repl := migrate.NewReplicationScheduler(sqlDB, col)
	sysBk := sysbackup.NewManager(sqlDB, vault)
	srv := NewServer(sqlDB, vault, authSvc, col, alertEval, repl, sysBk, "", nil)
	return srv, authSvc, srv.Handler(), func() { _ = sqlDB.Close() }
}

func TestPhase27CrossTenantBillingIsolationHTTP(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "billing_iso")
	defer cleanup()
	ctx := context.Background()

	_, _ = srv.db.ExecContext(ctx, `INSERT INTO hosts (id, name, transport_type, endpoint, status) VALUES ('h1', 'incus01', 'demo', 'demo://1', 'online')`)
	resA, _ := srv.db.ExecContext(ctx, `INSERT INTO tenants (slug, name, status) VALUES ('acme', 'Acme Corp', 'active')`)
	tidA, _ := resA.LastInsertId()
	resB, _ := srv.db.ExecContext(ctx, `INSERT INTO tenants (slug, name, status) VALUES ('globex', 'Globex Corp', 'active')`)
	tidB, _ := resB.LastInsertId()
	_, _ = srv.db.ExecContext(ctx, `INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project) VALUES ('tp-a', ?, 'h1', 'proj-a')`, tidA)
	_, _ = srv.db.ExecContext(ctx, `INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project) VALUES ('tp-b', ?, 'h1', 'proj-b')`, tidB)

	// Record hourly usage for both tenants and generate an invoice for Tenant B.
	snaps := []collector.HostSnapshot{
		{
			Host: incus.HostRecord{ID: "h1", Name: "incus01"},
			Instances: []incus.Instance{
				{Name: "acme-app", Project: "proj-a", WorkloadKind: "container", Status: "Running", ExpandedConfig: map[string]string{"limits.cpu": "2", "limits.memory": "2GiB"}},
				{Name: "globex-db", Project: "proj-b", WorkloadKind: "vm", Status: "Running", ExpandedConfig: map[string]string{"limits.cpu": "4", "limits.memory": "8GiB"}},
			},
		},
	}
	if _, err := srv.billing.RecordHourlySample(ctx, snaps, time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	invB, err := srv.billing.GenerateInvoice(ctx, tidB, "2026-12-01", "2027-01-01", 21.0, "Globex Dec")
	if err != nil {
		t.Fatal(err)
	}

	uAdminA, _ := authSvc.CreateTenantUser(ctx, "alice", "Alice", "a@acme.test", "StrongPass123!", auth.RoleTenantAdmin, tidA)
	tokAdminA, _, _ := authSvc.IssueSession(ctx, uAdminA, "127.0.0.1", "test")
	uUserA, _ := authSvc.CreateTenantUser(ctx, "bob", "Bob", "b@acme.test", "StrongPass123!", auth.RoleTenantUser, tidA)
	tokUserA, _, _ := authSvc.IssueSession(ctx, uUserA, "127.0.0.1", "test")

	doReq := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 1. Tenant A usage query (even with ?tenant_id=tidB tampering!) MUST only return Tenant A's rows.
	rrUsage := doReq("GET", "/api/v1/billing/usage?tenant_id=2", tokAdminA, nil)
	if rrUsage.Code != http.StatusOK {
		t.Fatalf("usage query: got %d", rrUsage.Code)
	}
	if bytes.Contains(rrUsage.Body.Bytes(), []byte("globex-db")) {
		t.Fatalf("cross-tenant usage leak: %s", rrUsage.Body.String())
	}

	// 2. Tenant A cannot view or print Tenant B's invoice -> MUST be 403.
	if rr := doReq("GET", "/api/v1/billing/invoices/"+invB.ID, tokAdminA, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant invoice GET: got %d, want 403", rr.Code)
	}
	if rr := doReq("GET", "/api/v1/billing/invoices/"+invB.ID+"/print", tokAdminA, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant invoice print: got %d, want 403", rr.Code)
	}

	// 3. Tenant A cannot mutate rate cards or generate/update invoices -> MUST be 403.
	if rr := doReq("POST", "/api/v1/billing/rate-cards", tokAdminA, map[string]any{"name": "hack"}); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin rate-card write: got %d, want 403", rr.Code)
	}
	if rr := doReq("PUT", "/api/v1/billing/invoices/"+invB.ID+"/status", tokAdminA, map[string]any{"status": "void"}); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin invoice status write: got %d, want 403", rr.Code)
	}

	// 4. Regular tenant_user cannot list invoices (tenant_admin only) -> MUST be 403.
	if rr := doReq("GET", "/api/v1/billing/invoices", tokUserA, nil); rr.Code != http.StatusForbidden {
		t.Fatalf("tenant_user list invoices: got %d, want 403", rr.Code)
	}

	// 5. Authenticated tenant can use Live Cost Estimator -> 200 OK.
	rrEst := doReq("POST", "/api/v1/billing/estimate", tokUserA, map[string]any{"vcpu": 2, "memory_mb": 4096, "disk_gb": 40})
	if rrEst.Code != http.StatusOK || !bytes.Contains(rrEst.Body.Bytes(), []byte("monthly_cents")) {
		t.Fatalf("live cost estimate: got %d (%s)", rrEst.Code, rrEst.Body.String())
	}
}

func TestPhase28TwoNodeFederationHTTP(t *testing.T) {
	_, hubAuth, hubHandler, cleanupHub := newTestAPIServer(t, "fed_hub")
	defer cleanupHub()
	_, provAuth, provHandler, cleanupProv := newTestAPIServer(t, "fed_prov")
	defer cleanupProv()
	ctx := context.Background()

	hubHTTP := httptest.NewServer(hubHandler)
	defer hubHTTP.Close()
	provHTTP := httptest.NewServer(provHandler)
	defer provHTTP.Close()

	hubAdmin, _ := hubAuth.CreateUser(ctx, "admin", "Hub Admin", "HubAdmin123!", auth.RoleAdmin)
	hubTok, _, _ := hubAuth.IssueSession(ctx, hubAdmin, "127.0.0.1", "test")
	provAdmin, _ := provAuth.CreateUser(ctx, "admin", "Prov Admin", "ProvAdmin123!", auth.RoleAdmin)
	provTok, _, _ := provAuth.IssueSession(ctx, provAdmin, "127.0.0.1", "test")

	doHTTP := func(baseURL, method, path, cookie string, body any) (*http.Response, []byte) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, baseURL+path, &buf)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: cookie})
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		var out bytes.Buffer
		_, _ = out.ReadFrom(resp.Body)
		_ = resp.Body.Close()
		return resp, out.Bytes()
	}

	// 1. Configure Hub mode and rotate registration token.
	resp, b := doHTTP(hubHTTP.URL, "PUT", "/api/v1/federation/config", hubTok, map[string]any{
		"mode": "hub", "node_name": "EU Hub", "public_url": hubHTTP.URL, "region": "eu-central", "hub_fee_percent": 3.0,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("hub save config: %d %s", resp.StatusCode, string(b))
	}
	resp, b = doHTTP(hubHTTP.URL, "POST", "/api/v1/federation/hub/rotate-token", hubTok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("hub rotate token: %d %s", resp.StatusCode, string(b))
	}
	var tokResp struct {
		RegistrationToken string `json:"registration_token"`
	}
	_ = json.Unmarshal(b, &tokResp)

	// 2. Configure Provider mode and join Hub over real HTTP.
	resp, b = doHTTP(provHTTP.URL, "PUT", "/api/v1/federation/config", provTok, map[string]any{
		"mode": "provider", "node_name": "AMS Edge", "public_url": provHTTP.URL, "region": "nl-ams", "hub_url": hubHTTP.URL, "hub_fee_percent": 3.0,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("prov save config: %d %s", resp.StatusCode, string(b))
	}

	// Negative test: wrong registration token MUST fail.
	resp, _ = doHTTP(provHTTP.URL, "POST", "/api/v1/federation/provider/join", provTok, map[string]any{
		"hub_url": hubHTTP.URL, "registration_token": "icfed_wrongtoken",
	})
	if resp.StatusCode == 200 {
		t.Fatal("expected bad registration token to fail")
	}

	// Positive test: valid join + signed EdDSA JWT heartbeat.
	resp, b = doHTTP(provHTTP.URL, "POST", "/api/v1/federation/provider/join", provTok, map[string]any{
		"hub_url": hubHTTP.URL, "registration_token": tokResp.RegistrationToken,
	})
	if resp.StatusCode != 200 {
		t.Fatalf("prov join hub: %d %s", resp.StatusCode, string(b))
	}
	resp, b = doHTTP(provHTTP.URL, "POST", "/api/v1/federation/provider/heartbeat", provTok, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("prov heartbeat: %d %s", resp.StatusCode, string(b))
	}

	// Verify Hub lists provider as online.
	resp, b = doHTTP(hubHTTP.URL, "GET", "/api/v1/federation/hub/providers", hubTok, nil)
	if resp.StatusCode != 200 || !bytes.Contains(b, []byte("AMS Edge")) || !bytes.Contains(b, []byte(`"status":"online"`)) {
		t.Fatalf("unexpected hub providers list: %d %s", resp.StatusCode, string(b))
	}

	// Negative test: forged JWT on Hub heartbeat MUST return 401.
	req, _ := http.NewRequest("POST", hubHTTP.URL+"/api/v1/federation/hub/heartbeat", bytes.NewBufferString(`{"provider_id":"fake"}`))
	req.Header.Set("Authorization", "Bearer forged.jwt.sig")
	req.Header.Set("Content-Type", "application/json")
	forgedResp, _ := http.DefaultClient.Do(req)
	if forgedResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged heartbeat JWT: got %d, want 401", forgedResp.StatusCode)
	}
}
