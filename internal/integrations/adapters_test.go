package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQueryRedfish(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redfish/v1/Systems":
			_, _ = w.Write([]byte(`{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`))
		case "/redfish/v1/Systems/1":
			_, _ = w.Write([]byte(`{"Manufacturer":"Supermicro","Model":"AS-1115S","PowerState":"On","Status":{"Health":"OK"}}`))
		case "/redfish/v1/Chassis":
			_, _ = w.Write([]byte(`{"Members":[{"@odata.id":"/redfish/v1/Chassis/1"}]}`))
		case "/redfish/v1/Chassis/1/Thermal":
			_, _ = w.Write([]byte(`{"Temperatures":[{"Name":"CPU1","ReadingCelsius":47.5,"Status":{"Health":"OK"}}],"Fans":[{"Name":"FAN1","Reading":3200,"ReadingUnits":"RPM","Status":{"Health":"OK"}}]}`))
		case "/redfish/v1/Chassis/1/Power":
			_, _ = w.Write([]byte(`{"PowerControl":[{"PowerConsumedWatts":142}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := QueryRedfish(context.Background(), ClientConfig{EndpointURL: srv.URL, Username: "admin", Secret: "pass"})
	if err != nil {
		t.Fatalf("QueryRedfish failed: %v", err)
	}
	if res.Model != "AS-1115S" || res.PowerState != "On" || res.PowerConsumedWatts == nil || *res.PowerConsumedWatts != 142 {
		t.Fatalf("unexpected Redfish telemetry: %+v", res)
	}
	if len(res.Temperatures) != 1 || *res.Temperatures[0].Value != 47.5 {
		t.Fatalf("unexpected Redfish temps: %+v", res.Temperatures)
	}
}

func TestQueryKubernetes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"gitVersion":"v1.32.1"}`))
		case "/api/v1/nodes":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"k8s-cp-1"},"status":{"nodeInfo":{"kubeletVersion":"v1.32.1"},"capacity":{"cpu":"8","memory":"16Gi"},"conditions":[{"type":"Ready","status":"True"}]}}]}`))
		case "/api/v1/namespaces":
			_, _ = w.Write([]byte(`{"items":[{},{}]}`))
		case "/api/v1/pods":
			_, _ = w.Write([]byte(`{"items":[{"status":{"phase":"Running"}},{"status":{"phase":"Running"}},{"status":{"phase":"Pending"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := QueryKubernetes(context.Background(), ClientConfig{EndpointURL: srv.URL, Secret: "test-token"})
	if err != nil {
		t.Fatalf("QueryKubernetes failed: %v", err)
	}
	if res.GitVersion != "v1.32.1" || res.NodesReady != 1 || res.PodsRunning != 2 || res.PodsPending != 1 {
		t.Fatalf("unexpected K8s telemetry: %+v", res)
	}
}

func TestQueryTrueNASAndLINSTOR(t *testing.T) {
	tnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2.0/system/info":
			_, _ = w.Write([]byte(`{"hostname":"nas01","version":"TrueNAS-SCALE-24.10"}`))
		case "/api/v2.0/pool":
			_, _ = w.Write([]byte(`[{"name":"tank","status":"ONLINE","healthy":true,"size":1000000,"allocated":400000,"free":600000}]`))
		}
	}))
	defer tnSrv.Close()

	tn, err := QueryTrueNAS(context.Background(), ClientConfig{EndpointURL: tnSrv.URL, Secret: "api-key"})
	if err != nil || len(tn.Pools) != 1 || tn.Pools[0].Name != "tank" {
		t.Fatalf("unexpected TrueNAS result: %+v err=%v", tn, err)
	}

	linSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/controller/version":
			_, _ = w.Write([]byte(`{"version":"1.29.2"}`))
		case "/v1/view/storage-pools":
			_, _ = w.Write([]byte(`[{"storage_pool_name":"drbdpool","node_name":"node1","provider_kind":"ZFS_THIN","total_capacity":102400,"free_capacity":51200}]`))
		}
	}))
	defer linSrv.Close()

	lin, err := QueryLINSTOR(context.Background(), ClientConfig{EndpointURL: linSrv.URL})
	if err != nil || len(lin.Pools) != 1 || lin.Pools[0].TotalBytes != 102400*1024 {
		t.Fatalf("unexpected LINSTOR result: %+v err=%v", lin, err)
	}

	cephSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth":
			_, _ = w.Write([]byte(`{"token":"ceph-jwt-123"}`))
		case "/api/health/minimal":
			_, _ = w.Write([]byte(`{"health":{"status":"HEALTH_OK"}}`))
		case "/api/pool":
			_, _ = w.Write([]byte(`[{"pool_name":"rbd","type":"replicated","stats":{"bytes_used":{"latest":500},"max_avail":{"latest":1500}}}]`))
		}
	}))
	defer cephSrv.Close()

	ceph, err := QueryCeph(context.Background(), ClientConfig{EndpointURL: cephSrv.URL, Username: "admin", Secret: "pw"})
	if err != nil || len(ceph.Pools) != 1 || !ceph.Pools[0].Healthy {
		t.Fatalf("unexpected Ceph result: %+v err=%v", ceph, err)
	}
}
