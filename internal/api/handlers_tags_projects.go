package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
)

// --- Tag Categories & Tags (OR02, OR03) ---

type tagItem struct {
	ID         string `json:"id"`
	CategoryID string `json:"category_id"`
	Name       string `json:"name"`
	Color      string `json:"color"`
}

type tagCategory struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Cardinality string    `json:"cardinality"` // "single" or "multi"
	Tags        []tagItem `json:"tags"`
}

type tagAssignment struct {
	TagID        string `json:"tag_id"`
	TagName      string `json:"tag_name"`
	Color        string `json:"color"`
	CategoryID   string `json:"category_id"`
	CategoryName string `json:"category_name"`
	ObjectType   string `json:"object_type"`
	ObjectID     string `json:"object_id"`
}

func (s *Server) handleListTagCategories(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, description, cardinality FROM tag_categories ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	cats := []tagCategory{}
	byID := map[string]int{}
	for rows.Next() {
		var c tagCategory
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.Cardinality); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		c.Tags = []tagItem{}
		byID[c.ID] = len(cats)
		cats = append(cats, c)
	}

	tRows, err := s.db.QueryContext(r.Context(), `SELECT id, category_id, name, color FROM tags ORDER BY name ASC`)
	if err == nil {
		defer tRows.Close()
		for tRows.Next() {
			var t tagItem
			if tRows.Scan(&t.ID, &t.CategoryID, &t.Name, &t.Color) == nil {
				if idx, ok := byID[t.CategoryID]; ok {
					cats[idx].Tags = append(cats[idx].Tags, t)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": cats})
}

func (s *Server) handleCreateTagCategory(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Cardinality string `json:"cardinality"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "category name is required")
		return
	}
	if req.Cardinality != "multi" {
		req.Cardinality = "single"
	}
	id, _ := crypto.RandomHex(6)
	catID := "cat-" + id
	if _, err := s.db.ExecContext(r.Context(),
		`INSERT INTO tag_categories (id, name, description, cardinality) VALUES (?, ?, ?, ?)`,
		catID, req.Name, strings.TrimSpace(req.Description), req.Cardinality,
	); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tag_category.create", "tag_category", req.Name, "success", map[string]any{"cardinality": req.Cardinality})
	writeJSON(w, http.StatusCreated, map[string]any{"id": catID})
}

func (s *Server) handleDeleteTagCategory(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM tag_categories WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tag_category.delete", "tag_category", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleCreateTag(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		CategoryID string `json:"category_id"`
		Name       string `json:"name"`
		Color      string `json:"color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.CategoryID == "" || req.Name == "" {
		writeError(w, http.StatusBadRequest, "category_id and name are required")
		return
	}
	if req.Color == "" {
		req.Color = "#0d9488"
	}
	id, _ := crypto.RandomHex(6)
	tagID := "tag-" + id
	if _, err := s.db.ExecContext(r.Context(),
		`INSERT INTO tags (id, category_id, name, color) VALUES (?, ?, ?, ?)`,
		tagID, req.CategoryID, req.Name, req.Color,
	); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "tag.create", "tag", req.Name, "success", map[string]any{"category_id": req.CategoryID})
	writeJSON(w, http.StatusCreated, map[string]any{"id": tagID})
}

func (s *Server) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM tags WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListTagAssignments(w http.ResponseWriter, r *http.Request) {
	objType := r.URL.Query().Get("object_type")
	objID := r.URL.Query().Get("object_id")
	q := `
		SELECT ot.tag_id, t.name, t.color, t.category_id, c.name, ot.object_type, ot.object_id
		FROM object_tags ot
		JOIN tags t ON t.id = ot.tag_id
		JOIN tag_categories c ON c.id = t.category_id
	`
	var args []any
	if objType != "" && objID != "" {
		q += ` WHERE ot.object_type = ? AND ot.object_id = ?`
		args = append(args, objType, objID)
	}
	q += ` ORDER BY c.name, t.name`
	rows, err := s.db.QueryContext(r.Context(), q, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []tagAssignment{}
	for rows.Next() {
		var a tagAssignment
		if rows.Scan(&a.TagID, &a.TagName, &a.Color, &a.CategoryID, &a.CategoryName, &a.ObjectType, &a.ObjectID) == nil {
			out = append(out, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"assignments": out})
}

func (s *Server) handleAssignTag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TagID      string `json:"tag_id"`
		ObjectType string `json:"object_type"`
		ObjectID   string `json:"object_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.TagID == "" || req.ObjectType == "" || req.ObjectID == "" {
		writeError(w, http.StatusBadRequest, "tag_id, object_type, and object_id are required")
		return
	}
	// Enforce category cardinality (OR02): single-cardinality categories reject a second value.
	var catID, cardinality string
	err := s.db.QueryRowContext(r.Context(), `
		SELECT c.id, c.cardinality FROM tags t JOIN tag_categories c ON c.id = t.category_id WHERE t.id = ?
	`, req.TagID).Scan(&catID, &cardinality)
	if err != nil {
		writeError(w, http.StatusNotFound, "tag not found")
		return
	}
	if cardinality == "single" {
		var existing int
		_ = s.db.QueryRowContext(r.Context(), `
			SELECT COUNT(*) FROM object_tags ot
			JOIN tags t ON t.id = ot.tag_id
			WHERE ot.object_type = ? AND ot.object_id = ? AND t.category_id = ? AND ot.tag_id != ?
		`, req.ObjectType, req.ObjectID, catID, req.TagID).Scan(&existing)
		if existing > 0 {
			writeError(w, http.StatusConflict, "single-cardinality tag category already has a value assigned to this object; remove it first")
			return
		}
	}
	_, err = s.db.ExecContext(r.Context(),
		`INSERT OR IGNORE INTO object_tags (tag_id, object_type, object_id) VALUES (?, ?, ?)`,
		req.TagID, req.ObjectType, req.ObjectID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "assigned"})
}

func (s *Server) handleUnassignTag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TagID      string `json:"tag_id"`
		ObjectType string `json:"object_type"`
		ObjectID   string `json:"object_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	_, _ = s.db.ExecContext(r.Context(),
		`DELETE FROM object_tags WHERE tag_id = ? AND object_type = ? AND object_id = ?`,
		req.TagID, req.ObjectType, req.ObjectID,
	)
	writeJSON(w, http.StatusOK, map[string]string{"status": "unassigned"})
}

// --- Projects & Quotas (OR07, OR08) ---

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Name        string            `json:"name"`
		Description string            `json:"description"`
		Config      map[string]string `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "project name is required")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.CreateProject(r.Context(), req.Name, req.Description, req.Config); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "project.create", "project", hostID+"/"+req.Name, "success", map[string]any{"config": req.Config})
	writeJSON(w, http.StatusCreated, map[string]string{"status": "created"})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	var req struct {
		Description string            `json:"description"`
		Config      map[string]string `json:"config"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.UpdateProject(r.Context(), name, req.Description, req.Config); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "project.update", "project", hostID+"/"+name, "success", map[string]any{"config": req.Config})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	if name == "default" {
		writeError(w, http.StatusBadRequest, "cannot delete the default project")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.DeleteProject(r.Context(), name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "project.delete", "project", hostID+"/"+name, "success", nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Publish Instance as Image Template (IM02) ---

func (s *Server) handlePublishInstanceTemplate(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}
	var req struct {
		Alias       string `json:"alias"`
		Description string `json:"description"`
		Public      bool   `json:"public"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Alias) == "" {
		req.Alias = name + "-template"
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	task, _ := s.tasks.Create(r.Context(), hostID, actor, "instance.publish_template", project, "instance", name+" → "+req.Alias)
	op, err := conn.PublishInstanceAsImage(r.Context(), project, name, req.Alias, req.Description, req.Public)
	if err != nil {
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	go func(tID, oID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		if oID != "" {
			if _, wErr := conn.WaitOperation(ctx, oID); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, oID, "failed", wErr.Error())
				}
				return
			}
		}
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, "Published template alias "+req.Alias)
			s.tasks.Complete(ctx, tID, oID, "succeeded", "")
		}
		s.authSvc.RecordAudit(ctx, actor, "instance.publish_template", "image", hostID+"/"+req.Alias, "success", map[string]any{"source": name})
	}(func() string {
		if task != nil {
			return task.ID
		}
		return ""
	}(), opID)
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "alias": req.Alias})
}

// --- Guest File Transfer (GS06) ---

func (s *Server) handleReadInstanceFile(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	filePath := r.URL.Query().Get("path")
	if filePath == "" {
		filePath = "/etc"
	}
	download := r.URL.Query().Get("download") == "true"

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	raw, ftype, err := conn.ReadInstanceFile(r.Context(), project, name, filePath)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if ftype == "directory" {
		var env struct {
			Metadata []string `json:"metadata"`
		}
		_ = json.Unmarshal(raw, &env)
		if env.Metadata == nil {
			env.Metadata = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"type": "directory", "path": filePath, "entries": env.Metadata})
		return
	}
	if download {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, path.Base(filePath)))
		_, _ = w.Write(raw)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": "file", "path": filePath, "size": len(raw), "content": string(raw)})
}

func (s *Server) handleWriteInstanceFile(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	filePath := r.URL.Query().Get("path")
	mode := r.URL.Query().Get("mode")
	if filePath == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := conn.WriteInstanceFile(r.Context(), project, name, filePath, data, mode); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.file.write", "instance", hostID+"/"+name+":"+filePath, "success", map[string]any{"bytes": len(data)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "written", "bytes": len(data)})
}

// --- Bulk Actions (IN09) ---

func (s *Server) handleBulkInstanceAction(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Project   string   `json:"project"`
		Action    string   `json:"action"` // start, stop, restart, snapshot
		Instances []string `json:"instances"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if len(req.Instances) == 0 {
		writeError(w, http.StatusBadRequest, "at least one instance must be selected")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	type bulkOutcome struct {
		Instance string `json:"instance"`
		Status   string `json:"status"`
		Error    string `json:"error,omitempty"`
		TaskID   string `json:"task_id,omitempty"`
	}
	results := make([]bulkOutcome, 0, len(req.Instances))
	snapName := fmt.Sprintf("bulk-%s", time.Now().UTC().Format("20060102-1504"))

	for _, instName := range req.Instances {
		task, _ := s.tasks.Create(r.Context(), hostID, actor, "bulk."+req.Action, req.Project, "instance", instName)
		var opErr error
		switch req.Action {
		case "start", "stop", "restart":
			_, opErr = conn.UpdateInstanceState(r.Context(), req.Project, instName, req.Action, false, 30)
		case "snapshot":
			_, opErr = conn.CreateSnapshot(r.Context(), req.Project, instName, snapName, false, nil)
		default:
			opErr = fmt.Errorf("unsupported bulk action %q", req.Action)
		}
		tID := ""
		if task != nil {
			tID = task.ID
		}
		if opErr != nil {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, "", "failed", opErr.Error())
			}
			results = append(results, bulkOutcome{Instance: instName, Status: "failed", Error: opErr.Error(), TaskID: tID})
		} else {
			if task != nil {
				s.tasks.Complete(r.Context(), task.ID, "", "succeeded", "")
			}
			results = append(results, bulkOutcome{Instance: instName, Status: "succeeded", TaskID: tID})
		}
	}
	s.collector.PollHost(r.Context(), hostID)
	s.authSvc.RecordAudit(r.Context(), actor, "instance.bulk."+req.Action, "host", hostID, "success", map[string]any{"count": len(req.Instances)})
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
