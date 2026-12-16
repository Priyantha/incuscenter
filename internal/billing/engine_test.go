package billing

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/collector"
	"incuscenter/internal/db"
	"incuscenter/internal/incus"
)

func TestHourlyMeteringIdempotencyAndInvoiceGeneration(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "billing_test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()

	eng := NewEngine(sqlDB)
	ctx := context.Background()

	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO hosts (id, name, transport_type, endpoint, status) VALUES ('h1', 'incus01', 'demo', 'demo://1', 'online')`)
	resT, _ := sqlDB.ExecContext(ctx, `INSERT INTO tenants (slug, name, status) VALUES ('acme', 'Acme Cloud', 'active')`)
	tid, _ := resT.LastInsertId()
	_, _ = sqlDB.ExecContext(ctx, `INSERT INTO tenant_projects (id, tenant_id, host_id, incus_project) VALUES ('tp-1', ?, 'h1', 'proj-acme')`, tid)

	snaps := []collector.HostSnapshot{
		{
			Host: incus.HostRecord{ID: "h1", Name: "incus01"},
			Instances: []incus.Instance{
				{
					Name:         "web-01",
					Project:      "proj-acme",
					WorkloadKind: "vm",
					Status:       "Running",
					ExpandedConfig: map[string]string{
						"limits.cpu":    "4",
						"limits.memory": "8GiB",
					},
					ExpandedDevices: map[string]map[string]string{
						"root": {"type": "disk", "size": "100GiB"},
					},
				},
				{
					Name:         "idle-ct",
					Project:      "proj-acme",
					WorkloadKind: "container",
					Status:       "Stopped",
					ExpandedConfig: map[string]string{
						"limits.cpu":    "2",
						"limits.memory": "4GiB",
					},
					ExpandedDevices: map[string]map[string]string{
						"root": {"type": "disk", "size": "73GiB"},
					},
				},
			},
		},
	}

	h1 := time.Date(2026, 12, 16, 10, 15, 0, 0, time.UTC)
	h2 := time.Date(2026, 12, 16, 11, 20, 0, 0, time.UTC)

	n1, err := eng.RecordHourlySample(ctx, snaps, h1)
	if err != nil || n1 != 2 {
		t.Fatalf("first hour sample: got %d err=%v, want 2", n1, err)
	}
	// Idempotency: recording same hour twice inserts 0 duplicate rows.
	nDup, err := eng.RecordHourlySample(ctx, snaps, h1.Add(20*time.Minute))
	if err != nil || nDup != 0 {
		t.Fatalf("duplicate hour sample: got %d err=%v, want 0", nDup, err)
	}
	// Second hour inserts 2 more rows.
	n2, err := eng.RecordHourlySample(ctx, snaps, h2)
	if err != nil || n2 != 2 {
		t.Fatalf("second hour sample: got %d err=%v, want 2", n2, err)
	}

	usage, totalCents, err := eng.QueryUsage(ctx, tid, "2026-12-01", "2027-01-01", 100)
	if err != nil || len(usage) != 4 || totalCents <= 0 {
		t.Fatalf("QueryUsage: len=%d total=%.2f err=%v", len(usage), totalCents, err)
	}

	inv, err := eng.GenerateInvoice(ctx, tid, "2026-12-01", "2027-01-01", 21.0, "Monthly invoice")
	if err != nil {
		t.Fatalf("GenerateInvoice: %v", err)
	}
	if len(inv.Lines) != 2 || inv.TotalCents <= inv.SubtotalCents {
		t.Fatalf("unexpected invoice totals/lines: %+v", inv)
	}
	htmlOut := RenderInvoiceHTML(inv, "First-Place Cloud")
	if len(htmlOut) < 200 {
		t.Fatalf("expected rendered HTML invoice")
	}
}
