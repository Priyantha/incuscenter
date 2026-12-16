package api

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"incuscenter/internal/auth"
	"incuscenter/internal/notifications"
)

func (s *Server) registerPhase25Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/notifications/inbox", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNotificationInbox))
	mux.HandleFunc("POST /api/v1/notifications/inbox/{id}/read", s.authSvc.RequireRole(auth.RoleViewer, s.handleMarkNotificationRead))
	mux.HandleFunc("POST /api/v1/notifications/inbox/read-all", s.authSvc.RequireRole(auth.RoleViewer, s.handleMarkAllNotificationsRead))
	mux.HandleFunc("GET /api/v1/notifications/inbox/export.csv", s.authSvc.RequireRole(auth.RoleViewer, s.handleExportNotificationInboxCSV))

	mux.HandleFunc("GET /api/v1/notifications/subscriptions", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSubscriptions))
	mux.HandleFunc("PUT /api/v1/notifications/subscriptions", s.authSvc.RequireRole(auth.RoleViewer, s.handleSaveSubscription))

	mux.HandleFunc("GET /api/v1/notifications/channels", s.authSvc.RequireRole(auth.RoleViewer, s.handleListNotificationChannels))
	mux.HandleFunc("POST /api/v1/notifications/channels", s.authSvc.RequireRole(auth.RoleAdmin, s.handleSaveNotificationChannel))
	mux.HandleFunc("DELETE /api/v1/notifications/channels/{id}", s.authSvc.RequireRole(auth.RoleAdmin, s.handleDeleteNotificationChannel))
	mux.HandleFunc("POST /api/v1/notifications/channels/{id}/test", s.authSvc.RequireRole(auth.RoleAdmin, s.handleTestNotificationChannel))
	mux.HandleFunc("GET /api/v1/notifications/outbox", s.authSvc.RequireRole(auth.RoleAdmin, s.handleListNotificationOutbox))
}

func (s *Server) handleListNotificationInbox(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	unreadOnly := strings.EqualFold(q.Get("unread_only"), "true") || q.Get("unread_only") == "1"
	items, unread, err := s.notif.ListInbox(r.Context(), user.ID, q.Get("category"), q.Get("severity"), unreadOnly, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []notifications.Notification{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"notifications": items,
		"unread_count":  unread,
		"categories":    notifications.ValidCategories,
	})
}

func (s *Server) handleMarkNotificationRead(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	var req struct {
		IsRead bool `json:"is_read"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		req.IsRead = true
	}
	if err := s.notif.MarkRead(r.Context(), user.ID, id, req.IsRead); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "is_read": req.IsRead})
}

func (s *Server) handleMarkAllNotificationsRead(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	if err := s.notif.MarkAllRead(r.Context(), user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleExportNotificationInboxCSV(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	items, _, err := s.notif.ListInbox(r.Context(), user.ID, r.URL.Query().Get("category"), r.URL.Query().Get("severity"), false, 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="incuscenter-notifications.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"created_at", "category", "severity", "title", "message", "host_id", "resource", "is_read"})
	for _, n := range items {
		res := n.ResourceName
		if n.ResourceType != "" && res != "" {
			res = n.ResourceType + ":" + res
		}
		_ = cw.Write([]string{
			n.CreatedAt.Format("2006-01-02 15:04:05"),
			n.Category,
			n.Severity,
			n.Title,
			n.Message,
			n.HostID,
			res,
			fmt.Sprintf("%t", n.IsRead),
		})
	}
	cw.Flush()
}

func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	subs, err := s.notif.ListSubscriptions(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if subs == nil {
		subs = []notifications.Subscription{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subscriptions": subs,
		"categories":    notifications.ValidCategories,
	})
}

func (s *Server) handleSaveSubscription(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	var sub notifications.Subscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	sub.UserID = user.ID
	if err := s.notif.SaveSubscription(r.Context(), sub); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved"})
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	channels, err := s.notif.ListChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if channels == nil {
		channels = []notifications.Channel{}
	}
	// Non-admin users only see channel metadata (so they can attach channels to their subscriptions) without config details.
	if user.Role != auth.RoleAdmin {
		for i := range channels {
			channels[i].Config = nil
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) handleSaveNotificationChannel(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var ch notifications.Channel
	if err := json.NewDecoder(r.Body).Decode(&ch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	saved, err := s.notif.SaveChannel(r.Context(), ch)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "notifications.channel.save", "channel", saved.Name, "success", map[string]any{"type": saved.ChannelType})
	writeJSON(w, http.StatusOK, map[string]any{"channel": saved})
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.notif.DeleteChannel(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "notifications.channel.delete", "channel", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.notif.TestChannel(r.Context(), id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "sent"})
}

func (s *Server) handleListNotificationOutbox(w http.ResponseWriter, r *http.Request) {
	entries, err := s.notif.ListOutbox(r.Context(), 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []notifications.OutboxEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"outbox": entries})
}
