package api

import (
	"context"
	"encoding/json"
	"fmt"
	"incuscenter/internal/ha"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAutomaticStorage(t *testing.T) {
	for _, mode := range []string{"evacuate", "drs", "shared", "offline", "ram", "failover", "fuller", "fallback", "io", "single", "noise", "blind", "realize", "changed", "advice", "cooldown", "source", "batch"} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			moved := map[string]string{}
			reads := map[string]int{}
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
					if mode == "io" || mode == "blind" || mode == "realize" {
						data = "[" + vm("vm1") + "," + vm("vm2") + "," + strings.Replace(vm("vm3"), "4GiB", "8GiB", 1)
						if mode == "blind" {
							data += `,{"name":"busyB","project":"default","type":"virtual-machine","architecture":"x86_64","status":"Running","location":"b","expanded_config":{"limits.memory":"2GiB","migration.stateful":"true"},"expanded_devices":{"root":{"pool":"new","path":"/","type":"disk","size":"4GiB"}}}`
							data += `,{"name":"busyC","project":"default","type":"virtual-machine","architecture":"x86_64","status":"Running","location":"c","expanded_config":{"limits.memory":"2GiB","migration.stateful":"true"},"expanded_devices":{"root":{"pool":"new","path":"/","type":"disk","size":"4GiB"}}}`
						}
						data += "]"
					}
				case "/1.0/instances/vm1", "/1.0/instances/vm2", "/1.0/instances/vm3":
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
					if name == "vm3" {
						data = strings.Replace(data, "4GiB", "8GiB", 1)
					}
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
					if mode == "source" && target == "a" {
						data = `{"space":{"total":100000000000,"used":1000000000}}`
					}
					if mode == "io" || mode == "blind" || mode == "realize" || mode == "single" || mode == "noise" {
						data = `{"space":{"total":100000000000,"used":15000000000}}`
					}
				case "/1.0/storage-pools/new/resources":
					total := int64(6 << 30)
					if target == "c" && mode != "shared" && mode != "fallback" && mode != "batch" {
						total = 5 << 30
					}
					data = fmt.Sprintf(`{"space":{"total":%d,"used":0}}`, total)
					reads[target]++
					if mode == "io" || mode == "blind" || mode == "realize" || mode == "single" || mode == "noise" {
						data = `{"space":{"total":100000000000,"used":15000000000}}`
					}
					if (target == "b" || target == "c") && (mode == "fuller" || mode == "fallback" && target == "b" || mode == "changed" && reads[target] > 1) {
						data = `{"space":{"total":100000000000,"used":95500000000}}`
					}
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
			case "drs", "fuller", "fallback", "io", "single", "noise", "blind", "realize", "changed", "advice", "cooldown", "source", "batch":
				if mode == "io" || mode == "blind" || mode == "realize" || mode == "single" || mode == "noise" {
					samples := map[string]float64{"vm1": 0, "vm2": 10000, "vm3": 4000}
					if mode == "noise" {
						samples = map[string]float64{"vm1": 2.9, "vm2": 2064}
					}
					for name, iops := range samples {
						if name == "vm3" && (mode == "single" || mode == "noise") {
							continue
						}
						if _, err := c.s.db.Exec("INSERT INTO metric_samples_instance(host_id,project,instance_name,workload_kind,ts,disk_read_iops) VALUES ('target','default',?,'vm',?,?)", name, time.Now().Unix(), iops); err != nil {
							t.Fatal(err)
						}
					}
					if mode == "blind" {
						if _, err := c.s.db.Exec("INSERT INTO metric_samples_instance(host_id,project,instance_name,workload_kind,ts,cpu_pct) VALUES ('target','default','busyB','vm',?,0)", time.Now().Unix()); err != nil {
							t.Fatal(err)
						}
					}
				}

				level := "fully_automated"
				count := 1
				if mode == "batch" {
					count = 2
				}
				if mode == "advice" {
					level = "partially_automated"
				}
				if mode == "cooldown" {
					if _, err := c.s.db.Exec("INSERT INTO storage_moves(workload,source_path,target_path,owner,reserved_bytes,expires_at,completed_at) VALUES ('target/default/vm1','a','b','task',0,0,?)", time.Now().Unix()); err != nil {
						t.Fatal(err)
					}
				}
				parityOK(t, c.call(t, "PUT", "ops/storage-drs/config", map[string]any{"enabled": true, "automation_level": level, "max_migrations_per_cycle": count}))
				reply := c.call(t, "POST", "ops/storage-drs/tick", nil)
				mu.Lock()
				defer mu.Unlock()
				parityOK(t, reply)
				if mode == "batch" {
					if len(moved) != 2 || moved["vm1"] == moved["vm2"] {
						t.Fatal(reply.Body.String())
					}
					return
				}
				if mode == "advice" {
					if len(moved) != 0 || !strings.Contains(reply.Body.String(), `"status":"recommended"`) || !strings.Contains(reply.Body.String(), `"projected_target_pct":66.66`) {
						t.Fatal(reply.Body.String())
					}
					return
				}
				if mode == "cooldown" && moved["vm2"] != "b" {
					t.Fatal(reply.Body.String())
				}
				if mode == "realize" {
					if moved["vm2"] == "" || !strings.Contains(reply.Body.String(), `"gap_reduction_iops":8000`) {
						t.Fatal(reply.Body.String())
					}
					mu.Unlock()
					defer mu.Lock()
					if _, err := c.s.db.Exec("DELETE FROM metric_samples_instance"); err != nil {
						t.Fatal(err)
					}
					for name, iops := range map[string]float64{"vm1": 0, "vm2": 2000, "vm3": 2000} {
						if _, err := c.s.db.Exec("INSERT INTO metric_samples_instance(host_id,project,instance_name,workload_kind,ts,disk_read_iops) VALUES ('target','default',?,'vm',?,?)", name, time.Now().Unix(), iops); err != nil {
							t.Fatal(err)
						}
					}
					parityOK(t, c.call(t, "PUT", "ops/storage-drs/config", map[string]any{"enabled": true, "automation_level": "partially_automated", "max_migrations_per_cycle": 1}))
					second := c.call(t, "POST", "ops/storage-drs/tick", nil)
					parityOK(t, second)
					var body struct {
						Run struct {
							Details struct {
								Realized []balanceRealization `json:"realized"`
							} `json:"details"`
						} `json:"run"`
					}
					if err := json.Unmarshal(second.Body.Bytes(), &body); err != nil {
						t.Fatal(err)
					}
					if len(body.Run.Details.Realized) != 1 {
						t.Fatal(second.Body.String())
					}
					got := body.Run.Details.Realized[0]
					if got.Status != "measured" || got.ExpectedIOGain != 8000 || got.AbsoluteGapBefore != 14000 || got.AbsoluteGapAfter != 0 || got.AbsoluteGain != 14000 || got.RelativeGapBefore != 1 || got.RelativeGapAfter != 0 || got.TotalBefore != 14000 || got.TotalAfter != 4000 || got.TotalChange != -10000 {
						t.Fatalf("%+v", got)
					}
					return
				}
				if mode == "fuller" || mode == "single" || mode == "noise" || mode == "blind" || mode == "changed" || mode == "source" {
					if len(moved) != 0 || !strings.Contains(reply.Body.String(), `"executed_count":0`) {
						t.Fatal(reply.Body.String())
					}
					if mode == "noise" && !strings.Contains(reply.Body.String(), "below minimum") {
						t.Fatal(reply.Body.String())
					}
					if mode == "blind" && !strings.Contains(reply.Body.String(), "IOPS telemetry incomplete") {
						t.Fatal(reply.Body.String())
					}
					if mode == "fuller" && !strings.Contains(reply.Body.String(), `"target_pct":95.5`) {
						t.Fatal(reply.Body.String())
					}
					return
				}
				want := "b"
				if mode == "fallback" {
					want = "c"
				}
				if mode == "io" && (moved["vm2"] == "" || !strings.Contains(reply.Body.String(), `"gap_reduction_iops":8000`)) {
					t.Fatal(reply.Body.String())
				}
				if len(moved) != 1 || !strings.Contains(reply.Body.String(), `"target_cluster_member":"`+want+`"`) || !strings.Contains(reply.Body.String(), `"executed_count":1`) {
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

func TestDRSProjection(t *testing.T) {
	cfg := storageDRSConfig{SpaceThresholdPct: 80, ImbalanceThresholdPct: 15, IOLatencyThresholdIOPS: 500}
	for _, tc := range []struct {
		name     string
		src, dst balanceLoad
		size     int64
		io       float64
		ok       bool
	}{
		{"exact_ceiling", balanceLoad{95, 100, 0, true}, balanceLoad{76, 100, 0, true}, 4, 0, false},
		{"below_ceiling", balanceLoad{95, 100, 0, true}, balanceLoad{75, 100, 0, true}, 4, 0, true},
		{"overshoot", balanceLoad{60, 100, 0, true}, balanceLoad{40, 100, 0, true}, 25, 0, false},
		{"fuller", balanceLoad{950, 1000, 0, true}, balanceLoad{955, 1000, 0, true}, 43, 0, false},
		{"idle", balanceLoad{15, 100, 10000, true}, balanceLoad{15, 100, 0, true}, 4, 0, false},
		{"only_transfers_peak", balanceLoad{15, 100, 10000, true}, balanceLoad{15, 100, 0, true}, 4, 10000, false},
		{"partial_relief", balanceLoad{15, 100, 10000, true}, balanceLoad{15, 100, 0, true}, 4, 4000, true},
		{"busy_destination", balanceLoad{15, 100, 10000, true}, balanceLoad{15, 100, 7000, true}, 4, 4000, false},
		{"unknown_destination", balanceLoad{15, 100, 14000, true}, balanceLoad{15, 100, 0, false}, 4 << 30, 10000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := balanceAction{RequiredBytes: tc.size, WorkloadIOPS: tc.io}
			if ok := a.evaluate(cfg, tc.src, tc.dst); ok != tc.ok || (a.Score > 0) != tc.ok {
				t.Fatalf("unexpected projection: %+v", a)
			}
			if tc.name == "unknown_destination" && a.Reason != "IOPS telemetry incomplete" {
				t.Fatal(a.Reason)
			}
		})
	}
}

func TestDRSGain(t *testing.T) {
	cfg := storageDRSConfig{SpaceThresholdPct: 80, ImbalanceThresholdPct: 15, IOLatencyThresholdIOPS: 500, MinIOPSGainAbsolute: 50, MinIOPSGainPct: 5}
	for _, tc := range []struct {
		gap, load float64
		ok        bool
	}{{500, 24, false}, {500, 25, true}, {2000, 49, false}, {2000, 50, true}, {14000, 10000, true}, {2066.9, 2.9, false}} {
		a := balanceAction{RequiredBytes: 4 << 30, WorkloadIOPS: tc.load}
		if a.evaluate(cfg, balanceLoad{15 << 30, 100 << 30, tc.gap, true}, balanceLoad{15 << 30, 100 << 30, 0, true}) != tc.ok {
			t.Errorf("%+v", a)
		}
	}
}
func TestMeasuredBalanceSeparatesAbsoluteAndRelative(t *testing.T) {
	// Lab shape: the move lowered the share of the gap, while the VM did more I/O and the absolute gap grew.
	got := measureBalance(2485.5, 0, 489.4, 4725.9)
	if math.Abs(got.AbsoluteGain-(-1751)) > 0.05 || math.Abs(got.TotalChange-2729.8) > 0.05 || math.Abs(got.RelativeGapBefore-1) > 0.0001 || math.Abs(got.RelativeGapAfter-0.8123) > 0.001 || got.AbsoluteGain >= 0 || got.RelativeGain <= 0 {
		t.Fatalf("%+v", got)
	}
	missing := realizeMoves([]balanceAction{{
		Status: "executed", TriggerKind: "io_pressure", HostID: "h", Project: "default", InstanceName: "vm",
		SourceIOPS: 100, TargetIOPS: 0, IOGain: 50, SourceResidents: []string{"default/vm", "default/other"},
	}}, map[string]float64{"h/default/vm": 40})
	if len(missing) != 1 || missing[0].Status != "incomplete" {
		t.Fatalf("%+v", missing)
	}
}

func TestDRSGainConfig(t *testing.T) {
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {})
	path := "ops/storage-drs/config"
	for _, body := range []map[string]any{{"min_iops_gain_absolute": 123.5, "min_iops_gain_pct": 7.5}, {"enabled": true}} {
		parityOK(t, c.call(t, "PUT", path, body))
		cfg := c.s.loadStorageDRSConfig(context.Background())
		if cfg.MinIOPSGainAbsolute != 123.5 || cfg.MinIOPSGainPct != 7.5 {
			t.Fatal(cfg)
		}
	}
	for _, body := range []map[string]any{{"min_iops_gain_absolute": -1}, {"min_iops_gain_pct": 101}} {
		if c.call(t, "PUT", path, body).Code != 400 {
			t.Fatal(body)
		}
	}
}
