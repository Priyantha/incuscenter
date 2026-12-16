// Package federation implements optional Hub / Provider federation with Ed25519 keypairs,
// RFC 8037 EdDSA delegation JWTs, provider self-registration, heartbeats, and settlement.
package federation

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/crypto"
)

type Config struct {
	Mode          string    `json:"mode"` // standalone, hub, provider
	NodeID        string    `json:"node_id"`
	NodeName      string    `json:"node_name"`
	PublicURL     string    `json:"public_url"`
	Region        string    `json:"region"`
	HubURL        string    `json:"hub_url"`
	HubPublicKey  string    `json:"hub_public_key,omitempty"`
	HubFeePercent float64   `json:"hub_fee_percent"`
	PublicKey     string    `json:"public_key"`
	HasRegToken   bool      `json:"has_registration_token"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type ProviderManifest struct {
	Region          string `json:"region"`
	HostCount       int    `json:"host_count"`
	TotalVCPU       int    `json:"total_vcpu"`
	TotalMemoryGB   int    `json:"total_memory_gb"`
	InstanceCount   int    `json:"instance_count"`
	CatalogPlans    int    `json:"catalog_plans"`
	Currency        string `json:"currency"`
	IncusCenterVer  string `json:"incuscenter_version,omitempty"`
	ReportedAt      string `json:"reported_at"`
}

type ProviderRecord struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Region          string           `json:"region"`
	EndpointURL     string           `json:"endpoint_url"`
	PublicKey       string           `json:"public_key"`
	Status          string           `json:"status"`
	Manifest        ProviderManifest `json:"manifest"`
	LastHeartbeatAt *time.Time       `json:"last_heartbeat_at,omitempty"`
	CreatedAt       time.Time        `json:"created_at"`
}

type DelegationClaims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Scope    string `json:"scope"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

type Settlement struct {
	ProviderID       string  `json:"provider_id"`
	GrossCents       int64   `json:"gross_cents"`
	HubFeePercent    float64 `json:"hub_fee_percent"`
	HubFeeCents      int64   `json:"hub_fee_cents"`
	ProviderPayout   int64   `json:"provider_payout_cents"`
}

type Engine struct {
	db    *sql.DB
	vault *crypto.Vault
	http  *http.Client
}

func NewEngine(db *sql.DB, vault *crypto.Vault) *Engine {
	return &Engine{
		db:    db,
		vault: vault,
		http:  &http.Client{Timeout: 12 * time.Second},
	}
}

// SignDelegationJWT creates a compact RFC 8037 EdDSA JWT signed with an Ed25519 private key.
func SignDelegationJWT(priv ed25519.PrivateKey, claims DelegationClaims) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("invalid ed25519 private key")
	}
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT"})
	payJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(hdrJSON) + "." + enc.EncodeToString(payJSON)
	sig := ed25519.Sign(priv, []byte(signingInput))
	return signingInput + "." + enc.EncodeToString(sig), nil
}

// VerifyDelegationJWT verifies signature and expiration of an EdDSA JWT against a Base64URL public key.
func VerifyDelegationJWT(pubKeyB64, token string, now time.Time) (*DelegationClaims, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed JWT")
	}
	enc := base64.RawURLEncoding
	pubBytes, err := enc.DecodeString(strings.TrimSpace(pubKeyB64))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return nil, errors.New("invalid ed25519 public key")
	}
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("invalid signature encoding")
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(signingInput), sig) {
		return nil, errors.New("invalid JWT signature")
	}
	payBytes, err := enc.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("invalid payload encoding")
	}
	var claims DelegationClaims
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		return nil, err
	}
	if claims.Expires > 0 && now.UTC().Unix() > claims.Expires {
		return nil, errors.New("JWT expired")
	}
	return &claims, nil
}

func (e *Engine) EnsureConfig(ctx context.Context) (*Config, ed25519.PrivateKey, error) {
	var cfg Config
	var privEnc, regHash string
	err := e.db.QueryRowContext(ctx, `
		SELECT mode, node_id, node_name, public_url, region, hub_url, hub_public_key, hub_fee_percent, private_key_enc, public_key, registration_token_hash, updated_at
		FROM federation_config WHERE id = 1
	`).Scan(&cfg.Mode, &cfg.NodeID, &cfg.NodeName, &cfg.PublicURL, &cfg.Region, &cfg.HubURL, &cfg.HubPublicKey, &cfg.HubFeePercent, &privEnc, &cfg.PublicKey, &regHash, &cfg.UpdatedAt)
	if err == sql.ErrNoRows {
		pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
		if genErr != nil {
			return nil, nil, genErr
		}
		nodeHex, _ := crypto.RandomHex(6)
		nodeID := "node-" + nodeHex
		pubB64 := base64.RawURLEncoding.EncodeToString(pub)
		encPriv, encErr := e.vault.Encrypt(priv)
		if encErr != nil {
			return nil, nil, encErr
		}
		_, insErr := e.db.ExecContext(ctx, `
			INSERT INTO federation_config (id, mode, node_id, node_name, region, hub_fee_percent, private_key_enc, public_key)
			VALUES (1, 'standalone', ?, 'IncusCenter Node', 'eu-west', 3.0, ?, ?)
		`, nodeID, encPriv, pubB64)
		if insErr != nil {
			return nil, nil, insErr
		}
		return &Config{
			Mode: "standalone", NodeID: nodeID, NodeName: "IncusCenter Node", Region: "eu-west",
			HubFeePercent: 3.0, PublicKey: pubB64, UpdatedAt: time.Now().UTC(),
		}, priv, nil
	}
	if err != nil {
		return nil, nil, err
	}
	cfg.HasRegToken = regHash != ""
	var priv ed25519.PrivateKey
	if privEnc != "" {
		if raw, decErr := e.vault.Decrypt(privEnc); decErr == nil && len(raw) == ed25519.PrivateKeySize {
			priv = ed25519.PrivateKey(raw)
		}
	}
	return &cfg, priv, nil
}

func (e *Engine) SaveConfig(ctx context.Context, mode, nodeName, publicURL, region, hubURL string, hubFeePercent float64) (*Config, error) {
	if _, _, err := e.EnsureConfig(ctx); err != nil {
		return nil, err
	}
	switch mode {
	case "standalone", "hub", "provider":
	default:
		return nil, fmt.Errorf("invalid federation mode %q", mode)
	}
	if hubFeePercent < 0 || hubFeePercent > 50 {
		hubFeePercent = 3.0
	}
	_, err := e.db.ExecContext(ctx, `
		UPDATE federation_config
		SET mode = ?, node_name = ?, public_url = ?, region = ?, hub_url = ?, hub_fee_percent = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = 1
	`, mode, strings.TrimSpace(nodeName), strings.TrimRight(strings.TrimSpace(publicURL), "/"), strings.TrimSpace(region), strings.TrimRight(strings.TrimSpace(hubURL), "/"), hubFeePercent)
	if err != nil {
		return nil, err
	}
	cfg, _, err := e.EnsureConfig(ctx)
	return cfg, err
}

func (e *Engine) RotateRegistrationToken(ctx context.Context) (string, error) {
	if _, _, err := e.EnsureConfig(ctx); err != nil {
		return "", err
	}
	raw, err := crypto.RandomHex(24)
	if err != nil {
		return "", err
	}
	tok := "icfed_" + raw
	_, err = e.db.ExecContext(ctx, `UPDATE federation_config SET registration_token_hash = ?, updated_at = CURRENT_TIMESTAMP WHERE id = 1`, crypto.HashToken(tok))
	if err != nil {
		return "", err
	}
	return tok, nil
}

// RegisterProvider (Hub side) validates the registration token and registers a remote provider.
func (e *Engine) RegisterProvider(ctx context.Context, regToken, providerID, name, region, endpointURL, pubKey string, manifest ProviderManifest) (*Config, error) {
	cfg, _, err := e.EnsureConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Mode != "hub" {
		return nil, errors.New("this node is not operating in hub mode")
	}
	var expectedHash string
	_ = e.db.QueryRowContext(ctx, `SELECT registration_token_hash FROM federation_config WHERE id = 1`).Scan(&expectedHash)
	gotHash := crypto.HashToken(strings.TrimSpace(regToken))
	if expectedHash == "" || subtle.ConstantTimeCompare([]byte(expectedHash), []byte(gotHash)) != 1 {
		return nil, errors.New("invalid hub registration token")
	}
	if providerID == "" || pubKey == "" || endpointURL == "" {
		return nil, errors.New("provider_id, endpoint_url, and public_key are required")
	}
	manJSON, _ := json.Marshal(manifest)
	_, err = e.db.ExecContext(ctx, `
		INSERT INTO federation_providers (id, name, region, endpoint_url, public_key, status, manifest_json, last_heartbeat_at)
		VALUES (?, ?, ?, ?, ?, 'online', ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name, region = excluded.region, endpoint_url = excluded.endpoint_url,
			public_key = excluded.public_key, status = 'online', manifest_json = excluded.manifest_json, last_heartbeat_at = CURRENT_TIMESTAMP
	`, providerID, strings.TrimSpace(name), strings.TrimSpace(region), strings.TrimRight(strings.TrimSpace(endpointURL), "/"), strings.TrimSpace(pubKey), string(manJSON))
	if err != nil {
		return nil, err
	}
	return cfg, nil
}

// ReceiveHeartbeat (Hub side) verifies the provider's EdDSA JWT and updates its live manifest.
func (e *Engine) ReceiveHeartbeat(ctx context.Context, providerID, bearerJWT string, manifest ProviderManifest) error {
	var pubKey string
	if err := e.db.QueryRowContext(ctx, `SELECT public_key FROM federation_providers WHERE id = ?`, providerID).Scan(&pubKey); err != nil {
		return errors.New("unknown provider")
	}
	claims, err := VerifyDelegationJWT(pubKey, bearerJWT, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("jwt verification failed: %w", err)
	}
	if claims.Issuer != providerID {
		return errors.New("jwt issuer mismatch")
	}
	manJSON, _ := json.Marshal(manifest)
	_, err = e.db.ExecContext(ctx, `
		UPDATE federation_providers SET status = 'online', region = ?, manifest_json = ?, last_heartbeat_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, manifest.Region, string(manJSON), providerID)
	return err
}

func (e *Engine) ListProviders(ctx context.Context) ([]ProviderRecord, error) {
	rows, err := e.db.QueryContext(ctx, `
		SELECT id, name, region, endpoint_url, public_key, status, manifest_json, last_heartbeat_at, created_at
		FROM federation_providers ORDER BY name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProviderRecord{}
	cutoff := time.Now().UTC().Add(-5 * time.Minute)
	for rows.Next() {
		var p ProviderRecord
		var manJSON string
		var hb sql.NullTime
		if err := rows.Scan(&p.ID, &p.Name, &p.Region, &p.EndpointURL, &p.PublicKey, &p.Status, &manJSON, &hb, &p.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(manJSON), &p.Manifest)
		if hb.Valid {
			t := hb.Time
			p.LastHeartbeatAt = &t
			if t.Before(cutoff) {
				p.Status = "offline"
			}
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (e *Engine) DeleteProvider(ctx context.Context, id string) error {
	_, err := e.db.ExecContext(ctx, `DELETE FROM federation_providers WHERE id = ?`, id)
	return err
}

// SelfRegisterWithHub (Provider side) performs handshake with the Hub and stores Hub's public key.
func (e *Engine) SelfRegisterWithHub(ctx context.Context, hubURL, regToken string, manifest ProviderManifest) error {
	cfg, _, err := e.EnsureConfig(ctx)
	if err != nil {
		return err
	}
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" || regToken == "" {
		return errors.New("hub_url and registration_token are required")
	}
	body, _ := json.Marshal(map[string]any{
		"registration_token": regToken,
		"provider_id":        cfg.NodeID,
		"name":               cfg.NodeName,
		"region":             cfg.Region,
		"endpoint_url":       cfg.PublicURL,
		"public_key":         cfg.PublicKey,
		"manifest":           manifest,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/api/v1/federation/hub/register", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("hub rejected registration (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var out struct {
		HubPublicKey string `json:"hub_public_key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return err
	}
	_, err = e.db.ExecContext(ctx, `
		UPDATE federation_config SET mode = 'provider', hub_url = ?, hub_public_key = ?, updated_at = CURRENT_TIMESTAMP WHERE id = 1
	`, hubURL, out.HubPublicKey)
	return err
}

// SendHeartbeatToHub (Provider side) signs a short-lived EdDSA JWT and posts manifest to the Hub.
func (e *Engine) SendHeartbeatToHub(ctx context.Context, manifest ProviderManifest) error {
	cfg, priv, err := e.EnsureConfig(ctx)
	if err != nil {
		return err
	}
	if cfg.Mode != "provider" || cfg.HubURL == "" || len(priv) == 0 {
		return errors.New("node is not configured as a registered provider")
	}
	now := time.Now().UTC()
	jwtTok, err := SignDelegationJWT(priv, DelegationClaims{
		Issuer:   cfg.NodeID,
		Subject:  cfg.NodeID,
		Audience: cfg.HubURL,
		Scope:    "provider:heartbeat",
		IssuedAt: now.Unix(),
		Expires:  now.Add(2 * time.Minute).Unix(),
	})
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{
		"provider_id": cfg.NodeID,
		"manifest":    manifest,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.HubURL+"/api/v1/federation/hub/heartbeat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+jwtTok)
	resp, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("heartbeat failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// ComputeSettlement calculates Hub commission and net Provider payout.
func ComputeSettlement(providerID string, grossCents int64, hubFeePercent float64) Settlement {
	fee := int64(math.Round(float64(grossCents) * (hubFeePercent / 100.0)))
	return Settlement{
		ProviderID:     providerID,
		GrossCents:     grossCents,
		HubFeePercent:  hubFeePercent,
		HubFeeCents:    fee,
		ProviderPayout: grossCents - fee,
	}
}

// Start periodically sends signed heartbeats when operating in provider mode.
func (e *Engine) Start(ctx context.Context, buildManifest func(context.Context) ProviderManifest) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg, _, err := e.EnsureConfig(ctx)
			if err == nil && cfg.Mode == "provider" && cfg.HubURL != "" {
				_ = e.SendHeartbeatToHub(ctx, buildManifest(ctx))
			}
		}
	}
}
