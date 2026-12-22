// Package migrate orchestrates vMotion-style workload migrations across both
// native Incus clusters (intra-cluster move) and standalone Incus hosts via an
// IncusCenter bidirectional WebSocket relay over SSH Unix-socket or mTLS.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

// Mode defines the migration strategy.
type Mode string

const (
	ModeWarm Mode = "warm" // Pre-copy while running -> stop -> incremental refresh -> start
	ModeLive Mode = "live" // Live QEMU VM migration (or intra-cluster live move)
	ModeCold Mode = "cold" // Stop (if move) -> single copy -> start
)

// Request describes a requested workload migration.
type Request struct {
	SourceHostID  string `json:"source_host_id"`
	SourceProject string `json:"source_project"`
	InstanceName  string `json:"instance_name"`

	TargetHostID  string `json:"target_host_id"`
	TargetMember  string `json:"target_member,omitempty"` // Native Incus cluster member name
	TargetProject string `json:"target_project"`
	TargetName    string `json:"target_name"`
	TargetPool    string `json:"target_pool"`
	TargetNetwork string `json:"target_network,omitempty"`

	Mode                 Mode `json:"mode"`                   // "warm", "live", "cold"
	DeleteSource         bool `json:"delete_source"`          // true = Move, false = Copy/Clone
	InstanceOnly         bool `json:"instance_only"`          // true = skip snapshots
	StartTarget          bool `json:"start_target"`           // start on target after migration if source was running
	MigrateCustomVolumes bool `json:"migrate_custom_volumes"` // MI09: copy attached custom storage volumes to target pool
	BandwidthLimitMBps   int  `json:"bandwidth_limit_mbps"`   // optional relay throttle in MB/s (MI10)
}

// globalMigrationSem caps concurrent relay migrations to protect host network/storage I/O (MI10).
var globalMigrationSem = make(chan struct{}, 2)

// PreflightCheck is a single validation result shown in the vMotion wizard.
type PreflightCheck struct {
	Code    string `json:"code"`
	Status  string `json:"status"` // "ok", "warn", "error"
	Title   string `json:"title"`
	Message string `json:"message"`
}

// PreflightResult summarizes whether a migration can safely proceed and via which transport path.
type PreflightResult struct {
	Ready         bool             `json:"ready"`
	TransportPath string           `json:"transport_path"` // "cluster_native" or "incuscenter_relay"
	StorageMethod string           `json:"storage_method"` // e.g. "ZFS -> ZFS (optimized send/receive)"
	Checks        []PreflightCheck `json:"checks"`
}

// Result summarizes a completed migration run.
type Result struct {
	TransportPath    string `json:"transport_path"`
	Mode             Mode   `json:"mode"`
	BytesTransferred int64  `json:"bytes_transferred"`
	DowntimeMs       int64  `json:"downtime_ms"`
	TargetHostID     string `json:"target_host_id"`
	TargetMember     string `json:"target_member,omitempty"`
	TargetName       string `json:"target_name"`
	SourceDeleted    bool   `json:"source_deleted"`
}

// ProgressFunc reports progress updates back to the durable task table.
type ProgressFunc func(pct int, message string)

// Engine executes pre-flight checks and migrations using the collector Manager.
type Engine struct {
	collector *collector.Manager
}

// NewEngine creates a new Migration Engine.
func NewEngine(c *collector.Manager) *Engine {
	return &Engine{collector: c}
}

func normalizeReq(req *Request) {
	if req.SourceProject == "" {
		req.SourceProject = "default"
	}
	if req.TargetProject == "" {
		req.TargetProject = req.SourceProject
	}
	if strings.TrimSpace(req.TargetName) == "" {
		req.TargetName = req.InstanceName
	}
	if req.Mode == "" {
		req.Mode = ModeWarm
	}
}

func isIntraCluster(req Request, srcSnap *collector.HostSnapshot) bool {
	return req.SourceHostID == req.TargetHostID &&
		req.TargetMember != "" &&
		srcSnap != nil &&
		srcSnap.ServerInfo != nil &&
		srcSnap.ServerInfo.Environment.ServerClustered
}

// Preflight validates a migration plan before execution without making any changes.
func (e *Engine) Preflight(ctx context.Context, req Request) (*PreflightResult, error) {
	normalizeReq(&req)

	srcSnap, err := e.collector.GetHostSnapshot(ctx, req.SourceHostID)
	if err != nil {
		return nil, fmt.Errorf("source host not found: %w", err)
	}
	dstSnap, err := e.collector.GetHostSnapshot(ctx, req.TargetHostID)
	if err != nil {
		return nil, fmt.Errorf("target host not found: %w", err)
	}

	var srcInst *incus.Instance
	for i := range srcSnap.Instances {
		inst := &srcSnap.Instances[i]
		p := inst.Project
		if p == "" {
			p = "default"
		}
		if inst.Name == req.InstanceName && p == req.SourceProject {
			srcInst = inst
			break
		}
	}
	if srcInst == nil {
		return nil, fmt.Errorf("instance %s/%s not found on %s", req.SourceProject, req.InstanceName, srcSnap.Host.Name)
	}

	res := &PreflightResult{
		Ready:  true,
		Checks: []PreflightCheck{},
	}
	add := func(code, status, title, msg string) {
		if status == "error" {
			res.Ready = false
		}
		res.Checks = append(res.Checks, PreflightCheck{
			Code:    code,
			Status:  status,
			Title:   title,
			Message: msg,
		})
	}

	// 1. Transport path detection (Native Cluster vs Cross-Engine LXD↔Incus Archive Relay vs WebSocket Relay)
	srcEngine := detectDaemonEngine(srcSnap)
	dstEngine := detectDaemonEngine(dstSnap)
	crossEngine := srcEngine != dstEngine && req.SourceHostID != req.TargetHostID

	if isIntraCluster(req, srcSnap) {
		res.TransportPath = "cluster_native"
		if req.TargetMember == srcInst.Location {
			add("VM01", "error", "Target Cluster Member", fmt.Sprintf("Instance is already running on cluster member %s.", req.TargetMember))
		} else {
			memberFound := false
			for _, m := range srcSnap.ClusterMembers {
				if m.ServerName == req.TargetMember {
					memberFound = true
					if !strings.EqualFold(m.Status, "Online") {
						add("VM01", "error", "Cluster Member Offline", fmt.Sprintf("Cluster member %s is %s.", m.ServerName, m.Status))
					} else {
						add("VM01", "ok", "Native Incus Cluster Move", fmt.Sprintf("Will use native Incus cluster migration from %s to member %s.", srcInst.Location, req.TargetMember))
					}
					break
				}
			}
			if !memberFound {
				add("VM01", "error", "Unknown Cluster Member", fmt.Sprintf("Cluster member %q not found on %s.", req.TargetMember, srcSnap.Host.Name))
			}
		}
	} else {
		res.TransportPath = "incuscenter_relay"
		if req.SourceHostID == req.TargetHostID {
			if srcSnap.ServerInfo != nil && srcSnap.ServerInfo.Environment.ServerClustered {
				add("VM01", "error", "Select Cluster Member", "Source and target host are the same cluster; select a different target cluster member.")
			} else if req.TargetName == req.InstanceName && req.SourceProject == req.TargetProject {
				add("VM01", "error", "Same Host & Name", "Select a different target host, or choose a new instance name to clone locally.")
			} else {
				add("VM01", "ok", "IncusCenter Relay (Local Clone)", "Will relay migration stream via IncusCenter.")
			}
		} else if dstSnap.Host.Status != "online" {
			add("VM01", "error", "Target Host Offline", fmt.Sprintf("Target host %s is currently %s.", dstSnap.Host.Name, dstSnap.Host.Status))
		} else if crossEngine {
			res.TransportPath = "lxd_incus_archive_relay"
			if dstEngine == "lxd" && srcInst.WorkloadKind == incus.WorkloadOCI {
				add("VM01", "error", "OCI Not Supported on LXD", "Incus OCI application containers cannot be migrated to Canonical LXD (LXD lacks native Incus OCI support).")
			} else {
				add("VM01", "ok", fmt.Sprintf("Cross-Engine Archive Relay (%s → %s)", strings.ToUpper(srcEngine), strings.ToUpper(dstEngine)),
					fmt.Sprintf("IncusCenter will stream a portable backup archive directly from %s (%s) to %s (%s) without manual export/import.", srcSnap.Host.Name, srcEngine, dstSnap.Host.Name, dstEngine))
			}
		} else {
			add("VM01", "ok", "IncusCenter SSH/mTLS Relay", fmt.Sprintf("Zero exposed ports: IncusCenter will relay migration WebSockets between %s and %s over existing %s/%s connectors.", srcSnap.Host.Name, dstSnap.Host.Name, srcSnap.Host.TransportType, dstSnap.Host.TransportType))
		}
	}

	// 2. Mode & workload compatibility
	isRunning := strings.EqualFold(srcInst.Status, "Running")
	switch req.Mode {
	case ModeLive:
		if srcInst.Type == "virtual-machine" {
			if !isRunning {
				add("VM02", "warn", "VM Is Stopped", "VM is currently stopped; migration will run as a cold transfer.")
			} else if srcInst.ExpandedConfig["migration.stateful"] != "true" {
				add("VM02", "warn", "Stateful Migration Flag", "VM does not have migration.stateful=true set. QEMU live migration may be rejected unless enabled (or switch to Warm Migration).")
			} else {
				add("VM02", "ok", "Live VM Migration (QEMU)", "VM has migration.stateful=true; live RAM + storage cutover supported.")
			}
		} else {
			add("VM02", "warn", "Container Live Migration (CRIU)", "Live migration for containers requires CRIU on both hosts and often fails with systemd/open sockets. Warm Migration is strongly recommended for containers.")
		}
	case ModeWarm:
		if isRunning {
			add("VM02", "ok", "Warm Migration (Near-Zero Downtime)", "Will pre-copy disk while running, then briefly stop, run incremental delta-sync, and start on target (typically 2–10s downtime).")
		} else {
			add("VM02", "ok", "Warm Migration (Instance Stopped)", "Instance is stopped; will perform a single direct transfer without needing a delta pass.")
		}
	case ModeCold:
		add("VM02", "ok", "Cold Migration", "Instance will be transferred in a single pass.")
	default:
		add("VM02", "error", "Invalid Migration Mode", fmt.Sprintf("Unsupported migration mode %q.", req.Mode))
	}

	// 3. Architecture match
	srcArch := srcInst.Architecture
	if dstSnap.ServerInfo != nil && len(dstSnap.ServerInfo.Environment.Architectures) > 0 && srcArch != "" {
		matched := false
		for _, a := range dstSnap.ServerInfo.Environment.Architectures {
			if a == srcArch {
				matched = true
				break
			}
		}
		if !matched {
			add("VM03", "error", "Architecture Mismatch", fmt.Sprintf("Instance architecture %s is not supported by target host %s (%s).", srcArch, dstSnap.Host.Name, strings.Join(dstSnap.ServerInfo.Environment.Architectures, ", ")))
		} else {
			add("VM03", "ok", "Architecture Compatible", fmt.Sprintf("Both hosts support %s.", srcArch))
		}
	}

	// 4. Target name collision (cross-host or rename)
	if res.TransportPath == "incuscenter_relay" {
		for _, di := range dstSnap.Instances {
			p := di.Project
			if p == "" {
				p = "default"
			}
			if di.Name == req.TargetName && p == req.TargetProject {
				add("VM04", "error", "Name Already Exists", fmt.Sprintf("Instance %s/%s already exists on %s. Choose a different target name.", req.TargetProject, req.TargetName, dstSnap.Host.Name))
				break
			}
		}
	}

	// 5. Storage pool & transfer method + free space check
	srcPoolName := srcInst.ExpandedDevices["root"]["pool"]
	var srcPoolDriver, dstPoolDriver string
	for _, p := range srcSnap.StoragePools {
		if p.Name == srcPoolName {
			srcPoolDriver = p.Driver
		}
	}
	var dstPool *incus.StoragePool
	for i := range dstSnap.StoragePools {
		if dstSnap.StoragePools[i].Name == req.TargetPool {
			dstPool = &dstSnap.StoragePools[i]
			dstPoolDriver = dstPool.Driver
			break
		}
	}
	if req.TargetPool == "" && len(dstSnap.StoragePools) > 0 {
		dstPool = &dstSnap.StoragePools[0]
		dstPoolDriver = dstPool.Driver
	}
	if dstPool == nil {
		add("VM05", "error", "Target Storage Pool Missing", fmt.Sprintf("Storage pool %q was not found on %s.", req.TargetPool, dstSnap.Host.Name))
	} else {
		if srcPoolDriver != "" && srcPoolDriver == dstPoolDriver && (srcPoolDriver == "zfs" || srcPoolDriver == "btrfs") {
			res.StorageMethod = fmt.Sprintf("%s → %s (optimized native send/receive)", strings.ToUpper(srcPoolDriver), strings.ToUpper(dstPoolDriver))
		} else {
			res.StorageMethod = fmt.Sprintf("%s → %s (rsync stream)", strings.ToUpper(srcPoolDriver), strings.ToUpper(dstPoolDriver))
		}
		var needed int64
		if srcInst.State != nil {
			if root, ok := srcInst.State.Disk["root"]; ok && root.Usage > 0 {
				needed = root.Usage
			}
		}
		if dstPool.SpaceTotal != nil && dstPool.SpaceUsed != nil {
			free := *dstPool.SpaceTotal - *dstPool.SpaceUsed
			if needed > 0 && free < needed {
				add("VM05", "error", "Insufficient Target Storage", fmt.Sprintf("Pool %s has %s free, but instance root disk uses %s.", dstPool.Name, formatBytes(free), formatBytes(needed)))
			} else {
				add("VM05", "ok", "Storage Pool Ready", fmt.Sprintf("Target pool %s (%s) has %s free · %s.", dstPool.Name, dstPool.Driver, formatBytes(free), res.StorageMethod))
			}
		} else {
			add("VM05", "ok", "Storage Pool Selected", fmt.Sprintf("Target pool %s (%s) · %s.", dstPool.Name, dstPool.Driver, res.StorageMethod))
		}
	}

	// 6. Target RAM headroom
	if dstSnap.Resources != nil && dstSnap.Resources.Memory.Total > 0 && srcInst.State != nil && srcInst.State.Memory.Usage > 0 {
		freeRAM := dstSnap.Resources.Memory.Total - dstSnap.Resources.Memory.Used
		if freeRAM < srcInst.State.Memory.Usage {
			add("VM06", "warn", "Low Target RAM Headroom", fmt.Sprintf("Target host %s has %s free RAM while instance currently uses %s.", dstSnap.Host.Name, formatBytes(freeRAM), formatBytes(srcInst.State.Memory.Usage)))
		} else {
			add("VM06", "ok", "Target RAM Sufficient", fmt.Sprintf("Target host has %s free RAM (instance uses %s).", formatBytes(freeRAM), formatBytes(srcInst.State.Memory.Usage)))
		}
	}

	// 7. Attached custom disk volumes check (MI09)
	var customDisks []string
	for devName, dev := range srcInst.ExpandedDevices {
		if devName != "root" && dev["type"] == "disk" && dev["source"] != "" && dev["pool"] != "" {
			customDisks = append(customDisks, fmt.Sprintf("%s (%s/%s)", devName, dev["pool"], dev["source"]))
		}
	}
	if len(customDisks) > 0 && res.TransportPath == "incuscenter_relay" {
		sort.Strings(customDisks)
		if req.MigrateCustomVolumes {
			add("VM07", "ok", "Custom Data Volumes Follow-Migration (MI09)", fmt.Sprintf("Attached custom volume(s) %s will be exported and imported into target pool %s before instance migration.", strings.Join(customDisks, ", "), req.TargetPool))
		} else {
			add("VM07", "warn", "Attached Custom Volumes Detected", fmt.Sprintf("Instance mounts extra disk(s): %s. Enable 'Also migrate attached custom volumes (MI09)' to move them automatically, or ensure they exist on the target pool.", strings.Join(customDisks, ", ")))
		}
	}

	// 8. Target network check
	if req.TargetNetwork != "" {
		netFound := false
		for _, n := range dstSnap.Networks {
			if n.Name == req.TargetNetwork {
				netFound = true
				break
			}
		}
		if !netFound {
			add("VM08", "error", "Target Network Not Found", fmt.Sprintf("Network %q does not exist on %s.", req.TargetNetwork, dstSnap.Host.Name))
		} else {
			add("VM08", "ok", "Target Network Ready", fmt.Sprintf("NIC eth0 will be attached to network %s on %s.", req.TargetNetwork, dstSnap.Host.Name))
		}
	}

	return res, nil
}

// Execute runs the requested migration (intra-cluster or cross-host SSH/mTLS relay) and reports progress.
func (e *Engine) Execute(ctx context.Context, req Request, progress ProgressFunc) (*Result, error) {
	normalizeReq(&req)
	if progress == nil {
		progress = func(int, string) {}
	}

	// Acquire parallel migration slot (MI10)
	progress(2, "Waiting for available migration slot...")
	select {
	case globalMigrationSem <- struct{}{}:
		defer func() { <-globalMigrationSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	pre, err := e.Preflight(ctx, req)
	if err != nil {
		return nil, err
	}
	if !pre.Ready {
		var errs []string
		for _, c := range pre.Checks {
			if c.Status == "error" {
				errs = append(errs, c.Message)
			}
		}
		return nil, fmt.Errorf("pre-flight failed: %s", strings.Join(errs, "; "))
	}

	srcConn, srcHost, err := e.collector.GetConnector(ctx, req.SourceHostID)
	if err != nil {
		return nil, fmt.Errorf("connect source host: %w", err)
	}
	dstConn, dstHost, err := e.collector.GetConnector(ctx, req.TargetHostID)
	if err != nil {
		return nil, fmt.Errorf("connect target host: %w", err)
	}

	progress(5, fmt.Sprintf("Inspecting %s on %s", req.InstanceName, srcHost.Name))
	srcInst, err := srcConn.GetInstance(ctx, req.SourceProject, req.InstanceName)
	if err != nil {
		return nil, fmt.Errorf("fetch source instance: %w", err)
	}
	wasRunning := strings.EqualFold(srcInst.Status, "Running")

	// Path A: Native Incus Cluster intra-cluster move
	if pre.TransportPath == "cluster_native" {
		return e.executeIntraCluster(ctx, srcConn, srcInst, req, wasRunning, progress)
	}

	// Path B: Cross-engine LXD ↔ Incus streaming backup archive relay
	if pre.TransportPath == "lxd_incus_archive_relay" {
		return e.executeArchiveRelay(ctx, srcConn, dstConn, srcHost, dstHost, srcInst, req, wasRunning, progress)
	}

	// Path C: Cross-host migration via IncusCenter WebSocket relay (SSH Unix-socket or mTLS)
	return e.executeRelay(ctx, srcConn, dstConn, srcHost, dstHost, srcInst, req, wasRunning, progress)
}

func detectDaemonEngine(snap *collector.HostSnapshot) string {
	if snap != nil && snap.ServerInfo != nil && snap.ServerInfo.Environment.Server != "" {
		return strings.ToLower(snap.ServerInfo.Environment.Server)
	}
	if snap != nil && strings.Contains(strings.ToLower(snap.Host.SocketPath), "lxd") {
		return "lxd"
	}
	return "incus"
}

func (e *Engine) executeArchiveRelay(
	ctx context.Context,
	srcConn, dstConn incus.Connector,
	srcHost, dstHost *incus.HostRecord,
	srcInst *incus.Instance,
	req Request,
	wasRunning bool,
	progress ProgressFunc,
) (*Result, error) {
	dstHC, ok := dstConn.(*incus.HTTPConnector)
	if !ok {
		return nil, fmt.Errorf("target host %s does not support streaming backup import", dstHost.Name)
	}
	var stopStart time.Time
	if wasRunning {
		progress(10, fmt.Sprintf("Stopping %s on %s for clean cross-engine export", req.InstanceName, srcHost.Name))
		stopStart = time.Now()
		if op, err := srcConn.UpdateInstanceState(ctx, req.SourceProject, req.InstanceName, "stop", false, 30); err != nil {
			return nil, fmt.Errorf("stop source instance: %w", err)
		} else if op != nil && op.ID != "" {
			_, _ = srcConn.WaitOperation(ctx, op.ID)
		}
	}

	backupName := fmt.Sprintf("ic-mig-%d", time.Now().Unix())
	progress(25, fmt.Sprintf("Creating portable backup archive on %s", srcHost.Name))
	bOp, err := srcConn.CreateInstanceBackup(ctx, req.SourceProject, req.InstanceName, backupName, req.InstanceOnly, false)
	if err != nil {
		return nil, fmt.Errorf("create source backup: %w", err)
	}
	if bOp != nil && bOp.ID != "" {
		if _, wErr := srcConn.WaitOperation(ctx, bOp.ID); wErr != nil {
			return nil, fmt.Errorf("wait source backup: %w", wErr)
		}
	}
	defer func() {
		cCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = srcConn.DeleteInstanceBackup(cCtx, req.SourceProject, req.InstanceName, backupName)
	}()

	progress(50, fmt.Sprintf("Streaming archive from %s → %s", srcHost.Name, dstHost.Name))
	rc, err := srcConn.DownloadInstanceBackup(ctx, req.SourceProject, req.InstanceName, backupName)
	if err != nil {
		return nil, fmt.Errorf("download source backup stream: %w", err)
	}
	defer rc.Close()

	impOp, err := dstHC.ImportInstanceBackupStream(ctx, req.TargetProject, req.TargetName, req.TargetPool, rc)
	if err != nil {
		return nil, fmt.Errorf("import backup stream on %s: %w", dstHost.Name, err)
	}
	if impOp != nil && impOp.ID != "" {
		progress(75, fmt.Sprintf("Unpacking %s on %s", req.TargetName, dstHost.Name))
		if _, wErr := dstConn.WaitOperation(ctx, impOp.ID); wErr != nil {
			return nil, fmt.Errorf("wait target import: %w", wErr)
		}
	}

	var downtimeMs int64
	if wasRunning && req.StartTarget {
		progress(88, fmt.Sprintf("Starting %s on %s", req.TargetName, dstHost.Name))
		if sop, err := dstConn.UpdateInstanceState(ctx, req.TargetProject, req.TargetName, "start", false, 30); err == nil && sop != nil && sop.ID != "" {
			_, _ = dstConn.WaitOperation(ctx, sop.ID)
		}
		downtimeMs = time.Since(stopStart).Milliseconds()
	}

	if req.DeleteSource {
		progress(93, fmt.Sprintf("Removing source %s from %s", req.InstanceName, srcHost.Name))
		if dop, err := srcConn.DeleteInstance(ctx, req.SourceProject, req.InstanceName); err == nil && dop != nil && dop.ID != "" {
			_, _ = srcConn.WaitOperation(ctx, dop.ID)
		}
	}

	progress(98, "Refreshing source and target host inventories")
	e.collector.PollHost(ctx, req.SourceHostID)
	e.collector.PollHost(ctx, req.TargetHostID)
	progress(100, fmt.Sprintf("Cross-engine migration complete: %s → %s/%s", req.InstanceName, dstHost.Name, req.TargetName))

	return &Result{
		TransportPath: "lxd_incus_archive_relay",
		Mode:          req.Mode,
		DowntimeMs:    downtimeMs,
		TargetHostID:  req.TargetHostID,
		TargetName:    req.TargetName,
		SourceDeleted: req.DeleteSource,
	}, nil
}

func (e *Engine) executeIntraCluster(
	ctx context.Context,
	conn incus.Connector,
	inst *incus.Instance,
	req Request,
	wasRunning bool,
	progress ProgressFunc,
) (*Result, error) {
	live := req.Mode == ModeLive && wasRunning
	var stopStart time.Time

	if !live && wasRunning {
		progress(15, fmt.Sprintf("Stopping %s before cluster move", inst.Name))
		stopStart = time.Now()
		if op, err := conn.UpdateInstanceState(ctx, req.SourceProject, req.InstanceName, "stop", false, 30); err != nil {
			return nil, fmt.Errorf("stop source instance: %w", err)
		} else if op != nil && op.ID != "" {
			if _, err := conn.WaitOperation(ctx, op.ID); err != nil {
				return nil, fmt.Errorf("wait stop source: %w", err)
			}
		}
	}

	progress(35, fmt.Sprintf("Moving %s to cluster member %s (live=%v)", req.InstanceName, req.TargetMember, live))
	op, err := conn.MigrateInstanceIntraCluster(ctx, req.SourceProject, req.InstanceName, req.TargetMember, req.TargetName, req.TargetPool, live, req.InstanceOnly)
	if err != nil {
		return nil, fmt.Errorf("intra-cluster migrate: %w", err)
	}
	if op != nil && op.ID != "" {
		if _, err := conn.WaitOperation(ctx, op.ID); err != nil {
			return nil, fmt.Errorf("intra-cluster migrate failed: %w", err)
		}
	}

	var downtimeMs int64
	if !live && wasRunning && req.StartTarget {
		progress(85, fmt.Sprintf("Starting %s on cluster member %s", req.TargetName, req.TargetMember))
		if sop, err := conn.UpdateInstanceState(ctx, req.SourceProject, req.TargetName, "start", false, 30); err != nil {
			return nil, fmt.Errorf("start migrated instance: %w", err)
		} else if sop != nil && sop.ID != "" {
			_, _ = conn.WaitOperation(ctx, sop.ID)
		}
		downtimeMs = time.Since(stopStart).Milliseconds()
	}

	progress(95, "Refreshing cluster inventory")
	e.collector.PollHost(ctx, req.SourceHostID)
	progress(100, fmt.Sprintf("Moved %s to cluster member %s", req.TargetName, req.TargetMember))

	return &Result{
		TransportPath: "cluster_native",
		Mode:          req.Mode,
		DowntimeMs:    downtimeMs,
		TargetHostID:  req.TargetHostID,
		TargetMember:  req.TargetMember,
		TargetName:    req.TargetName,
		SourceDeleted: true,
	}, nil
}

func (e *Engine) executeRelay(
	ctx context.Context,
	srcConn, dstConn incus.Connector,
	srcHost, dstHost *incus.HostRecord,
	srcInst *incus.Instance,
	req Request,
	wasRunning bool,
	progress ProgressFunc,
) (*Result, error) {
	dstSnap, _ := e.collector.GetHostSnapshot(ctx, req.TargetHostID)
	spec := buildTargetSpec(srcInst, dstSnap, req)

	// MI09: Optionally migrate attached custom storage volumes to the target pool before relaying the instance.
	if req.MigrateCustomVolumes {
		dstHTTP, ok := dstConn.(*incus.HTTPConnector)
		if !ok {
			return nil, fmt.Errorf("custom volume migration requires an HTTP/SSH Incus connector on target")
		}
		targetPool := req.TargetPool
		if targetPool == "" && dstSnap != nil && len(dstSnap.StoragePools) > 0 {
			targetPool = dstSnap.StoragePools[0].Name
		}
		for devName, dev := range srcInst.ExpandedDevices {
			if devName == "root" || dev["type"] != "disk" || dev["pool"] == "" || dev["source"] == "" {
				continue
			}
			srcPool := dev["pool"]
			volName := dev["source"]
			backupName := fmt.Sprintf("incuscenter-mig-%d", time.Now().UTC().UnixNano())
			progress(8, fmt.Sprintf("Migrating custom volume %s/%s → %s/%s (MI09)", srcPool, volName, dstHost.Name, targetPool))
			srcProj := req.SourceProject
			if srcProj == "" {
				srcProj = "default"
			}
			targetProj := req.TargetProject
			if targetProj == "" {
				targetProj = srcProj
			}
			op, err := srcConn.CreateVolumeBackup(ctx, srcProj, srcPool, volName, backupName, req.InstanceOnly)
			if err != nil {
				return nil, fmt.Errorf("export custom volume %s: %w", volName, err)
			}
			if op != nil && op.ID != "" {
				if _, err := srcConn.WaitOperation(ctx, op.ID); err != nil {
					return nil, fmt.Errorf("wait export custom volume %s: %w", volName, err)
				}
			}
			rc, dlErr := srcConn.DownloadVolumeBackup(ctx, srcProj, srcPool, volName, backupName)
			if dlErr != nil {
				_, _ = srcConn.DeleteVolumeBackup(context.Background(), srcProj, srcPool, volName, backupName)
				return nil, fmt.Errorf("download custom volume %s: %w", volName, dlErr)
			}
			impOp, impErr := dstHTTP.ImportVolumeBackupInProject(ctx, targetProj, targetPool, volName, rc)
			_ = rc.Close()
			_, _ = srcConn.DeleteVolumeBackup(context.Background(), srcProj, srcPool, volName, backupName)
			if impErr != nil {
				return nil, fmt.Errorf("import custom volume %s to %s: %w", volName, targetPool, impErr)
			}
			if impOp != nil && impOp.ID != "" {
				if _, err := dstConn.WaitOperation(ctx, impOp.ID); err != nil {
					return nil, fmt.Errorf("wait import custom volume %s: %w", volName, err)
				}
			}
			if spec.Devices == nil {
				spec.Devices = map[string]map[string]string{}
			}
			copiedDev := map[string]string{}
			for k, v := range dev {
				copiedDev[k] = v
			}
			copiedDev["pool"] = targetPool
			spec.Devices[devName] = copiedDev
		}
	}

	var totalBytes int64
	var downtimeMs int64

	switch req.Mode {
	case ModeLive:
		liveFlag := wasRunning
		spec.Live = liveFlag
		spec.Refresh = false
		progress(15, fmt.Sprintf("Starting live relay %s → %s", srcHost.Name, dstHost.Name))
		n, err := relayPass(ctx, srcConn, dstConn, req.SourceProject, req.InstanceName, req.TargetProject, spec, req.BandwidthLimitMBps, func(b int64) {
			progress(50, fmt.Sprintf("Relaying live stream (%s transferred)", formatBytes(b)))
		})
		if err != nil {
			return nil, fmt.Errorf("live migration relay: %w", err)
		}
		totalBytes += n

	case ModeWarm:
		if wasRunning {
			// Pass 1: Pre-copy while source stays online (zero downtime)
			spec.Live = false
			spec.Refresh = false
			progress(12, fmt.Sprintf("Warm pre-copy (source stays running): %s → %s", srcHost.Name, dstHost.Name))
			n1, err := relayPass(ctx, srcConn, dstConn, req.SourceProject, req.InstanceName, req.TargetProject, spec, req.BandwidthLimitMBps, func(b int64) {
				progress(35, fmt.Sprintf("Pre-copying disk while running (%s)", formatBytes(b)))
			})
			if err != nil {
				return nil, fmt.Errorf("warm pre-copy pass: %w", err)
			}
			totalBytes += n1

			// Cutover: stop source -> incremental refresh delta-sync -> start target
			progress(60, fmt.Sprintf("Cutover: stopping %s on %s", req.InstanceName, srcHost.Name))
			stopStart := time.Now()
			if op, err := srcConn.UpdateInstanceState(ctx, req.SourceProject, req.InstanceName, "stop", false, 30); err != nil {
				return nil, fmt.Errorf("stop source for cutover: %w", err)
			} else if op != nil && op.ID != "" {
				if _, err := srcConn.WaitOperation(ctx, op.ID); err != nil {
					return nil, fmt.Errorf("wait stop source: %w", err)
				}
			}

			spec.Refresh = true
			progress(70, "Running incremental delta-sync (--refresh)")
			n2, err := relayPass(ctx, srcConn, dstConn, req.SourceProject, req.InstanceName, req.TargetProject, spec, req.BandwidthLimitMBps, func(b int64) {
				progress(80, fmt.Sprintf("Syncing final delta (%s)", formatBytes(b)))
			})
			if err != nil {
				// Best-effort restart of source so service isn't left down if delta sync fails.
				_, _ = srcConn.UpdateInstanceState(context.Background(), req.SourceProject, req.InstanceName, "start", false, 30)
				return nil, fmt.Errorf("warm delta-sync pass: %w", err)
			}
			totalBytes += n2

			if req.StartTarget {
				progress(88, fmt.Sprintf("Starting %s on %s", req.TargetName, dstHost.Name))
				if op, err := dstConn.UpdateInstanceState(ctx, req.TargetProject, req.TargetName, "start", false, 30); err != nil {
					return nil, fmt.Errorf("start target instance: %w", err)
				} else if op != nil && op.ID != "" {
					if _, err := dstConn.WaitOperation(ctx, op.ID); err != nil {
						return nil, fmt.Errorf("wait start target: %w", err)
					}
				}
			}
			downtimeMs = time.Since(stopStart).Milliseconds()
		} else {
			// Source is already stopped: single pass
			spec.Live = false
			spec.Refresh = false
			progress(20, fmt.Sprintf("Transferring stopped instance %s → %s", srcHost.Name, dstHost.Name))
			n, err := relayPass(ctx, srcConn, dstConn, req.SourceProject, req.InstanceName, req.TargetProject, spec, req.BandwidthLimitMBps, func(b int64) {
				progress(55, fmt.Sprintf("Relaying disk (%s)", formatBytes(b)))
			})
			if err != nil {
				return nil, fmt.Errorf("migration relay: %w", err)
			}
			totalBytes += n
			if req.StartTarget {
				progress(85, fmt.Sprintf("Starting %s on %s", req.TargetName, dstHost.Name))
				if op, err := dstConn.UpdateInstanceState(ctx, req.TargetProject, req.TargetName, "start", false, 30); err == nil && op != nil && op.ID != "" {
					_, _ = dstConn.WaitOperation(ctx, op.ID)
				}
			}
		}

	case ModeCold:
		var stopStart time.Time
		if wasRunning && req.DeleteSource {
			progress(12, fmt.Sprintf("Stopping %s on %s before cold move", req.InstanceName, srcHost.Name))
			stopStart = time.Now()
			if op, err := srcConn.UpdateInstanceState(ctx, req.SourceProject, req.InstanceName, "stop", false, 30); err != nil {
				return nil, fmt.Errorf("stop source: %w", err)
			} else if op != nil && op.ID != "" {
				if _, err := srcConn.WaitOperation(ctx, op.ID); err != nil {
					return nil, fmt.Errorf("wait stop source: %w", err)
				}
			}
		}
		spec.Live = false
		spec.Refresh = false
		progress(25, fmt.Sprintf("Relaying %s → %s", srcHost.Name, dstHost.Name))
		n, err := relayPass(ctx, srcConn, dstConn, req.SourceProject, req.InstanceName, req.TargetProject, spec, req.BandwidthLimitMBps, func(b int64) {
			progress(60, fmt.Sprintf("Relaying disk (%s)", formatBytes(b)))
		})
		if err != nil {
			return nil, fmt.Errorf("cold migration relay: %w", err)
		}
		totalBytes += n

		if req.StartTarget && (wasRunning || !req.DeleteSource) {
			progress(85, fmt.Sprintf("Starting %s on %s", req.TargetName, dstHost.Name))
			if op, err := dstConn.UpdateInstanceState(ctx, req.TargetProject, req.TargetName, "start", false, 30); err != nil {
				return nil, fmt.Errorf("start target: %w", err)
			} else if op != nil && op.ID != "" {
				if _, err := dstConn.WaitOperation(ctx, op.ID); err != nil {
					return nil, fmt.Errorf("wait start target: %w", err)
				}
			}
		}
		if !stopStart.IsZero() {
			downtimeMs = time.Since(stopStart).Milliseconds()
		}
	}

	// Optional cleanup of source instance (Move semantics) — only after target succeeded!
	sourceDeleted := false
	if req.DeleteSource {
		progress(92, fmt.Sprintf("Removing source %s from %s", req.InstanceName, srcHost.Name))
		if req.Mode == ModeLive && wasRunning {
			// Ensure source is stopped before delete if live migration left it stopped/running.
			if op, err := srcConn.UpdateInstanceState(ctx, req.SourceProject, req.InstanceName, "stop", true, 15); err == nil && op != nil && op.ID != "" {
				_, _ = srcConn.WaitOperation(ctx, op.ID)
			}
		}
		if op, err := srcConn.DeleteInstance(ctx, req.SourceProject, req.InstanceName); err != nil {
			return nil, fmt.Errorf("target created, but failed to delete source %s: %w", req.InstanceName, err)
		} else if op != nil && op.ID != "" {
			if _, err := srcConn.WaitOperation(ctx, op.ID); err != nil {
				return nil, fmt.Errorf("target created, but wait delete source failed: %w", err)
			}
		}
		sourceDeleted = true
	}

	progress(96, "Refreshing inventory on source and target hosts")
	e.collector.PollHost(ctx, req.SourceHostID)
	if req.TargetHostID != req.SourceHostID {
		e.collector.PollHost(ctx, req.TargetHostID)
	}
	progress(100, fmt.Sprintf("Migration complete (%s transferred)", formatBytes(totalBytes)))

	return &Result{
		TransportPath:    "incuscenter_relay",
		Mode:             req.Mode,
		BytesTransferred: totalBytes,
		DowntimeMs:       downtimeMs,
		TargetHostID:     req.TargetHostID,
		TargetName:       req.TargetName,
		SourceDeleted:    sourceDeleted,
	}, nil
}

// buildTargetSpec sanitizes instance config & devices for the target host.
func buildTargetSpec(inst *incus.Instance, dstSnap *collector.HostSnapshot, req Request) incus.MigrationTargetSpec {
	cfg := make(map[string]string, len(inst.Config))
	for k, v := range inst.Config {
		// Strip host-specific volatile keys, but keep volatile.container.oci so OCI workloads stay classified.
		if strings.HasPrefix(k, "volatile.") && k != "volatile.container.oci" {
			continue
		}
		cfg[k] = v
	}

	devs := make(map[string]map[string]string, len(inst.Devices))
	for devName, devCfg := range inst.Devices {
		cp := make(map[string]string, len(devCfg))
		for k, v := range devCfg {
			cp[k] = v
		}
		devs[devName] = cp
	}

	// Map root disk pool if specified.
	if req.TargetPool != "" {
		rootDev, ok := devs["root"]
		if !ok {
			rootDev = map[string]string{"type": "disk", "path": "/"}
			if expRoot, ok2 := inst.ExpandedDevices["root"]; ok2 {
				for k, v := range expRoot {
					rootDev[k] = v
				}
			}
		}
		rootDev["pool"] = req.TargetPool
		devs["root"] = rootDev
	}

	// Map primary NIC network if specified.
	if req.TargetNetwork != "" {
		nicName := "eth0"
		nicDev, ok := devs[nicName]
		if !ok {
			nicDev = map[string]string{"type": "nic", "name": "eth0"}
			if expNic, ok2 := inst.ExpandedDevices[nicName]; ok2 {
				for k, v := range expNic {
					nicDev[k] = v
				}
			}
		}
		nicDev["network"] = req.TargetNetwork
		delete(nicDev, "parent")
		devs[nicName] = nicDev
	}

	// Filter profiles to ones that exist on the target host (fallback to ["default"]).
	profiles := append([]string(nil), inst.Profiles...)
	if dstSnap != nil && len(dstSnap.Profiles) > 0 {
		avail := make(map[string]bool, len(dstSnap.Profiles))
		for _, p := range dstSnap.Profiles {
			avail[p.Name] = true
		}
		var valid []string
		for _, p := range profiles {
			if avail[p] {
				valid = append(valid, p)
			}
		}
		if len(valid) == 0 && avail["default"] {
			valid = []string{"default"}
		}
		profiles = valid
	}
	if len(profiles) == 0 {
		profiles = []string{"default"}
	}

	return incus.MigrationTargetSpec{
		Name:         req.TargetName,
		Description:  inst.Description,
		Type:         inst.Type,
		Architecture: inst.Architecture,
		Ephemeral:    inst.Ephemeral,
		Profiles:     profiles,
		Config:       cfg,
		Devices:      devs,
		Live:         req.Mode == ModeLive,
		InstanceOnly: req.InstanceOnly,
		TargetMember: req.TargetMember,
	}
}

// wsDialer is satisfied by *incus.HTTPConnector for real WebSocket relay over SSH/mTLS.
type wsDialer interface {
	DialOperationWebSocket(ctx context.Context, opID, secret string) (*websocket.Conn, error)
}

// relayPass executes a single Incus push/source migration pass by relaying every
// WebSocket channel (control, fs, criu/state) bidirectionally between source and target.
func relayPass(
	ctx context.Context,
	srcConn, dstConn incus.Connector,
	srcProject, srcName, dstProject string,
	spec incus.MigrationTargetSpec,
	bandwidthLimitMBps int,
	onBytes func(int64),
) (int64, error) {
	srcOp, srcSecrets, err := srcConn.StartMigrationSource(ctx, srcProject, srcName, spec.Live, spec.InstanceOnly, spec.Refresh)
	if err != nil {
		return 0, fmt.Errorf("start source migration: %w", err)
	}
	dstOp, dstSecrets, err := dstConn.StartMigrationTarget(ctx, dstProject, spec)
	if err != nil {
		_ = srcConn.CancelOperation(context.Background(), srcOp.ID)
		return 0, fmt.Errorf("start target migration: %w", err)
	}

	srcWSDialer, srcHasWS := srcConn.(wsDialer)
	dstWSDialer, dstHasWS := dstConn.(wsDialer)
	if !srcHasWS || !dstHasWS {
		// Demo connectors don't open real WebSockets — wait for both operations directly.
		if _, err := srcConn.WaitOperation(ctx, srcOp.ID); err != nil {
			return 0, err
		}
		if _, err := dstConn.WaitOperation(ctx, dstOp.ID); err != nil {
			return 0, err
		}
		return 128 << 20, nil
	}

	// Collect shared channels (control must be dialed first, then fs, criu, etc.).
	channels := make([]string, 0, len(srcSecrets))
	for ch := range srcSecrets {
		if _, ok := dstSecrets[ch]; ok {
			channels = append(channels, ch)
		}
	}
	sort.Slice(channels, func(i, j int) bool {
		if channels[i] == "control" {
			return true
		}
		if channels[j] == "control" {
			return false
		}
		return channels[i] < channels[j]
	})
	if len(channels) == 0 {
		_ = srcConn.CancelOperation(context.Background(), srcOp.ID)
		_ = dstConn.CancelOperation(context.Background(), dstOp.ID)
		return 0, errors.New("no matching migration websocket channels between source and target")
	}

	var relayedBytes atomic.Int64
	var wg sync.WaitGroup
	var openConns []*websocket.Conn
	var openMu sync.Mutex

	closeAll := func() {
		openMu.Lock()
		defer openMu.Unlock()
		for _, c := range openConns {
			_ = c.Close()
		}
	}

	// Dial and bridge each WebSocket channel bidirectionally.
	for _, ch := range channels {
		srcWS, err := srcWSDialer.DialOperationWebSocket(ctx, srcOp.ID, srcSecrets[ch])
		if err != nil {
			closeAll()
			_ = srcConn.CancelOperation(context.Background(), srcOp.ID)
			_ = dstConn.CancelOperation(context.Background(), dstOp.ID)
			return relayedBytes.Load(), fmt.Errorf("dial source %s channel: %w", ch, err)
		}
		dstWS, err := dstWSDialer.DialOperationWebSocket(ctx, dstOp.ID, dstSecrets[ch])
		if err != nil {
			_ = srcWS.Close()
			closeAll()
			_ = srcConn.CancelOperation(context.Background(), srcOp.ID)
			_ = dstConn.CancelOperation(context.Background(), dstOp.ID)
			return relayedBytes.Load(), fmt.Errorf("dial target %s channel: %w", ch, err)
		}

		openMu.Lock()
		openConns = append(openConns, srcWS, dstWS)
		openMu.Unlock()

		wg.Add(2)
		go func(a, b *websocket.Conn) {
			defer wg.Done()
			pumpWS(a, b, &relayedBytes, bandwidthLimitMBps)
		}(srcWS, dstWS)
		go func(a, b *websocket.Conn) {
			defer wg.Done()
			pumpWS(a, b, &relayedBytes, bandwidthLimitMBps)
		}(dstWS, srcWS)
	}

	// Report periodic byte progress while waiting for both Incus operations to complete.
	progressDone := make(chan struct{})
	if onBytes != nil {
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-progressDone:
					return
				case <-t.C:
					if b := relayedBytes.Load(); b > 0 {
						onBytes(b)
					}
				}
			}
		}()
	}

	var srcErr, dstErr error
	var waitWG sync.WaitGroup
	waitWG.Add(2)
	go func() {
		defer waitWG.Done()
		_, srcErr = srcConn.WaitOperation(ctx, srcOp.ID)
	}()
	go func() {
		defer waitWG.Done()
		_, dstErr = dstConn.WaitOperation(ctx, dstOp.ID)
	}()
	waitWG.Wait()
	close(progressDone)
	closeAll()
	wg.Wait()

	if dstErr != nil {
		return relayedBytes.Load(), fmt.Errorf("target operation failed: %w", dstErr)
	}
	if srcErr != nil {
		return relayedBytes.Load(), fmt.Errorf("source operation failed: %w", srcErr)
	}
	return relayedBytes.Load(), nil
}

// pumpWS copies WebSocket frames verbatim from src to dst until either side closes,
// optionally pacing throughput to bandwidthLimitMBps (MI10).
func pumpWS(src, dst *websocket.Conn, counter *atomic.Int64, bandwidthLimitMBps int) {
	started := time.Now()
	var localBytes int64
	for {
		msgType, payload, err := src.ReadMessage()
		if err != nil {
			_ = dst.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second))
			return
		}
		if err := dst.WriteMessage(msgType, payload); err != nil {
			return
		}
		n := int64(len(payload))
		counter.Add(n)
		if bandwidthLimitMBps > 0 && n > 0 {
			localBytes += n
			expected := time.Duration(float64(localBytes) / float64(bandwidthLimitMBps*1024*1024) * float64(time.Second))
			if wait := expected - time.Since(started); wait > 5*time.Millisecond {
				time.Sleep(wait)
			}
		}
	}
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
