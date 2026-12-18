package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
)

const settingRequireTOTPLocal = "require_totp_local"

func (s *Server) registerPhase24Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login/totp", s.handleLoginTOTP)
	mux.HandleFunc("GET /api/v1/auth/totp/status", s.authSvc.RequireAuthenticated(s.handleTOTPStatus))
	mux.HandleFunc("POST /api/v1/auth/totp/enroll/start", s.authSvc.RequireAuthenticated(s.handleTOTPEnrollStart))
	mux.HandleFunc("POST /api/v1/auth/totp/enroll/confirm", s.authSvc.RequireAuthenticated(s.handleTOTPEnrollConfirm))
	mux.HandleFunc("POST /api/v1/auth/totp/disable", s.authSvc.RequireAuthenticated(s.handleTOTPDisable))
	mux.HandleFunc("POST /api/v1/auth/totp/recovery-codes/regenerate", s.authSvc.RequireAuthenticated(s.handleTOTPRegenerateRecovery))
	mux.HandleFunc("GET /api/v1/auth/totp/policy", s.authSvc.RequireRole(auth.RoleAdmin, s.handleGetTOTPPolicy))
	mux.HandleFunc("PUT /api/v1/auth/totp/policy", s.authSvc.RequireRole(auth.RoleAdmin, s.handleUpdateTOTPPolicy))
	mux.HandleFunc("POST /api/v1/users/{id}/totp/reset", s.authSvc.RequireRole(auth.RoleAdmin, s.handleAdminResetUserTOTP))
}

func (s *Server) isTOTPRequiredLocal(ctx context.Context) bool {
	var val string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, settingRequireTOTPLocal).Scan(&val); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(val), "true") || val == "1"
}

func (s *Server) createTOTPChallenge(ctx context.Context, userID int64, purpose, pendingSecret, ipAddr string, ttl time.Duration) (string, error) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM totp_challenges WHERE expires_at < CURRENT_TIMESTAMP`)
	rawToken, err := crypto.RandomHex(24)
	if err != nil {
		return "", err
	}
	encSecret := ""
	if pendingSecret != "" {
		encSecret, err = s.vault.Encrypt([]byte(pendingSecret))
		if err != nil {
			return "", err
		}
	}
	expiresAt := time.Now().UTC().Add(ttl)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO totp_challenges (token_hash, user_id, purpose, pending_secret_enc, expires_at, ip_address) VALUES (?, ?, ?, ?, ?, ?)`,
		crypto.HashToken(rawToken), userID, purpose, encSecret, expiresAt, ipAddr,
	)
	if err != nil {
		return "", err
	}
	return rawToken, nil
}

func (s *Server) storeUserRecoveryCodes(ctx context.Context, userID int64, hashes []string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM user_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, h := range hashes {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO user_recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, h); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) verifyUserTOTPOrRecovery(ctx context.Context, userID int64, code string) (verified bool, usedRecovery bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return false, false
	}
	var encSecret string
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(totp_secret_enc, '') FROM users WHERE id = ? AND totp_enabled = 1`, userID).Scan(&encSecret); err == nil && encSecret != "" {
		if secret, err := s.vault.Decrypt(encSecret); err == nil {
			if auth.VerifyTOTPCode(string(secret), code, time.Now().UTC()) {
				return true, false
			}
		}
	}
	// Try single-use recovery code.
	hash := auth.HashRecoveryCode(code)
	var recID int64
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM user_recovery_codes WHERE user_id = ? AND code_hash = ? AND used_at IS NULL LIMIT 1`,
		userID, hash,
	).Scan(&recID)
	if err == nil && recID > 0 {
		_, _ = s.db.ExecContext(ctx, `UPDATE user_recovery_codes SET used_at = CURRENT_TIMESTAMP WHERE id = ?`, recID)
		return true, true
	}
	return false, false
}

// handleLoginTOTP completes the 2nd factor login step (verify existing TOTP/recovery code, or forced initial enrollment).
func (s *Server) handleLoginTOTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChallengeToken string `json:"challenge_token"`
		Code           string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.ChallengeToken = strings.TrimSpace(req.ChallengeToken)
	req.Code = strings.TrimSpace(req.Code)
	if req.ChallengeToken == "" || req.Code == "" {
		writeError(w, http.StatusBadRequest, "challenge_token and code are required")
		return
	}

	tokenHash := crypto.HashToken(req.ChallengeToken)
	var userID int64
	var purpose, pendingSecretEnc string
	var expiresAt time.Time
	err := s.db.QueryRowContext(r.Context(),
		`SELECT user_id, purpose, pending_secret_enc, expires_at FROM totp_challenges WHERE token_hash = ?`,
		tokenHash,
	).Scan(&userID, &purpose, &pendingSecretEnc, &expiresAt)
	if err != nil || time.Now().UTC().After(expiresAt) {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)
		writeError(w, http.StatusUnauthorized, "2FA session expired; please sign in again")
		return
	}

	user, err := s.authSvc.GetUser(r.Context(), userID)
	if err != nil || !user.IsActive {
		writeError(w, http.StatusUnauthorized, "user is inactive")
		return
	}

	ip := clientIP(r)
	totpThrottleID := "totp:" + user.Username
	if locked, retryAfter := s.authSvc.CheckLoginThrottle(totpThrottleID, ip); locked {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)
		s.authSvc.RecordAudit(r.Context(), user, "auth.login.totp.throttled", "user", user.Username, "throttled", map[string]string{"ip": ip})
		w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, auth.ErrLoginThrottled.Error())
		return
	}

	var generatedRecovery []string
	usedRecovery := false

	if purpose == "enroll" {
		secret, err := s.vault.Decrypt(pendingSecretEnc)
		if err != nil || !auth.VerifyTOTPCode(string(secret), req.Code, time.Now().UTC()) {
			lockedNow, failCount := s.authSvc.RecordLoginFailure(totpThrottleID, ip)
			s.authSvc.RecordAudit(r.Context(), user, "auth.totp.enroll", "user", user.Username, "failed", map[string]any{"ip": ip, "failures": failCount, "locked": lockedNow})
			if lockedNow {
				_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)
				w.Header().Set("Retry-After", "300")
				writeError(w, http.StatusTooManyRequests, auth.ErrLoginThrottled.Error())
				return
			}
			writeError(w, http.StatusUnauthorized, "invalid verification code")
			return
		}
		if _, err := s.db.ExecContext(r.Context(),
			`UPDATE users SET totp_enabled = 1, totp_secret_enc = ?, totp_enrolled_at = CURRENT_TIMESTAMP WHERE id = ?`,
			pendingSecretEnc, userID,
		); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		plain, hashes, err := auth.GenerateRecoveryCodes(8)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.storeUserRecoveryCodes(r.Context(), userID, hashes); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		generatedRecovery = plain
		user.TOTPEnabled = true
		s.authSvc.RecordAudit(r.Context(), user, "auth.totp.enroll", "user", user.Username, "success", map[string]any{"forced": true})
	} else {
		ok, rec := s.verifyUserTOTPOrRecovery(r.Context(), userID, req.Code)
		if !ok {
			lockedNow, failCount := s.authSvc.RecordLoginFailure(totpThrottleID, ip)
			s.authSvc.RecordAudit(r.Context(), user, "auth.login.totp", "user", user.Username, "failed", map[string]any{"ip": ip, "failures": failCount, "locked": lockedNow})
			if lockedNow {
				_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)
				w.Header().Set("Retry-After", "300")
				writeError(w, http.StatusTooManyRequests, auth.ErrLoginThrottled.Error())
				return
			}
			writeError(w, http.StatusUnauthorized, "invalid authenticator or recovery code")
			return
		}
		usedRecovery = rec
	}

	s.authSvc.ResetLoginThrottle(totpThrottleID, ip)
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)
	token, _, err := s.authSvc.IssueSession(r.Context(), user, clientIP(r), r.UserAgent())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.SetSessionCookie(w, token)
	s.authSvc.RecordAudit(r.Context(), user, "auth.login", "user", user.Username, "success", map[string]any{
		"ip":            clientIP(r),
		"totp":          true,
		"used_recovery": usedRecovery,
	})
	resp := map[string]any{"user": user}
	if len(generatedRecovery) > 0 {
		resp["recovery_codes"] = generatedRecovery
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTOTPStatus(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	var remaining int
	_ = s.db.QueryRowContext(r.Context(),
		`SELECT COUNT(*) FROM user_recovery_codes WHERE user_id = ? AND used_at IS NULL`, user.ID,
	).Scan(&remaining)
	var enrolledAt sql.NullTime
	_ = s.db.QueryRowContext(r.Context(), `SELECT totp_enrolled_at FROM users WHERE id = ?`, user.ID).Scan(&enrolledAt)
	resp := map[string]any{
		"totp_enabled":             user.TOTPEnabled,
		"recovery_codes_remaining": remaining,
		"require_totp_local":       s.isTOTPRequiredLocal(r.Context()),
	}
	if enrolledAt.Valid {
		resp["enrolled_at"] = enrolledAt.Time
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTOTPEnrollStart(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	challengeToken, err := s.createTOTPChallenge(r.Context(), user.ID, "enroll", secret, clientIP(r), 10*time.Minute)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge_token": challengeToken,
		"secret":          secret,
		"otpauth_uri":     auth.BuildOTPAuthURI(auth.TOTPIssuer, user.Username, secret),
	})
}

func (s *Server) handleTOTPEnrollConfirm(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	var req struct {
		ChallengeToken string `json:"challenge_token"`
		Code           string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	tokenHash := crypto.HashToken(strings.TrimSpace(req.ChallengeToken))
	var userID int64
	var pendingSecretEnc string
	var expiresAt time.Time
	err := s.db.QueryRowContext(r.Context(),
		`SELECT user_id, pending_secret_enc, expires_at FROM totp_challenges WHERE token_hash = ? AND purpose = 'enroll'`,
		tokenHash,
	).Scan(&userID, &pendingSecretEnc, &expiresAt)
	if err != nil || userID != user.ID || time.Now().UTC().After(expiresAt) {
		writeError(w, http.StatusBadRequest, "enrollment session expired; please restart 2FA setup")
		return
	}
	secret, err := s.vault.Decrypt(pendingSecretEnc)
	if err != nil || !auth.VerifyTOTPCode(string(secret), req.Code, time.Now().UTC()) {
		writeError(w, http.StatusBadRequest, "invalid 6-digit verification code")
		return
	}
	if _, err := s.db.ExecContext(r.Context(),
		`UPDATE users SET totp_enabled = 1, totp_secret_enc = ?, totp_enrolled_at = CURRENT_TIMESTAMP WHERE id = ?`,
		pendingSecretEnc, user.ID,
	); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM totp_challenges WHERE token_hash = ?`, tokenHash)

	plain, hashes, err := auth.GenerateRecoveryCodes(8)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.storeUserRecoveryCodes(r.Context(), user.ID, hashes); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), user, "auth.totp.enroll", "user", user.Username, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"totp_enabled":   true,
		"recovery_codes": plain,
	})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	if s.isTOTPRequiredLocal(r.Context()) && user.Role != auth.RoleAdmin {
		writeError(w, http.StatusForbidden, "2FA is required by administrator policy")
		return
	}
	var req struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	verified := false
	if strings.TrimSpace(req.Code) != "" {
		verified, _ = s.verifyUserTOTPOrRecovery(r.Context(), user.ID, req.Code)
	}
	if !verified && req.Password != "" {
		if _, err := s.authSvc.VerifyCredentials(r.Context(), user.Username, req.Password); err == nil {
			verified = true
		}
	}
	if !verified {
		writeError(w, http.StatusUnauthorized, "valid 2FA code or current password required")
		return
	}
	_, _ = s.db.ExecContext(r.Context(),
		`UPDATE users SET totp_enabled = 0, totp_secret_enc = '', totp_enrolled_at = NULL WHERE id = ?`, user.ID,
	)
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM user_recovery_codes WHERE user_id = ?`, user.ID)
	s.authSvc.RecordAudit(r.Context(), user, "auth.totp.disable", "user", user.Username, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"totp_enabled": false})
}

func (s *Server) handleTOTPRegenerateRecovery(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	if !user.TOTPEnabled {
		writeError(w, http.StatusBadRequest, "2FA is not enabled")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ok, _ := s.verifyUserTOTPOrRecovery(r.Context(), user.ID, req.Code)
	if !ok {
		writeError(w, http.StatusUnauthorized, "valid authenticator code required")
		return
	}
	plain, hashes, err := auth.GenerateRecoveryCodes(8)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.storeUserRecoveryCodes(r.Context(), user.ID, hashes); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), user, "auth.totp.recovery_regenerate", "user", user.Username, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": plain})
}

func (s *Server) handleGetTOTPPolicy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"require_totp_local": s.isTOTPRequiredLocal(r.Context()),
	})
}

func (s *Server) handleUpdateTOTPPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		RequireTOTPLocal bool `json:"require_totp_local"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	val := "false"
	if req.RequireTOTPLocal {
		val = "true"
	}
	_, err := s.db.ExecContext(r.Context(),
		`INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
		settingRequireTOTPLocal, val,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "auth.totp.policy", "settings", settingRequireTOTPLocal, "success", map[string]any{"require_totp_local": req.RequireTOTPLocal})
	writeJSON(w, http.StatusOK, map[string]any{"require_totp_local": req.RequireTOTPLocal})
}

func (s *Server) handleAdminResetUserTOTP(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	target, err := s.authSvc.GetUser(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	_, _ = s.db.ExecContext(r.Context(),
		`UPDATE users SET totp_enabled = 0, totp_secret_enc = '', totp_enrolled_at = NULL WHERE id = ?`, id,
	)
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM user_recovery_codes WHERE user_id = ?`, id)
	s.authSvc.RecordAudit(r.Context(), actor, "auth.totp.admin_reset", "user", target.Username, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"status": "reset", "user_id": id})
}
