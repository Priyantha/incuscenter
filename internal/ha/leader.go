// Package ha provides database-backed Active/Standby leader election and peer
// heartbeating for multi-node IncusCenter Control-Plane High Availability.
package ha

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"sync"
	"time"
)

const DefaultLeaseName = "incuscenter-leader"

// LeaseInfo describes the currently held control-plane leader lease.
type LeaseInfo struct {
	LeaseName      string    `json:"lease_name"`
	HolderID       string    `json:"holder_id"`
	HolderHostname string    `json:"holder_hostname"`
	HolderEndpoint string    `json:"holder_endpoint"`
	LeaseEpoch     int64     `json:"lease_epoch"`
	AcquiredAt     time.Time `json:"acquired_at"`
	RenewedAt      time.Time `json:"renewed_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Expired        bool      `json:"expired"`
}

// PeerInfo describes a single IncusCenter control-plane node registered in the shared DB.
type PeerInfo struct {
	NodeID          string    `json:"node_id"`
	Hostname        string    `json:"hostname"`
	APIURL          string    `json:"api_url"`
	Role            string    `json:"role"` // leader | standby
	Version         string    `json:"version"`
	DBDriver        string    `json:"db_driver"`
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	Online          bool      `json:"online"`
	Self            bool      `json:"self"`
}

// StatusSnapshot summarizes the control-plane HA cluster state for API & UI.
type StatusSnapshot struct {
	NodeID           string     `json:"node_id"`
	Hostname         string     `json:"hostname"`
	Role             string     `json:"role"`
	IsLeader         bool       `json:"is_leader"`
	LeaseEpoch       int64      `json:"lease_epoch"`
	DBDriver         string     `json:"db_driver"`
	MultiNodeCapable bool       `json:"multi_node_capable"`
	LeaseTTLSeconds  int        `json:"lease_ttl_seconds"`
	Lease            *LeaseInfo `json:"lease,omitempty"`
	Peers            []PeerInfo `json:"peers"`
}

// Coordinator manages leader lease acquisition, periodic renewal, and peer heartbeats.
type Coordinator struct {
	db        *sql.DB
	nodeID    string
	hostname  string
	apiURL    string
	version   string
	dbDriver  string
	leaseName string
	leaseTTL  time.Duration
	renewInt  time.Duration

	mu       sync.RWMutex
	isLeader bool
	epoch    int64
}

// NewCoordinator creates a new Control-Plane HA Coordinator.
func NewCoordinator(db *sql.DB, nodeID, apiURL, version, dbDriver string, leaseTTL time.Duration) *Coordinator {
	if nodeID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		hn, _ := os.Hostname()
		if hn == "" {
			hn = "node"
		}
		nodeID = fmt.Sprintf("%s-%s", hn, hex.EncodeToString(b[:]))
	}
	hn, _ := os.Hostname()
	if leaseTTL < 3*time.Second {
		leaseTTL = 15 * time.Second
	}
	renewInt := leaseTTL / 3
	if renewInt < time.Second {
		renewInt = time.Second
	}
	if dbDriver == "" {
		dbDriver = "sqlite"
	}
	return &Coordinator{
		db:        db,
		nodeID:    nodeID,
		hostname:  hn,
		apiURL:    apiURL,
		version:   version,
		dbDriver:  dbDriver,
		leaseName: DefaultLeaseName,
		leaseTTL:  leaseTTL,
		renewInt:  renewInt,
	}
}

// NodeID returns this control-plane node's unique identifier.
func (c *Coordinator) NodeID() string {
	return c.nodeID
}

// IsLeader returns true if this node currently holds a valid active leader lease.
func (c *Coordinator) IsLeader() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isLeader
}

// Epoch returns the current monotonic lease epoch observed by this node.
func (c *Coordinator) Epoch() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.epoch
}

// Start begins the background leader-election and peer-heartbeat loop.
func (c *Coordinator) Start(ctx context.Context) {
	_, _ = c.TryAcquireOrRenew(ctx)
	go func() {
		ticker := time.NewTicker(c.renewInt)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				// Best-effort graceful step-down on shutdown so standby takes over immediately.
				sdCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = c.StepDown(sdCtx)
				cancel()
				return
			case <-ticker.C:
				_, _ = c.TryAcquireOrRenew(ctx)
			}
		}
	}()
}

// TryAcquireOrRenew attempts to acquire an expired/absent lease or renew our existing lease atomically.
func (c *Coordinator) TryAcquireOrRenew(ctx context.Context) (bool, error) {
	now := time.Now().UTC()
	exp := now.Add(c.leaseTTL)

	// Ensure a lease row exists (atomic insert-if-absent; ignores conflict if another node already inserted).
	_, _ = c.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO ha_control_plane_leases
		(lease_name, holder_id, holder_hostname, holder_endpoint, lease_epoch, acquired_at, renewed_at, expires_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?)
	`, c.leaseName, c.nodeID, c.hostname, c.apiURL, now, now, exp)

	// Case 1: Renew if we are already the active (non-expired) holder (preserve epoch & acquired_at).
	res, err := c.db.ExecContext(ctx, `
		UPDATE ha_control_plane_leases
		SET holder_hostname = ?, holder_endpoint = ?, renewed_at = ?, expires_at = ?
		WHERE lease_name = ? AND holder_id = ? AND expires_at > ?
	`, c.hostname, c.apiURL, now, exp, c.leaseName, c.nodeID, now)
	if err != nil {
		c.setRole(false, 0)
		return false, err
	}
	aff, _ := res.RowsAffected()

	// Case 2: Take over atomically if the current leader's lease has expired (bump monotonic lease_epoch!).
	if aff == 0 {
		res2, err2 := c.db.ExecContext(ctx, `
			UPDATE ha_control_plane_leases
			SET holder_id = ?, holder_hostname = ?, holder_endpoint = ?,
			    lease_epoch = lease_epoch + 1, acquired_at = ?, renewed_at = ?, expires_at = ?
			WHERE lease_name = ? AND expires_at <= ?
		`, c.nodeID, c.hostname, c.apiURL, now, now, exp, c.leaseName, now)
		if err2 != nil {
			c.setRole(false, 0)
			return false, err2
		}
		aff, _ = res2.RowsAffected()
	}

	// Read back authoritative lease state to confirm ownership & monotonic epoch.
	var holder string
	var epoch int64
	var expires time.Time
	if err := c.db.QueryRowContext(ctx, `
		SELECT holder_id, lease_epoch, expires_at FROM ha_control_plane_leases WHERE lease_name = ?
	`, c.leaseName).Scan(&holder, &epoch, &expires); err != nil {
		c.setRole(false, 0)
		return false, err
	}

	leader := holder == c.nodeID && expires.After(now)
	c.setRole(leader, epoch)
	_ = c.upsertPeerHeartbeat(ctx, leader, now)
	return leader, nil
}

// StepDown voluntarily expires our leader lease so a standby node can immediately take over.
func (c *Coordinator) StepDown(ctx context.Context) error {
	now := time.Now().UTC()
	past := now.Add(-1 * time.Second)
	_, err := c.db.ExecContext(ctx, `
		UPDATE ha_control_plane_leases
		SET expires_at = ?
		WHERE lease_name = ? AND holder_id = ?
	`, past, c.leaseName, c.nodeID)
	c.setRole(false, c.Epoch())
	_ = c.upsertPeerHeartbeat(ctx, false, now)
	return err
}

func (c *Coordinator) setRole(leader bool, epoch int64) {
	c.mu.Lock()
	c.isLeader = leader
	if epoch > 0 {
		c.epoch = epoch
	}
	c.mu.Unlock()
}

func (c *Coordinator) upsertPeerHeartbeat(ctx context.Context, leader bool, now time.Time) error {
	role := "standby"
	if leader {
		role = "leader"
	}
	_, err := c.db.ExecContext(ctx, `
		INSERT INTO ha_control_plane_peers (node_id, hostname, api_url, role, version, db_driver, last_heartbeat_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			hostname = excluded.hostname,
			api_url = excluded.api_url,
			role = excluded.role,
			version = excluded.version,
			db_driver = excluded.db_driver,
			last_heartbeat_at = excluded.last_heartbeat_at
	`, c.nodeID, c.hostname, c.apiURL, role, c.version, c.dbDriver, now)
	return err
}

// Status returns the full control-plane HA status snapshot including active lease and peers.
func (c *Coordinator) Status(ctx context.Context) StatusSnapshot {
	now := time.Now().UTC()
	snap := StatusSnapshot{
		NodeID:           c.nodeID,
		Hostname:         c.hostname,
		Role:             "standby",
		IsLeader:         c.IsLeader(),
		LeaseEpoch:       c.Epoch(),
		DBDriver:         c.dbDriver,
		MultiNodeCapable: c.dbDriver == "postgres" || c.dbDriver == "postgresql",
		LeaseTTLSeconds:  int(c.leaseTTL.Seconds()),
		Peers:            []PeerInfo{},
	}
	if snap.IsLeader {
		snap.Role = "leader"
	}

	var l LeaseInfo
	if err := c.db.QueryRowContext(ctx, `
		SELECT lease_name, holder_id, holder_hostname, holder_endpoint, lease_epoch, acquired_at, renewed_at, expires_at
		FROM ha_control_plane_leases WHERE lease_name = ?
	`, c.leaseName).Scan(&l.LeaseName, &l.HolderID, &l.HolderHostname, &l.HolderEndpoint, &l.LeaseEpoch, &l.AcquiredAt, &l.RenewedAt, &l.ExpiresAt); err == nil {
		l.Expired = !l.ExpiresAt.After(now)
		snap.Lease = &l
		snap.LeaseEpoch = l.LeaseEpoch
	}

	rows, err := c.db.QueryContext(ctx, `
		SELECT node_id, hostname, api_url, role, version, db_driver, last_heartbeat_at
		FROM ha_control_plane_peers ORDER BY last_heartbeat_at DESC
	`)
	if err == nil {
		defer rows.Close()
		staleCutoff := now.Add(-(c.leaseTTL * 2))
		for rows.Next() {
			var p PeerInfo
			if rows.Scan(&p.NodeID, &p.Hostname, &p.APIURL, &p.Role, &p.Version, &p.DBDriver, &p.LastHeartbeatAt) == nil {
				p.Online = p.LastHeartbeatAt.After(staleCutoff)
				p.Self = p.NodeID == c.nodeID
				snap.Peers = append(snap.Peers, p)
			}
		}
	}
	return snap
}
