package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
)

type oidcConfigRecord struct {
	Enabled             bool      `json:"enabled"`
	ProviderName        string    `json:"provider_name"`
	IssuerURL           string    `json:"issuer_url"`
	ClientID            string    `json:"client_id"`
	HasClientSecret     bool      `json:"has_client_secret"`
	RedirectURL         string    `json:"redirect_url"`
	DefaultRole         auth.Role `json:"default_role"`
	AutoCreateUsers     bool      `json:"auto_create_users"`
	encryptedSecret     string
}

type oidcDiscovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

func (s *Server) loadOIDCConfig(ctx context.Context) (*oidcConfigRecord, error) {
	cfg := &oidcConfigRecord{
		ProviderName: "SSO (OIDC)",
		DefaultRole:  auth.RoleViewer,
	}
	var enabled, autoCreate int
	var role string
	err := s.db.QueryRowContext(ctx, `
		SELECT enabled, provider_name, issuer_url, client_id, encrypted_client_secret,
		       redirect_url, default_role, auto_create_users
		FROM oidc_config WHERE id = 1
	`).Scan(&enabled, &cfg.ProviderName, &cfg.IssuerURL, &cfg.ClientID, &cfg.encryptedSecret,
		&cfg.RedirectURL, &role, &autoCreate)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.Enabled = enabled == 1
	cfg.AutoCreateUsers = autoCreate == 1
	cfg.HasClientSecret = cfg.encryptedSecret != ""
	cfg.DefaultRole = auth.Role(role)
	return cfg, nil
}

func (s *Server) handleGetOIDCConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadOIDCConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"oidc": cfg})
}

func (s *Server) handleUpdateOIDCConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Enabled         bool      `json:"enabled"`
		ProviderName    string    `json:"provider_name"`
		IssuerURL       string    `json:"issuer_url"`
		ClientID        string    `json:"client_id"`
		ClientSecret    string    `json:"client_secret"`
		RedirectURL     string    `json:"redirect_url"`
		DefaultRole     auth.Role `json:"default_role"`
		AutoCreateUsers bool      `json:"auto_create_users"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !auth.ValidRole(req.DefaultRole) {
		req.DefaultRole = auth.RoleViewer
	}
	if strings.TrimSpace(req.ProviderName) == "" {
		req.ProviderName = "SSO (OIDC)"
	}
	existing, err := s.loadOIDCConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	encSecret := existing.encryptedSecret
	if strings.TrimSpace(req.ClientSecret) != "" {
		encSecret, err = s.vault.Encrypt([]byte(strings.TrimSpace(req.ClientSecret)))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encrypt client secret failed")
			return
		}
	}

	enabledInt, autoInt := 0, 0
	if req.Enabled {
		enabledInt = 1
	}
	if req.AutoCreateUsers {
		autoInt = 1
	}
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO oidc_config (id, enabled, provider_name, issuer_url, client_id, encrypted_client_secret, redirect_url, default_role, auto_create_users, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			provider_name = excluded.provider_name,
			issuer_url = excluded.issuer_url,
			client_id = excluded.client_id,
			encrypted_client_secret = excluded.encrypted_client_secret,
			redirect_url = excluded.redirect_url,
			default_role = excluded.default_role,
			auto_create_users = excluded.auto_create_users,
			updated_at = CURRENT_TIMESTAMP
	`, enabledInt, strings.TrimSpace(req.ProviderName), strings.TrimRight(strings.TrimSpace(req.IssuerURL), "/"),
		strings.TrimSpace(req.ClientID), encSecret, strings.TrimSpace(req.RedirectURL), string(req.DefaultRole), autoInt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "oidc.update", "oidc_config", "default", "success", map[string]any{
		"enabled":    req.Enabled,
		"issuer_url": req.IssuerURL,
	})
	updated, _ := s.loadOIDCConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"oidc": updated})
}

func fetchOIDCDiscovery(ctx context.Context, issuer string) (*oidcDiscovery, error) {
	discURL := strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OIDC discovery HTTP %d", resp.StatusCode)
	}
	var d oidcDiscovery
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, err
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" {
		return nil, fmt.Errorf("incomplete OIDC discovery metadata")
	}
	return &d, nil
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadOIDCConfig(r.Context())
	if err != nil || !cfg.Enabled || cfg.IssuerURL == "" || cfg.ClientID == "" {
		writeError(w, http.StatusBadRequest, "OIDC SSO is not enabled or configured")
		return
	}
	disc, err := fetchOIDCDiscovery(r.Context(), cfg.IssuerURL)
	if err != nil {
		writeError(w, http.StatusBadGateway, "OIDC discovery failed: "+err.Error())
		return
	}

	state, _ := crypto.RandomHex(16)
	verifier, _ := crypto.RandomHex(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	redirectURL := cfg.RedirectURL
	if redirectURL == "" {
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		redirectURL = fmt.Sprintf("%s://%s/api/v1/auth/oidc/callback", scheme, r.Host)
	}

	// Store state + PKCE verifier in an encrypted short-lived HttpOnly cookie.
	cookieBlob, _ := json.Marshal(map[string]string{
		"state":    state,
		"verifier": verifier,
		"redirect": redirectURL,
	})
	encCookie, err := s.vault.Encrypt(cookieBlob)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to seal OIDC state")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "incuscenter_oidc",
		Value:    encCookie,
		Path:     "/api/v1/auth/oidc/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   300,
	})

	q := url.Values{
		"client_id":             {cfg.ClientID},
		"response_type":         {"code"},
		"scope":                 {"openid profile email"},
		"redirect_uri":          {redirectURL},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, disc.AuthorizationEndpoint+"?"+q.Encode(), http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.loadOIDCConfig(r.Context())
	if err != nil || !cfg.Enabled {
		http.Error(w, "OIDC is disabled", http.StatusBadRequest)
		return
	}
	c, err := r.Cookie("incuscenter_oidc")
	if err != nil {
		http.Error(w, "Missing OIDC state cookie", http.StatusBadRequest)
		return
	}
	// Clear one-time state cookie.
	http.SetCookie(w, &http.Cookie{Name: "incuscenter_oidc", Value: "", Path: "/api/v1/auth/oidc/", MaxAge: -1, HttpOnly: true})

	plain, err := s.vault.Decrypt(c.Value)
	if err != nil {
		http.Error(w, "Invalid OIDC state cookie", http.StatusBadRequest)
		return
	}
	var st map[string]string
	if err := json.Unmarshal(plain, &st); err != nil {
		http.Error(w, "Malformed OIDC state", http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("state") != st["state"] {
		http.Error(w, "OIDC state mismatch", http.StatusBadRequest)
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "Missing authorization code: "+r.URL.Query().Get("error_description"), http.StatusBadRequest)
		return
	}

	disc, err := fetchOIDCDiscovery(r.Context(), cfg.IssuerURL)
	if err != nil {
		http.Error(w, "OIDC discovery failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {st["redirect"]},
		"client_id":     {cfg.ClientID},
		"code_verifier": {st["verifier"]},
	}
	if cfg.encryptedSecret != "" {
		if secBytes, dErr := s.vault.Decrypt(cfg.encryptedSecret); dErr == nil {
			form.Set("client_secret", string(secBytes))
		}
	}

	client := &http.Client{Timeout: 10 * time.Second}
	tResp, err := client.PostForm(disc.TokenEndpoint, form)
	if err != nil {
		http.Error(w, "Token exchange failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer tResp.Body.Close()
	tRaw, _ := io.ReadAll(tResp.Body)
	if tResp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("OIDC token error (%d): %s", tResp.StatusCode, string(tRaw)), http.StatusBadGateway)
		return
	}
	var tokenRes struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tRaw, &tokenRes)
	if tokenRes.AccessToken == "" || disc.UserinfoEndpoint == "" {
		http.Error(w, "OIDC provider did not return an access_token or userinfo_endpoint", http.StatusBadGateway)
		return
	}

	uReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, disc.UserinfoEndpoint, nil)
	uReq.Header.Set("Authorization", "Bearer "+tokenRes.AccessToken)
	uResp, err := client.Do(uReq)
	if err != nil {
		http.Error(w, "Userinfo request failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer uResp.Body.Close()
	var claims struct {
		Sub               string `json:"sub"`
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
		Name              string `json:"name"`
	}
	if err := json.NewDecoder(uResp.Body).Decode(&claims); err != nil {
		http.Error(w, "Invalid userinfo JSON", http.StatusBadGateway)
		return
	}
	username := strings.ToLower(strings.TrimSpace(claims.PreferredUsername))
	if username == "" {
		username = strings.ToLower(strings.TrimSpace(claims.Email))
	}
	if username == "" {
		username = strings.ToLower(strings.TrimSpace(claims.Sub))
	}
	if username == "" {
		http.Error(w, "OIDC userinfo missing username/email/sub", http.StatusBadRequest)
		return
	}

	user, err := s.authSvc.GetUserByUsername(r.Context(), username)
	if err != nil {
		if !cfg.AutoCreateUsers {
			s.authSvc.RecordAudit(r.Context(), nil, "auth.oidc.login", "user", username, "denied", map[string]string{"reason": "user not pre-provisioned"})
			http.Error(w, "Account "+username+" is not registered in IncusCenter (ask an admin to create it or enable OIDC auto-provisioning).", http.StatusForbidden)
			return
		}
		randPass, _ := crypto.RandomHex(24)
		disp := claims.Name
		if disp == "" {
			disp = username
		}
		user, err = s.authSvc.CreateUser(r.Context(), username, disp, randPass, cfg.DefaultRole)
		if err != nil {
			http.Error(w, "Failed to provision OIDC user: "+err.Error(), http.StatusInternalServerError)
			return
		}
	}

	token, _, err := s.authSvc.IssueSession(r.Context(), user, clientIP(r), r.UserAgent())
	if err != nil {
		http.Error(w, "Failed to issue session: "+err.Error(), http.StatusForbidden)
		return
	}
	s.authSvc.SetSessionCookie(w, token)
	s.authSvc.RecordAudit(r.Context(), user, "auth.oidc.login", "user", user.Username, "success", map[string]string{"provider": cfg.ProviderName})
	http.Redirect(w, r, "/", http.StatusFound)
}
