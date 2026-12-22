package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"incuscenter/internal/auth"
)

func TestV010SchedulersAndUnifiedBackupCenter(t *testing.T) {
	// 1. Maintenance window helper (same-day, overnight, empty)
	if !inMaintenanceWindow("", time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)) {
		t.Fatal("empty window should always allow")
	}
	if !inMaintenanceWindow("02:00-05:00", time.Date(2026, 12, 22, 3, 30, 0, 0, time.UTC)) {
		t.Fatal("03:30 should be inside 02:00-05:00")
	}
	if inMaintenanceWindow("02:00-05:00", time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)) {
		t.Fatal("06:00 should be outside 02:00-05:00")
	}
	if !inMaintenanceWindow("22:00-04:00", time.Date(2026, 12, 22, 1, 15, 0, 0, time.UTC)) {
		t.Fatal("01:15 should be inside overnight 22:00-04:00")
	}

	var (
		mu             sync.Mutex
		restoreCopyHdr string
		restoreCalls   int
		syncedAliasHdr string
		haNode2Status  string
		startedByHA    []string
	)
	haNode2Status = "Online"
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/1.0":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"environment":{"server":"incus","server_version":"7.8"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/cluster/members":
			mu.Lock()
			st := haNode2Status
			mu.Unlock()
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":[{"server_name":"node1","status":"Online"},{"server_name":"node2","status":"` + st + `"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/storage-pools":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":[{"name":"ceph-pool","driver":"ceph"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":[{"name":"intentional-stop","status":"Stopped","location":"node1","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}},{"name":"failed-node-vm","status":"Stopped","location":"node2","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/intentional-stop":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"intentional-stop","status":"Stopped","location":"node1","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/instances/failed-node-vm":
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"name":"failed-node-vm","status":"Stopped","location":"node2","expanded_devices":{"root":{"type":"disk","path":"/","pool":"ceph-pool"}}}}`))
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/state"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) >= 3 {
				mu.Lock()
				startedByHA = append(startedByHA, parts[2])
				mu.Unlock()
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-ha","metadata":{"id":"op-ha","status":"Running","status_code":103}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances/web-oci/backups":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-bk","metadata":{"id":"op-bk","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/1.0/instances/web-oci/backups/") && strings.HasSuffix(r.URL.Path, "/export"):
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write([]byte("fake-oci-backup-tarball-payload"))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/1.0/instances/web-oci/backups/"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/instances" && r.Header.Get("Content-Type") == "application/octet-stream":
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			restoreCopyHdr = r.Header.Get("X-Incus-copy")
			restoreCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-rst","metadata":{"id":"op-rst","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/1.0/images/fp-sched-1/export":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("golden-image-bytes"))
		case r.Method == http.MethodPost && r.URL.Path == "/1.0/images":
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			syncedAliasHdr = r.Header.Get("X-Incus-aliases")
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"type":"async","status_code":100,"operation":"/1.0/operations/op-img","metadata":{"id":"op-img","status":"Running","status_code":103}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/1.0/operations/"):
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{"id":"op","status":"Success","status_code":200}}`))
		default:
			_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
		}
	})

	opCookie := &http.Cookie{Name: auth.SessionCookieName, Value: c.session}
	doReq := func(method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.AddCookie(opCookie)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		return rec
	}

	// 2. Background Scheduler + Circuit Breaker + Reset + Image Sync execution
	t.Run("Autonomous_Scheduler_Circuit_Breaker_And_Sync", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/ops/schedulers", []byte(`{
			"name":"nightly-sync","kind":"image_sync","host_id":"target","target_host_ids":["target"],
			"alias":"sched-gold","interval_minutes":60,"max_failures":2
		}`))
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 creating scheduler, got %d: %s", rec.Code, rec.Body.String())
		}
		var created struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &created)

		// Alias not seeded yet -> 2 failures trip circuit breaker!
		if r1 := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil); r1.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 on failure 1, got %d", r1.Code)
		}
		if r2 := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil); r2.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 on failure 2, got %d", r2.Code)
		}
		if r3 := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil); r3.Code != http.StatusConflict {
			t.Fatalf("expected 409 when circuit breaker is open, got %d: %s", r3.Code, r3.Body.String())
		}

		// Reset circuit & seed alias -> run succeeds!
		if rr := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/reset-circuit", nil); rr.Code != http.StatusOK {
			t.Fatalf("expected 200 resetting circuit, got %d", rr.Code)
		}
		if _, err := c.s.db.Exec(`INSERT INTO image_library_aliases (alias, fingerprint, source_host_id, description) VALUES ('sched-gold', 'fp-sched-1', 'target', 'Scheduled Gold')`); err != nil {
			t.Fatalf("seed alias: %v", err)
		}
		if r4 := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil); r4.Code != http.StatusOK {
			t.Fatalf("expected 200 after reset & seed, got %d: %s", r4.Code, r4.Body.String())
		}
		mu.Lock()
		gotAlias := syncedAliasHdr
		mu.Unlock()
		if !strings.Contains(gotAlias, "alias=sched-gold") {
			t.Fatalf("expected X-Incus-aliases with sched-gold, got %q", gotAlias)
		}
	})

	// 2b. HA scheduler MUST NOT start intentionally stopped instances on Online members!
	t.Run("HA_Scheduler_Only_Restarts_Offline_Member_Workloads", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/api/v1/ops/schedulers", []byte(`{
			"name":"ha-watch","kind":"ha_restart","host_id":"target","interval_minutes":5,"fencing_confirmed":true
		}`))
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201 creating ha_restart scheduler, got %d: %s", rec.Code, rec.Body.String())
		}
		var created struct{ ID string `json:"id"` }
		_ = json.Unmarshal(rec.Body.Bytes(), &created)

		// All members Online -> MUST start 0 workloads!
		rOnline := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil)
		if rOnline.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rOnline.Code, rOnline.Body.String())
		}
		mu.Lock()
		if len(startedByHA) != 0 {
			t.Fatalf("HA scheduler must NOT start intentionally stopped workloads when all members are Online, started=%v", startedByHA)
		}
		// Evacuated member (maintenance) MUST ALSO start 0 workloads!
		haNode2Status = "Evacuated"
		mu.Unlock()
		rEvac := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil)
		if rEvac.Code != http.StatusOK {
			t.Fatalf("expected 200 on Evacuated member, got %d: %s", rEvac.Code, rEvac.Body.String())
		}
		mu.Lock()
		if len(startedByHA) != 0 {
			t.Fatalf("HA scheduler must NOT restart workloads on Evacuated member, started=%v", startedByHA)
		}
		haNode2Status = "Offline"
		mu.Unlock()

		// node2 Offline -> MUST start ONLY failed-node-vm (node2), NEVER intentional-stop (node1)!
		rOff := doReq(http.MethodPost, "/api/v1/ops/schedulers/"+created.ID+"/run", nil)
		if rOff.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rOff.Code, rOff.Body.String())
		}
		mu.Lock()
		gotStarted := append([]string(nil), startedByHA...)
		haNode2Status = "Online"
		mu.Unlock()
		if len(gotStarted) != 1 || gotStarted[0] != "failed-node-vm" {
			t.Fatalf("expected HA scheduler to restart ONLY failed-node-vm from offline node2, got %v", gotStarted)
		}
	})

	// 3. Unified Backup & Restore Center: path guard, SSRF guard, retention pruning, SHA-256 restore-as-copy & tamper detection
	t.Run("Unified_Backup_Center_Retention_And_Restore_Copy", func(t *testing.T) {
		// Reject protected system directory
		if badDir := doReq(http.MethodPost, "/api/v1/backups/center/policies", []byte(`{
			"name":"bad","host_id":"target","instance_name":"web-oci","target_type":"local_dir","target_path":"/etc/backups"
		}`)); badDir.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for /etc/backups, got %d", badDir.Code)
		}
		// Reject SSRF metadata endpoint for S3
		if badS3 := doReq(http.MethodPost, "/api/v1/backups/center/policies", []byte(`{
			"name":"bad-s3","host_id":"target","instance_name":"web-oci","target_type":"s3_compatible","target_path":"http://169.254.169.254/latest","s3_bucket":"b"
		}`)); badS3.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 SSRF block for S3 metadata URL, got %d", badS3.Code)
		}

		// Reject unsupported encrypt / verify_restore flags honestly
		if badEnc := doReq(http.MethodPost, "/api/v1/backups/center/policies", []byte(`{
			"name":"bad-enc","host_id":"target","instance_name":"web-oci","target_type":"local_dir","target_path":"`+strings.ReplaceAll(t.TempDir(), `\`, `\\`)+`","encrypt":true
		}`)); badEnc.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting unsupported encrypt flag, got %d", badEnc.Code)
		}
		if badVer := doReq(http.MethodPost, "/api/v1/backups/center/policies", []byte(`{
			"name":"bad-ver","host_id":"target","instance_name":"web-oci","target_type":"local_dir","target_path":"`+strings.ReplaceAll(t.TempDir(), `\`, `\\`)+`","verify_restore":true
		}`)); badVer.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 rejecting unsupported verify_restore flag, got %d", badVer.Code)
		}

		// Create real local_dir policy with retention_count=1
		dir := t.TempDir()
		polBody, _ := json.Marshal(map[string]any{
			"name": "oci-daily", "host_id": "target", "project": "default", "instance_name": "web-oci",
			"workload_kind": "oci", "target_type": "local_dir", "target_path": dir, "retention_count": 1,
		})
		recPol := doReq(http.MethodPost, "/api/v1/backups/center/policies", polBody)
		if recPol.Code != http.StatusCreated {
			t.Fatalf("expected 201 creating backup policy, got %d: %s", recPol.Code, recPol.Body.String())
		}
		var pol struct{ ID string `json:"id"` }
		_ = json.Unmarshal(recPol.Body.Bytes(), &pol)

		// Run 1
		r1 := doReq(http.MethodPost, "/api/v1/backups/center/policies/"+pol.ID+"/run", nil)
		if r1.Code != http.StatusOK {
			t.Fatalf("expected 200 on backup run 1, got %d: %s", r1.Code, r1.Body.String())
		}
		var run1 struct {
			RunID        string `json:"run_id"`
			ArtifactPath string `json:"artifact_path"`
		}
		_ = json.Unmarshal(r1.Body.Bytes(), &run1)

		// Run 2 -> must prune Run 1 from disk!
		time.Sleep(15 * time.Millisecond)
		r2 := doReq(http.MethodPost, "/api/v1/backups/center/policies/"+pol.ID+"/run", nil)
		if r2.Code != http.StatusOK {
			t.Fatalf("expected 200 on backup run 2, got %d: %s", r2.Code, r2.Body.String())
		}
		var run2 struct {
			RunID        string   `json:"run_id"`
			ArtifactPath string   `json:"artifact_path"`
			Pruned       []string `json:"pruned"`
		}
		_ = json.Unmarshal(r2.Body.Bytes(), &run2)
		if len(run2.Pruned) != 1 || run2.Pruned[0] != run1.RunID {
			t.Fatalf("expected run1 %s to be pruned, got %+v", run1.RunID, run2.Pruned)
		}
		if _, err := os.Stat(run1.ArtifactPath); !os.IsNotExist(err) {
			t.Fatalf("expected pruned archive %s to be removed from disk", run1.ArtifactPath)
		}

		// One-click Restore-as-Copy on Run 2 -> 201 + X-Incus-copy: true
		recRst := doReq(http.MethodPost, "/api/v1/backups/center/runs/"+run2.RunID+"/restore-copy", []byte(`{"target_name":"web-oci-copy"}`))
		if recRst.Code != http.StatusCreated {
			t.Fatalf("expected 201 on restore-as-copy, got %d: %s", recRst.Code, recRst.Body.String())
		}
		mu.Lock()
		gotCopy := restoreCopyHdr
		callsBeforeTamper := restoreCalls
		mu.Unlock()
		if gotCopy != "true" {
			t.Fatalf("expected X-Incus-copy: true on restore-as-copy, got %q", gotCopy)
		}

		// Tamper with archive on disk -> MUST fail closed with 409 and NOT call Incus!
		if err := os.WriteFile(run2.ArtifactPath, []byte("corrupted-bytes"), 0o640); err != nil {
			t.Fatal(err)
		}
		recTamper := doReq(http.MethodPost, "/api/v1/backups/center/runs/"+run2.RunID+"/restore-copy", []byte(`{"target_name":"web-oci-bad"}`))
		if recTamper.Code != http.StatusConflict {
			t.Fatalf("expected 409 SHA-256 mismatch on tampered archive, got %d: %s", recTamper.Code, recTamper.Body.String())
		}
		mu.Lock()
		if restoreCalls != callsBeforeTamper {
			t.Fatalf("tampered archive must not be streamed to Incus")
		}
		mu.Unlock()
	})
}
