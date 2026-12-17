// Additional regression checks for IncusCenter reliability and cluster-management invariants.
// Run with: go test -count=1 -v -timeout=5m -run '^TestRecheck' ./internal/api
package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vmware/govmomi/simulator"
	"github.com/vmware/govmomi/vim25/types"
	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
	"incuscenter/internal/vmware"
)

func TestRecheckPendingFence(t *testing.T) {
	var starts, resets, reads atomic.Int32
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && r.URL.Path == "/1.0/instances/replica/state" {
			var payload struct{ Action string }
			if json.NewDecoder(r.Body).Decode(&payload) == nil && payload.Action == "start" {
				starts.Add(1)
			}
		}
		io.WriteString(w, `{"type":"sync","metadata":{}}`)
	})
	bmc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/redfish/v1/Systems":
			io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`)
		case "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset":
			var body struct{ ResetType string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || body.ResetType != "ForceOff" {
				http.Error(w, "bad reset", 400)
				return
			}
			resets.Add(1)
			w.Header().Set("Location", "/redfish/v1/TaskService/TaskMonitors/1")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"TaskState":"Running"}`)
		case "/redfish/v1/TaskService/TaskMonitors/1":
			reads.Add(1)
			http.Error(w, "power off failed", 503)
		case "/redfish/v1/Systems/1":
			reads.Add(1)
			io.WriteString(w, `{"PowerState":"On"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer bmc.Close()
	res := c.call(t, "POST", "integrations", map[string]string{"kind": "redfish", "name": "unit-bmc", "endpoint_url": bmc.URL})
	parityOK(t, res)
	var item struct{ ID string }
	if err := json.Unmarshal(res.Body.Bytes(), &item); err != nil || item.ID == "" {
		t.Fatal("missing integration")
	}
	db := c.s.db
	if _, err := db.Exec("INSERT INTO hosts(id,name,transport_type,endpoint,status,last_seen_at) VALUES('source','source','demo','demo://source','offline',?)", time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE hosts SET status='online' WHERE id='target'"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO replication_jobs(id,name,source_host_id,instance_name,target_host_id,target_name,last_status,last_run_at) VALUES('one','one','source','original','target','replica','succeeded',?)", time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	parityOK(t, c.call(t, "PUT", "ha/policies", map[string]any{"host_id": "source", "enabled": true, "failover_host_id": "target", "redfish_integration_id": item.ID, "auto_fence": true, "heartbeat_timeout_sec": 120}))
	res = c.call(t, "POST", "ha/evaluate", map[string]bool{"execute": true})
	t.Logf("BMC accepted=%d, follow-up reads=%d, replica starts=%d, HTTP %d: %.300s", resets.Load(), reads.Load(), starts.Load(), res.Code, res.Body.Bytes())
	if resets.Load() == 0 {
		t.Fatal("expected a reset attempt")
	}
	if starts.Load() != 0 {
		t.Error("replica start requested before confirmation of power-off")
	}
}

func recheckArchive(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	gz, err := gzip.NewWriterLevel(&b, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	payload := bytes.Repeat([]byte{7}, 65536)
	if err := tw.WriteHeader(&tar.Header{Name: "backup/data", Size: int64(len(payload)), Mode: 0600}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestRecheckInterruptedExport(t *testing.T) {
	body := recheckArchive(t)
	for _, n := range []int{len(body), len(body) / 2} {
		t.Run(fmt.Sprintf("bytes_%d", n), func(t *testing.T) {
			var requests atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/export") {
					requests.Add(1)
					w.Header().Set("Content-Length", fmt.Sprint(len(body)))
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Write(body[:n])
					return
				}
				io.WriteString(w, `{"type":"sync","metadata":{}}`)
			})
			const key = "local-test-passphrase"
			rr := c.call(t, "POST", "hosts/target/instances/test/backup/export-encrypted", map[string]any{"passphrase": key, "instance_only": true})
			if requests.Load() == 0 {
				t.Fatal("no upstream request")
			}
			t.Logf("upstream declared=%d, received=%d, HTTP %d", len(body), n, rr.Code)
			if rr.Code >= 200 && rr.Code < 300 {
				plain, err := DecryptBackupBytes(rr.Body.Bytes(), key)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("decrypted=%d", len(plain))
				if !bytes.Equal(plain, body) {
					t.Error("successful export of incomplete upstream stream")
				}
			} else if n == len(body) {
				t.Errorf("valid input rejected: %.200s", rr.Body.Bytes())
			}
		})
	}
}

func TestRecheckVerifyIntegrity(t *testing.T) {
	plain := recheckArchive(t)
	damaged := bytes.Clone(plain)
	damaged[len(damaged)-8] ^= 1
	gz, err := gzip.NewReader(bytes.NewReader(damaged))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(io.Discard, gz); err != gzip.ErrChecksum {
		t.Fatalf("invalid control: %v", err)
	}
	gz.Close()
	for _, tc := range []struct {
		name  string
		data  []byte
		valid bool
	}{
		{"valid", plain, true}, {"bad_gzip_crc", damaged, false}, {"invalid_archive", []byte("this is not an archive"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/export") {
					w.Write(tc.data)
					return
				}
				io.WriteString(w, `{"type":"sync","metadata":{}}`)
			})
			rr := c.call(t, "POST", "backups/verify-now", map[string]any{"host_id": "target", "instance_name": "test", "test_restore": false})
			parityOK(t, rr)
			var got struct{ Verification backupVerificationRecord }
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			v := got.Verification
			t.Logf("status=%s bytes=%d integrity=%t", v.Status, v.SizeBytes, v.IntegrityOK)
			if v.Status == "" || v.IntegrityOK != tc.valid || (v.Status == "passed") != tc.valid {
				t.Errorf("verification verdict incorrect for %s", tc.name)
			}
		})
	}
}

func recheckNode(name string, total, used int) collector.HostSnapshot {
	r := &incus.HostResources{}
	r.CPU.Total = 16
	r.Memory.Total = int64(total) << 30
	s := collector.HostSnapshot{Host: incus.HostRecord{ID: name, Name: name, Status: "online", Enabled: true}, Resources: r}
	if used > 0 {
		s.Instances = []incus.Instance{{Name: "vm-" + name, Project: "default", Type: "virtual-machine", Status: "Running", ExpandedConfig: map[string]string{"limits.cpu": "1", "limits.memory": fmt.Sprintf("%dGiB", used)}}}
	}
	return s
}

func TestRecheckSurvivors(t *testing.T) {
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	for _, tc := range []struct {
		name    string
		reserve int
		hosts   []collector.HostSnapshot
		want    bool
	}{
		{"fits_one_peer", 1, []collector.HostSnapshot{recheckNode("A", 16, 12), recheckNode("B", 16, 0), recheckNode("C", 8, 0)}, true},
		{"cannot_split_one_VM", 1, []collector.HostSnapshot{recheckNode("A", 16, 12), recheckNode("B", 8, 0), recheckNode("C", 8, 0)}, false},
		{"one_failure", 1, []collector.HostSnapshot{recheckNode("A", 8, 4), recheckNode("B", 8, 4), recheckNode("C", 8, 4)}, true},
		{"two_failures", 2, []collector.HostSnapshot{recheckNode("A", 8, 4), recheckNode("B", 8, 4), recheckNode("C", 8, 4)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: tc.reserve, EnforceOnCreate: true, EnforceOnEvacuate: true}))
			report := c.s.computeHAAdmissionReport(context.Background(), tc.hosts)
			t.Logf("N+%d, compliant=%t, survivable=%d, first simulation=%+v", report.Config.ReservedHostFailures, report.Compliant, report.SurvivableHostFailures, report.Simulations[0])
			if report.Config.ReservedHostFailures != tc.reserve || report.Compliant != tc.want {
				t.Errorf("want compliant=%v", tc.want)
			}
		})
	}
}

func TestRecheckSnapshotCompletion(t *testing.T) {
	for _, tc := range []struct{ act, method, path string }{
		{"create", "POST", "snapshots"}, {"restore", "POST", "snapshots/a/restore"}, {"delete", "DELETE", "snapshots/a"},
	} {
		t.Run(tc.act, func(t *testing.T) {
			var sent, polls atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/1.0/operations/check-op") {
					polls.Add(1)
					io.WriteString(w, `{"type":"sync","metadata":{"id":"check-op","status":"Failure","status_code":400,"err":"test failure"}}`)
				} else if strings.HasPrefix(r.URL.Path, "/1.0/instances/test") && r.Method != "GET" {
					sent.Add(1)
					w.WriteHeader(http.StatusAccepted)
					io.WriteString(w, `{"type":"async","operation":"/1.0/operations/check-op","metadata":{"id":"check-op","status":"Running","status_code":103}}`)
				} else {
					http.NotFound(w, r)
				}
			})
			rr := c.call(t, tc.method, "hosts/target/instances/test/"+tc.path, map[string]any{"name": "a"})
			if sent.Load() != 1 {
				t.Fatalf("expected snapshot operation, got %.200s", rr.Body.Bytes())
			}
			var state string
			if err := c.s.db.QueryRow("SELECT status FROM tasks WHERE action=?", "snapshot."+tc.act).Scan(&state); err != nil {
				t.Fatal(err)
			}
			t.Logf("HTTP %d, polls=%d, state=%s", rr.Code, polls.Load(), state)
			if state == "succeeded" {
				t.Error("unsuccessful snapshot operation recorded as success")
			}
		})
	}
}

func TestRecheckCatalogPlacement(t *testing.T) {
	var creates atomic.Int32
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/1.0/instances" {
			creates.Add(1)
		}
		io.WriteString(w, `{"type":"sync","metadata":{}}`)
	})
	ctx := context.Background()
	res, err := c.s.db.Exec("INSERT INTO tenants(slug,name,status) VALUES('local','Local','active')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.db.Exec("INSERT INTO tenant_projects(id,tenant_id,host_id,incus_project) VALUES('one',?,'target','sandbox')", id); err != nil {
		t.Fatal(err)
	}
	parityOK(t, c.call(t, "GET", "catalog", nil))
	parityOK(t, c.call(t, "POST", "ops/placement-affinity", map[string]any{"name": "no-db-here", "kind": "host_anti_affinity", "instances": []string{"db-demo"}, "host_ids": []string{"target"}, "enforced": true}))
	admin := c.call(t, "POST", "hosts/target/instances", map[string]string{"name": "db-demo", "project": "sandbox", "type": "virtual-machine", "source_type": "remote", "remote_alias": "ubuntu/26.04"})
	if admin.Code != 409 || creates.Load() != 0 {
		t.Fatal("precondition: regular provisioning must be blocked by placement policy")
	}
	u, err := c.s.authSvc.CreateTenantUser(ctx, "localuser", "Local User", "test@example.test", "TestTemporary123!", auth.RoleTenantUser, id)
	if err != nil {
		t.Fatal(err)
	}
	c.session, _, err = c.s.authSvc.IssueSession(ctx, u, "127.0.0.1", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	rr := c.call(t, "POST", "tenant/deploy", map[string]string{"catalog_item_id": "cat-vps-s", "host_id": "target", "project": "sandbox", "name": "db-demo"})
	t.Logf("standard creation HTTP %d, catalog HTTP %d, create requests=%d", admin.Code, rr.Code, creates.Load())
	if creates.Load() != 0 || rr.Code < 400 {
		t.Error("catalog and regular provisioning disagree about the same placement rule")
	}
}

func TestRecheckProjectRestriction(t *testing.T) {
	var calls atomic.Int32
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/1.0/instances" {
			calls.Add(1)
		}
		http.Error(w, "local mock, no creation", 503)
	})
	if _, err := c.s.db.Exec("INSERT INTO hosts(id,name,transport_type,endpoint,status) VALUES('other','other','demo','demo://other','online')"); err != nil {
		t.Fatal(err)
	}
	parityOK(t, c.call(t, "POST", "ops/placement-restrictions", map[string]any{"name": "only-other", "project": "default", "allowed_host_ids": []string{"other"}}))
	rr := c.call(t, "POST", "hosts/target/instances", map[string]string{"name": "db-demo", "project": "default", "type": "virtual-machine", "source_type": "remote", "remote_alias": "ubuntu/26.04"})
	t.Logf("HTTP %d, attempts on unlisted host=%d", rr.Code, calls.Load())
	if calls.Load() != 0 || rr.Code != 409 {
		t.Error("saved project allow-list did not stop placement")
	}
}

func TestRecheckProactive(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		first   string
	}{
		{"clear_mapping", true, "node-a"}, {"conflicting_names", true, "target"}, {"disabled_policy", false, "node-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actual atomic.Value
			actual.Store("")
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/1.0":
					io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node-b","server_clustered":true}}}`)
				case "/1.0/cluster/members":
					fmt.Fprintf(w, `{"type":"sync","metadata":[{"server_name":%q},{"server_name":"node-b"}]}`, tc.first)
				default:
					if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/state") {
						actual.Store(r.URL.Path)
					}
					io.WriteString(w, `{"type":"sync","metadata":{}}`)
				}
			})
			bmc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/redfish/v1/Systems":
					io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`)
				case "/redfish/v1/Systems/1":
					io.WriteString(w, `{"PowerState":"On","Status":{"Health":"Critical"}}`)
				default:
					io.WriteString(w, `{"Members":[]}`)
				}
			}))
			defer bmc.Close()
			res := c.call(t, "POST", "integrations", map[string]string{"kind": "redfish", "name": "local-bmc", "endpoint_url": bmc.URL})
			parityOK(t, res)
			var item struct{ ID string }
			if err := json.Unmarshal(res.Body.Bytes(), &item); err != nil || item.ID == "" {
				t.Fatal("missing integration")
			}
			parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: 1, EnforceOnEvacuate: false}))
			parityOK(t, c.call(t, "PUT", "ha/policies", haPolicy{HostID: "target", Enabled: tc.enabled, RedfishIntegrationID: item.ID, ProactiveEvacuate: true}))
			rr := c.call(t, "POST", "ha/proactive-check", map[string]any{})
			parityOK(t, rr)
			path := actual.Load().(string)
			t.Logf("enabled=%v, reported member=node-b, selected=%s, result=%.250s", tc.enabled, path, rr.Body.Bytes())
			if !tc.enabled && path != "" {
				t.Error("evacuation requested despite disabled HA policy")
			}
			if tc.enabled && path != "/1.0/cluster/members/node-b/state" && (path != "" || tc.first == "node-a") {
				t.Error("evacuation must use the exact member reported by Incus or stop on a conflict")
			}
		})
	}
}

func TestRecheckAggregateResize(t *testing.T) {
	srv, svc, h, cleanup := newTestAPIServer(t, "aggregate-resize")
	t.Cleanup(cleanup)
	t.Cleanup(srv.collector.CloseAll)
	ctx := context.Background()
	if err := srv.collector.SeedDemoHosts(ctx); err != nil {
		t.Fatal(err)
	}
	const host = "incus01-demo"
	srv.collector.PollHost(ctx, host)
	res, err := srv.db.Exec("INSERT INTO tenants(slug,name,status) VALUES('local','Local','active')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = srv.db.Exec("INSERT INTO tenant_projects(id,tenant_id,host_id,incus_project) VALUES('one',?,?,'default')", id, host); err != nil {
		t.Fatal(err)
	}
	sc, err := srv.loadTenantScope(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	usage, _ := srv.computeTenantUsage(ctx, sc)
	if usage.VCPU < 10 {
		t.Fatal("need demo workloads")
	}
	if _, err = srv.db.Exec("INSERT INTO tenant_quotas(tenant_id,max_vcpu,max_memory_mb,max_disk_gb) VALUES(?,?,1048576,4096)", id, usage.VCPU); err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateTenantUser(ctx, "localuser", "Local User", "test@example.test", "TestTemporary123!", auth.RoleTenantUser, id)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := svc.IssueSession(ctx, u, "127.0.0.1", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	c := parityClient{srv, h, tok}
	rr := c.call(t, "POST", "tenant/instances/"+host+"/app-web/resize", map[string]any{"project": "default", "vcpu": 9, "memory_mb": 24576})
	t.Logf("used=%d, quota=%d, requested 8 -> 9, HTTP %d: %.200s", usage.VCPU, usage.VCPU, rr.Code, rr.Body.Bytes())
	if rr.Code != 403 || !strings.Contains(rr.Body.String(), "vCPU") {
		t.Error("expected tenant total to block the CPU increase")
	}
}

func TestRecheckTenantInventory(t *testing.T) {
	var route atomic.Value
	route.Store("")
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0":
			io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node-a"},"api_extensions":["projects","api_all_projects","projects_all_projects"]}}`)
		case "/1.0/projects":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"default"},{"name":"blue"}]}`)
		case "/1.0/instances":
			route.Store(r.URL.RawQuery)
			q := r.URL.Query()
			if q.Get("project") == "blue" || q.Get("all-projects") == "true" || q.Get("all-projects") == "1" {
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"a","project":"blue","type":"virtual-machine","status":"Running","expanded_config":{"limits.cpu":"3","limits.memory":"4GiB"}}]}`)
			} else {
				io.WriteString(w, `{"type":"sync","metadata":[]}`)
			}
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	res, err := c.s.db.Exec("INSERT INTO tenants(slug,name,status) VALUES('local','Local','active')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.db.Exec("INSERT INTO tenant_projects(id,tenant_id,host_id,incus_project) VALUES('one',?,'target','blue')", id); err != nil {
		t.Fatal(err)
	}
	sc, err := c.s.loadTenantScope(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	con, _, err := c.s.collector.GetConnector(ctx, "target")
	if err != nil {
		t.Fatal(err)
	}
	items, err := con.ListInstances(ctx, "blue")
	if err != nil || len(items) != 1 {
		t.Fatal("precondition: blue has one VM")
	}
	route.Store("")
	c.s.collector.PollHost(ctx, "target")
	usage, _ := c.s.computeTenantUsage(ctx, sc)
	t.Logf("collector query=%s, direct blue instances=%d, tenant count=%d, vCPU=%d", route.Load(), len(items), usage.Instances, usage.VCPU)
	if usage.Instances != 1 || usage.VCPU != 3 {
		t.Error("non-default project missing from aggregate usage")
	}
}

func TestRecheckRunningOperationID(t *testing.T) {
	type taskView struct {
		id, status string
		err        error
	}
	probed := make(chan taskView, 1)
	ready := make(chan struct{})
	var c parityClient
	c = paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		<-ready
		switch r.URL.Path {
		case "/1.0/instances/test/state":
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"type":"async","operation":"/1.0/operations/check-op","metadata":{"id":"check-op","status":"Running","status_code":103}}`)
		case "/1.0/operations/check-op":
			var view taskView
			view.err = c.s.db.QueryRow("SELECT COALESCE(operation_id,''),status FROM tasks WHERE target_name='test' AND host_id='target'").Scan(&view.id, &view.status)
			select {
			case probed <- view:
			default:
			}
			io.WriteString(w, `{"type":"sync","metadata":{"id":"check-op","status":"Failure","status_code":400,"err":"test failure"}}`)
		default:
			http.NotFound(w, r)
		}
	})
	close(ready)
	rr := c.call(t, "POST", "hosts/target/instances/test/state", map[string]string{"action": "start"})
	select {
	case during := <-probed:
		if during.err != nil {
			t.Fatal(during.err)
		}
		var after taskView
		if err := c.s.db.QueryRow("SELECT COALESCE(operation_id,''),status FROM tasks WHERE target_name='test' AND host_id='target'").Scan(&after.id, &after.status); err != nil {
			t.Fatal(err)
		}
		t.Logf("during %s id=%q, after %s id=%q, HTTP %d", during.status, during.id, after.status, after.id, rr.Code)
		if during.id != "check-op" {
			t.Error("operation ID not persisted before waiting")
		}
	case <-time.After(3 * time.Second):
		t.Error("no status request")
	}
}

func TestRecheckRebalanceConfig(t *testing.T) {
	var saved atomic.Value
	saved.Store(map[string]string{})
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1.0" {
			http.NotFound(w, r)
			return
		}
		if r.Method == "PATCH" {
			var v struct{ Config map[string]string }
			if json.NewDecoder(r.Body).Decode(&v) != nil || v.Config == nil {
				http.Error(w, "invalid", 400)
				return
			}
			saved.Store(v.Config)
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "sync", "metadata": map[string]any{"config": saved.Load()}})
	})
	const p = "hosts/target/cluster/rebalance-config"
	t.Run("unset_cooldown", func(t *testing.T) {
		rr := c.call(t, "GET", p, nil)
		parityOK(t, rr)
		var d struct{ Rebalance map[string]string }
		if err := json.Unmarshal(rr.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		v := d.Rebalance["cluster.rebalance.cooldown"]
		t.Logf("unset native cooldown shown as %q", v)
		if v != "" && v != "6H" {
			t.Error("expected Incus default 6H or explicitly unspecified value")
		}
	})
	t.Run("config_roundtrip", func(t *testing.T) {
		parityOK(t, c.call(t, "PUT", p, map[string]string{"interval": "60", "cooldown": "5M", "threshold": "20", "batch": "2"}))
		rr := c.call(t, "GET", p, nil)
		parityOK(t, rr)
		t.Logf("PATCH /1.0 config = %v", saved.Load())
		var d struct{ Rebalance map[string]string }
		if err := json.Unmarshal(rr.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		if d.Rebalance["cluster.rebalance.interval"] != "60" || d.Rebalance["cluster.rebalance.cooldown"] != "5M" || d.Rebalance["cluster.rebalance.batch"] != "2" {
			t.Error("unexpected native values")
		}
	})
}

func TestRecheckTwoDisks(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	model := simulator.VPX()
	model.Machine = 1
	model.Autostart = false
	if err := model.Create(); err != nil {
		t.Fatal(err)
	}
	defer model.Remove()
	vm := model.Map().Any("VirtualMachine").(*simulator.VirtualMachine)
	count := 0
	var extra types.VirtualDisk
	for _, d := range vm.Config.Hardware.Device {
		if disk, ok := d.(*types.VirtualDisk); ok {
			count++
			extra = *disk
		}
	}
	if count != 1 {
		t.Fatalf("expected one disk in the base model, found %d", count)
	}
	extra.Key += 19
	unit := int32(1)
	extra.UnitNumber = &unit
	extra.Backing = &types.VirtualDiskFlatVer2BackingInfo{VirtualDeviceFileBackingInfo: types.VirtualDeviceFileBackingInfo{FileName: "[LocalDS_0] extra/second.vmdk"}}
	vm.Config.Hardware.Device = append(vm.Config.Hardware.Device, &extra)
	server := model.Service.NewServer()
	defer server.Close()
	pw, _ := server.URL.User.Password()
	cfg := vmware.SourceConfig{URL: server.URL.String(), Username: server.URL.User.Username(), Password: pw, InsecureTLS: true}
	list, err := vmware.ListVMs(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var target *vmware.VMInfo
	for i := range list {
		if list[i].MoRef == vm.Reference().Value {
			target = &list[i]
		}
	}
	if target == nil || target.PowerState != "poweredOff" {
		t.Fatal("missing powered-off VM")
	}
	t.Run("inventory", func(t *testing.T) {
		t.Logf("two disks on simulated VM, inventory disk_count=%d, total=%v GiB", target.DiskCount, target.TotalDiskGiB)
		if target.DiskCount != 2 {
			t.Error("disk count missing or incorrect in inventory")
		}
	})
	t.Run("guard", func(t *testing.T) {
		_, err := vmware.ExportPrimaryVMDK(ctx, cfg, target.MoRef, filepath.Join(t.TempDir(), "vm.vmdk"), func(int, string) {})
		t.Logf("export response: %v", err)
		if err == nil || !strings.Contains(err.Error(), "2 virtual disks") {
			t.Error("expected explicit rejection of dual-disk VM")
		}
	})
}

func TestRecheckDRSPreview(t *testing.T) {
	var stateful atomic.Bool
	stateful.Store(true)
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0":
			io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"source","server_version":"7.0"}}}`)
		case "/1.0/resources":
			io.WriteString(w, `{"type":"sync","metadata":{"memory":{"used":124554051584,"total":137438953472},"cpu":{"total":32}}}`)
		case "/1.0/instances":
			fmt.Fprintf(w, `{"type":"sync","metadata":[{"name":"vm-a","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"migration.stateful":"%t","limits.cpu":"1","limits.memory":"2GiB"}}]}`, stateful.Load())
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	if _, err := c.s.collector.CreateHost(ctx, incus.HostRecord{ID: "peer", Name: "peer", TransportType: incus.TransportDemo, Endpoint: "demo://peer", Enabled: true}, incus.HostCredentials{}); err != nil {
		t.Fatal(err)
	}
	c.s.collector.PollHost(ctx, "peer")
	for _, tc := range []struct {
		name, mode        string
		stateful, blocked bool
		want              string
	}{
		{"auto_stateful", "auto", true, false, "live"}, {"live_only_no_state", "live", false, false, ""},
		{"auto_no_state", "auto", false, false, "cold"}, {"explicit_cold", "cold", true, false, "cold"},
		{"affinity_block", "auto", true, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateful.Store(tc.stateful)
			c.s.collector.PollHost(ctx, "target")
			if tc.blocked {
				parityOK(t, c.call(t, "POST", "ops/placement-affinity", map[string]any{"name": "forbid-peer", "kind": "host_anti_affinity", "instances": []string{"vm-a"}, "host_ids": []string{"peer"}, "enforced": true}))
			}
			rr := c.call(t, "POST", "ops/drs/rebalance", map[string]any{"mode": tc.mode, "dry_run": true})
			parityOK(t, rr)
			var res struct {
				Proposals []struct {
					Mode string
					Name string `json:"instance_name"`
				}
				Skipped []string
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			t.Logf("DRS dry run: %.440s", rr.Body.Bytes())
			if tc.want == "" {
				if len(res.Proposals) != 0 || len(res.Skipped) == 0 {
					t.Error("expected skip")
				}
			} else if len(res.Proposals) != 1 || res.Proposals[0].Name != "vm-a" || res.Proposals[0].Mode != tc.want {
				t.Error("unexpected DRS mode or workload")
			}
		})
	}
}

func TestRecheckLargeStream(t *testing.T) {
	if os.Getenv("IC_RECHECK_LARGE") != "1" {
		t.Skip("set IC_RECHECK_LARGE=1 for the large stream test")
	}
	const testKey = "only-temp-secret"
	const size int64 = (2 << 30) + 173
	type result struct {
		sum string
		err error
	}
	out := make(chan result, 1)
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/export") {
			io.WriteString(w, `{"type":"sync","metadata":{}}`)
			return
		}
		h := sha256.New()
		gz, _ := gzip.NewWriterLevel(io.MultiWriter(w, h), gzip.NoCompression)
		a := tar.NewWriter(gz)
		err := a.WriteHeader(&tar.Header{Name: "backup/data", Size: size, Mode: 0600})
		chunk := make([]byte, 1<<20)
		for n := int64(0); n < size && err == nil; n += int64(len(chunk)) {
			chunk[0] = byte(n >> 20)
			_, err = a.Write(chunk[:min(int64(len(chunk)), size-n)])
		}
		if err == nil {
			err = a.Close()
		}
		if err == nil {
			err = gz.Close()
		}
		out <- result{fmt.Sprintf("%x", h.Sum(nil)), err}
	})
	s := httptest.NewServer(c.h)
	defer s.Close()
	req, err := http.NewRequest("POST", s.URL+"/api/v1/hosts/target/instances/test/backup/export-encrypted", strings.NewReader(`{"passphrase":"only-temp-secret","instance_only":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: c.session})
	req.Header.Set("Content-Type", "application/json")
	r, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("HTTP %d: %.200s", r.StatusCode, b)
	}
	expected := <-out
	if expected.err != nil {
		t.Fatal(expected.err)
	}
	h := sha256.New()
	e := sha256.New()
	if err := DecryptBackupStream(io.TeeReader(r.Body, e), h, testKey); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	t.Logf("HTTP 200, payload=%d ciphertext=%d SHA-256 equal=%t", size, r.ContentLength, got == expected.sum)
	if got != expected.sum || r.Header.Get("X-IncusCenter-Plain-SHA256") != got || r.Header.Get("X-IncusCenter-SHA256") != fmt.Sprintf("%x", e.Sum(nil)) {
		t.Fatal("mismatch")
	}
}
