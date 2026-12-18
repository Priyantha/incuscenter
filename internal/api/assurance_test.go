// Independent acceptance checks, based on Priyantha/incuscenter at c11f897.
// Add to internal/api next to parity_regression_test.go and incuscenter_recheck_test.go.
// From the repository root, run
// go test -count=1 -timeout=3m -v -run '^TestAssurance' ./internal/api
//
// All hardware, operations and failure states are simulated with local httptest
// servers and temporary databases. No credentials or external services required.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

const assuranceOK = `{"type":"sync","metadata":{}}`
const assuranceAsync = `{"type":"async","operation":"/1.0/operations/check-op","metadata":{"id":"check-op","status":"Running","status_code":103}}`
const assuranceFailed = `{"type":"sync","metadata":{"id":"check-op","status":"Failure","status_code":400,"err":"simulated failure"}}`
const assuranceDone = `{"type":"sync","metadata":{"id":"check-op","status":"Success","status_code":200}}`

func assuranceBMC(t *testing.T, c parityClient, server http.HandlerFunc) string {
	t.Helper()
	bmc := httptest.NewServer(server)
	t.Cleanup(bmc.Close)
	rr := c.call(t, "POST", "integrations", map[string]string{"kind": "redfish", "name": "local-bmc", "endpoint_url": bmc.URL})
	parityOK(t, rr)
	var result struct{ ID string }
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatal("missing integration")
	}
	return result.ID
}

func TestAssuranceFailover(t *testing.T) {
	// Cases with a contradictory response test defense in depth: a synchronous
	// success should not override a server which continues to report PowerState On.
	for _, tc := range []struct {
		name           string
		reset          int
		power, monitor string
		wantStarts     int32
	}{
		{"accepted_off", 202, "Off", "done", 1},
		{"accepted_on", 202, "On", "done", 0},
		{"accepted_task_failed", 202, "Off", "failed", 0},
		{"sync_200_still_on", 200, "On", "", 0},
		{"sync_204_still_on", 204, "On", "", 0},
		{"sync_204_off", 204, "Off", "", 1},
		{"monitor_finishes_no_content", 202, "Off", "empty", 1},
		{"monitor_running_then_done", 202, "Off", "delayed", 1},
		{"heartbeat_five_seconds_old", 202, "Off", "done", 0},
		{"multiple_unmapped_systems", 202, "Off", "done", 0},
		{"replica_start_fails_async", 202, "Off", "done", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resets, reads, monitors, starts, polls atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PUT" && r.URL.Path == "/1.0/instances/replica/state" {
					var req struct{ Action string }
					if json.NewDecoder(r.Body).Decode(&req) != nil || req.Action != "start" {
						http.Error(w, "bad state request", 400)
						return
					}
					starts.Add(1)
					w.WriteHeader(202)
					io.WriteString(w, assuranceAsync)
					return
				}
				if strings.HasPrefix(r.URL.Path, "/1.0/operations/check-op") {
					polls.Add(1)
					if tc.name == "replica_start_fails_async" {
						io.WriteString(w, assuranceFailed)
					} else {
						io.WriteString(w, assuranceDone)
					}
					return
				}
				io.WriteString(w, assuranceOK)
			})
			id := assuranceBMC(t, c, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/redfish/v1/Systems":
					if tc.name == "multiple_unmapped_systems" {
						io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"},{"@odata.id":"/redfish/v1/Systems/2"}]}`)
					} else {
						io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`)
					}
				case "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset", "/redfish/v1/Systems/2/Actions/ComputerSystem.Reset":
					var b struct{ ResetType string }
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&b) != nil || b.ResetType != "ForceOff" {
						http.Error(w, "unexpected action", 400)
						return
					}
					resets.Add(1)
					if tc.reset == 202 {
						w.Header().Set("Location", "/redfish/v1/TaskService/TaskMonitors/1")
					}
					w.WriteHeader(tc.reset)
					if tc.reset == 202 {
						io.WriteString(w, `{"TaskState":"Running"}`)
					} else if tc.reset == 200 {
						io.WriteString(w, `{"Message":"Success"}`)
					}
				case "/redfish/v1/TaskService/TaskMonitors/1":
					n := monitors.Add(1)
					switch {
					case tc.monitor == "empty":
						w.WriteHeader(204)
					case tc.monitor == "failed":
						w.WriteHeader(500)
						io.WriteString(w, `{"error":{"message":"reset failed"}}`)
					case tc.monitor == "delayed" && n == 1:
						w.Header().Set("Retry-After", "1")
						w.WriteHeader(202)
						io.WriteString(w, `{"TaskState":"Running"}`)
					default:
						io.WriteString(w, `{"TaskState":"Completed","TaskStatus":"OK"}`)
					}
				case "/redfish/v1/Systems/1", "/redfish/v1/Systems/2":
					reads.Add(1)
					power := tc.power
					if tc.monitor == "delayed" && monitors.Load() < 2 {
						power = "On"
					}
					fmt.Fprintf(w, `{"PowerState":%q}`, power)
				default:
					http.NotFound(w, r)
				}
			})
			last := time.Now().UTC().Add(-time.Hour)
			early := tc.name == "heartbeat_five_seconds_old"
			if early {
				last = time.Now().UTC().Add(-5 * time.Second)
			}
			db := c.s.db
			if _, err := db.Exec("INSERT INTO hosts(id,name,transport_type,endpoint,status,last_seen_at) VALUES('source','source','demo','demo://source','offline',?)", last); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE hosts SET status='online' WHERE id='target'"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO replication_jobs(id,name,source_host_id,instance_name,target_host_id,target_name,last_status,last_run_at) VALUES('one','one','source','original','target','replica','succeeded',?)", time.Now().UTC().Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			parityOK(t, c.call(t, "PUT", "ha/policies", haPolicy{HostID: "source", Enabled: true, FailoverHostID: "target", RedfishIntegrationID: id, AutoFence: true, HeartbeatTimeoutSec: 120}))
			rr := c.call(t, "POST", "ha/evaluate", map[string]bool{"execute": true})
			t.Logf("HTTP %d resets=%d monitor=%d powerReads=%d starts=%d polls=%d result=%.350s", rr.Code, resets.Load(), monitors.Load(), reads.Load(), starts.Load(), polls.Load(), rr.Body.Bytes())
			if early || tc.name == "multiple_unmapped_systems" {
				if resets.Load() != 0 {
					t.Error("unsafe reset before timeout or without a unique system binding")
				}
			} else if resets.Load() != 1 {
				t.Errorf("want one reset request, got %d", resets.Load())
			}
			if starts.Load() != tc.wantStarts {
				t.Errorf("want %d replica start(s)", tc.wantStarts)
			}
			if tc.name == "replica_start_fails_async" && (polls.Load() == 0 || strings.Contains(rr.Body.String(), "started 1 ")) {
				t.Error("failed start reported as successful")
			}
			if tc.monitor == "delayed" && monitors.Load() < 2 {
				t.Error("monitor was not followed to completion")
			}
			if tc.wantStarts == 1 && tc.name != "replica_start_fails_async" {
				parityOK(t, rr)
			}
		})
	}
}

// Verify that missing member identity cannot silently select a display-name match.
func TestAssuranceProactiveIdentity(t *testing.T) {
	var sent atomic.Int32
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0":
			http.Error(w, "temporary error", 503)
		case "/1.0/cluster/members":
			io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"target"},{"server_name":"node-b"}]}`)
		default:
			if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/state") {
				sent.Add(1)
			}
			io.WriteString(w, assuranceOK)
		}
	})
	id := assuranceBMC(t, c, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redfish/v1/Systems":
			io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`)
		case "/redfish/v1/Systems/1":
			io.WriteString(w, `{"PowerState":"On","Status":{"Health":"Critical"}}`)
		default:
			io.WriteString(w, `{"Members":[]}`)
		}
	})
	parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: 1, EnforceOnEvacuate: false}))
	parityOK(t, c.call(t, "PUT", "ha/policies", haPolicy{HostID: "target", Enabled: true, RedfishIntegrationID: id, ProactiveEvacuate: true}))
	rr := c.call(t, "POST", "ha/proactive-check", map[string]any{})
	t.Logf("unavailable identity, requests=%d response=%.300s", sent.Load(), rr.Body.Bytes())
	if sent.Load() > 0 {
		t.Error("evacuation without authoritative server identity")
	}
}

// A transport error at a chunk boundary is different from a valid final block.
func TestAssuranceStream(t *testing.T) {
	for _, tc := range []struct {
		name           string
		sent, declared int
	}{
		{"full_chunk", encChunkSize, encChunkSize},
		{"full_chunk_plus_one", encChunkSize + 1, encChunkSize + 1},
		{"break_before_boundary", encChunkSize - 1, encChunkSize + 1},
		{"break_on_boundary", encChunkSize, encChunkSize + 1},
		{"break_after_boundary", encChunkSize + 1, encChunkSize + 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := bytes.Repeat([]byte{0x5a}, tc.sent)
			var requested atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/export") {
					requested.Add(1)
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Content-Length", fmt.Sprint(tc.declared))
					w.Write(payload)
					return
				}
				io.WriteString(w, assuranceOK)
			})
			const key = "local-verification"
			rr := c.call(t, "POST", "hosts/target/instances/test/backup/export-encrypted", map[string]any{"passphrase": key, "instance_only": true})
			t.Logf("sent=%d declared=%d HTTP %d", tc.sent, tc.declared, rr.Code)
			if requested.Load() == 0 {
				t.Fatal("no upstream transfer")
			}
			if tc.sent != tc.declared {
				if rr.Code != 502 {
					t.Error("expected HTTP 502 on incomplete transfer")
				}
				return
			}
			parityOK(t, rr)
			plain, err := DecryptBackupBytes(rr.Body.Bytes(), key)
			if err != nil || !bytes.Equal(plain, payload) {
				t.Fatalf("round trip mismatch: %v", err)
			}
		})
	}
}

func TestAssuranceBackup(t *testing.T) {
	blob := recheckArchive(t)
	gz, err := gzip.NewReader(bytes.NewReader(blob))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	if err = gz.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"raw_tar", "tar_body_truncated", "import_failed", "import_and_cleanup_ok", "cleanup_denied"} {
		t.Run(name, func(t *testing.T) {
			var imports, deletes atomic.Int32
			payload := blob
			restore := true
			if name == "raw_tar" || name == "tar_body_truncated" {
				restore = false
				payload = raw
				if name == "tar_body_truncated" {
					payload = raw[:len(raw)/2]
				}
			}
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/export"):
					w.Write(payload)
					return
				case r.Method == "POST" && r.URL.Path == "/1.0/instances":
					body, _ := io.ReadAll(r.Body)
					if !bytes.Equal(body, blob) || !strings.HasPrefix(r.Header.Get("X-Incus-name"), "verify-restore-") {
						http.Error(w, "bad test import", 400)
						return
					}
					imports.Add(1)
					w.WriteHeader(202)
					io.WriteString(w, assuranceAsync)
					return
				case r.URL.Path == "/1.0/operations/check-op":
					if name == "import_failed" {
						io.WriteString(w, assuranceFailed)
					} else {
						io.WriteString(w, assuranceDone)
					}
					return
				case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/1.0/instances/verify-restore-"):
					deletes.Add(1)
					if name == "cleanup_denied" {
						http.Error(w, "temporary instance remains", 403)
						return
					}
				}
				io.WriteString(w, assuranceOK)
			})
			rr := c.call(t, "POST", "backups/verify-now", map[string]any{"host_id": "target", "instance_name": "test", "test_restore": restore})
			parityOK(t, rr)
			var got struct{ Verification backupVerificationRecord }
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			v := got.Verification
			t.Logf("imports=%d cleanup=%d status=%s integrity=%v restore=%v message=%s", imports.Load(), deletes.Load(), v.Status, v.IntegrityOK, v.RestoreOK, v.Message)
			if v.Status == "" {
				t.Fatal("no verification result")
			}
			if restore && imports.Load() != 1 {
				t.Fatal("no test import")
			}
			if restore && name != "import_failed" && deletes.Load() < 1 {
				t.Fatal("missing cleanup attempt")
			}
			switch name {
			case "cleanup_denied":
				if strings.Contains(v.Message, "cleaned up") || v.Status == "passed" {
					t.Error("cleanup failure must be visible to operator")
				}
			case "import_failed", "tar_body_truncated":
				if v.Status != "failed" || v.RestoreOK {
					t.Error("corruption or import failure marked as successful")
				}
			default:
				if v.Status != "passed" || !v.IntegrityOK || v.RestoreOK != restore {
					t.Error("valid archive failed")
				}
			}
		})
	}
}

// A physical fit is insufficient when the only survivor is forbidden, or its
// available memory was never measured. The report should flag these as unsafe.
func TestAssuranceAdmission(t *testing.T) {
	for _, name := range []string{"n2_fits", "n3_fits", "n4_too_small", "unknown_peer", "host_pinned", "different_clusters"} {
		t.Run(name, func(t *testing.T) {
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
			hosts := []collector.HostSnapshot{recheckNode("A", 16, 4), recheckNode("B", 16, 0)}
			k, want := 1, false
			switch name {
			case "n2_fits", "n3_fits", "n4_too_small":
				hosts = nil
				for _, id := range []string{"A", "B", "C", "D", "E"} {
					hosts = append(hosts, recheckNode(id, 16, 4))
				}
				k = map[string]int{"n2_fits": 2, "n3_fits": 3, "n4_too_small": 4}[name]
				want = k < 4
			case "unknown_peer":
				hosts[1].Resources = nil
			case "host_pinned":
				parityOK(t, c.call(t, "POST", "ops/placement-affinity", map[string]any{"name": "only-a", "kind": "host_affinity", "instances": []string{"vm-A"}, "host_ids": []string{"A"}, "enforced": true}))
				if ok, _ := c.s.checkPlacementAllowed(context.Background(), hosts, "B", "vm-A", "default"); ok {
					t.Fatal("setup failed to block host B")
				}
			case "different_clusters":
				// Replicate the unrestricted GET /ha/admission-control calculation and compare with the scoped gate.
				hosts = []collector.HostSnapshot{recheckNode("a1", 16, 12), recheckNode("a2", 8, 0), recheckNode("b1", 64, 0), recheckNode("b2", 64, 0)}
				for i := range hosts {
					prefix := fmt.Sprintf("https://10.%d.0.", 1+i/2)
					hosts[i].Host.Name = fmt.Sprintf("node%d", 1+i%2)
					hosts[i].Host.Endpoint = prefix + fmt.Sprint(1+i%2) + ":8443"
					hosts[i].ClusterMembers = []incus.ClusterMember{{ServerName: "node1", URL: prefix + "1:8443", Status: "Online"}, {ServerName: "node2", URL: prefix + "2:8443", Status: "Online"}}
				}
				hosts[0].Instances[0].Location = "node1"
				hosts[1].Instances = hosts[0].Instances
				scoped := scopeSnapshotsForHost(hosts, "a1")
				if len(scoped) != 2 || c.s.computeHAAdmissionReport(context.Background(), scoped).Compliant {
					t.Fatal("the isolated cluster should fail N+1")
				}
				t.Log("Scoped cluster A correctly rejected, checking the same inventory in the global report")
			}
			parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: k, EnforceOnCreate: true, EnforceOnEvacuate: true}))
			rep := c.s.computeHAAdmissionReport(context.Background(), hosts)
			t.Logf("N+%d compliant=%t survivable=%d", k, rep.Compliant, rep.SurvivableHostFailures)
			if rep.Compliant != want || rep.Config.ReservedHostFailures != k {
				t.Errorf("want compliant=%v at N+%d", want, k)
			}
		})
	}
}

func assuranceTenant(t *testing.T, c parityClient, project string, maxCPU int) (parityClient, int64) {
	t.Helper()
	ctx := context.Background()
	res, err := c.s.db.Exec("INSERT INTO tenants(slug,name,status) VALUES('local','Local','active')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.db.Exec("INSERT INTO tenant_projects(id,tenant_id,host_id,incus_project) VALUES('one',?,'target',?)", id, project); err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.db.Exec("INSERT INTO tenant_quotas(tenant_id,max_vcpu,max_memory_mb,max_disk_gb) VALUES(?,?,1048576,4096)", id, maxCPU); err != nil {
		t.Fatal(err)
	}
	parityOK(t, c.call(t, "GET", "catalog", nil))
	u, err := c.s.authSvc.CreateTenantUser(ctx, "localuser", "Local User", "test@example.test", "TestTemporary123!", auth.RoleTenantUser, id)
	if err != nil {
		t.Fatal(err)
	}
	c.session, _, err = c.s.authSvc.IssueSession(ctx, u, "127.0.0.1", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	return c, id
}

func TestAssuranceCatalogReserve(t *testing.T) {
	for _, enforce := range []bool{false, true} {
		t.Run(fmt.Sprintf("enforce_%t", enforce), func(t *testing.T) {
			var creates atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.URL.Path == "/1.0/instances" {
					creates.Add(1)
				}
				switch r.URL.Path {
				case "/1.0":
					io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"target","server_version":"7.0"}}}`)
				case "/1.0/resources":
					io.WriteString(w, `{"type":"sync","metadata":{"memory":{"used":0,"total":17179869184},"cpu":{"total":16}}}`)
				default:
					io.WriteString(w, assuranceOK)
				}
			})
			ctx := context.Background()
			c.s.collector.PollHost(ctx, "target")
			// The target has plenty of local space. It has no failover peer.
			parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: 1, EnforceOnCreate: enforce}))
			tenant, _ := assuranceTenant(t, c, "sandbox", 16)
			if enforce {
				rr := c.call(t, "POST", "hosts/target/instances", map[string]string{"name": "web-vm", "project": "sandbox", "type": "virtual-machine", "source_type": "remote", "remote_alias": "ubuntu/26.04", "cpu_limit": "2", "memory_limit": "4096MiB"})
				t.Logf("regular HTTP %d: %.190s", rr.Code, rr.Body.Bytes())
				if rr.Code != 409 || creates.Load() != 0 || !strings.Contains(rr.Body.String(), "Admission Control") {
					t.Fatal("precondition: regular creation must be blocked by reserve")
				}
			}
			rr := tenant.call(t, "POST", "tenant/deploy", map[string]any{"catalog_item_id": "cat-vps-s", "host_id": "target", "project": "sandbox", "name": "web-vm"})
			t.Logf("catalog HTTP %d creates=%d result=%.200s", rr.Code, creates.Load(), rr.Body.Bytes())
			if enforce {
				if rr.Code != 409 || creates.Load() > 0 {
					t.Error("catalog ignored mandatory HA reserve")
				}
			} else if rr.Code != 202 || creates.Load() != 1 {
				t.Error("positive control failed")
			}
		})
	}
}

func TestAssuranceProjectPoll(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial_%t", partial), func(t *testing.T) {
			var failed atomic.Bool
			var creates atomic.Int32
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/1.0":
					io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node-a"},"api_extensions":["projects"]}}`)
				case "/1.0/projects":
					io.WriteString(w, `{"type":"sync","metadata":[{"name":"default"},{"name":"blue"}]}`)
				case "/1.0/instances":
					if r.Method == "POST" {
						creates.Add(1)
						io.WriteString(w, assuranceOK)
						return
					}
					if r.URL.Query().Get("project") == "blue" {
						if failed.Load() {
							http.Error(w, "blue inventory temporarily unavailable", 503)
							return
						}
						io.WriteString(w, `{"type":"sync","metadata":[{"name":"shared","project":"blue","type":"virtual-machine","status":"Running","expanded_config":{"limits.cpu":"3","limits.memory":"4GiB"}}]}`)
					} else {
						io.WriteString(w, `{"type":"sync","metadata":[{"name":"shared","project":"default","type":"virtual-machine","status":"Running","expanded_config":{"limits.cpu":"1","limits.memory":"2GiB"}}]}`)
					}
				default:
					http.NotFound(w, r)
				}
			})
			ctx := context.Background()
			tenant, id := assuranceTenant(t, c, "blue", 3)
			sc, err := c.s.loadTenantScope(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			c.s.collector.PollHost(ctx, "target")
			before, _ := c.s.computeTenantUsage(ctx, sc)
			if before.VCPU != 3 || before.Instances != 1 {
				t.Fatalf("expected 3 vCPU before second poll: %+v", before)
			}
			failed.Store(partial)
			c.s.collector.PollHost(ctx, "target")
			after, _ := c.s.computeTenantUsage(ctx, sc)
			rr := tenant.call(t, "POST", "tenant/deploy", map[string]any{"catalog_item_id": "cat-vps-s", "host_id": "target", "project": "blue", "name": "other"})
			t.Logf("before=%d after=%d quota=3 request=2 creates=%d HTTP %d: %.150s", before.VCPU, after.VCPU, creates.Load(), rr.Code, rr.Body.Bytes())
			if !partial && (after.VCPU != 3 || rr.Code != 403) {
				t.Error("positive inventory control failed")
			}
			if rr.Code < 400 || creates.Load() > 0 {
				t.Error("partial project data allowed a request over the existing quota")
			}
		})
	}
}

func TestAssuranceDRSProject(t *testing.T) {
	for _, project := range []string{"default", "blue"} {
		t.Run(project, func(t *testing.T) {
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/1.0":
					io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"source","server_version":"7.0"}}}`)
				case "/1.0/resources":
					io.WriteString(w, `{"type":"sync","metadata":{"memory":{"used":124554051584,"total":137438953472},"cpu":{"total":32}}}`)
				case "/1.0/projects":
					fmt.Fprintf(w, `{"type":"sync","metadata":[{"name":%q}]}`, project)
				case "/1.0/instances":
					fmt.Fprintf(w, `{"type":"sync","metadata":[{"name":"app","type":"virtual-machine","status":"Running","project":%q,"expanded_config":{"migration.stateful":"true","limits.cpu":"1","limits.memory":"2GiB"}}]}`, project)
				default:
					http.NotFound(w, r)
				}
			})
			ctx := context.Background()
			if _, err := c.s.collector.CreateHost(ctx, incus.HostRecord{ID: "peer", Name: "peer", TransportType: incus.TransportDemo, Endpoint: "demo://peer", Enabled: true}, incus.HostCredentials{}); err != nil {
				t.Fatal(err)
			}
			c.s.collector.PollHost(ctx, "target")
			c.s.collector.PollHost(ctx, "peer")
			run := func() int {
				rr := c.call(t, "POST", "ops/drs/rebalance", map[string]any{"mode": "live", "dry_run": true})
				parityOK(t, rr)
				t.Logf("DRS %.420s", rr.Body.Bytes())
				var result struct{ Proposals []struct{ Project string } }
				if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if len(result.Proposals) > 0 && result.Proposals[0].Project != project {
					t.Fatal("unexpected project")
				}
				return len(result.Proposals)
			}
			if run() != 1 {
				t.Fatal("unrestricted DRS control failed")
			}
			parityOK(t, c.call(t, "POST", "ops/placement-restrictions", map[string]any{"name": "only-source", "project": project, "allowed_host_ids": []string{"target"}}))
			if run() != 0 {
				t.Error("DRS proposal outside the project's allowed hosts")
			}
		})
	}
}

func TestAssuranceCreationOperationID(t *testing.T) {
	type state struct {
		id, status string
		err        error
	}
	var c parityClient
	ready := make(chan struct{})
	during := make(chan state, 1)
	c = paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		<-ready
		switch {
		case r.Method == "POST" && r.URL.Path == "/1.0/instances":
			w.WriteHeader(202)
			io.WriteString(w, assuranceAsync)
		case r.URL.Path == "/1.0/operations/check-op":
			var view state
			view.err = c.s.db.QueryRow("SELECT COALESCE(operation_id,''), status FROM tasks WHERE action='instance.create' AND target_name='demo'").Scan(&view.id, &view.status)
			select {
			case during <- view:
			default:
			}
			io.WriteString(w, assuranceFailed)
		default:
			http.NotFound(w, r)
		}
	})
	close(ready)
	rr := c.call(t, "POST", "hosts/target/instances", map[string]string{"name": "demo", "project": "default", "type": "virtual-machine", "source_type": "remote", "remote_alias": "ubuntu/26.04"})
	parityOK(t, rr)
	select {
	case st := <-during:
		if st.err != nil {
			t.Fatal(st.err)
		}
		var after state
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			after.err = c.s.db.QueryRow("SELECT COALESCE(operation_id,''), status FROM tasks WHERE action='instance.create' AND target_name='demo'").Scan(&after.id, &after.status)
			if after.err == nil && after.status == "failed" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("create: during=%s id=%q after=%s id=%q", st.status, st.id, after.status, after.id)
		if st.id != "check-op" || after.status != "failed" {
			t.Error("task ID must be available before polling; operation must end in failed")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("missing operation status query")
	}
}
