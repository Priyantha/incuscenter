package api

import (
	"context"
	"encoding/json"
	"fmt"
	"incuscenter/internal/ha"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAutomaticStorage(t *testing.T) {
	for _, mode := range []string{"evacuate", "drs", "shared", "offline", "ram", "failover"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			moved := map[string]string{}
			driver := "zfs"
			if mode == "shared" {
				driver = "ceph"
			}
			c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				target := r.URL.Query().Get("target")
				vm := func(name string) string {
					member, pool := "a", "old"
					if dst := moved[name]; dst != "" {
						member, pool = dst, "new"
					}
					return fmt.Sprintf(`{"name":%q,"project":"default","type":"virtual-machine","architecture":"x86_64","status":"Running","location":%q,"expanded_config":{"limits.memory":"2GiB","migration.stateful":"true"},"expanded_devices":{"root":{"pool":%q,"path":"/","type":"disk","size":"4GiB"}}}`, name, member, pool)
				}
				var data string
				switch r.URL.Path {
				case "/1.0/instances":
					data = "[" + vm("vm1") + "," + vm("vm2") + "]"
				case "/1.0/instances/vm1", "/1.0/instances/vm2":
					name := strings.TrimPrefix(r.URL.Path, "/1.0/instances/")
					if r.Method == "POST" {
						var body struct {
							Pool string
							Live bool
						}
						if json.NewDecoder(r.Body).Decode(&body) != nil || body.Pool != "new" || !body.Live || (target != "b" && target != "c") {
							t.Error("wrong Incus request")
							w.WriteHeader(400)
							return
						}
						moved[name] = target
						w.WriteHeader(202)
						io.WriteString(w, assuranceAsync)
						return
					}
					data = vm(name)
				case "/1.0/operations/check-op":
					io.WriteString(w, assuranceDone)
					return
				case "/1.0/cluster/members":
					status := "Online"
					if mode == "offline" {
						status = "Offline"
					}
					data = fmt.Sprintf(`[{"server_name":"a","status":"Online"},{"server_name":"b","status":%q,"architecture":"x86_64"},{"server_name":"c","status":%q,"architecture":"x86_64"},{"server_name":"d","status":"Online","architecture":"aarch64"}]`, status, status)
				case "/1.0/resources":
					total := int64(8 << 30)
					if mode == "ram" {
						total = 1 << 30
					}
					data = fmt.Sprintf(`{"cpu":{"architecture":"x86_64"},"memory":{"total":%d}}`, total)
				case "/1.0/storage-pools":
					data = fmt.Sprintf(`[{"name":"old","driver":"dir","status":"Created"},{"name":"new","driver":%q,"status":"Created"}]`, driver)
				case "/1.0/storage-pools/old/resources":
					data = `{"space":{"total":100000000000,"used":95000000000}}`
				case "/1.0/storage-pools/new/resources":
					total := int64(6 << 30)
					if target == "c" && mode != "shared" {
						total = 5 << 30
					}
					data = fmt.Sprintf(`{"space":{"total":%d,"used":0}}`, total)
				default:
					io.WriteString(w, assuranceOK)
					return
				}
				io.WriteString(w, `{"type":"sync","metadata":`+data+"}")
			})
			ctx := context.Background()
			c.s.collector.PollHost(ctx, "target")
			ev := func(dry bool) map[string]any {
				return map[string]any{"host_id": "target", "source_pool": "old", "target_pool": "new", "dry_run": dry}
			}
			path := "ops/storage-drs/evacuate-pool"
			switch mode {
			case "evacuate":
				preview := c.call(t, "POST", path, ev(true))
				if !strings.Contains(preview.Body.String(), `"target_cluster_member":"c"`) || !strings.Contains(preview.Body.String(), `"target_cluster_member":"b"`) {
					t.Fatal(preview.Body.String())
				}
				mu.Lock()
				before := len(moved)
				mu.Unlock()
				if before != 0 {
					t.Fatal("dry-run dispatched")
				}
				reply := c.call(t, "POST", path, ev(false))
				if reply.Code != 202 {
					t.Fatal(reply.Body.String())
				}
				awaitStorageTask(t, c, reply.Body.Bytes())
				mu.Lock()
				defer mu.Unlock()
				if len(moved) != 2 || moved["vm1"] == moved["vm2"] {
					t.Fatal(moved)
				}
			case "drs":
				parityOK(t, c.call(t, "PUT", "ops/storage-drs/config", map[string]any{"enabled": true, "automation_level": "fully_automated", "max_migrations_per_cycle": 1}))
				reply := c.call(t, "POST", "ops/storage-drs/tick", nil)
				mu.Lock()
				defer mu.Unlock()
				if len(moved) != 1 || !strings.Contains(reply.Body.String(), `"target_cluster_member":"b"`) || !strings.Contains(reply.Body.String(), `"executed_count":1`) {
					t.Fatal(reply.Body.String())
				}
			case "failover":
				p, e := c.s.selectStorage(ctx, storageRequest{HostID: "target", Project: "default", InstanceName: "vm1", TargetPool: "new"}, newStorageBudget())
				if e != nil {
					t.Fatal(e)
				}
				coord := ha.NewCoordinator(c.s.db, "node", "", "", "sqlite", time.Minute)
				c.s.SetHACoordinator(coord)
				if ok, e := coord.TryAcquireOrRenew(ctx); !ok {
					t.Fatal(e)
				}
				if _, _, e = c.s.startMove(ctx, p, nil); e == nil {
					t.Fatal("accepted old term")
				}
			default:
				reply := c.call(t, "POST", path, ev(false))
				mu.Lock()
				defer mu.Unlock()
				if reply.Code != 409 || len(moved) != 0 {
					t.Fatal(reply.Code, reply.Body.String())
				}
			}
		})
	}
}
