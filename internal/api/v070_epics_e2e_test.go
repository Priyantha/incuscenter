package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"incuscenter/internal/auth"
)

func TestV070SDNVPCOpsAndK8sE2E(t *testing.T) {
	createdVMs := map[string]bool{}
	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case r.Method == "GET" && p == "/1.0/cluster/members":
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": []map[string]any{
				{"server_name": "node-1", "status": "Online"},
				{"server_name": "node-2", "status": "Online"},
			}})
		case r.Method == "POST" && p == "/1.0/instances":
			var body struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdVMs[body.Name] = true
			writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-k8s", "metadata": map[string]any{"id": "op-k8s", "status": "Running"}})
		case r.Method == "GET" && strings.HasPrefix(p, "/1.0/operations/"):
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{"id": "op-k8s", "status": "Success", "status_code": 200}})
		case r.Method == "GET" && strings.HasPrefix(p, "/1.0/instances/"):
			name := strings.TrimPrefix(p, "/1.0/instances/")
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"name": name, "type": "virtual-machine", "status": "Running",
				"state": map[string]any{"status": "Running", "network": map[string]any{
					"eth0": map[string]any{"addresses": []map[string]any{{"family": "inet", "address": "10.99.0.10", "scope": "global"}}},
				}},
			}})
		case r.Method == "PUT" && strings.HasSuffix(p, "/state"):
			writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-stop", "metadata": map[string]any{"id": "op-stop", "status": "Running"}})
		case r.Method == "DELETE" && strings.HasPrefix(p, "/1.0/instances/"):
			name := strings.TrimPrefix(p, "/1.0/instances/")
			delete(createdVMs, name)
			writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-del", "metadata": map[string]any{"id": "op-del", "status": "Running"}})
		default:
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		}
	})

	hostID := "target"
	_, err := c.s.authSvc.CreateUser(context.Background(), "v07viewer", "Viewer", "ViewerPass123!", auth.RoleViewer)
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	_, vToken, _, err := c.s.authSvc.Authenticate(context.Background(), "v07viewer", "ViewerPass123!", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("auth viewer: %v", err)
	}
	viewerCookie := &http.Cookie{Name: "incuscenter_session", Value: vToken}

	callAs := func(method, path string, body any, ck *http.Cookie) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, "/api/v1/"+strings.TrimPrefix(path, "/"), &buf)
		req.Header.Set("Content-Type", "application/json")
		if ck != nil {
			req.AddCookie(ck)
		}
		rr := httptest.NewRecorder()
		c.s.Handler().ServeHTTP(rr, req)
		return rr
	}

	t.Run("SDN_TenantVPC_Isolation_Peering_ACL_and_PathVerifier", func(t *testing.T) {
		// Viewer cannot create VPCs.
		if rr := callAs("POST", "sdn/vpcs", map[string]any{
			"name": "tenant-a", "host_id": hostID, "ipv4_cidr": "10.10.0.0/24",
		}, viewerCookie); rr.Code != http.StatusForbidden {
			t.Fatalf("expected viewer 403 on VPC create, got %d", rr.Code)
		}

		// Create Tenant A VPC
		rrA := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-a", "host_id": hostID, "project": "tenant-a", "ipv4_cidr": "10.10.0.0/24",
		})
		if rrA.Code != http.StatusCreated {
			t.Fatalf("create VPC A failed (%d): %s", rrA.Code, rrA.Body.String())
		}
		var vpcA SDNVPC
		_ = json.Unmarshal(rrA.Body.Bytes(), &vpcA)

		// Overlapping CIDR on same host must be rejected with 409 Conflict.
		if rrOverlap := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-overlap", "host_id": hostID, "ipv4_cidr": "10.10.0.128/25",
		}); rrOverlap.Code != http.StatusConflict {
			t.Fatalf("expected 409 on overlapping CIDR, got %d: %s", rrOverlap.Code, rrOverlap.Body.String())
		}

		// Create Tenant B VPC
		rrB := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-b", "host_id": hostID, "project": "tenant-b", "ipv4_cidr": "10.20.0.0/24",
		})
		if rrB.Code != http.StatusCreated {
			t.Fatalf("create VPC B failed (%d): %s", rrB.Code, rrB.Body.String())
		}
		var vpcB SDNVPC
		_ = json.Unmarshal(rrB.Body.Bytes(), &vpcB)

		// Unpeered cross-VPC traffic MUST be dropped by default-deny tenant isolation (SD02).
		rrBlocked := callAs("POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 443,
		}, viewerCookie)
		if rrBlocked.Code != http.StatusOK {
			t.Fatalf("verify-path failed: %d", rrBlocked.Code)
		}
		var resBlocked SDNPathVerifyResult
		_ = json.Unmarshal(rrBlocked.Body.Bytes(), &resBlocked)
		if resBlocked.Allowed || resBlocked.Verdict != "drop" {
			t.Fatalf("expected default-deny drop between unpeered VPCs, got %+v", resBlocked)
		}

		// Create explicit peering limited to 10.20.0.0/25.
		rrPeer := c.call(t, "POST", "sdn/vpcs/peerings", map[string]any{
			"source_vpc_id": vpcA.ID, "target_vpc_id": vpcB.ID,
			"direction": "bidirectional", "action": "allow", "allowed_cidrs": []string{"10.20.0.0/25"},
		})
		if rrPeer.Code != http.StatusCreated {
			t.Fatalf("create peering failed (%d): %s", rrPeer.Code, rrPeer.Body.String())
		}

		// Add microsegmentation ingress ACL on VPC B: drop TCP 5432 at priority 50, allow TCP 443 at priority 100.
		if rrACL := c.call(t, "POST", "sdn/vpcs/"+vpcB.ID+"/acls", map[string]any{
			"name": "block-pg", "direction": "ingress", "priority": 50, "action": "drop",
			"protocol": "tcp", "source_cidr": "10.10.0.0/24", "destination_cidr": "10.20.0.0/24", "port_range": "5432",
		}); rrACL.Code != http.StatusCreated {
			t.Fatalf("create ACL block-pg failed: %d %s", rrACL.Code, rrACL.Body.String())
		}
		if rrACL := c.call(t, "POST", "sdn/vpcs/"+vpcB.ID+"/acls", map[string]any{
			"name": "allow-https", "direction": "ingress", "priority": 100, "action": "allow",
			"protocol": "tcp", "source_cidr": "10.10.0.0/24", "destination_cidr": "10.20.0.0/24", "port_range": "443",
		}); rrACL.Code != http.StatusCreated {
			t.Fatalf("create ACL allow-https failed: %d %s", rrACL.Code, rrACL.Body.String())
		}

		// 10.20.0.10:443 -> ALLOWED
		var resAllow SDNPathVerifyResult
		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 443,
		}).Body.Bytes(), &resAllow)
		if !resAllow.Allowed {
			t.Fatalf("expected 10.20.0.10:443 to be allowed, got %+v", resAllow)
		}

		// 10.20.0.10:5432 -> DROPPED by ingress ACL
		var resPG SDNPathVerifyResult
		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 5432,
		}).Body.Bytes(), &resPG)
		if resPG.Allowed || !strings.Contains(resPG.Reason, "block-pg") {
			t.Fatalf("expected port 5432 dropped by block-pg, got %+v", resPG)
		}

		// 10.20.0.200:443 -> DROPPED because outside peering allowed_cidrs (10.20.0.0/25)
		var resOut SDNPathVerifyResult
		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.200", "protocol": "tcp", "port": 443,
		}).Body.Bytes(), &resOut)
		if resOut.Allowed {
			t.Fatalf("expected 10.20.0.200 outside allowed_cidrs to be dropped, got %+v", resOut)
		}
	})

	t.Run("VCF_Operations_Rightsizing_WhatIf_and_LogCorrelation", func(t *testing.T) {
		nowTS := time.Now().Unix()
		const mib = int64(1024 * 1024)
		const gib = int64(1024 * 1024 * 1024)

		for i := 0; i < 6; i++ {
			ts := nowTS - int64((6-i)*600)
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes, disk_read_iops, disk_write_iops, net_rx_bps, net_tx_bps) VALUES (?, 'default', 'vm-hot', 'vm', ?, 92.0, ?, ?, 120, 80, 50000, 40000)`,
				hostID, ts, 3800*mib, 4096*mib)
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes, disk_read_iops, disk_write_iops, net_rx_bps, net_tx_bps) VALUES (?, 'default', 'vm-oversized', 'vm', ?, 12.0, ?, ?, 20, 10, 8000, 4000)`,
				hostID, ts, 1024*mib, 8192*mib)
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes, disk_read_iops, disk_write_iops, net_rx_bps, net_tx_bps) VALUES (?, 'default', 'vm-idle', 'vm', ?, 0.2, ?, ?, 0.1, 0.1, 100, 50)`,
				hostID, ts, 200*mib, 2048*mib)
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes, disk_read_iops, disk_write_iops, net_rx_bps, net_tx_bps) VALUES (?, 'default', 'vm-io-backup', 'vm', ?, 1.0, ?, ?, 450, 200, 500000, 200000)`,
				hostID, ts, 1200*mib, 2048*mib)
		}
		for i := 0; i < 2; i++ {
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes) VALUES (?, 'default', 'vm-new', 'vm', ?, 1.0, ?, ?)`,
				hostID, nowTS-int64(i*60), 256*mib, 2048*mib)
		}

		rrRS := callAs("GET", "ops/rightsizing?window_hours=24&min_samples=5", nil, viewerCookie)
		if rrRS.Code != http.StatusOK {
			t.Fatalf("rightsizing failed (%d): %s", rrRS.Code, rrRS.Body.String())
		}
		var rsResp struct {
			Recommendations []RightsizingRecommendation `json:"recommendations"`
		}
		_ = json.Unmarshal(rrRS.Body.Bytes(), &rsResp)
		byName := map[string]RightsizingRecommendation{}
		for _, r := range rsResp.Recommendations {
			byName[r.InstanceName] = r
		}
		if byName["vm-hot"].Action != "upsize" {
			t.Fatalf("expected vm-hot=upsize, got %+v", byName["vm-hot"])
		}
		if byName["vm-oversized"].Action != "downsize" || byName["vm-oversized"].ReclaimableMemMB <= 0 {
			t.Fatalf("expected vm-oversized=downsize with reclaimable RAM, got %+v", byName["vm-oversized"])
		}
		if byName["vm-idle"].Action != "reclaim_review" || !byName["vm-idle"].RequiresApproval {
			t.Fatalf("expected vm-idle=reclaim_review requiring approval, got %+v", byName["vm-idle"])
		}
		if byName["vm-io-backup"].Action == "reclaim_review" {
			t.Fatalf("OP09 violated: low-CPU high-I/O VM must not be flagged reclaim_review: %+v", byName["vm-io-backup"])
		}
		if byName["vm-new"].Action != "insufficient_data" {
			t.Fatalf("expected vm-new=insufficient_data, got %+v", byName["vm-new"])
		}

		_, _ = c.s.db.Exec(`INSERT INTO metric_samples_host (host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes, storage_used_bytes, storage_total_bytes) VALUES (?, ?, 30, ?, ?, ?, ?)`,
			hostID, nowTS-86400*2, 16*gib, 64*gib, 200*gib, 1000*gib)
		_, _ = c.s.db.Exec(`INSERT INTO metric_samples_host (host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes, storage_used_bytes, storage_total_bytes) VALUES (?, ?, 40, ?, ?, ?, ?)`,
			hostID, nowTS, 20*gib, 64*gib, 220*gib, 1000*gib)

		rrWI := callAs("POST", "ops/whatif", WhatIfRequest{
			HostID:            hostID,
			AddWorkloadsCount: 4,
			WorkloadVCPU:      2,
			WorkloadMemoryMB:  2048,
			WorkloadDiskGB:    50,
			ForecastDays:      7,
			WindowHours:       168,
		}, viewerCookie)
		if rrWI.Code != http.StatusOK {
			t.Fatalf("what-if failed (%d): %s", rrWI.Code, rrWI.Body.String())
		}
		var wiResp WhatIfResponse
		_ = json.Unmarshal(rrWI.Body.Bytes(), &wiResp)
		if !wiResp.Feasible || wiResp.DailyMemGrowthMB <= 0 || wiResp.DaysUntil90PctMemory == nil {
			t.Fatalf("unexpected what-if response: %+v", wiResp)
		}

		rrLog := callAs("GET", "ops/logs/correlate?limit=20", nil, viewerCookie)
		if rrLog.Code != http.StatusOK {
			t.Fatalf("correlate logs failed (%d): %s", rrLog.Code, rrLog.Body.String())
		}
		var logResp struct {
			Count   int                  `json:"count"`
			Entries []CorrelatedLogEntry `json:"entries"`
		}
		_ = json.Unmarshal(rrLog.Body.Bytes(), &logResp)
		if logResp.Count == 0 {
			t.Fatalf("expected correlated log entries, got 0")
		}
	})

	t.Run("Managed_Kubernetes_Lifecycle_Provision_Scale_Upgrade_RBAC_Delete", func(t *testing.T) {
		if rrBad := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "bad-quorum", "host_id": hostID, "control_plane_count": 2, "worker_count": 1,
		}); rrBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for even control_plane_count, got %d", rrBad.Code)
		}

		if rrInj := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "bad-ver", "host_id": hostID, "k8s_version": "v1.31.4;id",
		}); rrInj.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid k8s_version, got %d", rrInj.Code)
		}

		rrCreate := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "prod-k8s", "host_id": hostID, "project": "default",
			"distro": "k3s", "k8s_version": "v1.31.4+k3s1",
			"control_plane_count": 1, "worker_count": 2,
			"vm_cpu": 2, "vm_memory_mb": 2048, "vm_disk_gb": 20,
		})
		if rrCreate.Code != http.StatusCreated {
			t.Fatalf("create k8s cluster failed (%d): %s", rrCreate.Code, rrCreate.Body.String())
		}
		var cluster K8sManagedCluster
		_ = json.Unmarshal(rrCreate.Body.Bytes(), &cluster)
		if cluster.Status != "ready" || len(cluster.Nodes) != 3 {
			t.Fatalf("expected ready cluster with 3 nodes, got status=%s nodes=%d", cluster.Status, len(cluster.Nodes))
		}
		if len(createdVMs) != 3 {
			t.Fatalf("expected 3 Incus VMs created, got %d", len(createdVMs))
		}

		// List endpoint must never leak secrets.
		rrList := callAs("GET", "k8s/clusters", nil, viewerCookie)
		if rrList.Code != http.StatusOK || strings.Contains(rrList.Body.String(), "k3s-") {
			t.Fatalf("list clusters failed or leaked join token: %d", rrList.Code)
		}

		// Viewer must NOT be able to download kubeconfig (403); admin/operator gets 200.
		if rrKCViewer := callAs("GET", "k8s/clusters/"+cluster.ID+"/kubeconfig", nil, viewerCookie); rrKCViewer.Code != http.StatusForbidden {
			t.Fatalf("expected viewer 403 on kubeconfig, got %d", rrKCViewer.Code)
		}
		rrKC := c.call(t, "GET", "k8s/clusters/"+cluster.ID+"/kubeconfig", nil)
		if rrKC.Code != http.StatusOK || !strings.Contains(rrKC.Body.String(), "apiVersion: v1") {
			t.Fatalf("expected valid kubeconfig for operator/admin, got %d: %s", rrKC.Code, rrKC.Body.String())
		}

		// Scale workers 2 -> 3, then 3 -> 1.
		rrScaleUp := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/scale", map[string]any{"worker_count": 3})
		if rrScaleUp.Code != http.StatusOK {
			t.Fatalf("scale up failed (%d): %s", rrScaleUp.Code, rrScaleUp.Body.String())
		}
		var scaleUpResp struct {
			Nodes []K8sManagedNode `json:"nodes"`
		}
		_ = json.Unmarshal(rrScaleUp.Body.Bytes(), &scaleUpResp)
		if len(scaleUpResp.Nodes) != 4 || len(createdVMs) != 4 {
			t.Fatalf("expected 4 nodes & 4 VMs, got nodes=%d vms=%d", len(scaleUpResp.Nodes), len(createdVMs))
		}

		rrScaleDown := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/scale", map[string]any{"worker_count": 1})
		if rrScaleDown.Code != http.StatusOK {
			t.Fatalf("scale down failed (%d): %s", rrScaleDown.Code, rrScaleDown.Body.String())
		}
		var scaleDownResp struct {
			Nodes []K8sManagedNode `json:"nodes"`
		}
		_ = json.Unmarshal(rrScaleDown.Body.Bytes(), &scaleDownResp)
		if len(scaleDownResp.Nodes) != 2 || len(createdVMs) != 2 {
			t.Fatalf("expected 2 nodes & 2 VMs, got nodes=%d vms=%d", len(scaleDownResp.Nodes), len(createdVMs))
		}

		// Rolling upgrade v1.31.4+k3s1 -> v1.32.1+k3s1.
		rrUpg := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/upgrade", map[string]any{"target_version": "v1.32.1+k3s1"})
		if rrUpg.Code != http.StatusOK {
			t.Fatalf("upgrade failed (%d): %s", rrUpg.Code, rrUpg.Body.String())
		}
		var upgResp struct {
			K8sVersion    string   `json:"k8s_version"`
			UpgradedNodes []string `json:"upgraded_nodes"`
		}
		_ = json.Unmarshal(rrUpg.Body.Bytes(), &upgResp)
		if upgResp.K8sVersion != "v1.32.1+k3s1" || len(upgResp.UpgradedNodes) != 2 || !strings.Contains(upgResp.UpgradedNodes[0], "-cp-") {
			t.Fatalf("expected control-plane-first rolling upgrade, got %+v", upgResp)
		}

		// Delete cluster -> removes all managed VMs.
		if rrDel := c.call(t, "DELETE", "k8s/clusters/"+cluster.ID, nil); rrDel.Code != http.StatusOK {
			t.Fatalf("delete cluster failed (%d): %s", rrDel.Code, rrDel.Body.String())
		}
		if len(createdVMs) != 0 {
			t.Fatalf("expected 0 remaining VMs after cluster delete, got %d", len(createdVMs))
		}
	})
}
