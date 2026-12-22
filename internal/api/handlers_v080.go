package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/billing"
	"incuscenter/internal/incus"
)

var (
	haRestartLockMu      sync.Mutex
	haRestartInFlight    = map[string]bool{}
	computeDRSCooldownMu sync.Mutex
	computeDRSCooldowns  = map[string]time.Time{}
)

// v0.8.0 closes the catalog gaps that Incus can actually enforce:
// folders, snapshot retention, DHCP reservations, shared-storage HA decisions,
// image aliases, compute-DRS telemetry gates, maintenance classification,
// k3s etcd snapshots, and an audited Talos bootstrap acknowledgement.

func (s *Server) registerV080Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/inventory/folders", s.authSvc.RequireRole(auth.RoleViewer, s.handleListFolders))
	mux.HandleFunc("POST /api/v1/inventory/folders", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateFolder))
	mux.HandleFunc("POST /api/v1/inventory/folders/{id}/objects", s.authSvc.RequireRole(auth.RoleOperator, s.handleAddFolderObject))

	mux.HandleFunc("GET /api/v1/snapshots/schedules", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSnapshotSchedules))
	mux.HandleFunc("POST /api/v1/snapshots/schedules", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSnapshotSchedule))
	mux.HandleFunc("POST /api/v1/snapshots/schedules/{id}/run", s.authSvc.RequireRole(auth.RoleOperator, s.handleRunSnapshotSchedule))

	mux.HandleFunc("GET /api/v1/networks/dhcp-reservations", s.authSvc.RequireRole(auth.RoleViewer, s.handleListDHCPReservations))
	mux.HandleFunc("POST /api/v1/networks/dhcp-reservations", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateDHCPReservation))
	mux.HandleFunc("DELETE /api/v1/networks/dhcp-reservations/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteDHCPReservation))

	mux.HandleFunc("GET /api/v1/images/library", s.authSvc.RequireRole(auth.RoleViewer, s.handleListImageAliases))
	mux.HandleFunc("POST /api/v1/images/library", s.authSvc.RequireRole(auth.RoleOperator, s.handlePublishImageAlias))

	mux.HandleFunc("POST /api/v1/ops/chargeback/quote", s.authSvc.RequireRole(auth.RoleViewer, s.handleChargebackQuote))
	mux.HandleFunc("POST /api/v1/ops/ha/restart-plan", s.authSvc.RequireRole(auth.RoleOperator, s.handleHARestartPlan))
	mux.HandleFunc("POST /api/v1/ops/compute-drs/tick", s.authSvc.RequireRole(auth.RoleOperator, s.handleComputeDRSTick))
	mux.HandleFunc("POST /api/v1/ops/maintenance/plan", s.authSvc.RequireRole(auth.RoleOperator, s.handleMaintenancePlan))
	mux.HandleFunc("GET /api/v1/ops/restore-report", s.authSvc.RequireRole(auth.RoleViewer, s.handleRestoreReport))

	mux.HandleFunc("POST /api/v1/sdn/l4-lb", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSDNL4))
	mux.HandleFunc("POST /api/v1/k8s/clusters/{id}/etcd-backup", s.authSvc.RequireRole(auth.RoleOperator, s.handleK8sEtcdBackup))
	mux.HandleFunc("POST /api/v1/k8s/clusters/{id}/bootstrap-ack", s.authSvc.RequireRole(auth.RoleOperator, s.handleTalosBootstrapAck))
}

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, name, parent_id, location, created_at FROM inventory_folders ORDER BY name`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type folder struct {
		ID, Name, ParentID, Location, CreatedAt string
	}
	out := []folder{}
	for rows.Next() {
		var f folder
		if rows.Scan(&f.ID, &f.Name, &f.ParentID, &f.Location, &f.CreatedAt) == nil {
			out = append(out, f)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": out, "note": "Folders group inventory. They do not create a vCenter datacenter or linked mode."})
}

func (s *Server) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
		Location string `json:"location"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || strings.ContainsAny(req.Name, "/\\") {
		writeError(w, http.StatusBadRequest, "folder name is required and must not contain a slash")
		return
	}
	id := "fld-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`INSERT INTO inventory_folders (id, name, parent_id, location, created_at) VALUES (?, ?, ?, ?, ?)`,
		id, req.Name, strings.TrimSpace(req.ParentID), strings.TrimSpace(req.Location), now); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "inventory.folder.create", "folder", id, "success", map[string]any{"name": req.Name})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "name": req.Name})
}

func (s *Server) handleAddFolderObject(w http.ResponseWriter, r *http.Request) {
	folderID := r.PathValue("id")
	var req struct {
		HostID     string `json:"host_id"`
		ObjectType string `json:"object_type"`
		ObjectName string `json:"object_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.ObjectType = strings.TrimSpace(req.ObjectType)
	req.ObjectName = strings.TrimSpace(req.ObjectName)
	if req.ObjectType == "" || req.ObjectName == "" {
		writeError(w, http.StatusBadRequest, "object_type and object_name are required")
		return
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM inventory_folders WHERE id = ?`, folderID).Scan(&n); err != nil || n == 0 {
		writeError(w, http.StatusNotFound, "folder not found")
		return
	}
	id := "fobj-" + v07RandomHex(6)
	if _, err := s.db.Exec(`INSERT INTO inventory_folder_objects (id, folder_id, host_id, object_type, object_name) VALUES (?, ?, ?, ?, ?)`,
		id, folderID, strings.TrimSpace(req.HostID), req.ObjectType, req.ObjectName); err != nil {
		writeError(w, http.StatusConflict, "object is already in this folder")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleListSnapshotSchedules(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, host_id, project, instance_name, interval_hours, retain_count, name_prefix, enabled FROM snapshot_schedules ORDER BY instance_name`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type row struct {
		ID, HostID, Project, Instance, Prefix string
		Interval, Retain, Enabled             int
	}
	out := []row{}
	for rows.Next() {
		var x row
		if rows.Scan(&x.ID, &x.HostID, &x.Project, &x.Instance, &x.Interval, &x.Retain, &x.Prefix, &x.Enabled) == nil {
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out})
}

func (s *Server) handleCreateSnapshotSchedule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID        string `json:"host_id"`
		Project       string `json:"project"`
		InstanceName  string `json:"instance_name"`
		IntervalHours int    `json:"interval_hours"`
		RetainCount   int    `json:"retain_count"`
		NamePrefix    string `json:"name_prefix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.HostID) == "" || strings.TrimSpace(req.InstanceName) == "" {
		writeError(w, http.StatusBadRequest, "host_id and instance_name are required")
		return
	}
	if req.IntervalHours < 1 {
		req.IntervalHours = 24
	}
	if req.RetainCount < 1 {
		req.RetainCount = 7
	}
	if req.RetainCount > 64 {
		writeError(w, http.StatusBadRequest, "retain_count must be between 1 and 64")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.NamePrefix == "" {
		req.NamePrefix = "sched"
	}
	if strings.ContainsAny(req.NamePrefix, " /\\") {
		writeError(w, http.StatusBadRequest, "name_prefix must not contain spaces or slashes")
		return
	}
	id := "snapsch-" + v07RandomHex(6)
	next := time.Now().UTC().Add(time.Duration(req.IntervalHours) * time.Hour).Format(time.RFC3339)
	if _, err := s.db.Exec(`INSERT INTO snapshot_schedules (id, host_id, project, instance_name, interval_hours, retain_count, name_prefix, next_run_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.HostID, req.Project, req.InstanceName, req.IntervalHours, req.RetainCount, req.NamePrefix, next); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "retain_count": req.RetainCount, "interval_hours": req.IntervalHours})
}

func (s *Server) handleRunSnapshotSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var hostID, project, instance, prefix string
	var retain int
	if err := s.db.QueryRow(`SELECT host_id, project, instance_name, retain_count, name_prefix FROM snapshot_schedules WHERE id = ? AND enabled = 1`, id).
		Scan(&hostID, &project, &instance, &retain, &prefix); err != nil {
		writeError(w, http.StatusNotFound, "snapshot schedule not found")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	snap := prefix + "-" + time.Now().UTC().Format("20060102t150405")
	op, err := conn.CreateSnapshot(r.Context(), project, instance, snap, false, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, "snapshot create failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, "snapshot create operation failed: "+wErr.Error())
			return
		}
	}
	opID := ""
	if op != nil {
		opID = op.ID
	}
	u := auth.UserFromContext(r.Context())

	existing, err := conn.ListSnapshots(r.Context(), project, instance)
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), u, "snapshot.schedule.run", "instance", hostID+"/"+instance, "failed", map[string]any{"snapshot": snap, "error": "list snapshots failed: " + err.Error()})
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"snapshot":     snap,
			"pruned":       []string{},
			"operation_id": opID,
			"error":        "snapshot created but listing snapshots for retention failed: " + err.Error(),
		})
		return
	}
	names := make([]string, 0, len(existing))
	for _, sn := range existing {
		if strings.HasPrefix(sn.Name, prefix+"-") {
			names = append(names, sn.Name)
		}
	}
	toDelete := snapshotNamesToDelete(names, retain)
	pruned := make([]string, 0, len(toDelete))
	var pruneErrors []string
	for _, name := range toDelete {
		delOp, dErr := conn.DeleteSnapshot(r.Context(), project, instance, name)
		if dErr != nil {
			pruneErrors = append(pruneErrors, fmt.Sprintf("%s: %v", name, dErr))
			continue
		}
		if delOp != nil && delOp.ID != "" {
			if _, wErr := conn.WaitOperation(r.Context(), delOp.ID); wErr != nil {
				pruneErrors = append(pruneErrors, fmt.Sprintf("%s: %v", name, wErr))
				continue
			}
		}
		pruned = append(pruned, name)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE snapshot_schedules SET last_run_at = ? WHERE id = ?`, now, id)
	if len(pruneErrors) > 0 {
		s.authSvc.RecordAudit(r.Context(), u, "snapshot.schedule.run", "instance", hostID+"/"+instance, "failed", map[string]any{"snapshot": snap, "pruned": pruned, "errors": pruneErrors})
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"snapshot":     snap,
			"pruned":       pruned,
			"operation_id": opID,
			"error":        "snapshot retention pruning failed: " + strings.Join(pruneErrors, "; "),
		})
		return
	}
	s.authSvc.RecordAudit(r.Context(), u, "snapshot.schedule.run", "instance", hostID+"/"+instance, "success", map[string]any{"snapshot": snap, "pruned": pruned})
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": snap, "pruned": pruned, "operation_id": opID})
}

func snapshotNamesToDelete(names []string, retain int) []string {
	if retain < 1 {
		retain = 1
	}
	if len(names) <= retain {
		return nil
	}
	// Incus snapshot names with this prefix sort lexicographically by the timestamp suffix.
	cp := append([]string(nil), names...)
	// oldest first after sort
	for i := 0; i < len(cp); i++ {
		for j := i + 1; j < len(cp); j++ {
			if cp[j] < cp[i] {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	return cp[:len(cp)-retain]
}

func (s *Server) handleListDHCPReservations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, host_id, network, mac, ipv4, hostname FROM dhcp_reservations ORDER BY network, ipv4`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type row struct{ ID, HostID, Network, MAC, IPv4, Hostname string }
	out := []row{}
	for rows.Next() {
		var x row
		if rows.Scan(&x.ID, &x.HostID, &x.Network, &x.MAC, &x.IPv4, &x.Hostname) == nil {
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reservations": out,
		"note":         "Reservations are the book IncusCenter keeps beside Incus DHCP leases. They do not rewrite the running lease by themselves.",
	})
}

func (s *Server) handleCreateDHCPReservation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID   string `json:"host_id"`
		Network  string `json:"network"`
		MAC      string `json:"mac"`
		IPv4     string `json:"ipv4"`
		Hostname string `json:"hostname"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.MAC = strings.ToLower(strings.TrimSpace(req.MAC))
	req.IPv4 = strings.TrimSpace(req.IPv4)
	req.Network = strings.TrimSpace(req.Network)
	if req.HostID == "" || req.Network == "" || net.ParseIP(req.IPv4) == nil || net.ParseIP(req.IPv4).To4() == nil {
		writeError(w, http.StatusBadRequest, "host_id, network and an IPv4 address are required")
		return
	}
	if _, err := net.ParseMAC(req.MAC); err != nil {
		writeError(w, http.StatusBadRequest, "mac must be a hardware address")
		return
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM dhcp_reservations WHERE host_id = ? AND network = ? AND (mac = ? OR ipv4 = ?)`,
		req.HostID, req.Network, req.MAC, req.IPv4).Scan(&n)
	if n > 0 {
		writeError(w, http.StatusConflict, "MAC or IPv4 is already reserved on this network")
		return
	}
	id := "dhcp-" + v07RandomHex(6)
	if _, err := s.db.Exec(`INSERT INTO dhcp_reservations (id, host_id, network, mac, ipv4, hostname) VALUES (?, ?, ?, ?, ?, ?)`,
		id, req.HostID, req.Network, req.MAC, req.IPv4, strings.TrimSpace(req.Hostname)); err != nil {
		writeError(w, http.StatusConflict, "reservation conflicts with an existing row")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteDHCPReservation(w http.ResponseWriter, r *http.Request) {
	res, err := s.db.Exec(`DELETE FROM dhcp_reservations WHERE id = ?`, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeError(w, http.StatusNotFound, "reservation not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListImageAliases(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT id, alias, fingerprint, source_host_id, description FROM image_library_aliases ORDER BY alias`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type row struct{ ID, Alias, Fingerprint, SourceHost, Description string }
	out := []row{}
	for rows.Next() {
		var x row
		if rows.Scan(&x.ID, &x.Alias, &x.Fingerprint, &x.SourceHost, &x.Description) == nil {
			out = append(out, x)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"aliases": out})
}

func (s *Server) handlePublishImageAlias(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Alias        string `json:"alias"`
		Fingerprint  string `json:"fingerprint"`
		SourceHostID string `json:"source_host_id"`
		Description  string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Alias = strings.TrimSpace(req.Alias)
	req.Fingerprint = strings.TrimSpace(req.Fingerprint)
	if req.Alias == "" || len(req.Fingerprint) < 12 || req.SourceHostID == "" {
		writeError(w, http.StatusBadRequest, "alias, fingerprint and source_host_id are required")
		return
	}
	id := "img-" + v07RandomHex(6)
	if _, err := s.db.Exec(`INSERT INTO image_library_aliases (id, alias, fingerprint, source_host_id, description) VALUES (?, ?, ?, ?, ?)`,
		id, req.Alias, req.Fingerprint, req.SourceHostID, strings.TrimSpace(req.Description)); err != nil {
		writeError(w, http.StatusConflict, "alias already exists")
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "image.alias.publish", "image", req.Alias, "success", map[string]any{"fingerprint": req.Fingerprint, "source_host_id": req.SourceHostID})
	writeJSON(w, http.StatusCreated, map[string]string{"id": id, "alias": req.Alias})
}

func (s *Server) handleChargebackQuote(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VCPU     int     `json:"vcpu"`
		MemoryMB int     `json:"memory_mb"`
		DiskGB   int     `json:"disk_gb"`
		Hours    float64 `json:"hours"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.Hours <= 0 || req.Hours > 24*366 {
		writeError(w, http.StatusBadRequest, "hours must be between 0 and one year")
		return
	}
	rc, err := s.billing.GetDefaultRateCard(r.Context())
	if err != nil {
		writeError(w, http.StatusConflict, "no default rate card; create one before quoting chargeback")
		return
	}
	est := billing.EstimateCost(rc, req.VCPU, req.MemoryMB, req.DiskGB, 0, 0)
	cents := chargeForHours(est.HourlyCents, req.Hours)
	writeJSON(w, http.StatusOK, map[string]any{
		"rate_card":    rc.Name,
		"currency":     rc.Currency,
		"hours":        req.Hours,
		"hourly_cents": est.HourlyCents,
		"total_cents":  cents,
		"note":         "Hours times the default rate card. This is not a VCF chargeback or showback suite.",
	})
}

func chargeForHours(hourlyCents, hours float64) float64 {
	if hours < 0 {
		hours = 0
	}
	return float64(int(hourlyCents*hours*100+0.5)) / 100
}

type haRestartInstance struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	Pool    string `json:"pool"`
	Driver  string `json:"driver"`
}

func storageIsShared(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "ceph", "cephfs", "lvmcluster":
		return true
	default:
		return false
	}
}

// verifyInstanceSharedStorage queries Incus for the instance's actual root disk pool and verifies
// that the pool's real storage driver is shared (never trusting client-supplied driver strings on execute).
func verifyInstanceSharedStorage(ctx context.Context, conn incus.Connector, poolDrivers map[string]string, project, name string) (string, bool, string) {
	inst, err := conn.GetInstance(ctx, project, name)
	if err != nil || inst == nil {
		return "", false, "cannot verify root storage pool from Incus (fail-closed)"
	}
	rootPool := ""
	findRoot := func(devs map[string]map[string]string) string {
		if r, ok := devs["root"]; ok && r["pool"] != "" {
			return r["pool"]
		}
		for _, d := range devs {
			if d["type"] == "disk" && d["path"] == "/" && d["pool"] != "" {
				return d["pool"]
			}
		}
		return ""
	}
	rootPool = findRoot(inst.ExpandedDevices)
	if rootPool == "" {
		rootPool = findRoot(inst.Devices)
	}
	if rootPool == "" {
		return "", false, "root disk pool could not be determined from Incus instance config (fail-closed)"
	}
	realDriver, ok := poolDrivers[rootPool]
	if !ok || strings.TrimSpace(realDriver) == "" {
		return "", false, fmt.Sprintf("storage pool %q driver unknown on host (fail-closed)", rootPool)
	}
	if !storageIsShared(realDriver) {
		return realDriver, false, fmt.Sprintf("verified Incus root pool %q uses local driver %q; refusing operation", rootPool, realDriver)
	}
	return realDriver, true, ""
}

func (s *Server) handleHARestartPlan(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		FailedHostID     string              `json:"failed_host_id"`
		HostID           string              `json:"host_id"`
		TargetMember     string              `json:"target_member"`
		Execute          bool                `json:"execute"`
		FencingConfirmed bool                `json:"fencing_confirmed"`
		Instances        []haRestartInstance `json:"instances"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	type decision struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if req.Execute {
		if strings.TrimSpace(req.HostID) == "" {
			writeError(w, http.StatusBadRequest, "host_id is required when execute=true")
			return
		}
		if !req.FencingConfirmed {
			writeError(w, http.StatusConflict, "autonomous HA restart refused: fencing_confirmed=true is required to prevent split-brain")
			return
		}
		lockKey := strings.TrimSpace(req.FailedHostID)
		if lockKey == "" {
			lockKey = strings.TrimSpace(req.HostID)
		}
		haRestartLockMu.Lock()
		if haRestartInFlight[lockKey] {
			haRestartLockMu.Unlock()
			writeError(w, http.StatusConflict, "HA restart already in progress for "+lockKey)
			return
		}
		haRestartInFlight[lockKey] = true
		haRestartLockMu.Unlock()
		defer func() {
			haRestartLockMu.Lock()
			delete(haRestartInFlight, lockKey)
			haRestartLockMu.Unlock()
		}()
	}

	var conn incus.Connector
	poolDrivers := map[string]string{}
	if req.Execute {
		var err error
		conn, _, err = s.collector.GetConnector(r.Context(), req.HostID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "host connector unavailable: "+err.Error())
			return
		}
		pools, pErr := conn.ListStoragePools(r.Context())
		if pErr != nil {
			writeError(w, http.StatusBadGateway, "cannot verify storage pools from Incus: "+pErr.Error())
			return
		}
		for _, p := range pools {
			poolDrivers[p.Name] = p.Driver
		}
	}

	out := make([]decision, 0, len(req.Instances))
	restartable := 0
	restarted := 0
	var execErrors []string
	for _, inst := range req.Instances {
		proj := inst.Project
		if proj == "" {
			proj = "default"
		}
		if !req.Execute {
			if !storageIsShared(inst.Driver) {
				out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "refused", Reason: "root pool is local; refusing restart rather than claiming shared-storage HA"})
				continue
			}
			restartable++
			out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "eligible", Reason: "root pool is shared; a restart on another member is possible"})
			continue
		}
		// Server-side verification: ignore client-supplied driver and verify actual root pool driver via Incus.
		realDriver, isShared, denyReason := verifyInstanceSharedStorage(r.Context(), conn, poolDrivers, proj, inst.Name)
		if !isShared {
			out = append(out, decision{Name: inst.Name, Driver: realDriver, Action: "refused", Reason: denyReason})
			continue
		}
		restartable++
		if strings.TrimSpace(req.TargetMember) != "" {
			if hc, ok := conn.(*incus.HTTPConnector); ok {
				migOp, mErr := hc.MigrateInstanceIntraCluster(r.Context(), proj, inst.Name, strings.TrimSpace(req.TargetMember), inst.Name, "", false, false)
				if mErr != nil {
					execErrors = append(execErrors, fmt.Sprintf("%s migrate: %v", inst.Name, mErr))
					out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "failed", Reason: "migrate failed: " + mErr.Error()})
					continue
				}
				if migOp != nil && migOp.ID != "" {
					if _, wErr := conn.WaitOperation(r.Context(), migOp.ID); wErr != nil {
						execErrors = append(execErrors, fmt.Sprintf("%s migrate wait: %v", inst.Name, wErr))
						out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "failed", Reason: "migrate wait failed: " + wErr.Error()})
						continue
					}
				}
			}
		}
		startOp, sErr := conn.UpdateInstanceState(r.Context(), proj, inst.Name, "start", false, 60)
		if sErr != nil {
			execErrors = append(execErrors, fmt.Sprintf("%s start: %v", inst.Name, sErr))
			out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "failed", Reason: "start failed: " + sErr.Error()})
			continue
		}
		if startOp != nil && startOp.ID != "" {
			if _, wErr := conn.WaitOperation(r.Context(), startOp.ID); wErr != nil {
				execErrors = append(execErrors, fmt.Sprintf("%s start wait: %v", inst.Name, wErr))
				out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "failed", Reason: "start wait failed: " + wErr.Error()})
				continue
			}
		}
		restarted++
		out = append(out, decision{Name: inst.Name, Driver: inst.Driver, Action: "restarted", Reason: "started on shared storage after confirmed fencing"})
	}

	if req.Execute {
		auditStatus := "success"
		httpCode := http.StatusOK
		if len(execErrors) > 0 {
			auditStatus = "failed"
			httpCode = http.StatusBadGateway
		}
		s.authSvc.RecordAudit(r.Context(), actor, "ha.restart.execute", "host", req.FailedHostID, auditStatus, map[string]any{
			"host_id":       req.HostID,
			"target_member": req.TargetMember,
			"restarted":     restarted,
			"errors":        execErrors,
		})
		writeJSON(w, httpCode, map[string]any{
			"failed_host_id": req.FailedHostID,
			"executed":       true,
			"restartable":    restartable,
			"restarted":      restarted,
			"errors":         execErrors,
			"decisions":      out,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"failed_host_id": req.FailedHostID,
		"executed":       false,
		"restartable":    restartable,
		"decisions":      out,
		"note":           "Plan only (pass execute=true with fencing_confirmed=true to execute shared-storage restarts). Local-disk workloads are always refused.",
	})
}

type computeHostLoad struct {
	Name     string
	MemKnown bool
	MemPct   float64
}

func planComputeRebalance(hosts []computeHostLoad) (bool, string, string, string) {
	if len(hosts) < 2 {
		return false, "need at least two hosts", "", ""
	}
	for _, h := range hosts {
		if !h.MemKnown {
			return false, "incomplete memory telemetry on " + h.Name + "; refusing to rebalance", "", ""
		}
	}
	maxI, minI := 0, 0
	for i := range hosts {
		if hosts[i].MemPct > hosts[maxI].MemPct {
			maxI = i
		}
		if hosts[i].MemPct < hosts[minI].MemPct {
			minI = i
		}
	}
	gap := hosts[maxI].MemPct - hosts[minI].MemPct
	if gap < 15 {
		return false, fmt.Sprintf("memory gap %.1f%% is below the 15%% minimum", gap), "", ""
	}
	return true, fmt.Sprintf("one move; gap %.1f%%", gap), hosts[maxI].Name, hosts[minI].Name
}

func (s *Server) handleComputeDRSTick(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		Execute      bool   `json:"execute"`
		CooldownSec  int    `json:"cooldown_sec"`
		Hosts        []struct {
			Name     string  `json:"name"`
			MemKnown bool    `json:"mem_known"`
			MemPct   float64 `json:"mem_pct"`
		} `json:"hosts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	loads := make([]computeHostLoad, 0, len(req.Hosts))
	if len(req.Hosts) > 0 {
		for _, h := range req.Hosts {
			loads = append(loads, computeHostLoad{Name: h.Name, MemKnown: h.MemKnown, MemPct: h.MemPct})
		}
	} else if strings.TrimSpace(req.HostID) != "" {
		// Fail-closed: require a successful cluster member list for host_id.
		// Never fall back to unrelated hosts across the control plane if member discovery fails or returns 0 Online members.
		conn, _, cErr := s.collector.GetConnector(r.Context(), req.HostID)
		if cErr != nil {
			writeError(w, http.StatusBadGateway, "host connector unavailable for compute DRS metrics: "+cErr.Error())
			return
		}
		cms, mErr := conn.ListClusterMembers(r.Context())
		if mErr != nil {
			writeError(w, http.StatusBadGateway, "cannot list cluster members for compute DRS metrics: "+mErr.Error())
			return
		}
		clusterMembers := map[string]bool{}
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Online") {
				clusterMembers[m.ServerName] = true
			}
		}
		if len(clusterMembers) > 0 {
			snaps, _ := s.collector.GetAllSnapshots(r.Context())
			for _, snap := range snaps {
				memberName := snap.Host.Name
				if snap.ServerInfo != nil && snap.ServerInfo.Environment.ServerName != "" {
					memberName = snap.ServerInfo.Environment.ServerName
				}
				if !clusterMembers[memberName] {
					continue
				}
				if snap.Resources != nil && snap.Resources.Memory.Total > 0 {
					pct := float64(snap.Resources.Memory.Used) * 100.0 / float64(snap.Resources.Memory.Total)
					loads = append(loads, computeHostLoad{Name: memberName, MemKnown: true, MemPct: pct})
				} else {
					loads = append(loads, computeHostLoad{Name: memberName, MemKnown: false})
				}
			}
		}
	}
	ok, reason, from, to := planComputeRebalance(loads)
	if !req.Execute || !ok {
		writeJSON(w, http.StatusOK, map[string]any{
			"move":     ok,
			"executed": false,
			"reason":   reason,
			"from":     from,
			"to":       to,
			"limit":    1,
			"note":     "Decision only (pass execute=true with host_id and instance_name to execute one cooldown-gated live move).",
		})
		return
	}
	if strings.TrimSpace(req.HostID) == "" || strings.TrimSpace(req.InstanceName) == "" {
		writeError(w, http.StatusBadRequest, "host_id and instance_name are required when execute=true")
		return
	}
	proj := strings.TrimSpace(req.Project)
	if proj == "" {
		proj = "default"
	}
	cooldown := time.Duration(req.CooldownSec) * time.Second
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	cdKey := req.HostID + "/" + proj + "/" + req.InstanceName
	computeDRSCooldownMu.Lock()
	if last, exists := computeDRSCooldowns[cdKey]; exists && time.Since(last) < cooldown {
		rem := int((cooldown - time.Since(last)).Seconds())
		computeDRSCooldownMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]any{
			"move":            true,
			"executed":        false,
			"from":            from,
			"to":              to,
			"cooldown_remain": rem,
			"error":           fmt.Sprintf("compute DRS cooldown active for %s (%ds remaining)", req.InstanceName, rem),
		})
		return
	}
	computeDRSCooldownMu.Unlock()

	hc := s.getHTTPConnector(w, r, req.HostID)
	if hc == nil {
		return
	}
	// Verify that target member "to" is an Online member of this host's Incus cluster (fail-closed).
	cms, cmErr := hc.ListClusterMembers(r.Context())
	if cmErr != nil {
		writeError(w, http.StatusBadGateway, "cannot verify cluster members before compute DRS execution: "+cmErr.Error())
		return
	}
	targetOnline := false
	for _, m := range cms {
		if m.ServerName == to && strings.EqualFold(m.Status, "Online") {
			targetOnline = true
			break
		}
	}
	if !targetOnline {
		writeError(w, http.StatusConflict, fmt.Sprintf("compute DRS target %q is not an Online cluster member of host %s", to, req.HostID))
		return
	}
	op, err := hc.MigrateInstanceIntraCluster(r.Context(), proj, req.InstanceName, to, req.InstanceName, "", true, false)
	if err != nil {
		s.authSvc.RecordAudit(r.Context(), actor, "compute_drs.execute", "instance", cdKey, "failed", map[string]any{"from": from, "to": to, "error": err.Error()})
		writeError(w, http.StatusBadGateway, "compute DRS migration failed: "+err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
			s.authSvc.RecordAudit(r.Context(), actor, "compute_drs.execute", "instance", cdKey, "failed", map[string]any{"from": from, "to": to, "error": wErr.Error()})
			writeError(w, http.StatusBadGateway, "compute DRS migration operation failed: "+wErr.Error())
			return
		}
	}
	computeDRSCooldownMu.Lock()
	computeDRSCooldowns[cdKey] = time.Now().UTC()
	computeDRSCooldownMu.Unlock()
	s.authSvc.RecordAudit(r.Context(), actor, "compute_drs.execute", "instance", cdKey, "success", map[string]any{"from": from, "to": to, "reason": reason})
	writeJSON(w, http.StatusOK, map[string]any{
		"move":     true,
		"executed": true,
		"instance": req.InstanceName,
		"from":     from,
		"to":       to,
		"reason":   reason,
		"limit":    1,
	})
}

func (s *Server) handleMaintenancePlan(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		HostID       string              `json:"host_id"`
		Member       string              `json:"member"`
		TargetMember string              `json:"target_member"`
		Execute      bool                `json:"execute"`
		Instances    []haRestartInstance `json:"instances"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	type row struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	var hc *incus.HTTPConnector
	poolDrivers := map[string]string{}
	if req.Execute {
		if strings.TrimSpace(req.HostID) == "" || strings.TrimSpace(req.TargetMember) == "" {
			writeError(w, http.StatusBadRequest, "host_id and target_member are required when execute=true")
			return
		}
		hc = s.getHTTPConnector(w, r, req.HostID)
		if hc == nil {
			return
		}
		pools, pErr := hc.ListStoragePools(r.Context())
		if pErr != nil {
			writeError(w, http.StatusBadGateway, "cannot verify storage pools from Incus: "+pErr.Error())
			return
		}
		for _, p := range pools {
			poolDrivers[p.Name] = p.Driver
		}
	}
	out := []row{}
	migrated := 0
	var execErrors []string
	for _, inst := range req.Instances {
		proj := inst.Project
		if proj == "" {
			proj = "default"
		}
		if !req.Execute {
			if !storageIsShared(inst.Driver) {
				out = append(out, row{inst.Name, inst.Driver, "blocked", "local root disk cannot be moved by a maintenance evacuate"})
				continue
			}
			out = append(out, row{inst.Name, inst.Driver, "migrate", "use the storage migration path; do not call cluster evacuate for this disk"})
			continue
		}
		realDriver, isShared, denyReason := verifyInstanceSharedStorage(r.Context(), hc, poolDrivers, proj, inst.Name)
		if !isShared {
			out = append(out, row{inst.Name, realDriver, "blocked", denyReason})
			continue
		}
		op, err := hc.MigrateInstanceIntraCluster(r.Context(), proj, inst.Name, strings.TrimSpace(req.TargetMember), inst.Name, "", true, false)
		if err != nil {
			execErrors = append(execErrors, fmt.Sprintf("%s: %v", inst.Name, err))
			out = append(out, row{inst.Name, inst.Driver, "failed", "migration failed: " + err.Error()})
			continue
		}
		if op != nil && op.ID != "" {
			if _, wErr := hc.WaitOperation(r.Context(), op.ID); wErr != nil {
				execErrors = append(execErrors, fmt.Sprintf("%s: %v", inst.Name, wErr))
				out = append(out, row{inst.Name, inst.Driver, "failed", "migration wait failed: " + wErr.Error()})
				continue
			}
		}
		migrated++
		out = append(out, row{inst.Name, inst.Driver, "migrated", "migrated to " + req.TargetMember + " via intra-cluster live migration"})
	}
	if req.Execute {
		auditStatus := "success"
		httpCode := http.StatusOK
		if len(execErrors) > 0 {
			auditStatus = "failed"
			httpCode = http.StatusBadGateway
		}
		s.authSvc.RecordAudit(r.Context(), actor, "maintenance.migrate.execute", "host", req.HostID+"/"+req.Member, auditStatus, map[string]any{
			"target_member": req.TargetMember,
			"migrated":      migrated,
			"errors":        execErrors,
		})
		writeJSON(w, httpCode, map[string]any{
			"member":        req.Member,
			"target_member": req.TargetMember,
			"executed":      true,
			"migrated":      migrated,
			"errors":        execErrors,
			"instances":     out,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"member": req.Member, "executed": false, "instances": out})
}

func (s *Server) handleRestoreReport(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT name, instance_name, target_name, last_status, COALESCE(last_error, ''), COALESCE(last_run_at, '')
		FROM replication_jobs ORDER BY name
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type job struct {
		Name, Instance, Target, Status, Error, LastRun string
	}
	out := []job{}
	succeeded, failed := 0, 0
	for rows.Next() {
		var j job
		if rows.Scan(&j.Name, &j.Instance, &j.Target, &j.Status, &j.Error, &j.LastRun) == nil {
			out = append(out, j)
			switch j.Status {
			case "succeeded":
				succeeded++
			case "failed":
				failed++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"jobs": out, "succeeded": succeeded, "failed": failed,
		"note": "Replication outcomes only. There is no changed-block tracking.",
	})
}

func (s *Server) handleCreateSDNL4(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HostID        string   `json:"host_id"`
		Network       string   `json:"network"`
		ListenAddress string   `json:"listen_address"`
		Description   string   `json:"description"`
		Backends      []string `json:"backends"`
		Protocol      string   `json:"protocol"`
		ListenPort    string   `json:"listen_port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.HostID == "" || req.Network == "" || req.ListenAddress == "" || len(req.Backends) == 0 {
		writeError(w, http.StatusBadRequest, "host_id, network, listen_address and at least one backend are required")
		return
	}
	if req.Protocol == "" {
		req.Protocol = "tcp"
	}
	if req.Protocol != "tcp" && req.Protocol != "udp" {
		writeError(w, http.StatusBadRequest, "protocol must be tcp or udp")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	lbConn, ok := conn.(interface {
		CreateNetworkLoadBalancer(ctx context.Context, network string, lb incus.NetworkLoadBalancer) error
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "host connector does not support OVN load balancers")
		return
	}
	backends := make([]incus.NetworkLoadBalancerBackend, 0, len(req.Backends))
	targetNames := make([]string, 0, len(req.Backends))
	for i, addr := range req.Backends {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		bName := fmt.Sprintf("b%d", i+1)
		backends = append(backends, incus.NetworkLoadBalancerBackend{
			Name:          bName,
			TargetAddress: addr,
		})
		targetNames = append(targetNames, bName)
	}
	if len(backends) == 0 {
		writeError(w, http.StatusBadRequest, "at least one non-empty backend address is required")
		return
	}
	lb := incus.NetworkLoadBalancer{
		ListenAddress: req.ListenAddress,
		Description:   req.Description,
		Backends:      backends,
		Ports: []incus.NetworkLoadBalancerPort{{
			Protocol:      req.Protocol,
			ListenPort:    req.ListenPort,
			TargetBackend: targetNames,
		}},
	}
	if err := lbConn.CreateNetworkLoadBalancer(r.Context(), req.Network, lb); err != nil {
		writeError(w, http.StatusBadGateway, "OVN load balancer create failed: "+err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.l4_lb.create", "network", req.Network, "success", map[string]any{"listen": req.ListenAddress})
	writeJSON(w, http.StatusCreated, map[string]any{
		"status": "created",
		"kind":   "incus_ovn_load_balancer",
		"note":   "This is the Incus OVN L4 load balancer. The Caddy/Nginx renderer remains a config model and is not deployed.",
	})
}

func k3sEtcdSnapshotCommand() []string {
	return []string{"/bin/sh", "-c", "k3s etcd-snapshot save", "_"}
}

func (s *Server) handleK8sEtcdBackup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, hostID, project, distro string
	if err := s.db.QueryRow(`SELECT name, host_id, project, distro FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&name, &hostID, &project, &distro); err != nil {
		writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
		return
	}
	if distro != "k3s" {
		writeError(w, http.StatusNotImplemented, "etcd snapshot save is only implemented for k3s")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	execConn, ok := conn.(interface {
		ExecCommandCapture(ctx context.Context, project, name string, command []string) (*incus.ExecResult, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "host connector does not support in-guest command execution")
		return
	}
	cp := name + "-cp-1"
	res, execErr := execConn.ExecCommandCapture(r.Context(), project, cp, k3sEtcdSnapshotCommand())
	status := "succeeded"
	msg := "k3s etcd-snapshot save completed"
	code := http.StatusOK
	if execErr != nil || res == nil || res.ReturnCode != 0 {
		status = "failed"
		code = http.StatusBadGateway
		if execErr != nil {
			msg = execErr.Error()
		} else if res != nil {
			msg = fmt.Sprintf("exit %d: %s", res.ReturnCode, strings.TrimSpace(res.Stderr))
		} else {
			msg = "empty exec result"
		}
	}
	bid := "etcd-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`INSERT INTO k8s_etcd_backups (id, cluster_id, status, message, created_at) VALUES (?, ?, ?, ?, ?)`, bid, id, status, msg, now)
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.etcd_backup", "k8s_cluster", id, status, map[string]any{"node": cp})
	writeJSON(w, code, map[string]string{"id": bid, "status": status, "message": msg})
}

func (s *Server) handleTalosBootstrapAck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Confirmed {
		writeError(w, http.StatusBadRequest, "confirmed=true is required; bootstrap stays a manual talosctl step")
		return
	}
	var distro, endpoint string
	if err := s.db.QueryRow(`SELECT distro, api_endpoint FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&distro, &endpoint); err != nil {
		writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
		return
	}
	if distro != "talos" {
		writeError(w, http.StatusBadRequest, "bootstrap acknowledgement is only for Talos clusters")
		return
	}
	host, port, err := endpointHostPort(endpoint)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(r.Context(), "tcp", net.JoinHostPort(host, port))
	if err != nil {
		writeError(w, http.StatusConflict, "API port is not reachable; status stays bootstrapping")
		return
	}
	_ = c.Close()
	msg := "operator confirmed bootstrap; API port is reachable. This is not a kubectl Ready probe."
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET status = 'ready', status_message = ?, updated_at = ? WHERE id = ?`, msg, now, id)
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.bootstrap_ack", "k8s_cluster", id, "success", map[string]any{"endpoint": endpoint})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "status_message": msg})
}

func endpointHostPort(raw string) (string, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("api endpoint is empty")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u := strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	host, port, err := net.SplitHostPort(u)
	if err != nil {
		return "", "", fmt.Errorf("api endpoint has no host")
	}
	if port == "" {
		port = "6443"
	}
	return host, port, nil
}

func (s *Server) sdnPathMode(vpcID string) (string, string) {
	var status, ovn string
	err := s.db.QueryRow(`SELECT status, ovn_network FROM sdn_vpcs WHERE id = ?`, vpcID).Scan(&status, &ovn)
	if err == nil && strings.TrimSpace(ovn) != "" && status == "ovn_synced" {
		return "ovn_acl_attached", "Policy verdict. The VPC ACL is recorded as attached to the OVN network. This is not a live packet trace."
	}
	return "policy_model", sdnPolicyModelNote
}
