package incus

import "testing"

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
