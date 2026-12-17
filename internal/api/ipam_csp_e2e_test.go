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

func TestIPAMProvidersAuditChainResizeAndOvercommitE2E(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "ipam_csp_e2e")
	defer cleanup()
	ctx := context.Background()

	if err := srv.collector.SeedDemoHosts(ctx); err != nil {
		t.Fatalf("seed demo hosts: %v", err)
	}
	hosts, _ := srv.collector.ListHosts(ctx)
	hostID := hosts[0].ID

	adminUser, _ := authSvc.CreateUser(ctx, "admin", "Admin", "Secret1234!", auth.RoleAdmin)
	tok, _, _ := authSvc.IssueSession(ctx, adminUser, "127.0.0.1", "test")

	doJSON := func(method, path string, body any) *httptest.ResponseRecorder {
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

	// 1. OVH Failover IP Pool (requires vMAC + generates on-link /32 Netplan)
	rr := doJSON(http.MethodPost, "/api/v1/ipam/pools", map[string]any{
		"name":             "OVH Gravelines Failover",
		"provider_profile": "ovh_vmac",
		"cidr":             "51.210.10.0/29",
		"gateway":          "51.210.10.254",
		"host_id":          hostID,
		"parent_interface": "eno1",
		"cooldown_minutes": 120,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create OVH pool failed: %d %s", rr.Code, rr.Body.String())
	}
	var ovhPool map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &ovhPool)
	ovhPoolID := ovhPool["id"].(string)

	// Add IP without vMAC -> allocation must reject without vMAC
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools/"+ovhPoolID+"/ips", map[string]any{
		"ip_address": "51.210.10.2",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("add OVH IP failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools/"+ovhPoolID+"/allocate", map[string]any{
		"host_id":       hostID,
		"instance_name": "app-web",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when OVH vMAC missing, got %d", rr.Code)
	}

	// Allocate with OVH vMAC -> succeeds and produces on-link: true + /32 + hwaddr
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools/"+ovhPoolID+"/allocate", map[string]any{
		"host_id":        hostID,
		"instance_name":  "app-web",
		"vmac":           "02:00:00:aa:bb:cc",
		"apply_to_incus": true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("allocate OVH IP with vMAC failed: %d %s", rr.Code, rr.Body.String())
	}
	var allocResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &allocResp)
	netplan := allocResp["netplan_yaml"].(string)
	if !strings.Contains(netplan, "on-link: true") || !strings.Contains(netplan, "51.210.10.2/32") || !strings.Contains(netplan, "51.210.10.254") {
		t.Fatalf("unexpected OVH netplan: %s", netplan)
	}

	// Release IP -> enters cooldown, so immediate re-allocation must return 409 Conflict!
	allocID := allocResp["allocation_id"].(string)
	rr = doJSON(http.MethodPost, "/api/v1/ipam/allocations/"+allocID+"/release", map[string]any{})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"status":"cooldown"`) {
		t.Fatalf("release IP to cooldown failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools/"+ovhPoolID+"/allocate", map[string]any{
		"host_id":       hostID,
		"instance_name": "app-db",
		"vmac":          "02:00:00:aa:bb:cc",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict while IP is in cooldown, got %d %s", rr.Code, rr.Body.String())
	}

	// 2. Hetzner Routed Pool (auto-populate, nictype=routed, no vMAC needed)
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools", map[string]any{
		"name":             "Hetzner FSN1 Routed /29",
		"provider_profile": "hetzner_routed",
		"cidr":             "95.216.50.0/29",
		"host_id":          hostID,
		"auto_populate":    true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create Hetzner pool failed: %d %s", rr.Code, rr.Body.String())
	}
	var hzPool map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &hzPool)
	rr = doJSON(http.MethodPost, "/api/v1/ipam/pools/"+hzPool["id"].(string)+"/allocate", map[string]any{
		"host_id":       hostID,
		"instance_name": "app-db",
	})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"nictype":"routed"`) {
		t.Fatalf("allocate Hetzner routed IP failed: %d %s", rr.Code, rr.Body.String())
	}

	// 3. Self-Service Online Resize
	rr = doJSON(http.MethodPost, "/api/v1/tenant/instances/"+hostID+"/app-web/resize", map[string]any{
		"vcpu":           4,
		"memory_mb":      4096,
		"disk_gb":        50,
		"nic_limit_mbit": 250,
	})
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"status":"resized"`) {
		t.Fatalf("instance resize failed: %d %s", rr.Code, rr.Body.String())
	}

	// 4. Host Capacity Overcommit Ratios
	rr = doJSON(http.MethodPut, "/api/v1/ops/overcommit/"+hostID, map[string]any{
		"cpu_ratio":     4.0,
		"ram_ratio":     1.5,
		"storage_ratio": 2.0,
		"notes":         "VPS oversubscription tier",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("save overcommit failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodGet, "/api/v1/ops/overcommit", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"cpu_ratio":4`) {
		t.Fatalf("list overcommit failed: %d %s", rr.Code, rr.Body.String())
	}

	// 5. Tamper-Evident Audit Chain Verification (valid -> then tampered -> detected!)
	rr = doJSON(http.MethodGet, "/api/v1/audit/verify-chain", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("verify audit chain failed: %d %s", rr.Code, rr.Body.String())
	}
	var chainRep auth.AuditChainReport
	_ = json.Unmarshal(rr.Body.Bytes(), &chainRep)
	if !chainRep.Valid || chainRep.CheckedRows < 5 {
		t.Fatalf("expected valid audit chain with >=5 rows, got %+v", chainRep)
	}

	// Tamper with one audit row directly in DB and confirm cryptographic detection!
	_, _ = srv.db.ExecContext(ctx, `UPDATE audit_logs SET action = 'tampered.action' WHERE id = (SELECT MIN(id) FROM audit_logs WHERE entry_hash != '')`)
	rr = doJSON(http.MethodGet, "/api/v1/audit/verify-chain", nil)
	_ = json.Unmarshal(rr.Body.Bytes(), &chainRep)
	if chainRep.Valid || chainRep.FirstBrokenID == 0 {
		t.Fatalf("expected tampered audit chain to fail verification, got %+v", chainRep)
	}
}
