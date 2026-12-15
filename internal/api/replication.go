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

func (s *Server) handleListReplicationJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.repl.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *Server) handleCreateReplicationJob(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var job migrate.ReplicationJob
	if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if job.SourceHostID == "" || job.TargetHostID == "" || job.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "source_host_id, target_host_id, and instance_name are required")
		return
	}
	created, err := s.repl.Create(r.Context(), job)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "replication.create", "replication_job", created.Name, "success", map[string]any{
		"source_host_id":   created.SourceHostID,
		"target_host_id":   created.TargetHostID,
		"instance_name":    created.InstanceName,
		"interval_minutes": created.IntervalMinutes,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"job": created})
}

func (s *Server) handleDeleteReplicationJob(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if err := s.repl.Delete(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "replication.delete", "replication_job", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRunReplicationJob(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	job, err := s.repl.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	task, err := s.tasks.Create(r.Context(), job.SourceHostID, actor, "replication.sync", job.SourceProject, "instance", fmt.Sprintf("%s → %s", job.InstanceName, job.TargetName))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	go func(t *TaskRecord, j *migrate.ReplicationJob, u *auth.User) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		nBytes, runErr := s.repl.RunJob(ctx, j.ID, func(pct int, msg string) {
			s.tasks.UpdateProgress(ctx, t.ID, pct, msg)
		})
		if runErr != nil {
			s.tasks.Complete(ctx, t.ID, "", "failed", runErr.Error())
			s.authSvc.RecordAudit(ctx, u, "replication.run", "replication_job", j.Name, "failed", map[string]any{"error": runErr.Error()})
			return
		}
		s.tasks.Complete(ctx, t.ID, "", "succeeded", "")
		s.authSvc.RecordAudit(ctx, u, "replication.run", "replication_job", j.Name, "success", map[string]any{"bytes": nBytes})
	}(task, job, actor)

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}
