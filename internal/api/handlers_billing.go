package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/billing"
)

func (s *Server) registerPhase27Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/billing/rate-cards", s.authSvc.RequireAuthenticated(s.handleListRateCards))
	mux.HandleFunc("POST /api/v1/billing/rate-cards", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveRateCard))
	mux.HandleFunc("POST /api/v1/billing/estimate", s.authSvc.RequireAuthenticated(s.handleEstimateCost))
	mux.HandleFunc("POST /api/v1/billing/meter-now", s.authSvc.RequireRole(auth.RoleAdmin, s.handleMeterNow))
	mux.HandleFunc("GET /api/v1/billing/usage", s.authSvc.RequireTenantOrRole(auth.RoleViewer, false, s.handleQueryUsage))
	mux.HandleFunc("GET /api/v1/billing/usage.csv", s.authSvc.RequireTenantOrRole(auth.RoleViewer, false, s.handleExportUsageCSV))
	mux.HandleFunc("GET /api/v1/billing/invoices", s.authSvc.RequireTenantOrRole(auth.RoleViewer, true, s.handleListInvoices))
	mux.HandleFunc("POST /api/v1/billing/invoices/generate", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGenerateInvoice))
	mux.HandleFunc("GET /api/v1/billing/invoices/{id}", s.authSvc.RequireTenantOrRole(auth.RoleViewer, true, s.handleGetInvoice))
	mux.HandleFunc("GET /api/v1/billing/invoices/{id}/print", s.authSvc.RequireTenantOrRole(auth.RoleViewer, true, s.handlePrintInvoice))
	mux.HandleFunc("PUT /api/v1/billing/invoices/{id}/status", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateInvoiceStatus))
}

func (s *Server) handleListRateCards(w http.ResponseWriter, r *http.Request) {
	cards, err := s.billing.ListRateCards(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rate_cards": cards})
}

func (s *Server) handleSaveRateCard(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var rc billing.RateCard
	if err := json.NewDecoder(r.Body).Decode(&rc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	saved, err := s.billing.SaveRateCard(r.Context(), rc)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "billing.rate_card.save", "rate_card", saved.Name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"rate_card": saved})
}

func (s *Server) handleEstimateCost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VCPU      int `json:"vcpu"`
		MemoryMB  int `json:"memory_mb"`
		DiskGB    int `json:"disk_gb"`
		GPUCount  int `json:"gpu_count"`
		PublicIPs int `json:"public_ips"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rc, err := s.billing.GetDefaultRateCard(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	est := billing.EstimateCost(rc, req.VCPU, req.MemoryMB, req.DiskGB, req.GPUCount, req.PublicIPs)
	writeJSON(w, http.StatusOK, map[string]any{"estimate": est, "rate_card": rc.Name})
}

func (s *Server) handleMeterNow(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.collector.GetAllSnapshots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, err := s.billing.RecordHourlySample(r.Context(), snaps, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recorded_samples": n, "period_hour": time.Now().UTC().Truncate(time.Hour).Format(time.RFC3339)})
}

func (s *Server) resolveBillingTenantFilter(r *http.Request) int64 {
	user := auth.UserFromContext(r.Context())
	if user != nil && auth.IsTenantRole(user.Role) && user.TenantID != nil {
		return *user.TenantID
	}
	tid, _ := strconv.ParseInt(r.URL.Query().Get("tenant_id"), 10, 64)
	return tid
}

func (s *Server) handleQueryUsage(w http.ResponseWriter, r *http.Request) {
	tid := s.resolveBillingTenantFilter(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	records, totalCents, err := s.billing.QueryUsage(r.Context(), tid, q.Get("from"), q.Get("to"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	rc, _ := s.billing.GetDefaultRateCard(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"records":     records,
		"total_cents": totalCents,
		"currency":    rc.Currency,
	})
}

func (s *Server) handleExportUsageCSV(w http.ResponseWriter, r *http.Request) {
	tid := s.resolveBillingTenantFilter(r)
	q := r.URL.Query()
	records, _, err := s.billing.QueryUsage(r.Context(), tid, q.Get("from"), q.Get("to"), 500)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="incuscenter-usage-ledger.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"period_hour", "tenant_id", "host_id", "project", "instance_name", "workload_type", "status", "vcpu", "ram_mb", "disk_gb", "gpu", "cost_cents"})
	for _, u := range records {
		_ = cw.Write([]string{
			u.PeriodHour, strconv.FormatInt(u.TenantID, 10), u.HostID, u.Project, u.InstanceName,
			u.WorkloadType, u.Status, strconv.Itoa(u.VCPUAllocated), strconv.Itoa(u.RAMMBAllocated),
			strconv.Itoa(u.DiskGBAllocated), strconv.Itoa(u.GPUCount), fmt.Sprintf("%.2f", u.CostCents),
		})
	}
	cw.Flush()
}

func (s *Server) handleListInvoices(w http.ResponseWriter, r *http.Request) {
	tid := s.resolveBillingTenantFilter(r)
	invs, err := s.billing.ListInvoices(r.Context(), tid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoices": invs})
}

func (s *Server) handleGenerateInvoice(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		TenantID    int64   `json:"tenant_id"`
		PeriodStart string  `json:"period_start"`
		PeriodEnd   string  `json:"period_end"`
		TaxPercent  float64 `json:"tax_percent"`
		Notes       string  `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	inv, err := s.billing.GenerateInvoice(r.Context(), req.TenantID, strings.TrimSpace(req.PeriodStart), strings.TrimSpace(req.PeriodEnd), req.TaxPercent, strings.TrimSpace(req.Notes))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "billing.invoice.generate", "invoice", inv.InvoiceNumber, "success", map[string]any{"tenant_id": inv.TenantID, "total_cents": inv.TotalCents})
	writeJSON(w, http.StatusCreated, map[string]any{"invoice": inv})
}

func (s *Server) handleGetInvoice(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	inv, err := s.billing.GetInvoiceWithLines(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "invoice not found")
		return
	}
	if auth.IsTenantRole(user.Role) && (user.TenantID == nil || *user.TenantID != inv.TenantID) {
		writeError(w, http.StatusForbidden, "invoice belongs to another tenant")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invoice": inv})
}

func (s *Server) handlePrintInvoice(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	inv, err := s.billing.GetInvoiceWithLines(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "invoice not found")
		return
	}
	if auth.IsTenantRole(user.Role) && (user.TenantID == nil || *user.TenantID != inv.TenantID) {
		writeError(w, http.StatusForbidden, "invoice belongs to another tenant")
		return
	}
	providerName := "IncusCenter Cloud"
	_ = s.db.QueryRowContext(r.Context(), `SELECT value FROM app_settings WHERE key = 'billing_provider_name'`).Scan(&providerName)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(billing.RenderInvoiceHTML(inv, providerName)))
}

func (s *Server) handleUpdateInvoiceStatus(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := s.billing.UpdateInvoiceStatus(r.Context(), id, req.Status); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "billing.invoice.status", "invoice", id, "success", map[string]any{"status": req.Status})
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": req.Status})
}
