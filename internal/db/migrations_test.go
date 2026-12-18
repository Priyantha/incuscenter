package db

import (
	"path/filepath"
	"testing"
)

func TestSchemaMigrationsIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "migrations.db")
	conn, err := Open(dbPath)
	if err != nil {
		t.Fatalf("first Open failed: %v", err)
	}
	v1, err := SchemaVersion(conn)
	if err != nil {
		t.Fatalf("SchemaVersion failed: %v", err)
	}
	if v1 != schemaMigrations[len(schemaMigrations)-1].Version {
		t.Fatalf("expected schema version %d, got %d", schemaMigrations[len(schemaMigrations)-1].Version, v1)
	}
	var count int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != len(schemaMigrations) {
		t.Fatalf("expected %d applied migrations, got %d", len(schemaMigrations), count)
	}
	_ = conn.Close()

	// Re-open the same database: migrations must be skipped idempotently.
	conn2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	defer conn2.Close()
	v2, err := SchemaVersion(conn2)
	if err != nil || v2 != v1 {
		t.Fatalf("expected unchanged schema version %d after re-open, got %d err=%v", v1, v2, err)
	}
}
