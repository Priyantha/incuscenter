package migrate

import (
	"testing"

	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

func TestBuildTargetSpecSanitizesVolatileAndMapsDevices(t *testing.T) {
	inst := &incus.Instance{
		Name:         "web-01",
		Type:         "container",
		Architecture: "x86_64",
		Profiles:     []string{"default", "custom-missing"},
		Config: map[string]string{
			"limits.cpu":             "4",
			"volatile.container.oci": "true",
			"volatile.eth0.hwaddr":   "00:16:3e:aa:bb:cc",
			"volatile.last_state.id": "123",
		},
		Devices: map[string]map[string]string{
			"root": {"type": "disk", "path": "/", "pool": "local"},
		},
		ExpandedDevices: map[string]map[string]string{
			"eth0": {"type": "nic", "name": "eth0", "network": "gptstage0"},
		},
	}

	dstSnap := &collector.HostSnapshot{
		Profiles: []incus.Profile{{Name: "default"}},
	}

	req := Request{
		TargetName:    "web-01-migrated",
		TargetPool:    "default",
		TargetNetwork: "incusbr0",
		Mode:          ModeWarm,
	}

	spec := buildTargetSpec(inst, dstSnap, req)

	if spec.Name != "web-01-migrated" {
		t.Fatalf("expected target name web-01-migrated, got %q", spec.Name)
	}
	if spec.Config["volatile.container.oci"] != "true" {
		t.Fatalf("expected volatile.container.oci to be preserved")
	}
	if _, exists := spec.Config["volatile.eth0.hwaddr"]; exists {
		t.Fatalf("expected volatile.eth0.hwaddr to be stripped")
	}
	if spec.Devices["root"]["pool"] != "default" {
		t.Fatalf("expected root pool to be mapped to default, got %q", spec.Devices["root"]["pool"])
	}
	if spec.Devices["eth0"]["network"] != "incusbr0" {
		t.Fatalf("expected eth0 network to be mapped to incusbr0, got %q", spec.Devices["eth0"]["network"])
	}
	if len(spec.Profiles) != 1 || spec.Profiles[0] != "default" {
		t.Fatalf("expected profiles to be filtered to [default], got %v", spec.Profiles)
	}
}
