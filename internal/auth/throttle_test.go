package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/db"
)

func TestLoginThrottling(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "throttle.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer sqlDB.Close()

	svc := NewService(sqlDB, time.Hour, false)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "alice", "Alice", "CorrectPass123!", RoleOperator); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// 5 failed attempts must return identical generic error (no user enumeration)
	for i := 0; i < maxLoginFailures; i++ {
		_, _, _, err := svc.Authenticate(ctx, "alice", "wrong", "203.0.113.10", "test-agent")
		if err == nil || err.Error() != "invalid username or password" {
			t.Fatalf("attempt %d: expected generic invalid error, got %v", i+1, err)
		}
	}

	// 6th attempt from same IP must be throttled (even with correct password)
	if _, _, _, err := svc.Authenticate(ctx, "alice", "CorrectPass123!", "203.0.113.10", "test-agent"); !errors.Is(err, ErrLoginThrottled) {
		t.Fatalf("expected ErrLoginThrottled after %d failures, got %v", maxLoginFailures, err)
	}

	// Non-existent user also throttles identically (no user enumeration)
	for i := 0; i < maxLoginFailures; i++ {
		_, _, _, err := svc.Authenticate(ctx, "ghost-user", "wrong", "203.0.113.10", "test-agent")
		if err == nil || err.Error() != "invalid username or password" {
			t.Fatalf("ghost attempt %d: expected generic invalid error, got %v", i+1, err)
		}
	}
	if _, _, _, err := svc.Authenticate(ctx, "ghost-user", "wrong", "203.0.113.10", "test-agent"); !errors.Is(err, ErrLoginThrottled) {
		t.Fatalf("expected ErrLoginThrottled for non-existent user too, got %v", err)
	}

	// Different IP is not locked and succeeds, resetting its own bucket
	u, tok, _, err := svc.Authenticate(ctx, "alice", "CorrectPass123!", "203.0.113.99", "test-agent")
	if err != nil || u == nil || tok == "" {
		t.Fatalf("expected login from different IP to succeed, got user=%v err=%v", u, err)
	}
}

func TestArgon2DummyHashRunsForUnknownUser(t *testing.T) {
	sqlDB, err := db.Open(filepath.Join(t.TempDir(), "timing.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer sqlDB.Close()

	svc := NewService(sqlDB, time.Hour, false)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "known", "Known", "CorrectPass123!", RoleViewer); err != nil {
		t.Fatalf("create user: %v", err)
	}

	t0 := time.Now()
	if _, err := svc.VerifyCredentials(ctx, "does-not-exist", "wrong"); err == nil {
		t.Fatal("expected error for unknown user")
	}
	dUnknown := time.Since(t0)

	t1 := time.Now()
	if _, err := svc.VerifyCredentials(ctx, "known", "wrong"); err == nil {
		t.Fatal("expected error for wrong password")
	}
	dKnown := time.Since(t1)

	if dUnknown < 20*time.Millisecond || dKnown < 20*time.Millisecond {
		t.Fatalf("expected Argon2id work (>=20ms) for both unknown (%v) and known (%v) users", dUnknown, dKnown)
	}
}
