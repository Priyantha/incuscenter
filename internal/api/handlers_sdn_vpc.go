package api

import (
	"crypto/rand"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

type ovnPeerConnector interface {
	CreateNetworkPeer(ctx context.Context, network string, peer incus.NetworkPeer) error
	DeleteNetworkPeer(ctx context.Context, network, peerName string) error
}

type ovnNetworkPatchConnector interface {
	PatchNetworkConfig(ctx context.Context, network string, config map[string]string) error
}

func attachACLToOVNNetwork(ctx context.Context, conn incus.Connector, networkName, aclName string) (string, error) {
	patchConn, ok := conn.(ovnNetworkPatchConnector)
	if !ok {
		return "", fmt.Errorf("host connector does not support PATCH /1.0/networks/{name} for security.acls")
	}
	existing := []string{}
	if nets, err := conn.ListNetworks(ctx); err == nil {
		for _, n := range nets {
			if n.Name == networkName {
				for _, part := range strings.Split(n.Config["security.acls"], ",") {
					part = strings.TrimSpace(part)
					if part != "" {
						existing = append(existing, part)
					}
				}
				break
			}
		}
	}
	found := false
	for _, a := range existing {
		if a == aclName {
			found = true
			break
		}
	}
	if !found {
		existing = append(existing, aclName)
	}
	merged := strings.Join(existing, ",")
	if err := patchConn.PatchNetworkConfig(ctx, networkName, map[string]string{"security.acls": merged}); err != nil {
		return "", err
	}
	return merged, nil
}

func detachACLFromOVNNetwork(ctx context.Context, conn incus.Connector, networkName, aclName string) error {
	patchConn, ok := conn.(ovnNetworkPatchConnector)
	if !ok {
		return nil
	}
	kept := []string{}
	changed := false
	if nets, err := conn.ListNetworks(ctx); err == nil {
		for _, n := range nets {
			if n.Name == networkName {
				for _, part := range strings.Split(n.Config["security.acls"], ",") {
					part = strings.TrimSpace(part)
					if part == "" {
						continue
					}
					if part == aclName {
						changed = true
						continue
					}
					kept = append(kept, part)
				}
				break
			}
		}
	}
	if !changed {
		return nil
	}
	return patchConn.PatchNetworkConfig(ctx, networkName, map[string]string{"security.acls": strings.Join(kept, ",")})
}

func v07RandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SDN / NSX-style Tenant VPC, Peering & Microsegmentation ACL models.

type SDNVPC struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	HostID        string `json:"host_id"`
	Project       string `json:"project"`
	TenantID      int64  `json:"tenant_id"`
	OVNNetwork    string `json:"ovn_network"`
	IPv4CIDR      string `json:"ipv4_cidr"`
	IPv6CIDR      string `json:"ipv6_cidr"`
	UplinkNetwork string `json:"uplink_network"`
	SNATEnabled   bool   `json:"snat_enabled"`
	IsolationMode string `json:"isolation_mode"`
	Status        string `json:"status"`
	Description   string `json:"description"`
	ACLCount      int    `json:"acl_count"`
	PeeringCount  int    `json:"peering_count"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type SDNVPCPeering struct {
	ID            string   `json:"id"`
	SourceVPCID   string   `json:"source_vpc_id"`
	SourceVPCName string   `json:"source_vpc_name,omitempty"`
	TargetVPCID   string   `json:"target_vpc_id"`
	TargetVPCName string   `json:"target_vpc_name,omitempty"`
	Direction     string   `json:"direction"`
	AllowedCIDRs  []string `json:"allowed_cidrs"`
	Action        string   `json:"action"`
	Status        string   `json:"status"`
	CreatedAt     string   `json:"created_at"`
}

type SDNACLRule struct {
	ID              string `json:"id"`
	VPCID           string `json:"vpc_id"`
	Name            string `json:"name"`
	Direction       string `json:"direction"`
	Priority        int    `json:"priority"`
	Action          string `json:"action"`
	Protocol        string `json:"protocol"`
	SourceCIDR      string `json:"source_cidr"`
	DestinationCIDR string `json:"destination_cidr"`
	PortRange       string `json:"port_range"`
	Enabled         bool   `json:"enabled"`
	Description     string `json:"description"`
	CreatedAt       string `json:"created_at"`
}

type SDNPathHop struct {
	Stage   string `json:"stage"`
	Target  string `json:"target"`
	Verdict string `json:"verdict"`
	RuleID  string `json:"rule_id,omitempty"`
	Detail  string `json:"detail"`
}

type SDNPathVerifyResult struct {
	EvaluationMode string       `json:"evaluation_mode"`
	Note           string       `json:"note"`
	Allowed        bool         `json:"allowed"`
	Verdict        string       `json:"verdict"`
	Reason         string       `json:"reason"`
	Hops           []SDNPathHop `json:"hops"`
}

const sdnPolicyModelNote = "Evaluated against the IncusCenter VPC peering and ACL policy model (not live OVN dataplane flows)."

func (s *Server) registerSDNVPCRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/sdn/vpcs", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSDNVPCs))
	mux.HandleFunc("POST /api/v1/sdn/vpcs", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSDNVPC))
	mux.HandleFunc("DELETE /api/v1/sdn/vpcs/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteSDNVPC))

	mux.HandleFunc("GET /api/v1/sdn/vpcs/peerings", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSDNVPCPeerings))
	mux.HandleFunc("POST /api/v1/sdn/vpcs/peerings", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSDNVPCPeering))
	mux.HandleFunc("DELETE /api/v1/sdn/vpcs/peerings/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteSDNVPCPeering))

	mux.HandleFunc("GET /api/v1/sdn/vpcs/{id}/acls", s.authSvc.RequireRole(auth.RoleViewer, s.handleListSDNACL))
	mux.HandleFunc("POST /api/v1/sdn/vpcs/{id}/acls", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateSDNACL))
	mux.HandleFunc("POST /api/v1/sdn/vpcs/{id}/acls/sync-ovn", s.authSvc.RequireRole(auth.RoleOperator, s.handleSyncSDNACLToOVN))
	mux.HandleFunc("DELETE /api/v1/sdn/vpcs/{id}/acls/{ruleId}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteSDNACL))

	mux.HandleFunc("POST /api/v1/sdn/vpcs/verify-path", s.authSvc.RequireRole(auth.RoleViewer, s.handleVerifySDNPath))
}

func (s *Server) handleListSDNVPCs(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT v.id, v.name, v.host_id, v.project, v.tenant_id, v.ovn_network,
		       v.ipv4_cidr, v.ipv6_cidr, v.uplink_network, v.snat_enabled,
		       v.isolation_mode, v.status, v.description, v.created_at, v.updated_at,
		       (SELECT COUNT(*) FROM sdn_acl_rules a WHERE a.vpc_id = v.id),
		       (SELECT COUNT(*) FROM sdn_vpc_peerings p WHERE (p.source_vpc_id = v.id OR p.target_vpc_id = v.id) AND p.action = 'allow')
		FROM sdn_vpcs v
		ORDER BY v.name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]SDNVPC, 0)
	for rows.Next() {
		var v SDNVPC
		var snat int
		if err := rows.Scan(
			&v.ID, &v.Name, &v.HostID, &v.Project, &v.TenantID, &v.OVNNetwork,
			&v.IPv4CIDR, &v.IPv6CIDR, &v.UplinkNetwork, &snat,
			&v.IsolationMode, &v.Status, &v.Description, &v.CreatedAt, &v.UpdatedAt,
			&v.ACLCount, &v.PeeringCount,
		); err == nil {
			v.SNATEnabled = snat == 1
			out = append(out, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"vpcs": out})
}

func (s *Server) handleCreateSDNVPC(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		HostID        string `json:"host_id"`
		Project       string `json:"project"`
		TenantID      int64  `json:"tenant_id"`
		OVNNetwork    string `json:"ovn_network"`
		IPv4CIDR      string `json:"ipv4_cidr"`
		IPv6CIDR      string `json:"ipv6_cidr"`
		UplinkNetwork string `json:"uplink_network"`
		SNATEnabled   *bool  `json:"snat_enabled"`
		Description   string `json:"description"`
		ProvisionOVN  bool   `json:"provision_ovn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.HostID = strings.TrimSpace(req.HostID)
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" {
		req.Project = "default"
	}
	if req.Name == "" || req.HostID == "" {
		writeError(w, http.StatusBadRequest, "name and host_id are required")
		return
	}
	req.IPv4CIDR = strings.TrimSpace(req.IPv4CIDR)
	req.IPv6CIDR = strings.TrimSpace(req.IPv6CIDR)
	if req.IPv4CIDR == "" && req.IPv6CIDR == "" {
		writeError(w, http.StatusBadRequest, "at least one of ipv4_cidr or ipv6_cidr is required")
		return
	}

	var v4Pfx, v6Pfx netip.Prefix
	if req.IPv4CIDR != "" {
		p, err := netip.ParsePrefix(req.IPv4CIDR)
		if err != nil || !p.Addr().Is4() {
			writeError(w, http.StatusBadRequest, "invalid ipv4_cidr")
			return
		}
		v4Pfx = p.Masked()
		req.IPv4CIDR = v4Pfx.String()
	}
	if req.IPv6CIDR != "" {
		p, err := netip.ParsePrefix(req.IPv6CIDR)
		if err != nil || !p.Addr().Is6() {
			writeError(w, http.StatusBadRequest, "invalid ipv6_cidr")
			return
		}
		v6Pfx = p.Masked()
		req.IPv6CIDR = v6Pfx.String()
	}

	// Check overlapping CIDRs against existing VPCs on the same host.
	existingRows, err := s.db.Query(`SELECT id, name, ipv4_cidr, ipv6_cidr FROM sdn_vpcs WHERE host_id = ?`, req.HostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer existingRows.Close()
	for existingRows.Next() {
		var eid, ename, ev4, ev6 string
		if existingRows.Scan(&eid, &ename, &ev4, &ev6) == nil {
			if req.IPv4CIDR != "" && ev4 != "" {
				if ep, err := netip.ParsePrefix(ev4); err == nil && ep.Overlaps(v4Pfx) {
					writeError(w, http.StatusConflict, fmt.Sprintf("ipv4_cidr %s overlaps with existing VPC %q (%s)", req.IPv4CIDR, ename, ev4))
					return
				}
			}
			if req.IPv6CIDR != "" && ev6 != "" {
				if ep, err := netip.ParsePrefix(ev6); err == nil && ep.Overlaps(v6Pfx) {
					writeError(w, http.StatusConflict, fmt.Sprintf("ipv6_cidr %s overlaps with existing VPC %q (%s)", req.IPv6CIDR, ename, ev6))
					return
				}
			}
		}
	}

	snat := true
	if req.SNATEnabled != nil {
		snat = *req.SNATEnabled
	}
	if req.OVNNetwork == "" {
		req.OVNNetwork = "ovn-" + sanitizeSlug(req.Name)
	}

	status := "active"
	if req.ProvisionOVN {
		conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "host connector not found: "+err.Error())
			return
		}
		cfg := map[string]string{}
		if req.UplinkNetwork != "" {
			cfg["network"] = req.UplinkNetwork
		}
		if req.IPv4CIDR != "" {
			// Assign first usable gateway address for OVN router.
			gw := v4Pfx.Addr().Next()
			cfg["ipv4.address"] = fmt.Sprintf("%s/%d", gw.String(), v4Pfx.Bits())
			if snat {
				cfg["ipv4.nat"] = "true"
			} else {
				cfg["ipv4.nat"] = "false"
			}
		}
		if req.IPv6CIDR != "" {
			gw6 := v6Pfx.Addr().Next()
			cfg["ipv6.address"] = fmt.Sprintf("%s/%d", gw6.String(), v6Pfx.Bits())
		}
		if err := conn.CreateNetwork(r.Context(), req.OVNNetwork, "ovn", req.Description, cfg); err != nil {
			writeError(w, http.StatusBadGateway, "failed to provision OVN network: "+err.Error())
			return
		}
	}

	id := "vpc-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	snatInt := 0
	if snat {
		snatInt = 1
	}
	_, err = s.db.Exec(`
		INSERT INTO sdn_vpcs
			(id, name, host_id, project, tenant_id, ovn_network, ipv4_cidr, ipv6_cidr,
			 uplink_network, snat_enabled, isolation_mode, status, description, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'strict', ?, ?, ?, ?)
	`, id, req.Name, req.HostID, req.Project, req.TenantID, req.OVNNetwork,
		req.IPv4CIDR, req.IPv6CIDR, req.UplinkNetwork, snatInt, status, req.Description, now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "VPC name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.vpc.create", "sdn_vpc", id, "success", map[string]any{"name": req.Name, "host_id": req.HostID, "ipv4_cidr": req.IPv4CIDR})
	writeJSON(w, http.StatusCreated, SDNVPC{
		ID:            id,
		Name:          req.Name,
		HostID:        req.HostID,
		Project:       req.Project,
		TenantID:      req.TenantID,
		OVNNetwork:    req.OVNNetwork,
		IPv4CIDR:      req.IPv4CIDR,
		IPv6CIDR:      req.IPv6CIDR,
		UplinkNetwork: req.UplinkNetwork,
		SNATEnabled:   snat,
		IsolationMode: "strict",
		Status:        status,
		Description:   req.Description,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
}

func (s *Server) handleDeleteSDNVPC(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, hostID, project, ovnNet string
	if err := s.db.QueryRow(`SELECT name, host_id, project, ovn_network FROM sdn_vpcs WHERE id = ?`, id).Scan(&name, &hostID, &project, &ovnNet); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "VPC not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.URL.Query().Get("delete_ovn") == "true" && ovnNet != "" {
		conn, _, err := s.collector.GetConnector(r.Context(), hostID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "host connector unavailable for OVN network deletion: "+err.Error())
			return
		}
		if err := conn.DeleteNetwork(r.Context(), ovnNet); err != nil {
			writeError(w, http.StatusBadGateway, "failed to delete OVN network "+ovnNet+": "+err.Error())
			return
		}
	}
	if _, err := s.db.Exec(`DELETE FROM sdn_vpcs WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.vpc.delete", "sdn_vpc", id, "success", map[string]any{"name": name, "host_id": hostID, "project": project})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleListSDNVPCPeerings(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT p.id, p.source_vpc_id, COALESCE(s.name, ''), p.target_vpc_id, COALESCE(t.name, ''),
		       p.direction, p.allowed_cidrs, p.action, p.status, p.created_at
		FROM sdn_vpc_peerings p
		LEFT JOIN sdn_vpcs s ON s.id = p.source_vpc_id
		LEFT JOIN sdn_vpcs t ON t.id = p.target_vpc_id
		ORDER BY p.created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]SDNVPCPeering, 0)
	for rows.Next() {
		var p SDNVPCPeering
		var cidrsJSON string
		if rows.Scan(&p.ID, &p.SourceVPCID, &p.SourceVPCName, &p.TargetVPCID, &p.TargetVPCName,
			&p.Direction, &cidrsJSON, &p.Action, &p.Status, &p.CreatedAt) == nil {
			_ = json.Unmarshal([]byte(cidrsJSON), &p.AllowedCIDRs)
			if p.AllowedCIDRs == nil {
				p.AllowedCIDRs = []string{}
			}
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"peerings": out})
}

func (s *Server) handleCreateSDNVPCPeering(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceVPCID  string   `json:"source_vpc_id"`
		TargetVPCID  string   `json:"target_vpc_id"`
		Direction    string   `json:"direction"`
		AllowedCIDRs []string `json:"allowed_cidrs"`
		Action       string   `json:"action"`
		SyncOVN      bool     `json:"sync_ovn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.SourceVPCID == "" || req.TargetVPCID == "" {
		writeError(w, http.StatusBadRequest, "source_vpc_id and target_vpc_id are required")
		return
	}
	if req.SourceVPCID == req.TargetVPCID {
		writeError(w, http.StatusBadRequest, "cannot peer a VPC with itself")
		return
	}
	if req.Direction == "" {
		req.Direction = "bidirectional"
	}
	if req.Direction != "bidirectional" && req.Direction != "egress_only" {
		writeError(w, http.StatusBadRequest, "direction must be bidirectional or egress_only")
		return
	}
	if req.Action == "" {
		req.Action = "allow"
	}
	if req.Action != "allow" && req.Action != "deny" {
		writeError(w, http.StatusBadRequest, "action must be allow or deny")
		return
	}

	var srcName, srcHost, srcProj, srcOVN, srcV4, srcV6 string
	if err := s.db.QueryRow(`SELECT name, host_id, project, ovn_network, ipv4_cidr, ipv6_cidr FROM sdn_vpcs WHERE id = ?`, req.SourceVPCID).Scan(&srcName, &srcHost, &srcProj, &srcOVN, &srcV4, &srcV6); err != nil {
		writeError(w, http.StatusNotFound, "source VPC not found")
		return
	}
	var dstName, dstHost, dstProj, dstOVN, dstV4, dstV6 string
	if err := s.db.QueryRow(`SELECT name, host_id, project, ovn_network, ipv4_cidr, ipv6_cidr FROM sdn_vpcs WHERE id = ?`, req.TargetVPCID).Scan(&dstName, &dstHost, &dstProj, &dstOVN, &dstV4, &dstV6); err != nil {
		writeError(w, http.StatusNotFound, "target VPC not found")
		return
	}

	// Reject peering between VPCs with overlapping IPv4 or IPv6 CIDRs.
	if srcV4 != "" && dstV4 != "" {
		sp, err1 := netip.ParsePrefix(srcV4)
		dp, err2 := netip.ParsePrefix(dstV4)
		if err1 == nil && err2 == nil && sp.Overlaps(dp) {
			writeError(w, http.StatusConflict, fmt.Sprintf("cannot peer VPCs with overlapping IPv4 CIDRs (%s vs %s)", srcV4, dstV4))
			return
		}
	}
	if srcV6 != "" && dstV6 != "" {
		sp, err1 := netip.ParsePrefix(srcV6)
		dp, err2 := netip.ParsePrefix(dstV6)
		if err1 == nil && err2 == nil && sp.Overlaps(dp) {
			writeError(w, http.StatusConflict, fmt.Sprintf("cannot peer VPCs with overlapping IPv6 CIDRs (%s vs %s)", srcV6, dstV6))
			return
		}
	}

	cleanCIDRs := make([]string, 0, len(req.AllowedCIDRs))
	for _, c := range req.AllowedCIDRs {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		p, err := netip.ParsePrefix(c)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid allowed_cidr: "+c)
			return
		}
		cleanCIDRs = append(cleanCIDRs, p.Masked().String())
	}
	cidrsJSON, _ := json.Marshal(cleanCIDRs)

	id := "peer-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	peerStatus := "policy_only"

	if req.SyncOVN {
		if req.Action != "allow" {
			writeError(w, http.StatusBadRequest, "sync_ovn is only supported for allow peerings")
			return
		}
		if srcHost != dstHost || srcOVN == "" || dstOVN == "" {
			writeError(w, http.StatusBadRequest, "sync_ovn requires both VPCs to have OVN networks on the same host")
			return
		}
		conn, _, err := s.collector.GetConnector(r.Context(), srcHost)
		if err != nil {
			writeError(w, http.StatusBadGateway, "host connector unavailable for OVN peering: "+err.Error())
			return
		}
		pConn, ok := conn.(ovnPeerConnector)
		if !ok {
			writeError(w, http.StatusNotImplemented, "host connector does not support OVN network peering")
			return
		}
		fwdName := id + "-fwd"
		if err := pConn.CreateNetworkPeer(r.Context(), srcOVN, incus.NetworkPeer{
			Name:          fwdName,
			Description:   fmt.Sprintf("IncusCenter VPC peering %s -> %s", srcName, dstName),
			TargetProject: dstProj,
			TargetNetwork: dstOVN,
		}); err != nil {
			writeError(w, http.StatusBadGateway, "failed to create OVN network peer: "+err.Error())
			return
		}
		if req.Direction == "bidirectional" {
			revName := id + "-rev"
			if err := pConn.CreateNetworkPeer(r.Context(), dstOVN, incus.NetworkPeer{
				Name:          revName,
				Description:   fmt.Sprintf("IncusCenter VPC peering %s -> %s", dstName, srcName),
				TargetProject: srcProj,
				TargetNetwork: srcOVN,
			}); err != nil {
				_ = pConn.DeleteNetworkPeer(r.Context(), srcOVN, fwdName)
				writeError(w, http.StatusBadGateway, "failed to create reverse OVN network peer (rolled back forward peer): "+err.Error())
				return
			}
		}
		// Enforce allowed_cidrs in OVN via a dedicated scoping NetworkACL attached to srcOVN security.acls.
		if len(cleanCIDRs) > 0 {
			peerACLName := "ic-" + id
			egressRules := make([]map[string]any, 0, len(cleanCIDRs)+1)
			for _, cidr := range cleanCIDRs {
				rule := map[string]any{
					"action":      "allow",
					"state":       "enabled",
					"destination": cidr,
					"description": fmt.Sprintf("peering %s allowed CIDR %s", id, cidr),
				}
				if srcV4 != "" {
					rule["source"] = srcV4
				}
				egressRules = append(egressRules, rule)
			}
			if dstV4 != "" {
				dropRest := map[string]any{
					"action":      "drop",
					"state":       "enabled",
					"destination": dstV4,
					"description": fmt.Sprintf("peering %s deny non-allowed CIDRs in %s", id, dstName),
				}
				if srcV4 != "" {
					dropRest["source"] = srcV4
				}
				egressRules = append(egressRules, dropRest)
			}
			_ = conn.DeleteNetworkACL(r.Context(), peerACLName)
			if err := conn.CreateNetworkACL(r.Context(), incus.NetworkACL{
				Name:        peerACLName,
				Description: fmt.Sprintf("IncusCenter peering CIDR scope for %s -> %s", srcName, dstName),
				Egress:      egressRules,
			}); err != nil {
				_ = pConn.DeleteNetworkPeer(r.Context(), srcOVN, fwdName)
				if req.Direction == "bidirectional" {
					_ = pConn.DeleteNetworkPeer(r.Context(), dstOVN, id+"-rev")
				}
				writeError(w, http.StatusBadGateway, "failed to create peering CIDR scoping ACL in OVN (rolled back peers): "+err.Error())
				return
			}
			if _, err := attachACLToOVNNetwork(r.Context(), conn, srcOVN, peerACLName); err != nil {
				_ = conn.DeleteNetworkACL(r.Context(), peerACLName)
				_ = pConn.DeleteNetworkPeer(r.Context(), srcOVN, fwdName)
				if req.Direction == "bidirectional" {
					_ = pConn.DeleteNetworkPeer(r.Context(), dstOVN, id+"-rev")
				}
				writeError(w, http.StatusBadGateway, "failed to attach peering CIDR ACL to OVN network security.acls (rolled back): "+err.Error())
				return
			}
			// For bidirectional peering, also attach a mirror scoping ACL on dstOVN so reverse-initiated traffic is equally scoped.
			if req.Direction == "bidirectional" && srcV4 != "" {
				revACLName := "ic-" + id + "-rev"
				revEgress := make([]map[string]any, 0, len(cleanCIDRs)+1)
				for _, cidr := range cleanCIDRs {
					revEgress = append(revEgress, map[string]any{
						"action":      "allow",
						"state":       "enabled",
						"source":      cidr,
						"destination": srcV4,
						"description": fmt.Sprintf("peering %s reverse allowed CIDR %s -> %s", id, cidr, srcName),
					})
				}
				revDrop := map[string]any{
					"action":      "drop",
					"state":       "enabled",
					"destination": srcV4,
					"description": fmt.Sprintf("peering %s deny reverse traffic from non-allowed CIDRs", id),
				}
				if dstV4 != "" {
					revDrop["source"] = dstV4
				}
				revEgress = append(revEgress, revDrop)
				_ = conn.DeleteNetworkACL(r.Context(), revACLName)
				if err := conn.CreateNetworkACL(r.Context(), incus.NetworkACL{
					Name:        revACLName,
					Description: fmt.Sprintf("IncusCenter reverse peering CIDR scope for %s -> %s", dstName, srcName),
					Egress:      revEgress,
				}); err != nil {
					_ = detachACLFromOVNNetwork(r.Context(), conn, srcOVN, peerACLName)
					_ = conn.DeleteNetworkACL(r.Context(), peerACLName)
					_ = pConn.DeleteNetworkPeer(r.Context(), srcOVN, fwdName)
					_ = pConn.DeleteNetworkPeer(r.Context(), dstOVN, id+"-rev")
					writeError(w, http.StatusBadGateway, "failed to create reverse peering CIDR ACL (rolled back): "+err.Error())
					return
				}
				if _, err := attachACLToOVNNetwork(r.Context(), conn, dstOVN, revACLName); err != nil {
					_ = conn.DeleteNetworkACL(r.Context(), revACLName)
					_ = detachACLFromOVNNetwork(r.Context(), conn, srcOVN, peerACLName)
					_ = conn.DeleteNetworkACL(r.Context(), peerACLName)
					_ = pConn.DeleteNetworkPeer(r.Context(), srcOVN, fwdName)
					_ = pConn.DeleteNetworkPeer(r.Context(), dstOVN, id+"-rev")
					writeError(w, http.StatusBadGateway, "failed to attach reverse peering CIDR ACL to dstOVN (rolled back): "+err.Error())
					return
				}
			}
		}
		peerStatus = "ovn_synced"
	}

	if _, err := s.db.Exec(`
		INSERT INTO sdn_vpc_peerings (id, source_vpc_id, target_vpc_id, direction, allowed_cidrs, action, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.SourceVPCID, req.TargetVPCID, req.Direction, string(cidrsJSON), req.Action, peerStatus, now); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "peering between these VPCs already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if req.Action == "allow" {
		_, _ = s.db.Exec(`UPDATE sdn_vpcs SET isolation_mode = 'peered', updated_at = ? WHERE id IN (?, ?)`, now, req.SourceVPCID, req.TargetVPCID)
	}

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.vpc.peering.create", "sdn_vpc_peering", id, "success", map[string]any{"source": srcName, "target": dstName, "action": req.Action, "direction": req.Direction, "status": peerStatus})
	writeJSON(w, http.StatusCreated, SDNVPCPeering{
		ID:            id,
		SourceVPCID:   req.SourceVPCID,
		SourceVPCName: srcName,
		TargetVPCID:   req.TargetVPCID,
		TargetVPCName: dstName,
		Direction:     req.Direction,
		AllowedCIDRs:  cleanCIDRs,
		Action:        req.Action,
		Status:        peerStatus,
		CreatedAt:     now,
	})
}

func (s *Server) handleDeleteSDNVPCPeering(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var srcID, dstID, dir, status string
	if err := s.db.QueryRow(`SELECT source_vpc_id, target_vpc_id, direction, status FROM sdn_vpc_peerings WHERE id = ?`, id).Scan(&srcID, &dstID, &dir, &status); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "peering not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.URL.Query().Get("sync_ovn") == "true" || status == "ovn_synced" {
		var srcHost, srcOVN, dstOVN string
		_ = s.db.QueryRow(`SELECT host_id, ovn_network FROM sdn_vpcs WHERE id = ?`, srcID).Scan(&srcHost, &srcOVN)
		_ = s.db.QueryRow(`SELECT ovn_network FROM sdn_vpcs WHERE id = ?`, dstID).Scan(&dstOVN)
		if srcHost != "" && srcOVN != "" {
			conn, _, err := s.collector.GetConnector(r.Context(), srcHost)
			if err != nil {
				writeError(w, http.StatusBadGateway, "host connector unavailable to delete OVN peer: "+err.Error())
				return
			}
			if pConn, ok := conn.(ovnPeerConnector); ok {
				_ = detachACLFromOVNNetwork(r.Context(), conn, srcOVN, "ic-"+id)
				_ = conn.DeleteNetworkACL(r.Context(), "ic-"+id)
				if err := pConn.DeleteNetworkPeer(r.Context(), srcOVN, id+"-fwd"); err != nil {
					writeError(w, http.StatusBadGateway, "failed to delete forward OVN peer: "+err.Error())
					return
				}
				if dir == "bidirectional" && dstOVN != "" {
					_ = detachACLFromOVNNetwork(r.Context(), conn, dstOVN, "ic-"+id+"-rev")
					_ = conn.DeleteNetworkACL(r.Context(), "ic-"+id+"-rev")
					if err := pConn.DeleteNetworkPeer(r.Context(), dstOVN, id+"-rev"); err != nil {
						writeError(w, http.StatusBadGateway, "failed to delete reverse OVN peer: "+err.Error())
						return
					}
				}
			}
		}
	}
	if _, err := s.db.Exec(`DELETE FROM sdn_vpc_peerings WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, vid := range []string{srcID, dstID} {
		var cnt int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM sdn_vpc_peerings WHERE (source_vpc_id = ? OR target_vpc_id = ?) AND action = 'allow'`, vid, vid).Scan(&cnt)
		if cnt == 0 {
			_, _ = s.db.Exec(`UPDATE sdn_vpcs SET isolation_mode = 'strict', updated_at = ? WHERE id = ?`, now, vid)
		}
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.vpc.peering.delete", "sdn_vpc_peering", id, "success", map[string]any{"source_vpc_id": srcID, "target_vpc_id": dstID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleListSDNACL(w http.ResponseWriter, r *http.Request) {
	vpcID := r.PathValue("id")
	rows, err := s.db.Query(`
		SELECT id, vpc_id, name, direction, priority, action, protocol,
		       source_cidr, destination_cidr, port_range, enabled, description, created_at
		FROM sdn_acl_rules
		WHERE vpc_id = ?
		ORDER BY direction ASC, priority ASC, created_at ASC
	`, vpcID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]SDNACLRule, 0)
	for rows.Next() {
		var rule SDNACLRule
		var en int
		if rows.Scan(&rule.ID, &rule.VPCID, &rule.Name, &rule.Direction, &rule.Priority,
			&rule.Action, &rule.Protocol, &rule.SourceCIDR, &rule.DestinationCIDR,
			&rule.PortRange, &en, &rule.Description, &rule.CreatedAt) == nil {
			rule.Enabled = en == 1
			out = append(out, rule)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}

func (s *Server) handleCreateSDNACL(w http.ResponseWriter, r *http.Request) {
	vpcID := r.PathValue("id")
	var exists int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sdn_vpcs WHERE id = ?`, vpcID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "VPC not found")
		return
	}

	var req struct {
		Name            string `json:"name"`
		Direction       string `json:"direction"`
		Priority        int    `json:"priority"`
		Action          string `json:"action"`
		Protocol        string `json:"protocol"`
		SourceCIDR      string `json:"source_cidr"`
		DestinationCIDR string `json:"destination_cidr"`
		PortRange       string `json:"port_range"`
		Enabled         *bool  `json:"enabled"`
		Description     string `json:"description"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if req.Direction == "" {
		req.Direction = "ingress"
	}
	if req.Direction != "ingress" && req.Direction != "egress" {
		writeError(w, http.StatusBadRequest, "direction must be ingress or egress")
		return
	}
	if req.Priority <= 0 {
		req.Priority = 100
	}
	if req.Action == "" {
		req.Action = "allow"
	}
	if req.Action != "allow" && req.Action != "drop" && req.Action != "reject" {
		writeError(w, http.StatusBadRequest, "action must be allow, drop, or reject")
		return
	}
	if req.Protocol == "" {
		req.Protocol = "any"
	}
	if req.Protocol != "any" && req.Protocol != "tcp" && req.Protocol != "udp" && req.Protocol != "icmp" {
		writeError(w, http.StatusBadRequest, "protocol must be any, tcp, udp, or icmp")
		return
	}
	if strings.TrimSpace(req.SourceCIDR) == "" {
		req.SourceCIDR = "0.0.0.0/0"
	}
	if _, err := netip.ParsePrefix(req.SourceCIDR); err != nil {
		writeError(w, http.StatusBadRequest, "invalid source_cidr")
		return
	}
	if strings.TrimSpace(req.DestinationCIDR) == "" {
		req.DestinationCIDR = "0.0.0.0/0"
	}
	if _, err := netip.ParsePrefix(req.DestinationCIDR); err != nil {
		writeError(w, http.StatusBadRequest, "invalid destination_cidr")
		return
	}
	if req.PortRange != "" {
		if _, _, ok := parsePortRange(req.PortRange); !ok {
			writeError(w, http.StatusBadRequest, "invalid port_range (expected e.g. '443' or '8000-8080')")
			return
		}
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	enInt := 0
	if enabled {
		enInt = 1
	}

	id := "acl-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`
		INSERT INTO sdn_acl_rules
			(id, vpc_id, name, direction, priority, action, protocol,
			 source_cidr, destination_cidr, port_range, enabled, description, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, vpcID, req.Name, req.Direction, req.Priority, req.Action, req.Protocol,
		req.SourceCIDR, req.DestinationCIDR, req.PortRange, enInt, req.Description, now); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.acl.create", "sdn_acl_rule", id, "success", map[string]any{"vpc_id": vpcID, "name": req.Name, "action": req.Action})
	writeJSON(w, http.StatusCreated, SDNACLRule{
		ID:              id,
		VPCID:           vpcID,
		Name:            req.Name,
		Direction:       req.Direction,
		Priority:        req.Priority,
		Action:          req.Action,
		Protocol:        req.Protocol,
		SourceCIDR:      req.SourceCIDR,
		DestinationCIDR: req.DestinationCIDR,
		PortRange:       req.PortRange,
		Enabled:         enabled,
		Description:     req.Description,
		CreatedAt:       now,
	})
}

func (s *Server) handleDeleteSDNACL(w http.ResponseWriter, r *http.Request) {
	vpcID := r.PathValue("id")
	ruleID := r.PathValue("ruleId")
	res, err := s.db.Exec(`DELETE FROM sdn_acl_rules WHERE id = ? AND vpc_id = ?`, ruleID, vpcID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeError(w, http.StatusNotFound, "ACL rule not found")
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.acl.delete", "sdn_acl_rule", ruleID, "success", map[string]any{"vpc_id": vpcID})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": ruleID})
}

// handleSyncSDNACLToOVN translates enabled VPC ACL rules into a real Incus NetworkACL
// (ic-<vpcID>), pushes it to the host's Incus daemon, and attaches it to the VPC's OVN
// network via PATCH /1.0/networks/{ovn_network} (config["security.acls"]).
func (s *Server) handleSyncSDNACLToOVN(w http.ResponseWriter, r *http.Request) {
	vpcID := r.PathValue("id")
	var vpcName, hostID, ovnNet string
	if err := s.db.QueryRow(`SELECT name, host_id, ovn_network FROM sdn_vpcs WHERE id = ?`, vpcID).Scan(&vpcName, &hostID, &ovnNet); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "VPC not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if strings.TrimSpace(ovnNet) == "" {
		writeError(w, http.StatusBadRequest, "VPC has no ovn_network configured to attach security.acls")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "host connector unavailable: "+err.Error())
		return
	}

	rows, err := s.db.Query(`
		SELECT name, direction, action, protocol, source_cidr, destination_cidr, port_range, description
		FROM sdn_acl_rules
		WHERE vpc_id = ? AND enabled = 1
		ORDER BY priority ASC, created_at ASC
	`, vpcID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	ingress := make([]map[string]any, 0)
	egress := make([]map[string]any, 0)
	for rows.Next() {
		var rName, dir, action, proto, srcCIDR, dstCIDR, portRange, desc string
		if rows.Scan(&rName, &dir, &action, &proto, &srcCIDR, &dstCIDR, &portRange, &desc) != nil {
			continue
		}
		entry := map[string]any{
			"action":      action,
			"state":       "enabled",
			"description": rName,
		}
		if desc != "" {
			entry["description"] = rName + ": " + desc
		}
		if proto != "" && proto != "any" {
			entry["protocol"] = proto
		}
		if srcCIDR != "" && srcCIDR != "0.0.0.0/0" {
			entry["source"] = srcCIDR
		}
		if dstCIDR != "" && dstCIDR != "0.0.0.0/0" {
			entry["destination"] = dstCIDR
		}
		if portRange != "" {
			entry["destination_port"] = portRange
		}
		if dir == "egress" {
			egress = append(egress, entry)
		} else {
			ingress = append(ingress, entry)
		}
	}

	aclName := "ic-" + vpcID
	// Replace existing ACL definition in Incus.
	_ = detachACLFromOVNNetwork(r.Context(), conn, ovnNet, aclName)
	_ = conn.DeleteNetworkACL(r.Context(), aclName)
	acl := incus.NetworkACL{
		Name:        aclName,
		Description: fmt.Sprintf("IncusCenter microsegmentation ACL for VPC %s", vpcName),
		Ingress:     ingress,
		Egress:      egress,
	}
	if err := conn.CreateNetworkACL(r.Context(), acl); err != nil {
		writeError(w, http.StatusBadGateway, "failed to sync NetworkACL to Incus OVN: "+err.Error())
		return
	}
	mergedACLs, err := attachACLToOVNNetwork(r.Context(), conn, ovnNet, aclName)
	if err != nil {
		_ = conn.DeleteNetworkACL(r.Context(), aclName)
		writeError(w, http.StatusBadGateway, "failed to attach NetworkACL to OVN network security.acls: "+err.Error())
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE sdn_vpcs SET status = 'ovn_synced', updated_at = ? WHERE id = ?`, now, vpcID)

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "sdn.acl.sync_ovn", "sdn_vpc", vpcID, "success", map[string]any{"acl_name": aclName, "network": ovnNet, "security_acls": mergedACLs, "ingress": len(ingress), "egress": len(egress)})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ovn_synced",
		"acl_name":         aclName,
		"attached_network": ovnNet,
		"security_acls":    mergedACLs,
		"ingress_count":    len(ingress),
		"egress_count":     len(egress),
	})
}

// handleVerifySDNPath evaluates cross-VPC peering policies and egress/ingress microsegmentation ACLs
// to determine whether traffic between two endpoints is allowed or blocked (SD02, SD08, F6, F7, H7).
func (s *Server) handleVerifySDNPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceVPCID      string `json:"source_vpc_id"`
		DestinationVPCID string `json:"destination_vpc_id"`
		SourceIP         string `json:"source_ip"`
		DestinationIP    string `json:"destination_ip"`
		Protocol         string `json:"protocol"`
		Port             int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.SourceVPCID == "" || req.DestinationVPCID == "" {
		writeError(w, http.StatusBadRequest, "source_vpc_id and destination_vpc_id are required")
		return
	}
	srcAddr, err := netip.ParseAddr(strings.TrimSpace(req.SourceIP))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid source_ip")
		return
	}
	dstAddr, err := netip.ParseAddr(strings.TrimSpace(req.DestinationIP))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid destination_ip")
		return
	}
	proto := strings.ToLower(strings.TrimSpace(req.Protocol))
	if proto == "" {
		proto = "tcp"
	}

	var srcVPCName, dstVPCName string
	if err := s.db.QueryRow(`SELECT name FROM sdn_vpcs WHERE id = ?`, req.SourceVPCID).Scan(&srcVPCName); err != nil {
		writeError(w, http.StatusNotFound, "source VPC not found")
		return
	}
	if err := s.db.QueryRow(`SELECT name FROM sdn_vpcs WHERE id = ?`, req.DestinationVPCID).Scan(&dstVPCName); err != nil {
		writeError(w, http.StatusNotFound, "destination VPC not found")
		return
	}

	hops := make([]SDNPathHop, 0, 3)

	// Stage 1: Cross-VPC peering / tenant isolation check.
	if req.SourceVPCID != req.DestinationVPCID {
		var peerID, peerDir, peerCIDRsJSON, peerAction string
		err := s.db.QueryRow(`
			SELECT id, direction, allowed_cidrs, action FROM sdn_vpc_peerings
			WHERE (source_vpc_id = ? AND target_vpc_id = ?)
			   OR (source_vpc_id = ? AND target_vpc_id = ? AND direction = 'bidirectional')
			LIMIT 1
		`, req.SourceVPCID, req.DestinationVPCID, req.DestinationVPCID, req.SourceVPCID).Scan(&peerID, &peerDir, &peerCIDRsJSON, &peerAction)
		if err == sql.ErrNoRows {
			hops = append(hops, SDNPathHop{
				Stage:   "vpc_peering",
				Target:  srcVPCName + " -> " + dstVPCName,
				Verdict: "drop",
				Detail:  "no explicit peering policy between tenant VPCs (default-deny isolation)",
			})
			writeJSON(w, http.StatusOK, SDNPathVerifyResult{
				EvaluationMode: "policy_model",
				Note:           sdnPolicyModelNote,
				Allowed:        false,
				Verdict:        "drop",
				Reason:         "blocked by tenant VPC isolation: no active peering between " + srcVPCName + " and " + dstVPCName,
				Hops:           hops,
			})
			return
		}
		if peerAction != "allow" {
			hops = append(hops, SDNPathHop{
				Stage:   "vpc_peering",
				Target:  srcVPCName + " -> " + dstVPCName,
				Verdict: "drop",
				RuleID:  peerID,
				Detail:  "explicit deny peering policy",
			})
			writeJSON(w, http.StatusOK, SDNPathVerifyResult{
				EvaluationMode: "policy_model",
				Note:           sdnPolicyModelNote,
				Allowed:        false,
				Verdict:        "drop",
				Reason:         "blocked by explicit deny peering policy " + peerID,
				Hops:           hops,
			})
			return
		}
		var allowedCIDRs []string
		_ = json.Unmarshal([]byte(peerCIDRsJSON), &allowedCIDRs)
		if len(allowedCIDRs) > 0 {
			matchedCIDR := false
			for _, c := range allowedCIDRs {
				if p, err := netip.ParsePrefix(c); err == nil && p.Contains(dstAddr) {
					matchedCIDR = true
					break
				}
			}
			if !matchedCIDR {
				hops = append(hops, SDNPathHop{
					Stage:   "vpc_peering",
					Target:  srcVPCName + " -> " + dstVPCName,
					Verdict: "drop",
					RuleID:  peerID,
					Detail:  "destination IP " + dstAddr.String() + " not in peering allowed_cidrs",
				})
				writeJSON(w, http.StatusOK, SDNPathVerifyResult{
					EvaluationMode: "policy_model",
					Note:           sdnPolicyModelNote,
					Allowed:        false,
					Verdict:        "drop",
					Reason:         "destination IP outside peered allowed_cidrs",
					Hops:           hops,
				})
				return
			}
		}
		hops = append(hops, SDNPathHop{
			Stage:   "vpc_peering",
			Target:  srcVPCName + " -> " + dstVPCName,
			Verdict: "allow",
			RuleID:  peerID,
			Detail:  "matched active " + peerDir + " VPC peering",
		})
	} else {
		hops = append(hops, SDNPathHop{
			Stage:   "vpc_peering",
			Target:  srcVPCName,
			Verdict: "allow",
			Detail:  "intra-VPC traffic",
		})
	}

	// Stage 2: Source VPC Egress ACL evaluation.
	if blocked, hop := s.evaluateVPCACL(req.SourceVPCID, srcVPCName, "egress", srcAddr, dstAddr, proto, req.Port); blocked {
		hops = append(hops, hop)
		writeJSON(w, http.StatusOK, SDNPathVerifyResult{
			EvaluationMode: "policy_model",
			Note:           sdnPolicyModelNote,
			Allowed:        false,
			Verdict:        hop.Verdict,
			Reason:         "blocked at source VPC egress ACL: " + hop.Detail,
			Hops:           hops,
		})
		return
	} else {
		hops = append(hops, hop)
	}

	// Stage 3: Destination VPC Ingress ACL evaluation.
	if blocked, hop := s.evaluateVPCACL(req.DestinationVPCID, dstVPCName, "ingress", srcAddr, dstAddr, proto, req.Port); blocked {
		hops = append(hops, hop)
		writeJSON(w, http.StatusOK, SDNPathVerifyResult{
			EvaluationMode: "policy_model",
			Note:           sdnPolicyModelNote,
			Allowed:        false,
			Verdict:        hop.Verdict,
			Reason:         "blocked at destination VPC ingress ACL: " + hop.Detail,
			Hops:           hops,
		})
		return
	} else {
		hops = append(hops, hop)
	}

	writeJSON(w, http.StatusOK, SDNPathVerifyResult{
		EvaluationMode: "policy_model",
		Note:           sdnPolicyModelNote,
		Allowed:        true,
		Verdict:        "allow",
		Reason:         "traffic permitted across VPC peering and egress/ingress microsegmentation ACLs",
		Hops:           hops,
	})
}

func (s *Server) evaluateVPCACL(vpcID, vpcName, direction string, src, dst netip.Addr, proto string, port int) (bool, SDNPathHop) {
	rows, err := s.db.Query(`
		SELECT id, name, priority, action, protocol, source_cidr, destination_cidr, port_range
		FROM sdn_acl_rules
		WHERE vpc_id = ? AND direction = ? AND enabled = 1
		ORDER BY priority ASC, created_at ASC
	`, vpcID, direction)
	if err != nil {
		// Fail-closed: never allow traffic when ACL evaluation fails.
		return true, SDNPathHop{Stage: direction + "_acl", Target: vpcName, Verdict: "drop", Detail: "fail-closed: ACL policy lookup error: " + err.Error()}
	}
	defer rows.Close()

	for rows.Next() {
		var id, name, action, ruleProto, srcCIDR, dstCIDR, portRange string
		var prio int
		if rows.Scan(&id, &name, &prio, &action, &ruleProto, &srcCIDR, &dstCIDR, &portRange) != nil {
			continue
		}
		if ruleProto != "any" && ruleProto != proto {
			continue
		}
		sp, err1 := netip.ParsePrefix(srcCIDR)
		dp, err2 := netip.ParsePrefix(dstCIDR)
		if err1 != nil || err2 != nil || !sp.Contains(src) || !dp.Contains(dst) {
			continue
		}
		if portRange != "" {
			lo, hi, ok := parsePortRange(portRange)
			if !ok || port < lo || port > hi {
				continue
			}
		}
		hop := SDNPathHop{
			Stage:   direction + "_acl",
			Target:  vpcName,
			Verdict: action,
			RuleID:  id,
			Detail:  fmt.Sprintf("matched rule %q (priority %d, %s)", name, prio, action),
		}
		return action != "allow", hop
	}

	return false, SDNPathHop{
		Stage:   direction + "_acl",
		Target:  vpcName,
		Verdict: "allow",
		Detail:  "no explicit deny rule matched (default allow)",
	}
}

func parsePortRange(s string) (int, int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 65535, true
	}
	if strings.Contains(s, "-") {
		parts := strings.SplitN(s, "-", 2)
		lo, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
			return 0, 0, false
		}
		return lo, hi, true
	}
	p, err := strconv.Atoi(s)
	if err != nil || p < 1 || p > 65535 {
		return 0, 0, false
	}
	return p, p, true
}

func sanitizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '_' || r == ' ' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 11 {
		out = out[:11]
	}
	if out == "" {
		return "vpc"
	}
	return out
}
