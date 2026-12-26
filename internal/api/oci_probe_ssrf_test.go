package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"incuscenter/internal/auth"
)

func TestOCIProbeAndLokiForwarderBlockSSRFAndRedirects(t *testing.T) {
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
	})
	ctx := context.Background()

	// Create an operator user (non-admin) matching the reported privilege level.
	if _, err := c.s.authSvc.CreateUser(ctx, "ssrf-op", "Operator", "StrongPass!1234", auth.RoleOperator); err != nil {
		t.Fatalf("create operator: %v", err)
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"ssrf-op","password":"StrongPass!1234"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	c.h.ServeHTTP(loginRec, loginReq)
	var opCookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == auth.SessionCookieName {
			opCookie = ck
		}
	}
	if opCookie == nil {
		t.Fatalf("operator login failed: %d", loginRec.Code)
	}
	adminCookie := &http.Cookie{Name: auth.SessionCookieName, Value: c.session}

	call := func(ck *http.Cookie, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(ck)
		rr := httptest.NewRecorder()
		c.h.ServeHTTP(rr, req)
		return rr
	}

	// 1. handleOCIDeploy rejects cloud metadata & link-local probe_url values (400).
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
	} {
		rr := call(opCookie, http.MethodPost, "/api/v1/hosts/target/oci/deploy", map[string]any{
			"name": "app1", "repository": "nginx", "probe_url": badURL,
		})
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting probe_url %s on deploy, got %d: %s", badURL, rr.Code, rr.Body.String())
		}
	}

	// 2. handleProbeOCIRevision rejects a pre-existing DB row pointing to metadata (400).
	if _, err := c.s.db.ExecContext(ctx, `
		INSERT INTO oci_revisions (id, host_id, project, instance_name, registry, repository, tag, probe_url)
		VALUES ('rev-meta', 'target', 'default', 'app1', 'docker.io', 'nginx', 'latest', 'http://169.254.169.254/latest/meta-data/')
	`); err != nil {
		t.Fatal(err)
	}
	if rr := call(opCookie, http.MethodPost, "/api/v1/oci/revisions/rev-meta/probe", nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for direct metadata probe, got %d: %s", rr.Code, rr.Body.String())
	}

	// 3. handleProbeOCIRevision blocks 302 redirect to cloud metadata via CheckRedirect.
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer redirSrv.Close()
	if _, err := c.s.db.ExecContext(ctx, `
		INSERT INTO oci_revisions (id, host_id, project, instance_name, registry, repository, tag, probe_url)
		VALUES ('rev-redir', 'target', 'default', 'app1', 'docker.io', 'nginx', 'latest', ?)
	`, redirSrv.URL); err != nil {
		t.Fatal(err)
	}
	rrRedir := call(opCookie, http.MethodPost, "/api/v1/oci/revisions/rev-redir/probe", nil)
	if rrRedir.Code != http.StatusOK {
		t.Fatalf("expected 200 with not_ready status on blocked redirect, got %d: %s", rrRedir.Code, rrRedir.Body.String())
	}
	var probeOut struct {
		Status string `json:"status"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(rrRedir.Body.Bytes(), &probeOut)
	if probeOut.Status != "not_ready" || !strings.Contains(strings.ToLower(probeOut.Detail), "blocked") {
		t.Fatalf("expected redirect to 169.254.169.254 to be blocked by outbound.Check, got status=%q detail=%q", probeOut.Status, probeOut.Detail)
	}

	// 4. Legitimate local/internal readiness probe still succeeds (HTTP 200 -> ready).
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	if _, err := c.s.db.ExecContext(ctx, `
		INSERT INTO oci_revisions (id, host_id, project, instance_name, registry, repository, tag, probe_url)
		VALUES ('rev-ok', 'target', 'default', 'app1', 'docker.io', 'nginx', 'latest', ?)
	`, okSrv.URL); err != nil {
		t.Fatal(err)
	}
	rrOK := call(opCookie, http.MethodPost, "/api/v1/oci/revisions/rev-ok/probe", nil)
	if rrOK.Code != http.StatusOK || !strings.Contains(rrOK.Body.String(), `"status":"ready"`) {
		t.Fatalf("expected valid local probe to return ready, got %d: %s", rrOK.Code, rrOK.Body.String())
	}

	// 5. Loki log forwarder rejects metadata URL on create AND on apply (pre-existing DB row).
	rrLF := call(adminCookie, http.MethodPost, "/api/v1/ops/log-forwarders", map[string]any{
		"name": "evil-loki", "target_type": "loki", "endpoint": "http://169.254.169.254", "host_id": "target",
	})
	if rrLF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting Loki metadata endpoint on create, got %d: %s", rrLF.Code, rrLF.Body.String())
	}
	if _, err := c.s.db.ExecContext(ctx, `
		INSERT INTO log_forwarders (id, name, target_type, endpoint, host_id, enabled)
		VALUES ('logf-meta', 'evil-loki', 'loki', 'http://169.254.169.254', 'target', 1)
	`); err != nil {
		t.Fatal(err)
	}
	if rrApply := call(adminCookie, http.MethodPost, "/api/v1/ops/log-forwarders/logf-meta/apply", nil); rrApply.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting pre-existing Loki metadata endpoint on apply, got %d: %s", rrApply.Code, rrApply.Body.String())
	}
}
