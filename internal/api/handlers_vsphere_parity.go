package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/collector"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

// --- 1. Native Incus cluster.rebalance.* Configuration ---

type serverConfigAccessor interface {
	GetServerConfig(ctx context.Context) (map[string]string, error)
	PatchServerConfig(ctx context.Context, updates map[string]string) error
}

func (s *Server) handleGetClusterRebalanceConfig(w http.ResponseWriter, r *http.Request) {
	hostID := r.PathValue("id")
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	acc, ok := conn.(serverConfigAccessor)
	if !ok {
		writeError(w, http.StatusNotImplemented, "connector does not expose /1.0 server config")
		return
	}
	cfg, err := acc.GetServerConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host_id": hostID,
		"rebalance": map[string]string{
			"cluster.rebalance.interval":  firstNonEmptyStr(cfg["cluster.rebalance.interval"], "0"),
			"cluster.rebalance.threshold": firstNonEmptyStr(cfg["cluster.rebalance.threshold"], "20"),
			"cluster.rebalance.batch":     firstNonEmptyStr(cfg["cluster.rebalance.batch"], "1"),
			"cluster.rebalance.cooldown":  firstNonEmptyStr(cfg["cluster.rebalance.cooldown"], "6H"),
		},
	})
}

func (s *Server) handleUpdateClusterRebalanceConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	var req struct {
		Interval  string `json:"interval"`  // seconds, e.g. "0" (disabled) or "60"
		Threshold string `json:"threshold"` // percent imbalance, e.g. "20"
		Batch     string `json:"batch"`     // concurrent migrations, e.g. "1"
		Cooldown  string `json:"cooldown"`  // e.g. "10m"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	acc, ok := conn.(serverConfigAccessor)
	if !ok {
		writeError(w, http.StatusNotImplemented, "connector does not expose /1.0 server config")
		return
	}
	updates := map[string]string{}
	if v := strings.TrimSpace(req.Interval); v != "" {
		updates["cluster.rebalance.interval"] = v
	}
	if v := strings.TrimSpace(req.Threshold); v != "" {
		updates["cluster.rebalance.threshold"] = v
	}
	if v := strings.TrimSpace(req.Batch); v != "" {
		updates["cluster.rebalance.batch"] = v
	}
	if v := strings.TrimSpace(req.Cooldown); v != "" {
		updates["cluster.rebalance.cooldown"] = v
	}
	if len(updates) == 0 {
		writeError(w, http.StatusBadRequest, "no cluster.rebalance.* fields provided")
		return
	}
	if err := acc.PatchServerConfig(r.Context(), updates); err != nil {
		writeError(w, http.StatusBadGateway, "update cluster.rebalance config: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "cluster.rebalance.config", "host", hostID, "success", updates)
	writeJSON(w, http.StatusOK, map[string]any{"updated": true, "rebalance": updates})
}

// --- 2. Affinity & Anti-Affinity Rules + Unified Placement Evaluator ---

type placementAffinityRule struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"` // vm_affinity | vm_anti_affinity | host_affinity | host_anti_affinity
	Instances  []string  `json:"instances"`
	HostIDs    []string  `json:"host_ids"`
	Enforced   bool      `json:"enforced"`
	Enabled    bool      `json:"enabled"`
	Notes      string    `json:"notes"`
	Violations []string  `json:"violations,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Server) loadPlacementAffinityRules(ctx context.Context) []placementAffinityRule {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, kind, instances_json, host_ids_json, enforced, enabled, notes, created_at
		FROM placement_affinity_rules ORDER BY name ASC
	`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []placementAffinityRule{}
	for rows.Next() {
		var r placementAffinityRule
		var instJSON, hostJSON string
		var enf, en int
		if rows.Scan(&r.ID, &r.Name, &r.Kind, &instJSON, &hostJSON, &enf, &en, &r.Notes, &r.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(instJSON), &r.Instances)
			_ = json.Unmarshal([]byte(hostJSON), &r.HostIDs)
			if r.Instances == nil {
				r.Instances = []string{}
			}
			if r.HostIDs == nil {
				r.HostIDs = []string{}
			}
			r.Enforced = enf != 0
			r.Enabled = en != 0
			out = append(out, r)
		}
	}
	return out
}

func (s *Server) handleListPlacementAffinityRules(w http.ResponseWriter, r *http.Request) {
	rules := s.loadPlacementAffinityRules(r.Context())
	snaps, _ := s.collector.GetAllSnapshots(r.Context())

	// Map instance -> hostIDs where it currently lives
	instHost := map[string]string{}
	hostNames := map[string]string{}
	for _, sn := range snaps {
		hostNames[sn.Host.ID] = sn.Host.Name
		for _, inst := range sn.Instances {
			instHost[inst.Name] = sn.Host.ID
		}
	}

	for i := range rules {
		if !rules[i].Enabled {
			continue
		}
		switch rules[i].Kind {
		case "vm_anti_affinity":
			seenHost := map[string]string{}
			for _, name := range rules[i].Instances {
				if hid, ok := instHost[name]; ok {
					if other, dup := seenHost[hid]; dup {
						rules[i].Violations = append(rules[i].Violations, fmt.Sprintf("%s and %s are co-located on %s", other, name, firstNonEmptyStr(hostNames[hid], hid)))
					} else {
						seenHost[hid] = name
					}
				}
			}
		case "vm_affinity":
			var firstHost, firstInst string
			for _, name := range rules[i].Instances {
				if hid, ok := instHost[name]; ok {
					if firstHost == "" {
						firstHost = hid
						firstInst = name
					} else if hid != firstHost {
						rules[i].Violations = append(rules[i].Violations, fmt.Sprintf("%s (on %s) is separated from %s (on %s)", name, firstNonEmptyStr(hostNames[hid], hid), firstInst, firstNonEmptyStr(hostNames[firstHost], firstHost)))
					}
				}
			}
		case "host_affinity":
			allowed := map[string]bool{}
			for _, h := range rules[i].HostIDs {
				allowed[h] = true
			}
			for _, name := range rules[i].Instances {
				if hid, ok := instHost[name]; ok && !allowed[hid] {
					rules[i].Violations = append(rules[i].Violations, fmt.Sprintf("%s is running on non-approved host %s", name, firstNonEmptyStr(hostNames[hid], hid)))
				}
			}
		case "host_anti_affinity":
			forbidden := map[string]bool{}
			for _, h := range rules[i].HostIDs {
				forbidden[h] = true
			}
			for _, name := range rules[i].Instances {
				if hid, ok := instHost[name]; ok && forbidden[hid] {
					rules[i].Violations = append(rules[i].Violations, fmt.Sprintf("%s is running on forbidden host %s", name, firstNonEmptyStr(hostNames[hid], hid)))
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

func (s *Server) handleCreatePlacementAffinityRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		Instances []string `json:"instances"`
		HostIDs   []string `json:"host_ids"`
		Enforced  *bool    `json:"enforced"`
		Notes     string   `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	validKinds := map[string]bool{"vm_affinity": true, "vm_anti_affinity": true, "host_affinity": true, "host_anti_affinity": true}
	if req.Name == "" || !validKinds[req.Kind] || len(req.Instances) == 0 {
		writeError(w, http.StatusBadRequest, "name, valid kind, and at least one instance name are required")
		return
	}
	if (req.Kind == "host_affinity" || req.Kind == "host_anti_affinity") && len(req.HostIDs) == 0 {
		writeError(w, http.StatusBadRequest, "host_ids are required for host_affinity / host_anti_affinity rules")
		return
	}
	enforced := 1
	if req.Enforced != nil && !*req.Enforced {
		enforced = 0
	}
	id, _ := crypto.RandomHex(8)
	instJSON, _ := json.Marshal(req.Instances)
	hostJSON, _ := json.Marshal(req.HostIDs)
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO placement_affinity_rules (id, name, kind, instances_json, host_ids_json, enforced, enabled, notes)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?)
	`, id, req.Name, req.Kind, string(instJSON), string(hostJSON), enforced, strings.TrimSpace(req.Notes))
	if err != nil {
		writeError(w, http.StatusConflict, "create affinity rule failed: "+err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ops.affinity.create", "affinity_rule", req.Name, "success", map[string]any{"kind": req.Kind, "enforced": enforced == 1})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name})
}

func (s *Server) handleDeletePlacementAffinityRule(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM placement_affinity_rules WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ops.affinity.delete", "affinity_rule", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

// checkPlacementAllowed is the SINGLE unified policy evaluator used by CreateInstance, TenantDeploy, Migrate, and DRS Rebalance.
// It checks both placement_affinity_rules (vm_affinity, vm_anti_affinity, host_affinity, host_anti_affinity)
// and project-level placement_restrictions (allowed_host_ids_json).
func (s *Server) checkPlacementAllowed(ctx context.Context, snaps []collector.HostSnapshot, targetHostID, instanceName string, projectOpt ...string) (bool, string) {
	targetProject := "default"
	if len(projectOpt) > 0 && strings.TrimSpace(projectOpt[0]) != "" {
		targetProject = strings.TrimSpace(projectOpt[0])
	}
	instHost := map[string]string{}
	for _, sn := range snaps {
		for _, inst := range sn.Instances {
			instHost[inst.Name] = sn.Host.ID
		}
	}

	// 1. Check enforced placement_affinity_rules
	for _, rule := range s.loadPlacementAffinityRules(ctx) {
		if !rule.Enabled || !rule.Enforced {
			continue
		}
		inRule := false
		for _, n := range rule.Instances {
			if n == instanceName {
				inRule = true
				break
			}
		}
		if !inRule {
			continue
		}
		switch rule.Kind {
		case "host_affinity":
			allowed := false
			for _, h := range rule.HostIDs {
				if h == targetHostID {
					allowed = true
					break
				}
			}
			if !allowed {
				return false, fmt.Sprintf("placement blocked by host_affinity rule %q: %s may only run on hosts %v", rule.Name, instanceName, rule.HostIDs)
			}
		case "host_anti_affinity":
			for _, h := range rule.HostIDs {
				if h == targetHostID {
					return false, fmt.Sprintf("placement blocked by host_anti_affinity rule %q: %s is forbidden on host %s", rule.Name, instanceName, targetHostID)
				}
			}
		case "vm_anti_affinity":
			for _, peer := range rule.Instances {
				if peer == instanceName {
					continue
				}
				if peerHost, ok := instHost[peer]; ok && peerHost == targetHostID {
					return false, fmt.Sprintf("placement blocked by vm_anti_affinity rule %q: peer %s is already on host %s", rule.Name, peer, targetHostID)
				}
			}
		case "vm_affinity":
			for _, peer := range rule.Instances {
				if peer == instanceName {
					continue
				}
				if peerHost, ok := instHost[peer]; ok && peerHost != targetHostID {
					return false, fmt.Sprintf("placement blocked by vm_affinity rule %q: %s must stay co-located with %s on host %s", rule.Name, instanceName, peer, peerHost)
				}
			}
		}
	}

	// 2. Check project-level placement_restrictions allow-lists (schema: name, project, allowed_host_ids_json)
	rows, err := s.db.QueryContext(ctx, `SELECT name, project, allowed_host_ids_json FROM placement_restrictions`)
	if err != nil {
		return false, fmt.Sprintf("placement check failed: cannot read placement_restrictions: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var rName, rProj, hJSON string
		if rows.Scan(&rName, &rProj, &hJSON) != nil {
			continue
		}
		if rProj != "" && rProj != "*" && rProj != targetProject {
			continue
		}
		var allowedHosts []string
		_ = json.Unmarshal([]byte(hJSON), &allowedHosts)
		if len(allowedHosts) == 0 {
			continue
		}
		allowed := false
		for _, h := range allowedHosts {
			if h == targetHostID {
				allowed = true
				break
			}
		}
		if !allowed {
			return false, fmt.Sprintf("placement blocked by project restriction %q: project %q is only allowed on hosts %v", rName, targetProject, allowedHosts)
		}
	}

	return true, ""
}

// --- 3. True N+1 (N+k) HA Admission Control Simulation & Maintenance Gate ---

type haAdmissionConfig struct {
	ReservedHostFailures int  `json:"reserved_host_failures"`
	CPUReservePct        int  `json:"cpu_reserve_pct"`
	RAMReservePct        int  `json:"ram_reserve_pct"`
	EnforceOnCreate      bool `json:"enforce_on_create"`
	EnforceOnEvacuate    bool `json:"enforce_on_evacuate"`
}

type hostFailureSim struct {
	HostID            string  `json:"host_id"`
	HostName          string  `json:"host_name"`
	RunningWorkloads  int     `json:"running_workloads"`
	RequiredVCPUs     int     `json:"required_vcpus"`
	RequiredRAMGiB    float64 `json:"required_ram_gib"`
	SurvivorFreeVCPUs int     `json:"survivor_free_vcpus"`
	SurvivorFreeRAMGiB float64 `json:"survivor_free_ram_gib"`
	CanEvacuate       bool    `json:"can_evacuate"`
	Reason            string  `json:"reason"`
}

type haAdmissionReport struct {
	Compliant              bool              `json:"compliant"`
	OnlineHosts            int               `json:"online_hosts"`
	SurvivableHostFailures int               `json:"survivable_host_failures"`
	WorstCaseHost          string            `json:"worst_case_host"`
	Config                 haAdmissionConfig `json:"config"`
	Simulations            []hostFailureSim  `json:"simulations"`
}

func (s *Server) loadHAAdmissionConfig(ctx context.Context) haAdmissionConfig {
	cfg := haAdmissionConfig{
		ReservedHostFailures: 1,
		CPUReservePct:        15,
		RAMReservePct:        15,
		EnforceOnCreate:      false,
		EnforceOnEvacuate:    true,
	}
	var enfCreate, enfEvac int
	if err := s.db.QueryRowContext(ctx, `
		SELECT reserved_host_failures, cpu_reserve_pct, ram_reserve_pct, enforce_on_create, enforce_on_evacuate
		FROM ha_admission_config WHERE id = 1
	`).Scan(&cfg.ReservedHostFailures, &cfg.CPUReservePct, &cfg.RAMReservePct, &enfCreate, &enfEvac); err == nil {
		cfg.EnforceOnCreate = enfCreate != 0
		cfg.EnforceOnEvacuate = enfEvac != 0
	}
	return cfg
}

// partitionSnapshotsByCluster splits a multi-host inventory into independent cluster groups
// (plus one group for standalone non-clustered hosts) so the global N+1 report never borrows
// failover capacity across separate clusters.
func partitionSnapshotsByCluster(snaps []collector.HostSnapshot) [][]collector.HostSnapshot {
	visited := make([]bool, len(snaps))
	var groups [][]collector.HostSnapshot
	for i := range snaps {
		if visited[i] {
			continue
		}
		if len(snaps[i].ClusterMembers) > 0 {
			grp := scopeSnapshotsForHost(snaps, snaps[i].Host.ID)
			idSet := map[string]bool{}
			for _, g := range grp {
				idSet[g.Host.ID] = true
			}
			for j := range snaps {
				if idSet[snaps[j].Host.ID] {
					visited[j] = true
				}
			}
			groups = append(groups, grp)
		}
	}
	var standalone []collector.HostSnapshot
	for i := range snaps {
		if !visited[i] {
			standalone = append(standalone, snaps[i])
		}
	}
	if len(standalone) > 0 {
		groups = append(groups, standalone)
	}
	return groups
}

func (s *Server) computeHAAdmissionReport(ctx context.Context, snaps []collector.HostSnapshot) haAdmissionReport {
	groups := partitionSnapshotsByCluster(snaps)
	if len(groups) > 1 {
		cfg := s.loadHAAdmissionConfig(ctx)
		agg := haAdmissionReport{
			Compliant:              true,
			SurvivableHostFailures: 99,
			Config:                 cfg,
			Simulations:            []hostFailureSim{},
		}
		for _, grp := range groups {
			sub := s.computeGroupHAAdmissionReport(ctx, grp)
			agg.OnlineHosts += sub.OnlineHosts
			if sub.SurvivableHostFailures < agg.SurvivableHostFailures {
				agg.SurvivableHostFailures = sub.SurvivableHostFailures
				if sub.WorstCaseHost != "" {
					agg.WorstCaseHost = sub.WorstCaseHost
				}
			}
			if !sub.Compliant {
				agg.Compliant = false
			}
			agg.Simulations = append(agg.Simulations, sub.Simulations...)
		}
		if agg.SurvivableHostFailures == 99 {
			agg.SurvivableHostFailures = 0
		}
		return agg
	}
	return s.computeGroupHAAdmissionReport(ctx, snaps)
}

func (s *Server) computeGroupHAAdmissionReport(ctx context.Context, snaps []collector.HostSnapshot) haAdmissionReport {
	cfg := s.loadHAAdmissionConfig(ctx)

	// Load per-host overcommit ratios
	type oc struct{ cpu, ram float64 }
	ocMap := map[string]oc{}
	if rows, err := s.db.QueryContext(ctx, `SELECT host_id, cpu_ratio, ram_ratio FROM host_overcommit_policies`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var hid string
			var cr, rr float64
			if rows.Scan(&hid, &cr, &rr) == nil {
				ocMap[hid] = oc{cpu: cr, ram: rr}
			}
		}
	}

	type vmNeed struct {
		name    string
		project string
		cpu     int
		ramGiB  float64
	}
	type hostCap struct {
		id, name     string
		runningCount int
		usedVCPU     int
		usedRAMGiB   float64
		effVCPU      int
		effRAMGiB    float64
		freeVCPU     int
		freeRAMGiB   float64
		vms          []vmNeed
	}
	online := []hostCap{}
	for _, sn := range snaps {
		if sn.Host.Status != "online" {
			continue
		}
		ratios := oc{cpu: 1.0, ram: 1.0}
		if r, ok := ocMap[sn.Host.ID]; ok {
			ratios = r
		}
		// Fail-closed: if a host has missing/unknown hardware telemetry, treat its allocatable capacity as 0
		// rather than assuming synthetic CPU/RAM capacity.
		physCPU := 0
		physRAMGiB := 0.0
		if sn.Resources != nil {
			if sn.Resources.CPU.Total > 0 {
				physCPU = int(sn.Resources.CPU.Total)
			}
			if sn.Resources.Memory.Total > 0 {
				physRAMGiB = float64(sn.Resources.Memory.Total) / (1024 * 1024 * 1024)
			}
		}
		effCPU := int(math.Floor(float64(physCPU) * ratios.cpu * (1.0 - float64(cfg.CPUReservePct)/100.0)))
		if effCPU < 0 {
			effCPU = 0
		}
		effRAM := physRAMGiB * ratios.ram * (1.0 - float64(cfg.RAMReservePct)/100.0)

		// Resolve this host's cluster member name (if clustered) so we only count instances located on THIS member.
		localMemberName := ""
		if len(sn.ClusterMembers) > 0 {
			epNorm := strings.TrimRight(strings.TrimSpace(sn.Host.Endpoint), "/")
			for _, cm := range sn.ClusterMembers {
				if strings.EqualFold(strings.TrimRight(strings.TrimSpace(cm.URL), "/"), epNorm) || strings.EqualFold(cm.ServerName, sn.Host.Name) {
					localMemberName = cm.ServerName
					break
				}
			}
		}

		usedCPU, usedRAMMB, running := 0, 0, 0
		var vms []vmNeed
		for _, inst := range sn.Instances {
			if !strings.EqualFold(inst.Status, "Running") {
				continue
			}
			if localMemberName != "" && inst.Location != "" && !strings.EqualFold(inst.Location, localMemberName) {
				continue
			}
			running++
			icpu := 1
			if c, err := strconv.Atoi(strings.TrimSpace(inst.ExpandedConfig["limits.cpu"])); err == nil && c > 0 {
				icpu = c
			}
			imemMB := parseMemMB(inst.ExpandedConfig["limits.memory"])
			usedCPU += icpu
			usedRAMMB += imemMB
			proj := inst.Project
			if proj == "" {
				proj = "default"
			}
			vms = append(vms, vmNeed{name: inst.Name, project: proj, cpu: icpu, ramGiB: float64(imemMB) / 1024.0})
		}
		usedRAMGiB := float64(usedRAMMB) / 1024.0
		freeCPU := effCPU - usedCPU
		if freeCPU < 0 {
			freeCPU = 0
		}
		freeRAM := effRAM - usedRAMGiB
		if freeRAM < 0 {
			freeRAM = 0
		}
		online = append(online, hostCap{
			id: sn.Host.ID, name: sn.Host.Name, runningCount: running,
			usedVCPU: usedCPU, usedRAMGiB: usedRAMGiB,
			effVCPU: effCPU, effRAMGiB: effRAM,
			freeVCPU: freeCPU, freeRAMGiB: freeRAM,
			vms: vms,
		})
	}

	// Per-VM First-Fit Decreasing bin-packing: every displaced VM MUST fit intact on a SINGLE surviving host.
	canPack := func(displaced []vmNeed, survivors []hostCap) (bool, string) {
		if len(displaced) == 0 {
			return true, ""
		}
		if len(survivors) == 0 {
			return false, "no surviving hosts available"
		}
		sorted := make([]vmNeed, len(displaced))
		copy(sorted, displaced)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].ramGiB != sorted[j].ramGiB {
				return sorted[i].ramGiB > sorted[j].ramGiB
			}
			return sorted[i].cpu > sorted[j].cpu
		})
		remCPU := make([]int, len(survivors))
		remRAM := make([]float64, len(survivors))
		for i, s := range survivors {
			remCPU[i] = s.freeVCPU
			remRAM[i] = s.freeRAMGiB
		}
		for _, vm := range sorted {
			placed := false
			for i := range survivors {
				if remCPU[i] >= vm.cpu && remRAM[i]+1e-6 >= vm.ramGiB {
					if allowed, _ := s.checkPlacementAllowed(ctx, snaps, survivors[i].id, vm.name, vm.project); !allowed {
						continue
					}
					remCPU[i] -= vm.cpu
					remRAM[i] -= vm.ramGiB
					placed = true
					break
				}
			}
			if !placed {
				return false, fmt.Sprintf("workload %q (%d vCPU, %.1f GiB RAM) cannot fit intact on any allowed surviving host", vm.name, vm.cpu, vm.ramGiB)
			}
		}
		return true, ""
	}

	// Check whether the cluster survives ALL combinations of k simultaneous host failures.
	survivesK := func(k int) bool {
		if k <= 0 {
			return true
		}
		if k >= len(online) {
			return false
		}
		lostIdx := make([]int, k)
		var checkCombo func(start, depth int) bool
		checkCombo = func(start, depth int) bool {
			if depth == k {
				isLost := make([]bool, len(online))
				for _, idx := range lostIdx {
					isLost[idx] = true
				}
				var displaced []vmNeed
				var survivors []hostCap
				for i, h := range online {
					if isLost[i] {
						displaced = append(displaced, h.vms...)
					} else {
						survivors = append(survivors, h)
					}
				}
				ok, _ := canPack(displaced, survivors)
				return ok
			}
			for i := start; i <= len(online)-(k-depth); i++ {
				lostIdx[depth] = i
				if !checkCombo(i+1, depth+1) {
					return false
				}
			}
			return true
		}
		return checkCombo(0, 0)
	}

	rep := haAdmissionReport{
		OnlineHosts: len(online),
		Config:      cfg,
		Simulations: make([]hostFailureSim, 0, len(online)),
	}
	if len(online) <= 1 {
		rep.Compliant = false
		rep.SurvivableHostFailures = 0
		for _, h := range online {
			rep.Simulations = append(rep.Simulations, hostFailureSim{
				HostID: h.id, HostName: h.name, RunningWorkloads: h.runningCount,
				RequiredVCPUs: h.usedVCPU, RequiredRAMGiB: math.Round(h.usedRAMGiB*10) / 10,
				CanEvacuate: false, Reason: "Only 1 online host — no failover peer available for N+1",
			})
		}
		return rep
	}

	minHeadroom := math.MaxFloat64
	for i, lost := range online {
		survFreeCPU := 0
		survFreeRAM := 0.0
		var survivors []hostCap
		for j, peer := range online {
			if i == j {
				continue
			}
			survFreeCPU += peer.freeVCPU
			survFreeRAM += peer.freeRAMGiB
			survivors = append(survivors, peer)
		}
		ok, packErr := canPack(lost.vms, survivors)
		reason := fmt.Sprintf("Per-VM placement verified: all %d workload(s) (%d vCPU, %.1f GiB RAM) fit intact on surviving hosts",
			lost.runningCount, lost.usedVCPU, lost.usedRAMGiB)
		if !ok {
			reason = fmt.Sprintf("INSUFFICIENT N+1 RESERVE for %s: %s", lost.name, packErr)
		}
		headroom := survFreeRAM - lost.usedRAMGiB
		if headroom < minHeadroom {
			minHeadroom = headroom
			rep.WorstCaseHost = lost.name
		}
		rep.Simulations = append(rep.Simulations, hostFailureSim{
			HostID:             lost.id,
			HostName:           lost.name,
			RunningWorkloads:   lost.runningCount,
			RequiredVCPUs:      lost.usedVCPU,
			RequiredRAMGiB:     math.Round(lost.usedRAMGiB*10) / 10,
			SurvivorFreeVCPUs:  survFreeCPU,
			SurvivorFreeRAMGiB: math.Round(survFreeRAM*10) / 10,
			CanEvacuate:        ok,
			Reason:             reason,
		})
	}

	maxK := 0
	limitK := len(online) - 1
	if limitK > 4 {
		limitK = 4
	}
	for k := 1; k <= limitK; k++ {
		if survivesK(k) {
			maxK = k
		} else {
			break
		}
	}
	rep.SurvivableHostFailures = maxK
	rep.Compliant = maxK >= cfg.ReservedHostFailures
	return rep
}

func (s *Server) handleGetHAAdmissionControl(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.collector.GetAllSnapshots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.computeHAAdmissionReport(r.Context(), snaps))
}

func (s *Server) handleSaveHAAdmissionConfig(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req haAdmissionConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.ReservedHostFailures < 1 || req.ReservedHostFailures > 4 {
		req.ReservedHostFailures = 1
	}
	if req.CPUReservePct < 0 || req.CPUReservePct > 80 {
		req.CPUReservePct = 15
	}
	if req.RAMReservePct < 0 || req.RAMReservePct > 80 {
		req.RAMReservePct = 15
	}
	ec, ee := 0, 0
	if req.EnforceOnCreate {
		ec = 1
	}
	if req.EnforceOnEvacuate {
		ee = 1
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO ha_admission_config (id, reserved_host_failures, cpu_reserve_pct, ram_reserve_pct, enforce_on_create, enforce_on_evacuate, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			reserved_host_failures=excluded.reserved_host_failures,
			cpu_reserve_pct=excluded.cpu_reserve_pct,
			ram_reserve_pct=excluded.ram_reserve_pct,
			enforce_on_create=excluded.enforce_on_create,
			enforce_on_evacuate=excluded.enforce_on_evacuate,
			updated_at=excluded.updated_at
	`, req.ReservedHostFailures, req.CPUReservePct, req.RAMReservePct, ec, ee, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ha.admission.config", "cluster", "global", "success", req)
	writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": req})
}

// scopeSnapshotsForHost isolates HA Admission Control to the target host's own cluster peers
// (never borrowing failover capacity from an unrelated Incus cluster).
func scopeSnapshotsForHost(snaps []collector.HostSnapshot, targetHostID string) []collector.HostSnapshot {
	var anchor *collector.HostSnapshot
	for i := range snaps {
		if snaps[i].Host.ID == targetHostID {
			anchor = &snaps[i]
			break
		}
	}
	if anchor == nil {
		return snaps
	}
	// If the anchor host belongs to an Incus cluster, include ONLY snapshots that are members of the same cluster.
	// Identify cluster peers strictly by normalized member URLs when present so two independent clusters
	// that reuse identical member names (e.g. "node1", "node2") on different endpoints are never merged.
	if len(anchor.ClusterMembers) > 0 {
		memberNames := map[string]bool{}
		memberURLs := map[string]bool{}
		for _, cm := range anchor.ClusterMembers {
			if n := strings.ToLower(strings.TrimSpace(cm.ServerName)); n != "" {
				memberNames[n] = true
			}
			if u := strings.ToLower(strings.TrimRight(strings.TrimSpace(cm.URL), "/")); u != "" {
				memberURLs[u] = true
			}
		}
		var scoped []collector.HostSnapshot
		for _, sn := range snaps {
			if sn.Host.ID == anchor.Host.ID {
				scoped = append(scoped, sn)
				continue
			}
			if len(memberURLs) > 0 {
				if memberURLs[strings.ToLower(strings.TrimRight(strings.TrimSpace(sn.Host.Endpoint), "/"))] {
					scoped = append(scoped, sn)
					continue
				}
				for _, cm := range sn.ClusterMembers {
					if memberURLs[strings.ToLower(strings.TrimRight(strings.TrimSpace(cm.URL), "/"))] {
						scoped = append(scoped, sn)
						break
					}
				}
				continue
			}
			// Fallback only when cluster member records carry no URLs at all.
			if memberNames[strings.ToLower(strings.TrimSpace(sn.Host.Name))] {
				scoped = append(scoped, sn)
				continue
			}
			for _, cm := range sn.ClusterMembers {
				if memberNames[strings.ToLower(strings.TrimSpace(cm.ServerName))] {
					scoped = append(scoped, sn)
					break
				}
			}
		}
		return scoped
	}
	// Standalone host: exclude hosts that belong to an explicit Incus cluster so standalone pools
	// never borrow capacity from separate clusters.
	var scoped []collector.HostSnapshot
	for _, sn := range snaps {
		if len(sn.ClusterMembers) == 0 {
			scoped = append(scoped, sn)
		}
	}
	return scoped
}

func (s *Server) checkAdmissionForEvacuation(ctx context.Context, connHostID, targetMember string) (bool, string) {
	cfg := s.loadHAAdmissionConfig(ctx)
	if !cfg.EnforceOnEvacuate {
		return true, ""
	}
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return true, ""
	}
	scoped := scopeSnapshotsForHost(snaps, connHostID)

	// Resolve the target host snapshot corresponding to targetMember (NOT necessarily connHostID).
	resolvedHostID := ""
	targetMember = strings.TrimSpace(targetMember)
	if targetMember != "" {
		// Look up targetMember's URL from connHostID's cluster member list if available.
		targetURL := ""
		for _, sn := range scoped {
			for _, cm := range sn.ClusterMembers {
				if strings.EqualFold(cm.ServerName, targetMember) {
					targetURL = strings.ToLower(strings.TrimRight(strings.TrimSpace(cm.URL), "/"))
					break
				}
			}
			if targetURL != "" {
				break
			}
		}
		for _, sn := range scoped {
			if sn.Host.ID == targetMember || strings.EqualFold(sn.Host.Name, targetMember) ||
				(targetURL != "" && strings.ToLower(strings.TrimRight(strings.TrimSpace(sn.Host.Endpoint), "/")) == targetURL) {
				resolvedHostID = sn.Host.ID
				break
			}
		}
		// If targetMember is a known cluster member that is NOT separately registered as a HostRecord,
		// verify there are at least 2 online cluster members (otherwise evacuation is impossible).
		if resolvedHostID == "" {
			for _, sn := range scoped {
				if sn.Host.ID == connHostID && len(sn.ClusterMembers) > 0 {
					onlineMembers := 0
					foundMember := false
					for _, cm := range sn.ClusterMembers {
						if strings.EqualFold(cm.ServerName, targetMember) {
							foundMember = true
						}
						if strings.EqualFold(cm.Status, "Online") {
							onlineMembers++
						}
					}
					if foundMember && onlineMembers < 2 {
						return false, fmt.Sprintf("Cannot evacuate cluster member %q: only %d online cluster member(s) available", targetMember, onlineMembers)
					}
					break
				}
			}
			// Fail-closed if targetMember cannot be matched to a registered host snapshot with telemetry
			// when multiple hosts are registered in the cluster.
			if len(scoped) > 1 {
				return false, fmt.Sprintf("Cannot verify N+1 evacuation capacity for cluster member %q: member host telemetry not registered", targetMember)
			}
			resolvedHostID = connHostID
		}
	} else {
		resolvedHostID = connHostID
	}

	rep := s.computeHAAdmissionReport(ctx, scoped)
	for _, sim := range rep.Simulations {
		if sim.HostID == resolvedHostID {
			if !sim.CanEvacuate {
				return false, sim.Reason
			}
			return true, ""
		}
	}
	return false, fmt.Sprintf("Cannot verify N+1 evacuation capacity for %q: host is offline or missing from admission simulation", targetMember)
}

// checkAdmissionForNewWorkload simulates adding (addCPU, addRAMMB) onto targetHostID and checks
// whether the host's cluster still satisfies N+1 HA Admission Control when enforce_on_create is enabled.
func (s *Server) checkAdmissionForNewWorkload(ctx context.Context, targetHostID string, addCPU, addRAMMB int) (bool, string) {
	cfg := s.loadHAAdmissionConfig(ctx)
	if !cfg.EnforceOnCreate {
		return true, ""
	}
	snaps, err := s.collector.GetAllSnapshots(ctx)
	if err != nil {
		return true, ""
	}
	scoped := scopeSnapshotsForHost(snaps, targetHostID)
	if addCPU <= 0 {
		addCPU = 1
	}
	if addRAMMB <= 0 {
		addRAMMB = 1024
	}
	// Inject a synthetic running workload onto targetHostID in the scoped snapshot copy and run the exact N+1 simulation.
	simSnaps := make([]collector.HostSnapshot, len(scoped))
	for i, sn := range scoped {
		simSnaps[i] = sn
		if sn.Host.ID == targetHostID {
			copied := make([]incus.Instance, len(sn.Instances), len(sn.Instances)+1)
			copy(copied, sn.Instances)
			copied = append(copied, incus.Instance{
				Name:     "__admission_probe__",
				Status:   "Running",
				Location: sn.Host.Name,
				ExpandedConfig: map[string]string{
					"limits.cpu":    strconv.Itoa(addCPU),
					"limits.memory": fmt.Sprintf("%dMiB", addRAMMB),
				},
			})
			simSnaps[i].Instances = copied
		}
	}
	rep := s.computeHAAdmissionReport(ctx, simSnaps)
	if !rep.Compliant {
		for _, sim := range rep.Simulations {
			if !sim.CanEvacuate {
				return false, "creation blocked by N+1 HA Admission Control: " + sim.Reason
			}
		}
		return false, "creation blocked by N+1 HA Admission Control: insufficient failover reserve"
	}
	return true, ""
}
