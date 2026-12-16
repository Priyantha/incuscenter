// Package billing implements hourly usage metering, live cost estimation,
// rate cards, and invoice generation for CSP / IaaS / PaaS / CaaS / VPS deployments.
package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
)

const HoursPerMonth = 730.0

type RateCard struct {
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	Currency              string    `json:"currency"`
	VCPUPerHourCents      float64   `json:"vcpu_per_hour_cents"`
	RAMGBPerHourCents     float64   `json:"ram_gb_per_hour_cents"`
	DiskGBPerMonthCents   float64   `json:"disk_gb_per_month_cents"`
	GPUPerHourCents       float64   `json:"gpu_per_hour_cents"`
	PublicIPPerMonthCents float64   `json:"public_ip_per_month_cents"`
	BackupGBPerMonthCents float64   `json:"backup_gb_per_month_cents"`
	ChargeStoppedCompute  bool      `json:"charge_stopped_compute"`
	IsDefault             bool      `json:"is_default"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type CostEstimate struct {
	Currency           string  `json:"currency"`
	HourlyCents        float64 `json:"hourly_cents"`
	MonthlyCents       float64 `json:"monthly_cents"`
	ComputeHourlyCents float64 `json:"compute_hourly_cents"`
	RAMHourlyCents     float64 `json:"ram_hourly_cents"`
	StorageHourlyCents float64 `json:"storage_hourly_cents"`
	GPUHourlyCents     float64 `json:"gpu_hourly_cents"`
	IPHourlyCents      float64 `json:"ip_hourly_cents"`
}

type UsageRecord struct {
	ID              int64     `json:"id"`
	PeriodHour      string    `json:"period_hour"`
	TenantID        int64     `json:"tenant_id"`
	HostID          string    `json:"host_id"`
	Project         string    `json:"project"`
	InstanceName    string    `json:"instance_name"`
	WorkloadType    string    `json:"workload_type"`
	Status          string    `json:"status"`
	VCPUAllocated   int       `json:"vcpu_allocated"`
	RAMMBAllocated  int       `json:"ram_mb_allocated"`
	DiskGBAllocated int       `json:"disk_gb_allocated"`
	GPUCount        int       `json:"gpu_count"`
	CostCents       float64   `json:"cost_cents"`
	RecordedAt      time.Time `json:"recorded_at"`
}

type Invoice struct {
	ID            string        `json:"id"`
	InvoiceNumber string        `json:"invoice_number"`
	TenantID      int64         `json:"tenant_id"`
	TenantName    string        `json:"tenant_name,omitempty"`
	PeriodStart   string        `json:"period_start"`
	PeriodEnd     string        `json:"period_end"`
	Currency      string        `json:"currency"`
	SubtotalCents int64         `json:"subtotal_cents"`
	TaxPercent    float64       `json:"tax_percent"`
	TaxCents      int64         `json:"tax_cents"`
	TotalCents    int64         `json:"total_cents"`
	Status        string        `json:"status"` // draft, issued, paid, void
	IssuedAt      *time.Time    `json:"issued_at,omitempty"`
	DueAt         *time.Time    `json:"due_at,omitempty"`
	Notes         string        `json:"notes,omitempty"`
	CreatedAt     time.Time     `json:"created_at"`
	Lines         []InvoiceLine `json:"lines,omitempty"`
}

type InvoiceLine struct {
	ID             int64   `json:"id"`
	InvoiceID      string  `json:"invoice_id"`
	Description    string  `json:"description"`
	ResourceType   string  `json:"resource_type"`
	Quantity       float64 `json:"quantity"`
	Unit           string  `json:"unit"`
	UnitPriceCents float64 `json:"unit_price_cents"`
	TotalCents     int64   `json:"total_cents"`
}

type Engine struct {
	db *sql.DB
}

func NewEngine(db *sql.DB) *Engine {
	return &Engine{db: db}
}

func (e *Engine) SeedDefaultRateCard(ctx context.Context) error {
	var cnt int
	if err := e.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM billing_rate_cards`).Scan(&cnt); err != nil {
		return err
	}
	if cnt > 0 {
		return nil
	}
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO billing_rate_cards (
			id, name, currency, vcpu_per_hour_cents, ram_gb_per_hour_cents, disk_gb_per_month_cents,
			gpu_per_hour_cents, public_ip_per_month_cents, backup_gb_per_month_cents, charge_stopped_compute, is_default
		) VALUES ('rate-default', 'Standard Cloud EUR', 'EUR', 1.0, 0.5, 10.0, 50.0, 200.0, 5.0, 0, 1)
	`)
	return err
}

func (e *Engine) GetDefaultRateCard(ctx context.Context) (RateCard, error) {
	_ = e.SeedDefaultRateCard(ctx)
	var r RateCard
	var stopped, def int
	err := e.db.QueryRowContext(ctx, `
		SELECT id, name, currency, vcpu_per_hour_cents, ram_gb_per_hour_cents, disk_gb_per_month_cents,
		       gpu_per_hour_cents, public_ip_per_month_cents, backup_gb_per_month_cents, charge_stopped_compute, is_default, updated_at
		FROM billing_rate_cards ORDER BY is_default DESC, updated_at DESC LIMIT 1
	`).Scan(
		&r.ID, &r.Name, &r.Currency, &r.VCPUPerHourCents, &r.RAMGBPerHourCents, &r.DiskGBPerMonthCents,
		&r.GPUPerHourCents, &r.PublicIPPerMonthCents, &r.BackupGBPerMonthCents, &stopped, &def, &r.UpdatedAt,
	)
	if err != nil {
		return r, err
	}
	r.ChargeStoppedCompute = stopped == 1
	r.IsDefault = def == 1
	return r, nil
}

func (e *Engine) ListRateCards(ctx context.Context) ([]RateCard, error) {
	_ = e.SeedDefaultRateCard(ctx)
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, name, currency, vcpu_per_hour_cents, ram_gb_per_hour_cents, disk_gb_per_month_cents,
		       gpu_per_hour_cents, public_ip_per_month_cents, backup_gb_per_month_cents, charge_stopped_compute, is_default, updated_at
		FROM billing_rate_cards ORDER BY is_default DESC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RateCard{}
	for rows.Next() {
		var r RateCard
		var stopped, def int
		if err := rows.Scan(
			&r.ID, &r.Name, &r.Currency, &r.VCPUPerHourCents, &r.RAMGBPerHourCents, &r.DiskGBPerMonthCents,
			&r.GPUPerHourCents, &r.PublicIPPerMonthCents, &r.BackupGBPerMonthCents, &stopped, &def, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		r.ChargeStoppedCompute = stopped == 1
		r.IsDefault = def == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (e *Engine) SaveRateCard(ctx context.Context, r RateCard) (*RateCard, error) {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return nil, errors.New("rate card name is required")
	}
	if r.Currency == "" {
		r.Currency = "EUR"
	}
	if r.ID == "" {
		id, _ := crypto.RandomHex(5)
		r.ID = "rate-" + id
	}
	if r.IsDefault {
		_, _ = e.db.ExecContext(ctx, `UPDATE billing_rate_cards SET is_default = 0`)
	}
	b2i := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}
	_, err := e.db.ExecContext(ctx, `
		INSERT INTO billing_rate_cards (
			id, name, currency, vcpu_per_hour_cents, ram_gb_per_hour_cents, disk_gb_per_month_cents,
			gpu_per_hour_cents, public_ip_per_month_cents, backup_gb_per_month_cents, charge_stopped_compute, is_default, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, currency = excluded.currency,
			vcpu_per_hour_cents = excluded.vcpu_per_hour_cents,
			ram_gb_per_hour_cents = excluded.ram_gb_per_hour_cents,
			disk_gb_per_month_cents = excluded.disk_gb_per_month_cents,
			gpu_per_hour_cents = excluded.gpu_per_hour_cents,
			public_ip_per_month_cents = excluded.public_ip_per_month_cents,
			backup_gb_per_month_cents = excluded.backup_gb_per_month_cents,
			charge_stopped_compute = excluded.charge_stopped_compute,
			is_default = excluded.is_default,
			updated_at = CURRENT_TIMESTAMP
	`, r.ID, r.Name, strings.ToUpper(r.Currency), r.VCPUPerHourCents, r.RAMGBPerHourCents, r.DiskGBPerMonthCents,
		r.GPUPerHourCents, r.PublicIPPerMonthCents, r.BackupGBPerMonthCents, b2i(r.ChargeStoppedCompute), b2i(r.IsDefault))
	if err != nil {
		return nil, err
	}
	r.UpdatedAt = time.Now().UTC()
	return &r, nil
}

// EstimateCost calculates hourly and monthly (730h) cost breakdown for a resource spec.
func EstimateCost(rc RateCard, vcpu, ramMB, diskGB, gpuCount, publicIPs int) CostEstimate {
	ramGB := float64(ramMB) / 1024.0
	compH := float64(vcpu) * rc.VCPUPerHourCents
	ramH := ramGB * rc.RAMGBPerHourCents
	storH := (float64(diskGB) * rc.DiskGBPerMonthCents) / HoursPerMonth
	gpuH := float64(gpuCount) * rc.GPUPerHourCents
	ipH := (float64(publicIPs) * rc.PublicIPPerMonthCents) / HoursPerMonth
	totalH := compH + ramH + storH + gpuH + ipH
	return CostEstimate{
		Currency:           rc.Currency,
		HourlyCents:        round2(totalH),
		MonthlyCents:       round2(totalH * HoursPerMonth),
		ComputeHourlyCents: round2(compH),
		RAMHourlyCents:     round2(ramH),
		StorageHourlyCents: round2(storH),
		GPUHourlyCents:     round2(gpuH),
		IPHourlyCents:      round2(ipH),
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// Start runs hourly usage metering in the background until ctx is cancelled.
func (e *Engine) Start(ctx context.Context, fetchSnapshots func(context.Context) ([]collector.HostSnapshot, error)) {
	// Capture an initial sample shortly after boot so dashboards immediately show live metering.
	select {
	case <-ctx.Done():
		return
	case <-time.After(25 * time.Second):
		if snaps, err := fetchSnapshots(ctx); err == nil {
			_, _ = e.RecordHourlySample(ctx, snaps, time.Now().UTC())
		}
	}

	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if snaps, err := fetchSnapshots(ctx); err == nil {
				_, _ = e.RecordHourlySample(ctx, snaps, time.Now().UTC())
			}
		}
	}
}

// RecordHourlySample idempotently records one usage ledger entry per instance for the UTC hour of `at`.
func (e *Engine) RecordHourlySample(ctx context.Context, snaps []collector.HostSnapshot, at time.Time) (int, error) {
	rc, err := e.GetDefaultRateCard(ctx)
	if err != nil {
		return 0, err
	}
	periodHour := at.UTC().Truncate(time.Hour).Format("2006-01-02T15:00:00Z")

	// Map (host_id|incus_project) -> tenant_id
	tenantMap := map[string]int64{}
	if rows, err := e.db.QueryContext(ctx, `SELECT host_id, incus_project, tenant_id FROM tenant_projects`); err == nil {
		for rows.Next() {
			var hid, proj string
			var tid int64
			if rows.Scan(&hid, &proj, &tid) == nil {
				tenantMap[hid+"|"+proj] = tid
			}
		}
		rows.Close()
	}

	inserted := 0
	for _, snap := range snaps {
		for _, inst := range snap.Instances {
			tid := tenantMap[snap.Host.ID+"|"+inst.Project]
			vcpu := parseCPU(inst.ExpandedConfig["limits.cpu"])
			ramMB := parseMemMB(inst.ExpandedConfig["limits.memory"])
			diskGB := 10
			if rootDev, ok := inst.ExpandedDevices["root"]; ok {
				diskGB = parseDiskGB(rootDev["size"])
			}
			gpuCount := 0
			for _, dev := range inst.ExpandedDevices {
				if dev["type"] == "gpu" {
					gpuCount++
				}
			}
			isRunning := strings.EqualFold(inst.Status, "Running")
			est := EstimateCost(rc, vcpu, ramMB, diskGB, gpuCount, 0)
			hourCost := est.HourlyCents
			if !isRunning && !rc.ChargeStoppedCompute {
				// Stopped instances only pay for allocated storage unless charge_stopped_compute is enabled.
				hourCost = est.StorageHourlyCents
			}
			res, err := e.db.ExecContext(ctx, `
				INSERT OR IGNORE INTO usage_ledger (
					period_hour, tenant_id, host_id, project, instance_name, workload_type, status,
					vcpu_allocated, ram_mb_allocated, disk_gb_allocated, gpu_count, cost_cents
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, periodHour, tid, snap.Host.ID, inst.Project, inst.Name, string(inst.WorkloadKind), inst.Status,
				vcpu, ramMB, diskGB, gpuCount, hourCost)
			if err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					inserted++
				}
			}
		}
	}
	return inserted, nil
}

func (e *Engine) QueryUsage(ctx context.Context, tenantID int64, fromISO, toISO string, limit int) ([]UsageRecord, float64, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	q := `SELECT id, period_hour, tenant_id, host_id, project, instance_name, workload_type, status,
	             vcpu_allocated, ram_mb_allocated, disk_gb_allocated, gpu_count, cost_cents, recorded_at
	      FROM usage_ledger WHERE 1=1`
	args := []any{}
	if tenantID > 0 {
		q += ` AND tenant_id = ?`
		args = append(args, tenantID)
	}
	if fromISO != "" {
		q += ` AND period_hour >= ?`
		args = append(args, fromISO)
	}
	if toISO != "" {
		q += ` AND period_hour < ?`
		args = append(args, toISO)
	}
	q += ` ORDER BY period_hour DESC, id DESC LIMIT ?`
	args = append(args, limit)

	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []UsageRecord{}
	var totalCents float64
	for rows.Next() {
		var u UsageRecord
		if err := rows.Scan(&u.ID, &u.PeriodHour, &u.TenantID, &u.HostID, &u.Project, &u.InstanceName, &u.WorkloadType, &u.Status,
			&u.VCPUAllocated, &u.RAMMBAllocated, &u.DiskGBAllocated, &u.GPUCount, &u.CostCents, &u.RecordedAt); err != nil {
			return nil, 0, err
		}
		totalCents += u.CostCents
		out = append(out, u)
	}
	return out, round2(totalCents), rows.Err()
}

// GenerateInvoice aggregates usage_ledger for a tenant in [periodStart, periodEnd) into a numbered invoice.
func (e *Engine) GenerateInvoice(ctx context.Context, tenantID int64, periodStart, periodEnd string, taxPercent float64, notes string) (*Invoice, error) {
	if tenantID <= 0 {
		return nil, errors.New("tenant_id is required")
	}
	if periodStart == "" || periodEnd == "" {
		return nil, errors.New("period_start and period_end are required (YYYY-MM-DD)")
	}
	rc, err := e.GetDefaultRateCard(ctx)
	if err != nil {
		return nil, err
	}

	rows, err := e.db.QueryContext(ctx, `
		SELECT project, instance_name, workload_type, COUNT(*) AS hours, SUM(cost_cents) AS sum_cost
		FROM usage_ledger
		WHERE tenant_id = ? AND period_hour >= ? AND period_hour < ?
		GROUP BY project, instance_name, workload_type
		ORDER BY project ASC, instance_name ASC
	`, tenantID, periodStart, periodEnd)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	lines := []InvoiceLine{}
	var subtotal float64
	for rows.Next() {
		var proj, name, wtype string
		var hours int
		var sumCost float64
		if err := rows.Scan(&proj, &name, &wtype, &hours, &sumCost); err != nil {
			return nil, err
		}
		lineCents := int64(math.Round(sumCost))
		unitPrice := 0.0
		if hours > 0 {
			unitPrice = round2(sumCost / float64(hours))
		}
		subtotal += float64(lineCents)
		lines = append(lines, InvoiceLine{
			Description:    fmt.Sprintf("%s/%s (%s)", proj, name, strings.ToUpper(wtype)),
			ResourceType:   wtype,
			Quantity:       float64(hours),
			Unit:           "hours",
			UnitPriceCents: unitPrice,
			TotalCents:     lineCents,
		})
	}

	subInt := int64(math.Round(subtotal))
	taxInt := int64(math.Round(float64(subInt) * (taxPercent / 100.0)))
	totalInt := subInt + taxInt

	invIDHex, _ := crypto.RandomHex(5)
	invID := "inv-" + invIDHex
	invNum := fmt.Sprintf("INV-%s-%s", strings.ReplaceAll(periodStart[:min(7, len(periodStart))], "-", ""), strings.ToUpper(invIDHex[:4]))
	now := time.Now().UTC()
	due := now.AddDate(0, 0, 14)

	_, err = e.db.ExecContext(ctx, `
		INSERT INTO invoices (id, invoice_number, tenant_id, period_start, period_end, currency, subtotal_cents, tax_percent, tax_cents, total_cents, status, issued_at, due_at, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'issued', ?, ?, ?)
	`, invID, invNum, tenantID, periodStart, periodEnd, rc.Currency, subInt, taxPercent, taxInt, totalInt, now, due, notes)
	if err != nil {
		return nil, err
	}
	for i := range lines {
		lines[i].InvoiceID = invID
		res, err := e.db.ExecContext(ctx, `
			INSERT INTO invoice_lines (invoice_id, description, resource_type, quantity, unit, unit_price_cents, total_cents)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, invID, lines[i].Description, lines[i].ResourceType, lines[i].Quantity, lines[i].Unit, lines[i].UnitPriceCents, lines[i].TotalCents)
		if err == nil {
			lines[i].ID, _ = res.LastInsertId()
		}
	}

	return &Invoice{
		ID:            invID,
		InvoiceNumber: invNum,
		TenantID:      tenantID,
		PeriodStart:   periodStart,
		PeriodEnd:     periodEnd,
		Currency:      rc.Currency,
		SubtotalCents: subInt,
		TaxPercent:    taxPercent,
		TaxCents:      taxInt,
		TotalCents:    totalInt,
		Status:        "issued",
		IssuedAt:      &now,
		DueAt:         &due,
		Notes:         notes,
		CreatedAt:     now,
		Lines:         lines,
	}, nil
}

func (e *Engine) ListInvoices(ctx context.Context, tenantID int64) ([]Invoice, error) {
	q := `SELECT i.id, i.invoice_number, i.tenant_id, COALESCE(t.name, ''), i.period_start, i.period_end,
	             i.currency, i.subtotal_cents, i.tax_percent, i.tax_cents, i.total_cents, i.status, i.issued_at, i.due_at, i.notes, i.created_at
	      FROM invoices i LEFT JOIN tenants t ON t.id = i.tenant_id`
	args := []any{}
	if tenantID > 0 {
		q += ` WHERE i.tenant_id = ?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY i.created_at DESC`

	rows, err := e.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invoice{}
	for rows.Next() {
		var inv Invoice
		var issued, due sql.NullTime
		if err := rows.Scan(&inv.ID, &inv.InvoiceNumber, &inv.TenantID, &inv.TenantName, &inv.PeriodStart, &inv.PeriodEnd,
			&inv.Currency, &inv.SubtotalCents, &inv.TaxPercent, &inv.TaxCents, &inv.TotalCents, &inv.Status, &issued, &due, &inv.Notes, &inv.CreatedAt); err != nil {
			return nil, err
		}
		if issued.Valid {
			t := issued.Time
			inv.IssuedAt = &t
		}
		if due.Valid {
			t := due.Time
			inv.DueAt = &t
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (e *Engine) GetInvoiceWithLines(ctx context.Context, invoiceID string) (*Invoice, error) {
	var inv Invoice
	var issued, due sql.NullTime
	err := e.db.QueryRowContext(ctx, `
		SELECT i.id, i.invoice_number, i.tenant_id, COALESCE(t.name, ''), i.period_start, i.period_end,
		       i.currency, i.subtotal_cents, i.tax_percent, i.tax_cents, i.total_cents, i.status, i.issued_at, i.due_at, i.notes, i.created_at
		FROM invoices i LEFT JOIN tenants t ON t.id = i.tenant_id WHERE i.id = ?
	`, invoiceID).Scan(&inv.ID, &inv.InvoiceNumber, &inv.TenantID, &inv.TenantName, &inv.PeriodStart, &inv.PeriodEnd,
		&inv.Currency, &inv.SubtotalCents, &inv.TaxPercent, &inv.TaxCents, &inv.TotalCents, &inv.Status, &issued, &due, &inv.Notes, &inv.CreatedAt)
	if err != nil {
		return nil, err
	}
	if issued.Valid {
		t := issued.Time
		inv.IssuedAt = &t
	}
	if due.Valid {
		t := due.Time
		inv.DueAt = &t
	}
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, invoice_id, description, resource_type, quantity, unit, unit_price_cents, total_cents
		FROM invoice_lines WHERE invoice_id = ? ORDER BY id ASC
	`, invoiceID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var l InvoiceLine
			if rows.Scan(&l.ID, &l.InvoiceID, &l.Description, &l.ResourceType, &l.Quantity, &l.Unit, &l.UnitPriceCents, &l.TotalCents) == nil {
				inv.Lines = append(inv.Lines, l)
			}
		}
	}
	return &inv, nil
}

func (e *Engine) UpdateInvoiceStatus(ctx context.Context, invoiceID, status string) error {
	switch status {
	case "draft", "issued", "paid", "void":
	default:
		return errors.New("invalid invoice status")
	}
	_, err := e.db.ExecContext(ctx, `UPDATE invoices SET status = ? WHERE id = ?`, status, invoiceID)
	return err
}

// RenderInvoiceHTML produces a clean printable HTML/PDF invoice document.
func RenderInvoiceHTML(inv *Invoice, providerName string) string {
	if providerName == "" {
		providerName = "IncusCenter Cloud"
	}
	var rows strings.Builder
	for _, l := range inv.Lines {
		rows.WriteString(fmt.Sprintf(
			"<tr><td>%s</td><td>%.0f %s</td><td style='text-align:right'>%.2f %s</td><td style='text-align:right'><strong>%.2f %s</strong></td></tr>",
			html.EscapeString(l.Description), l.Quantity, html.EscapeString(l.Unit),
			l.UnitPriceCents/100.0, html.EscapeString(inv.Currency),
			float64(l.TotalCents)/100.0, html.EscapeString(inv.Currency),
		))
	}
	return fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><title>Invoice %s</title>
<style>
body{font-family:Inter,system-ui,sans-serif;color:#0f172a;max-width:820px;margin:32px auto;padding:24px;}
h1{margin:0;color:#0f2433;} .muted{color:#64748b;font-size:13px;}
table{width:100%%;border-collapse:collapse;margin-top:24px;font-size:13px;}
th,td{border-bottom:1px solid #e2e8f0;padding:10px 8px;text-align:left;}
th{background:#f8fafc;color:#475569;text-transform:uppercase;font-size:11px;}
.totals{margin-top:20px;margin-left:auto;width:280px;font-size:14px;}
.totals div{display:flex;justify-content:space-between;padding:5px 0;}
.grand{border-top:2px solid #0f2433;font-weight:700;font-size:16px;padding-top:8px;}
@media print{.no-print{display:none;}}
</style></head><body>
<div style="display:flex;justify-content:space-between;align-items:flex-start;">
  <div><h1>%s</h1><div class="muted">Cloud Infrastructure Invoice</div></div>
  <div style="text-align:right;">
    <div style="font-size:18px;font-weight:700;">%s</div>
    <div class="muted">Status: %s</div>
    <div class="muted">Period: %s → %s</div>
  </div>
</div>
<div style="margin-top:20px;"><strong>Billed To:</strong> %s (Tenant #%d)</div>
<table><thead><tr><th>Resource / Workload</th><th>Usage</th><th style="text-align:right">Unit Rate</th><th style="text-align:right">Line Total</th></tr></thead>
<tbody>%s</tbody></table>
<div class="totals">
  <div><span>Subtotal</span><span>%.2f %s</span></div>
  <div><span>Tax (%.1f%%)</span><span>%.2f %s</span></div>
  <div class="grand"><span>Total Due</span><span>%.2f %s</span></div>
</div>
<div class="no-print" style="margin-top:28px;"><button onclick="window.print()" style="padding:8px 16px;background:#087363;color:#fff;border:none;border-radius:6px;cursor:pointer;">Print / Save as PDF</button></div>
</body></html>`,
		html.EscapeString(inv.InvoiceNumber), html.EscapeString(providerName),
		html.EscapeString(inv.InvoiceNumber), strings.ToUpper(html.EscapeString(inv.Status)),
		html.EscapeString(inv.PeriodStart), html.EscapeString(inv.PeriodEnd),
		html.EscapeString(inv.TenantName), inv.TenantID, rows.String(),
		float64(inv.SubtotalCents)/100.0, html.EscapeString(inv.Currency),
		inv.TaxPercent, float64(inv.TaxCents)/100.0, html.EscapeString(inv.Currency),
		float64(inv.TotalCents)/100.0, html.EscapeString(inv.Currency),
	)
}

func parseCPU(v string) int {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return n
	}
	return 1
}

func parseMemMB(v string) int {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" {
		return 1024
	}
	mult := 1.0
	for _, suf := range []struct {
		s string
		m float64
	}{{"GIB", 1024}, {"GB", 1024}, {"G", 1024}, {"MIB", 1}, {"MB", 1}, {"M", 1}} {
		if strings.HasSuffix(v, suf.s) {
			v = strings.TrimSpace(strings.TrimSuffix(v, suf.s))
			mult = suf.m
			break
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		return int(f * mult)
	}
	return 1024
}

func parseDiskGB(v string) int {
	v = strings.ToUpper(strings.TrimSpace(v))
	if v == "" {
		return 10
	}
	mult := 1.0
	for _, suf := range []struct {
		s string
		m float64
	}{{"TIB", 1024}, {"TB", 1024}, {"GIB", 1}, {"GB", 1}, {"G", 1}} {
		if strings.HasSuffix(v, suf.s) {
			v = strings.TrimSpace(strings.TrimSuffix(v, suf.s))
			mult = suf.m
			break
		}
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
		return int(math.Max(1, f*mult))
	}
	return 10
}
