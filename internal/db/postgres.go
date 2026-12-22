// Package db provides optional PostgreSQL 17 support via pure-Go pgx/v5 while keeping SQLite as the zero-dependency default.
package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
)

const pgWrapperDriverName = "incuscenter-pg"

var registerPGOnce sync.Once

func ensurePGDriverRegistered() {
	registerPGOnce.Do(func() {
		sql.Register(pgWrapperDriverName, &pgCompatDriver{base: stdlib.GetDefaultDriver()})
	})
}

// OpenWithDriver opens either the default SQLite WAL database or an external PostgreSQL database.
func OpenWithDriver(driverName, sqlitePath, postgresDSN string) (*sql.DB, error) {
	switch strings.ToLower(strings.TrimSpace(driverName)) {
	case "", "sqlite", "sqlite3":
		return Open(sqlitePath)
	case "postgres", "postgresql", "pg", "pgx":
		if strings.TrimSpace(postgresDSN) == "" {
			return nil, fmt.Errorf("postgres driver selected but no DSN provided (set --db-dsn or INCUSCENTER_DB_DSN)")
		}
		return OpenPostgres(postgresDSN)
	default:
		return nil, fmt.Errorf("unsupported database driver %q (supported: sqlite, postgres)", driverName)
	}
}

// OpenPostgres initializes a PostgreSQL connection pool using pure-Go pgx/v5 and runs idempotent schema migrations.
func OpenPostgres(dsn string) (*sql.DB, error) {
	ensurePGDriverRegistered()
	conn, err := sql.Open(pgWrapperDriverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	conn.SetMaxOpenConns(25)
	conn.SetMaxIdleConns(10)
	conn.SetConnMaxLifetime(30 * time.Minute)
	conn.SetConnMaxIdleTime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	// Serialize schema initialization when several HA nodes boot together.
	guard, err := conn.BeginTx(ctx, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if _, err = guard.ExecContext(ctx, "SELECT pg_advisory_xact_lock(49632304)"); err == nil {
		err = migratePostgres(conn)
	}
	_ = guard.Rollback()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("migrate postgres: %w", err)
	}
	return conn, nil
}

// MaskDSN redacts any password in a PostgreSQL connection URI for safe logging.
func MaskDSN(dsn string) string {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil || u.Scheme == "" {
		return "postgres://***"
	}
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), "***")
		}
	}
	return u.String()
}

var (
	reAutoInc  = regexp.MustCompile(`(?i)\bINTEGER\s+PRIMARY\s+KEY\s+AUTOINCREMENT\b`)
	reInteger  = regexp.MustCompile(`(?i)\bINTEGER\b`)
	reDatetime = regexp.MustCompile(`(?i)\bDATETIME\b`)
	reReal     = regexp.MustCompile(`(?i)\bREAL\b`)
	reBlob     = regexp.MustCompile(`(?i)\bBLOB\b`)
)

// TranslateSchemaToPostgres converts the embedded SQLite DDL schema into PostgreSQL 17-compatible DDL.
// Note that SQLite INTEGER is 64-bit signed, so mapping INTEGER -> BIGINT preserves 64-bit byte counts and timestamps.
func TranslateSchemaToPostgres(sqliteDDL string) string {
	out := reAutoInc.ReplaceAllString(sqliteDDL, "BIGSERIAL PRIMARY KEY")
	out = reInteger.ReplaceAllString(out, "BIGINT")
	out = reDatetime.ReplaceAllString(out, "TIMESTAMPTZ")
	out = reReal.ReplaceAllString(out, "DOUBLE PRECISION")
	out = reBlob.ReplaceAllString(out, "BYTEA")
	return out
}

func migratePostgres(conn *sql.DB) error {
	if _, err := conn.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version BIGINT PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`); err != nil {
		return fmt.Errorf("create postgres schema_migrations: %w", err)
	}
	applied := map[int]bool{}
	rows, err := conn.Query(`SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("read postgres schema_migrations: %w", err)
	}
	for rows.Next() {
		var v int
		if rows.Scan(&v) == nil {
			applied[v] = true
		}
	}
	_ = rows.Close()

	if !applied[1] {
		pgDDL := TranslateSchemaToPostgres(schemaSQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres DDL (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, 1, "0001_baseline_v0_5_schema"); err != nil {
			return fmt.Errorf("record postgres migration 1: %w", err)
		}
	}
	if !applied[2] {
		// Idempotent column additions for existing PostgreSQL deployments.
		alterStmts := []string{
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_enabled BIGINT NOT NULL DEFAULT 0`,
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_secret_enc TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_enrolled_at TIMESTAMPTZ`,
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS tenant_id BIGINT`,
			`ALTER TABLE users ADD COLUMN IF NOT EXISTS email TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS prev_hash TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS entry_hash TEXT NOT NULL DEFAULT ''`,
		}
		for _, stmt := range alterStmts {
			if _, err := conn.Exec(stmt); err != nil {
				return fmt.Errorf("alter postgres table: %w", err)
			}
		}
		if _, err := conn.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, 2, "0002_legacy_columns_and_tenant_roles"); err != nil {
			return fmt.Errorf("record postgres migration 2: %w", err)
		}
	}
	if !applied[3] {
		if _, err := conn.Exec(`ALTER TABLE users ADD COLUMN IF NOT EXISTS oidc_sub TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("exec postgres migration 3: %w", err)
		}
		if _, err := conn.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, 3, "0003_users_oidc_sub"); err != nil {
			return fmt.Errorf("record postgres migration 3: %w", err)
		}
	}
	if !applied[4] {
		pgDDL := TranslateSchemaToPostgres(migration0004SQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres migration 4 (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec(`INSERT INTO schema_migrations (version, name) VALUES (?, ?)`, 4, "0004_v0_6_ha_resource_pools_sdrs"); err != nil {
			return fmt.Errorf("record postgres migration 4: %w", err)
		}
	}
	if !applied[5] {
		if _, err := conn.Exec(TranslateSchemaToPostgres(migration0005SQL)); err != nil {
			return err
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 5, "0005_storage_moves"); err != nil {
			return err
		}
	}
	if !applied[6] {
		for name, def := range drsGainColumns {
			if _, err := conn.Exec("ALTER TABLE storage_drs_config ADD COLUMN IF NOT EXISTS " + name + " " + def); err != nil {
				return err
			}
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 6, "0006_storage_drs_gain"); err != nil {
			return err
		}
	}
	if !applied[7] {
		pgDDL := TranslateSchemaToPostgres(migration0007SQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres migration 7 (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 7, "0007_v0_7_sdn_ops_k8s"); err != nil {
			return fmt.Errorf("record postgres migration 7: %w", err)
		}
	}
	if !applied[8] {
		pgDDL := TranslateSchemaToPostgres(migration0008SQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres migration 8 (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 8, "0008_v0_7_l7_lb_and_k8s_addons"); err != nil {
			return fmt.Errorf("record postgres migration 8: %w", err)
		}
	}
	if !applied[9] {
		pgDDL := TranslateSchemaToPostgres(migration0009SQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres migration 9 (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec(`ALTER TABLE k8s_cluster_addons ADD COLUMN IF NOT EXISTS manifest_sha256 TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("postgres migration 9 addon digest column: %w", err)
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 9, "0009_v0_8_parity"); err != nil {
			return fmt.Errorf("record postgres migration 9: %w", err)
		}
	}
	if !applied[10] {
		pgDDL := TranslateSchemaToPostgres(migration0010SQL)
		for _, stmt := range splitSQLStatements(pgDDL) {
			if _, err := conn.Exec(stmt); err != nil {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120] + "..."
				}
				return fmt.Errorf("exec postgres migration 10 (%s): %w", preview, err)
			}
		}
		if _, err := conn.Exec("INSERT INTO schema_migrations (version,name) VALUES (?,?)", 10, "0010_v0_10_schedulers_and_backup_center"); err != nil {
			return fmt.Errorf("record postgres migration 10: %w", err)
		}
	}
	return nil
}

func splitSQLStatements(sqlText string) []string {
	var stmts []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	for i := 0; i < len(sqlText); i++ {
		ch := sqlText[i]
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		}
		if ch == ';' && !inSingle && !inDouble {
			s := strings.TrimSpace(cur.String())
			if s != "" {
				stmts = append(stmts, s)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(ch)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		stmts = append(stmts, s)
	}
	return stmts
}

var reInsertOrIgnore = regexp.MustCompile(`(?i)\bINSERT\s+OR\s+IGNORE\s+INTO\b`)

// RewriteSQLForPostgres transparently adapts SQLite-style queries (`?` placeholders, `INSERT OR IGNORE`,
// and diagnostic `PRAGMA` calls) to PostgreSQL syntax.
func RewriteSQLForPostgres(query string) string {
	trimmed := strings.TrimSpace(query)
	lower := strings.ToLower(trimmed)
	switch lower {
	case "pragma journal_mode", "pragma journal_mode;":
		return "SELECT 'postgresql'"
	case "pragma page_count", "pragma page_count;":
		return "SELECT COALESCE(pg_database_size(current_database()) / 8192, 0)"
	case "pragma page_size", "pragma page_size;":
		return "SELECT 8192"
	}

	out := query
	if reInsertOrIgnore.MatchString(out) {
		out = reInsertOrIgnore.ReplaceAllString(out, "INSERT INTO")
		// Append ON CONFLICT DO NOTHING if not already present.
		if !strings.Contains(strings.ToLower(out), "on conflict") {
			hasSemi := strings.HasSuffix(strings.TrimSpace(out), ";")
			clean := strings.TrimRight(strings.TrimSpace(out), ";")
			out = clean + " ON CONFLICT DO NOTHING"
			if hasSemi {
				out += ";"
			}
		}
	}

	return replaceQuestionMarks(out)
}

func replaceQuestionMarks(q string) string {
	if !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	b.Grow(len(q) + 16)
	inSingle := false
	inDouble := false
	inLineComment := false
	paramIdx := 1

	for i := 0; i < len(q); i++ {
		ch := q[i]
		if inLineComment {
			b.WriteByte(ch)
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if !inSingle && !inDouble && ch == '-' && i+1 < len(q) && q[i+1] == '-' {
			inLineComment = true
			b.WriteByte(ch)
			continue
		}
		if ch == '\'' && !inDouble {
			b.WriteByte(ch)
			if inSingle && i+1 < len(q) && q[i+1] == '\'' {
				// Escaped single quote inside literal.
				b.WriteByte(q[i+1])
				i++
				continue
			}
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			b.WriteByte(ch)
			continue
		}
		if ch == '?' && !inSingle && !inDouble {
			fmt.Fprintf(&b, "$%d", paramIdx)
			paramIdx++
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// --- Transparent database/sql/driver wrapper for pgx/v5 ---

type pgCompatDriver struct {
	base driver.Driver
}

func (d *pgCompatDriver) Open(name string) (driver.Conn, error) {
	c, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &pgCompatConn{Conn: c}, nil
}

func (d *pgCompatDriver) OpenConnector(name string) (driver.Connector, error) {
	if dc, ok := d.base.(driver.DriverContext); ok {
		baseConn, err := dc.OpenConnector(name)
		if err != nil {
			return nil, err
		}
		return &pgCompatConnector{base: baseConn, drv: d}, nil
	}
	return nil, driver.ErrSkip
}

type pgCompatConnector struct {
	base driver.Connector
	drv  *pgCompatDriver
}

func (c *pgCompatConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &pgCompatConn{Conn: conn}, nil
}

func (c *pgCompatConnector) Driver() driver.Driver {
	return c.drv
}

type pgCompatConn struct {
	driver.Conn
}

func (c *pgCompatConn) Prepare(query string) (driver.Stmt, error) {
	return c.Conn.Prepare(RewriteSQLForPostgres(query))
}

func (c *pgCompatConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if pc, ok := c.Conn.(driver.ConnPrepareContext); ok {
		return pc.PrepareContext(ctx, RewriteSQLForPostgres(query))
	}
	return c.Conn.Prepare(RewriteSQLForPostgres(query))
}

func (c *pgCompatConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := c.Conn.(driver.ExecerContext); ok {
		return ec.ExecContext(ctx, RewriteSQLForPostgres(query), args)
	}
	return nil, driver.ErrSkip
}

func (c *pgCompatConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := c.Conn.(driver.QueryerContext); ok {
		return qc.QueryContext(ctx, RewriteSQLForPostgres(query), args)
	}
	return nil, driver.ErrSkip
}

func (c *pgCompatConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *pgCompatConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if b, ok := c.Conn.(driver.ConnBeginTx); ok {
		return b.BeginTx(ctx, opts)
	}
	return c.Conn.Begin()
}

func (c *pgCompatConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *pgCompatConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func IsPostgres(conn *sql.DB) bool { _, ok := conn.Driver().(*pgCompatDriver); return ok }
