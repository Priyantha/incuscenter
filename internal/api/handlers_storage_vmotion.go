package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/db"
	"incuscenter/internal/incus"
)

const maxConcurrentStorageVMotionsPerPool = 2
const storageTimeout = 45 * time.Minute

func (s *Server) registerStorageVMotionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/migrations/storage-vmotion", s.authSvc.RequireRole(auth.RoleOperator, s.handleLiveStorageVMotion))
}

type storageRequest struct {
	HostID                         string `json:"host_id"`
	Project                        string `json:"project"`
	InstanceName                   string `json:"instance_name"`
	TargetPool                     string `json:"target_pool"`
	TargetMember                   string `json:"target_cluster_member"`
	StoragePolicyID                string `json:"storage_policy_id"`
	Live                           *bool  `json:"live"`
	DryRun                         bool   `json:"dry_run"`
	expectedSource                 string
	expectedMember, expectedStatus string
}

type storagePlan struct {
	minimumFree, total int64
	drsThreshold       int
	drsReserved        int64
	storageRequest
	conn                                                 incus.Connector
	source, member, status, driver                       string
	live                                                 bool
	epoch, free, size, available, memoryFree, memoryNeed int64
	active                                               int
}

func (s *Server) planStorage(ctx context.Context, r storageRequest) (*storagePlan, error) {
	epoch := s.controlEpoch()
	conn, _, err := s.collector.GetConnector(ctx, r.HostID)
	if err != nil {
		return nil, err
	}
	inst, err := conn.GetInstance(ctx, r.Project, r.InstanceName)
	if err != nil {
		return nil, err
	}
	if inst == nil || inst.Name != r.InstanceName || inst.Project != r.Project {
		return nil, errors.New("instance identity unavailable")
	}
	if r.expectedStatus != "" && (inst.Location != r.expectedMember || inst.Status != r.expectedStatus) {
		return nil, errors.New("source location or state changed since planning")
	}
	src := inst.ExpandedDevices["root"]["pool"]
	if src == "" || src == r.TargetPool || r.expectedSource != "" && src != r.expectedSource {
		return nil, errors.New("source pool unknown, changed or identical to destination")
	}
	p := &storagePlan{storageRequest: r, conn: conn, source: src, member: inst.Location, status: inst.Status, epoch: epoch, size: incus.RootDiskSize(inst)}
	switch strings.ToLower(inst.Status) {
	case "stopped":
	case "running":
		if inst.Type != "virtual-machine" || r.Live != nil && !*r.Live || !strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true") {
			return nil, errors.New("only stateful VMs can move while running; stop the instance explicitly for an offline move")
		}
		if inst.Location == "" || r.TargetMember == "" || strings.EqualFold(inst.Location, r.TargetMember) {
			return nil, errors.New("live pool change requires a different cluster member")
		}
		p.live = true
	default:
		return nil, errors.New("instance must be stopped or a running stateful VM")
	}
	if r.TargetMember == inst.Location {
		p.TargetMember = ""
	}
	if p.TargetMember != "" {
		members, e := conn.ListClusterMembers(ctx)
		if e != nil {
			return nil, e
		}
		var dst *incus.ClusterMember
		for i := range members {
			if members[i].ServerName == r.TargetMember {
				if dst != nil {
					return nil, errors.New("ambiguous member")
				}
				dst = &members[i]
			}
		}
		if dst == nil || !strings.EqualFold(dst.Status, "Online") {
			return nil, errors.New("destination is not an online cluster member")
		}
		if inst.Architecture == "" || !strings.EqualFold(inst.Architecture, dst.Architecture) {
			return nil, errors.New("destination CPU architecture unavailable or incompatible")
		}
		snaps, e := s.collector.GetAllSnapshots(ctx)
		if e != nil {
			return nil, e
		}
		targetID := ""
		for _, sn := range snaps {
			if dst.URL != "" && strings.EqualFold(strings.TrimRight(sn.Host.Endpoint, "/"), strings.TrimRight(dst.URL, "/")) {
				if targetID != "" {
					return nil, errors.New("ambiguous destination registration")
				}
				targetID = sn.Host.ID
			}
		}
		if targetID == "" {
			for _, rule := range s.loadPlacementAffinityRules(ctx) {
				if !rule.Enabled || !rule.Enforced {
					continue
				}
				for _, name := range rule.Instances {
					if name == inst.Name {
						return nil, errors.New("cannot establish destination identity for enforced affinity")
					}
				}
			}
		}
		if ok, reason := s.checkPlacementAllowed(ctx, snaps, targetID, inst.Name, r.Project); !ok {
			return nil, errors.New(reason)
		}
		p.member = dst.ServerName
		if p.live {
			if e := p.checkCompute(ctx, inst); e != nil {
				return nil, e
			}
		}
	}
	for key, d := range inst.ExpandedDevices {
		if key != "root" && d["type"] == "disk" && d["pool"] != "" && p.TargetMember != "" {
			return nil, fmt.Errorf("cannot verify attached volume %s on destination", key)
		}
	}
	pools, err := p.destinationPools(ctx)
	if err != nil {
		return nil, err
	}
	var target *incus.StoragePool
	for i := range pools {
		if pools[i].Name == r.TargetPool {
			target = &pools[i]
			break
		}
	}
	if target == nil || target.SpaceTotal == nil || target.SpaceUsed == nil || *target.SpaceUsed < 0 || *target.SpaceTotal <= *target.SpaceUsed {
		return nil, errors.New("destination pool missing, full or capacity unavailable")
	}
	p.total = *target.SpaceTotal
	p.free = *target.SpaceTotal - *target.SpaceUsed
	p.driver = target.Driver
	if p.size <= 0 || p.size > p.free {
		return nil, errors.New("root volume size unavailable or insufficient destination capacity")
	}
	if err = s.storagePolicies(ctx, p, target); err != nil {
		return nil, err
	}
	if err = p.slot(ctx, s.db, ""); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *storagePlan) destinationPools(ctx context.Context) ([]incus.StoragePool, error) {
	if c, ok := p.conn.(interface {
		StoragePoolsOn(context.Context, string) ([]incus.StoragePool, error)
	}); ok {
		return c.StoragePoolsOn(ctx, p.member)
	}
	if p.TargetMember != "" {
		return nil, errors.New("member capacity lookup unsupported")
	}
	return p.conn.ListStoragePools(ctx)
}

func (s *Server) storagePolicies(ctx context.Context, p *storagePlan, target *incus.StoragePool) error {
	var bound string
	err := s.db.QueryRowContext(ctx, "SELECT policy_id FROM instance_storage_policies WHERE host_id=? AND project=? AND instance_name=?", p.HostID, p.Project, p.InstanceName).Scan(&bound)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	for _, id := range []string{bound, p.StoragePolicyID} {
		if id == "" {
			continue
		}
		policy, e := s.loadStoragePolicy(ctx, id)
		if e != nil {
			return e
		}
		if policy.Enforced {
			if policy.MinFreeGB > 0 && (target.SpaceUsed == nil || target.SpaceTotal == nil) {
				return errors.New("cannot verify SPBM capacity")
			}
			p.minimumFree = max(p.minimumFree, int64(policy.MinFreeGB)<<30)
			if ok, msg := s.checkPoolPolicy(ctx, p.HostID, p.Project, p.InstanceName, target, policy); !ok {
				return errors.New(msg)
			}
		}
	}
	return nil
}

var storageAdmission sync.Mutex
var errStorageBusy = errors.New("workload or storage path busy")

func (p *storagePlan) key() string { return p.HostID + "/" + p.Project + "/" + p.InstanceName }

// An empty owner performs a read-only preflight. Recheck both paths under a
// transaction lock before dispatch; concurrent planners cannot oversubscribe.
func (p *storagePlan) slot(ctx context.Context, d *sql.DB, owner string) error {
	storageAdmission.Lock()
	defer storageAdmission.Unlock()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if owner != "" && db.IsPostgres(d) {
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(49632303)"); err != nil {
			return err
		}
	}
	now := time.Now().Unix()
	src, dst := p.HostID+"/"+p.source, p.HostID+"/"+p.TargetPool
	var used int64
	var busy int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM storage_moves WHERE workload=? AND expires_at>?", p.key(), now).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return errStorageBusy
	}
	for _, path := range []string{src, dst} {
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM storage_moves WHERE (source_path=? OR target_path=?) AND expires_at>?", path, path, now).Scan(&n); err != nil {
			return err
		}
		p.active = max(p.active, n)
		if n >= maxConcurrentStorageVMotionsPerPool {
			return errStorageBusy
		}
	}
	if err = tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(reserved_bytes),0) FROM storage_moves WHERE target_path=? AND expires_at>?", dst, now).Scan(&used); err != nil {
		return err
	}
	if used < 0 || used > p.free || p.minimumFree > p.free-used {
		return errors.New("insufficient unreserved capacity")
	}
	p.available = p.free - used - p.minimumFree
	if p.drsThreshold > 0 && used > p.drsReserved {
		return errors.New("destination reservations changed since DRS preflight")
	}
	if p.drsThreshold > 0 && 100*(float64(p.total-p.free+used)+float64(p.size)) >= float64(p.drsThreshold)*float64(p.total) {
		return errors.New("DRS destination threshold reached during reservation")
	}
	if p.available < p.size {
		return errors.New("insufficient unreserved capacity")
	}
	if owner == "" {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO storage_moves(workload,source_path,target_path,owner,reserved_bytes,expires_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(workload) DO UPDATE SET source_path=excluded.source_path,target_path=excluded.target_path,owner=excluded.owner,reserved_bytes=excluded.reserved_bytes,expires_at=excluded.expires_at`, p.key(), src, dst, owner, p.size, time.Now().Add(storageTimeout+time.Minute).Unix())
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) finishMove(p *storagePlan, id, op string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, msg := "succeeded", ""
	if err != nil {
		status, msg = "failed", err.Error()
	}
	_, e := s.db.ExecContext(ctx, "UPDATE storage_moves SET expires_at=0,completed_at=CASE WHEN ?=1 THEN ? ELSE completed_at END WHERE workload=? AND owner=?", b2i(err == nil), time.Now().Unix(), p.key(), id)
	if e != nil && err == nil {
		status, msg = "failed", e.Error()
	}
	s.tasks.Complete(ctx, id, op, status, msg)
}

func (s *Server) startMove(ctx context.Context, p *storagePlan, user *auth.User) (*TaskRecord, *incus.Operation, error) {
	task, err := s.tasks.Create(ctx, p.HostID, user, "instance.storage_vmotion", p.Project, "instance", p.InstanceName)
	if err != nil {
		return nil, nil, err
	}
	if err = p.slot(ctx, s.db, task.ID); err != nil {
		s.finishMove(p, task.ID, "", err)
		return nil, nil, err
	}
	if !s.ownsControlTerm(ctx, p.epoch) {
		err = errors.New("lost control-plane ownership")
		s.finishMove(p, task.ID, "", err)
		return nil, nil, err
	}
	op, err := p.conn.MigrateInstanceIntraCluster(ctx, p.Project, p.InstanceName, p.TargetMember, "", p.TargetPool, p.live, false)
	if err != nil {
		s.finishMove(p, task.ID, "", err)
		return nil, nil, err
	}
	if op == nil {
		op = &incus.Operation{}
	}
	s.tasks.SetOperationID(context.Background(), task.ID, op.ID)
	return task, op, nil
}

func (s *Server) verifyMove(p *storagePlan, task *TaskRecord, op *incus.Operation) (err error) {
	defer func() { s.finishMove(p, task.ID, op.ID, err) }()
	ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
	defer cancel()
	if err = waitAndVerifyOperation(ctx, p.conn, op); err != nil {
		return err
	}
	inst, err := p.conn.GetInstance(ctx, p.Project, p.InstanceName)
	if err != nil {
		return err
	}
	if inst == nil || inst.Project != p.Project || inst.Name != p.InstanceName || !strings.EqualFold(inst.Status, p.status) || inst.ExpandedDevices["root"]["pool"] != p.TargetPool || p.member != "" && inst.Location != p.member {
		return errors.New("storage move post-check failed: identity, pool, member or power state differs")
	}
	s.collector.PollHost(ctx, p.HostID)
	pools, e := p.destinationPools(ctx)
	if e != nil {
		return e
	}
	for i := range pools {
		if pools[i].Name == p.TargetPool {
			return s.storagePolicies(ctx, p, &pools[i])
		}
	}
	return errors.New("destination pool unavailable after move")
}

func (s *Server) handleLiveStorageVMotion(w http.ResponseWriter, r *http.Request) {
	var req storageRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		writeError(w, 400, "invalid JSON body")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	req.TargetMember = strings.TrimSpace(req.TargetMember)
	req.TargetPool = strings.TrimSpace(req.TargetPool)
	if req.HostID == "" || req.InstanceName == "" || req.TargetPool == "" {
		writeError(w, 400, "host_id, instance_name and target_pool required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	p, err := s.planStorage(r.Context(), req)
	if err != nil {
		if req.DryRun {
			writeJSON(w, 200, map[string]any{"ready": false, "blocker": err.Error()})
			return
		}
		code := 409
		if errors.Is(err, errStorageBusy) {
			code = 429
		}
		writeError(w, code, err.Error())
		return
	}
	result := map[string]any{"ready": true, "live": p.live, "source_pool": p.source, "target_pool": p.TargetPool, "target_driver": p.driver, "target_cluster_member": p.member, "free_gb": float64(p.free) / (1 << 30), "active_migrations": p.active, "concurrency_limit": maxConcurrentStorageVMotionsPerPool}
	if req.DryRun {
		writeJSON(w, 200, result)
		return
	}
	actor := auth.UserFromContext(r.Context())
	task, op, err := s.startMove(r.Context(), p, actor)
	if err != nil {
		code := 502
		if errors.Is(err, errStorageBusy) {
			code = 429
		}
		writeError(w, code, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "instance.storage_vmotion", "instance", p.key(), "accepted", map[string]any{"task": task.ID, "target_pool": p.TargetPool})
	go s.verifyMove(p, task, op)
	result["task"] = task
	result["operation"] = op
	writeJSON(w, 202, result)
}
