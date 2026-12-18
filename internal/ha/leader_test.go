package ha

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"incuscenter/internal/db"
)

func TestControlPlaneHALeaderElectionAndFailover(t *testing.T) {
	conn, err := db.Open(filepath.Join(t.TempDir(), "ha.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer conn.Close()

	ctx := context.Background()
	nodeA := NewCoordinator(conn, "cp-node-a", "https://cp-a.example.com", "v0.6.0", "postgres", 3*time.Second)
	nodeB := NewCoordinator(conn, "cp-node-b", "https://cp-b.example.com", "v0.6.0", "postgres", 3*time.Second)

	// 1. Node A acquires initial leadership (epoch 1); Node B remains standby.
	isLeaderA, err := nodeA.TryAcquireOrRenew(ctx)
	if err != nil || !isLeaderA {
		t.Fatalf("expected nodeA to become leader, got leader=%v err=%v", isLeaderA, err)
	}
	isLeaderB, err := nodeB.TryAcquireOrRenew(ctx)
	if err != nil || isLeaderB {
		t.Fatalf("expected nodeB to stay standby while nodeA holds valid lease, got leader=%v err=%v", isLeaderB, err)
	}
	if nodeA.Epoch() != 1 {
		t.Fatalf("expected initial epoch=1, got %d", nodeA.Epoch())
	}

	// 2. Planned step-down by Node A -> Node B immediately takes over with epoch 2!
	if err := nodeA.StepDown(ctx); err != nil {
		t.Fatalf("nodeA StepDown: %v", err)
	}
	if nodeA.IsLeader() {
		t.Fatalf("expected nodeA IsLeader=false after StepDown")
	}
	isLeaderB, err = nodeB.TryAcquireOrRenew(ctx)
	if err != nil || !isLeaderB {
		t.Fatalf("expected nodeB to acquire leadership after nodeA StepDown, got leader=%v err=%v", isLeaderB, err)
	}
	if nodeB.Epoch() != 2 {
		t.Fatalf("expected incremented epoch=2 on takeover, got %d", nodeB.Epoch())
	}

	// 3. Simulated crash of Node B (expired lease) -> Node A automatically recovers with epoch 3!
	_, _ = conn.ExecContext(ctx, `UPDATE ha_control_plane_leases SET expires_at = ? WHERE lease_name = ?`, time.Now().UTC().Add(-5*time.Second), DefaultLeaseName)
	isLeaderA, err = nodeA.TryAcquireOrRenew(ctx)
	if err != nil || !isLeaderA {
		t.Fatalf("expected nodeA to recover leadership after lease expiry, got leader=%v err=%v", isLeaderA, err)
	}
	if nodeA.Epoch() != 3 {
		t.Fatalf("expected epoch=3 after automatic crash failover, got %d", nodeA.Epoch())
	}

	snap := nodeA.Status(ctx)
	if !snap.IsLeader || len(snap.Peers) != 2 || !snap.MultiNodeCapable {
		t.Fatalf("unexpected HA status snapshot: %+v", snap)
	}
}
