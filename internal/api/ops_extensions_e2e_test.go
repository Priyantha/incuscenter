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

func TestPhase31To35AllTop6FeaturesE2E(t *testing.T) {
	srv, authSvc, handler, cleanup := newTestAPIServer(t, "phase31_35_e2e")
	defer cleanup()
	ctx := context.Background()

	// Seed demo host & admin user
	if err := srv.collector.SeedDemoHosts(ctx); err != nil {
		t.Fatalf("seed demo hosts: %v", err)
	}
	hosts, err := srv.collector.ListHosts(ctx)
	if err != nil || len(hosts) == 0 {
		t.Fatalf("expected seeded demo hosts, got %v %v", hosts, err)
	}
	hostID := hosts[0].ID

	adminUser, err := authSvc.CreateUser(ctx, "admin", "Admin", "Secret1234!", auth.RoleAdmin)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	tok, _, err := authSvc.IssueSession(ctx, adminUser, "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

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

	// 1. Proxmox VE Backup Inspect + Import
	pveConf := "hostname: pve-web-01\ncores: 2\nmemory: 2048\nostype: debian\nrootfs: local-lvm:vm-101-disk-0,size=25G\nunprivileged: 1\n"
	rr := doJSON(http.MethodPost, "/api/v1/proxmox/inspect", map[string]any{
		"filename":   "vzdump-lxc-101.conf",
		"raw_config": pveConf,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("proxmox inspect failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodPost, "/api/v1/proxmox/import", map[string]any{
		"target_host_id": hostID,
		"target_project": "default",
		"target_name":    "pve-web-01",
		"filename":       "vzdump-lxc-101.conf",
		"raw_config":     pveConf,
		"start_now":      true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("proxmox import failed: %d %s", rr.Code, rr.Body.String())
	}

	// 2. Instance OS Rebuild (with force_stop + start_after) & Blank KVM VM from ISO
	rr = doJSON(http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/pve-web-01/rebuild", map[string]any{
		"remote_alias": "ubuntu/26.04",
		"force_stop":   true,
		"start_after":  true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("instance rebuild failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/blank-iso-vm", map[string]any{
		"name":       "custom-iso-vm",
		"iso_pool":   "default",
		"iso_volume": "freebsd-14.iso",
		"root_size":  "40GiB",
		"cpu_limit":  "2",
		"start_now":  true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("blank iso vm failed: %d %s", rr.Code, rr.Body.String())
	}

	// 3. Automated Backup Verify (Checksum + Test-Restore) & Encrypted Backup Round-trip
	rr = doJSON(http.MethodPost, "/api/v1/backups/verify-policies", map[string]any{
		"name":           "Weekly pve-web-01",
		"host_id":        hostID,
		"instance_name":  "pve-web-01",
		"interval_hours": 168,
		"test_restore":   true,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create verify policy failed: %d %s", rr.Code, rr.Body.String())
	}
	var polResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &polResp)
	rr = doJSON(http.MethodPost, "/api/v1/backups/verify-now", map[string]any{
		"policy_id": polResp["id"],
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("run verify now failed: %d %s", rr.Code, rr.Body.String())
	}
	var verResp struct {
		Verification backupVerificationRecord `json:"verification"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &verResp)
	if verResp.Verification.Status != "passed" || !verResp.Verification.IntegrityOK || !verResp.Verification.RestoreOK || len(verResp.Verification.SHA256) != 64 {
		t.Fatalf("unexpected verification result: %+v", verResp.Verification)
	}
	// Encrypted export + decrypt verification
	rr = doJSON(http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/pve-web-01/backup/export-encrypted", map[string]any{
		"passphrase":    "SuperSecretPass123!",
		"instance_only": true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("encrypted backup export failed: %d %s", rr.Code, rr.Body.String())
	}
	plain, err := DecryptBackupBytes(rr.Body.Bytes(), "SuperSecretPass123!")
	if err != nil || len(plain) == 0 {
		t.Fatalf("decrypt backup failed: %v", err)
	}
	if _, err := DecryptBackupBytes(rr.Body.Bytes(), "WrongPass123!"); err == nil {
		t.Fatalf("expected decrypt with wrong passphrase to fail")
	}

	// 4. Shared SSH Key & Script Library + Batch Runner
	rr = doJSON(http.MethodPost, "/api/v1/automation/ssh-keys", map[string]any{
		"name":       "ops-ed25519",
		"public_key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl ops@incuscenter",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create ssh key failed: %d %s", rr.Code, rr.Body.String())
	}
	var keyResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &keyResp)
	rr = doJSON(http.MethodPost, "/api/v1/automation/ssh-keys/"+keyResp["id"].(string)+"/deploy", map[string]any{
		"targets": []map[string]any{
			{"host_id": hostID, "project": "default", "instance_name": "pve-web-01"},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("deploy ssh key failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = doJSON(http.MethodPost, "/api/v1/automation/scripts", map[string]any{
		"name":        "Check Uptime",
		"interpreter": "/bin/sh",
		"body":        "uptime && uname -a",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create script failed: %d %s", rr.Code, rr.Body.String())
	}
	var scResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &scResp)
	rr = doJSON(http.MethodPost, "/api/v1/automation/scripts/"+scResp["id"].(string)+"/execute", map[string]any{
		"targets": []map[string]any{
			{"host_id": hostID, "project": "default", "instance_name": "pve-web-01"},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("execute script failed: %d %s", rr.Code, rr.Body.String())
	}

	// 5. Monthly Traffic Quota + Enforcement + NAT Port Forward
	rr = doJSON(http.MethodPut, "/api/v1/traffic/quotas", map[string]any{
		"host_id":       hostID,
		"instance_name": "pve-web-01",
		"monthly_gb":    100,
		"direction":     "both",
		"action":        "stop",
		"warn_percent":  80,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("save traffic quota failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doJSON(http.MethodPost, "/api/v1/traffic/evaluate", map[string]any{
		"host_id":       hostID,
		"instance_name": "pve-web-01",
		"add_gb":        120.5,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("evaluate traffic quota failed: %d %s", rr.Code, rr.Body.String())
	}

	rr = doJSON(http.MethodPost, "/api/v1/port-forwards", map[string]any{
		"host_id":       hostID,
		"instance_name": "pve-web-01",
		"protocol":      "tcp",
		"host_port":     2222,
		"guest_port":    22,
		"description":   "SSH NAT forward",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create port forward failed: %d %s", rr.Code, rr.Body.String())
	}
	var pfResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &pfResp)
	rr = doJSON(http.MethodDelete, "/api/v1/port-forwards/"+pfResp["id"].(string), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete port forward failed: %d %s", rr.Code, rr.Body.String())
	}

	// 6. OTA Status + SHA256SUMS Parser
	rr = doJSON(http.MethodGet, "/api/v1/ops/ota/status", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("ota status failed: %d %s", rr.Code, rr.Body.String())
	}
	sums := ParseSHA256Sums("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  incuscenter-linux-amd64\n")
	if sums["incuscenter-linux-amd64"] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("ParseSHA256Sums failed: %+v", sums)
	}
}
