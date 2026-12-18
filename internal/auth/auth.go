// Package auth implements user management, Argon2id authentication, server-side sessions,
// RBAC middleware, and audit logging.
package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/crypto"
)

const SessionCookieName = "incuscenter_session"

// Role defines the three RBAC tiers enforced by both API and UI.
type Role string

const (
	RoleAdmin       Role = "admin"
	RoleOperator    Role = "operator"
	RoleViewer      Role = "viewer"
	RoleTenantAdmin Role = "tenant_admin"
	RoleTenantUser  Role = "tenant_user"
)

// IsTenantRole reports whether the role is scoped to a single tenant (default-denied on global provider routes).
func IsTenantRole(r Role) bool {
	return r == RoleTenantAdmin || r == RoleTenantUser
}

// RoleLevel returns the privilege rank of a global provider role (tenant roles return 0 so they are denied by default on global routes).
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

// ValidRole checks whether a role string is recognized (provider or tenant).
func ValidRole(r Role) bool {
	return RoleLevel(r) > 0 || IsTenantRole(r)
}

// User represents a portal account (never includes password hash in JSON).
type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Email       string     `json:"email,omitempty"`
	Role        Role       `json:"role"`
	TenantID    *int64     `json:"tenant_id,omitempty"`
	IsActive    bool       `json:"is_active"`
	TOTPEnabled bool       `json:"totp_enabled"`
	OIDCSub     string     `json:"oidc_sub,omitempty"`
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

// AuditEntry represents an immutable, hash-chained audit log record.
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
	PrevHash   string          `json:"prev_hash,omitempty"`
	EntryHash  string          `json:"entry_hash,omitempty"`
}

// AuditChainReport summarizes cryptographic tamper-evidence verification across audit_logs.
type AuditChainReport struct {
	Valid             bool   `json:"valid"`
	CheckedRows       int    `json:"checked_rows"`
	LegacyUnhashed    int    `json:"legacy_unhashed"`
	FirstBrokenID     int64  `json:"first_broken_id,omitempty"`
	FailureReason     string `json:"failure_reason,omitempty"`
	TipHash           string `json:"tip_hash,omitempty"`
	VerifiedAtRFC3339 string `json:"verified_at"`
}

// ErrLoginThrottled is returned when a username+IP pair exceeds the failed login limit.
var ErrLoginThrottled = errors.New("too many failed login attempts; please try again later")

const (
	maxLoginFailures     = 5
	loginFailureWindow   = 10 * time.Minute
	loginLockoutDuration = 5 * time.Minute
)

type loginAttemptState struct {
	failures    int
	firstFailed time.Time
	lockedUntil time.Time
}

// Service manages users, sessions, and audit logs.
type Service struct {
	db            *sql.DB
	sessionTTL    time.Duration
	cookieSecure  bool
	loginMu       sync.Mutex
	loginAttempts map[string]*loginAttemptState
	auditMu       sync.Mutex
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

	var id int64
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO users (username, display_name, password_hash, role, is_active) VALUES (?, ?, ?, ?, 1) RETURNING id`,
		username, displayName, hash, string(role),
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	return s.GetUser(ctx, id)
}

// CreateTenantUser registers a tenant-scoped account bound to tenantID.
func (s *Service) CreateTenantUser(ctx context.Context, username, displayName, email, password string, role Role, tenantID int64) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	displayName = strings.TrimSpace(displayName)
	email = strings.TrimSpace(strings.ToLower(email))
	if username == "" {
		return nil, errors.New("username is required")
	}
	if displayName == "" {
		displayName = username
	}
	if !IsTenantRole(role) {
		return nil, fmt.Errorf("invalid tenant role %q", role)
	}
	if tenantID <= 0 {
		return nil, errors.New("tenant_id is required")
	}
	hash, err := crypto.HashPassword(password)
	if err != nil {
		return nil, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx,
		`INSERT INTO users (username, display_name, email, password_hash, role, tenant_id, is_active) VALUES (?, ?, ?, ?, ?, ?, 1) RETURNING id`,
		username, displayName, email, hash, string(role), tenantID,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create tenant user: %w", err)
	}
	return s.GetUser(ctx, id)
}

// GetUser fetches a user by ID.
func (s *Service) GetUser(ctx context.Context, id int64) (*User, error) {
	var u User
	var role string
	var active, totpEnabled int
	var tenantID sql.NullInt64
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, COALESCE(email, ''), role, tenant_id, is_active, COALESCE(totp_enabled, 0), created_at, last_login_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &tenantID, &active, &totpEnabled, &u.CreatedAt, &lastLogin)
	if err != nil {
		return nil, err
	}
	u.Role = Role(role)
	u.IsActive = active == 1
	u.TOTPEnabled = totpEnabled == 1
	if tenantID.Valid {
		tid := tenantID.Int64
		u.TenantID = &tid
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	return &u, nil
}

// ListUsers returns all users ordered by username.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, display_name, COALESCE(email, ''), role, tenant_id, is_active, COALESCE(totp_enabled, 0), COALESCE(oidc_sub, ''), created_at, last_login_at FROM users ORDER BY username ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		var role string
		var active, totpEnabled int
		var tenantID sql.NullInt64
		var lastLogin sql.NullTime
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &tenantID, &active, &totpEnabled, &u.OIDCSub, &u.CreatedAt, &lastLogin); err != nil {
			return nil, err
		}
		u.Role = Role(role)
		u.IsActive = active == 1
		u.TOTPEnabled = totpEnabled == 1
		if tenantID.Valid {
			tid := tenantID.Int64
			u.TenantID = &tid
		}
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

// VerifyCredentials checks username and password without issuing a session.
func (s *Service) VerifyCredentials(ctx context.Context, username, password string) (*User, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	var id int64
	var displayName, email, hash, role string
	var active, totpEnabled int
	var tenantID sql.NullInt64
	var createdAt time.Time
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, display_name, COALESCE(email, ''), password_hash, role, tenant_id, is_active, COALESCE(totp_enabled, 0), created_at, last_login_at FROM users WHERE username = ?`, username,
	).Scan(&id, &displayName, &email, &hash, &role, &tenantID, &active, &totpEnabled, &createdAt, &lastLogin)
	candidateHash := hash
	if err != nil || candidateHash == "" {
		candidateHash = crypto.DummyPasswordHash()
	}
	pwOK := crypto.VerifyPassword(password, candidateHash)
	if err != nil || active != 1 || !pwOK {
		return nil, errors.New("invalid username or password")
	}
	u := &User{
		ID:          id,
		Username:    username,
		DisplayName: displayName,
		Email:       email,
		Role:        Role(role),
		IsActive:    true,
		TOTPEnabled: totpEnabled == 1,
		CreatedAt:   createdAt,
	}
	if tenantID.Valid {
		tid := tenantID.Int64
		u.TenantID = &tid
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	return u, nil
}

// throttleKey normalizes username + IP for per-account+IP rate limiting without user enumeration.
func throttleKey(username, ipAddr string) string {
	return strings.TrimSpace(strings.ToLower(username)) + "|" + strings.TrimSpace(ipAddr)
}

// CheckLoginThrottle returns whether the username+IP pair is currently locked out and the remaining duration.
func (s *Service) CheckLoginThrottle(username, ipAddr string) (bool, time.Duration) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginAttempts == nil {
		return false, 0
	}
	st, ok := s.loginAttempts[throttleKey(username, ipAddr)]
	if !ok {
		return false, 0
	}
	now := time.Now()
	if !st.lockedUntil.IsZero() && now.Before(st.lockedUntil) {
		return true, time.Until(st.lockedUntil)
	}
	if !st.lockedUntil.IsZero() && now.After(st.lockedUntil) {
		delete(s.loginAttempts, throttleKey(username, ipAddr))
	}
	return false, 0
}

// RecordLoginFailure increments the failed login counter for username+IP and triggers lockout when maxLoginFailures is reached.
func (s *Service) RecordLoginFailure(username, ipAddr string) (bool, int) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginAttempts == nil {
		s.loginAttempts = make(map[string]*loginAttemptState)
	}
	key := throttleKey(username, ipAddr)
	now := time.Now()
	// Bound memory under username-spray attacks by sweeping expired entries.
	if len(s.loginAttempts) > 128 {
		for k, v := range s.loginAttempts {
			if (v.lockedUntil.IsZero() && now.Sub(v.firstFailed) > loginFailureWindow) ||
				(!v.lockedUntil.IsZero() && now.After(v.lockedUntil)) {
				delete(s.loginAttempts, k)
			}
		}
	}
	st, ok := s.loginAttempts[key]
	if !ok || now.Sub(st.firstFailed) > loginFailureWindow {
		st = &loginAttemptState{failures: 0, firstFailed: now}
		s.loginAttempts[key] = st
	}
	st.failures++
	lockedNow := false
	if st.failures >= maxLoginFailures {
		st.lockedUntil = now.Add(loginLockoutDuration)
		lockedNow = true
	}
	return lockedNow, st.failures
}

// ResetLoginThrottle clears failed login history after a successful authentication.
func (s *Service) ResetLoginThrottle(username, ipAddr string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginAttempts != nil {
		delete(s.loginAttempts, throttleKey(username, ipAddr))
	}
}

// CookieSecure reports whether session and auth cookies should carry the Secure attribute.
func (s *Service) CookieSecure() bool {
	return s.cookieSecure
}

// GetUserByOIDCSub resolves an active user bound explicitly to the given OIDC subject identifier.
func (s *Service) GetUserByOIDCSub(ctx context.Context, sub string) (*User, error) {
	sub = strings.TrimSpace(sub)
	if sub == "" {
		return nil, sql.ErrNoRows
	}
	var id int64
	var username, displayName, role string
	var active int
	var createdAt time.Time
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, role, is_active, created_at, last_login_at FROM users WHERE oidc_sub = ?`, sub,
	).Scan(&id, &username, &displayName, &role, &active, &createdAt, &lastLogin)
	if err != nil {
		return nil, err
	}
	u := &User{
		ID: id, Username: username, DisplayName: displayName,
		Role: Role(role), IsActive: active == 1, CreatedAt: createdAt,
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	return u, nil
}

// ErrOIDCSubTaken is returned when an OIDC subject is already bound to a different user.
var ErrOIDCSubTaken = errors.New("oidc_sub is already linked to another user")

// SetUserOIDCSub binds userID to sub. An empty sub clears the binding.
// The subject must not already belong to another user.
func (s *Service) SetUserOIDCSub(ctx context.Context, userID int64, sub string) error {
	sub = strings.TrimSpace(sub)
	if sub != "" {
		var other int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM users WHERE oidc_sub = ? AND id != ?`, sub, userID).Scan(&other)
		if err == nil {
			return ErrOIDCSubTaken
		}
		if err != nil && err != sql.ErrNoRows {
			return err
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE users SET oidc_sub = ? WHERE id = ?`, sub, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Authenticate verifies credentials and returns a newly created session token and user.
func (s *Service) Authenticate(ctx context.Context, username, password, ipAddr, userAgent string) (*User, string, string, error) {
	username = strings.TrimSpace(strings.ToLower(username))
	if locked, _ := s.CheckLoginThrottle(username, ipAddr); locked {
		s.RecordAudit(ctx, nil, "auth.login.throttled", "user", username, "throttled", map[string]string{"ip": ipAddr})
		return nil, "", "", ErrLoginThrottled
	}
	var id int64
	var displayName, hash, role string
	var active int
	var createdAt time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT id, display_name, password_hash, role, is_active, created_at FROM users WHERE username = ?`, username,
	).Scan(&id, &displayName, &hash, &role, &active, &createdAt)
	candidateHash := hash
	if err != nil || candidateHash == "" {
		candidateHash = crypto.DummyPasswordHash()
	}
	pwOK := crypto.VerifyPassword(password, candidateHash)
	if err != nil || active != 1 || !pwOK {
		lockedNow, count := s.RecordLoginFailure(username, ipAddr)
		if lockedNow {
			s.RecordAudit(ctx, nil, "auth.login.lockout", "user", username, "throttled", map[string]any{"ip": ipAddr, "failures": count})
		}
		return nil, "", "", errors.New("invalid username or password")
	}
	s.ResetLoginThrottle(username, ipAddr)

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
	var active, totpEnabled int
	var tenantID sql.NullInt64
	var expiresAt time.Time
	var lastLogin sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT s.id, s.expires_at, u.id, u.username, u.display_name, COALESCE(u.email, ''), u.role, u.tenant_id, u.is_active, COALESCE(u.totp_enabled, 0), u.created_at, u.last_login_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?
	`, crypto.HashToken(rawToken)).Scan(
		&sessionID, &expiresAt, &u.ID, &u.Username, &u.DisplayName, &u.Email, &role, &tenantID, &active, &totpEnabled, &u.CreatedAt, &lastLogin,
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
	u.TOTPEnabled = totpEnabled == 1
	if tenantID.Valid {
		tid := tenantID.Int64
		u.TenantID = &tid
	}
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
// ComputeAuditHash deterministically hashes an audit record chained to prevHash.
func ComputeAuditHash(prevHash, username, action, targetType, targetID, detailsJSON, status string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s", prevHash, username, action, targetType, targetID, detailsJSON, status)
	return hex.EncodeToString(h.Sum(nil))
}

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

	s.auditMu.Lock()
	defer s.auditMu.Unlock()

	var prevHash string
	_ = s.db.QueryRowContext(ctx, `SELECT entry_hash FROM audit_logs WHERE entry_hash != '' ORDER BY id DESC LIMIT 1`).Scan(&prevHash)
	if prevHash == "" {
		prevHash = "GENESIS"
	}
	entryHash := ComputeAuditHash(prevHash, username, action, targetType, targetID, detailsJSON, status)

	_, _ = s.db.ExecContext(ctx,
		`INSERT INTO audit_logs (user_id, username, action, target_type, target_id, details_json, status, prev_hash, entry_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		userID, username, action, targetType, targetID, detailsJSON, status, prevHash, entryHash,
	)
}

// VerifyAuditChain walks all hashed audit_logs rows in ID order and verifies every SHA-256 chain link.
func (s *Service) VerifyAuditChain(ctx context.Context) (*AuditChainReport, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, action, target_type, target_id, details_json, status, COALESCE(prev_hash,''), COALESCE(entry_hash,'') FROM audit_logs ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	rep := &AuditChainReport{
		Valid:             true,
		VerifiedAtRFC3339: time.Now().UTC().Format(time.RFC3339),
	}
	expectedPrev := "GENESIS"

	for rows.Next() {
		var id int64
		var username, action, targetType, targetID, detailsJSON, status, prevHash, entryHash string
		if err := rows.Scan(&id, &username, &action, &targetType, &targetID, &detailsJSON, &status, &prevHash, &entryHash); err != nil {
			return nil, err
		}
		if entryHash == "" {
			rep.LegacyUnhashed++
			continue
		}
		rep.CheckedRows++
		if prevHash != expectedPrev {
			rep.Valid = false
			rep.FirstBrokenID = id
			rep.FailureReason = fmt.Sprintf("broken chain link at audit id %d: prev_hash mismatch (expected %.12s…, got %.12s…)", id, expectedPrev, prevHash)
			return rep, nil
		}
		recomputed := ComputeAuditHash(prevHash, username, action, targetType, targetID, detailsJSON, status)
		if recomputed != entryHash {
			rep.Valid = false
			rep.FirstBrokenID = id
			rep.FailureReason = fmt.Sprintf("tampered record detected at audit id %d: entry_hash mismatch", id)
			return rep, nil
		}
		expectedPrev = entryHash
		rep.TipHash = entryHash
	}
	return rep, nil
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

func (s *Service) authenticateRequest(w http.ResponseWriter, r *http.Request) (*User, string, bool) {
	if authHdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		rawTok := strings.TrimSpace(authHdr[7:])
		user, sessionID, err := s.ValidateAPIToken(r.Context(), rawTok)
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "API token invalid or expired")
			return nil, "", false
		}
		return user, sessionID, true
	}
	cookie, cErr := r.Cookie(SessionCookieName)
	if cErr != nil || cookie.Value == "" {
		writeAuthError(w, http.StatusUnauthorized, "authentication required")
		return nil, "", false
	}
	user, sessionID, err := s.ValidateSession(r.Context(), cookie.Value)
	if err != nil {
		writeAuthError(w, http.StatusUnauthorized, "session invalid or expired")
		return nil, "", false
	}
	return user, sessionID, true
}

// RequireAuthenticated allows any active authenticated user (provider or tenant).
func (s *Service) RequireAuthenticated(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, sessionID, ok := s.authenticateRequest(w, r)
		if !ok {
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		ctx = context.WithValue(ctx, sessionCtxKey, sessionID)
		next(w, r.WithContext(ctx))
	}
}

// RequireRole wraps an http.HandlerFunc and enforces authentication and minimum global provider RBAC role.
// Tenant roles are denied by default (RoleLevel == 0) to guarantee zero-leak isolation.
func (s *Service) RequireRole(minRole Role, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, sessionID, ok := s.authenticateRequest(w, r)
		if !ok {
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

// RequireTenantOrRole permits either a global role >= minGlobalRole OR a tenant role (optionally restricted to tenant_admin).
func (s *Service) RequireTenantOrRole(minGlobalRole Role, tenantAdminOnly bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, sessionID, ok := s.authenticateRequest(w, r)
		if !ok {
			return
		}
		allowed := RoleLevel(user.Role) >= RoleLevel(minGlobalRole)
		if !allowed && IsTenantRole(user.Role) && user.TenantID != nil && *user.TenantID > 0 {
			if !tenantAdminOnly || user.Role == RoleTenantAdmin {
				allowed = true
			}
		}
		if !allowed {
			s.RecordAudit(r.Context(), user, "rbac.denied", "http", r.Method+" "+r.URL.Path, "denied", map[string]string{
				"required_role": string(minGlobalRole),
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

// APITokenInfo describes a stored scoped API token without ever exposing its secret value (ID10).
type APITokenInfo struct {
	ID         string     `json:"id"`
	UserID     int64      `json:"user_id"`
	Username   string     `json:"username"`
	Name       string     `json:"name"`
	Role       Role       `json:"role"`
	Prefix     string     `json:"token_prefix"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

func (s *Service) CreateAPIToken(ctx context.Context, owner *User, name string, role Role, expiresInDays int) (string, *APITokenInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, errors.New("token name is required")
	}
	if !ValidRole(role) {
		return "", nil, errors.New("invalid role")
	}
	if RoleLevel(role) > RoleLevel(owner.Role) {
		return "", nil, errors.New("cannot create token with higher role than your own")
	}
	secretHex, err := crypto.RandomHex(24)
	if err != nil {
		return "", nil, err
	}
	rawToken := "ic_" + secretHex
	prefix := rawToken[:10]
	hashBytes := sha256.Sum256([]byte(rawToken))
	hash := hex.EncodeToString(hashBytes[:])
	idHex, _ := crypto.RandomHex(6)
	id := "tok-" + idHex

	var exp *time.Time
	if expiresInDays > 0 {
		t := time.Now().UTC().Add(time.Duration(expiresInDays) * 24 * time.Hour)
		exp = &t
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO api_tokens (id, user_id, name, role, token_prefix, token_hash, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, id, owner.ID, name, string(role), prefix, hash, exp)
	if err != nil {
		return "", nil, err
	}
	return rawToken, &APITokenInfo{
		ID:        id,
		UserID:    owner.ID,
		Username:  owner.Username,
		Name:      name,
		Role:      role,
		Prefix:    prefix,
		ExpiresAt: exp,
		CreatedAt: time.Now().UTC(),
	}, nil
}

func (s *Service) ValidateAPIToken(ctx context.Context, rawToken string) (*User, string, error) {
	if rawToken == "" {
		return nil, "", errors.New("empty token")
	}
	hashBytes := sha256.Sum256([]byte(rawToken))
	hash := hex.EncodeToString(hashBytes[:])
	var tokID, tokRole string
	var exp sql.NullTime
	var u User
	var activeInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.role, t.expires_at, u.id, u.username, u.display_name, u.is_active
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ?
	`, hash).Scan(&tokID, &tokRole, &exp, &u.ID, &u.Username, &u.DisplayName, &activeInt)
	if err != nil {
		return nil, "", errors.New("invalid token")
	}
	if activeInt == 0 {
		return nil, "", errors.New("account disabled")
	}
	if exp.Valid && time.Now().UTC().After(exp.Time) {
		return nil, "", errors.New("token expired")
	}
	u.Role = Role(tokRole)
	u.IsActive = true
	_, _ = s.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = CURRENT_TIMESTAMP WHERE id = ?`, tokID)
	return &u, "token:" + tokID, nil
}

func (s *Service) ListAPITokens(ctx context.Context) ([]APITokenInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.user_id, u.username, t.name, t.role, t.token_prefix, t.expires_at, t.last_used_at, t.created_at
		FROM api_tokens t JOIN users u ON u.id = t.user_id
		ORDER BY t.created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APITokenInfo{}
	for rows.Next() {
		var ti APITokenInfo
		var roleStr string
		var exp, last sql.NullTime
		if rows.Scan(&ti.ID, &ti.UserID, &ti.Username, &ti.Name, &roleStr, &ti.Prefix, &exp, &last, &ti.CreatedAt) == nil {
			ti.Role = Role(roleStr)
			if exp.Valid {
				ti.ExpiresAt = &exp.Time
			}
			if last.Valid {
				ti.LastUsedAt = &last.Time
			}
			out = append(out, ti)
		}
	}
	return out, nil
}

func (s *Service) RevokeAPIToken(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = ?`, id)
	return err
}

func writeAuthError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// HasObjectRole evaluates whether user satisfies minRole on (hostID, project) by combining their global role
// with any explicit per-host / per-project RBAC overrides in user_grants.
func (s *Service) HasObjectRole(ctx context.Context, user *User, hostID, project string, minRole Role) bool {
	if user == nil || !user.IsActive {
		return false
	}
	if RoleLevel(user.Role) >= RoleLevel(minRole) {
		return true
	}
	if project == "" {
		project = "default"
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT role FROM user_grants
		WHERE user_id = ? AND (host_id = ? OR host_id = '*') AND (project = ? OR project = '*')
	`, user.ID, hostID, project)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var granted string
		if rows.Scan(&granted) == nil && RoleLevel(Role(granted)) >= RoleLevel(minRole) {
			return true
		}
	}
	return false
}
