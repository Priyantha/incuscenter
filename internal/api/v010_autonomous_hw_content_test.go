package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"incuscenter/internal/auth"
)

func TestV010AutonomousHardwareContentAndClusterRouted(t *testing.T) {
	var (
		mu                  sync.Mutex
		startedInstances    []string
		migratedTargets     []string
		routedTargets       []string
		routedClusterCommit bool
		writtenEntries      []string
		writtenVolEntries   []string
		volBackupImported   bool
		volBackupProject    string
		failClusterMembers  bool
		hwPatchPayload      map[string]any
		uploadedAliasesHdr  string
	)

	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/1.0":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"environment":{"server":"incus","server_version":"7.8"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/cluster/members":
			mu.Lock()
			failCM := failClusterMembers
			mu.Unlock()
			if failCM {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"type":"error","error":"cluster members unavailable"}`))
				return
			}
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":[{"server_name":"node1","status":"Online"},{"server_name":"node2","status":"Online"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/storage-pools":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":[{"name":"ceph-pool","driver":"ceph"},{"name":"local-zfs","driver":"zfs"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/db-shared":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"db-shared","type":"virtual-machine","status":"Stopped","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/app-shared":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"app-shared","type":"virtual-machine","status":"Running","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}}}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/1.0/instances/web-local" || r.URL.Path == "/1.0/instances/app-local"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"web-local","type":"virtual-machine","status":"Stopped","expanded_devices":{"root":{"type":"disk","path":"/","pool":"local-zfs"}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/vm-gpu":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"vm-gpu","type":"virtual-machine","status":"Stopped","config":{"limits.cpu":"0-3","security.secureboot":"false"},"devices":{"gpu0":{"type":"gpu","pci":"0000:01:00.0","gputype":"sriov"}}}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/networks":
			target := r.URL.Query().Get("target")
			mu.Lock()
			if target != "" {
				routedTargets = append(routedTargets, target)
			} else {
				routedClusterCommit = true
			}
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/state"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			inst := ""
			if len(parts) >= 3 {
				inst = parts[2]
			}
			mu.Lock()
			startedInstances = append(startedInstances, inst)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-state","metadata":{"id":"op-state","status":"Running","status_code":103}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/1.0/instances/") && r.URL.Query().Get("target") != "":
			target := r.URL.Query().Get("target")
			mu.Lock()
			migratedTargets = append(migratedTargets, r.URL.Path+"?target="+target)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-mig","metadata":{"id":"op-mig","status":"Running","status_code":103}}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/1.0/instances/vm-gpu":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			hwPatchPayload = body
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-hw","metadata":{"id":"op-hw","status":"Running","status_code":103}}`))
		case r.Method == http.MethodHead && r.URL.Path == "/1.0/instances/src-vm/files":
			p := r.URL.Query().Get("path")
			switch p {
			case "/etc/app", "/etc/huge-dir":
				w.Header().Set("X-Incus-type", "directory")
				w.Header().Set("X-Incus-mode", "0755")
			case "/etc/app/link":
				w.Header().Set("X-Incus-type", "symlink")
				w.Header().Set("X-Incus-mode", "0777")
			case "/etc/huge-dir/giant.bin":
				w.Header().Set("X-Incus-type", "file")
				w.Header().Set("X-Incus-mode", "0644")
				w.Header().Set("Content-Length", "20971520")
			default:
				w.Header().Set("X-Incus-type", "file")
				w.Header().Set("X-Incus-mode", "0644")
				w.Header().Set("Content-Length", "5")
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/src-vm/files":
			p := r.URL.Query().Get("path")
			switch p {
			case "/etc/app":
				w.Header().Set("X-Incus-type", "directory")
				_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":["conf.ini","link"]}`))
			case "/etc/huge-dir":
				w.Header().Set("X-Incus-type", "directory")
				_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":["small.txt","giant.bin"]}`))
			case "/etc/app/link":
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write([]byte("/etc/app/conf.ini"))
			default:
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write([]byte("hello"))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances/dst-vm/files":
			mu.Lock()
			writtenEntries = append(writtenEntries, r.Header.Get("X-Incus-type")+":"+r.URL.Query().Get("path"))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodHead && r.URL.Path == "/1.0/storage-pools/default/volumes/custom/vol-src/files":
			p := r.URL.Query().Get("path")
			switch p {
			case "/dir":
				w.Header().Set("X-Incus-type", "directory")
				w.Header().Set("X-Incus-mode", "0755")
			case "/dir/sym":
				w.Header().Set("X-Incus-type", "symlink")
				w.Header().Set("X-Incus-mode", "0777")
			default:
				w.Header().Set("X-Incus-type", "file")
				w.Header().Set("X-Incus-mode", "0644")
				w.Header().Set("Content-Length", "4")
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/storage-pools/default/volumes/custom/vol-src/files":
			p := r.URL.Query().Get("path")
			switch p {
			case "/dir":
				w.Header().Set("X-Incus-type", "directory")
				_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":["a.txt","sym"]}`))
			case "/dir/sym":
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write([]byte("/dir/a.txt"))
			default:
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write([]byte("data"))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/storage-pools/default/volumes/custom/vol-dst/files":
			mu.Lock()
			writtenVolEntries = append(writtenVolEntries, r.Header.Get("X-Incus-type")+":"+r.URL.Query().Get("path"))
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/storage-pools/default/volumes/custom":
			body, _ := io.ReadAll(r.Body)
			if len(body) > 0 {
				mu.Lock()
				volBackupImported = true
				volBackupProject = r.URL.Query().Get("project")
				mu.Unlock()
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-volimp","metadata":{"id":"op-volimp","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/images/fp-gold-123/export":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("fake-golden-image-tarball"))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/images":
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			uploadedAliasesHdr = r.Header.Get("X-Incus-aliases")
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-img","metadata":{"id":"op-img","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/1.0/operations/"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"id":"op","status":"Success","status_code":200}}`))
		default:
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		}
	})

	if _, err := c.s.authSvc.CreateUser(context.Background(), "v010viewer", "Viewer", "StrongPass!1234", auth.RoleViewer); err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"username":"v010viewer","password":"StrongPass!1234"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	c.h.ServeHTTP(loginRec, loginReq)
	var viewerCookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == auth.SessionCookieName {
			viewerCookie = ck
		}
	}
	if viewerCookie == nil {
		t.Fatalf("viewer login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	opCookie := &http.Cookie{Name: auth.SessionCookieName, Value: c.session}
	const hostID = "target"

	doReq := func(cookie *http.Cookie, method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.AddCookie(cookie)
		if method == http.MethodPost || method == http.MethodPut {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		return rec
	}

	// 1a. Autonomous HA restart MUST reject execute=true without fencing_confirmed=true (409)
	t.Run("HA_Restart_Requires_Fencing_Confirmation", func(t *testing.T) {
		rec := doReq(opCookie, http.MethodPost, "/api/v1/ops/ha/restart-plan", []byte(`{
			"host_id":"`+hostID+`","failed_member":"node1","execute":true,"fencing_confirmed":false,
			"workloads":[{"name":"db-shared","pool_driver":"ceph"}]
		}`))
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 without fencing_confirmed, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	// 1b. Autonomous HA restart with fencing_confirmed=true verifies real Incus storage driver:
	// even if caller lies and sends driver="ceph" for web-local, server-side check sees local-zfs and REFUSES it!
	t.Run("HA_Restart_Executes_Shared_Only", func(t *testing.T) {
		rec := doReq(opCookie, http.MethodPost, "/api/v1/ops/ha/restart-plan", []byte(`{
			"failed_host_id":"node1","host_id":"`+hostID+`","execute":true,"fencing_confirmed":true,
			"instances":[{"name":"db-shared","driver":"ceph"},{"name":"web-local","driver":"ceph"}]
		}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Executed    bool `json:"executed"`
			Restartable int  `json:"restartable"`
			Restarted   int  `json:"restarted"`
			Decisions   []struct {
				Name   string `json:"name"`
				Driver string `json:"driver"`
				Action string `json:"action"`
			} `json:"decisions"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !out.Executed || out.Restarted != 1 || len(out.Decisions) != 2 || out.Decisions[0].Action != "restarted" || out.Decisions[1].Action != "refused" || out.Decisions[1].Driver != "zfs" {
			t.Fatalf("expected server-side verification to refuse spoofed web-local (zfs), got: %+v", out)
		}
	})

	// 2. Autonomous Maintenance migration verifies real Incus storage driver (blocks spoofed app-local)
	t.Run("Maintenance_Autonomous_Live_Migrate", func(t *testing.T) {
		rec := doReq(opCookie, http.MethodPost, "/api/v1/ops/maintenance/plan", []byte(`{
			"host_id":"`+hostID+`","member":"node1","target_member":"node2","execute":true,
			"instances":[{"name":"app-shared","driver":"ceph"},{"name":"app-local","driver":"ceph"}]
		}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Executed bool `json:"executed"`
			Migrated int  `json:"migrated"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !out.Executed || out.Migrated != 1 {
			t.Fatalf("unexpected maintenance output: %+v (raw: %s)", out, rec.Body.String())
		}
	})

	// 3. Autonomous Compute DRS executes 1 move then blocks immediate retry with 409 cooldown
	t.Run("Compute_DRS_Autonomous_And_Cooldown", func(t *testing.T) {
		payload := []byte(`{
			"host_id":"` + hostID + `","instance_name":"drs-vm","execute":true,"cooldown_sec":900,
			"hosts":[{"name":"node1","mem_known":true,"mem_pct":85},{"name":"node2","mem_known":true,"mem_pct":15}]
		}`)
		rec := doReq(opCookie, http.MethodPost, "/api/v1/ops/compute-drs/tick", payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on first DRS execute, got %d: %s", rec.Code, rec.Body.String())
		}
		rec2 := doReq(opCookie, http.MethodPost, "/api/v1/ops/compute-drs/tick", payload)
		if rec2.Code != http.StatusConflict {
			t.Fatalf("expected 409 on cooldown retry, got %d: %s", rec2.Code, rec2.Body.String())
		}
		// Non-cluster target must be rejected with 409 before migrating
		recBadTarget := doReq(opCookie, http.MethodPost, "/api/v1/ops/compute-drs/tick", []byte(`{
			"host_id":"`+hostID+`","instance_name":"drs-vm-2","execute":true,"cooldown_sec":900,
			"hosts":[{"name":"node1","mem_known":true,"mem_pct":85},{"name":"rogue-standalone","mem_known":true,"mem_pct":10}]
		}`))
		if recBadTarget.Code != http.StatusConflict {
			t.Fatalf("expected 409 for non-cluster DRS target, got %d: %s", recBadTarget.Code, recBadTarget.Body.String())
		}
		// Collector fallback with failing ListClusterMembers MUST fail closed with 502 (never mix foreign hosts)
		mu.Lock()
		failClusterMembers = true
		mu.Unlock()
		recFailCM := doReq(opCookie, http.MethodPost, "/api/v1/ops/compute-drs/tick", []byte(`{
			"host_id":"`+hostID+`","execute":false
		}`))
		mu.Lock()
		failClusterMembers = false
		mu.Unlock()
		if recFailCM.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 when cluster member list fails on collector fallback, got %d: %s", recFailCM.Code, recFailCM.Body.String())
		}
	})

	// 4. Cluster-wide routed network does per-member ?target=node1, ?target=node2 then cluster commit
	t.Run("Cluster_Wide_Routed_Network", func(t *testing.T) {
		rec := doReq(opCookie, http.MethodPost, "/api/v1/hosts/"+hostID+"/networks/routed", []byte(`{
			"name":"routed-cl0","ipv4_subnets":"203.0.113.0/24","parent":"eth0"
		}`))
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		mu.Lock()
		gotTargets := append([]string(nil), routedTargets...)
		gotCommit := routedClusterCommit
		mu.Unlock()
		if len(gotTargets) != 2 || !gotCommit {
			t.Fatalf("expected 2 per-member routed prepares + cluster commit, got targets=%v commit=%v", gotTargets, gotCommit)
		}
	})

	// 5. Recursive directory copy & symlink preservation (instances AND custom volumes)
	t.Run("Recursive_Dir_And_Symlink_Copy", func(t *testing.T) {
		// Without recursive=true, copying a directory must return 400
		recFail := doReq(opCookie, http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/src-vm/files/copy", []byte(`{
			"source_path":"/etc/app","target_instance":"dst-vm","target_path":"/etc/app-copy","recursive":false
		}`))
		if recFail.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for dir copy without recursive=true, got %d", recFail.Code)
		}

		// Instance recursive + symlink
		rec := doReq(opCookie, http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/src-vm/files/copy", []byte(`{
			"source_path":"/etc/app","target_instance":"dst-vm","target_path":"/etc/app-copy","recursive":true,"preserve_symlinks":true
		}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on recursive instance copy, got %d: %s", rec.Code, rec.Body.String())
		}
		mu.Lock()
		instWrites := append([]string(nil), writtenEntries...)
		mu.Unlock()
		joined := strings.Join(instWrites, ",")
		if !strings.Contains(joined, "directory:/etc/app-copy") || !strings.Contains(joined, "symlink:/etc/app-copy/link") {
			t.Fatalf("expected directory and symlink writes on instance, got %v", instWrites)
		}

		// Volume recursive + symlink
		recV := doReq(opCookie, http.MethodPost, "/api/v1/hosts/"+hostID+"/storage-pools/default/volumes/custom/vol-src/files/copy", []byte(`{
			"source_path":"/dir","target_volume":"vol-dst","target_path":"/dir-copy","recursive":true,"preserve_symlinks":true
		}`))
		if recV.Code != http.StatusOK {
			t.Fatalf("expected 200 on recursive volume copy, got %d: %s", recV.Code, recV.Body.String())
		}
		mu.Lock()
		volWrites := append([]string(nil), writtenVolEntries...)
		mu.Unlock()
		vJoined := strings.Join(volWrites, ",")
		if !strings.Contains(vJoined, "directory:/dir-copy") || !strings.Contains(vJoined, "symlink:/dir-copy/sym") {
			t.Fatalf("expected directory and symlink writes on volume, got %v", volWrites)
		}

		// Oversized directory (>16 MiB total) MUST return 413 with ZERO writes to dst-vm!
		mu.Lock()
		writesBefore := len(writtenEntries)
		mu.Unlock()
		recHuge := doReq(opCookie, http.MethodPost, "/api/v1/hosts/"+hostID+"/instances/src-vm/files/copy", []byte(`{
			"source_path":"/etc/huge-dir","target_instance":"dst-vm","target_path":"/etc/huge-copy","recursive":true,"preserve_symlinks":true
		}`))
		if recHuge.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 on oversized recursive dir copy, got %d: %s", recHuge.Code, recHuge.Body.String())
		}
		mu.Lock()
		writesAfter := len(writtenEntries)
		mu.Unlock()
		if writesAfter != writesBefore {
			t.Fatalf("oversized recursive dir copy MUST write 0 entries before failing with 413 (wrote %d)", writesAfter-writesBefore)
		}
	})

	// 6. Content Library multi-host sync exports from source and uploads with alias+description
	t.Run("Content_Library_Multi_Host_Sync", func(t *testing.T) {
		// Seed alias in image_library_aliases
		_, err := c.s.db.Exec(`INSERT INTO image_library_aliases (alias, fingerprint, source_host_id, description) VALUES ('ubuntu-gold', 'fp-gold-123', ?, 'Golden Ubuntu 24.04')`, hostID)
		if err != nil {
			t.Fatalf("seed alias: %v", err)
		}
		rec := doReq(opCookie, http.MethodPost, "/api/v1/images/library/sync", []byte(`{
			"alias":"ubuntu-gold","target_host_ids":["`+hostID+`"]
		}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on image sync, got %d: %s", rec.Code, rec.Body.String())
		}
		mu.Lock()
		gotHdr := uploadedAliasesHdr
		mu.Unlock()
		if !strings.Contains(gotHdr, "alias=ubuntu-gold") || !strings.Contains(gotHdr, "description=Golden+Ubuntu+24.04") {
			t.Fatalf("expected X-Incus-aliases header with alias and description, got %q", gotHdr)
		}
		recDrift := doReq(viewerCookie, http.MethodGet, "/api/v1/images/library/status", nil)
		if recDrift.Code != http.StatusOK || !strings.Contains(recDrift.Body.String(), `"ubuntu-gold"`) {
			t.Fatalf("expected 200 with ubuntu-gold drift status, got %d: %s", recDrift.Code, recDrift.Body.String())
		}
	})

	// 7. Custom storage volume backup import (with explicit project query parameter)
	t.Run("Custom_Volume_Backup_Import", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/hosts/"+hostID+"/storage-pools/default/volumes/custom/import-backup?name=restored-vol&project=tenant-a", bytes.NewReader([]byte("tar-archive-bytes")))
		req.AddCookie(opCookie)
		req.Header.Set("Content-Type", "application/octet-stream")
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 on volume backup import, got %d: %s", rec.Code, rec.Body.String())
		}
		mu.Lock()
		imported := volBackupImported
		gotProj := volBackupProject
		mu.Unlock()
		if !imported || gotProj != "tenant-a" {
			t.Fatalf("expected mock Incus to receive volume backup stream in project tenant-a, got imported=%v project=%q", imported, gotProj)
		}
	})

	// 8. Virtual Hardware & CPU Topology PATCH (viewer 403, operator 200 with GPU/PCI ReBAR/USB/vTPM)
	t.Run("Virtual_Hardware_And_RBAC", func(t *testing.T) {
		body := []byte(`{
			"limits_cpu":"0-3","limits_cpu_nodes":"0","secure_boot":false,"enable_tpm":true,
			"gpu":{"pci":"0000:01:00.0","gputype":"sriov"},
			"pci":{"address":"0000:02:00.0","rebar":true},
			"usb":{"vendorid":"046d","productid":"c52b"}
		}`)
		recV := doReq(viewerCookie, http.MethodPut, "/api/v1/hosts/"+hostID+"/instances/vm-gpu/hardware", body)
		if recV.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for viewer hardware edit, got %d", recV.Code)
		}
		recOp := doReq(opCookie, http.MethodPut, "/api/v1/hosts/"+hostID+"/instances/vm-gpu/hardware", body)
		if recOp.Code != http.StatusOK {
			t.Fatalf("expected 200 for operator hardware edit, got %d: %s", recOp.Code, recOp.Body.String())
		}
		mu.Lock()
		gotHW := hwPatchPayload
		mu.Unlock()
		devs, _ := gotHW["devices"].(map[string]any)
		if _, ok := devs["gpu0"]; !ok {
			t.Fatalf("expected gpu0 device in PATCH payload, got %+v", gotHW)
		}
		if _, ok := devs["vtpm"]; !ok {
			t.Fatalf("expected vtpm device in PATCH payload, got %+v", gotHW)
		}
		if pciDev, ok := devs["pci0"].(map[string]any); !ok || pciDev["pci.rebar"] != "true" {
			t.Fatalf("expected pci0 with pci.rebar=true, got %+v", devs["pci0"])
		}

		// GET hardware inspects attached devices
		recGet := doReq(opCookie, http.MethodGet, "/api/v1/hosts/"+hostID+"/instances/vm-gpu/hardware", nil)
		if recGet.Code != http.StatusOK || !strings.Contains(recGet.Body.String(), `"gpu0"`) {
			t.Fatalf("expected GET hardware to list gpu0, got %d: %s", recGet.Code, recGet.Body.String())
		}

		// Detach gpu0 via remove_devices sends null in PATCH devices map
		recDel := doReq(opCookie, http.MethodPut, "/api/v1/hosts/"+hostID+"/instances/vm-gpu/hardware", []byte(`{"remove_devices":["gpu0"]}`))
		if recDel.Code != http.StatusOK {
			t.Fatalf("expected 200 on hardware detach, got %d: %s", recDel.Code, recDel.Body.String())
		}
		mu.Lock()
		delDevs, _ := hwPatchPayload["devices"].(map[string]any)
		mu.Unlock()
		val, exists := delDevs["gpu0"]
		if !exists || val != nil {
			t.Fatalf("expected gpu0: null in PATCH payload for detach, got exists=%v val=%v", exists, val)
		}
	})
}
