// Regression tests for IncusCenter reliability invariants (HA fencing, full backup round-trip,
// catalog OCI protocol, and async power operation task status).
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

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

type parityClient struct {
	s       *Server
	h       http.Handler
	session string
}

func paritySetup(t *testing.T, fn http.HandlerFunc) parityClient {
	t.Helper()
	srv, svc, handler, cleanup := newTestAPIServer(t, "parity")
	t.Cleanup(cleanup)
	t.Cleanup(srv.collector.CloseAll)
	target := httptest.NewTLSServer(fn)
	t.Cleanup(target.Close)
	ctx := context.Background()
	_, err := srv.collector.CreateHost(ctx, incus.HostRecord{ID: "target", Name: "target", TransportType: incus.TransportMTLS, Endpoint: target.URL, TLSCertFingerprint: fmt.Sprintf("SHA256:%x", sha256.Sum256(target.Certificate().Raw)), Enabled: true}, incus.HostCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	u, err := svc.CreateUser(ctx, "localadmin", "Local admin", "OnlyTemporary123!", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := svc.IssueSession(ctx, u, "127.0.0.1", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	return parityClient{srv, handler, token}
}

func (c parityClient) call(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, "/api/v1/"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: c.session})
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	return w
}

func parityOK(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code < 200 || w.Code >= 300 {
		t.Fatalf("HTTP %d: %.300s", w.Code, w.Body.Bytes())
	}
}

func TestParityFailoverRequiresConfirmedFencing(t *testing.T) {
	var starts, requests, resets atomic.Int32
	client := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && r.URL.Path == "/1.0/instances/replica/state" {
			var body struct{ Action string }
			if json.NewDecoder(r.Body).Decode(&body) == nil && body.Action == "start" {
				starts.Add(1)
			}
		}
		io.WriteString(w, `{"type":"sync","metadata":{}}`)
	})
	bmc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == "GET" && r.URL.Path == "/redfish/v1/Systems" {
			io.WriteString(w, `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`)
			return
		}
		if r.Method == "POST" {
			resets.Add(1)
		}
		http.Error(w, "fencing unavailable", http.StatusServiceUnavailable)
	}))
	defer bmc.Close()
	res := client.call(t, "POST", "integrations", map[string]any{"kind": "redfish", "name": "mock-bmc", "endpoint_url": bmc.URL})
	parityOK(t, res)
	var result struct{ ID string }
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatal("missing integration id")
	}
	if _, err := client.s.loadRedfishConfig(context.Background(), result.ID); err != nil {
		t.Errorf("valid Redfish integration failed to load: %v", err)
	}
	sqlDB := client.s.db
	_, err := sqlDB.Exec("INSERT INTO hosts(id,name,transport_type,endpoint,status,last_seen_at) VALUES('source','source','demo','demo://source','offline',?)", time.Now().UTC().Add(-1*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = sqlDB.Exec("UPDATE hosts SET status='online' WHERE id='target'"); err != nil {
		t.Fatal(err)
	}
	_, err = sqlDB.Exec("INSERT INTO replication_jobs(id,name,source_host_id,instance_name,target_host_id,target_name,last_status,last_run_at) VALUES('one','one','source','original','target','replica','succeeded',?)", time.Now().UTC().Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	parityOK(t, client.call(t, "PUT", "ha/policies", map[string]any{"host_id": "source", "enabled": true, "failover_host_id": "target", "redfish_integration_id": result.ID, "auto_fence": true, "heartbeat_timeout_sec": 120}))
	dry := client.call(t, "POST", "ha/evaluate", map[string]bool{"execute": false})
	parityOK(t, dry)
	if !strings.Contains(dry.Body.String(), "offline") || starts.Load() != 0 || resets.Load() != 0 {
		t.Fatalf("invalid dry run: %s", dry.Body.String())
	}
	res = client.call(t, "POST", "ha/evaluate", map[string]bool{"execute": true})
	t.Logf("HTTP %d, BMC requests=%d, reset attempts=%d, start requests=%d, response=%.400s", res.Code, requests.Load(), resets.Load(), starts.Load(), res.Body.String())
	if resets.Load() == 0 {
		t.Error("automatic fencing selected but no reset was attempted")
	}
	if starts.Load() != 0 {
		t.Error("replica start requested without confirmed fencing")
	}
}

func TestParityBackupRoundTrip(t *testing.T) {
	for _, mib := range []int{1, 257} {
		t.Run(fmt.Sprintf("%dMiB", mib), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "test.tar.gz")
			f, err := os.Create(file)
			if err != nil {
				t.Fatal(err)
			}
			gz, err := gzip.NewWriterLevel(f, gzip.NoCompression)
			if err != nil {
				t.Fatal(err)
			}
			tw := tar.NewWriter(gz)
			if err = tw.WriteHeader(&tar.Header{Name: "backup/data.bin", Mode: 0600, Size: int64(mib) << 20}); err != nil {
				t.Fatal(err)
			}
			block := make([]byte, 1<<20)
			for n := 0; n < mib; n++ {
				block[0] = byte(n)
				if _, err = tw.Write(block); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range []io.Closer{tw, gz, f} {
				if err = c.Close(); err != nil {
					t.Fatal(err)
				}
			}
			src, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			digest := sha256.New()
			size, err := io.Copy(digest, src)
			if err != nil {
				t.Fatal(err)
			}
			expected := fmt.Sprintf("%x", digest.Sum(nil))
			client := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/export") {
					http.ServeFile(w, r, file)
					return
				}
				io.WriteString(w, `{"type":"sync","metadata":{}}`)
			})
			const password = "local-roundtrip-test"
			rr := client.call(t, "POST", "hosts/target/instances/test/backup/export-encrypted", map[string]any{"passphrase": password, "instance_only": true})
			parityOK(t, rr)
			plain, err := DecryptBackupBytes(rr.Body.Bytes(), password)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("HTTP %d, tar.gz bytes=%d, decrypted bytes=%d", rr.Code, size, len(plain))
			if int64(len(plain)) != size || fmt.Sprintf("%x", sha256.Sum256(plain)) != expected {
				t.Error("decrypted backup differs from input archive")
			}
			if rr.Header().Get("X-IncusCenter-Plain-SHA256") != expected {
				t.Error("exported digest differs from full archive digest")
			}
			v := client.call(t, "POST", "backups/verify-now", map[string]any{"host_id": "target", "instance_name": "test", "test_restore": false})
			parityOK(t, v)
			var verdict struct{ Verification backupVerificationRecord }
			if err = json.Unmarshal(v.Body.Bytes(), &verdict); err != nil {
				t.Fatal(err)
			}
			rec := verdict.Verification
			t.Logf("verify status=%s, bytes=%d, message=%s", rec.Status, rec.SizeBytes, rec.Message)
			if !rec.IntegrityOK || rec.Status != "passed" || rec.SizeBytes != size || rec.SHA256 != expected {
				t.Error("verification did not validate the full, well-formed test archive")
			}
		})
	}
}

func TestParityCatalogSource(t *testing.T) {
	type source struct {
		Server   string
		Protocol string
		Alias    string
	}
	sent := make(chan source, 5)
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/1.0/instances" {
			var body struct{ Source source }
			if json.NewDecoder(r.Body).Decode(&body) == nil {
				sent <- body.Source
			}
		}
		io.WriteString(w, `{"type":"sync","metadata":{}}`)
	})
	result, err := c.s.db.Exec("INSERT INTO tenants(slug,name,status) VALUES('local','Local','active')")
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.s.db.Exec("INSERT INTO tenant_projects(id,tenant_id,host_id,incus_project) VALUES('one',?,'target','sandbox')", id); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	user, err := c.s.authSvc.CreateTenantUser(ctx, "localuser", "Local User", "test@example.test", "TestTemporary123!", auth.RoleTenantUser, id)
	if err != nil {
		t.Fatal(err)
	}
	c.session, _, err = c.s.authSvc.IssueSession(ctx, user, "127.0.0.1", "local-test")
	if err != nil {
		t.Fatal(err)
	}
	parityOK(t, c.call(t, "GET", "catalog", nil))
	for _, item := range []struct{ id, want string }{{"cat-vps-s", "simplestreams"}, {"cat-paas-nginx", "oci"}} {
		t.Run(item.id, func(t *testing.T) {
			r := c.call(t, "POST", "tenant/deploy", map[string]string{"catalog_item_id": item.id, "host_id": "target", "project": "sandbox", "name": "local-" + item.id})
			parityOK(t, r)
			select {
			case got := <-sent:
				t.Logf("HTTP %d, server=%s, protocol=%s, alias=%s", r.Code, got.Server, got.Protocol, got.Alias)
				if got.Protocol != item.want {
					t.Errorf("want %s protocol, got %s", item.want, got.Protocol)
				}
			case <-time.After(time.Second):
				t.Error("expected a create request")
			}
		})
	}
}

func TestParityAsyncPowerStatus(t *testing.T) {
	var received atomic.Bool
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "PUT" && r.URL.Path == "/1.0/instances/test/state":
			received.Store(true)
			w.WriteHeader(http.StatusAccepted)
			io.WriteString(w, `{"type":"async","operation":"/1.0/operations/local-op","metadata":{"id":"local-op","status":"Running","status_code":103}}`)
		case strings.HasPrefix(r.URL.Path, "/1.0/operations/local-op"):
			io.WriteString(w, `{"type":"sync","metadata":{"id":"local-op","status":"Failure","status_code":400,"err":"test failure"}}`)
		default:
			http.Error(w, "host telemetry unavailable", http.StatusServiceUnavailable)
		}
	})
	resp := c.call(t, "POST", "hosts/target/instances/test/state", map[string]string{"action": "start"})
	if !received.Load() {
		t.Fatal("host did not receive request")
	}
	var status string
	if err := c.s.db.QueryRow("SELECT status FROM tasks WHERE host_id='target' AND target_name='test' ORDER BY created_at DESC LIMIT 1").Scan(&status); err != nil {
		t.Fatal(err)
	}
	t.Logf("HTTP %d, host response=async, saved task status=%s", resp.Code, status)
	if status == "succeeded" {
		t.Error("power operation marked as succeeded without confirmation")
	}
}
