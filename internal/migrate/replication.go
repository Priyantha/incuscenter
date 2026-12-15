package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sync"
	"time"

	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
)

// ReplicationJob defines a scheduled incremental cross-host replication job (BK03, BK04).
type ReplicationJob struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	SourceHostID    string     `json:"source_host_id"`
	SourceProject   string     `json:"source_project"`
	InstanceName    string     `json:"instance_name"`
	TargetHostID    string     `json:"target_host_id"`
	TargetProject   string     `json:"target_project"`
	TargetName      string     `json:"target_name"`
	TargetPool      string     `json:"target_pool"`
	TargetNetwork   string     `json:"target_network"`
	InstanceOnly    bool       `json:"instance_only"`
	IntervalMinutes int        `json:"interval_minutes"`
	Enabled         bool       `json:"enabled"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	LastStatus      string     `json:"last_status"`
	LastBytes       int64      `json:"last_bytes"`
	LastError       string     `json:"last_error,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// ReplicationScheduler periodically executes enabled cross-host replication jobs using
// the IncusCenter SSH/mTLS relay with incremental --refresh delta-sync.
type ReplicationScheduler struct {
	db        *sql.DB
	collector *collector.Manager
	engine    *Engine

	mu      sync.Mutex
	running map[string]bool
}

func NewReplicationScheduler(db *sql.DB, col *collector.Manager) *ReplicationScheduler {
	return &ReplicationScheduler{
		db:        db,
		collector: col,
		engine:    NewEngine(col),
		running:   make(map[string]bool),
	}
}

// Start runs a background loop checking every minute for due replication jobs.
func (rs *ReplicationScheduler) Start(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rs.runDueJobs(ctx)
		}
	}
}

func (rs *ReplicationScheduler) runDueJobs(ctx context.Context) {
	jobs, err := rs.List(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		interval := time.Duration(j.IntervalMinutes) * time.Minute
		if interval < 15*time.Minute {
			interval = 15 * time.Minute
		}
		if j.LastRunAt != nil && now.Sub(*j.LastRunAt) < interval {
			continue
		}
		go func(jobID string) {
			runCtx, cancel := context.WithTimeout(ctx, 45*time.Minute)
			defer cancel()
			if _, err := rs.RunJob(runCtx, jobID, nil); err != nil {
				log.Printf("replication job %s failed: %v", jobID, err)
			}
		}(j.ID)
	}
}

func (rs *ReplicationScheduler) List(ctx context.Context) ([]ReplicationJob, error) {
	rows, err := rs.db.QueryContext(ctx, `
		SELECT id, name, source_host_id, source_project, instance_name, target_host_id, target_project,
		       target_name, target_pool, target_network, instance_only, interval_minutes, enabled,
		       last_run_at, last_status, last_bytes, last_error, created_at
		FROM replication_jobs ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []ReplicationJob{}
	for rows.Next() {
		var j ReplicationJob
		var instOnly, enabled int
		var lastRun sql.NullTime
		if err := rows.Scan(
			&j.ID, &j.Name, &j.SourceHostID, &j.SourceProject, &j.InstanceName,
			&j.TargetHostID, &j.TargetProject, &j.TargetName, &j.TargetPool, &j.TargetNetwork,
			&instOnly, &j.IntervalMinutes, &enabled, &lastRun, &j.LastStatus, &j.LastBytes,
			&j.LastError, &j.CreatedAt,
		); err != nil {
			return nil, err
		}
		j.InstanceOnly = instOnly == 1
		j.Enabled = enabled == 1
		if lastRun.Valid {
			t := lastRun.Time
			j.LastRunAt = &t
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (rs *ReplicationScheduler) Get(ctx context.Context, id string) (*ReplicationJob, error) {
	jobs, err := rs.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range jobs {
		if jobs[i].ID == id {
			return &jobs[i], nil
		}
	}
	return nil, fmt.Errorf("replication job %q not found", id)
}

func (rs *ReplicationScheduler) Create(ctx context.Context, j ReplicationJob) (*ReplicationJob, error) {
	if j.ID == "" {
		hex, err := crypto.RandomHex(6)
		if err != nil {
			return nil, err
		}
		j.ID = "repl-" + hex
	}
	if j.SourceProject == "" {
		j.SourceProject = "default"
	}
	if j.TargetProject == "" {
		j.TargetProject = j.SourceProject
	}
	if j.TargetName == "" {
		j.TargetName = j.InstanceName + "-replica"
	}
	if j.Name == "" {
		j.Name = fmt.Sprintf("%s → %s", j.InstanceName, j.TargetName)
	}
	if j.IntervalMinutes < 15 {
		j.IntervalMinutes = 1440
	}
	instOnly := 0
	if j.InstanceOnly {
		instOnly = 1
	}
	enabled := 1
	if !j.Enabled {
		enabled = 0
	}
	_, err := rs.db.ExecContext(ctx, `
		INSERT INTO replication_jobs (
			id, name, source_host_id, source_project, instance_name, target_host_id, target_project,
			target_name, target_pool, target_network, instance_only, interval_minutes, enabled
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.Name, j.SourceHostID, j.SourceProject, j.InstanceName, j.TargetHostID, j.TargetProject,
		j.TargetName, j.TargetPool, j.TargetNetwork, instOnly, j.IntervalMinutes, enabled)
	if err != nil {
		return nil, err
	}
	return rs.Get(ctx, j.ID)
}

func (rs *ReplicationScheduler) Delete(ctx context.Context, id string) error {
	_, err := rs.db.ExecContext(ctx, `DELETE FROM replication_jobs WHERE id = ?`, id)
	return err
}

// RunJob executes a single replication pass (full copy on first run, incremental --refresh thereafter).
func (rs *ReplicationScheduler) RunJob(ctx context.Context, id string, progress ProgressFunc) (int64, error) {
	rs.mu.Lock()
	if rs.running[id] {
		rs.mu.Unlock()
		return 0, fmt.Errorf("replication job %s is already running", id)
	}
	rs.running[id] = true
	rs.mu.Unlock()
	defer func() {
		rs.mu.Lock()
		delete(rs.running, id)
		rs.mu.Unlock()
	}()

	job, err := rs.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	if progress == nil {
		progress = func(int, string) {}
	}

	now := time.Now().UTC()
	_, _ = rs.db.ExecContext(ctx, `UPDATE replication_jobs SET last_status = 'running', last_error = '' WHERE id = ?`, id)

	srcConn, srcHost, err := rs.collector.GetConnector(ctx, job.SourceHostID)
	if err != nil {
		rs.recordResult(id, now, "failed", 0, err.Error())
		return 0, err
	}
	dstConn, dstHost, err := rs.collector.GetConnector(ctx, job.TargetHostID)
	if err != nil {
		rs.recordResult(id, now, "failed", 0, err.Error())
		return 0, err
	}

	progress(10, fmt.Sprintf("Reading %s from %s", job.InstanceName, srcHost.Name))
	srcInst, err := srcConn.GetInstance(ctx, job.SourceProject, job.InstanceName)
	if err != nil {
		rs.recordResult(id, now, "failed", 0, err.Error())
		return 0, err
	}

	// Determine whether the replica already exists on target -> use incremental --refresh!
	_, dstExistsErr := dstConn.GetInstance(ctx, job.TargetProject, job.TargetName)
	useRefresh := dstExistsErr == nil

	dstSnap, _ := rs.collector.GetHostSnapshot(ctx, job.TargetHostID)
	req := Request{
		SourceHostID:  job.SourceHostID,
		SourceProject: job.SourceProject,
		InstanceName:  job.InstanceName,
		TargetHostID:  job.TargetHostID,
		TargetProject: job.TargetProject,
		TargetName:    job.TargetName,
		TargetPool:    job.TargetPool,
		TargetNetwork: job.TargetNetwork,
		Mode:          ModeCold,
		InstanceOnly:  job.InstanceOnly,
	}
	spec := buildTargetSpec(srcInst, dstSnap, req)
	spec.Live = false
	spec.Refresh = useRefresh

	modeLabel := "initial full copy"
	if useRefresh {
		modeLabel = "incremental delta-sync (--refresh)"
	}
	progress(25, fmt.Sprintf("Replicating %s → %s/%s (%s)", srcHost.Name, dstHost.Name, job.TargetName, modeLabel))

	nBytes, err := relayPass(ctx, srcConn, dstConn, job.SourceProject, job.InstanceName, job.TargetProject, spec, 0, func(b int64) {
		progress(60, fmt.Sprintf("Relaying %s (%s)", modeLabel, formatBytes(b)))
	})
	if err != nil {
		rs.recordResult(id, now, "failed", nBytes, err.Error())
		return nBytes, err
	}

	rs.recordResult(id, time.Now().UTC(), "succeeded", nBytes, "")
	rs.collector.PollHost(ctx, job.TargetHostID)
	progress(100, fmt.Sprintf("Replica synced (%s, %s)", modeLabel, formatBytes(nBytes)))
	return nBytes, nil
}

func (rs *ReplicationScheduler) recordResult(id string, at time.Time, status string, bytes int64, errMsg string) {
	_, _ = rs.db.Exec(`
		UPDATE replication_jobs
		SET last_run_at = ?, last_status = ?, last_bytes = ?, last_error = ?
		WHERE id = ?
	`, at, status, bytes, errMsg, id)
}
