package api

import (
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// --- Host Drift & Compliance Check (LC04, HO06) ---

func (s *Server) handleHostComplianceDrift(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.collector.GetAllSnapshots(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Determine majority baseline Incus version & kernel version across online hosts
	incusCounts := map[string]int{}
	for _, sn := range snaps {
		if sn.Host.Status == "online" && sn.Host.IncusVersion != "" {
			incusCounts[sn.Host.IncusVersion]++
		}
	}
	baselineIncus := ""
	bestCnt := 0
	for ver, cnt := range incusCounts {
		if cnt > bestCnt {
			bestCnt = cnt
			baselineIncus = ver
		}
	}

	type driftFinding struct {
		Severity string `json:"severity"` // "ok", "warn", "error"
		Code     string `json:"code"`
		Message  string `json:"message"`
	}
	type hostDrift struct {
		HostID        string         `json:"host_id"`
		HostName      string         `json:"host_name"`
		IncusVersion  string         `json:"incus_version"`
		KernelVersion string         `json:"kernel_version"`
		OSName        string         `json:"os_name"`
		Compliant     bool           `json:"compliant"`
		Findings      []driftFinding `json:"findings"`
	}

	out := make([]hostDrift, 0, len(snaps))
	for _, sn := range snaps {
		hd := hostDrift{
			HostID:       sn.Host.ID,
			HostName:     sn.Host.Name,
			IncusVersion: sn.Host.IncusVersion,
			Compliant:    true,
			Findings:     []driftFinding{},
		}
		if sn.ServerInfo != nil {
			hd.KernelVersion = sn.ServerInfo.Environment.KernelVersion
			hd.OSName = sn.ServerInfo.Environment.OSName
		}
		if sn.Host.Status != "online" {
			hd.Compliant = false
			hd.Findings = append(hd.Findings, driftFinding{Severity: "error", Code: "LC04", Message: "Host unreachable — compliance cannot be verified."})
		} else {
			if baselineIncus != "" && sn.Host.IncusVersion != baselineIncus {
				hd.Compliant = false
				hd.Findings = append(hd.Findings, driftFinding{
					Severity: "warn",
					Code:     "LC04",
					Message:  "Incus version drift: running " + sn.Host.IncusVersion + " vs fleet baseline " + baselineIncus + ".",
				})
			} else {
				hd.Findings = append(hd.Findings, driftFinding{Severity: "ok", Code: "LC04", Message: "Incus version matches fleet baseline (" + sn.Host.IncusVersion + ")."})
			}
			// Check storage headroom
			for _, p := range sn.StoragePools {
				if p.SpaceTotal != nil && p.SpaceUsed != nil && *p.SpaceTotal > 0 {
					pct := float64(*p.SpaceUsed) / float64(*p.SpaceTotal) * 100
					if pct >= 85 {
						hd.Compliant = false
						hd.Findings = append(hd.Findings, driftFinding{
							Severity: "warn",
							Code:     "ST01",
							Message:  "Storage pool " + p.Name + " is above 85% utilization.",
						})
					}
				}
			}
			// Check clock/freshness drift (HO06)
			if sn.CollectedAt != nil && time.Since(*sn.CollectedAt) > 2*time.Minute {
				hd.Compliant = false
				hd.Findings = append(hd.Findings, driftFinding{Severity: "warn", Code: "HO06", Message: "Telemetry poll is stale (>2m old)."})
			}
		}
		out = append(out, hd)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"baseline_incus_version": baselineIncus,
		"hosts":                  out,
	})
}

// --- Self-Service Catalog Blueprints (CA02) ---

func (s *Server) handleSelfServiceCatalog(w http.ResponseWriter, r *http.Request) {
	catalog := []map[string]any{
		{
			"id":          "bp-debian12-lxc",
			"name":        "Debian 12 App Server (LXC)",
			"category":    "Linux Container",
			"kind":        "container",
			"source_type": "remote",
			"alias":       "debian/12/cloud",
			"cpu":         "2",
			"memory":      "2GiB",
			"disk":        "20GiB",
			"description": "Hardened Debian 12 Bookworm cloud system container with cloud-init.",
		},
		{
			"id":          "bp-ubuntu24-vm",
			"name":        "Ubuntu 24.04 LTS Server (KVM VM)",
			"category":    "Virtual Machine",
			"kind":        "virtual-machine",
			"source_type": "remote",
			"alias":       "ubuntu/24.04/cloud",
			"cpu":         "4",
			"memory":      "4GiB",
			"disk":        "40GiB",
			"description": "KVM Virtual Machine with UEFI Secure Boot and Live vMotion enabled.",
		},
		{
			"id":          "bp-postgres16-oci",
			"name":        "PostgreSQL 16 (OCI)",
			"category":    "Database (OCI)",
			"kind":        "oci",
			"registry":    "docker.io",
			"repository":  "library/postgres",
			"tag":         "16-alpine",
			"cpu":         "2",
			"memory":      "2GiB",
			"description": "Official PostgreSQL 16 Alpine OCI container with persistent data volume.",
		},
		{
			"id":          "bp-redis7-oci",
			"name":        "Redis 7 Cache (OCI)",
			"category":    "Cache (OCI)",
			"kind":        "oci",
			"registry":    "docker.io",
			"repository":  "library/redis",
			"tag":         "7-alpine",
			"cpu":         "1",
			"memory":      "1GiB",
			"description": "Lightweight Redis 7 Alpine OCI container.",
		},
	}
	writeJSON(w, http.StatusOK, map[string]any{"blueprints": catalog})
}

// --- Built-in REST API Explorer Catalog (AU02) ---

func (s *Server) handleAPIExplorerSpec(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFromContext(r.Context())
	endpoints := []map[string]string{
		{"method": "GET", "path": "/api/v1/health", "role": "public", "summary": "Server health check"},
		{"method": "GET", "path": "/api/v1/inventory", "role": "viewer", "summary": "Full multi-host inventory snapshot"},
		{"method": "GET", "path": "/api/v1/hosts", "role": "viewer", "summary": "List managed Incus hosts"},
		{"method": "GET", "path": "/api/v1/tasks?limit=20", "role": "viewer", "summary": "Recent & historical durable portal tasks"},
		{"method": "GET", "path": "/api/v1/alerts/rules", "role": "viewer", "summary": "Alert rule definitions"},
		{"method": "GET", "path": "/api/v1/alerts/events", "role": "viewer", "summary": "Firing & historical alert events"},
		{"method": "GET", "path": "/api/v1/tags/categories", "role": "viewer", "summary": "Tag categories & tags (OR02)"},
		{"method": "GET", "path": "/api/v1/replication/jobs", "role": "viewer", "summary": "Scheduled cross-host replication jobs"},
		{"method": "GET", "path": "/api/v1/oci/groups", "role": "viewer", "summary": "OCI multi-replica app groups (SC01)"},
		{"method": "GET", "path": "/api/v1/ops/placement-scores", "role": "viewer", "summary": "DRS host placement scores (DR08)"},
		{"method": "GET", "path": "/api/v1/ops/capacity-report", "role": "viewer", "summary": "7-day capacity & disk growth report (AL08)"},
		{"method": "GET", "path": "/api/v1/ops/compliance-drift", "role": "viewer", "summary": "Fleet Incus/kernel/storage drift check (LC04)"},
		{"method": "GET", "path": "/api/v1/ops/appliance-health", "role": "viewer", "summary": "IncusCenter runtime & SQLite health (VC01)"},
		{"method": "GET", "path": "/api/v1/catalog/blueprints", "role": "viewer", "summary": "Self-service blueprint catalog (CA02)"},
		{"method": "GET", "path": "/api/v1/integrations", "role": "viewer", "summary": "Enterprise integrations (Redfish, K8s, TrueNAS, LINSTOR, Ceph)"},
		{"method": "GET", "path": "/api/v1/auth/effective-permissions", "role": "viewer", "summary": "Current user RBAC matrix (ID08)"},
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current_role": strings.ToUpper(string(u.Role)),
		"endpoints":    endpoints,
	})
}
