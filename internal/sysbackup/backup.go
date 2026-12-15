// Package sysbackup implements online SQLite WAL self-backups (VACUUM INTO + gzip)
// with both 1-click browser downloads and scheduled automated uploads to a local path,
// remote SSH/SFTP server, or S3-compatible object storage using AWS SigV4 (VC09).
package sysbackup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"incuscenter/internal/crypto"
)

// Config holds the user-configurable automated self-backup policy.
type Config struct {
	Enabled         bool       `json:"enabled"`
	DestinationType string     `json:"destination_type"` // "local", "sftp", "s3"
	IntervalHours   int        `json:"interval_hours"`
	KeepLast        int        `json:"keep_last"`
	LocalPath       string     `json:"local_path"`
	SFTPHost        string     `json:"sftp_host"`
	SFTPUser        string     `json:"sftp_user"`
	SFTPPath        string     `json:"sftp_path"`
	S3Endpoint      string     `json:"s3_endpoint"`
	S3Region        string     `json:"s3_region"`
	S3Bucket        string     `json:"s3_bucket"`
	S3Prefix        string     `json:"s3_prefix"`
	S3AccessKey     string     `json:"s3_access_key"`
	HasSecret       bool       `json:"has_secret"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	LastStatus      string     `json:"last_status"`
	LastFile        string     `json:"last_file,omitempty"`
	LastSizeBytes   int64      `json:"last_size_bytes"`
	LastError       string     `json:"last_error,omitempty"`
	encryptedSecret string
}

// Manager coordinates online SQLite snapshots and scheduled off-host backup uploads.
type Manager struct {
	db    *sql.DB
	vault *crypto.Vault

	mu      sync.Mutex
	running bool
}

func NewManager(db *sql.DB, vault *crypto.Vault) *Manager {
	return &Manager{db: db, vault: vault}
}

// Start runs a background loop checking every 5 minutes if a scheduled backup is due.
func (m *Manager) Start(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cfg, err := m.GetConfig(ctx)
			if err != nil || !cfg.Enabled {
				continue
			}
			interval := time.Duration(cfg.IntervalHours) * time.Hour
			if interval < time.Hour {
				interval = 24 * time.Hour
			}
			if cfg.LastRunAt != nil && time.Since(*cfg.LastRunAt) < interval {
				continue
			}
			runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			if _, _, err := m.RunScheduledBackup(runCtx); err != nil {
				log.Printf("sysbackup: scheduled backup failed: %v", err)
			}
			cancel()
		}
	}
}

// GetConfig loads the current self-backup policy from SQLite.
func (m *Manager) GetConfig(ctx context.Context) (*Config, error) {
	cfg := &Config{
		DestinationType: "local",
		IntervalHours:   24,
		KeepLast:        14,
		LocalPath:       "/var/lib/incuscenter/backups",
		SFTPUser:        "root",
		SFTPPath:        "/var/backups/incuscenter",
		S3Region:        "us-east-1",
		S3Prefix:        "incuscenter-backups/",
		LastStatus:      "never",
	}
	var enabled int
	var lastRun sql.NullTime
	err := m.db.QueryRowContext(ctx, `
		SELECT enabled, destination_type, interval_hours, keep_last, local_path,
		       sftp_host, sftp_user, sftp_path, s3_endpoint, s3_region, s3_bucket,
		       s3_prefix, s3_access_key, encrypted_secret,
		       last_run_at, last_status, last_file, last_size_bytes, last_error
		FROM system_backup_config WHERE id = 1
	`).Scan(
		&enabled, &cfg.DestinationType, &cfg.IntervalHours, &cfg.KeepLast, &cfg.LocalPath,
		&cfg.SFTPHost, &cfg.SFTPUser, &cfg.SFTPPath, &cfg.S3Endpoint, &cfg.S3Region, &cfg.S3Bucket,
		&cfg.S3Prefix, &cfg.S3AccessKey, &cfg.encryptedSecret,
		&lastRun, &cfg.LastStatus, &cfg.LastFile, &cfg.LastSizeBytes, &cfg.LastError,
	)
	if err == sql.ErrNoRows {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.Enabled = enabled == 1
	cfg.HasSecret = cfg.encryptedSecret != ""
	if lastRun.Valid {
		t := lastRun.Time
		cfg.LastRunAt = &t
	}
	return cfg, nil
}

// SaveConfig persists the self-backup policy, preserving existing encrypted secrets if secret == "".
func (m *Manager) SaveConfig(ctx context.Context, cfg Config, newSecret string) (*Config, error) {
	if cfg.DestinationType != "local" && cfg.DestinationType != "sftp" && cfg.DestinationType != "s3" {
		return nil, fmt.Errorf("invalid destination_type %q", cfg.DestinationType)
	}
	if cfg.IntervalHours < 1 {
		cfg.IntervalHours = 24
	}
	if cfg.KeepLast < 1 {
		cfg.KeepLast = 7
	}
	existing, err := m.GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	encSec := existing.encryptedSecret
	if strings.TrimSpace(newSecret) != "" {
		encSec, err = m.vault.Encrypt([]byte(strings.TrimSpace(newSecret)))
		if err != nil {
			return nil, fmt.Errorf("encrypt backup secret: %w", err)
		}
	}
	enabledInt := 0
	if cfg.Enabled {
		enabledInt = 1
	}
	_, err = m.db.ExecContext(ctx, `
		INSERT INTO system_backup_config (
			id, enabled, destination_type, interval_hours, keep_last, local_path,
			sftp_host, sftp_user, sftp_path, s3_endpoint, s3_region, s3_bucket,
			s3_prefix, s3_access_key, encrypted_secret, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			destination_type = excluded.destination_type,
			interval_hours = excluded.interval_hours,
			keep_last = excluded.keep_last,
			local_path = excluded.local_path,
			sftp_host = excluded.sftp_host,
			sftp_user = excluded.sftp_user,
			sftp_path = excluded.sftp_path,
			s3_endpoint = excluded.s3_endpoint,
			s3_region = excluded.s3_region,
			s3_bucket = excluded.s3_bucket,
			s3_prefix = excluded.s3_prefix,
			s3_access_key = excluded.s3_access_key,
			encrypted_secret = excluded.encrypted_secret,
			updated_at = CURRENT_TIMESTAMP
	`, enabledInt, cfg.DestinationType, cfg.IntervalHours, cfg.KeepLast, strings.TrimSpace(cfg.LocalPath),
		strings.TrimSpace(cfg.SFTPHost), strings.TrimSpace(cfg.SFTPUser), strings.TrimSpace(cfg.SFTPPath),
		strings.TrimRight(strings.TrimSpace(cfg.S3Endpoint), "/"), strings.TrimSpace(cfg.S3Region),
		strings.TrimSpace(cfg.S3Bucket), strings.TrimSpace(cfg.S3Prefix), strings.TrimSpace(cfg.S3AccessKey), encSec)
	if err != nil {
		return nil, err
	}
	return m.GetConfig(ctx)
}

// CreateCompressedSnapshot creates a consistent online SQLite backup via VACUUM INTO and returns
// the gzip-compressed bytes plus a timestamped filename.
func (m *Manager) CreateCompressedSnapshot(ctx context.Context) ([]byte, string, error) {
	tmpDir, err := os.MkdirTemp("", "incuscenter-backup-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmpDir)

	snapPath := filepath.Join(tmpDir, "incuscenter.db")
	// Escape single quotes in path for SQLite VACUUM INTO literal.
	escaped := strings.ReplaceAll(snapPath, "'", "''")
	if _, err := m.db.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, escaped)); err != nil {
		return nil, "", fmt.Errorf("sqlite vacuum into: %w", err)
	}

	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return nil, "", err
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if _, err := gz.Write(raw); err != nil {
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}
	filename := fmt.Sprintf("incuscenter-backup-%s.db.gz", time.Now().UTC().Format("20060102-150405"))
	return buf.Bytes(), filename, nil
}

// RunScheduledBackup takes an online snapshot and delivers it to the configured destination.
func (m *Manager) RunScheduledBackup(ctx context.Context) (string, int64, error) {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return "", 0, errors.New("a system backup is already running")
	}
	m.running = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()

	cfg, err := m.GetConfig(ctx)
	if err != nil {
		return "", 0, err
	}
	data, filename, err := m.CreateCompressedSnapshot(ctx)
	if err != nil {
		m.recordStatus("failed", "", 0, err.Error())
		return "", 0, err
	}

	var secret string
	if cfg.encryptedSecret != "" {
		if plain, dErr := m.vault.Decrypt(cfg.encryptedSecret); dErr == nil {
			secret = string(plain)
		}
	}

	var targetDesc string
	switch cfg.DestinationType {
	case "local":
		targetDesc, err = deliverLocal(cfg.LocalPath, filename, data, cfg.KeepLast)
	case "sftp":
		targetDesc, err = deliverSSH(ctx, cfg.SFTPHost, cfg.SFTPUser, cfg.SFTPPath, filename, data, secret, cfg.KeepLast)
	case "s3":
		targetDesc, err = deliverS3(ctx, cfg.S3Endpoint, cfg.S3Region, cfg.S3Bucket, cfg.S3Prefix, filename, data, cfg.S3AccessKey, secret)
	default:
		err = fmt.Errorf("unsupported destination_type %q", cfg.DestinationType)
	}

	if err != nil {
		m.recordStatus("failed", targetDesc, 0, err.Error())
		return targetDesc, 0, err
	}
	m.recordStatus("succeeded", targetDesc, int64(len(data)), "")
	return targetDesc, int64(len(data)), nil
}

func (m *Manager) recordStatus(status, file string, size int64, errMsg string) {
	_, _ = m.db.Exec(`
		INSERT INTO system_backup_config (id, last_run_at, last_status, last_file, last_size_bytes, last_error, updated_at)
		VALUES (1, CURRENT_TIMESTAMP, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			last_run_at = CURRENT_TIMESTAMP,
			last_status = excluded.last_status,
			last_file = excluded.last_file,
			last_size_bytes = excluded.last_size_bytes,
			last_error = excluded.last_error,
			updated_at = CURRENT_TIMESTAMP
	`, status, file, size, errMsg)
}

func deliverLocal(dir, filename string, data []byte, keepLast int) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("local_path is required")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", dir, err)
	}
	full := filepath.Join(dir, filename)
	if err := os.WriteFile(full, data, 0o600); err != nil {
		return "", fmt.Errorf("write backup: %w", err)
	}
	// Retention pruning: keep only the newest keepLast incuscenter-backup-*.db.gz files.
	if keepLast > 0 {
		entries, _ := os.ReadDir(dir)
		var backups []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "incuscenter-backup-") && strings.HasSuffix(e.Name(), ".db.gz") {
				backups = append(backups, e.Name())
			}
		}
		sort.Strings(backups)
		if len(backups) > keepLast {
			for _, old := range backups[:len(backups)-keepLast] {
				_ = os.Remove(filepath.Join(dir, old))
			}
		}
	}
	return full, nil
}

func deliverSSH(ctx context.Context, host, user, remoteDir, filename string, data []byte, secret string, keepLast int) (string, error) {
	if host == "" {
		return "", errors.New("sftp_host is required")
	}
	if !strings.Contains(host, ":") {
		host += ":22"
	}
	if user == "" {
		user = "root"
	}
	if remoteDir == "" {
		remoteDir = "/var/backups/incuscenter"
	}

	var authMethods []ssh.AuthMethod
	pemData := strings.TrimSpace(secret)
	if pemData == "" {
		defaultKey := os.Getenv("INCUSCENTER_DEFAULT_SSH_KEY_PATH")
		if defaultKey == "" {
			defaultKey = "/etc/incuscenter/id_ed25519_incuscenter"
		}
		if b, err := os.ReadFile(defaultKey); err == nil {
			pemData = string(bytes.TrimSpace(b))
		}
	}
	if strings.Contains(pemData, "PRIVATE KEY") {
		signer, err := ssh.ParsePrivateKey([]byte(pemData))
		if err != nil {
			return "", fmt.Errorf("parse backup SSH key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	} else if pemData != "" {
		authMethods = append(authMethods, ssh.Password(pemData))
	}
	if len(authMethods) == 0 {
		return "", errors.New("no SSH key or password available for remote backup target")
	}

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Explicit remote backup target configured by admin
		Timeout:         15 * time.Second,
	}
	client, err := ssh.Dial("tcp", host, cfg)
	if err != nil {
		return "", fmt.Errorf("ssh dial %s: %w", host, err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()

	remoteFull := strings.TrimRight(remoteDir, "/") + "/" + filename
	// Safely stream bytes over stdin into the remote file and prune old backups.
	cmd := fmt.Sprintf("mkdir -p %q && cat > %q && chmod 600 %q", remoteDir, remoteFull, remoteFull)
	if keepLast > 0 {
		cmd += fmt.Sprintf(" && ls -1t %q/incuscenter-backup-*.db.gz 2>/dev/null | tail -n +%d | xargs -r rm -f", remoteDir, keepLast+1)
	}
	sess.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	sess.Stderr = &stderr
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = sess.Close()
		return remoteFull, ctx.Err()
	case err := <-done:
		if err != nil {
			return remoteFull, fmt.Errorf("remote backup write failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
		}
	}
	return fmt.Sprintf("ssh://%s@%s%s", user, host, remoteFull), nil
}

// deliverS3 uploads the backup tarball to any S3-compatible endpoint using AWS Signature Version 4.
func deliverS3(ctx context.Context, endpoint, region, bucket, prefix, filename string, data []byte, accessKey, secretKey string) (string, error) {
	if endpoint == "" || bucket == "" || accessKey == "" || secretKey == "" {
		return "", errors.New("s3_endpoint, s3_bucket, s3_access_key, and secret key are required")
	}
	if region == "" {
		region = "us-east-1"
	}
	key := strings.TrimLeft(strings.TrimRight(prefix, "/")+"/"+filename, "/")
	if prefix == "" {
		key = filename
	}
	rawURL := fmt.Sprintf("%s/%s/%s", strings.TrimRight(endpoint, "/"), bucket, key)
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid S3 URL: %w", err)
	}

	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(data)

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/gzip")
	req.Header.Set("Host", u.Host)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("X-Amz-Date", amzDate)

	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", u.Host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		http.MethodPut,
		u.EscapedPath(),
		"",
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		accessKey, scope, signedHeaders, signature)
	req.Header.Set("Authorization", authHeader)

	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return rawURL, fmt.Errorf("s3 upload: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return rawURL, fmt.Errorf("s3 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return fmt.Sprintf("s3://%s/%s", bucket, key), nil
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}
