// Package ha provides database-backed Active/Standby leader election and peer
// heartbeating for multi-node IncusCenter Control-Plane High Availability.
package ha

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"incuscenter/internal/db"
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

	election   sync.Mutex
	pauseUntil time.Time
	mu         sync.RWMutex
	isLeader   bool
	epoch      int64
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return c.Owns(ctx, c.Epoch())
}

// Use the shared server clock for PostgreSQL, including on nodes with skew.
func (c *Coordinator) now(ctx context.Context) (time.Time, error) {
	if db.IsPostgres(c.db) {
		var t time.Time
		err := c.db.QueryRowContext(ctx, "SELECT clock_timestamp()").Scan(&t)
		return t.UTC(), err
	}
	return time.Now().UTC(), nil
}

func (c *Coordinator) Owns(ctx context.Context, epoch int64) bool {
	if ctx.Err() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c.mu.RLock()
	local := c.isLeader && epoch == c.epoch
	c.mu.RUnlock()
	if !local {
		return false
	}
	var expiry time.Time
	err := c.db.QueryRowContext(ctx, "SELECT expires_at FROM ha_control_plane_leases WHERE lease_name=? AND holder_id=? AND lease_epoch=?", c.leaseName, c.nodeID, epoch).Scan(&expiry)
	now, e := c.now(ctx)
	if err != nil || e != nil || !expiry.After(now) {
		if ctx.Err() == context.Canceled {
			return false
		}
		c.mu.Lock()
		if epoch == c.epoch {
			c.isLeader = false
		}
		c.mu.Unlock()
		return false
	}
	return true
}

func (c *Coordinator) ownedEpoch() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.isLeader {
		return -1
	}
	return c.epoch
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
				renew, cancel := context.WithTimeout(ctx, c.renewInt)
				_, _ = c.acquire(renew, true)
				cancel()
			}
		}
	}()
}

// TryAcquireOrRenew attempts to acquire an expired/absent lease or renew our existing lease atomically.
func (c *Coordinator) TryAcquireOrRenew(ctx context.Context) (bool, error) {
	return c.acquire(ctx, false)
}
func (c *Coordinator) acquire(ctx context.Context, automatic bool) (bool, error) {
	c.election.Lock()
	defer c.election.Unlock()
	if automatic && time.Now().Before(c.pauseUntil) {
		return false, nil
	}
	now, e := c.now(ctx)
	if e != nil {
		c.setRole(false, 0)
		return false, e
	}
	exp := now.Add(c.leaseTTL)

	// Ensure a lease row exists (atomic insert-if-absent; ignores conflict if another node already inserted).
	inserted, insertErr := c.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO ha_control_plane_leases
		(lease_name, holder_id, holder_hostname, holder_endpoint, lease_epoch, acquired_at, renewed_at, expires_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?)
	`, c.leaseName, c.nodeID, c.hostname, c.apiURL, now, now, exp)

	if insertErr != nil {
		c.setRole(false, 0)
		return false, insertErr
	}
	created, _ := inserted.RowsAffected()
	// Case 1: Renew if we are already the active (non-expired) holder (preserve epoch & acquired_at).
	res, err := c.db.ExecContext(ctx, `
		UPDATE ha_control_plane_leases
		SET holder_hostname = ?, holder_endpoint = ?, renewed_at = ?, expires_at = ?
		WHERE lease_name = ? AND holder_id = ? AND expires_at > ? AND lease_epoch = ?
	`, c.hostname, c.apiURL, now, exp, c.leaseName, c.nodeID, now, c.ownedEpoch())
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

	now, e = c.now(ctx)
	if e != nil {
		c.setRole(false, 0)
		return false, e
	}
	leader := (created == 1 || aff == 1) && holder == c.nodeID && expires.After(now)
	c.setRole(leader, epoch)
	_ = c.upsertPeerHeartbeat(ctx, leader, now)
	return leader, nil
}

// StepDown voluntarily expires our leader lease so a standby node can immediately take over.
func (c *Coordinator) StepDown(ctx context.Context) error {
	c.election.Lock()
	defer c.election.Unlock()
	now, err := c.now(ctx)
	if err != nil {
		return err
	}
	epoch := c.Epoch()
	if !c.Owns(ctx, epoch) {
		return fmt.Errorf("not the current lease holder")
	}
	res, err := c.db.ExecContext(ctx, "UPDATE ha_control_plane_leases SET expires_at=? WHERE lease_name=? AND holder_id=? AND lease_epoch=? AND expires_at>?", now.Add(-time.Second), c.leaseName, c.nodeID, epoch, now)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return fmt.Errorf("lease changed")
	}
	c.pauseUntil = time.Now().Add(c.leaseTTL)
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
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	now, clockErr := c.now(ctx)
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
		snap.IsLeader = snap.IsLeader && clockErr == nil && !l.Expired && l.HolderID == c.nodeID && l.LeaseEpoch == snap.LeaseEpoch
		snap.LeaseEpoch = l.LeaseEpoch
	}

	if snap.Lease == nil || !snap.IsLeader {
		snap.IsLeader = false
		snap.Role = "standby"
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

// RunWorkers gives each leadership term a separate cancellation context.
func (c *Coordinator) RunWorkers(ctx context.Context, start func(context.Context)) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	var cancel context.CancelFunc
	var term int64
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	for {
		epoch := c.Epoch()
		valid := c.Owns(ctx, epoch)
		if cancel != nil && (!valid || term != epoch) {
			cancel()
			cancel = nil
		}
		if valid && cancel == nil {
			term = epoch
			cancel = startTerm(ctx, start)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func startTerm(ctx context.Context, start func(context.Context)) context.CancelFunc {
	work, cancel := context.WithCancel(ctx)
	start(work)
	return cancel
}
