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
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

func TestPhase2VSphereParityE2E(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "vsphere_parity_e2e")
	defer cleanup()
	ctx := context.Background()

	if err := srv.collector.SeedDemoHosts(ctx); err != nil {
		t.Fatalf("seed demo hosts: %v", err)
	}
	hosts, _ := srv.collector.ListHosts(ctx)
	if len(hosts) < 2 {
		t.Fatalf("expected at least 2 demo hosts, got %d", len(hosts))
	}
	hostA, hostB := hosts[0].ID, hosts[1].ID
	srv.collector.PollHost(ctx, hostA)
	srv.collector.PollHost(ctx, hostB)

	adminUser, _ := authSvc.CreateUser(ctx, "admin", "Admin", "Secret1234!", auth.RoleAdmin)
	adminTok, _, _ := authSvc.IssueSession(ctx, adminUser, "127.0.0.1", "test")

	viewerUser, _ := authSvc.CreateUser(ctx, "scoped-viewer", "Viewer", "Secret1234!", auth.RoleViewer)
	viewerTok, _, _ := authSvc.IssueSession(ctx, viewerUser, "127.0.0.1", "test")

	doAs := func(tok, method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: tok})
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	// 1. Native Incus cluster.rebalance.* config round-trip
	rr := doAs(adminTok, http.MethodPut, "/api/v1/hosts/"+hostA+"/cluster/rebalance-config", map[string]any{
		"interval":  "60",
		"threshold": "15",
		"batch":     "2",
		"cooldown":  "5m",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("put cluster rebalance config failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doAs(adminTok, http.MethodGet, "/api/v1/hosts/"+hostA+"/cluster/rebalance-config", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"cluster.rebalance.interval":"60"`) {
		t.Fatalf("get cluster rebalance config mismatch: %d %s", rr.Code, rr.Body.String())
	}

	// 2. Affinity / Anti-Affinity Enforcement on CreateInstance
	rr = doAs(adminTok, http.MethodPost, "/api/v1/ops/placement-affinity", map[string]any{
		"name":      "Forbid db-protected on hostA",
		"kind":      "host_anti_affinity",
		"instances": []string{"db-protected"},
		"host_ids":  []string{hostA},
		"enforced":  true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create affinity rule failed: %d %s", rr.Code, rr.Body.String())
	}
	// Attempting to create db-protected on forbidden hostA MUST return 409 Conflict!
	rr = doAs(adminTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances", map[string]any{
		"name":         "db-protected",
		"project":      "default",
		"type":         "container",
		"source_type":  "remote",
		"remote_alias": "ubuntu/26.04",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on forbidden hostA placement, got %d %s", rr.Code, rr.Body.String())
	}
	// Creating db-protected on permitted hostB MUST succeed!
	rr = doAs(adminTok, http.MethodPost, "/api/v1/hosts/"+hostB+"/instances", map[string]any{
		"name":         "db-protected",
		"project":      "default",
		"type":         "container",
		"source_type":  "remote",
		"remote_alias": "ubuntu/26.04",
	})
	if rr.Code != http.StatusCreated && rr.Code != http.StatusOK && rr.Code != http.StatusAccepted {
		t.Fatalf("expected allowed placement on hostB to succeed, got %d %s", rr.Code, rr.Body.String())
	}

	// 3. N+1 HA Admission Control + Maintenance Evacuate Gate
	rr = doAs(adminTok, http.MethodGet, "/api/v1/ha/admission-control", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"simulations"`) {
		t.Fatalf("get HA admission control failed: %d %s", rr.Code, rr.Body.String())
	}
	// Set an aggressive 80% reserve so survivors cannot absorb hostA, and verify evacuate is BLOCKED (409)!
	rr = doAs(adminTok, http.MethodPut, "/api/v1/ha/admission-control/config", map[string]any{
		"reserved_host_failures": 1,
		"cpu_reserve_pct":        80,
		"ram_reserve_pct":        80,
		"enforce_on_evacuate":    true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("save HA admission config failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doAs(adminTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/cluster/members/node1/state", map[string]any{
		"action": "evacuate",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict blocking evacuate under insufficient N+1 reserve, got %d %s", rr.Code, rr.Body.String())
	}

	// 4. Scoped Object Permissions (user_grants): global viewer denied until granted operator on hostA/default
	rr = doAs(viewerTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances/app-web/state", map[string]any{
		"project": "default",
		"action":  "restart",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for global viewer without grant, got %d %s", rr.Code, rr.Body.String())
	}
	_, err := srv.db.ExecContext(ctx, `INSERT INTO user_grants (user_id, host_id, project, role) VALUES (?, ?, 'default', 'operator')`, viewerUser.ID, hostA)
	if err != nil {
		t.Fatalf("insert user grant: %v", err)
	}
	// Now allowed on hostA/default...
	rr = doAs(viewerTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances/app-web/state", map[string]any{
		"project": "default",
		"action":  "restart",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for viewer with scoped operator grant on hostA, got %d %s", rr.Code, rr.Body.String())
	}
	// ...still 403 Forbidden on hostB!
	rr = doAs(viewerTok, http.MethodPost, "/api/v1/hosts/"+hostB+"/instances/app-web/state", map[string]any{
		"project": "default",
		"action":  "restart",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on ungranted hostB, got %d %s", rr.Code, rr.Body.String())
	}
	// Scoped grant also works on PUT /config on hostA and is forbidden on hostB!
	rr = doAs(viewerTok, http.MethodPut, "/api/v1/hosts/"+hostA+"/instances/app-web/config?project=default", map[string]any{
		"description": "updated by scoped operator",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on granted hostA config update, got %d %s", rr.Code, rr.Body.String())
	}
	rr = doAs(viewerTok, http.MethodPut, "/api/v1/hosts/"+hostB+"/instances/app-web/config?project=default", map[string]any{
		"description": "should be denied",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on ungranted hostB config update, got %d %s", rr.Code, rr.Body.String())
	}

	// 5. HA Admission enforce_on_create blocks oversized workload creation with 409 Conflict
	rr = doAs(adminTok, http.MethodPut, "/api/v1/ha/admission-control/config", map[string]any{
		"reserved_host_failures": 1,
		"cpu_reserve_pct":        80,
		"ram_reserve_pct":        80,
		"enforce_on_create":      true,
		"enforce_on_evacuate":    true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("enable enforce_on_create failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doAs(adminTok, http.MethodPost, "/api/v1/hosts/"+hostA+"/instances", map[string]any{
		"name":         "huge-vm",
		"project":      "default",
		"type":         "container",
		"source_type":  "remote",
		"remote_alias": "ubuntu/26.04",
		"cpu_limit":    "64",
		"memory_limit": "512GiB",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict blocking oversized creation under enforce_on_create, got %d %s", rr.Code, rr.Body.String())
	}

	// 6. Startup ReconcileInterruptedTasks resolves orphaned running tasks
	_, _ = srv.db.ExecContext(ctx, `INSERT INTO tasks (id, request_id, host_id, operation_id, username, action, project, target_type, target_name, status) VALUES ('orphan-1', 'req-orphan-1', ?, '', 'admin', 'instance.start', 'default', 'instance', 'app-web', 'running')`, hostA)
	nRec := srv.ReconcileInterruptedTasks(ctx)
	if nRec < 1 {
		t.Fatalf("expected at least 1 reconciled task, got %d", nRec)
	}
	var recStatus string
	_ = srv.db.QueryRowContext(ctx, `SELECT status FROM tasks WHERE id = 'orphan-1'`).Scan(&recStatus)
	if recStatus != "unknown" {
		t.Fatalf("expected orphaned task to be marked 'unknown', got %q", recStatus)
	}
}

func TestClusterScopedAdmissionAndTargetMemberEvacuation(t *testing.T) {
	srv, _, _, cleanup := newTestAPIServer(t, "cluster_scoped_admission")
	defer cleanup()
	ctx := context.Background()

	// Cluster A: node1 (16 GiB, running 12 GiB VM) + node2 (8 GiB, empty) -> node1 CANNOT evacuate within Cluster A.
	// Cluster B: IDENTICAL member names (node1, node2) on different endpoints (10.2.0.x, 64 GiB each) -> MUST NOT be merged!
	clusterAMembers := []incus.ClusterMember{
		{ServerName: "node1", URL: "https://10.1.0.1:8443", Status: "Online"},
		{ServerName: "node2", URL: "https://10.1.0.2:8443", Status: "Online"},
	}
	clusterBMembers := []incus.ClusterMember{
		{ServerName: "node1", URL: "https://10.2.0.1:8443", Status: "Online"},
		{ServerName: "node2", URL: "https://10.2.0.2:8443", Status: "Online"},
	}
	makeRes := func(cpu int, ramGiB int64) *incus.HostResources {
		r := &incus.HostResources{}
		r.CPU.Total = cpu
		r.Memory.Total = ramGiB * 1024 * 1024 * 1024
		return r
	}
	snaps := []collector.HostSnapshot{
		{
			Host:           incus.HostRecord{ID: "h-a1", Name: "node1", Endpoint: "https://10.1.0.1:8443", Status: "online"},
			Resources:      makeRes(8, 16),
			ClusterMembers: clusterAMembers,
			Instances: []incus.Instance{
				{Name: "big-vm", Status: "Running", Location: "node1", ExpandedConfig: map[string]string{"limits.cpu": "2", "limits.memory": "12GiB"}},
			},
		},
		{
			Host:           incus.HostRecord{ID: "h-a2", Name: "node2", Endpoint: "https://10.1.0.2:8443", Status: "online"},
			Resources:      makeRes(8, 8),
			ClusterMembers: clusterAMembers,
			// Real Incus cluster returns all cluster instances on every member with Location set!
			Instances: []incus.Instance{
				{Name: "big-vm", Status: "Running", Location: "node1", ExpandedConfig: map[string]string{"limits.cpu": "2", "limits.memory": "12GiB"}},
			},
		},
		{
			Host:           incus.HostRecord{ID: "h-b1", Name: "node1", Endpoint: "https://10.2.0.1:8443", Status: "online"},
			Resources:      makeRes(32, 64),
			ClusterMembers: clusterBMembers,
		},
		{
			Host:           incus.HostRecord{ID: "h-b2", Name: "node2", Endpoint: "https://10.2.0.2:8443", Status: "online"},
			Resources:      makeRes(32, 64),
			ClusterMembers: clusterBMembers,
		},
	}

	// 1. Cluster scoping isolates Cluster A from Cluster B
	scopedA := scopeSnapshotsForHost(snaps, "h-a2")
	if len(scopedA) != 2 {
		t.Fatalf("expected Cluster A scope to contain exactly 2 hosts, got %d", len(scopedA))
	}
	repA := srv.computeHAAdmissionReport(ctx, scopedA)
	if repA.Compliant {
		t.Fatalf("expected Cluster A to be non-compliant (12 GiB VM cannot fit on 8 GiB peer a2), got compliant=true")
	}
	var simA1, simA2 *hostFailureSim
	for i := range repA.Simulations {
		if repA.Simulations[i].HostID == "h-a1" {
			simA1 = &repA.Simulations[i]
		}
		if repA.Simulations[i].HostID == "h-a2" {
			simA2 = &repA.Simulations[i]
		}
	}
	if simA1 == nil || simA1.CanEvacuate {
		t.Fatalf("expected a1 evacuation to be blocked within Cluster A, got %+v", simA1)
	}
	if simA2 == nil || !simA2.CanEvacuate || simA2.RunningWorkloads != 0 {
		t.Fatalf("expected a2 (0 local workloads, Location=a1 filtered out) to be evacuable, got %+v", simA2)
	}
}
