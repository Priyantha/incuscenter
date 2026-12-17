package proxmox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
)

func TestInspectLXCTarGz(t *testing.T) {
	pctConf := `arch: amd64
cores: 4
features: nesting=1
hostname: web-prod-01
memory: 4096
net0: name=eth0,bridge=vmbr0,hwaddr=BC:24:11:AA:BB:CC,ip=dhcp
ostype: debian
rootfs: local-lvm:vm-101-disk-0,size=40G
unprivileged: 1
`
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: "./etc/vzdump/pct.conf",
		Mode: 0o644,
		Size: int64(len(pctConf)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(pctConf)); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()

	prev, err := InspectArchive("vzdump-lxc-101-2026_12_17.tar.gz", buf.Bytes())
	if err != nil {
		t.Fatalf("InspectArchive failed: %v", err)
	}
	if prev.WorkloadType != "container" {
		t.Fatalf("expected container, got %s", prev.WorkloadType)
	}
	if prev.SuggestedName != "web-prod-01" {
		t.Fatalf("expected web-prod-01, got %s", prev.SuggestedName)
	}
	if prev.VCPU != 4 || prev.MemoryMB != 4096 || prev.RootDiskGB != 40 {
		t.Fatalf("unexpected specs: vcpu=%d mem=%d disk=%d", prev.VCPU, prev.MemoryMB, prev.RootDiskGB)
	}
	if prev.IncusConfig["security.nesting"] != "true" {
		t.Fatalf("expected security.nesting=true")
	}
	if prev.SuggestedImage != "images:debian/13" {
		t.Fatalf("expected images:debian/13, got %s", prev.SuggestedImage)
	}
	if len(prev.Networks) != 1 || prev.Networks[0].Bridge != "vmbr0" {
		t.Fatalf("expected vmbr0 network, got %+v", prev.Networks)
	}
}

func TestInspectQemuConfWithWarnings(t *testing.T) {
	qemuConf := `name: db_master.internal
sockets: 2
cores: 4
memory: 16384
scsi0: local-zfs:vm-205-disk-0,size=120G
net0: virtio=DE:AD:BE:EF:00:01,bridge=vmbr1
hostpci0: 0000:01:00.0
`
	prev, err := InspectArchive("205.conf", []byte(qemuConf))
	if err != nil {
		t.Fatalf("InspectArchive failed: %v", err)
	}
	if prev.WorkloadType != "vm" {
		t.Fatalf("expected vm, got %s", prev.WorkloadType)
	}
	if prev.VCPU != 8 || prev.MemoryMB != 16384 || prev.RootDiskGB != 120 {
		t.Fatalf("unexpected specs: vcpu=%d mem=%d disk=%d", prev.VCPU, prev.MemoryMB, prev.RootDiskGB)
	}
	if prev.SuggestedName != "db-master-internal" {
		t.Fatalf("unexpected sanitized name: %s", prev.SuggestedName)
	}
	if len(prev.Warnings) < 3 {
		t.Fatalf("expected SeaBIOS + PCI + bridge warnings, got %v", prev.Warnings)
	}
}
