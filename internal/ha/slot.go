package ha

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Slot holds a process-lifetime lock. PostgreSQL HA participants share the
// lock, excluding standalone deployments even during a rolling restart.
type Slot struct {
	mu     sync.Mutex
	pg     *pgx.Conn
	sqlite *sql.DB
	conn   *sql.Conn
	lost   bool
}

func AcquireSlot(ctx context.Context, mode, driver, path, dsn string) (*Slot, error) {
	if mode != "standalone" && mode != "active_standby" {
		return nil, fmt.Errorf("unknown control-plane mode %q", mode)
	}
	s := &Slot{}
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres", "postgresql", "pg", "pgx":
		if strings.TrimSpace(dsn) == "" {
			return nil, fmt.Errorf("PostgreSQL requires a DSN")
		}
		c, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return nil, err
		}
		s.pg = c
		query := "SELECT pg_try_advisory_lock(49632301)"
		if mode == "active_standby" {
			query = "SELECT pg_try_advisory_lock_shared(49632301)"
		}
		var ok bool
		if err = c.QueryRow(ctx, query).Scan(&ok); err != nil || !ok {
			s.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("control-plane slot already held")
		}
	default:
		if mode != "standalone" {
			return nil, fmt.Errorf("active_standby requires PostgreSQL")
		}
		// Keep the exclusive transaction off the application database, so normal
		// WAL reads and writes remain available. SQLite releases it on process exit.
		d, err := sql.Open("sqlite", path+".singleton")
		if err != nil {
			return nil, err
		}
		s.sqlite = d
		s.conn, err = d.Conn(ctx)
		if err == nil {
			_, err = s.conn.ExecContext(ctx, "BEGIN EXCLUSIVE")
		}
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("standalone slot unavailable: %w", err)
		}
	}
	return s, nil
}

func (s *Slot) Valid() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lost {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if s.pg != nil {
		s.lost = s.pg.Ping(ctx) != nil
	} else {
		s.lost = s.conn.PingContext(ctx) != nil
	}
	return !s.lost
}

func (s *Slot) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lost = true
	if s.pg != nil {
		s.pg.Close(context.Background())
	}
	if s.conn != nil {
		s.conn.Close()
	}
	if s.sqlite != nil {
		s.sqlite.Close()
	}
}
