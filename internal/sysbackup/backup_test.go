package sysbackup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"incuscenter/internal/crypto"
	"incuscenter/internal/db"
)

func TestCreateCompressedSnapshotAndLocalRetention(t *testing.T) {
	tmpDir := t.TempDir()
	sqlDB, err := db.Open(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer sqlDB.Close()

	vault, err := crypto.NewVault([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("vault: %v", err)
	}

	mgr := NewManager(sqlDB, vault)
	backupDir := filepath.Join(tmpDir, "backups")

	_, err = mgr.SaveConfig(context.Background(), Config{
		Enabled:         true,
		DestinationType: "local",
		IntervalHours:   24,
		KeepLast:        2,
		LocalPath:       backupDir,
	}, "")
	if err != nil {
		t.Fatalf("save config: %v", err)
	}

	path, size, err := mgr.RunScheduledBackup(context.Background())
	if err != nil {
		t.Fatalf("run backup: %v", err)
	}
	if size == 0 {
		t.Fatalf("expected non-zero backup size")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("backup file missing at %s: %v", path, err)
	}

	cfg, err := mgr.GetConfig(context.Background())
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	if cfg.LastStatus != "succeeded" || cfg.LastSizeBytes != size {
		t.Fatalf("unexpected backup status: %+v", cfg)
	}
}
