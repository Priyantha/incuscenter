package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/migrate"
)

func (s *Server) handleMigrationPreflight(w http.ResponseWriter, r *http.Request) {
	var req migrate.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	eng := migrate.NewEngine(s.collector)
	res, err := eng.Preflight(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMigrationExecute(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req migrate.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	eng := migrate.NewEngine(s.collector)
	pre, err := eng.Preflight(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !pre.Ready {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":     "pre-flight checks failed",
			"preflight": pre,
		})
		return
	}

	// Enforce unified affinity & placement policies before executing migration.
	if snaps, sErr := s.collector.GetAllSnapshots(r.Context()); sErr == nil {
		tgtName := req.TargetName
		if tgtName == "" {
			tgtName = req.InstanceName
		}
		tgtProj := req.TargetProject
		if tgtProj == "" {
			tgtProj = req.SourceProject
		}
		if allowed, reason := s.checkPlacementAllowed(r.Context(), snaps, req.TargetHostID, tgtName, tgtProj); !allowed {
			writeError(w, http.StatusConflict, reason)
			return
		}
	}

	action := "instance.migrate"
	if !req.DeleteSource {
		action = "instance.copy"
	}
	targetLabel := req.InstanceName
	if req.TargetName != "" && req.TargetName != req.InstanceName {
		targetLabel = fmt.Sprintf("%s → %s", req.InstanceName, req.TargetName)
	}
	task, err := s.tasks.Create(r.Context(), req.SourceHostID, actor, action, req.SourceProject, "instance", targetLabel)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.authSvc.RecordAudit(r.Context(), actor, action, "instance", req.InstanceName, "started", map[string]any{
		"source_host_id": req.SourceHostID,
		"target_host_id": req.TargetHostID,
		"target_member":  req.TargetMember,
		"target_name":    req.TargetName,
		"mode":           req.Mode,
		"transport_path": pre.TransportPath,
		"delete_source":  req.DeleteSource,
		"task_id":        task.ID,
	})

	go func(t *TaskRecord, mReq migrate.Request, u *auth.User) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()

		res, runErr := eng.Execute(ctx, mReq, func(pct int, msg string) {
			s.tasks.UpdateProgress(ctx, t.ID, pct, msg)
		})
		if runErr != nil {
			s.tasks.Complete(ctx, t.ID, "", "failed", runErr.Error())
			s.authSvc.RecordAudit(ctx, u, action, "instance", mReq.InstanceName, "failed", map[string]any{
				"task_id": t.ID,
				"error":   runErr.Error(),
			})
			return
		}
		summary := fmt.Sprintf("Completed via %s (%s)", res.TransportPath, res.Mode)
		if res.DowntimeMs > 0 {
			summary = fmt.Sprintf("%s · downtime %.1fs", summary, float64(res.DowntimeMs)/1000.0)
		}
		s.tasks.UpdateProgress(ctx, t.ID, 100, summary)
		s.tasks.Complete(ctx, t.ID, "", "succeeded", "")
		s.authSvc.RecordAudit(ctx, u, action, "instance", mReq.InstanceName, "success", map[string]any{
			"task_id":           t.ID,
			"transport_path":    res.TransportPath,
			"bytes_transferred": res.BytesTransferred,
			"downtime_ms":       res.DowntimeMs,
			"source_deleted":    res.SourceDeleted,
		})
	}(task, req, actor)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"task":      task,
		"preflight": pre,
	})
}
