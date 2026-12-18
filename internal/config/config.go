// Package config loads runtime configuration for IncusCenter from environment variables and flags.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds server-wide runtime settings.
type Config struct {
	ListenAddr       string
	DataDir          string
	DBDriver         string
	DBPath           string
	DBDSN            string
	MasterKey        []byte
	SessionTTL       time.Duration
	CookieSecure     bool
	PollInterval     time.Duration
	MetricRetention  time.Duration
	EnableDemoSeed   bool
	DemoOS           string
	BootstrapAdmin   string
	BootstrapPass    string
	StaticDevOrigin  string
}

// Load reads configuration from environment variables with safe defaults.
func Load() (*Config, error) {
	dataDir := getEnv("INCUSCENTER_DATA_DIR", "./data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}

	masterKey, err := loadOrGenerateMasterKey(dataDir)
	if err != nil {
		return nil, err
	}

	sessionHours := getEnvInt("INCUSCENTER_SESSION_HOURS", 12)
	pollSec := getEnvInt("INCUSCENTER_POLL_INTERVAL_SEC", 15)
	retentionDays := getEnvInt("INCUSCENTER_METRIC_RETENTION_DAYS", 7)

	return &Config{
		ListenAddr:      getEnv("INCUSCENTER_LISTEN", "127.0.0.1:8080"),
		DataDir:         dataDir,
		DBDriver:        strings.ToLower(strings.TrimSpace(getEnv("INCUSCENTER_DB_DRIVER", "sqlite"))),
		DBPath:          getEnv("INCUSCENTER_DB_PATH", filepath.Join(dataDir, "incuscenter.db")),
		DBDSN:           strings.TrimSpace(getEnv("INCUSCENTER_DB_DSN", "")),
		MasterKey:       masterKey,
		SessionTTL:      time.Duration(sessionHours) * time.Hour,
		CookieSecure:    getEnvBool("INCUSCENTER_COOKIE_SECURE", false),
		PollInterval:    time.Duration(pollSec) * time.Second,
		MetricRetention: time.Duration(retentionDays) * 24 * time.Hour,
		EnableDemoSeed:  getEnvBool("INCUSCENTER_DEMO", false),
		DemoOS:          strings.ToLower(strings.TrimSpace(getEnv("INCUSCENTER_DEMO_OS", "ubuntu"))),
		BootstrapAdmin:  getEnv("INCUSCENTER_BOOTSTRAP_ADMIN", ""),
		BootstrapPass:   getEnv("INCUSCENTER_BOOTSTRAP_PASSWORD", ""),
		StaticDevOrigin: getEnv("INCUSCENTER_DEV_CORS_ORIGIN", "http://localhost:5173"),
	}, nil
}

func loadOrGenerateMasterKey(dataDir string) ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv("INCUSCENTER_MASTER_KEY")); raw != "" {
		key, err := hex.DecodeString(raw)
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("INCUSCENTER_MASTER_KEY must be a 64-character hex string (32 bytes)")
		}
		return key, nil
	}

	keyPath := filepath.Join(dataDir, "master.key")
	if data, err := os.ReadFile(keyPath); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(data)))
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("invalid master key file %s", keyPath)
		}
		return key, nil
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate master key: %w", err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("persist master key: %w", err)
	}
	return key, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv(key))); v != "" {
		return v == "1" || v == "true" || v == "yes"
	}
	return fallback
}
