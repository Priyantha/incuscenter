package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRewriteSQLForPostgres(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "simple placeholders",
			in:   `SELECT id, username FROM users WHERE username = ? AND is_active = ?`,
			want: `SELECT id, username FROM users WHERE username = $1 AND is_active = $2`,
		},
		{
			name: "question mark inside string literal preserved",
			in:   `SELECT * FROM hosts WHERE description = 'what?' AND id = ?`,
			want: `SELECT * FROM hosts WHERE description = 'what?' AND id = $1`,
		},
		{
			name: "escaped single quote inside literal",
			in:   `SELECT * FROM hosts WHERE description = 'it''s ok?' AND id = ?`,
			want: `SELECT * FROM hosts WHERE description = 'it''s ok?' AND id = $1`,
		},
		{
			name: "question mark in line comment ignored",
			in:   "SELECT * FROM users -- why?\nWHERE id = ?",
			want: "SELECT * FROM users -- why?\nWHERE id = $1",
		},
		{
			name: "insert or ignore rewritten",
			in:   `INSERT OR IGNORE INTO tenant_quotas (tenant_id) VALUES (?)`,
			want: `INSERT INTO tenant_quotas (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		},
		{
			name: "pragma journal_mode",
			in:   `PRAGMA journal_mode`,
			want: `SELECT 'postgresql'`,
		},
		{
			name: "pragma page_size",
			in:   `PRAGMA page_size`,
			want: `SELECT 8192`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RewriteSQLForPostgres(tc.in)
			if got != tc.want {
				t.Fatalf("RewriteSQLForPostgres:\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestTranslateSchemaToPostgres(t *testing.T) {
	pgDDL := TranslateSchemaToPostgres(schemaSQL)
	if strings.Contains(strings.ToUpper(pgDDL), "AUTOINCREMENT") {
		t.Fatalf("translated PostgreSQL schema still contains AUTOINCREMENT")
	}
	if strings.Contains(strings.ToUpper(pgDDL), " DATETIME") {
		t.Fatalf("translated PostgreSQL schema still contains DATETIME")
	}
	if !strings.Contains(pgDDL, "BIGSERIAL PRIMARY KEY") {
		t.Fatalf("translated PostgreSQL schema missing BIGSERIAL PRIMARY KEY")
	}
	if !strings.Contains(pgDDL, "TIMESTAMPTZ") {
		t.Fatalf("translated PostgreSQL schema missing TIMESTAMPTZ")
	}
	stmts := splitSQLStatements(pgDDL)
	if len(stmts) < 40 {
		t.Fatalf("expected at least 40 DDL statements, got %d", len(stmts))
	}
}

func TestMaskDSN(t *testing.T) {
	got := MaskDSN("postgres://incuscenter:supersecret@127.0.0.1:5432/incuscenter?sslmode=disable")
	if strings.Contains(got, "supersecret") {
		t.Fatalf("MaskDSN leaked password: %s", got)
	}
	if !strings.Contains(got, "incuscenter") || !strings.Contains(got, "5432") {
		t.Fatalf("MaskDSN stripped too much: %s", got)
	}
}

func TestOpenWithDriverValidation(t *testing.T) {
	tmpDB := filepath.Join(t.TempDir(), "test.db")
	conn, err := OpenWithDriver("sqlite", tmpDB, "")
	if err != nil {
		t.Fatalf("OpenWithDriver sqlite failed: %v", err)
	}
	_ = conn.Close()

	if _, err := OpenWithDriver("postgres", tmpDB, ""); err == nil {
		t.Fatalf("expected error when postgres driver has empty DSN")
	}
	if _, err := OpenWithDriver("mysql", tmpDB, "foo"); err == nil {
		t.Fatalf("expected error for unsupported driver")
	}
}

func TestOpenPostgresLiveOptional(t *testing.T) {
	dsn := os.Getenv("INCUSCENTER_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set INCUSCENTER_TEST_PG_DSN to run live PostgreSQL integration test")
	}
	conn, err := OpenWithDriver("postgres", "", dsn)
	if err != nil {
		t.Fatalf("OpenWithDriver postgres failed: %v", err)
	}
	defer conn.Close()

	var mode string
	if err := conn.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode compat failed: %v", err)
	}
	if mode != "postgresql" {
		t.Fatalf("expected postgresql mode, got %q", mode)
	}
}
