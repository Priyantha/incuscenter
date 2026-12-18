package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"incuscenter/internal/ha"
)

func TestV060EpicsE2E(t *testing.T) {
	// 1. Control-Plane HA: Leader -> 200 /health/ha, Step-Down -> 503 /health/ha, Re-Acquire -> 200 + bumped epoch.
	t.Run("ControlPlaneHA_Health_And_Failover", func(t *testing.T) {
		c := paritySetup(t, http.NotFound)
		coord := ha.NewCoordinator(c.s.db, "cp-primary", "https://cp1.example.com", "v0.6.0", "postgres", 10*time.Second)
		if _, err := coord.TryAcquireOrRenew(context.Background()); err != nil {
			t.Fatal(err)
		}
		c.s.SetHACoordinator(coord)

		h1 := c.call(t, "GET", "health/ha", nil)
		if h1.Code != http.StatusOK || !strings.Contains(h1.Body.String(), `"leader"`) {
			t.Fatalf("expected 200 leader from /health/ha, got %d %s", h1.Code, h1.Body.String())
		}

		// Step down -> /health/ha must immediately return 503 standby for load balancers!
		parityOK(t, c.call(t, "POST", "ops/control-plane-ha/step-down", nil))
		h2 := c.call(t, "GET", "health/ha", nil)
		if h2.Code != http.StatusServiceUnavailable || !strings.Contains(h2.Body.String(), `"standby"`) {
			t.Fatalf("expected 503 standby after step-down, got %d %s", h2.Code, h2.Body.String())
		}

		standby := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{"host_id": "target", "instance_name": "db-vm", "target_pool": "fast-zfs"})
		if standby.Code != 503 {
			t.Fatalf("standby mutation accepted: %d", standby.Code)
		}
		// Re-acquire -> returns 200 leader with epoch=2.
		parityOK(t, c.call(t, "POST", "ops/control-plane-ha/acquire", nil))
		h3 := c.call(t, "GET", "health/ha", nil)
		if h3.Code != http.StatusOK || !strings.Contains(h3.Body.String(), `"lease_epoch":2`) {
			t.Fatalf("expected 200 leader epoch=2 after acquire, got %d %s", h3.Code, h3.Body.String())
		}
	})

	// 2. Live Storage vMotion: Preflight (same-pool, missing pool, SPBM, non-stateful) + simulated cross-member migration.
	t.Run("LiveStorageVMotion_Preflight_SPBM_And_Execute", func(t *testing.T) {
		var movedPool atomic.Value
		var movedLive atomic.Bool
		var verified atomic.Bool
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0/storage-pools":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"slow-dir","driver":"dir","status":"Created"},{"name":"fast-zfs","driver":"zfs","status":"Created"}]}`)
			case r.URL.Path == "/1.0/storage-pools/slow-dir/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":80000000000,"total":100000000000}}}`)
			case r.URL.Path == "/1.0/storage-pools/fast-zfs/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":10000000000,"total":100000000000}}}`)
			case r.URL.Path == "/1.0/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"architecture":"x86_64"},"memory":{"total":8589934592}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"a","status":"Online"},{"server_name":"b","status":"Online","architecture":"x86_64"}]}`)
			case r.URL.Path == "/1.0/instances/db-vm" && r.Method == "GET":
				pool, member := "slow-dir", "a"
				if movedLive.Load() {
					pool, member = "fast-zfs", "b"
					verified.Store(true)
				}
				io.WriteString(w, `{"type":"sync","metadata":{"name":"db-vm","architecture":"x86_64","location":"`+member+`","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"migration.stateful":"true","limits.memory":"2GiB"},"expanded_devices":{"root":{"type":"disk","path":"/","pool":"`+pool+`","size":"2GiB"}}}}`)
			case r.URL.Path == "/1.0/instances/db-vm" && r.Method == "POST":
				var body struct {
					Migration bool   `json:"migration"`
					Live      bool   `json:"live"`
					Pool      string `json:"pool"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Migration && r.URL.Query().Get("target") == "b" {
					movedPool.Store(body.Pool)
					movedLive.Store(body.Live)
				}
				w.WriteHeader(202)
				io.WriteString(w, assuranceAsync)
			case r.URL.Path == "/1.0/operations/check-op":
				io.WriteString(w, assuranceDone)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		c.s.collector.PollHost(context.Background(), "target")

		// Same pool blocked
		rSame := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{
			"host_id": "target", "instance_name": "db-vm", "target_pool": "slow-dir", "dry_run": true,
		})
		parityOK(t, rSame)
		if !strings.Contains(rSame.Body.String(), `"ready":false`) {
			t.Fatalf("expected same-pool storage vMotion blocked, got %s", rSame.Body.String())
		}

		// Missing pool blocked
		rMissing := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{
			"host_id": "target", "instance_name": "db-vm", "target_pool": "no-such-pool", "dry_run": true,
		})
		parityOK(t, rMissing)
		if !strings.Contains(rMissing.Body.String(), `"ready":false`) {
			t.Fatalf("expected missing pool blocked, got %s", rMissing.Body.String())
		}

		for _, member := range []string{"", "a", "missing"} {
			r := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{"host_id": "target", "instance_name": "db-vm", "target_pool": "fast-zfs", "target_cluster_member": member})
			if r.Code != 409 {
				t.Fatalf("invalid member %q: %d", member, r.Code)
			}
		}
		if _, err := c.s.db.Exec(`INSERT INTO storage_policies(id,name,required_drivers_json) VALUES('bound','dir only','["dir"]')`); err != nil {
			t.Fatal(err)
		}
		if _, err := c.s.db.Exec(`INSERT INTO instance_storage_policies(host_id,project,instance_name,policy_id) VALUES('target','default','db-vm','bound')`); err != nil {
			t.Fatal(err)
		}
		blocked := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{"host_id": "target", "instance_name": "db-vm", "target_pool": "fast-zfs", "target_cluster_member": "b"})
		if blocked.Code != 409 || !strings.Contains(blocked.Body.String(), "SPBM") {
			t.Fatal(blocked.Body.String())
		}
		if _, err := c.s.db.Exec("DELETE FROM instance_storage_policies"); err != nil {
			t.Fatal(err)
		}
		// Valid live storage vMotion preflight -> ready=true
		rOK := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{
			"host_id": "target", "instance_name": "db-vm", "target_pool": "fast-zfs", "target_cluster_member": "b", "dry_run": true,
		})
		parityOK(t, rOK)
		if !strings.Contains(rOK.Body.String(), `"ready":true`) {
			t.Fatalf("expected valid storage vMotion ready=true, got %s", rOK.Body.String())
		}

		// Execute live storage vMotion -> 202 Accepted + Incus receives pool="fast-zfs", live=true!
		rExec := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{
			"host_id": "target", "instance_name": "db-vm", "target_pool": "fast-zfs", "target_cluster_member": "b", "dry_run": false,
		})
		if rExec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 Accepted for storage vMotion, got %d %s", rExec.Code, rExec.Body.String())
		}
		awaitStorageTask(t, c, rExec.Body.Bytes())
		if !verified.Load() {
			t.Fatal("missing destination verification")
		}
		if movedPool.Load() != "fast-zfs" || !movedLive.Load() {
			t.Fatalf("expected Incus storage migration pool=fast-zfs live=true, got pool=%v live=%v", movedPool.Load(), movedLive.Load())
		}
	})

	// 3. Hierarchical Resource Pools: parent reservation enforcement, child limit admission, and Incus priority patch.
	t.Run("HierarchicalResourcePools_Admission_And_Enforcement", func(t *testing.T) {
		var patchedPriority atomic.Value
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0/instances":
				io.WriteString(w, `{"type":"sync","metadata":[`+
					`{"name":"vm1","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"limits.cpu":"2","limits.memory":"2GiB"}},`+
					`{"name":"vm2","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"limits.cpu":"2","limits.memory":"2GiB"}}]}`)
			case r.URL.Path == "/1.0/instances/vm1" && r.Method == "GET":
				io.WriteString(w, `{"type":"sync","metadata":{"name":"vm1","type":"virtual-machine","status":"Running","project":"default","config":{"limits.cpu":"2"}}}`)
			case r.URL.Path == "/1.0/instances/vm1" && (r.Method == "PUT" || r.Method == "PATCH"):
				var body struct{ Config map[string]string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				if v := body.Config["limits.cpu.priority"]; v != "" {
					patchedPriority.Store(v)
				}
				io.WriteString(w, assuranceOK)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		c.s.collector.PollHost(context.Background(), "target")

		// Create non-expandable parent pool (4 vCPU reservation / limit).
		pResp := c.call(t, "POST", "ops/resource-pools", map[string]any{
			"name": "prod-root", "cpu_reservation": 4, "cpu_limit": 4, "cpu_shares": 1000,
			"memory_reservation_mb": 8192, "memory_limit_mb": 8192, "expandable_reservation": false,
		})
		if pResp.Code != http.StatusCreated {
			t.Fatalf("create parent pool: %d %s", pResp.Code, pResp.Body.String())
		}
		var parent struct{ ID string }
		_ = json.Unmarshal(pResp.Body.Bytes(), &parent)

		// Child requesting 6 vCPU reservation exceeds non-expandable parent -> 409 Conflict!
		badChild := c.call(t, "POST", "ops/resource-pools", map[string]any{
			"name": "too-big", "parent_id": parent.ID, "cpu_reservation": 6, "cpu_limit": 6,
		})
		if badChild.Code != http.StatusConflict {
			t.Fatalf("expected 409 for child exceeding parent reservation, got %d %s", badChild.Code, badChild.Body.String())
		}

		// Valid child pool with cpu_limit=2 and High shares (2000 -> Incus priority 8).
		cResp := c.call(t, "POST", "ops/resource-pools", map[string]any{
			"name": "prod-web", "parent_id": parent.ID, "cpu_reservation": 2, "cpu_limit": 2, "cpu_shares": 2000,
		})
		if cResp.Code != http.StatusCreated {
			t.Fatalf("create child pool: %d %s", cResp.Code, cResp.Body.String())
		}
		var child struct{ ID string }
		_ = json.Unmarshal(cResp.Body.Bytes(), &child)

		// Assign vm1 (2 vCPU) with apply_limits=true -> succeeds and sets limits.cpu.priority=8!
		a1 := c.call(t, "POST", "ops/resource-pools/"+child.ID+"/members", map[string]any{
			"host_id": "target", "project": "default", "instance_name": "vm1", "apply_limits": true,
		})
		parityOK(t, a1)
		if patchedPriority.Load() != "8" {
			t.Fatalf("expected Incus limits.cpu.priority=8 for High shares, got %v", patchedPriority.Load())
		}

		// Assign vm2 (2 vCPU) -> exceeds child cpu_limit (2 + 2 > 2) -> 409 Conflict!
		a2 := c.call(t, "POST", "ops/resource-pools/"+child.ID+"/members", map[string]any{
			"host_id": "target", "project": "default", "instance_name": "vm2",
		})
		if a2.Code != http.StatusConflict {
			t.Fatalf("expected 409 when exceeding resource pool CPU limit, got %d %s", a2.Code, a2.Body.String())
		}
	})

	// 4. Advanced Storage DRS: space threshold recommendation + pool maintenance evacuation.
	t.Run("AdvancedStorageDRS_Balance_And_PoolEvacuation", func(t *testing.T) {
		var evacuated atomic.Int32
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0/storage-pools":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"pool-full","driver":"zfs","status":"Created"},{"name":"pool-free","driver":"zfs","status":"Created"}]}`)
			case r.URL.Path == "/1.0/storage-pools/pool-full/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":90000000000,"total":100000000000}}}`)
			case r.URL.Path == "/1.0/storage-pools/pool-free/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":15000000000,"total":100000000000}}}`)
			case r.URL.Path == "/1.0/instances":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-hot","type":"virtual-machine","status":"Stopped","project":"default","expanded_devices":{"root":{"type":"disk","path":"/","pool":"pool-full"}}}]}`)
			case r.URL.Path == "/1.0/instances/vm-hot" && r.Method == "GET":
				pool := "pool-full"
				if evacuated.Load() > 0 {
					pool = "pool-free"
				}
				io.WriteString(w, `{"type":"sync","metadata":{"name":"vm-hot","type":"virtual-machine","status":"Stopped","project":"default","expanded_devices":{"root":{"type":"disk","path":"/","pool":"`+pool+`","size":"1GiB"}}}}`)
			case r.URL.Path == "/1.0/instances/vm-hot" && r.Method == "POST":
				evacuated.Add(1)
				w.WriteHeader(202)
				io.WriteString(w, assuranceAsync)
			case r.URL.Path == "/1.0/operations/check-op":
				io.WriteString(w, assuranceDone)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		c.s.collector.PollHost(context.Background(), "target")

		parityOK(t, c.call(t, "PUT", "ops/storage-drs/config", map[string]any{
			"enabled": true, "automation_level": "partially_automated", "space_threshold_pct": 80, "imbalance_threshold_pct": 15,
		}))
		tick := c.call(t, "POST", "ops/storage-drs/tick", nil)
		parityOK(t, tick)
		var res struct {
			Run storageDRSHistoryRecord `json:"run"`
		}
		_ = json.Unmarshal(tick.Body.Bytes(), &res)
		if res.Run.ProposalsCount != 1 {
			t.Fatalf("expected 1 Storage DRS proposal for 90%% vs 15%% pool, got %+v", res.Run)
		}

		// Evacuate pool-full -> auto-selects pool-free and migrates vm-hot!
		ev := c.call(t, "POST", "ops/storage-drs/evacuate-pool", map[string]any{
			"host_id": "target", "source_pool": "pool-full", "dry_run": false,
		})
		if ev.Code != 202 {
			t.Fatal(ev.Body.String())
		}
		awaitStorageTask(t, c, ev.Body.Bytes())
		if evacuated.Load() != 1 || !strings.Contains(ev.Body.String(), `"target_pool":"pool-free"`) {
			t.Fatalf("expected 1 evacuated workload to pool-free, got count=%d body=%s", evacuated.Load(), ev.Body.String())
		}
	})
}

func awaitStorageTask(t *testing.T, c parityClient, b []byte) {
	t.Helper()
	var reply struct{ Task TaskRecord }
	if err := json.Unmarshal(b, &reply); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		var status, msg string
		if err := c.s.db.QueryRow("SELECT status,COALESCE(error_message,'') FROM tasks WHERE id=?", reply.Task.ID).Scan(&status, &msg); err != nil {
			t.Fatal(err)
		}
		if status == "succeeded" {
			return
		}
		if status != "running" {
			t.Fatal(status, msg)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("storage operation timeout")
}
