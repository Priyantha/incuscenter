package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestV080ParityGates(t *testing.T) {
	if got := snapshotNamesToDelete([]string{"sched-b", "sched-a", "sched-c"}, 2); len(got) != 1 || got[0] != "sched-a" {
		t.Fatalf("prune oldest, got %#v", got)
	}
	if snapshotNamesToDelete([]string{"a"}, 3) != nil {
		t.Fatal("retain larger than set must keep everything")
	}
	ok, reason, _, _ := planComputeRebalance([]computeHostLoad{{Name: "a", MemKnown: false, MemPct: 90}, {Name: "b", MemKnown: true, MemPct: 10}})
	if ok || !strings.Contains(reason, "incomplete") {
		t.Fatalf("missing telemetry must refuse, got %v %s", ok, reason)
	}
	ok, _, from, to := planComputeRebalance([]computeHostLoad{{Name: "hot", MemKnown: true, MemPct: 80}, {Name: "cold", MemKnown: true, MemPct: 20}})
	if !ok || from != "hot" || to != "cold" {
		t.Fatalf("expected one move hot->cold, got %v %s %s", ok, from, to)
	}
	if storageIsShared("zfs") || storageIsShared("dir") || !storageIsShared("ceph") {
		t.Fatal("only ceph-class drivers are shared")
	}
	cmd, err := addonApplyCommand(k8sAddonCatalog["metallb"].ManifestURL, k8sAddonCatalog["metallb"].ManifestSHA256)
	if err != nil || !strings.Contains(cmd[2], "sha256sum -c") {
		t.Fatalf("addon apply must verify the digest before kubectl: %v %v", cmd, err)
	}
	if _, err := addonApplyCommand("https://example.invalid/a.yaml", ""); err == nil {
		t.Fatal("empty digest must be rejected")
	}

	ln := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ln.Close()

	c := paritySetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"metadata":{}}`))
	})

	if rr := c.call(t, "POST", "inventory/folders", map[string]string{"name": "lab"}); rr.Code != http.StatusCreated {
		t.Fatalf("folder: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "networks/dhcp-reservations", map[string]string{
		"host_id": "target", "network": "ovn-a", "mac": "10:66:6a:00:00:01", "ipv4": "10.31.0.10",
	}); rr.Code != http.StatusCreated {
		t.Fatalf("dhcp: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "networks/dhcp-reservations", map[string]string{
		"host_id": "target", "network": "ovn-a", "mac": "10:66:6a:00:00:02", "ipv4": "10.31.0.10",
	}); rr.Code != http.StatusConflict {
		t.Fatalf("dhcp overlap: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "ops/ha/restart-plan", map[string]any{
		"failed_host_id": "n1",
		"instances": []map[string]string{
			{"name": "local-vm", "driver": "zfs"},
			{"name": "shared-vm", "driver": "ceph"},
		},
	}); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "refused") || !strings.Contains(rr.Body.String(), "eligible") {
		t.Fatalf("ha plan: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "ops/compute-drs/tick", map[string]any{
		"hosts": []map[string]any{{"name": "a", "mem_known": false, "mem_pct": 90}, {"name": "b", "mem_known": true, "mem_pct": 5}},
	}); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"move":false`) {
		t.Fatalf("compute tick: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "ops/chargeback/quote", map[string]any{"vcpu": 2, "memory_mb": 2048, "disk_gb": 20, "hours": 10}); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "total_cents") {
		t.Fatalf("chargeback: %d %s", rr.Code, rr.Body.String())
	}

	if _, err := c.s.db.Exec(`INSERT INTO k8s_managed_clusters (id, name, host_id, distro, api_endpoint, status) VALUES ('k-talos', 'talos-1', 'target', 'talos', ?, 'bootstrapping')`, ln.URL); err != nil {
		t.Fatal(err)
	}
	if rr := c.call(t, "POST", "k8s/clusters/k-talos/bootstrap-ack", map[string]bool{"confirmed": false}); rr.Code != http.StatusBadRequest {
		t.Fatalf("ack without confirm: %d %s", rr.Code, rr.Body.String())
	}
	if rr := c.call(t, "POST", "k8s/clusters/k-talos/bootstrap-ack", map[string]bool{"confirmed": true}); rr.Code != http.StatusOK {
		t.Fatalf("ack: %d %s", rr.Code, rr.Body.String())
	}
	var status string
	if err := c.s.db.QueryRow(`SELECT status FROM k8s_managed_clusters WHERE id = 'k-talos'`).Scan(&status); err != nil || status != "ready" {
		t.Fatalf("status %q err %v", status, err)
	}
}
