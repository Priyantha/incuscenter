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

// TestViewerObjectRBAC locks the contract that a global viewer cannot mutate or
// read guest files/logs, while a scoped operator grant opens only the granted host.
// Lifecycle routes stay min-role viewer on the mux so the grant can pass the gate;
// raising them to RoleOperator would fail the "grant allows host A" cases below.
func TestViewerObjectRBAC(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "rbac_object")
	defer cleanup()
	ctx := context.Background()

	if err := srv.collector.SeedDemoHosts(ctx); err != nil {
		t.Fatalf("seed demo hosts: %v", err)
	}
	hosts, err := srv.collector.ListHosts(ctx)
	if err != nil || len(hosts) < 2 {
		t.Fatalf("expected 2 demo hosts, got %d err=%v", len(hosts), err)
	}
	hostA, hostB := hosts[0].ID, hosts[1].ID
	srv.collector.PollHost(ctx, hostA)
	srv.collector.PollHost(ctx, hostB)

	viewer, err := authSvc.CreateUser(ctx, "rbac-viewer", "Viewer", "Secret1234!", auth.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	viewerTok, _, err := authSvc.IssueSession(ctx, viewer, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	op, err := authSvc.CreateUser(ctx, "rbac-operator", "Operator", "Secret1234!", auth.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	opTok, _, err := authSvc.IssueSession(ctx, op, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}

	doAs := func(tok, method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tok})
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	createBody := map[string]any{
		"name":         "rbac-probe",
		"project":      "default",
		"type":         "container",
		"source_type":  "remote",
		"remote_alias": "ubuntu/26.04",
	}
	stateBody := map[string]any{"project": "default", "action": "restart"}

	// Paths a global viewer must not be able to use on either host.
	denied := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances/app-web/state", stateBody},
		{http.MethodPut, "/api/v1/hosts/" + hostA + "/instances/app-web/config?project=default", map[string]any{"description": "nope"}},
		{http.MethodDelete, "/api/v1/hosts/" + hostA + "/instances/app-web?project=default", nil},
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances", createBody},
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances/app-web/snapshots?project=default", map[string]any{"name": "rbac-snap"}},
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances/app-web/snapshots/rbac-snap/restore?project=default", map[string]any{}},
		{http.MethodDelete, "/api/v1/hosts/" + hostA + "/instances/app-web/snapshots/rbac-snap?project=default", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/files/list?project=default&path=/", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/files/download?project=default&path=/etc/hostname", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/logs?project=default", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/logs/qemu.log?project=default", nil},
		{http.MethodGet, "/api/v1/guest-scripts", nil},
		{http.MethodGet, "/api/v1/automation/scripts", nil},
		{http.MethodGet, "/api/v1/automation/runs", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/storage-pools/default/buckets/demo/keys", nil},
		{http.MethodGet, "/api/v1/auth/tokens", nil},
		{http.MethodGet, "/api/v1/integrations/1/query", nil},
	}
	for _, c := range denied {
		rr := doAs(viewerTok, c.method, c.path, c.body)
		if rr.Code != http.StatusForbidden {
			t.Errorf("viewer %s %s: got %d, want 403 (%s)", c.method, c.path, rr.Code, rr.Body.String())
		}
	}

	// Global operator needs no per-host grant.
	if rr := doAs(opTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances/app-web/state", stateBody); rr.Code != http.StatusOK {
		t.Fatalf("operator state on host A: got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doAs(opTok, http.MethodGet, "/api/v1/guest-scripts", nil); rr.Code != http.StatusOK {
		t.Fatalf("operator list guest scripts: got %d %s", rr.Code, rr.Body.String())
	}

	if _, err := srv.db.ExecContext(ctx, `INSERT INTO user_grants (user_id, host_id, project, role) VALUES (?, ?, 'default', 'operator')`, viewer.ID, hostA); err != nil {
		t.Fatalf("insert grant: %v", err)
	}

	// Grant opens host A, not host B.
	if rr := doAs(viewerTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances/app-web/state", stateBody); rr.Code != http.StatusOK {
		t.Fatalf("granted viewer state on host A: got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doAs(viewerTok, http.MethodPost, "/api/v1/hosts/"+hostB+"/instances/app-web/state", stateBody); rr.Code != http.StatusForbidden {
		t.Fatalf("granted viewer state on host B: got %d, want 403 (%s)", rr.Code, rr.Body.String())
	}
	if rr := doAs(viewerTok, http.MethodDelete, "/api/v1/hosts/"+hostB+"/instances/app-web?project=default", nil); rr.Code != http.StatusForbidden {
		t.Fatalf("granted viewer delete on host B: got %d, want 403 (%s)", rr.Code, rr.Body.String())
	}
	if rr := doAs(viewerTok, http.MethodGet, "/api/v1/hosts/"+hostB+"/instances/app-web/files/download?project=default&path=/etc/hostname", nil); rr.Code != http.StatusForbidden {
		t.Fatalf("granted viewer file download on host B: got %d, want 403 (%s)", rr.Code, rr.Body.String())
	}

	// On the granted host the object check must pass (connector may still reject a demo transport).
	opened := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances", createBody},
		{http.MethodPost, "/api/v1/hosts/" + hostA + "/instances/app-web/snapshots?project=default", map[string]any{"name": "rbac-snap"}},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/files/list?project=default&path=/", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/files/download?project=default&path=/etc/hostname", nil},
		{http.MethodGet, "/api/v1/hosts/" + hostA + "/instances/app-web/logs?project=default", nil},
	}
	for _, c := range opened {
		rr := doAs(viewerTok, c.method, c.path, c.body)
		if rr.Code == http.StatusForbidden || rr.Code == http.StatusUnauthorized {
			t.Errorf("granted viewer %s %s: got %d, object check should pass (%s)", c.method, c.path, rr.Code, rr.Body.String())
		}
	}

	// Delete the probe if create succeeded, and never allow that delete on host B.
	if rr := doAs(viewerTok, http.MethodDelete, "/api/v1/hosts/"+hostB+"/instances/rbac-probe?project=default", nil); rr.Code != http.StatusForbidden {
		t.Fatalf("granted viewer delete probe on host B: got %d, want 403", rr.Code)
	}
	rrDel := doAs(viewerTok, http.MethodDelete, "/api/v1/hosts/"+hostA+"/instances/rbac-probe?project=default", nil)
	if rrDel.Code == http.StatusForbidden || rrDel.Code == http.StatusUnauthorized {
		t.Fatalf("granted viewer delete probe on host A: got %d, object check should pass (%s)", rrDel.Code, rrDel.Body.String())
	}
}
