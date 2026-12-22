package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

func TestIncus78Day1Support(t *testing.T) {
	var (
		mu                sync.Mutex
		createdNetPayload map[string]any
		importCopyHeader  string
		repairAction      string
		lokiPatchConfig   map[string]string
		projPatchConfig   map[string]string
		projPatchMethod   string
		projPatchHasDesc  bool
		fileWriteCount    int
		imageAliasesHdr   string
		createdVMCfg      map[string]any
	)

	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/1.0":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"api_extensions":["network_type_routed","backup_import_copy","amd_sev_snp","projects_restricted_migrations_servers","projects_restricted_networks_peers","authorization_view_sensitive","storage_volume_snapshot_state","logging_loki_tenant","instances_debug_repair_discard_bitmaps","image_import_alias_description"],"environment":{"server":"incus","server_version":"7.8"}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/networks":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			createdNetPayload = body
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances" && r.Header.Get("Content-Type") == "application/octet-stream":
			mu.Lock()
			importCopyHeader = r.Header.Get("X-Incus-copy")
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-imp","metadata":{"id":"op-imp","status":"Running","status_code":103}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			createdVMCfg = body
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-vm","metadata":{"id":"op-vm","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/web-01":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"web-01","type":"virtual-machine","status":"Running","config":{"limits.cpu":"2","cloud-init.user-data":"secret-token","environment.DB_PASS":"hunter2","user.api_key":"topsecret","systemd.credential.db":"pw"}}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/snapshots/snap0/state"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"usage":{"total":4194304}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances/vm-01/debug/repair":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			repairAction = body["action"]
			mu.Unlock()
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/1.0":
			var body struct {
				Config map[string]string `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			lokiPatchConfig = body.Config
			mu.Unlock()
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case (r.Method == http.MethodPatch || r.Method == http.MethodPut) && r.URL.Path == "/1.0/projects/tenant-a":
			var raw map[string]any
			_ = json.NewDecoder(r.Body).Decode(&raw)
			cfg := map[string]string{}
			if cm, ok := raw["config"].(map[string]any); ok {
				for k, v := range cm {
					cfg[k], _ = v.(string)
				}
			}
			mu.Lock()
			projPatchMethod = r.Method
			_, projPatchHasDesc = raw["description"]
			projPatchConfig = cfg
			mu.Unlock()
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case r.Method == http.MethodHead && strings.HasSuffix(r.URL.Path, "/files"):
			w.Header().Set("X-Incus-type", "file")
			w.Header().Set("X-Incus-uid", "0")
			w.Header().Set("X-Incus-gid", "0")
			w.Header().Set("X-Incus-mode", "0644")
			if r.URL.Query().Get("path") == "/var/huge.bin" {
				w.Header().Set("Content-Length", "20971520") // 20 MiB > 16 MiB limit
			} else {
				w.Header().Set("Content-Length", "122")
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files"):
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Incus-type", "file")
			_, _ = w.Write([]byte("127.0.0.1 localhost\n"))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/images":
			mu.Lock()
			imageAliasesHdr = r.Header.Get("X-Incus-aliases")
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-img","metadata":{"id":"op-img","status":"Running","status_code":103}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/files"):
			mu.Lock()
			fileWriteCount++
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/internal/debug/locks":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("[]\n"))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/operations/"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"id":"op-ok","status":"Success","status_code":200}}`))
		default:
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		}
	})

	// Create a read-only viewer user to test authorization_view_sensitive redaction.
	if _, err := c.s.authSvc.CreateUser(context.Background(), "viewer78", "Viewer 78", "ViewerPass12345!", auth.RoleViewer); err != nil {
		t.Fatalf("create viewer78: %v", err)
	}
	vLogin := httptest.NewRecorder()
	vReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"viewer78","password":"ViewerPass12345!"}`))
	vReq.Header.Set("Content-Type", "application/json")
	c.h.ServeHTTP(vLogin, vReq)
	var viewerCookie *http.Cookie
	for _, ck := range vLogin.Result().Cookies() {
		if ck.Name == "incuscenter_session" {
			viewerCookie = ck
		}
	}
	if viewerCookie == nil {
		t.Fatal("viewer78 login failed")
	}

	// 1. Capabilities check reports all 10 Incus 7.8 extensions.
	rrCaps := c.call(t, "GET", "hosts/target/capabilities/7.8", nil)
	if rrCaps.Code != http.StatusOK || !strings.Contains(rrCaps.Body.String(), `"supported_count":10`) {
		t.Fatalf("capabilities/7.8 failed: %d %s", rrCaps.Code, rrCaps.Body.String())
	}

	// 2. Managed routed network (network_type_routed).
	rrNet := c.call(t, "POST", "hosts/target/networks/routed", map[string]any{
		"name": "routed0", "ipv4_subnets": "203.0.113.0/24", "ipv6_subnets": "2001:db8:1234::/64", "parent": "eth0", "vlan": "100",
	})
	if rrNet.Code != http.StatusCreated {
		t.Fatalf("create routed network failed: %d %s", rrNet.Code, rrNet.Body.String())
	}
	mu.Lock()
	if createdNetPayload["type"] != "routed" {
		t.Fatalf("expected type=routed, got %+v", createdNetPayload)
	}
	mu.Unlock()

	// 3. Backup import as copy (backup_import_copy -> X-Incus-copy: true).
	impReq := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/target/instances/import-backup?name=c2&pool=default&copy=true", bytes.NewReader([]byte("dummy-tar")))
	impReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: c.session})
	impRec := httptest.NewRecorder()
	c.h.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusCreated {
		t.Fatalf("import-backup --copy failed: %d %s", impRec.Code, impRec.Body.String())
	}
	mu.Lock()
	if importCopyHeader != "true" {
		t.Fatalf("expected X-Incus-copy: true header, got %q", importCopyHeader)
	}
	mu.Unlock()

	// 4. AMD SEV-SNP VM creation (amd_sev_snp).
	conn, _, err := c.s.collector.GetConnector(context.Background(), "target")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.CreateInstance(context.Background(), incus.InstanceCreateSpec{
		Project: "default", Name: "sev-vm", Type: "virtual-machine", SourceType: "none",
		SecuritySEV: true, SecuritySEVSNP: true,
	}); err != nil {
		t.Fatalf("create SEV-SNP VM failed: %v", err)
	}
	mu.Lock()
	cfgMap, _ := createdVMCfg["config"].(map[string]any)
	if cfgMap["security.sev"] != "true" || cfgMap["security.sev.policy.snp"] != "true" {
		t.Fatalf("expected security.sev and security.sev.policy.snp=true, got %+v", cfgMap)
	}
	mu.Unlock()

	// 5. Storage volume snapshot state (storage_volume_snapshot_state).
	rrVolState := c.call(t, "GET", "hosts/target/storage-pools/default/volumes/custom/vol1/snapshots/snap0/state", nil)
	if rrVolState.Code != http.StatusOK || !strings.Contains(rrVolState.Body.String(), "4194304") {
		t.Fatalf("volume snapshot state failed: %d %s", rrVolState.Code, rrVolState.Body.String())
	}

	// 6. Instance debug repair (discard-bitmaps).
	rrRepBad := c.call(t, "POST", "hosts/target/instances/vm-01/repair", map[string]string{"action": "invalid"})
	if rrRepBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid repair action, got %d", rrRepBad.Code)
	}
	rrRep := c.call(t, "POST", "hosts/target/instances/vm-01/repair", map[string]string{"action": "discard-bitmaps"})
	if rrRep.Code != http.StatusOK {
		t.Fatalf("repair discard-bitmaps failed: %d %s", rrRep.Code, rrRep.Body.String())
	}
	mu.Lock()
	if repairAction != "discard-bitmaps" {
		t.Fatalf("expected repair action discard-bitmaps, got %q", repairAction)
	}
	mu.Unlock()

	// 7. Loki multi-tenant logging (logging_loki_tenant) + SSRF metadata block!
	if rrLokiSSRF := c.call(t, "POST", "hosts/target/logging/loki", map[string]string{
		"name": "loki01", "address": "http://169.254.169.254/latest/meta-data", "tenant": "evil",
	}); rrLokiSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 SSRF block for Loki metadata address, got %d: %s", rrLokiSSRF.Code, rrLokiSSRF.Body.String())
	}
	rrLoki := c.call(t, "POST", "hosts/target/logging/loki", map[string]string{
		"name": "loki01", "address": "https://10.50.0.50:3100", "tenant": "incus-prod", "types": "lifecycle,logging",
	})
	if rrLoki.Code != http.StatusOK {
		t.Fatalf("configure Loki failed: %d %s", rrLoki.Code, rrLoki.Body.String())
	}
	mu.Lock()
	if lokiPatchConfig["logging.loki01.target.tenant"] != "incus-prod" {
		t.Fatalf("expected logging.loki01.target.tenant=incus-prod, got %+v", lokiPatchConfig)
	}
	mu.Unlock()

	// 8. Restricted project migrations_servers & networks_peers MUST use PATCH (never PUT)
	// and MUST NOT wipe description or force restricted=true unless requested!
	rrProj := c.call(t, "PATCH", "hosts/target/projects/tenant-a/restrictions-78", map[string]string{
		"restricted_migrations_servers": "incus01,incus02",
		"restricted_networks_peers":     "shared-net",
	})
	if rrProj.Code != http.StatusOK {
		t.Fatalf("project 7.8 restrictions failed: %d %s", rrProj.Code, rrProj.Body.String())
	}
	mu.Lock()
	if projPatchMethod != http.MethodPatch {
		t.Fatalf("expected PATCH /1.0/projects/tenant-a (never PUT), got %s", projPatchMethod)
	}
	if projPatchHasDesc {
		t.Fatalf("empty description must not be sent on PATCH (would wipe existing description)")
	}
	if _, forced := projPatchConfig["restricted"]; forced {
		t.Fatalf("restricted must not be forced to true unless explicitly requested: %+v", projPatchConfig)
	}
	if projPatchConfig["restricted.migrations.servers"] != "incus01,incus02" || projPatchConfig["restricted.networks.peers"] != "shared-net" {
		t.Fatalf("unexpected project restrictions config: %+v", projPatchConfig)
	}
	mu.Unlock()

	// 9. authorization_view_sensitive: viewer sees limits.cpu but NOT cloud-init/environment/user/systemd.credential;
	// admin still sees all keys.
	vGetReq := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/target/instances/web-01", nil)
	vGetReq.AddCookie(viewerCookie)
	vGetRec := httptest.NewRecorder()
	c.h.ServeHTTP(vGetRec, vGetReq)
	if vGetRec.Code != http.StatusOK {
		t.Fatalf("viewer get instance failed: %d %s", vGetRec.Code, vGetRec.Body.String())
	}
	vBody := vGetRec.Body.String()
	for _, secret := range []string{"secret-token", "hunter2", "topsecret", "systemd.credential.db"} {
		if strings.Contains(vBody, secret) {
			t.Fatalf("viewer leaked sensitive key %q in %s", secret, vBody)
		}
	}
	if !strings.Contains(vBody, `"limits.cpu":"2"`) {
		t.Fatalf("viewer should still see non-sensitive limits.cpu, got %s", vBody)
	}
	aGetRec := c.call(t, "GET", "hosts/target/instances/web-01", nil)
	if !strings.Contains(aGetRec.Body.String(), "secret-token") {
		t.Fatalf("admin should see full instance config, got %s", aGetRec.Body.String())
	}

	// 10. IncusOS native metrics parser (incusos_* from /1.0/metrics).
	parsedOS := incus.ParseIncusOSMetrics("# HELP incusos_uptime_seconds Uptime\nincusos_uptime_seconds 12345\nincusos_service_running{unit=\"incus\"} 1\nincus_cpu_seconds_total{name=\"c1\"} 5\n")
	if parsedOS["incusos_uptime_seconds"] != 12345 || parsedOS[`incusos_service_running{unit=incus}`] != 1 {
		t.Fatalf("unexpected parsed IncusOS metrics: %+v", parsedOS)
	}
	if _, leaked := parsedOS["incus_cpu_seconds_total"]; leaked {
		t.Fatalf("ParseIncusOSMetrics must only extract incusos_* metrics")
	}

	// 11. Instance File Info (HEAD /files) & Cross-Instance File Copy + RBAC (viewer 403).
	rrInfo := c.call(t, "GET", "hosts/target/instances/web-01/files/info?path=/etc/hosts", nil)
	if rrInfo.Code != http.StatusOK || !strings.Contains(rrInfo.Body.String(), `"mode":"0644"`) || !strings.Contains(rrInfo.Body.String(), `"size":122`) {
		t.Fatalf("file info failed: %d %s", rrInfo.Code, rrInfo.Body.String())
	}
	vInfoReq := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/target/instances/web-01/files/info?path=/etc/hosts", nil)
	vInfoReq.AddCookie(viewerCookie)
	vInfoRec := httptest.NewRecorder()
	c.h.ServeHTTP(vInfoRec, vInfoReq)
	if vInfoRec.Code != http.StatusForbidden {
		t.Fatalf("expected viewer 403 on file info, got %d", vInfoRec.Code)
	}
	rrCopy := c.call(t, "POST", "hosts/target/instances/web-01/files/copy", map[string]string{
		"source_path": "/etc/hosts", "target_instance": "web-02", "target_path": "/etc/hosts.bak",
	})
	if rrCopy.Code != http.StatusOK || !strings.Contains(rrCopy.Body.String(), `"bytes":20`) {
		t.Fatalf("cross-instance file copy failed: %d %s", rrCopy.Code, rrCopy.Body.String())
	}
	// Oversized file (>16 MiB) MUST fail closed with 413 Request Entity Too Large and NEVER write!
	mu.Lock()
	writesBefore := fileWriteCount
	mu.Unlock()
	rrCopyBig := c.call(t, "POST", "hosts/target/instances/web-01/files/copy", map[string]string{
		"source_path": "/var/huge.bin", "target_instance": "web-02", "target_path": "/var/huge.bin",
	})
	if rrCopyBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized file copy, got %d: %s", rrCopyBig.Code, rrCopyBig.Body.String())
	}
	mu.Lock()
	if fileWriteCount != writesBefore {
		t.Fatalf("oversized file copy must not write to target instance (writes %d -> %d)", writesBefore, fileWriteCount)
	}
	mu.Unlock()

	// 12. Incus 7.8 /internal/debug/locks diagnostic endpoint (admin only).
	rrLocks := c.call(t, "GET", "hosts/target/debug/locks", nil)
	if rrLocks.Code != http.StatusOK || !strings.Contains(rrLocks.Body.String(), `"locks":"[]\n"`) {
		t.Fatalf("debug locks failed: %d %s", rrLocks.Code, rrLocks.Body.String())
	}

	// 13. Custom Storage Volume File Info (#7) & File Copy (#6) + 413 oversized guard.
	rrVolInfo := c.call(t, "GET", "hosts/target/storage-pools/default/volumes/custom/vol1/files/info?path=/data/app.conf", nil)
	if rrVolInfo.Code != http.StatusOK || !strings.Contains(rrVolInfo.Body.String(), `"mode":"0644"`) {
		t.Fatalf("volume file info failed: %d %s", rrVolInfo.Code, rrVolInfo.Body.String())
	}
	vVolInfoReq := httptest.NewRequest(http.MethodGet, "/api/v1/hosts/target/storage-pools/default/volumes/custom/vol1/files/info?path=/data/app.conf", nil)
	vVolInfoReq.AddCookie(viewerCookie)
	vVolInfoRec := httptest.NewRecorder()
	c.h.ServeHTTP(vVolInfoRec, vVolInfoReq)
	if vVolInfoRec.Code != http.StatusForbidden {
		t.Fatalf("expected viewer 403 on volume file info, got %d", vVolInfoRec.Code)
	}
	rrVolCopy := c.call(t, "POST", "hosts/target/storage-pools/default/volumes/custom/vol1/files/copy", map[string]string{
		"source_path": "/data/app.conf", "target_volume": "vol2", "target_path": "/data/app.conf.bak",
	})
	if rrVolCopy.Code != http.StatusOK || !strings.Contains(rrVolCopy.Body.String(), `"bytes":20`) {
		t.Fatalf("volume file copy failed: %d %s", rrVolCopy.Code, rrVolCopy.Body.String())
	}
	mu.Lock()
	volWritesBefore := fileWriteCount
	mu.Unlock()
	rrVolCopyBig := c.call(t, "POST", "hosts/target/storage-pools/default/volumes/custom/vol1/files/copy", map[string]string{
		"source_path": "/var/huge.bin", "target_volume": "vol2", "target_path": "/var/huge.bin",
	})
	if rrVolCopyBig.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized volume file copy, got %d: %s", rrVolCopyBig.Code, rrVolCopyBig.Body.String())
	}
	mu.Lock()
	if fileWriteCount != volWritesBefore {
		t.Fatalf("oversized volume file copy must not write to target volume")
	}
	mu.Unlock()

	// 14. Image upload with alias + description in X-Incus-aliases (image_import_alias_description).
	imgReq := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/target/images/upload?alias=ubuntu-gold&alias_description=Golden+Ubuntu+Image&public=true", bytes.NewReader([]byte("dummy-image-tar")))
	imgReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: c.session})
	imgRec := httptest.NewRecorder()
	c.h.ServeHTTP(imgRec, imgReq)
	if imgRec.Code != http.StatusCreated {
		t.Fatalf("image upload with alias description failed: %d %s", imgRec.Code, imgRec.Body.String())
	}
	mu.Lock()
	if !strings.Contains(imageAliasesHdr, "alias=ubuntu-gold") || !strings.Contains(imageAliasesHdr, "description=Golden+Ubuntu+Image") {
		t.Fatalf("expected X-Incus-aliases with alias and description, got %q", imageAliasesHdr)
	}
	mu.Unlock()
}
