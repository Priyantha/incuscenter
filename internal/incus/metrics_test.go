package incus

import "testing"

func TestParsePrometheusMetrics(t *testing.T) {
	sample := `
# HELP incus_cpu_seconds_total The total number of CPU time used in seconds.
# TYPE incus_cpu_seconds_total counter
incus_cpu_seconds_total{cpu="0",mode="user",name="app-web",project="default",type="container"} 120.5
incus_cpu_seconds_total{cpu="0",mode="system",name="app-web",project="default",type="container"} 30.5
incus_memory_MemTotal_bytes{name="app-web",project="default",type="container"} 25769803776
incus_memory_MemAvailable_bytes{name="app-web",project="default",type="container"} 19000000000
incus_disk_reads_completed_total{device="sda",name="app-web",project="default",type="container"} 500
incus_disk_writes_completed_total{device="sda",name="app-web",project="default",type="container"} 250
incus_network_receive_bytes_total{device="lo",name="app-web",project="default",type="container"} 999999
incus_network_receive_bytes_total{device="eth0",name="app-web",project="default",type="container"} 1048576
incus_cpu_seconds_total{cpu="0",mode="user",name="minimal-box",project="staging",type="container"} 5.0
`

	got := ParsePrometheusMetrics(sample)
	web := got["default/app-web"]
	if web == nil {
		t.Fatal("expected default/app-web snapshot")
	}
	if web.CPUSecondsTotal == nil || *web.CPUSecondsTotal != 151.0 {
		t.Fatalf("expected CPUSecondsTotal=151.0, got %v", web.CPUSecondsTotal)
	}
	if web.NetRxBytes == nil || *web.NetRxBytes != 1048576 {
		t.Fatalf("expected loopback excluded and NetRxBytes=1048576, got %v", web.NetRxBytes)
	}
	if web.DiskReadsTotal == nil || *web.DiskReadsTotal != 500 {
		t.Fatalf("expected DiskReadsTotal=500, got %v", web.DiskReadsTotal)
	}

	minimal := got["staging/minimal-box"]
	if minimal == nil {
		t.Fatal("expected staging/minimal-box snapshot")
	}
	if minimal.DiskReadsTotal != nil {
		t.Fatalf("expected missing DiskReadsTotal to be nil, got %v", *minimal.DiskReadsTotal)
	}
	if minimal.MemTotalBytes != nil {
		t.Fatalf("expected missing MemTotalBytes to be nil, got %v", *minimal.MemTotalBytes)
	}
}

func TestParsePrometheusMetricsIgnoresNonIncusSystemUnits(t *testing.T) {
	raw := `
# HELP node_systemd_unit_state Systemd unit
node_systemd_unit_state{name="systemd-udevd.service",state="active"} 1
node_os_info{name="IncusOS",version="202612151427"} 1
node_thermal_zone_temp{name="0"} 42
incus_disk_reads_completed_total{device="sda",name="drs-fast",project="default",type="virtual-machine"} 120
incus_disk_writes_completed_total{device="sda",name="drs-fast",project="default",type="virtual-machine"} 450
`
	got := ParsePrometheusMetrics(raw)
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 instance metric entry, got %d: %+v", len(got), got)
	}
	snap, ok := got["default/drs-fast"]
	if !ok {
		t.Fatalf("missing default/drs-fast in parsed metrics: %+v", got)
	}
	if snap.DiskReadsTotal == nil || *snap.DiskReadsTotal != 120 || snap.DiskWritesTotal == nil || *snap.DiskWritesTotal != 450 {
		t.Fatalf("unexpected disk counters: reads=%v writes=%v", snap.DiskReadsTotal, snap.DiskWritesTotal)
	}
}
