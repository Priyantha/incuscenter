package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/incus"
)

// --- v0.6.0 Epic 1: Live Storage vMotion (Same-Host / Intra-Cluster Datastore Migration) ---

var (
	svmotionConcMu       sync.Mutex
	svmotionActiveByPool = map[string]int{} // "hostID/poolName" -> active storage migrations
)

const maxConcurrentStorageVMotionsPerPool = 2

func (s *Server) registerStorageVMotionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/migrations/storage-vmotion", s.authSvc.RequireRole(auth.RoleOperator, s.handleLiveStorageVMotion))
}

func (s *Server) handleLiveStorageVMotion(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID          string `json:"host_id"`
		Project         string `json:"project"`
		InstanceName    string `json:"instance_name"`
		TargetPool      string `json:"target_pool"`
		TargetMember    string `json:"target_cluster_member"` // optional: same host if empty
		StoragePolicyID string `json:"storage_policy_id"`     // optional SPBM verification
		Live            *bool  `json:"live"`                  // default true for running workloads
		DryRun          bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	req.TargetPool = strings.TrimSpace(req.TargetPool)
	req.TargetMember = strings.TrimSpace(req.TargetMember)
	if req.HostID == "" || req.InstanceName == "" || req.TargetPool == "" {
		writeError(w, http.StatusBadRequest, "host_id, instance_name, and target_pool are required")
		return
	}
	wantLive := true
	if req.Live != nil {
		wantLive = *req.Live
	}

	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": "host not found: " + err.Error()})
			return
		}
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	inst, err := conn.GetInstance(r.Context(), req.Project, req.InstanceName)
	if err != nil {
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "blocker": "get instance: " + err.Error()})
			return
		}
		writeError(w, http.StatusBadGateway, "get instance: "+err.Error())
		return
	}

	sourcePool := ""
	if rootDev, ok := inst.ExpandedDevices["root"]; ok {
		sourcePool = strings.TrimSpace(rootDev["pool"])
	}
	if sourcePool != "" && strings.EqualFold(sourcePool, req.TargetPool) && (req.TargetMember == "" || strings.EqualFold(req.TargetMember, inst.Location)) {
		msg := fmt.Sprintf("instance %q is already stored on pool %q", req.InstanceName, req.TargetPool)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "source_pool": sourcePool, "target_pool": req.TargetPool, "blocker": msg})
			return
		}
		writeError(w, http.StatusConflict, msg)
		return
	}

	// Verify target storage pool exists on the host and inspect capacity/driver.
	var targetPoolObj *incus.StoragePool
	var snap *collector.HostSnapshot
	if sn, sErr := s.collector.GetHostSnapshot(r.Context(), req.HostID); sErr == nil && sn != nil {
		snap = sn
		for i := range sn.StoragePools {
			if sn.StoragePools[i].Name == req.TargetPool {
				targetPoolObj = &sn.StoragePools[i]
				break
			}
		}
	}
	if targetPoolObj == nil {
		// Fallback to live connector query in case pool was just created.
		if pools, pErr := conn.ListStoragePools(r.Context()); pErr == nil {
			for i := range pools {
				if pools[i].Name == req.TargetPool {
					p := pools[i]
					targetPoolObj = &p
					break
				}
			}
		}
	}
	if targetPoolObj == nil {
		msg := fmt.Sprintf("target storage pool %q not found on host %q", req.TargetPool, req.HostID)
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "source_pool": sourcePool, "target_pool": req.TargetPool, "blocker": msg})
			return
		}
		writeError(w, http.StatusNotFound, msg)
		return
	}

	// Capacity check: ensure target pool has enough free space for the root volume (when pool telemetry is available).
	var freeBytes, totalBytes uint64
	if targetPoolObj.SpaceTotal != nil && *targetPoolObj.SpaceTotal > 0 {
		totalBytes = uint64(*targetPoolObj.SpaceTotal)
		var usedB uint64
		if targetPoolObj.SpaceUsed != nil && *targetPoolObj.SpaceUsed > 0 {
			usedB = uint64(*targetPoolObj.SpaceUsed)
		}
		if totalBytes > usedB {
			freeBytes = totalBytes - usedB
		}
	}
	var rootSizeBytes uint64
	if inst.State != nil {
		if rootDisk, ok := inst.State.Disk["root"]; ok && rootDisk.Usage > 0 {
			rootSizeBytes = uint64(rootDisk.Usage)
		}
	}
	if totalBytes > 0 && rootSizeBytes > 0 && freeBytes < rootSizeBytes {
		msg := fmt.Sprintf("insufficient free space on target pool %q (free=%.1f GiB, required=%.1f GiB)",
			req.TargetPool, float64(freeBytes)/(1024*1024*1024), float64(rootSizeBytes)/(1024*1024*1024))
		if req.DryRun {
			writeJSON(w, http.StatusOK, map[string]any{"ready": false, "source_pool": sourcePool, "target_pool": req.TargetPool, "blocker": msg})
			return
		}
		writeError(w, http.StatusConflict, msg)
		return
	}

	// SPBM policy compliance check (if policy specified).
	if strings.TrimSpace(req.StoragePolicyID) != "" {
		if okSP, reason := s.checkStoragePolicyForCreate(r.Context(), req.HostID, req.Project, req.InstanceName, req.TargetPool, req.StoragePolicyID); !okSP {
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "source_pool": sourcePool, "target_pool": req.TargetPool, "blocker": reason})
				return
			}
			writeError(w, http.StatusConflict, reason)
			return
		}
	}

	// Live migration safety checks.
	var warnings []string
	isRunning := strings.EqualFold(inst.Status, "Running")
	stateful := strings.EqualFold(inst.ExpandedConfig["migration.stateful"], "true")
	if wantLive && isRunning {
		if inst.Type == "virtual-machine" && !stateful {
			msg := "live Storage vMotion for a running VM requires migration.stateful=true (or set live=false for offline storage move)"
			if req.DryRun {
				writeJSON(w, http.StatusOK, map[string]any{"ready": false, "source_pool": sourcePool, "target_pool": req.TargetPool, "stateful": false, "blocker": msg})
				return
			}
			writeError(w, http.StatusConflict, msg)
			return
		}
		if inst.Type != "virtual-machine" {
			warnings = append(warnings, "Live storage migration for running containers uses Incus incremental filesystem sync / CRIU where supported.")
		}
	}
	if !isRunning {
		wantLive = false
	}

	poolKey := req.HostID + "/" + req.TargetPool
	svmotionConcMu.Lock()
	active := svmotionActiveByPool[poolKey]
	svmotionConcMu.Unlock()

	if req.DryRun {
		ready := active < maxConcurrentStorageVMotionsPerPool
		resp := map[string]any{
			"ready":             ready,
			"instance":          inst.Name,
			"type":              inst.Type,
			"status":            inst.Status,
			"source_pool":       sourcePool,
			"target_pool":       req.TargetPool,
			"target_driver":     targetPoolObj.Driver,
			"live":              wantLive,
			"stateful":          stateful,
			"free_gb":           float64(freeBytes) / (1024 * 1024 * 1024),
			"active_migrations": active,
			"concurrency_limit": maxConcurrentStorageVMotionsPerPool,
			"warnings":          warnings,
		}
		if !ready {
			resp["blocker"] = fmt.Sprintf("target pool %q reached concurrent storage migration limit (%d/%d)", req.TargetPool, active, maxConcurrentStorageVMotionsPerPool)
		}
		if snap != nil {
			resp["host_name"] = snap.Host.Name
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	svmotionConcMu.Lock()
	if svmotionActiveByPool[poolKey] >= maxConcurrentStorageVMotionsPerPool {
		svmotionConcMu.Unlock()
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("concurrent Storage vMotion limit (%d) reached for pool %s", maxConcurrentStorageVMotionsPerPool, req.TargetPool))
		return
	}
	svmotionActiveByPool[poolKey]++
	svmotionConcMu.Unlock()
	releaseSlot := func() {
		svmotionConcMu.Lock()
		if svmotionActiveByPool[poolKey] > 0 {
			svmotionActiveByPool[poolKey]--
		}
		svmotionConcMu.Unlock()
	}

	task, _ := s.tasks.Create(r.Context(), req.HostID, actor, "instance.storage_vmotion", req.Project, "instance", req.InstanceName)
	op, err := conn.MigrateInstanceIntraCluster(r.Context(), req.Project, req.InstanceName, req.TargetMember, "", req.TargetPool, wantLive, false)
	if err != nil {
		releaseSlot()
		if task != nil {
			s.tasks.Complete(r.Context(), task.ID, "", "failed", err.Error())
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	opID := ""
	if op != nil {
		opID = op.ID
		if task != nil && opID != "" {
			s.tasks.SetOperationID(r.Context(), task.ID, opID)
		}
	}

	go func(tID, oID string) {
		defer releaseSlot()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()
		if oID != "" {
			if wErr := waitAndVerifyOperation(ctx, conn, &incus.Operation{ID: oID}); wErr != nil {
				if tID != "" {
					s.tasks.Complete(ctx, tID, oID, "failed", wErr.Error())
				}
				return
			}
		}
		s.collector.PollHost(ctx, req.HostID)
		if tID != "" {
			s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Storage vMotion of %s (%s -> %s) completed", req.InstanceName, sourcePool, req.TargetPool))
			s.tasks.Complete(ctx, tID, oID, "succeeded", "")
		}
	}(task.ID, opID)

	s.authSvc.RecordAudit(r.Context(), actor, "instance.storage_vmotion", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"source_pool": sourcePool, "target_pool": req.TargetPool, "live": wantLive, "operation_id": opID,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"task": task, "operation": op, "source_pool": sourcePool, "target_pool": req.TargetPool, "live": wantLive,
	})
}
