package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"incuscenter/internal/auth"
)

func TestV070SDNVPCOpsAndK8sE2E(t *testing.T) {
	var mu sync.Mutex
	createdVMs := map[string]bool{}
	createdNetworks := map[string]string{}     // name -> type
	networkSecurityACLs := map[string]string{} // network -> security.acls
	deletedNetworks := []string{}
	createdPeers := []string{}
	deletedPeers := []string{}
	createdACLs := map[string]int{} // aclName -> ingress+egress rule count
	k3sYamlReady := false
	omitIPForInstance := ""
	failDeleteName := ""
	failExecName := ""
	execCalls := []string{}
	execCommands := map[string][]string{}

	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		mu.Lock()
		defer mu.Unlock()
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
			opID := strings.TrimPrefix(p, "/1.0/operations/")
			if strings.HasPrefix(opID, "op-exec-fail") {
				writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
					"id": opID, "status": "Success", "status_code": 200,
					"metadata": map[string]any{"return": 1},
				}})
				return
			}
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"id": opID, "status": "Success", "status_code": 200,
				"metadata": map[string]any{"return": 0},
			}})
		case r.Method == "POST" && strings.HasSuffix(p, "/peers"):
			netName := strings.TrimSuffix(strings.TrimPrefix(p, "/1.0/networks/"), "/peers")
			var body struct {
				Name          string `json:"name"`
				TargetNetwork string `json:"target_network"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdPeers = append(createdPeers, netName+"->"+body.TargetNetwork+":"+body.Name)
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "DELETE" && strings.Contains(p, "/peers/"):
			deletedPeers = append(deletedPeers, strings.TrimPrefix(p, "/1.0/networks/"))
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "POST" && p == "/1.0/network-acls":
			var body struct {
				Name    string           `json:"name"`
				Ingress []map[string]any `json:"ingress"`
				Egress  []map[string]any `json:"egress"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdACLs[body.Name] = len(body.Ingress) + len(body.Egress)
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "DELETE" && strings.HasPrefix(p, "/1.0/network-acls/"):
			aclName := strings.TrimPrefix(p, "/1.0/network-acls/")
			delete(createdACLs, aclName)
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "GET" && p == "/1.0/networks":
			list := make([]map[string]any, 0, len(networkSecurityACLs)+1)
			for nName, acls := range networkSecurityACLs {
				list = append(list, map[string]any{"name": nName, "type": "ovn", "config": map[string]string{"security.acls": acls}})
			}
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": list})
		case r.Method == "PATCH" && strings.HasPrefix(p, "/1.0/networks/"):
			netName := strings.TrimPrefix(p, "/1.0/networks/")
			var body struct {
				Config map[string]string `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if v, ok := body.Config["security.acls"]; ok {
				networkSecurityACLs[netName] = v
			}
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "POST" && p == "/1.0/networks":
			var body struct {
				Name string `json:"name"`
				Type string `json:"type"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdNetworks[body.Name] = body.Type
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "DELETE" && strings.HasPrefix(p, "/1.0/networks/"):
			name := strings.TrimPrefix(p, "/1.0/networks/")
			deletedNetworks = append(deletedNetworks, name)
			delete(createdNetworks, name)
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})
		case r.Method == "POST" && strings.HasSuffix(p, "/exec"):
			name := strings.TrimSuffix(strings.TrimPrefix(p, "/1.0/instances/"), "/exec")
			var body struct {
				Command []string `json:"command"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			execCalls = append(execCalls, name)
			execCommands[name] = body.Command
			if failExecName != "" && name == failExecName {
				writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-exec-fail", "metadata": map[string]any{"id": "op-exec-fail", "status": "Running"}})
				return
			}
			writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-exec-ok", "metadata": map[string]any{"id": "op-exec-ok", "status": "Running"}})
		case r.Method == "GET" && strings.HasSuffix(p, "/files"):
			if !k3sYamlReady || r.URL.Query().Get("path") != "/etc/rancher/k3s/k3s.yaml" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("X-Incus-type", "file")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("apiVersion: v1\nkind: Config\nclusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"))
		case r.Method == "GET" && strings.HasPrefix(p, "/1.0/instances/"):
			name := strings.TrimPrefix(p, "/1.0/instances/")
			addrs := []map[string]any{{"family": "inet", "address": "10.99.0.10", "scope": "global"}}
			if omitIPForInstance != "" && name == omitIPForInstance {
				addrs = []map[string]any{}
			}
			writeJSON(w, 200, map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"name": name, "type": "virtual-machine", "status": "Running",
				"state": map[string]any{"status": "Running", "network": map[string]any{
					"eth0": map[string]any{"addresses": addrs},
				}},
			}})
		case r.Method == "PUT" && strings.HasSuffix(p, "/state"):
			writeJSON(w, 202, map[string]any{"type": "async", "status_code": 100, "operation": "/1.0/operations/op-stop", "metadata": map[string]any{"id": "op-stop", "status": "Running"}})
		case r.Method == "DELETE" && strings.HasPrefix(p, "/1.0/instances/"):
			name := strings.TrimPrefix(p, "/1.0/instances/")
			if failDeleteName != "" && name == failDeleteName {
				writeJSON(w, 500, map[string]any{"type": "error", "error": "storage volume busy", "error_code": 500})
				return
			}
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

	t.Run("SDN_TenantVPC_Isolation_Peering_ACL_and_PolicyModelPathVerifier", func(t *testing.T) {
		if rr := callAs("POST", "sdn/vpcs", map[string]any{
			"name": "tenant-a", "host_id": hostID, "ipv4_cidr": "10.10.0.0/24",
		}, viewerCookie); rr.Code != http.StatusForbidden {
			t.Fatalf("expected viewer 403 on VPC create, got %d", rr.Code)
		}

		rrA := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-a", "host_id": hostID, "project": "tenant-a", "ipv4_cidr": "10.10.0.0/24",
		})
		if rrA.Code != http.StatusCreated {
			t.Fatalf("create VPC A failed (%d): %s", rrA.Code, rrA.Body.String())
		}
		var vpcA SDNVPC
		_ = json.Unmarshal(rrA.Body.Bytes(), &vpcA)

		if rrOverlap := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-overlap", "host_id": hostID, "ipv4_cidr": "10.10.0.128/25",
		}); rrOverlap.Code != http.StatusConflict {
			t.Fatalf("expected 409 on overlapping CIDR, got %d: %s", rrOverlap.Code, rrOverlap.Body.String())
		}

		rrB := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "tenant-b", "host_id": hostID, "project": "tenant-b", "ipv4_cidr": "10.20.0.0/24",
		})
		if rrB.Code != http.StatusCreated {
			t.Fatalf("create VPC B failed (%d): %s", rrB.Code, rrB.Body.String())
		}
		var vpcB SDNVPC
		_ = json.Unmarshal(rrB.Body.Bytes(), &vpcB)

		rrBlocked := callAs("POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 443,
		}, viewerCookie)
		var resBlocked SDNPathVerifyResult
		_ = json.Unmarshal(rrBlocked.Body.Bytes(), &resBlocked)
		if resBlocked.Allowed || resBlocked.Verdict != "drop" || resBlocked.EvaluationMode != "policy_model" {
			t.Fatalf("expected default-deny policy_model drop, got %+v", resBlocked)
		}

		if rrPeer := c.call(t, "POST", "sdn/vpcs/peerings", map[string]any{
			"source_vpc_id": vpcA.ID, "target_vpc_id": vpcB.ID,
			"direction": "bidirectional", "action": "allow", "allowed_cidrs": []string{"10.20.0.0/25"},
		}); rrPeer.Code != http.StatusCreated {
			t.Fatalf("create peering failed (%d): %s", rrPeer.Code, rrPeer.Body.String())
		}

		c.call(t, "POST", "sdn/vpcs/"+vpcB.ID+"/acls", map[string]any{
			"name": "block-pg", "direction": "ingress", "priority": 50, "action": "drop",
			"protocol": "tcp", "source_cidr": "10.10.0.0/24", "destination_cidr": "10.20.0.0/24", "port_range": "5432",
		})
		c.call(t, "POST", "sdn/vpcs/"+vpcB.ID+"/acls", map[string]any{
			"name": "allow-https", "direction": "ingress", "priority": 100, "action": "allow",
			"protocol": "tcp", "source_cidr": "10.10.0.0/24", "destination_cidr": "10.20.0.0/24", "port_range": "443",
		})

		var resAllow, resPG, resOut SDNPathVerifyResult
		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 443,
		}).Body.Bytes(), &resAllow)
		if !resAllow.Allowed || resAllow.EvaluationMode != "policy_model" {
			t.Fatalf("expected 10.20.0.10:443 allowed (policy_model), got %+v", resAllow)
		}

		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.10", "protocol": "tcp", "port": 5432,
		}).Body.Bytes(), &resPG)
		if resPG.Allowed || !strings.Contains(resPG.Reason, "block-pg") {
			t.Fatalf("expected port 5432 dropped by block-pg, got %+v", resPG)
		}

		_ = json.Unmarshal(c.call(t, "POST", "sdn/vpcs/verify-path", map[string]any{
			"source_vpc_id": vpcA.ID, "destination_vpc_id": vpcB.ID,
			"source_ip": "10.10.0.5", "destination_ip": "10.20.0.200", "protocol": "tcp", "port": 443,
		}).Body.Bytes(), &resOut)
		if resOut.Allowed {
			t.Fatalf("expected 10.20.0.200 outside allowed_cidrs dropped, got %+v", resOut)
		}

		// Verify provision_ovn passes (name=ovn_network, type="ovn") and delete_ovn=true deletes the same name.
		rrOVN := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "ovn-live", "host_id": hostID, "project": "tenant-ovn", "ovn_network": "ovn-tenant-1",
			"ipv4_cidr": "10.30.0.0/24", "provision_ovn": true,
		})
		if rrOVN.Code != http.StatusCreated {
			t.Fatalf("create OVN VPC failed (%d): %s", rrOVN.Code, rrOVN.Body.String())
		}
		var vpcOVN SDNVPC
		_ = json.Unmarshal(rrOVN.Body.Bytes(), &vpcOVN)
		mu.Lock()
		gotType := createdNetworks["ovn-tenant-1"]
		mu.Unlock()
		if gotType != "ovn" {
			t.Fatalf("expected CreateNetwork(ovn-tenant-1, type=ovn), got map=%v", createdNetworks)
		}
		if rrDelOVN := c.call(t, "DELETE", "sdn/vpcs/"+vpcOVN.ID+"?delete_ovn=true", nil); rrDelOVN.Code != http.StatusOK {
			t.Fatalf("delete OVN VPC failed (%d): %s", rrDelOVN.Code, rrDelOVN.Body.String())
		}
		mu.Lock()
		delCount := len(deletedNetworks)
		delName := ""
		if delCount > 0 {
			delName = deletedNetworks[delCount-1]
		}
		mu.Unlock()
		if delName != "ovn-tenant-1" {
			t.Fatalf("expected DeleteNetwork(ovn-tenant-1), got %v", deletedNetworks)
		}

		// Sync VPC B microsegmentation ACLs to real Incus NetworkACL AND verify PATCH security.acls attachment!
		mu.Lock()
		networkSecurityACLs[vpcB.OVNNetwork] = "existing-base-acl"
		mu.Unlock()
		rrSyncACL := c.call(t, "POST", "sdn/vpcs/"+vpcB.ID+"/acls/sync-ovn", nil)
		if rrSyncACL.Code != http.StatusOK {
			t.Fatalf("sync ACL to OVN failed (%d): %s", rrSyncACL.Code, rrSyncACL.Body.String())
		}
		mu.Lock()
		gotIngress := createdACLs["ic-"+vpcB.ID]
		attachedACLs := networkSecurityACLs[vpcB.OVNNetwork]
		mu.Unlock()
		if gotIngress != 2 {
			t.Fatalf("expected 2 ingress rules synced to Incus NetworkACL ic-%s, got %d (%v)", vpcB.ID, gotIngress, createdACLs)
		}
		if !strings.Contains(attachedACLs, "existing-base-acl") || !strings.Contains(attachedACLs, "ic-"+vpcB.ID) {
			t.Fatalf("expected security.acls on %s to preserve existing-base-acl and attach ic-%s, got %q", vpcB.OVNNetwork, vpcB.ID, attachedACLs)
		}

		// Verify OVN peering sync with allowed_cidrs creates peers + scoping ACL attached to security.acls, and delete cleans up both!
		rrV3 := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "ovn-peer-a", "host_id": hostID, "ovn_network": "ovn-a", "ipv4_cidr": "10.31.0.0/24",
		})
		rrV4 := c.call(t, "POST", "sdn/vpcs", map[string]any{
			"name": "ovn-peer-b", "host_id": hostID, "ovn_network": "ovn-b", "ipv4_cidr": "10.32.0.0/24",
		})
		var v3, v4 SDNVPC
		_ = json.Unmarshal(rrV3.Body.Bytes(), &v3)
		_ = json.Unmarshal(rrV4.Body.Bytes(), &v4)
		rrSyncPeer := c.call(t, "POST", "sdn/vpcs/peerings", map[string]any{
			"source_vpc_id": v3.ID, "target_vpc_id": v4.ID, "direction": "bidirectional", "action": "allow",
			"allowed_cidrs": []string{"10.32.0.0/25"}, "sync_ovn": true,
		})
		if rrSyncPeer.Code != http.StatusCreated {
			t.Fatalf("sync OVN peering failed (%d): %s", rrSyncPeer.Code, rrSyncPeer.Body.String())
		}
		var syncedPeer SDNVPCPeering
		_ = json.Unmarshal(rrSyncPeer.Body.Bytes(), &syncedPeer)
		mu.Lock()
		pCount := len(createdPeers)
		peerACLRuleCount := createdACLs["ic-"+syncedPeer.ID]
		ovnAACLs := networkSecurityACLs["ovn-a"]
		mu.Unlock()
		if syncedPeer.Status != "ovn_synced" || pCount != 2 || peerACLRuleCount != 2 || !strings.Contains(ovnAACLs, "ic-"+syncedPeer.ID) {
			t.Fatalf("expected 2 OVN peers + 2-rule CIDR scoping ACL attached to ovn-a security.acls, got status=%s peers=%v aclRules=%d ovnAACLs=%q", syncedPeer.Status, createdPeers, peerACLRuleCount, ovnAACLs)
		}
		if rrDelPeer := c.call(t, "DELETE", "sdn/vpcs/peerings/"+syncedPeer.ID+"?sync_ovn=true", nil); rrDelPeer.Code != http.StatusOK {
			t.Fatalf("delete synced OVN peering failed (%d): %s", rrDelPeer.Code, rrDelPeer.Body.String())
		}
		mu.Lock()
		dpCount := len(deletedPeers)
		ovnAACLsAfter := networkSecurityACLs["ovn-a"]
		mu.Unlock()
		if dpCount != 2 || strings.Contains(ovnAACLsAfter, "ic-"+syncedPeer.ID) {
			t.Fatalf("expected both OVN peers deleted and peering ACL detached from ovn-a, got deleted=%v ovnAACLs=%q", deletedPeers, ovnAACLsAfter)
		}
	})

	t.Run("VCF_Operations_Rightsizing_NULL_Handling_WhatIf_and_LogCorrelation", func(t *testing.T) {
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
			// Grok regression: 6 rows with ALL NULL telemetry MUST yield insufficient_data, NEVER reclaim_review!
			_, _ = c.s.db.Exec(`INSERT INTO metric_samples_instance (host_id, project, instance_name, workload_kind, ts, cpu_pct, mem_used_bytes, mem_limit_bytes, disk_read_iops, disk_write_iops, net_rx_bps, net_tx_bps) VALUES (?, 'default', 'vm-all-null', 'vm', ?, NULL, NULL, ?, NULL, NULL, NULL, NULL)`,
				hostID, ts, 2048*mib)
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
			t.Fatalf("expected vm-oversized=downsize, got %+v", byName["vm-oversized"])
		}
		if byName["vm-idle"].Action != "reclaim_review" || !byName["vm-idle"].RequiresApproval {
			t.Fatalf("expected vm-idle=reclaim_review, got %+v", byName["vm-idle"])
		}
		if byName["vm-io-backup"].Action == "reclaim_review" {
			t.Fatalf("OP09 violated on vm-io-backup: %+v", byName["vm-io-backup"])
		}
		if byName["vm-all-null"].Action != "insufficient_data" || byName["vm-all-null"].SampleCount != 0 {
			t.Fatalf("Grok NULL regression failed: expected vm-all-null=insufficient_data (samples=0), got %+v", byName["vm-all-null"])
		}

		_, _ = c.s.db.Exec(`INSERT INTO metric_samples_host (host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes, storage_used_bytes, storage_total_bytes) VALUES (?, ?, 30, ?, ?, ?, ?)`,
			hostID, nowTS-86400*2, 16*gib, 64*gib, 200*gib, 1000*gib)
		_, _ = c.s.db.Exec(`INSERT INTO metric_samples_host (host_id, ts, cpu_pct, mem_used_bytes, mem_total_bytes, storage_used_bytes, storage_total_bytes) VALUES (?, ?, 40, ?, ?, ?, ?)`,
			hostID, nowTS, 20*gib, 64*gib, 220*gib, 1000*gib)

		rrWI := callAs("POST", "ops/whatif", WhatIfRequest{
			HostID: hostID, AddWorkloadsCount: 4, WorkloadVCPU: 2, WorkloadMemoryMB: 2048, WorkloadDiskGB: 50, ForecastDays: 7, WindowHours: 168,
		}, viewerCookie)
		var wiResp WhatIfResponse
		_ = json.Unmarshal(rrWI.Body.Bytes(), &wiResp)
		if !wiResp.Feasible || wiResp.DailyMemGrowthMB <= 0 || wiResp.DaysUntil90PctMemory == nil {
			t.Fatalf("unexpected what-if response: %+v", wiResp)
		}

		rrLog := callAs("GET", "ops/logs/correlate?limit=20", nil, viewerCookie)
		var logResp struct {
			Count int `json:"count"`
		}
		_ = json.Unmarshal(rrLog.Body.Bytes(), &logResp)
		if logResp.Count == 0 {
			t.Fatalf("expected correlated log entries, got 0")
		}
	})

	t.Run("Managed_Kubernetes_RealExecUpgrade_RealKubeconfig_and_FailClosedScaleDown", func(t *testing.T) {
		// Reject fake talos distro.
		if rrTalos := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "talos-bad", "host_id": hostID, "distro": "talos",
		}); rrTalos.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for unsupported talos distro, got %d", rrTalos.Code)
		}

		// Reject even control_plane_count and shell injection in k8s_version.
		if rrBad := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "bad-quorum", "host_id": hostID, "control_plane_count": 2,
		}); rrBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for even control_plane_count, got %d", rrBad.Code)
		}
		if rrInj := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "bad-ver", "host_id": hostID, "k8s_version": "v1.31.4;id",
		}); rrInj.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid k8s_version, got %d", rrInj.Code)
		}

		// Create cluster -> MUST be 'bootstrapping' (NOT 'ready') until k3s finishes cloud-init.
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
		if cluster.Status != "bootstrapping" || len(cluster.Nodes) != 3 {
			t.Fatalf("expected bootstrapping cluster with 3 nodes, got status=%s nodes=%d", cluster.Status, len(cluster.Nodes))
		}

		// Kubeconfig before /etc/rancher/k3s/k3s.yaml exists -> MUST return 409 (never fabricate with join token!).
		if rrKCEarly := c.call(t, "GET", "k8s/clusters/"+cluster.ID+"/kubeconfig", nil); rrKCEarly.Code != http.StatusConflict {
			t.Fatalf("expected 409 before k3s.yaml exists, got %d: %s", rrKCEarly.Code, rrKCEarly.Body.String())
		}

		// Viewer still gets 403 even once k3s.yaml exists.
		mu.Lock()
		k3sYamlReady = true
		mu.Unlock()
		if rrKCViewer := callAs("GET", "k8s/clusters/"+cluster.ID+"/kubeconfig", nil, viewerCookie); rrKCViewer.Code != http.StatusForbidden {
			t.Fatalf("expected viewer 403 on kubeconfig, got %d", rrKCViewer.Code)
		}
		rrKC := c.call(t, "GET", "k8s/clusters/"+cluster.ID+"/kubeconfig", nil)
		if rrKC.Code != http.StatusOK || !strings.Contains(rrKC.Body.String(), "https://10.99.0.10:6443") || strings.Contains(rrKC.Body.String(), "k3s-") {
			t.Fatalf("expected real rewritten k3s.yaml without join token, got %d: %s", rrKC.Code, rrKC.Body.String())
		}

		// Scale down with failing DeleteInstance -> MUST NOT decrement worker_count!
		mu.Lock()
		failDeleteName = "prod-k8s-w-2"
		mu.Unlock()
		rrFailScale := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/scale", map[string]any{"worker_count": 1})
		if rrFailScale.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 when worker delete fails, got %d: %s", rrFailScale.Code, rrFailScale.Body.String())
		}
		var failScaleResp struct {
			WorkerCount int    `json:"worker_count"`
			Status      string `json:"status"`
		}
		_ = json.Unmarshal(rrFailScale.Body.Bytes(), &failScaleResp)
		if failScaleResp.WorkerCount != 2 || failScaleResp.Status != "degraded" {
			t.Fatalf("expected worker_count preserved at 2 and status=degraded, got %+v", failScaleResp)
		}

		// Clear delete failure and scale down cleanly 2 -> 1.
		mu.Lock()
		failDeleteName = ""
		mu.Unlock()
		rrScaleDown := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/scale", map[string]any{"worker_count": 1})
		if rrScaleDown.Code != http.StatusOK {
			t.Fatalf("scale down failed (%d): %s", rrScaleDown.Code, rrScaleDown.Body.String())
		}

		// Rolling upgrade MUST actually call /exec on VMs (CP first, then worker) and abort on failure!
		mu.Lock()
		execCalls = nil
		failExecName = "prod-k8s-w-1"
		mu.Unlock()
		rrFailUpg := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/upgrade", map[string]any{"target_version": "v1.32.1+k3s1"})
		if rrFailUpg.Code != http.StatusBadGateway {
			t.Fatalf("expected 502 when in-guest k3s upgrade fails on worker, got %d: %s", rrFailUpg.Code, rrFailUpg.Body.String())
		}
		mu.Lock()
		if len(execCalls) != 2 || execCalls[0] != "prod-k8s-cp-1" || execCalls[1] != "prod-k8s-w-1" {
			t.Fatalf("expected real in-guest /exec calls [cp-1, w-1], got %v", execCalls)
		}
		execCalls = nil
		failExecName = ""
		mu.Unlock()

		// Retry upgrade -> succeeds on both nodes via real /exec with full bootstrap flags!
		rrUpg := c.call(t, "POST", "k8s/clusters/"+cluster.ID+"/upgrade", map[string]any{"target_version": "v1.32.1+k3s1"})
		if rrUpg.Code != http.StatusOK {
			t.Fatalf("upgrade failed (%d): %s", rrUpg.Code, rrUpg.Body.String())
		}
		mu.Lock()
		cpCmd := strings.Join(execCommands["prod-k8s-cp-1"], " ")
		wCmd := strings.Join(execCommands["prod-k8s-w-1"], " ")
		if len(execCalls) != 2 || execCalls[0] != "prod-k8s-cp-1" {
			t.Fatalf("expected real in-guest /exec calls on upgrade, got %v", execCalls)
		}
		if !strings.Contains(cpCmd, "--cluster-init") || !strings.Contains(cpCmd, "K3S_TOKEN=") {
			t.Fatalf("expected primary CP upgrade to preserve --cluster-init and K3S_TOKEN, got: %s", cpCmd)
		}
		if !strings.Contains(wCmd, "K3S_URL=") || !strings.Contains(wCmd, "K3S_TOKEN=") || !strings.Contains(wCmd, "agent") {
			t.Fatalf("expected worker upgrade to preserve K3S_URL, K3S_TOKEN and agent, got: %s", wCmd)
		}
		mu.Unlock()

		// Delete cluster -> removes all managed VMs.
		if rrDel := c.call(t, "DELETE", "k8s/clusters/"+cluster.ID, nil); rrDel.Code != http.StatusOK {
			t.Fatalf("delete cluster failed (%d): %s", rrDel.Code, rrDel.Body.String())
		}

		// Grok regression: if primary CP never gets a global IPv4, DO NOT fall back to .incus and DO NOT create workers!
		origAttempts, origInterval := k8sIPPollAttempts, k8sIPPollInterval
		k8sIPPollAttempts = 2
		k8sIPPollInterval = 5 * time.Millisecond
		defer func() {
			k8sIPPollAttempts = origAttempts
			k8sIPPollInterval = origInterval
		}()
		mu.Lock()
		omitIPForInstance = "no-dhcp-cp-1"
		mu.Unlock()
		rrNoDHCP := c.call(t, "POST", "k8s/clusters", map[string]any{
			"name": "no-dhcp", "host_id": hostID, "distro": "k3s", "control_plane_count": 1, "worker_count": 2,
		})
		if rrNoDHCP.Code != http.StatusCreated {
			t.Fatalf("expected 201 degraded on DHCP timeout, got %d: %s", rrNoDHCP.Code, rrNoDHCP.Body.String())
		}
		var noDHCPCluster K8sManagedCluster
		_ = json.Unmarshal(rrNoDHCP.Body.Bytes(), &noDHCPCluster)
		if noDHCPCluster.Status != "degraded" || noDHCPCluster.APIEndpoint != "" || noDHCPCluster.WorkerCount != 0 || len(noDHCPCluster.Nodes) != 1 {
			t.Fatalf("expected degraded cluster with empty endpoint and 0 workers (no .incus fallback), got %+v", noDHCPCluster)
		}
		// Scaling up workers when api_endpoint is unknown must be rejected with 409 Conflict.
		if rrScaleNoIP := c.call(t, "POST", "k8s/clusters/"+noDHCPCluster.ID+"/scale", map[string]any{"worker_count": 1}); rrScaleNoIP.Code != http.StatusConflict {
			t.Fatalf("expected 409 when scaling up without CP IP, got %d: %s", rrScaleNoIP.Code, rrScaleNoIP.Body.String())
		}
	})
}
