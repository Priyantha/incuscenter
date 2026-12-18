package collector

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
	"incuscenter/internal/incus"
)

func TestCollectorPollsMetricsAcrossAllOnlineClusterMembers(t *testing.T) {
	var tick atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0":
			io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1","server_clustered":true}}}`)
		case "/1.0/cluster/members":
			io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"node1","url":"https://10.0.0.1:8443","status":"Online"},{"server_name":"node2","url":"https://10.0.0.2:8443","status":"Online"}]}`)
		case "/1.0/projects":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"default"}]}`)
		case "/1.0/instances":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-n1","type":"virtual-machine","status":"Running","project":"default","location":"node1"},{"name":"vm-n2","type":"virtual-machine","status":"Running","project":"default","location":"node2"}]}`)
		case "/1.0/resources":
			io.WriteString(w, `{"type":"sync","metadata":{"cpu":{"total":4},"memory":{"used":1073741824,"total":4294967296}}}`)
		case "/1.0/metrics":
			n := tick.Load()
			target := r.URL.Query().Get("target")
			io.WriteString(w, `node_systemd_unit_state{name="systemd-udevd.service",state="active"} 1`+"\n")
			if target == "node1" || target == "" {
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-n1\",project=\"default\",type=\"virtual-machine\"} %d\n", 100+n*500)
			}
			if target == "node2" {
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-n2\",project=\"default\",type=\"virtual-machine\"} %d\n", 200+n*800)
			}
		default:
			io.WriteString(w, `{"type":"sync","metadata":[]}`)
		}
	}))
	defer srv.Close()

	sum := sha256.Sum256(srv.Certificate().Raw)
	fp := hex.EncodeToString(sum[:])

	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "col.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	vault, err := crypto.NewVault([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(sqlDB, vault, 15*time.Second, 24*time.Hour)
	ctx := context.Background()
	_, err = mgr.CreateHost(ctx, incus.HostRecord{
		ID: "cl1", Name: "node1", TransportType: incus.TransportMTLS,
		Endpoint: srv.URL, TLSCertFingerprint: fp, Enabled: true,
	}, incus.HostCredentials{})
	if err != nil {
		t.Fatal(err)
	}

	tick.Store(1)
	mgr.PollHost(ctx, "cl1")
	time.Sleep(1100 * time.Millisecond)
	tick.Store(2)
	mgr.PollHost(ctx, "cl1")

	rows, err := sqlDB.QueryContext(ctx, `SELECT instance_name, COALESCE(MAX(disk_write_iops), 0) FROM metric_samples_instance GROUP BY instance_name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]float64{}
	for rows.Next() {
		var name string
		var iops float64
		if err := rows.Scan(&name, &iops); err != nil {
			t.Fatal(err)
		}
		got[name] = iops
	}
	if _, bad := got["systemd-udevd.service"]; bad {
		t.Fatalf("non-Incus systemd unit leaked into metric_samples_instance: %+v", got)
	}
	if got["vm-n1"] <= 0 || got["vm-n2"] <= 0 {
		t.Fatalf("expected positive write IOPS for both node1 (vm-n1) and node2 (vm-n2), got %+v", got)
	}
}

func TestCollectorKeepsFailedMemberMetricsOutOfTheSample(t *testing.T) {
	var tick atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/1.0/metrics" && r.URL.Query().Get("target") == "node2" {
			http.Error(w, "member down", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/1.0":
			io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1","server_clustered":true}}}`)
		case "/1.0/cluster/members":
			io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"node1","url":"https://10.0.0.1:8443","status":"Online"},{"server_name":"node2","url":"https://10.0.0.2:8443","status":"Online"}]}`)
		case "/1.0/projects":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"default"}]}`)
		case "/1.0/instances":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-n1","type":"virtual-machine","status":"Running","project":"default","location":"node1"},{"name":"vm-n2","type":"virtual-machine","status":"Running","project":"default","location":"node2","expanded_devices":{"root":{"pool":"local","type":"disk"}}}]}`)
		case "/1.0/metrics":
			fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-n1\",project=\"default\",type=\"virtual-machine\"} %d\n", 100+tick.Load()*500)
		default:
			io.WriteString(w, `{"type":"sync","metadata":[]}`)
		}
	}))
	defer srv.Close()

	sum := sha256.Sum256(srv.Certificate().Raw)
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "col-fail.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	vault, err := crypto.NewVault([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(sqlDB, vault, 15*time.Second, 24*time.Hour)
	ctx := context.Background()
	_, err = mgr.CreateHost(ctx, incus.HostRecord{
		ID: "cl1", Name: "node1", TransportType: incus.TransportMTLS,
		Endpoint: srv.URL, TLSCertFingerprint: hex.EncodeToString(sum[:]), Enabled: true,
	}, incus.HostCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	tick.Store(1)
	mgr.PollHost(ctx, "cl1")
	time.Sleep(1100 * time.Millisecond)
	tick.Store(2)
	mgr.PollHost(ctx, "cl1")
	snap, err := mgr.GetHostSnapshot(ctx, "cl1")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.MetricsFailedMembers) != 1 || snap.MetricsFailedMembers[0] != "node2" {
		t.Fatalf("failed members: %v", snap.MetricsFailedMembers)
	}
	var failedRates, goodRates int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM metric_samples_instance WHERE instance_name='vm-n2' AND disk_write_iops IS NOT NULL`).Scan(&failedRates); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM metric_samples_instance WHERE instance_name='vm-n1' AND disk_write_iops > 0`).Scan(&goodRates); err != nil {
		t.Fatal(err)
	}
	if failedRates != 0 || goodRates == 0 {
		t.Fatalf("failed member rates=%d, healthy member rates=%d", failedRates, goodRates)
	}
}

func TestCollectorDoesNotAddCountersFromTheOtherMember(t *testing.T) {
	var tick atomic.Int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1.0":
			io.WriteString(w, `{"type":"sync","metadata":{"environment":{"server_name":"node1","server_clustered":true}}}`)
		case "/1.0/cluster/members":
			io.WriteString(w, `{"type":"sync","metadata":[{"server_name":"node1","url":"https://10.0.0.1:8443","status":"Online"},{"server_name":"node2","url":"https://10.0.0.2:8443","status":"Online"}]}`)
		case "/1.0/projects":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"default"}]}`)
		case "/1.0/instances":
			io.WriteString(w, `{"type":"sync","metadata":[{"name":"vm-hot","type":"virtual-machine","status":"Running","project":"default","location":"node1"},{"name":"vm-loose","type":"virtual-machine","status":"Running","project":"default"}]}`)
		case "/1.0/metrics":
			n := tick.Load()
			target := r.URL.Query().Get("target")
			if target == "node1" {
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-hot\",project=\"default\",type=\"virtual-machine\"} %d\n", 100+n*500)
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-loose\",project=\"default\",type=\"virtual-machine\"} %d\n", 10+n*10)
			}
			if target == "node2" {
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-hot\",project=\"default\",type=\"virtual-machine\"} %d\n", 1000+n*8000)
				fmt.Fprintf(w, "incus_disk_writes_completed_total{device=\"sda\",name=\"vm-loose\",project=\"default\",type=\"virtual-machine\"} %d\n", 10+n*10)
			}
		default:
			io.WriteString(w, `{"type":"sync","metadata":[]}`)
		}
	}))
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "col-owner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	vault, err := crypto.NewVault([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(sqlDB, vault, 15*time.Second, 24*time.Hour)
	ctx := context.Background()
	_, err = mgr.CreateHost(ctx, incus.HostRecord{
		ID: "cl1", Name: "node1", TransportType: incus.TransportMTLS,
		Endpoint: srv.URL, TLSCertFingerprint: hex.EncodeToString(sum[:]), Enabled: true,
	}, incus.HostCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	tick.Store(1)
	mgr.PollHost(ctx, "cl1")
	time.Sleep(1100 * time.Millisecond)
	tick.Store(2)
	mgr.PollHost(ctx, "cl1")
	var hot, loose sql.NullFloat64
	if err := sqlDB.QueryRowContext(ctx, `SELECT MAX(disk_write_iops) FROM metric_samples_instance WHERE instance_name='vm-hot'`).Scan(&hot); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT MAX(disk_write_iops) FROM metric_samples_instance WHERE instance_name='vm-loose'`).Scan(&loose); err != nil {
		t.Fatal(err)
	}
	if !hot.Valid || hot.Float64 <= 0 || hot.Float64 > 1000 {
		t.Fatalf("owner series was summed or dropped: %v", hot)
	}
	if loose.Valid {
		t.Fatalf("workload seen on two members without a location was recorded: %v", loose)
	}
}
