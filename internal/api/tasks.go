package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
)

// TaskRecord represents a durable portal task linked to an Incus operation (OB01, OB02, AU06).
type TaskRecord struct {
	ID           string          `json:"id"`
	RequestID    string          `json:"request_id"`
	HostID       string          `json:"host_id"`
	OperationID  string          `json:"operation_id,omitempty"`
	UserID       *int64          `json:"user_id,omitempty"`
	Username     string          `json:"username"`
	Action       string          `json:"action"`
	Project      string          `json:"project"`
	TargetType   string          `json:"target_type"`
	TargetName   string          `json:"target_name"`
	Status       string          `json:"status"`
	Cancellable  bool            `json:"cancellable"`
	Progress     json.RawMessage `json:"progress"`
	ErrorMessage string          `json:"error_message,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	FinishedAt   *time.Time      `json:"finished_at,omitempty"`
}

// TaskStore persists durable tasks in SQLite so completed operations remain visible after Incus purges them.
type TaskStore struct {
	db *sql.DB
}

func NewTaskStore(db *sql.DB) *TaskStore {
	return &TaskStore{db: db}
}

func (ts *TaskStore) Create(ctx context.Context, hostID string, user *auth.User, action, project, targetType, targetName string) (*TaskRecord, error) {
	id, err := crypto.RandomHex(8)
	if err != nil {
		return nil, err
	}
	reqID, err := crypto.RandomHex(8)
	if err != nil {
		return nil, err
	}
	if project == "" {
		project = "default"
	}
	username := "system"
	var uid *int64
	if user != nil {
		username = user.Username
		v := user.ID
		uid = &v
	}

	now := time.Now().UTC()
	rec := &TaskRecord{
		ID:         "task-" + id,
		RequestID:  "req-" + reqID,
		HostID:     hostID,
		UserID:     uid,
		Username:   username,
		Action:     action,
		Project:    project,
		TargetType: targetType,
		TargetName: targetName,
		Status:     "running",
		Progress:   json.RawMessage(`{}`),
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	_, err = ts.db.ExecContext(ctx, `
		INSERT INTO tasks (id, request_id, host_id, user_id, username, action, project, target_type, target_name, status, progress_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, ?)
	`, rec.ID, rec.RequestID, rec.HostID, uid, rec.Username, rec.Action, rec.Project, rec.TargetType, rec.TargetName, rec.Status, now, now)
	if err != nil {
		return nil, err
	}
	return rec, nil
}

func (ts *TaskStore) SetOperationID(ctx context.Context, taskID, operationID string) {
	if taskID == "" || operationID == "" {
		return
	}
	_, _ = ts.db.ExecContext(ctx, `UPDATE tasks SET operation_id = ?, updated_at = ? WHERE id = ?`, operationID, time.Now().UTC(), taskID)
}

func (ts *TaskStore) UpdateProgress(ctx context.Context, taskID string, pct int, message string) {
	now := time.Now().UTC()
	payload, _ := json.Marshal(map[string]any{"pct": pct, "message": message})
	_, _ = ts.db.ExecContext(ctx, `
		UPDATE tasks
		SET progress_json = ?, updated_at = ?
		WHERE id = ?
	`, string(payload), now, taskID)
}

func (ts *TaskStore) Complete(ctx context.Context, taskID, operationID, status, errMsg string) {
	now := time.Now().UTC()
	_, _ = ts.db.ExecContext(ctx, `
		UPDATE tasks
		SET operation_id = ?, status = ?, error_message = ?, updated_at = ?, finished_at = ?
		WHERE id = ?
	`, operationID, status, errMsg, now, now, taskID)
}

func (ts *TaskStore) ListRecent(ctx context.Context, limit int) ([]TaskRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := ts.db.QueryContext(ctx, `
		SELECT id, request_id, host_id, operation_id, user_id, username, action, project,
		       target_type, target_name, status, cancellable, progress_json, error_message,
		       created_at, updated_at, finished_at
		FROM tasks
		ORDER BY created_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TaskRecord
	for rows.Next() {
		var r TaskRecord
		var uid sql.NullInt64
		var cancellable int
		var prog string
		var fin sql.NullTime
		if err := rows.Scan(&r.ID, &r.RequestID, &r.HostID, &r.OperationID, &uid, &r.Username,
			&r.Action, &r.Project, &r.TargetType, &r.TargetName, &r.Status, &cancellable,
			&prog, &r.ErrorMessage, &r.CreatedAt, &r.UpdatedAt, &fin); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.Int64
			r.UserID = &v
		}
		r.Cancellable = cancellable == 1
		r.Progress = json.RawMessage(prog)
		if fin.Valid {
			t := fin.Time
			r.FinishedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
