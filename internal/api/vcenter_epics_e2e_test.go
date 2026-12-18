package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"incuscenter/internal/incus"
)

func TestStrategicVCenterEpicsE2E(t *testing.T) {
	// 1. Epic 1 (vLCM): Preflight blocks rolling upgrade when N+1 is violated; dry-run & live rolling wave succeed when compliant.
	t.Run("vLCM_Preflight_And_RollingWave", func(t *testing.T) {
		var evacCalls, restoreCalls atomic.Int32
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1","server_clustered":true},"config":{"images.auto_update_interval":"24"}}}`)
			case r.URL.Path == "/1.0/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"total":8},"memory":{"used":1073741824,"total":17179869184}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"node1","url":"https://10.1.0.1:8443","status":"Online"},{"server_name":"node2","url":"https://10.1.0.2:8443","status":"Online"}]}`)
			case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/state"):
				var body struct{ Action string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Action == "evacuate" {
					evacCalls.Add(1)
				} else if body.Action == "restore" {
					restoreCalls.Add(1)
				}
				io.WriteString(w, assuranceOK)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		c.s.collector.PollHost(ctx, "target")

		// Enforce N+1 on evacuate: only 1 registered host snapshot -> preflight MUST report not ready & block live run with 409!
		parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: 1, EnforceOnEvacuate: true}))
		pf := c.call(t, "POST", "ops/lifecycle/preflight", map[string]any{"cluster_host_id": "target"})
		parityOK(t, pf)
		var pfRes struct {
			Ready    bool     `json:"ready"`
			Blockers []string `json:"blockers"`
		}
		_ = json.Unmarshal(pf.Body.Bytes(), &pfRes)
		if pfRes.Ready || len(pfRes.Blockers) == 0 {
			t.Fatalf("expected vLCM preflight to block single-host cluster under N+1, got %+v", pfRes)
		}
		blocked := c.call(t, "POST", "ops/lifecycle/runs", map[string]any{"cluster_host_id": "target", "strategy": "rolling_maintenance", "dry_run": false})
		if blocked.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict when preflight fails, got %d %s", blocked.Code, blocked.Body.String())
		}

		// Disable N+1 evacuate block so we can verify full sequential evacuate -> upgrade -> restore wave across both members
		parityOK(t, c.call(t, "PUT", "ha/admission-control/config", haAdmissionConfig{ReservedHostFailures: 1, EnforceOnEvacuate: false}))
		live := c.call(t, "POST", "ops/lifecycle/runs", map[string]any{"cluster_host_id": "target", "strategy": "rolling_maintenance", "dry_run": false})
		if live.Code != http.StatusAccepted {
			t.Fatalf("expected 202 Accepted for rolling run, got %d %s", live.Code, live.Body.String())
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if evacCalls.Load() >= 2 && restoreCalls.Load() >= 2 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if evacCalls.Load() != 2 || restoreCalls.Load() != 2 {
			t.Fatalf("expected 2 evacuates and 2 restores across 2-node cluster, got evac=%d restore=%d", evacCalls.Load(), restoreCalls.Load())
		}

		// package_upgrade on a non-SSH connector MUST be rejected BEFORE evacuating any node (HTTP 409, evacCalls unchanged!)
		evacBefore := evacCalls.Load()
		pkgRun := c.call(t, "POST", "ops/lifecycle/runs", map[string]any{"cluster_host_id": "target", "strategy": "package_upgrade", "dry_run": false})
		if pkgRun.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict rejecting package_upgrade before evacuation on non-SSH host, got %d %s", pkgRun.Code, pkgRun.Body.String())
		}
		if evacCalls.Load() != evacBefore {
			t.Fatalf("expected 0 additional evacuations when package_upgrade rejected upfront, got %d", evacCalls.Load()-evacBefore)
		}
	})

	// 2. Epic 2 (Host Profiles): Detects real /1.0 config drift, auto-remediates via PATCH /1.0, and confirms compliance.
	t.Run("HostProfiles_Drift_And_AutoRemediate", func(t *testing.T) {
		var currentVal atomic.Value
		currentVal.Store("24")
		var patches atomic.Int32
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1"},"config":{"images.auto_update_interval":"`+currentVal.Load().(string)+`"}}}`)
			case r.Method == "PATCH" && r.URL.Path == "/1.0":
				var body struct{ Config map[string]string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				if v, ok := body.Config["images.auto_update_interval"]; ok {
					currentVal.Store(v)
					patches.Add(1)
				}
				io.WriteString(w, assuranceOK)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		rr := c.call(t, "POST", "ops/host-profiles", map[string]any{
			"name":                 "prod-baseline",
			"desired_incus_config": map[string]string{"images.auto_update_interval": "6"},
			"attached_host_ids":    []string{"target"},
		})
		parityOK(t, rr)
		var created struct{ Profile hostProfile }
		_ = json.Unmarshal(rr.Body.Bytes(), &created)

		// Check drift -> must detect 24 != 6
		chk := c.call(t, "POST", "ops/host-profiles/"+created.Profile.ID+"/check", map[string]any{})
		parityOK(t, chk)
		var chkRes struct {
			AllCompliant bool `json:"all_compliant"`
		}
		_ = json.Unmarshal(chk.Body.Bytes(), &chkRes)
		if chkRes.AllCompliant {
			t.Fatal("expected config drift (24 != 6) to be detected")
		}

		// Remediate -> must PATCH /1.0 and return compliant=true!
		rem := c.call(t, "POST", "ops/host-profiles/"+created.Profile.ID+"/remediate", map[string]any{})
		parityOK(t, rem)
		if patches.Load() != 1 || currentVal.Load().(string) != "6" {
			t.Fatalf("expected 1 PATCH setting value to '6', got patches=%d val=%q", patches.Load(), currentVal.Load().(string))
		}
		chk2 := c.call(t, "POST", "ops/host-profiles/"+created.Profile.ID+"/check", map[string]any{})
		_ = json.Unmarshal(chk2.Body.Bytes(), &chkRes)
		if !chkRes.AllCompliant {
			t.Fatal("expected host to be compliant after remediation")
		}
	})

	// 3. Epic 3 (SPBM): Enforced storage policy blocks non-compliant pool driver (409) and allows compliant pool.
	t.Run("SPBM_Enforcement_And_Compliance", func(t *testing.T) {
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1"}}}`)
			case "/1.0/storage-pools":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"slow-dir","driver":"dir"},{"name":"fast-zfs","driver":"zfs"}]}`)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		c.s.collector.PollHost(context.Background(), "target")

		pr := c.call(t, "POST", "ops/storage-policies", map[string]any{
			"name":             "gold-zfs-only",
			"tier":             "gold-nvme",
			"required_drivers": []string{"zfs"},
			"max_iops_read":    3000,
			"enforced":         true,
		})
		parityOK(t, pr)
		var pol struct{ Policy storagePolicy }
		_ = json.Unmarshal(pr.Body.Bytes(), &pol)

		// Attempt creating instance on 'slow-dir' with gold-zfs-only policy -> MUST return 409 Conflict!
		bad := c.call(t, "POST", "hosts/target/instances", map[string]any{
			"name": "db-01", "project": "default", "type": "container",
			"source_type": "remote", "remote_alias": "alpine/3.21",
			"pool": "slow-dir", "storage_policy_id": pol.Policy.ID,
		})
		if bad.Code != http.StatusConflict || !strings.Contains(bad.Body.String(), "SPBM") {
			t.Fatalf("expected 409 Conflict from SPBM on dir pool, got %d %s", bad.Code, bad.Body.String())
		}

		// Creating on 'fast-zfs' MUST pass SPBM check!
		good := c.call(t, "POST", "hosts/target/instances", map[string]any{
			"name": "db-01", "project": "default", "type": "container",
			"source_type": "remote", "remote_alias": "alpine/3.21",
			"pool": "fast-zfs", "storage_policy_id": pol.Policy.ID,
		})
		if good.Code != http.StatusAccepted {
			t.Fatalf("expected 202 Accepted on compliant zfs pool, got %d %s", good.Code, good.Body.String())
		}

		// Enforced SPBM policy with require_replication=true MUST block provisioning when no replication job exists!
		prRepl := c.call(t, "POST", "ops/storage-policies", map[string]any{
			"name":                "replicated-gold",
			"tier":                "gold-nvme",
			"required_drivers":    []string{"zfs"},
			"require_replication": true,
			"enforced":            true,
		})
		parityOK(t, prRepl)
		var polRepl struct{ Policy storagePolicy }
		_ = json.Unmarshal(prRepl.Body.Bytes(), &polRepl)
		// Insert a replication job in project 'blue' for 'unreplicated-db' -> creating 'unreplicated-db' in project 'default' MUST STILL be blocked (project-scoped)!
		_, _ = c.s.db.Exec(`INSERT INTO replication_jobs(id,name,source_host_id,source_project,instance_name,target_host_id,target_name,enabled) VALUES('r-blue','r-blue','target','blue','unreplicated-db','peer','unreplicated-db-r',1)`)
		noRepl := c.call(t, "POST", "hosts/target/instances", map[string]any{
			"name": "unreplicated-db", "project": "default", "type": "container",
			"source_type": "remote", "remote_alias": "alpine/3.21",
			"pool": "fast-zfs", "storage_policy_id": polRepl.Policy.ID,
		})
		if noRepl.Code != http.StatusConflict || !strings.Contains(noRepl.Body.String(), "replication") {
			t.Fatalf("expected 409 Conflict blocking workload in project 'default' even when project 'blue' has replication, got %d %s", noRepl.Code, noRepl.Body.String())
		}
	})

	// 4. Epic 4 (Continuous DRS) & Epic 5 (Live vMotion): Scheduler tick + Live vMotion stateful enforcement & live=true!
	t.Run("ContinuousDRS_And_LiveVMotion", func(t *testing.T) {
		var liveMigrated atomic.Int32
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"source"}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"source","status":"Online"},{"server_name":"peer","status":"Online"}]}`)
			case r.URL.Path == "/1.0/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"total":16},"memory":{"used":15032385536,"total":17179869184}}}`)
			case r.URL.Path == "/1.0/instances":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"app-vm","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"migration.stateful":"true","limits.cpu":"1","limits.memory":"2GiB"}}]}`)
			case r.URL.Path == "/1.0/instances/app-vm" && r.Method == "GET":
				io.WriteString(w, `{"type":"sync","metadata":{"name":"app-vm","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"migration.stateful":"true"}}}`)
			case r.URL.Path == "/1.0/instances/app-vm" && r.Method == "POST":
				var body struct {
					Migration bool `json:"migration"`
					Live      bool `json:"live"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Migration && body.Live {
					liveMigrated.Add(1)
				}
				w.WriteHeader(202)
				io.WriteString(w, assuranceAsync)
			case r.URL.Path == "/1.0/operations/check-op":
				io.WriteString(w, assuranceDone)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		_, _ = c.s.collector.CreateHost(ctx, incus.HostRecord{ID: "peer", Name: "peer", TransportType: incus.TransportDemo, Endpoint: "demo://peer", Enabled: true}, incus.HostCredentials{})
		c.s.collector.PollHost(ctx, "target")
		c.s.collector.PollHost(ctx, "peer")

		// Configure Continuous DRS scheduler and trigger manual cycle
		parityOK(t, c.call(t, "PUT", "ops/drs/scheduler", map[string]any{
			"enabled": true, "automation_level": "partially_automated", "interval_minutes": 10,
			"migration_mode": "live", "imbalance_threshold_pct": 15, "respect_ha_admission": false,
		}))
		tick := c.call(t, "POST", "ops/drs/scheduler/tick", map[string]any{})
		parityOK(t, tick)
		var tickRes struct{ Run drsHistoryRecord }
		_ = json.Unmarshal(tick.Body.Bytes(), &tickRes)
		if tickRes.Run.ProposalsCount != 1 {
			t.Fatalf("expected 1 live DRS proposal from continuous scheduler, got %+v", tickRes.Run)
		}

		// Live vMotion preflight with non-existent target host MUST report ready=false!
		missingTarget := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "non-existent-host",
			"project": "default", "instance_name": "app-vm", "dry_run": true,
		})
		parityOK(t, missingTarget)
		var mtRes struct {
			Ready   bool   `json:"ready"`
			Blocker string `json:"blocker"`
		}
		_ = json.Unmarshal(missingTarget.Body.Bytes(), &mtRes)
		if mtRes.Ready || mtRes.Blocker == "" {
			t.Fatalf("expected live vMotion preflight with non-existent target host to report ready=false, got %+v", mtRes)
		}

		// Live vMotion preflight with valid target_host_id + conflicting/non-existent target_cluster_member MUST report ready=false!
		conflictTarget := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "peer", "target_cluster_member": "missing-node",
			"project": "default", "instance_name": "app-vm", "dry_run": true,
		})
		parityOK(t, conflictTarget)
		var ctRes struct {
			Ready   bool   `json:"ready"`
			Blocker string `json:"blocker"`
		}
		_ = json.Unmarshal(conflictTarget.Body.Bytes(), &ctRes)
		if ctRes.Ready || ctRes.Blocker == "" {
			t.Fatalf("expected conflicting target_host_id + target_cluster_member to report ready=false, got %+v", ctRes)
		}

		// Continuous DRS in fully_automated mode MUST actually execute the migration!
		parityOK(t, c.call(t, "PUT", "ops/drs/scheduler", map[string]any{
			"enabled": true, "automation_level": "fully_automated", "interval_minutes": 10,
			"migration_mode": "live", "imbalance_threshold_pct": 15, "respect_ha_admission": false,
		}))
		autoTick := c.call(t, "POST", "ops/drs/scheduler/tick", map[string]any{})
		parityOK(t, autoTick)
		var autoRes struct{ Run drsHistoryRecord }
		_ = json.Unmarshal(autoTick.Body.Bytes(), &autoRes)
		if autoRes.Run.ExecutedCount != 1 || liveMigrated.Load() < 1 {
			t.Fatalf("expected fully_automated DRS to execute 1 live migration, got executed=%d live=%d", autoRes.Run.ExecutedCount, liveMigrated.Load())
		}

		// Live vMotion execution must send Live: true and persist operation_id (disable require_encrypted_transport for local httptest http:// server)
		parityOK(t, c.call(t, "PUT", "ops/vmotion/guardrails", map[string]any{
			"max_concurrent_per_host": 4, "require_encrypted_transport": false,
			"cpu_baseline_mode": "warn", "evc_cpu_model": "x86-64-v3",
		}))
		beforeVM := liveMigrated.Load()
		vm := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "peer",
			"project": "default", "instance_name": "app-vm",
		})
		if vm.Code != http.StatusAccepted || liveMigrated.Load() != beforeVM+1 {
			t.Fatalf("expected 202 Accepted + 1 live migration call, got HTTP %d live=%d body=%s", vm.Code, liveMigrated.Load(), vm.Body.String())
		}

		// Verify require_encrypted_transport=true blocks an unencrypted http:// source host!
		_, _ = c.s.db.Exec(`UPDATE hosts SET endpoint = REPLACE(endpoint, 'https://', 'http://') WHERE id = 'target'`)
		parityOK(t, c.call(t, "PUT", "ops/vmotion/guardrails", map[string]any{
			"max_concurrent_per_host": 4, "require_encrypted_transport": true,
			"cpu_baseline_mode": "enforce", "evc_cpu_model": "x86-64-v3",
		}))
		unenc := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "peer",
			"project": "default", "instance_name": "app-vm", "dry_run": true,
		})
		parityOK(t, unenc)
		var unencRes struct {
			Ready   bool   `json:"ready"`
			Blocker string `json:"blocker"`
		}
		_ = json.Unmarshal(unenc.Body.Bytes(), &unencRes)
		if unencRes.Ready || !strings.Contains(unencRes.Blocker, "encrypted") {
			t.Fatalf("expected require_encrypted_transport=true to block http:// host, got %+v", unencRes)
		}
	})

	// 5. EVC CPU Vendor/Model Baseline Enforcement: Intel -> AMD blocked without raw.qemu -cpu pin, allowed once pinned!
	t.Run("VMotion_EVC_CPU_Baseline_Enforcement", func(t *testing.T) {
		var unavailable atomic.Bool
		var rawQemu atomic.Value
		rawQemu.Store("")
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0/cluster/members":
				if unavailable.Load() {
					http.Error(w, "cluster unavailable", 503)
					return
				}
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"intel-node","status":"Online"},{"server_name":"amd-peer","status":"Online"}]}`)
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"intel-node"}}}`)
			case r.URL.Path == "/1.0/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"architecture":"x86_64","total":8,"sockets":[{"name":"Intel Xeon Gold","vendor":"GenuineIntel"}]},"memory":{"used":1073741824,"total":17179869184}}}`)
			case r.URL.Path == "/1.0/instances/evc-vm" && r.Method == "GET":
				io.WriteString(w, `{"type":"sync","metadata":{"name":"evc-vm","type":"virtual-machine","status":"Running","project":"default","expanded_config":{"migration.stateful":"true","raw.qemu":"`+rawQemu.Load().(string)+`"}}}`)
			case r.URL.Path == "/1.0/instances/evc-vm" && (r.Method == "PATCH" || r.Method == "PUT"):
				var body struct {
					Config map[string]string `json:"config"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body.Config["raw.qemu"] != "" {
					rawQemu.Store(body.Config["raw.qemu"])
				}
				io.WriteString(w, assuranceOK)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		_, _ = c.s.collector.CreateHost(ctx, incus.HostRecord{ID: "amd-peer", Name: "amd-peer", TransportType: incus.TransportDemo, Endpoint: "demo://amd-peer", Enabled: true}, incus.HostCredentials{})
		c.s.collector.PollHost(ctx, "target")
		c.s.collector.PollHost(ctx, "amd-peer")
		// Ensure amd-peer snapshot carries AMD EPYC socket telemetry (testing genuine Intel -> AMD mismatch)
		if amdSnap, err := c.s.collector.GetHostSnapshot(ctx, "amd-peer"); err == nil && amdSnap != nil && amdSnap.Resources != nil {
			amdSnap.Resources.CPU.Architecture = "x86_64"
			amdSnap.Resources.CPU.Sockets = []struct {
				Name   string `json:"name"`
				Vendor string `json:"vendor"`
				Socket int    `json:"socket"`
				Cores  []struct {
					Core int `json:"core"`
				} `json:"cores"`
			}{{Name: "AMD EPYC 7313", Vendor: "AuthenticAMD"}}
		}

		// Enforce EVC baseline (disable encrypted check for local httptest server)
		parityOK(t, c.call(t, "PUT", "ops/vmotion/guardrails", map[string]any{
			"max_concurrent_per_host": 2, "require_encrypted_transport": false,
			"cpu_baseline_mode": "enforce", "evc_cpu_model": "x86-64-v3",
		}))

		// Without raw.qemu -cpu pin -> MUST be blocked (ready=false)!
		pf1 := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "amd-peer",
			"project": "default", "instance_name": "evc-vm", "dry_run": true,
		})
		parityOK(t, pf1)
		var r1 struct {
			Ready   bool   `json:"ready"`
			Blocker string `json:"blocker"`
		}
		_ = json.Unmarshal(pf1.Body.Bytes(), &r1)
		if r1.Ready || !strings.Contains(r1.Blocker, "CPU baseline mismatch") {
			t.Fatalf("expected Intel->AMD live vMotion without EVC pin to be blocked, got %+v", r1)
		}

		// These are fail-closed acceptance checks. No external host is contacted.
		probe := func(t *testing.T, model, host, member string) {
			t.Helper()
			rawQemu.Store("-cpu " + model)
			resp := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
				"source_host_id": "target", "target_host_id": host, "target_cluster_member": member,
				"project": "default", "instance_name": "evc-vm", "dry_run": true,
			})
			var result struct{ Ready *bool }
			t.Logf("HTTP %d %s", resp.Code, resp.Body.Bytes())
			if resp.Code >= 400 {
				return
			}
			if json.Unmarshal(resp.Body.Bytes(), &result) != nil || result.Ready == nil || *result.Ready {
				t.Error("expected a blocked preflight")
			}
		}
		t.Run("BaselineMismatch", func(t *testing.T) { probe(t, "host", "amd-peer", "") })
		t.Run("MemberListUnavailable", func(t *testing.T) {
			unavailable.Store(true)
			defer unavailable.Store(false)
			probe(t, "x86-64-v3", "", "missing-node")
		})
		t.Run("TargetAtCapacity", func(t *testing.T) {
			vmotionConcMu.Lock()
			old := vmotionActiveByHost["amd-peer"]
			vmotionActiveByHost["amd-peer"] = 2
			vmotionConcMu.Unlock()
			defer func() { vmotionConcMu.Lock(); vmotionActiveByHost["amd-peer"] = old; vmotionConcMu.Unlock() }()
			probe(t, "x86-64-v3", "amd-peer", "")
		})
		rawQemu.Store("")
		// Apply EVC CPU baseline (-cpu x86-64-v3) -> preflight MUST now pass with evc_baseline_pinned=true!
		parityOK(t, c.call(t, "POST", "ops/vmotion/evc-apply", map[string]any{
			"host_id": "target", "project": "default", "instance_name": "evc-vm", "evc_cpu_model": "x86-64-v3",
		}))
		pf2 := c.call(t, "POST", "migrations/live-vmotion", map[string]any{
			"source_host_id": "target", "target_host_id": "amd-peer",
			"project": "default", "instance_name": "evc-vm", "dry_run": true,
		})
		parityOK(t, pf2)
		var r2 struct {
			Ready             bool `json:"ready"`
			EVCBaselinePinned bool `json:"evc_baseline_pinned"`
		}
		_ = json.Unmarshal(pf2.Body.Bytes(), &r2)
		if !r2.Ready || !r2.EVCBaselinePinned {
			t.Fatalf("expected Intel->AMD live vMotion WITH EVC pin to be ready=true, got %+v", r2)
		}
	})

	// 6. vLCM P0 Regression: package_upgrade MUST verify per-member SSH connector BEFORE any evacuation!
	t.Run("VLCM_PerNode_SSH_Required_Before_Evacuation", func(t *testing.T) {
		var evacCalled atomic.Bool
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1"}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"node1","url":"https://10.0.0.1:8443","status":"Online"},{"server_name":"node2","url":"https://10.0.0.2:8443","status":"Online"}]}`)
			case strings.HasPrefix(r.URL.Path, "/1.0/cluster/members/") && strings.HasSuffix(r.URL.Path, "/state"):
				evacCalled.Store(true)
				io.WriteString(w, assuranceOK)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		c.s.collector.PollHost(ctx, "target")
		// Even if we request package_upgrade on a 2-node cluster where node2 has no dedicated ssh_unix connector,
		// handleStartLifecycleRun MUST block with HTTP 409 BEFORE evacuating node1!
		resp := c.call(t, "POST", "ops/lifecycle/runs", map[string]any{
			"cluster_host_id": "target", "strategy": "package_upgrade", "members": []string{"node1", "node2"},
		})
		if resp.Code != http.StatusConflict {
			t.Fatalf("expected HTTP 409 when per-member SSH connector is missing, got %d: %s", resp.Code, resp.Body.String())
		}
		if evacCalled.Load() {
			t.Fatalf("evacuation MUST NOT be called when per-member SSH pre-check fails")
		}
	})

	// 7. Continuous DRS Multi-Cluster Partitioning: never propose cross-cluster intra-cluster migration!
	t.Run("DRS_MultiCluster_Partitioning", func(t *testing.T) {
		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"clusterA-node1","server_clustered":true}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"clusterA-node1","url":"https://10.10.0.1:8443","status":"Online"}]}`)
			case r.URL.Path == "/1.0/resources":
				// 90% memory used on Cluster A
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"architecture":"x86_64","total":8},"memory":{"used":15461882265,"total":17179869184}}}`)
			case r.URL.Path == "/1.0/instances":
				io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-a1","type":"virtual-machine","status":"Running","project":"default","location":"clusterA-node1","expanded_config":{"limits.cpu":"2","limits.memory":"2GiB","migration.stateful":"true"}}]}`)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		// Register a separate independent Cluster B host (10% memory used)
		_, _ = c.s.collector.CreateHost(ctx, incus.HostRecord{ID: "cluster-b-host", Name: "clusterB-node1", TransportType: incus.TransportDemo, Endpoint: "demo://cluster-b-node1", Enabled: true}, incus.HostCredentials{})
		c.s.collector.PollHost(ctx, "target")
		c.s.collector.PollHost(ctx, "cluster-b-host")

		parityOK(t, c.call(t, "PUT", "ops/drs/scheduler", map[string]any{
			"enabled": true, "automation_level": "partially_automated", "interval_minutes": 5,
			"migration_mode": "auto", "imbalance_threshold_pct": 10, "max_migrations_per_cycle": 2,
			"cooldown_minutes": 1, "respect_ha_admission": false,
		}))
		tick := c.call(t, "POST", "ops/drs/scheduler/tick", map[string]any{})
		parityOK(t, tick)
		var res struct {
			Run struct {
				ProposalsCount int `json:"proposals_count"`
			} `json:"run"`
		}
		_ = json.Unmarshal(tick.Body.Bytes(), &res)
		if res.Run.ProposalsCount != 0 {
			t.Fatalf("expected 0 DRS proposals across two separate clusters, got %d (%s)", res.Run.ProposalsCount, tick.Body.String())
		}
	})

	// 8. vLCM P0 Positive 3-Node Proof: multi-node package_upgrade dispatches SSH ONLY to the evacuated member (node1->node1, node2->node2, node3->node3)!
	t.Run("VLCM_3Node_PerMember_SSH_Dispatch", func(t *testing.T) {
		var mu sync.Mutex
		var trace []string
		sshHits := map[string]int{"node1": 0, "node2": 0, "node3": 0}

		c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1.0":
				io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1","server_clustered":true}}}`)
			case r.URL.Path == "/1.0/cluster/members":
				io.WriteString(w, `{"type":"sync","metadata":[`+
					`{"server_name":"node1","url":"https://10.99.0.1:8443","status":"Online"},`+
					`{"server_name":"node2","url":"https://10.99.0.2:8443","status":"Online"},`+
					`{"server_name":"node3","url":"https://10.99.0.3:8443","status":"Online"}]}`)
			case r.URL.Path == "/1.0/resources":
				io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"total":8},"memory":{"used":1073741824,"total":17179869184}}}`)
			case strings.HasPrefix(r.URL.Path, "/1.0/cluster/members/") && strings.HasSuffix(r.URL.Path, "/state"):
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/1.0/cluster/members/"), "/")
				var body struct{ Action string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				trace = append(trace, body.Action+":"+parts[0])
				mu.Unlock()
				w.WriteHeader(202)
				io.WriteString(w, assuranceAsync)
			case r.URL.Path == "/1.0/operations/check-op":
				io.WriteString(w, assuranceDone)
			default:
				io.WriteString(w, assuranceOK)
			}
		})
		ctx := context.Background()
		// Register 3 separate ssh_unix hosts with distinct endpoints and dedicated HostSSHExecutor stubs.
		baseConn, _, err := c.s.collector.GetConnector(ctx, "target")
		if err != nil {
			t.Fatalf("get base connector: %v", err)
		}
		for idx, name := range []string{"node1", "node2", "node3"} {
			ep := fmt.Sprintf("https://10.99.0.%d:8443", idx+1)
			hid := "ssh-" + name
			_, _ = c.s.collector.CreateHost(ctx, incus.HostRecord{
				ID: hid, Name: name, TransportType: incus.TransportSSHUnix, Endpoint: ep, Enabled: true,
			}, incus.HostCredentials{})
			n := name
			c.s.collector.RegisterConnector(hid, &vlcmSSHStubConnector{
				Connector:  baseConn,
				serverName: n,
				onExec: func(cmd string) (string, string, error) {
					mu.Lock()
					sshHits[n]++
					trace = append(trace, "ssh:"+n)
					mu.Unlock()
					return "upgraded " + n, "", nil
				},
			})
			c.s.collector.PollHost(ctx, hid)
		}
		c.s.collector.PollHost(ctx, "target")

		startResp := c.call(t, "POST", "ops/lifecycle/runs", map[string]any{
			"cluster_host_id": "target", "strategy": "package_upgrade", "members": []string{"node1", "node2", "node3"},
		})
		if startResp.Code != http.StatusAccepted {
			t.Fatalf("expected 202 Accepted for 3-node package_upgrade, got %d: %s", startResp.Code, startResp.Body.String())
		}

		// Wait for async 3-node rolling wave to complete
		deadline := time.Now().Add(5 * time.Second)
		completed := false
		for time.Now().Before(deadline) {
			lr := c.call(t, "GET", "ops/lifecycle/runs", nil)
			var list struct {
				Runs []clusterUpgradeRun `json:"runs"`
			}
			_ = json.Unmarshal(lr.Body.Bytes(), &list)
			if len(list.Runs) > 0 && list.Runs[0].Status == "completed" {
				completed = true
				break
			}
			if len(list.Runs) > 0 && list.Runs[0].Status == "failed" {
				t.Fatalf("3-node package_upgrade failed unexpectedly: %+v", list.Runs[0].Logs)
			}
			time.Sleep(40 * time.Millisecond)
		}
		if !completed {
			t.Fatalf("timed out waiting for 3-node package_upgrade to complete")
		}

		mu.Lock()
		defer mu.Unlock()
		for _, n := range []string{"node1", "node2", "node3"} {
			if sshHits[n] != 1 {
				t.Fatalf("expected exactly 1 SSH upgrade execution on %s, got hits=%v trace=%v", n, sshHits, trace)
			}
		}
		wantTrace := []string{
			"evacuate:node1", "ssh:node1", "restore:node1",
			"evacuate:node2", "ssh:node2", "restore:node2",
			"evacuate:node3", "ssh:node3", "restore:node3",
		}
		if strings.Join(trace, ",") != strings.Join(wantTrace, ",") {
			t.Fatalf("unexpected 3-node rolling SSH order:\n got: %v\nwant: %v", trace, wantTrace)
		}
	})
}

type vlcmSSHStubConnector struct {
	incus.Connector
	serverName string
	onExec     func(cmd string) (string, string, error)
}

func (s *vlcmSSHStubConnector) GetServerInfo(ctx context.Context) (*incus.ServerInfo, error) {
	info := &incus.ServerInfo{}
	info.Environment.ServerName = s.serverName
	info.Environment.ServerClustered = true
	return info, nil
}

func (s *vlcmSSHStubConnector) ExecHostSSH(ctx context.Context, cmd string) (string, string, error) {
	return s.onExec(cmd)
}
