package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"testing"
	"time"

	"incuscenter/internal/ha"
)

func TestControlStorageRegression(t *testing.T) {

	t.Run("Lease", func(t *testing.T) {
		c := paritySetup(t, http.NotFound)
		a := ha.NewCoordinator(c.s.db, "a", "", "", "sqlite", 3*time.Second)
		b := ha.NewCoordinator(c.s.db, "b", "", "", "sqlite", 3*time.Second)
		if ok, e := a.TryAcquireOrRenew(context.Background()); !ok {
			t.Fatal(e)
		}
		c.s.SetHACoordinator(a)
		if _, err := c.s.db.Exec("UPDATE ha_control_plane_leases SET expires_at=?", time.Now().UTC().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		if ok, e := b.TryAcquireOrRenew(context.Background()); !ok {
			t.Fatal(e)
		}
		r := c.call(t, "GET", "health/ha", nil)
		if a.IsLeader() {
			t.Error("old leader still active")
		}
		if r.Code != 503 {
			t.Errorf("B leader=%v, A returned %d %s", b.IsLeader(), r.Code, r.Body.String())
		}
	})
	t.Run("HierarchicalResourcePools_Admission_And_Enforcement", func(t *testing.T) {

		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0/instances":
				io.WriteString(w, `{"type":"sync","metadata":[`+
					`{"name":"vm1","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"limits.cpu":"2","limits.memory":"2GiB"}},`+
					`{"name":"vm2","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"limits.cpu":"2","limits.memory":"2GiB"}}]}`)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		c.s.collector.PollHost(context.Background(), "target")

		_, e := c.s.db.Exec("INSERT INTO resource_pools(id,name,parent_id,cpu_limit) VALUES ('a','a','',2),('b','b','a',0),('c','c','b',0)")
		if e != nil {
			t.Fatal(e)
		}
		cycle := c.call(t, "PUT", "ops/resource-pools/a", map[string]any{"parent_id": "c"})
		if cycle.Code != 400 {
			t.Fatalf("cycle status %d", cycle.Code)
		}
		for i, n := range []string{"vm1", "vm2"} {
			r := c.call(t, "POST", "ops/resource-pools/c/members", map[string]any{"host_id": "target", "project": "default", "instance_name": n})
			if i == 0 {
				parityOK(t, r)
			} else if r.Code != 409 {
				t.Errorf("4 vCPU under parent limit 2 got %d %s", r.Code, r.Body.String())
			}
		}
		parityOK(t, c.call(t, "POST", "ops/resource-pools/b/members", map[string]any{"host_id": "target", "instance_name": "vm1"}))
		if _, e := c.s.db.Exec("DELETE FROM resource_pool_members"); e != nil {
			t.Fatal(e)
		}
		results := make(chan int, 2)
		for _, n := range []string{"vm1", "vm2"} {
			go func() {
				results <- c.call(t, "POST", "ops/resource-pools/c/members", map[string]any{"host_id": "target", "instance_name": n}).Code
			}()
		}
		a, b := <-results, <-results
		if !(a == 200 && b == 409 || b == 200 && a == 409) {
			t.Fatalf("concurrent admission: %d %d", a, b)
		}
	})
	for _, used := range []string{"16000000000", "15000000000"} {
		t.Run("IOPS_"+used, func(t *testing.T) {

			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/1.0/storage-pools":
					io.WriteString(w, `{"type":"sync","metadata":[{"name":"pool-full","driver":"zfs","status":"Created"},{"name":"pool-free","driver":"zfs","status":"Created"}]}`)
				case r.URL.Path == "/1.0/storage-pools/pool-full/resources":
					io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":`+used+`,"total":100000000000}}}`)
				case r.URL.Path == "/1.0/storage-pools/pool-free/resources":
					io.WriteString(w, `{"type":"sync","metadata":{"space":{"used":15000000000,"total":100000000000}}}`)
				case r.URL.Path == "/1.0/instances":
					io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-hot","status":"Stopped","expanded_devices":{"root":{"pool":"pool-full"}}},{"name":"vm-other","status":"Stopped","expanded_devices":{"root":{"pool":"pool-full"}}}]}`)
				case r.URL.Path == "/1.0/instances/vm-hot" || r.URL.Path == "/1.0/instances/vm-other":
					io.WriteString(w, `{"type":"sync","metadata":{"name":"`+strings.TrimPrefix(r.URL.Path, "/1.0/instances/")+`","status":"Stopped","expanded_devices":{"root":{"pool":"pool-full","size":"1GiB"}}}}`)
				default:
					io.WriteString(w, assuranceOK)
				}
			})
			c.s.collector.PollHost(context.Background(), "target")

			parityOK(t, c.call(t, "PUT", "ops/storage-drs/config", map[string]any{
				"enabled": true, "automation_level": "partially_automated", "space_threshold_pct": 80, "imbalance_threshold_pct": 15,
			}))
			_, e := c.s.db.Exec("INSERT INTO metric_samples_instance(host_id,project,instance_name,workload_kind,ts,disk_read_iops) VALUES ('target','default','vm-hot','vm',?,6000),('target','default','vm-other','vm',?,4000)", time.Now().Unix(), time.Now().Unix())
			if e != nil {
				t.Fatal(e)
			}
			tick := c.call(t, "POST", "ops/storage-drs/tick", nil)
			parityOK(t, tick)
			var res struct {
				Run storageDRSHistoryRecord `json:"run"`
			}
			_ = json.Unmarshal(tick.Body.Bytes(), &res)
			if res.Run.ProposalsCount != 1 {
				t.Fatalf("expected 1 Storage DRS proposal for 16%% vs 15%% pool, got %+v", res.Run)
			}

			if !strings.Contains(tick.Body.String(), "io_pressure") {
				t.Fatal(tick.Body.String())
			}
		})
	}
}

func TestSharedStorageSlots(t *testing.T) {
	c := paritySetup(t, http.NotFound)
	ctx := context.Background()
	reserve := func(name, src, dst string, size int64) error {
		p := storagePlan{storageRequest: storageRequest{HostID: "target", Project: "default", InstanceName: name, TargetPool: dst}, source: src, size: size, free: 100}
		return p.slot(ctx, c.s.db, name)
	}
	if err := reserve("a", "one", "two", 60); err != nil {
		t.Fatal(err)
	}
	if err := reserve("b", "three", "two", 50); err == nil {
		t.Fatal("overbooked capacity")
	}
	if err := reserve("b", "one", "two", 40); err != nil {
		t.Fatal(err)
	}
	if err := reserve("c", "one", "three", 10); err != errStorageBusy {
		t.Fatal("source limit", err)
	}
	if err := reserve("c", "three", "two", 10); err != errStorageBusy {
		t.Fatal("target limit", err)
	}
}

func TestStorageInvalidStates(t *testing.T) {
	for _, state := range []string{"Running", "Frozen", "Error"} {
		t.Run(state, func(t *testing.T) {
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/1.0/instances/container" {
					io.WriteString(w, `{"type":"sync","metadata":{"name":"container","type":"container","status":"`+state+`","location":"a","expanded_devices":{"root":{"pool":"one","size":"1GiB"}}}}`)
					return
				}
				io.WriteString(w, assuranceOK)
			})
			for _, live := range []bool{false, true} {
				r := c.call(t, "POST", "migrations/storage-vmotion", map[string]any{"host_id": "target", "instance_name": "container", "target_pool": "two", "target_cluster_member": "b", "live": live})
				if r.Code != 409 {
					t.Fatalf("expected 409, got %d", r.Code)
				}
			}
		})
	}
}
