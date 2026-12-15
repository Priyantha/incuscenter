// Package auth implements user management, Argon2id authentication, server-side sessions,
// RBAC middleware, and audit logging.
package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/crypto"
)

const SessionCookieName = "incuscenter_session"

// Role defines the three RBAC tiers enforced by both API and UI.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
	RoleViewer   Role = "viewer"
)

// RoleLevel returns the privilege rank of a role.
func RoleLevel(r Role) int {
	switch r {
	case RoleAdmin:
		return 3
	case RoleOperator:
		return 2
	case RoleViewer:
		return 1
	default:
		return 0
	}
}

// ValidRole checks whether a role string is recognized.
func ValidRole(r Role) bool {
	return RoleLevel(r) > 0
}

// User represents a portal account (never includes password hash in JSON).
type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Role        Role       `json:"role"`
	IsActive    bool       `json:"is_active"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

// SessionInfo exposes active session metadata without revealing the token hash.
type SessionInfo struct {
	ID        string    `json:"id"`
	UserID    int64     `json:"user_id"`
	Username  string    `json:"username"`
	Role      Role      `json:"role"`
	IPAddress string    `json:"ip_address"`
	UserAgent string    `json:"user_agent"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Current   bool      `json:"current"`
}

// AuditEntry represents an immutable audit log record.
type AuditEntry struct {
	ID         int64           `json:"id"`
	Timestamp  time.Time       `json:"ts"`
	UserID     *int64          `json:"user_id,omitempty"`
	Username   string          `json:"username"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Details    json.RawMessage `json:"details"`
	Status     string          `json:"status"`
}

// Service manages users, sessions, and audit logs.
type Service struct {
	db           *sql.DB
	sessionTTL   time.Duration
	cookieSecure bool
}

// NewService creates an auth Service backed by SQLite.
func NewService(db *sql.DB, sessionTTL time.Duration, cookieSecure bool) *Service {
	return &Service{
		db:           db,
		sessionTTL:   sessionTTL,
		cookieSecure: cookieSecure,
	}
}

// HasUsers reports whether at least one user account exists (for first-time setup).
func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// CreateUser registers a new user with Argon2id hashing.
func (s *Service) CreateUser(ctx context.Context, username, displayName, password string, role Role) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	displayName = strings.TrimSpace(displayName)
	if username == "" {
		return nil, errors.New("username is required")
	}
	if displayName == "" {
		displayName = username
	}
	if !ValidRole(role) {
		return nil, fmt.Errorf("invalid role %q", role)
	}
	hash, err := crypto.HashPassword(password)
	if err != nil {
		return nil, err
	}

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, display_name, password_hash, role, is_active) VALUES (?, ?, ?, ?, 1)`,
		username, displayName, hash, string(role),
	)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	id, _ := res.LastInsertId()
	return s.GetUser(ctx, id)
}

// GetUser fetches a user by ID.
func (s *Service) GetUser(ctx context.Context, id int64) (*User, error) {
	var u User
	var role string
	var active int
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, role, is_active, created_at, last_login_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &role, &active, &u.CreatedAt, &lastLogin)
	if err != nil {
		return nil, err
	}
	u.Role = Role(role)
	u.IsActive = active == 1
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	return &u, nil
}

// ListUsers returns all users ordered by username.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, display_name, role, is_active, created_at, last_login_at FROM users ORDER BY username ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		var role string
		var active int
		var lastLogin sql.NullTime
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &role, &active, &u.CreatedAt, &lastLogin); err != nil {
			return nil, err
		}
		u.Role = Role(role)
		u.IsActive = active == 1
		if lastLogin.Valid {
			t := lastLogin.Time
			u.LastLoginAt = &t
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// UpdateUser updates role, active flag, display name, and optionally password.
func (s *Service) UpdateUser(ctx context.Context, id int64, displayName string, role Role, isActive bool, newPassword string) (*User, error) {
	if !ValidRole(role) {
		return nil, fmt.Errorf("invalid role %q", role)
	}
	activeInt := 0
	if isActive {
		activeInt = 1
	}
	if newPassword != "" {
		hash, err := crypto.HashPassword(newPassword)
		if err != nil {
			return nil, err
		}
		_, err = s.db.ExecContext(ctx,
			`UPDATE users SET display_name = ?, role = ?, is_active = ?, password_hash = ? WHERE id = ?`,
			strings.TrimSpace(displayName), string(role), activeInt, hash, id,
		)
		if err != nil {
			return nil, err
		}
	} else {
		_, err := s.db.ExecContext(ctx,
			`UPDATE users SET display_name = ?, role = ?, is_active = ? WHERE id = ?`,
			strings.TrimSpace(displayName), string(role), activeInt, id,
		)
		if err != nil {
			return nil, err
		}
	}
	if !isActive {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, id)
	}
	return s.GetUser(ctx, id)
}

// Authenticate verifies credentials and returns a newly created session token and user.
func (s *Service) Authenticate(ctx context.Context, username, password, ipAddr, userAgent string) (*User, string, string, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	var id int64
	var displayName, hash, role string
	var active int
	var createdAt time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT id, display_name, password_hash, role, is_active, created_at FROM users WHERE username = ?`, username,
	).Scan(&id, &displayName, &hash, &role, &active, &createdAt)
	if err != nil || active != 1 || !crypto.VerifyPassword(password, hash) {
		return nil, "", "", errors.New("invalid username or password")
	}

	sessionID, err := crypto.RandomHex(12)
	if err != nil {
		return nil, "", "", err
	}
	rawToken, err := crypto.RandomHex(32)
	if err != nil {
		return nil, "", "", err
	}
	expiresAt := time.Now().UTC().Add(s.sessionTTL)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, ip_address, user_agent) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, id, crypto.HashToken(rawToken), expiresAt, ipAddr, userAgent,
	)
	if err != nil {
		return nil, "", "", fmt.Errorf("create session: %w", err)
	}

	now := time.Now().UTC()
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, now, id)

	return &User{
		ID:          id,
		Username:    username,
		DisplayName: displayName,
		Role:        Role(role),
		IsActive:    true,
		CreatedAt:   createdAt,
		LastLoginAt: &now,
	}, rawToken, sessionID, nil
}

// IssueSession creates a new server-side session for an already-verified user (e.g. OIDC SSO).
func (s *Service) IssueSession(ctx context.Context, user *User, ipAddr, userAgent string) (string, string, error) {
	if user == nil || !user.IsActive {
		return "", "", errors.New("user is inactive")
	}
	sessionID, err := crypto.RandomHex(12)
	if err != nil {
		return "", "", err
	}
	rawToken, err := crypto.RandomHex(32)
	if err != nil {
		return "", "", err
	}
	expiresAt := time.Now().UTC().Add(s.sessionTTL)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, token_hash, expires_at, ip_address, user_agent) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, user.ID, crypto.HashToken(rawToken), expiresAt, ipAddr, userAgent,
	)
	if err != nil {
		return "", "", fmt.Errorf("create session: %w", err)
	}
	now := time.Now().UTC()
	_, _ = s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ? WHERE id = ?`, now, user.ID)
	return rawToken, sessionID, nil
}

// GetUserByUsername fetches a user by normalized username.
func (s *Service) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GetUser(ctx, id)
}

// ValidateSession looks up an active, non-expired session token.
func (s *Service) ValidateSession(ctx context.Context, rawToken string) (*User, string, error) {
	if rawToken == "" {
		return nil, "", errors.New("missing session token")
	}
	var sessionID string
	var u User
	var role string
	var active int
	var expiresAt time.Time
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT s.id, s.expires_at, u.id, u.username, u.display_name, u.role, u.is_active, u.created_at, u.last_login_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?
	`, crypto.HashToken(rawToken)).Scan(
		&sessionID, &expiresAt, &u.ID, &u.Username, &u.DisplayName, &role, &active, &u.CreatedAt, &lastLogin,
	)
	if err != nil {
		return nil, "", errors.New("invalid session")
	}
	if active != 1 || time.Now().UTC().After(expiresAt) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
		return nil, "", errors.New("session expired")
	}
	u.Role = Role(role)
	u.IsActive = true
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	return &u, sessionID, nil
}

// RevokeSession deletes a session by its ID.
func (s *Service) RevokeSession(ctx context.Context, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
	return err
}

// ListSessions returns all active non-expired sessions (AD04).
func (s *Service) ListSessions(ctx context.Context, currentSessionID string) ([]SessionInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.user_id, u.username, u.role, s.ip_address, s.user_agent, s.created_at, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.expires_at > CURRENT_TIMESTAMP
		ORDER BY s.created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SessionInfo
	for rows.Next() {
		var si SessionInfo
		var role string
		if err := rows.Scan(&si.ID, &si.UserID, &si.Username, &role, &si.IPAddress, &si.UserAgent, &si.CreatedAt, &si.ExpiresAt); err != nil {
			return nil, err
		}
		si.Role = Role(role)
		si.Current = si.ID == currentSessionID
		out = append(out, si)
	}
	return out, rows.Err()
}

// SetSessionCookie writes the HttpOnly session cookie to the response.
func (s *Service) SetSessionCookie(w http.ResponseWriter, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.sessionTTL.Seconds()),
	})
}

// ClearSessionCookie expires the session cookie in the browser.
func (s *Service) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// RecordAudit writes an immutable audit log entry (OB06).
func (s *Service) RecordAudit(ctx context.Context, user *User, action, targetType, targetID, status string, details any) {
	username := "anonymous"
	var userID any
	if user != nil {
		username = user.Username
		userID = user.ID
	}
	detailsJSON := "{}"
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			detailsJSON = string(b)
		}
	}
	_, _ = s.db.ExecContext(ctx,
		`INSERT INTO audit_logs (user_id, username, action, target_type, target_id, details_json, status) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		userID, username, action, targetType, targetID, detailsJSON, status,
	)
}

// ListAudit returns the most recent audit entries.
func (s *Service) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, ts, user_id, username, action, target_type, target_id, details_json, status FROM audit_logs ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var uid sql.NullInt64
		var raw string
		if err := rows.Scan(&e.ID, &e.Timestamp, &uid, &e.Username, &e.Action, &e.TargetType, &e.TargetID, &raw, &e.Status); err != nil {
			return nil, err
		}
		if uid.Valid {
			v := uid.Int64
			e.UserID = &v
		}
		e.Details = json.RawMessage(raw)
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

type ctxKey string

const (
	userCtxKey    ctxKey = "auth_user"
	sessionCtxKey ctxKey = "auth_session_id"
)

// UserFromContext retrieves the authenticated user from request context.
func UserFromContext(ctx context.Context) *User {
	u, _ := ctx.Value(userCtxKey).(*User)
	return u
}

// SessionIDFromContext retrieves the active session ID from request context.
func SessionIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(sessionCtxKey).(string)
	return id
}

// RequireRole wraps an http.HandlerFunc and enforces authentication and minimum RBAC role.
func (s *Service) RequireRole(minRole Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || cookie.Value == "" {
			writeAuthError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		user, sessionID, err := s.ValidateSession(r.Context(), cookie.Value)
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "session invalid or expired")
			return
		}
		if RoleLevel(user.Role) < RoleLevel(minRole) {
			s.RecordAudit(r.Context(), user, "rbac.denied", "http", r.Method+" "+r.URL.Path, "denied", map[string]string{
				"required_role": string(minRole),
				"actual_role":   string(user.Role),
			})
			writeAuthError(w, http.StatusForbidden, "insufficient permissions")
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		ctx = context.WithValue(ctx, sessionCtxKey, sessionID)
		next(w, r.WithContext(ctx))
	}
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
