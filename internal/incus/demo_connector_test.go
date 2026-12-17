package incus

import (
	"context"
	"strings"
	"testing"
)

func TestDemoConnectorCreateInstanceAndGetMetricsRaw(t *testing.T) {
	dc := NewDemoConnector("incus01.example.com", false)
	ctx := context.Background()

	if err := dc.CreateProject(ctx, "tenant-acme", "Acme isolated project", map[string]string{"features.images": "true"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if _, err := dc.CreateInstance(ctx, InstanceCreateSpec{
		Project:     "tenant-acme",
		Name:        "web-01",
		Type:        "container",
		CPULimit:    "2",
		MemoryLimit: "2048MiB",
		RootSize:    "20GiB",
		StartNow:    true,
	}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}

	raw, err := dc.GetMetricsRaw(ctx)
	if err != nil {
		t.Fatalf("GetMetricsRaw: %v", err)
	}
	if !strings.Contains(raw, `name="web-01",project="tenant-acme"`) {
		t.Fatalf("expected metrics for newly created web-01 in tenant-acme, got:\n%s", raw)
	}
}
