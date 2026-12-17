package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
)

// --- Dual-Stack IPAM Pool Inspector with Cooldown Timers & Bare-Metal Provider Profiles ---

type ipamProviderSpec struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	NICMode        string `json:"nic_mode"` // bridged | macvlan | routed
	RequiresVMAC   bool   `json:"requires_vmac"`
	UsesOnLinkGW   bool   `json:"uses_on_link_gw"`
	DefaultPrefix  string `json:"default_prefix"`
	Notes          string `json:"notes"`
}

var ipamProviders = []ipamProviderSpec{
	{
		ID:            "standard",
		Name:          "Standard Bridged / VLAN / OVN",
		NICMode:       "bridged",
		RequiresVMAC:  false,
		UsesOnLinkGW:  false,
		DefaultPrefix: "CIDR mask",
		Notes:         "Standard L2 bridged or OVN subnet where the gateway sits inside the instance's CIDR.",
	},
	{
		ID:            "ovh_vmac",
		Name:          "OVH / Kimsufi / SoYouStart (Additional / Failover IP + vMAC)",
		NICMode:       "macvlan",
		RequiresVMAC:  true,
		UsesOnLinkGW:  true,
		DefaultPrefix: "/32 (IPv4) or /64 (IPv6)",
		Notes:         "Requires an OVH-generated Virtual MAC bound to each Additional IP and an on-link route to the host's .254 gateway (or ::ff:ff:ff:ff:ff for IPv6).",
	},
	{
		ID:            "hetzner_routed",
		Name:          "Hetzner Root Server (Routed /32 & /64 — No MAC Filter Issues)",
		NICMode:       "routed",
		RequiresVMAC:  false,
		UsesOnLinkGW:  true,
		DefaultPrefix: "/32 (IPv4) or /128 (IPv6)",
		Notes:         "Uses Incus native nictype=routed so traffic leaves via the host's primary MAC. Avoids Hetzner switch MAC-filtering blocks on additional IPs and routed subnets.",
	},
	{
		ID:            "hetzner_vmac",
		Name:          "Hetzner Robot (Bridged Additional IP + Separate MAC)",
		NICMode:       "bridged",
		RequiresVMAC:  true,
		UsesOnLinkGW:  true,
		DefaultPrefix: "/32 (IPv4)",
		Notes:         "For Hetzner Additional IPs with a separate MAC ordered in Hetzner Robot. Configures hwaddr on the Incus NIC and a /32 on-link route via the host gateway.",
	},
	{
		ID:            "scaleway_dedibox",
		Name:          "Scaleway Dedibox / Online.net (Failover IP + vMAC)",
		NICMode:       "macvlan",
		RequiresVMAC:  true,
		UsesOnLinkGW:  true,
		DefaultPrefix: "/32 (IPv4) or /64 (IPv6)",
		Notes:         "Requires a Scaleway-assigned Virtual MAC per failover IP and an on-link /32 default route. For IPv6 blocks, ensure DHCPv6-PD DUID is configured on the host.",
	},
	{
		ID:            "leaseweb_routed",
		Name:          "Leaseweb / Bare-Metal Routed Subnet",
		NICMode:       "routed",
		RequiresVMAC:  false,
		UsesOnLinkGW:  false,
		DefaultPrefix: "/32 or CIDR",
		Notes:         "Routes public IPv4/IPv6 addresses directly to Incus instances via nictype=routed without needing separate L2 bridge MACs.",
	},
}

func getProviderSpec(id string) ipamProviderSpec {
	for _, p := range ipamProviders {
		if p.ID == id {
			return p
		}
	}
	return ipamProviders[0]
}

type ipamPoolView struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	ProviderProfile string    `json:"provider_profile"`
	ProviderName    string    `json:"provider_name"`
	CIDR            string    `json:"cidr"`
	Gateway         string    `json:"gateway"`
	IPVersion       int       `json:"ip_version"`
	HostID          string    `json:"host_id"`
	ParentInterface string    `json:"parent_interface"`
	IncusNetwork    string    `json:"incus_network"`
	CooldownMinutes int       `json:"cooldown_minutes"`
	DNSServers      string    `json:"dns_servers"`
	Notes           string    `json:"notes"`
	TotalIPs        int       `json:"total_ips"`
	FreeIPs         int       `json:"free_ips"`
	AllocatedIPs    int       `json:"allocated_ips"`
	CooldownIPs     int       `json:"cooldown_ips"`
	ReservedIPs     int       `json:"reserved_ips"`
	CreatedAt       time.Time `json:"created_at"`
}

type ipamAllocationView struct {
	ID            string     `json:"id"`
	PoolID        string     `json:"pool_id"`
	IPAddress     string     `json:"ip_address"`
	VMAC          string     `json:"vmac"`
	Status        string     `json:"status"`
	HostID        string     `json:"host_id"`
	Project       string     `json:"project"`
	InstanceName  string     `json:"instance_name"`
	TenantID      int64      `json:"tenant_id"`
	AllocatedAt   *time.Time `json:"allocated_at,omitempty"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	Notes         string     `json:"notes"`
}

func (s *Server) expireIPAMCooldowns(ctx context.Context) {
	_, _ = s.db.ExecContext(ctx, `
		UPDATE ipam_allocations
		SET status = 'free', cooldown_until = NULL
		WHERE status = 'cooldown' AND cooldown_until IS NOT NULL AND cooldown_until <= ?
	`, time.Now().UTC())
}

func (s *Server) handleListIPAMProviders(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"providers": ipamProviders})
}

func (s *Server) handleListIPAMPools(w http.ResponseWriter, r *http.Request) {
	s.expireIPAMCooldowns(r.Context())
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, provider_profile, cidr, gateway, ip_version, host_id, parent_interface, incus_network, cooldown_minutes, dns_servers, notes, created_at
		FROM ipam_pools ORDER BY name ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []ipamPoolView{}
	for rows.Next() {
		var p ipamPoolView
		if rows.Scan(&p.ID, &p.Name, &p.ProviderProfile, &p.CIDR, &p.Gateway, &p.IPVersion, &p.HostID, &p.ParentInterface, &p.IncusNetwork, &p.CooldownMinutes, &p.DNSServers, &p.Notes, &p.CreatedAt) == nil {
			p.ProviderName = getProviderSpec(p.ProviderProfile).Name
			_ = s.db.QueryRowContext(r.Context(), `
				SELECT
					COUNT(*),
					COALESCE(SUM(CASE WHEN status='free' THEN 1 ELSE 0 END), 0),
					COALESCE(SUM(CASE WHEN status='allocated' THEN 1 ELSE 0 END), 0),
					COALESCE(SUM(CASE WHEN status='cooldown' THEN 1 ELSE 0 END), 0),
					COALESCE(SUM(CASE WHEN status='reserved' THEN 1 ELSE 0 END), 0)
				FROM ipam_allocations WHERE pool_id = ?
			`, p.ID).Scan(&p.TotalIPs, &p.FreeIPs, &p.AllocatedIPs, &p.CooldownIPs, &p.ReservedIPs)
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out})
}

func (s *Server) handleCreateIPAMPool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name            string `json:"name"`
		ProviderProfile string `json:"provider_profile"`
		CIDR            string `json:"cidr"`
		Gateway         string `json:"gateway"`
		HostID          string `json:"host_id"`
		ParentInterface string `json:"parent_interface"`
		IncusNetwork    string `json:"incus_network"`
		CooldownMinutes int    `json:"cooldown_minutes"`
		DNSServers      string `json:"dns_servers"`
		Notes           string `json:"notes"`
		AutoPopulate    bool   `json:"auto_populate"`
		MaxPopulate     int    `json:"max_populate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.CIDR = strings.TrimSpace(req.CIDR)
	if req.Name == "" || req.CIDR == "" {
		writeError(w, http.StatusBadRequest, "name and cidr are required")
		return
	}
	prefix, err := netip.ParsePrefix(req.CIDR)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid CIDR: "+err.Error())
		return
	}
	ipVer := 4
	if prefix.Addr().Is6() {
		ipVer = 6
	}
	if req.ProviderProfile == "" {
		req.ProviderProfile = "standard"
	}
	if req.CooldownMinutes < 0 {
		req.CooldownMinutes = 60
	}
	if req.ParentInterface == "" {
		req.ParentInterface = "eth0"
	}
	if req.IncusNetwork == "" {
		req.IncusNetwork = "incusbr0"
	}
	if req.DNSServers == "" {
		if ipVer == 6 {
			req.DNSServers = "2606:4700:4700::1111, 2001:4860:4860::8888"
		} else {
			req.DNSServers = "1.1.1.1, 8.8.8.8"
		}
	}

	id, _ := crypto.RandomHex(8)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO ipam_pools (id, name, provider_profile, cidr, gateway, ip_version, host_id, parent_interface, incus_network, cooldown_minutes, dns_servers, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.ProviderProfile, prefix.String(), strings.TrimSpace(req.Gateway), ipVer, strings.TrimSpace(req.HostID), req.ParentInterface, req.IncusNetwork, req.CooldownMinutes, req.DNSServers, strings.TrimSpace(req.Notes))
	if err != nil {
		writeError(w, http.StatusConflict, "create IPAM pool failed: "+err.Error())
		return
	}

	populated := 0
	if req.AutoPopulate {
		limit := req.MaxPopulate
		if limit <= 0 || limit > 256 {
			limit = 64
		}
		gwAddr, _ := netip.ParseAddr(strings.TrimSpace(req.Gateway))
		masked := prefix.Masked()
		addr := masked.Addr()
		// Skip network address on standard subnets larger than /31 (or /127)
		if (ipVer == 4 && prefix.Bits() < 31) || (ipVer == 6 && prefix.Bits() < 127) {
			addr = addr.Next()
		}
		for populated < limit && masked.Contains(addr) {
			// Skip broadcast address on IPv4 subnets < /31
			if ipVer == 4 && prefix.Bits() < 31 && !masked.Contains(addr.Next()) {
				break
			}
			if addr != gwAddr {
				aid, _ := crypto.RandomHex(8)
				if _, iErr := s.db.ExecContext(r.Context(), `
					INSERT OR IGNORE INTO ipam_allocations (id, pool_id, ip_address, status) VALUES (?, ?, ?, 'free')
				`, aid, id, addr.String()); iErr == nil {
					populated++
				}
			}
			addr = addr.Next()
		}
	}

	s.authSvc.RecordAudit(r.Context(), actor, "ipam.pool.create", "ipam_pool", req.Name, "success", map[string]any{
		"cidr":      prefix.String(),
		"provider":  req.ProviderProfile,
		"populated": populated,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "ip_version": ipVer, "populated_ips": populated})
}

func (s *Server) handleDeleteIPAMPool(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM ipam_pools WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ipam.pool.delete", "ipam_pool", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleListIPAMAllocations(w http.ResponseWriter, r *http.Request) {
	s.expireIPAMCooldowns(r.Context())
	poolID := r.PathValue("id")
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, pool_id, ip_address, vmac, status, host_id, project, instance_name, tenant_id, allocated_at, released_at, cooldown_until, notes
		FROM ipam_allocations WHERE pool_id = ? ORDER BY ip_address ASC
	`, poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []ipamAllocationView{}
	for rows.Next() {
		var a ipamAllocationView
		var allocAt, relAt, cdAt sql.NullTime
		if rows.Scan(&a.ID, &a.PoolID, &a.IPAddress, &a.VMAC, &a.Status, &a.HostID, &a.Project, &a.InstanceName, &a.TenantID, &allocAt, &relAt, &cdAt, &a.Notes) == nil {
			if allocAt.Valid {
				t := allocAt.Time
				a.AllocatedAt = &t
			}
			if relAt.Valid {
				t := relAt.Time
				a.ReleasedAt = &t
			}
			if cdAt.Valid {
				t := cdAt.Time
				a.CooldownUntil = &t
			}
			out = append(out, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"allocations": out})
}

func (s *Server) handleAddIPAMEntry(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	poolID := r.PathValue("id")
	var req struct {
		IPAddress string `json:"ip_address"`
		VMAC      string `json:"vmac"`
		Notes     string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(req.IPAddress))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid IP address: "+err.Error())
		return
	}
	id, _ := crypto.RandomHex(8)
	_, err = s.db.ExecContext(r.Context(), `
		INSERT INTO ipam_allocations (id, pool_id, ip_address, vmac, status, notes)
		VALUES (?, ?, ?, ?, 'free', ?)
		ON CONFLICT(pool_id, ip_address) DO UPDATE SET vmac=excluded.vmac, notes=excluded.notes
	`, id, poolID, ip.String(), strings.TrimSpace(req.VMAC), strings.TrimSpace(req.Notes))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "ipam.ip.add", "ipam_pool", poolID, "success", map[string]any{"ip": ip.String(), "vmac": req.VMAC})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "ip_address": ip.String(), "vmac": strings.TrimSpace(req.VMAC)})
}

func (s *Server) handleAllocateIPAM(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	poolID := r.PathValue("id")
	s.expireIPAMCooldowns(r.Context())

	var pool ipamPoolView
	if err := s.db.QueryRowContext(r.Context(), `
		SELECT id, name, provider_profile, cidr, gateway, ip_version, host_id, parent_interface, incus_network, cooldown_minutes, dns_servers
		FROM ipam_pools WHERE id = ?
	`, poolID).Scan(&pool.ID, &pool.Name, &pool.ProviderProfile, &pool.CIDR, &pool.Gateway, &pool.IPVersion, &pool.HostID, &pool.ParentInterface, &pool.IncusNetwork, &pool.CooldownMinutes, &pool.DNSServers); err != nil {
		writeError(w, http.StatusNotFound, "IPAM pool not found")
		return
	}

	var req struct {
		IPAddress    string `json:"ip_address"` // optional: auto-pick next free if empty
		VMAC         string `json:"vmac"`       // optional override for OVH/Hetzner/Scaleway
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		ApplyToIncus bool   `json:"apply_to_incus"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.HostID == "" {
		req.HostID = pool.HostID
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "instance_name is required")
		return
	}

	var allocID, ipStr, storedVMAC string
	if strings.TrimSpace(req.IPAddress) != "" {
		err := s.db.QueryRowContext(r.Context(), `SELECT id, ip_address, vmac FROM ipam_allocations WHERE pool_id=? AND ip_address=? AND status='free'`,
			poolID, strings.TrimSpace(req.IPAddress)).Scan(&allocID, &ipStr, &storedVMAC)
		if err != nil {
			writeError(w, http.StatusConflict, "requested IP is not free (may be allocated or in cooldown)")
			return
		}
	} else {
		err := s.db.QueryRowContext(r.Context(), `SELECT id, ip_address, vmac FROM ipam_allocations WHERE pool_id=? AND status='free' ORDER BY ip_address ASC LIMIT 1`,
			poolID).Scan(&allocID, &ipStr, &storedVMAC)
		if err != nil {
			writeError(w, http.StatusConflict, "no free IP addresses available in pool (check cooldown timers)")
			return
		}
	}

	vmac := strings.TrimSpace(req.VMAC)
	if vmac == "" {
		vmac = storedVMAC
	}
	prov := getProviderSpec(pool.ProviderProfile)
	if prov.RequiresVMAC && vmac == "" {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("provider profile %q requires a Virtual MAC (vmac) on this IP", prov.Name))
		return
	}

	// Build provider-specific Incus NIC device + Netplan YAML
	nicDev, netplanYAML, cliSnippet := buildProviderNetworkConfig(pool, ipStr, vmac, req.InstanceName)

	applied := false
	if req.ApplyToIncus && req.HostID != "" {
		if conn, _, err := s.collector.GetConnector(r.Context(), req.HostID); err == nil {
			patch := incus.InstanceConfigPatch{
				Devices: map[string]map[string]string{
					"eth0": nicDev,
				},
				Config: map[string]string{
					"cloud-init.network-config": netplanYAML,
				},
			}
			if _, err := conn.UpdateInstanceConfig(r.Context(), req.Project, req.InstanceName, patch); err != nil {
				writeError(w, http.StatusBadGateway, "apply Incus NIC config: "+err.Error())
				return
			}
			applied = true
		}
	}

	now := time.Now().UTC()
	_, err := s.db.ExecContext(r.Context(), `
		UPDATE ipam_allocations
		SET status='allocated', vmac=?, host_id=?, project=?, instance_name=?, allocated_at=?, released_at=NULL, cooldown_until=NULL
		WHERE id=?
	`, vmac, req.HostID, req.Project, req.InstanceName, now, allocID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.authSvc.RecordAudit(r.Context(), actor, "ipam.allocate", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{
		"pool":     pool.Name,
		"provider": pool.ProviderProfile,
		"ip":       ipStr,
		"vmac":     vmac,
		"applied":  applied,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"allocation_id": allocID,
		"ip_address":    ipStr,
		"vmac":          vmac,
		"provider":      prov.Name,
		"applied":       applied,
		"incus_device":  nicDev,
		"netplan_yaml":  netplanYAML,
		"cli_snippet":   cliSnippet,
	})
}

func (s *Server) handleReleaseIPAM(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	allocID := r.PathValue("id")
	var req struct {
		SkipCooldown bool `json:"skip_cooldown"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	var poolID, ipStr string
	var cooldownMin int
	if err := s.db.QueryRowContext(r.Context(), `
		SELECT a.pool_id, a.ip_address, p.cooldown_minutes
		FROM ipam_allocations a JOIN ipam_pools p ON p.id = a.pool_id
		WHERE a.id = ?
	`, allocID).Scan(&poolID, &ipStr, &cooldownMin); err != nil {
		writeError(w, http.StatusNotFound, "IP allocation not found")
		return
	}

	now := time.Now().UTC()
	if req.SkipCooldown || cooldownMin <= 0 {
		_, _ = s.db.ExecContext(r.Context(), `
			UPDATE ipam_allocations
			SET status='free', host_id='', project='default', instance_name='', released_at=?, cooldown_until=NULL
			WHERE id=?
		`, now, allocID)
		s.authSvc.RecordAudit(r.Context(), actor, "ipam.release", "ipam_ip", ipStr, "success", map[string]any{"cooldown": false})
		writeJSON(w, http.StatusOK, map[string]any{"ip_address": ipStr, "status": "free"})
		return
	}

	cdUntil := now.Add(time.Duration(cooldownMin) * time.Minute)
	_, _ = s.db.ExecContext(r.Context(), `
		UPDATE ipam_allocations
		SET status='cooldown', host_id='', project='default', instance_name='', released_at=?, cooldown_until=?
		WHERE id=?
	`, now, cdUntil, allocID)
	s.authSvc.RecordAudit(r.Context(), actor, "ipam.release", "ipam_ip", ipStr, "success", map[string]any{"cooldown_until": cdUntil.Format(time.RFC3339)})
	writeJSON(w, http.StatusOK, map[string]any{"ip_address": ipStr, "status": "cooldown", "cooldown_until": cdUntil})
}

// buildProviderNetworkConfig generates the exact Incus NIC device config and Netplan YAML
// tailored for OVH/Kimsufi/SoYouStart, Hetzner Routed/Robot, Scaleway Dedibox, Leaseweb, or Standard pools.
func buildProviderNetworkConfig(pool ipamPoolView, ipStr, vmac, instanceName string) (map[string]string, string, string) {
	prov := getProviderSpec(pool.ProviderProfile)
	nic := map[string]string{
		"type": "nic",
		"name": "eth0",
	}

	// DNS list formatting
	var dnsLines []string
	for _, d := range strings.Split(pool.DNSServers, ",") {
		if trimmed := strings.TrimSpace(d); trimmed != "" {
			dnsLines = append(dnsLines, "          - "+trimmed)
		}
	}
	if len(dnsLines) == 0 {
		dnsLines = []string{"          - 1.1.1.1", "          - 8.8.8.8"}
	}

	prefixLen := 24
	if p, err := netip.ParsePrefix(pool.CIDR); err == nil {
		prefixLen = p.Bits()
	}
	if prov.UsesOnLinkGW {
		if pool.IPVersion == 6 {
			prefixLen = 128
		} else {
			prefixLen = 32
		}
	}

	defaultDest := "0.0.0.0/0"
	if pool.IPVersion == 6 {
		defaultDest = "::/0"
	}

	switch pool.ProviderProfile {
	case "ovh_vmac", "scaleway_dedibox":
		nic["nictype"] = "macvlan"
		nic["parent"] = pool.ParentInterface
		nic["hwaddr"] = vmac
	case "hetzner_routed", "leaseweb_routed":
		nic["nictype"] = "routed"
		nic["parent"] = pool.ParentInterface
		if pool.IPVersion == 6 {
			nic["ipv6.address"] = ipStr
		} else {
			nic["ipv4.address"] = ipStr
		}
	case "hetzner_vmac":
		nic["nictype"] = "bridged"
		nic["parent"] = pool.IncusNetwork
		nic["hwaddr"] = vmac
	default:
		nic["network"] = pool.IncusNetwork
		if pool.IPVersion == 6 {
			nic["ipv6.address"] = ipStr
		} else {
			nic["ipv4.address"] = ipStr
		}
	}

	gw := strings.TrimSpace(pool.Gateway)
	if gw == "" {
		if pool.ProviderProfile == "hetzner_routed" || pool.ProviderProfile == "leaseweb_routed" {
			if pool.IPVersion == 6 {
				gw = "fe80::1"
			} else {
				gw = "169.254.0.1"
			}
		} else {
			gw = "GATEWAY_IP"
		}
	}

	onLinkLine := ""
	if prov.UsesOnLinkGW || pool.ProviderProfile == "hetzner_routed" {
		onLinkLine = "\n          on-link: true"
	}

	netplan := fmt.Sprintf(`version: 2
ethernets:
  eth0:
    dhcp4: false
    addresses:
      - %s/%d
    routes:
      - to: %s
        via: %s%s
    nameservers:
      addresses:
%s
`, ipStr, prefixLen, defaultDest, gw, onLinkLine, strings.Join(dnsLines, "\n"))

	var cliParts []string
	cliParts = append(cliParts, fmt.Sprintf("incus config device override %s eth0", instanceName))
	for k, v := range nic {
		if k == "type" || k == "name" {
			continue
		}
		cliParts = append(cliParts, fmt.Sprintf("%s=%s", k, v))
	}
	return nic, netplan, strings.Join(cliParts, " ")
}
