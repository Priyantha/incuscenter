package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// Managed Kubernetes (k3s) Cluster Lifecycle on Incus VMs (KU01-KU04, KU09, J2, J3).

var (
	reK8sClusterName  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	reK8sVersion      = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(\+[a-zA-Z0-9._-]+)?$`)
	reTalosDisk       = regexp.MustCompile(`^/dev/[a-zA-Z0-9/_-]+$`)
	k8sIPPollAttempts = 25
	k8sIPPollInterval = 2 * time.Second
)

type K8sManagedNode struct {
	ID            string `json:"id"`
	ClusterID     string `json:"cluster_id"`
	InstanceName  string `json:"instance_name"`
	Role          string `json:"role"`
	NodePool      string `json:"node_pool"`
	ClusterMember string `json:"cluster_member"`
	K8sVersion    string `json:"k8s_version"`
	IPAddress     string `json:"ip_address"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

type K8sManagedCluster struct {
	ID                string           `json:"id"`
	Name              string           `json:"name"`
	HostID            string           `json:"host_id"`
	Project           string           `json:"project"`
	TenantID          int64            `json:"tenant_id"`
	Distro            string           `json:"distro"`
	K8sVersion        string           `json:"k8s_version"`
	ControlPlaneCount int              `json:"control_plane_count"`
	WorkerCount       int              `json:"worker_count"`
	VMCPU             int              `json:"vm_cpu"`
	VMMemoryMB        int              `json:"vm_memory_mb"`
	VMDiskGB          int              `json:"vm_disk_gb"`
	NetworkName       string           `json:"network_name"`
	StoragePool       string           `json:"storage_pool"`
	ClusterGroup      string           `json:"cluster_group"`
	APIEndpoint       string           `json:"api_endpoint"`
	Status            string           `json:"status"`
	StatusMessage     string           `json:"status_message"`
	Nodes             []K8sManagedNode `json:"nodes"`
	CreatedAt         string           `json:"created_at"`
	UpdatedAt         string           `json:"updated_at"`
}

func (s *Server) registerK8sLifecycleRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/k8s/clusters", s.authSvc.RequireRole(auth.RoleViewer, s.handleListK8sClusters))
	mux.HandleFunc("POST /api/v1/k8s/clusters", s.authSvc.RequireRole(auth.RoleOperator, s.handleCreateK8sCluster))
	mux.HandleFunc("POST /api/v1/k8s/clusters/{id}/scale", s.authSvc.RequireRole(auth.RoleOperator, s.handleScaleK8sCluster))
	mux.HandleFunc("POST /api/v1/k8s/clusters/{id}/upgrade", s.authSvc.RequireRole(auth.RoleOperator, s.handleUpgradeK8sCluster))
	mux.HandleFunc("GET /api/v1/k8s/clusters/{id}/kubeconfig", s.authSvc.RequireRole(auth.RoleOperator, s.handleGetK8sKubeconfig))
	mux.HandleFunc("GET /api/v1/k8s/clusters/{id}/talosconfig", s.authSvc.RequireRole(auth.RoleOperator, s.handleGetK8sTalosconfig))
	mux.HandleFunc("DELETE /api/v1/k8s/clusters/{id}", s.authSvc.RequireRole(auth.RoleOperator, s.handleDeleteK8sCluster))
	s.registerK8sAddonRoutes(mux)
}

func (s *Server) handleListK8sClusters(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`
		SELECT id, name, host_id, project, tenant_id, distro, k8s_version,
		       control_plane_count, worker_count, vm_cpu, vm_memory_mb, vm_disk_gb,
		       network_name, storage_pool, cluster_group, api_endpoint,
		       status, status_message, created_at, updated_at
		FROM k8s_managed_clusters
		ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	clusters := make([]K8sManagedCluster, 0)
	for rows.Next() {
		var c K8sManagedCluster
		if rows.Scan(
			&c.ID, &c.Name, &c.HostID, &c.Project, &c.TenantID, &c.Distro, &c.K8sVersion,
			&c.ControlPlaneCount, &c.WorkerCount, &c.VMCPU, &c.VMMemoryMB, &c.VMDiskGB,
			&c.NetworkName, &c.StoragePool, &c.ClusterGroup, &c.APIEndpoint,
			&c.Status, &c.StatusMessage, &c.CreatedAt, &c.UpdatedAt,
		) == nil {
			c.Nodes = s.loadK8sNodes(c.ID)
			clusters = append(clusters, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": clusters})
}

func (s *Server) loadK8sNodes(clusterID string) []K8sManagedNode {
	out := make([]K8sManagedNode, 0)
	rows, err := s.db.Query(`
		SELECT id, cluster_id, instance_name, role, node_pool, cluster_member,
		       k8s_version, ip_address, status, created_at, updated_at
		FROM k8s_managed_nodes
		WHERE cluster_id = ? AND status != 'deleted'
		ORDER BY role ASC, instance_name ASC
	`, clusterID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var n K8sManagedNode
		if rows.Scan(&n.ID, &n.ClusterID, &n.InstanceName, &n.Role, &n.NodePool, &n.ClusterMember,
			&n.K8sVersion, &n.IPAddress, &n.Status, &n.CreatedAt, &n.UpdatedAt) == nil {
			out = append(out, n)
		}
	}
	return out
}

func (s *Server) handleCreateK8sCluster(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string `json:"name"`
		HostID            string `json:"host_id"`
		Project           string `json:"project"`
		TenantID          int64  `json:"tenant_id"`
		Distro            string `json:"distro"`
		K8sVersion        string `json:"k8s_version"`
		ControlPlaneCount int    `json:"control_plane_count"`
		WorkerCount       int    `json:"worker_count"`
		VMCPU             int    `json:"vm_cpu"`
		VMMemoryMB        int    `json:"vm_memory_mb"`
		VMDiskGB          int    `json:"vm_disk_gb"`
		NetworkName       string `json:"network_name"`
		StoragePool       string `json:"storage_pool"`
		ClusterGroup         string `json:"cluster_group"`
		ImageFingerprint     string `json:"image_fingerprint,omitempty"`
		ImageAlias           string `json:"image_alias,omitempty"`
		ControlPlaneEndpoint string `json:"control_plane_endpoint,omitempty"`
		InstallDisk          string `json:"install_disk,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(strings.ToLower(req.Name))
	req.HostID = strings.TrimSpace(req.HostID)
	req.Project = strings.TrimSpace(req.Project)
	if req.Project == "" {
		req.Project = "default"
	}
	if !reK8sClusterName.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "cluster name must match ^[a-z][a-z0-9-]{1,30}$")
		return
	}
	if req.HostID == "" {
		writeError(w, http.StatusBadRequest, "host_id is required")
		return
	}
	if req.Distro == "" {
		req.Distro = "k3s"
	}
	if req.Distro != "k3s" && req.Distro != "talos" {
		writeError(w, http.StatusBadRequest, "distro must be 'k3s' or 'talos'")
		return
	}
	req.ImageFingerprint = strings.TrimSpace(req.ImageFingerprint)
	req.ImageAlias = strings.TrimSpace(req.ImageAlias)
	req.ControlPlaneEndpoint = strings.TrimSpace(req.ControlPlaneEndpoint)
	req.InstallDisk = strings.TrimSpace(req.InstallDisk)
	var talosEndpoint string
	if req.Distro == "talos" {
		if req.ImageFingerprint == "" && req.ImageAlias == "" {
			writeError(w, http.StatusBadRequest, "distro 'talos' requires an explicit Talos nocloud VM image_fingerprint or image_alias on the Incus host (metal images ignore cloud-init.user-data; Ubuntu fallback is forbidden)")
			return
		}
		ep, epErr := normalizeTalosControlPlaneEndpoint(req.ControlPlaneEndpoint)
		if epErr != nil {
			writeError(w, http.StatusBadRequest, "distro 'talos' requires a fixed non-loopback control_plane_endpoint (IP or DNS name): "+epErr.Error())
			return
		}
		talosEndpoint = ep
		if req.ControlPlaneCount > 1 {
			writeError(w, http.StatusBadRequest, "distro 'talos' currently supports control_plane_count=1 only until multi-control-plane VIP orchestration is implemented")
			return
		}
		if req.InstallDisk == "" {
			req.InstallDisk = "/dev/sda"
		}
		if !reTalosDisk.MatchString(req.InstallDisk) {
			writeError(w, http.StatusBadRequest, "invalid install_disk path (e.g. /dev/vda or /dev/sda)")
			return
		}
	}
	if req.K8sVersion == "" {
		if req.Distro == "talos" {
			req.K8sVersion = "v1.31.4"
		} else {
			req.K8sVersion = "v1.31.4+k3s1"
		}
	}
	if !reK8sVersion.MatchString(req.K8sVersion) {
		writeError(w, http.StatusBadRequest, "invalid k8s_version format (e.g. v1.31.4+k3s1)")
		return
	}
	if req.ControlPlaneCount == 0 {
		req.ControlPlaneCount = 1
	}
	if req.ControlPlaneCount != 1 && req.ControlPlaneCount != 3 && req.ControlPlaneCount != 5 {
		writeError(w, http.StatusBadRequest, "control_plane_count must be odd (1, 3, or 5) for etcd quorum")
		return
	}
	if req.WorkerCount < 0 || req.WorkerCount > 50 {
		writeError(w, http.StatusBadRequest, "worker_count must be between 0 and 50")
		return
	}
	if req.VMCPU <= 0 {
		req.VMCPU = 2
	}
	if req.VMCPU > 64 {
		writeError(w, http.StatusBadRequest, "vm_cpu must be <= 64")
		return
	}
	if req.VMMemoryMB <= 0 {
		req.VMMemoryMB = 2048
	}
	if req.VMMemoryMB < 1024 {
		writeError(w, http.StatusBadRequest, "vm_memory_mb must be at least 1024 MiB")
		return
	}
	if req.VMDiskGB <= 0 {
		req.VMDiskGB = 20
	}

	conn, _, err := s.collector.GetConnector(r.Context(), req.HostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "host connector not found: "+err.Error())
		return
	}

	// Discover cluster members for anti-affinity spreading (KU03).
	var members []string
	if cms, err := conn.ListClusterMembers(r.Context()); err == nil {
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Online") {
				members = append(members, m.ServerName)
			}
		}
	}

	var joinToken string
	var talosSecrets *talosClusterSecrets
	var secretPayload []byte
	if req.Distro == "talos" {
		ts, tsErr := generateTalosClusterSecrets(req.Name, req.InstallDisk)
		if tsErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to generate Talos cluster PKI secrets: "+tsErr.Error())
			return
		}
		talosSecrets = ts
		secretPayload, err = json.Marshal(ts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to marshal Talos cluster secrets")
			return
		}
	} else {
		joinToken = "k3s-" + v07RandomHex(16)
		secretPayload = []byte(joinToken)
	}
	joinTokenEnc, err := s.vault.Encrypt(secretPayload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt cluster credentials")
		return
	}

	clusterID := "k8s-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)

	_, err = s.db.Exec(`
		INSERT INTO k8s_managed_clusters
			(id, name, host_id, project, tenant_id, distro, k8s_version,
			 control_plane_count, worker_count, vm_cpu, vm_memory_mb, vm_disk_gb,
			 network_name, storage_pool, cluster_group, api_endpoint,
			 join_token_enc, kubeconfig_enc, status, status_message, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, '', 'provisioning', 'provisioning nodes', ?, ?)
	`, clusterID, req.Name, req.HostID, req.Project, req.TenantID, req.Distro, req.K8sVersion,
		req.ControlPlaneCount, req.WorkerCount, req.VMCPU, req.VMMemoryMB, req.VMDiskGB,
		req.NetworkName, req.StoragePool, req.ClusterGroup, joinTokenEnc, now, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "Kubernetes cluster name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Provision Control-Plane VMs first, then Worker VMs.
	nodes := make([]K8sManagedNode, 0, req.ControlPlaneCount+req.WorkerCount)
	var firstCPName, firstCPIP string
	var failures []string
	var provisionedWorkers int

	// If a single-control-plane Talos cluster uses an IPv4 control_plane_endpoint, pin that exact
	// IPv4 address onto the primary CP NIC so the VM's NIC, TLS certificate, and workers match.
	talosPrimaryStaticIPv4 := ""
	if req.Distro == "talos" && req.ControlPlaneCount == 1 && talosEndpoint != "" {
		if u, err := url.Parse(talosEndpoint); err == nil {
			if ip := net.ParseIP(u.Hostname()); ip != nil && ip.To4() != nil {
				talosPrimaryStaticIPv4 = ip.To4().String()
			}
		}
	}

	for i := 1; i <= req.ControlPlaneCount; i++ {
		instName := fmt.Sprintf("%s-cp-%d", req.Name, i)
		member := ""
		if len(members) > 0 {
			member = members[(i-1)%len(members)]
		}
		var userData string
		staticIP := ""
		if req.Distro == "talos" {
			userData = buildTalosMachineConfig(req.Name, "controlplane", req.K8sVersion, talosSecrets, talosEndpoint)
			if i == 1 {
				staticIP = talosPrimaryStaticIPv4
			}
		} else {
			userData = buildK3sCloudInit("control-plane", req.K8sVersion, joinToken, firstCPIP, i == 1)
		}
		node, nErr := s.provisionK8sNodeVM(r.Context(), conn, clusterID, req.Project, req.Distro, req.ImageFingerprint, req.ImageAlias, instName, "control-plane", "control-plane", member, req.K8sVersion, req.VMCPU, req.VMMemoryMB, req.VMDiskGB, req.NetworkName, staticIP, req.StoragePool, userData)
		nodes = append(nodes, node)
		if nErr != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", instName, nErr))
			if i == 1 && (req.ControlPlaneCount > 1 || req.WorkerCount > 0) {
				break
			}
		} else if i == 1 {
			firstCPName = instName
			firstCPIP = node.IPAddress
			if req.Distro != "talos" && firstCPIP == "" && (req.ControlPlaneCount > 1 || req.WorkerCount > 0) {
				failures = append(failures, fmt.Sprintf("primary control-plane %s did not obtain a global IPv4 address within timeout; skipping dependent nodes", instName))
				break
			}
		}
	}

	if (req.Distro == "talos" && len(failures) == 0) || (req.Distro != "talos" && firstCPIP != "") {
		for i := 1; i <= req.WorkerCount; i++ {
			instName := fmt.Sprintf("%s-w-%d", req.Name, i)
			member := ""
			if len(members) > 0 {
				member = members[(req.ControlPlaneCount+i-1)%len(members)]
			}
			var userData string
			if req.Distro == "talos" {
				userData = buildTalosMachineConfig(req.Name, "worker", req.K8sVersion, talosSecrets, talosEndpoint)
			} else {
				userData = buildK3sCloudInit("worker", req.K8sVersion, joinToken, firstCPIP, false)
			}
			node, nErr := s.provisionK8sNodeVM(r.Context(), conn, clusterID, req.Project, req.Distro, req.ImageFingerprint, req.ImageAlias, instName, "worker", "default", member, req.K8sVersion, req.VMCPU, req.VMMemoryMB, req.VMDiskGB, req.NetworkName, "", req.StoragePool, userData)
			nodes = append(nodes, node)
			if nErr != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", instName, nErr))
			} else {
				provisionedWorkers++
			}
		}
	}

	apiEndpoint := ""
	if req.Distro == "talos" {
		apiEndpoint = talosEndpoint
	} else if firstCPIP != "" {
		apiEndpoint = fmt.Sprintf("https://%s:6443", firstCPIP)
	}

	// KU01: After CreateInstance succeeds, node OS bootstrap is still running inside the VMs.
	// Do NOT mark the cluster 'ready' or fabricate a kubeconfig with the join token.
	finalStatus := "bootstrapping"
	statusMsg := fmt.Sprintf("created %d control-plane and %d worker VM(s) (primary %s); waiting for k3s cloud-init bootstrap", req.ControlPlaneCount, provisionedWorkers, firstCPName)
	if req.Distro == "talos" {
		statusMsg = fmt.Sprintf("created %d control-plane and %d worker Talos VM(s) (primary %s); waiting for Talos nocloud machine-config bootstrap (bootstrap etcd and fetch kubeconfig via talosctl)", req.ControlPlaneCount, provisionedWorkers, firstCPName)
	}
	if len(failures) > 0 {
		finalStatus = "degraded"
		if len(failures) == req.ControlPlaneCount+req.WorkerCount {
			finalStatus = "failed"
		}
		statusMsg = strings.Join(failures, "; ")
	}

	updatedAt := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`
		UPDATE k8s_managed_clusters
		SET worker_count = ?, api_endpoint = ?, status = ?, status_message = ?, updated_at = ?
		WHERE id = ?
	`, provisionedWorkers, apiEndpoint, finalStatus, statusMsg, updatedAt, clusterID)

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.create", "k8s_cluster", clusterID, finalStatus, map[string]any{"name": req.Name, "host_id": req.HostID, "message": statusMsg})

	httpStatus := http.StatusCreated
	if finalStatus == "failed" {
		httpStatus = http.StatusBadGateway
	}
	writeJSON(w, httpStatus, K8sManagedCluster{
		ID:                clusterID,
		Name:              req.Name,
		HostID:            req.HostID,
		Project:           req.Project,
		TenantID:          req.TenantID,
		Distro:            req.Distro,
		K8sVersion:        req.K8sVersion,
		ControlPlaneCount: req.ControlPlaneCount,
		WorkerCount:       provisionedWorkers,
		VMCPU:             req.VMCPU,
		VMMemoryMB:        req.VMMemoryMB,
		VMDiskGB:          req.VMDiskGB,
		NetworkName:       req.NetworkName,
		StoragePool:       req.StoragePool,
		ClusterGroup:      req.ClusterGroup,
		APIEndpoint:       apiEndpoint,
		Status:            finalStatus,
		StatusMessage:     statusMsg,
		Nodes:             nodes,
		CreatedAt:         now,
		UpdatedAt:         updatedAt,
	})
}

func (s *Server) handleScaleK8sCluster(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		WorkerCount      int    `json:"worker_count"`
		ImageFingerprint string `json:"image_fingerprint,omitempty"`
		ImageAlias       string `json:"image_alias,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.WorkerCount < 0 || req.WorkerCount > 50 {
		writeError(w, http.StatusBadRequest, "worker_count must be between 0 and 50")
		return
	}
	req.ImageFingerprint = strings.TrimSpace(req.ImageFingerprint)
	req.ImageAlias = strings.TrimSpace(req.ImageAlias)

	var name, hostID, project, distro, k8sVer, netName, poolName, apiEndpoint, joinTokenEnc string
	var vmCPU, vmMem, vmDisk int
	err := s.db.QueryRow(`
		SELECT name, host_id, project, distro, k8s_version, vm_cpu, vm_memory_mb, vm_disk_gb,
		       network_name, storage_pool, api_endpoint, join_token_enc
		FROM k8s_managed_clusters WHERE id = ?
	`, id).Scan(&name, &hostID, &project, &distro, &k8sVer, &vmCPU, &vmMem, &vmDisk, &netName, &poolName, &apiEndpoint, &joinTokenEnc)
	if err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "host connector not found: "+err.Error())
		return
	}
	joinTokenBytes, _ := s.vault.Decrypt(joinTokenEnc)
	joinToken := string(joinTokenBytes)
	var talosSecrets *talosClusterSecrets
	if distro == "talos" {
		var ts talosClusterSecrets
		if err := json.Unmarshal(joinTokenBytes, &ts); err == nil && ts.ClusterID != "" {
			talosSecrets = &ts
		}
	}
	cpHost := strings.TrimPrefix(strings.TrimSuffix(apiEndpoint, ":6443"), "https://")

	currentWorkers := make([]K8sManagedNode, 0)
	for _, n := range s.loadK8sNodes(id) {
		if n.Role == "worker" {
			currentWorkers = append(currentWorkers, n)
		}
	}
	if req.WorkerCount > len(currentWorkers) && cpHost == "" {
		writeError(w, http.StatusConflict, "primary control-plane IPv4 endpoint is unknown; cannot join new worker nodes")
		return
	}
	if req.WorkerCount > len(currentWorkers) && distro == "talos" && req.ImageFingerprint == "" && req.ImageAlias == "" {
		writeError(w, http.StatusBadRequest, "scaling up a Talos cluster requires explicit Talos nocloud image_fingerprint or image_alias")
		return
	}
	if req.WorkerCount > len(currentWorkers) && distro == "talos" && talosSecrets == nil {
		writeError(w, http.StatusInternalServerError, "Talos cluster PKI secrets could not be loaded for worker scale-up")
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET status = 'scaling', updated_at = ? WHERE id = ?`, now, id)

	var members []string
	if cms, err := conn.ListClusterMembers(r.Context()); err == nil {
		for _, m := range cms {
			if strings.EqualFold(m.Status, "Online") {
				members = append(members, m.ServerName)
			}
		}
	}

	var scaleErrors []string
	if req.WorkerCount > len(currentWorkers) {
		nextIdx := len(currentWorkers) + 1
		for i := len(currentWorkers); i < req.WorkerCount; i++ {
			instName := fmt.Sprintf("%s-w-%d", name, nextIdx)
			nextIdx++
			member := ""
			if len(members) > 0 {
				member = members[i%len(members)]
			}
			var userData string
			if distro == "talos" {
				userData = buildTalosMachineConfig(name, "worker", k8sVer, talosSecrets, apiEndpoint)
			} else {
				userData = buildK3sCloudInit("worker", k8sVer, joinToken, cpHost, false)
			}
			if _, err := s.provisionK8sNodeVM(r.Context(), conn, id, project, distro, req.ImageFingerprint, req.ImageAlias, instName, "worker", "default", member, k8sVer, vmCPU, vmMem, vmDisk, netName, "", poolName, userData); err != nil {
				scaleErrors = append(scaleErrors, fmt.Sprintf("%s: %v", instName, err))
			}
		}
	} else if req.WorkerCount < len(currentWorkers) {
		for i := len(currentWorkers) - 1; i >= req.WorkerCount; i-- {
			wn := currentWorkers[i]
			if stopOp, sErr := conn.UpdateInstanceState(r.Context(), project, wn.InstanceName, "stop", true, 30); sErr == nil && stopOp != nil && stopOp.ID != "" {
				_, _ = conn.WaitOperation(r.Context(), stopOp.ID)
			}
			delOp, dErr := conn.DeleteInstance(r.Context(), project, wn.InstanceName)
			if dErr != nil {
				scaleErrors = append(scaleErrors, fmt.Sprintf("delete %s: %v", wn.InstanceName, dErr))
				_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'failed', updated_at = ? WHERE id = ?`, now, wn.ID)
				continue
			}
			if delOp != nil && delOp.ID != "" {
				if _, wErr := conn.WaitOperation(r.Context(), delOp.ID); wErr != nil {
					scaleErrors = append(scaleErrors, fmt.Sprintf("delete wait %s: %v", wn.InstanceName, wErr))
					_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'failed', updated_at = ? WHERE id = ?`, now, wn.ID)
					continue
				}
			}
			_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'deleted', updated_at = ? WHERE id = ?`, now, wn.ID)
		}
	}

	// Recalculate actual worker count from remaining non-deleted workers (never blindly persist requested count on failure).
	remainingNodes := s.loadK8sNodes(id)
	actualWorkers := 0
	for _, n := range remainingNodes {
		if n.Role == "worker" {
			actualWorkers++
		}
	}

	finalStatus := "bootstrapping"
	if req.WorkerCount <= len(currentWorkers) && len(scaleErrors) == 0 {
		finalStatus = "ready"
	}
	statusMsg := fmt.Sprintf("worker pool now at %d node(s)", actualWorkers)
	httpStatus := http.StatusOK
	if len(scaleErrors) > 0 {
		finalStatus = "degraded"
		statusMsg = strings.Join(scaleErrors, "; ")
		httpStatus = http.StatusBadGateway
	}
	updatedAt := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET worker_count = ?, status = ?, status_message = ?, updated_at = ? WHERE id = ?`,
		actualWorkers, finalStatus, statusMsg, updatedAt, id)

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.scale", "k8s_cluster", id, finalStatus, map[string]any{"name": name, "worker_count": actualWorkers, "message": statusMsg})
	writeJSON(w, httpStatus, map[string]any{
		"id":           id,
		"worker_count": actualWorkers,
		"status":       finalStatus,
		"message":      statusMsg,
		"nodes":        remainingNodes,
	})
}

func (s *Server) handleUpgradeK8sCluster(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		TargetVersion string `json:"target_version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.TargetVersion = strings.TrimSpace(req.TargetVersion)
	if !reK8sVersion.MatchString(req.TargetVersion) {
		writeError(w, http.StatusBadRequest, "invalid target_version format")
		return
	}

	var name, hostID, project, distro, currentVer, apiEndpoint, joinTokenEnc string
	if err := s.db.QueryRow(`SELECT name, host_id, project, distro, k8s_version, api_endpoint, join_token_enc FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&name, &hostID, &project, &distro, &currentVer, &apiEndpoint, &joinTokenEnc); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if distro == "talos" {
		writeError(w, http.StatusNotImplemented, "immutable Talos Linux clusters have no shell; use talosctl upgrade-k8s against the Talos API")
		return
	}
	if req.TargetVersion == currentVer {
		writeError(w, http.StatusBadRequest, "cluster is already running "+currentVer)
		return
	}
	joinTokenBytes, err := s.vault.Decrypt(joinTokenEnc)
	if err != nil || len(joinTokenBytes) == 0 {
		writeError(w, http.StatusInternalServerError, "failed to decrypt cluster join token for upgrade")
		return
	}
	joinToken := string(joinTokenBytes)
	cpHost := strings.TrimPrefix(strings.TrimSuffix(apiEndpoint, ":6443"), "https://")
	nodes := s.loadK8sNodes(id)
	if len(nodes) > 1 && cpHost == "" {
		writeError(w, http.StatusConflict, "primary control-plane IPv4 endpoint is unknown; cannot upgrade joined nodes")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "host connector not found: "+err.Error())
		return
	}
	execConn, ok := conn.(interface {
		ExecCommandCapture(ctx context.Context, project, name string, command []string) (*incus.ExecResult, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "host connector does not support in-guest command execution required for rolling k3s upgrades")
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET status = 'upgrading', status_message = ?, updated_at = ? WHERE id = ?`,
		fmt.Sprintf("rolling upgrade %s -> %s", currentVer, req.TargetVersion), now, id)

	upgraded := make([]string, 0, len(nodes))
	// Rolling order: control-plane nodes first, then worker nodes. Fail-closed on first node error.
	// Use the exact same k3s install flags as initial cloud-init bootstrap so systemd units stay intact.
	cpIdx := 0
	for _, role := range []string{"control-plane", "worker"} {
		for _, n := range nodes {
			if n.Role != role {
				continue
			}
			var cmd []string
			if role == "control-plane" {
				cpIdx++
				if cpIdx == 1 {
					cmd = []string{
						"/bin/sh", "-c",
						"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=\"$1\" K3S_TOKEN=\"$2\" sh -s - server --cluster-init",
						"_", req.TargetVersion, joinToken,
					}
				} else {
					cmd = []string{
						"/bin/sh", "-c",
						"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=\"$1\" K3S_TOKEN=\"$2\" sh -s - server --server \"https://$3:6443\"",
						"_", req.TargetVersion, joinToken, cpHost,
					}
				}
			} else {
				cmd = []string{
					"/bin/sh", "-c",
					"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=\"$1\" K3S_URL=\"https://$3:6443\" K3S_TOKEN=\"$2\" sh -s - agent",
					"_", req.TargetVersion, joinToken, cpHost,
				}
			}
			res, execErr := execConn.ExecCommandCapture(r.Context(), project, n.InstanceName, cmd)
			if execErr != nil || res == nil || res.ReturnCode != 0 {
				detail := ""
				if execErr != nil {
					detail = execErr.Error()
				} else if res != nil {
					detail = fmt.Sprintf("exit code %d: %s", res.ReturnCode, strings.TrimSpace(res.Stderr))
				} else {
					detail = "empty exec result"
				}
				failMsg := fmt.Sprintf("rolling upgrade aborted on %s (%s): %s", n.InstanceName, role, detail)
				failTS := time.Now().UTC().Format(time.RFC3339)
				_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'failed', updated_at = ? WHERE id = ?`, failTS, n.ID)
				_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET status = 'degraded', status_message = ?, updated_at = ? WHERE id = ?`, failMsg, failTS, id)
				u := auth.UserFromContext(r.Context())
				s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.upgrade", "k8s_cluster", id, "failed", map[string]any{"name": name, "failed_node": n.InstanceName, "error": failMsg})
				writeJSON(w, http.StatusBadGateway, map[string]any{
					"id":             id,
					"status":         "degraded",
					"failed_node":    n.InstanceName,
					"upgraded_nodes": upgraded,
					"error":          failMsg,
				})
				return
			}
			okTS := time.Now().UTC().Format(time.RFC3339)
			_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET k8s_version = ?, status = 'ready', updated_at = ? WHERE id = ?`,
				req.TargetVersion, okTS, n.ID)
			upgraded = append(upgraded, n.InstanceName)
		}
	}

	msg := fmt.Sprintf("upgraded %d node(s) from %s to %s via in-guest k3s installer (control-plane first)", len(upgraded), currentVer, req.TargetVersion)
	doneTS := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET k8s_version = ?, status = 'ready', status_message = ?, updated_at = ? WHERE id = ?`,
		req.TargetVersion, msg, doneTS, id)

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.upgrade", "k8s_cluster", id, "success", map[string]any{"name": name, "from": currentVer, "to": req.TargetVersion})
	writeJSON(w, http.StatusOK, map[string]any{
		"id":             id,
		"previous":       currentVer,
		"k8s_version":    req.TargetVersion,
		"upgraded_nodes": upgraded,
		"status":         "ready",
		"message":        msg,
	})
}

func (s *Server) handleGetK8sKubeconfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, hostID, project, distro, apiEndpoint, kcEnc string
	if err := s.db.QueryRow(`SELECT name, host_id, project, distro, api_endpoint, kubeconfig_enc FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&name, &hostID, &project, &distro, &apiEndpoint, &kcEnc); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// If cached real kubeconfig already exists, return it.
	if kcEnc != "" {
		kcBytes, err := s.vault.Decrypt(kcEnc)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to decrypt kubeconfig")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"cluster_id": id,
			"name":       name,
			"source":     "cached_k3s_yaml",
			"kubeconfig": string(kcBytes),
		})
		return
	}
	if distro == "talos" {
		writeError(w, http.StatusConflict, "Talos Linux does not expose /etc/rancher/k3s/k3s.yaml; run talosctl bootstrap and talosctl kubeconfig against "+apiEndpoint)
		return
	}

	// Otherwise fetch the real /etc/rancher/k3s/k3s.yaml from the primary control-plane VM.
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "host connector unavailable: "+err.Error())
		return
	}
	cpName := name + "-cp-1"
	for _, n := range s.loadK8sNodes(id) {
		if n.Role == "control-plane" {
			cpName = n.InstanceName
			break
		}
	}
	rawKC, _, err := conn.ReadInstanceFile(r.Context(), project, cpName, "/etc/rancher/k3s/k3s.yaml")
	if err != nil || len(rawKC) == 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("real kubeconfig (/etc/rancher/k3s/k3s.yaml) not yet available on %s; k3s bootstrap may still be running", cpName))
		return
	}
	kc := string(rawKC)
	if apiEndpoint != "" {
		kc = strings.ReplaceAll(kc, "https://127.0.0.1:6443", apiEndpoint)
	}
	if enc, err := s.vault.Encrypt([]byte(kc)); err == nil {
		now := time.Now().UTC().Format(time.RFC3339)
		_, _ = s.db.Exec(`UPDATE k8s_managed_clusters SET kubeconfig_enc = ?, status = CASE WHEN status = 'bootstrapping' THEN 'ready' ELSE status END, updated_at = ? WHERE id = ?`, enc, now, id)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"cluster_id": id,
		"name":       name,
		"source":     "live_k3s_yaml",
		"kubeconfig": kc,
	})
}

func (s *Server) handleGetK8sTalosconfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, distro, apiEndpoint, joinTokenEnc string
	if err := s.db.QueryRow(`SELECT name, distro, api_endpoint, join_token_enc FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&name, &distro, &apiEndpoint, &joinTokenEnc); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if distro != "talos" {
		writeError(w, http.StatusBadRequest, "talosconfig is only available for Talos Linux clusters")
		return
	}
	raw, err := s.vault.Decrypt(joinTokenEnc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decrypt Talos cluster PKI")
		return
	}
	var sec talosClusterSecrets
	if err := json.Unmarshal(raw, &sec); err != nil || sec.OSCACrt == "" || sec.OSCAKey == "" {
		writeError(w, http.StatusInternalServerError, "invalid Talos cluster PKI state")
		return
	}
	endpointHost := ""
	if u, err := url.Parse(apiEndpoint); err == nil {
		endpointHost = u.Hostname()
	}
	if endpointHost == "" {
		writeError(w, http.StatusConflict, "Talos cluster api_endpoint is not set")
		return
	}
	tcYAML, err := buildTalosAdminConfig(name, endpointHost, &sec)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to sign Talos admin client certificate: "+err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.talosconfig", "k8s_cluster", id, "success", map[string]any{"name": name, "endpoint": endpointHost})
	writeJSON(w, http.StatusOK, map[string]string{
		"cluster_id":  id,
		"name":        name,
		"endpoint":    endpointHost,
		"talosconfig": tcYAML,
	})
}

func (s *Server) handleDeleteK8sCluster(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var name, hostID, project string
	if err := s.db.QueryRow(`SELECT name, host_id, project FROM k8s_managed_clusters WHERE id = ?`, id).Scan(&name, &hostID, &project); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	nodes := s.loadK8sNodes(id)
	if conn, _, err := s.collector.GetConnector(r.Context(), hostID); err == nil {
		for _, n := range nodes {
			_, _ = conn.UpdateInstanceState(r.Context(), project, n.InstanceName, "stop", true, 30)
			if op, err := conn.DeleteInstance(r.Context(), project, n.InstanceName); err == nil && op != nil && op.ID != "" {
				_, _ = conn.WaitOperation(r.Context(), op.ID)
			}
		}
	}
	if _, err := s.db.Exec(`DELETE FROM k8s_managed_clusters WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.cluster.delete", "k8s_cluster", id, "success", map[string]any{"name": name, "deleted_nodes": len(nodes)})
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "id": id, "deleted_nodes": len(nodes)})
}

func (s *Server) provisionK8sNodeVM(
	ctx context.Context,
	conn incus.Connector,
	clusterID, project, distro, imageFingerprint, imageAlias, instName, role, nodePool, member, k8sVersion string,
	vmCPU, vmMemMB, vmDiskGB int,
	networkName, staticIPv4, storagePool, userData string,
) (K8sManagedNode, error) {
	nodeID := "k8n-" + v07RandomHex(6)
	now := time.Now().UTC().Format(time.RFC3339)

	node := K8sManagedNode{
		ID:            nodeID,
		ClusterID:     clusterID,
		InstanceName:  instName,
		Role:          role,
		NodePool:      nodePool,
		ClusterMember: member,
		K8sVersion:    k8sVersion,
		Status:        "provisioning",
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	_, _ = s.db.Exec(`
		INSERT INTO k8s_managed_nodes
			(id, cluster_id, instance_name, role, node_pool, cluster_member, k8s_version, ip_address, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', 'provisioning', ?, ?)
	`, nodeID, clusterID, instName, role, nodePool, member, k8sVersion, now, now)

	spec := incus.InstanceCreateSpec{
		Project:           project,
		Name:              instName,
		Description:       fmt.Sprintf("IncusCenter Managed %s (%s) %s node", distro, k8sVersion, role),
		Type:              "virtual-machine",
		Pool:              storagePool,
		RootSize:          fmt.Sprintf("%dGiB", vmDiskGB),
		Network:           networkName,
		StaticIPv4:        staticIPv4,
		CPULimit:          fmt.Sprintf("%d", vmCPU),
		MemoryLimit:       fmt.Sprintf("%dMiB", vmMemMB),
		CloudInitUserData: userData,
		StartNow:          true,
	}
	if distro == "talos" {
		// Standard Talos nocloud images are not signed with Microsoft UEFI Secure Boot keys;
		// disabling Secure Boot allows OVMF/QEMU to boot the Talos kernel directly.
		sb := false
		spec.SecureBoot = &sb
	}
	if imageFingerprint != "" {
		spec.SourceType = "local"
		spec.ImageFingerprint = imageFingerprint
	} else if imageAlias != "" {
		spec.SourceType = "local"
		spec.RemoteAlias = imageAlias
	} else {
		spec.SourceType = "remote"
		spec.RemoteServer = "https://images.linuxcontainers.org"
		spec.RemoteAlias = "ubuntu/24.04/cloud"
	}
	op, err := conn.CreateInstance(ctx, spec)
	if err != nil {
		node.Status = "failed"
		_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'failed', updated_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), nodeID)
		return node, err
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
			node.Status = "failed"
			_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET status = 'failed', updated_at = ? WHERE id = ?`, time.Now().UTC().Format(time.RFC3339), nodeID)
			return node, wErr
		}
	}

	// Poll briefly for the VM's global IPv4 address (especially important for primary control-plane
	// so dependent nodes receive the real routable IP and never fall back to an unresolvable hostname).
	maxAttempts := 1
	if role == "control-plane" {
		maxAttempts = k8sIPPollAttempts
		if maxAttempts <= 0 {
			maxAttempts = 1
		}
	}
ipPoll:
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if inst, err := conn.GetInstance(ctx, project, instName); err == nil && inst != nil && inst.State != nil {
			for nicName, nic := range inst.State.Network {
				if nicName == "lo" {
					continue
				}
				for _, addr := range nic.Addresses {
					if addr.Family == "inet" && addr.Scope == "global" && addr.Address != "" {
						node.IPAddress = addr.Address
						break
					}
				}
				if node.IPAddress != "" {
					break
				}
			}
		}
		if node.IPAddress != "" || attempt+1 >= maxAttempts {
			break ipPoll
		}
		select {
		case <-ctx.Done():
			break ipPoll
		case <-time.After(k8sIPPollInterval):
		}
	}

	node.Status = "bootstrapping"
	node.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`UPDATE k8s_managed_nodes SET ip_address = ?, status = 'bootstrapping', updated_at = ? WHERE id = ?`,
		node.IPAddress, node.UpdatedAt, nodeID)
	return node, nil
}

func buildK3sCloudInit(role, k8sVersion, token, primaryCPHost string, isPrimaryCP bool) string {
	if role == "control-plane" {
		if isPrimaryCP {
			return fmt.Sprintf("#cloud-config\npackage_update: false\nruncmd:\n  - [sh, -c, \"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION='%s' K3S_TOKEN='%s' sh -s - server --cluster-init\"]\n", k8sVersion, token)
		}
		return fmt.Sprintf("#cloud-config\npackage_update: false\nruncmd:\n  - [sh, -c, \"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION='%s' K3S_TOKEN='%s' sh -s - server --server https://%s:6443\"]\n", k8sVersion, token, primaryCPHost)
	}
	return fmt.Sprintf("#cloud-config\npackage_update: false\nruncmd:\n  - [sh, -c, \"curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION='%s' K3S_URL='https://%s:6443' K3S_TOKEN='%s' sh -s - agent\"]\n", k8sVersion, primaryCPHost, token)
}

type talosClusterSecrets struct {
	ClusterID         string `json:"cluster_id"`
	ClusterSecret     string `json:"cluster_secret"`
	AESCBCKey         string `json:"aescbc_key"`
	BootstrapToken    string `json:"bootstrap_token"`
	TrustdToken       string `json:"trustd_token"`
	InstallDisk       string `json:"install_disk,omitempty"`
	OSCACrt           string `json:"os_ca_crt"`
	OSCAKey           string `json:"os_ca_key"`
	K8sCACrt          string `json:"k8s_ca_crt"`
	K8sCAKey          string `json:"k8s_ca_key"`
	AggCACrt          string `json:"agg_ca_crt"`
	AggCAKey          string `json:"agg_ca_key"`
	EtcdCACrt         string `json:"etcd_ca_crt"`
	EtcdCAKey         string `json:"etcd_ca_key"`
	ServiceAccountKey string `json:"service_account_key"`
}

func normalizeTalosControlPlaneEndpoint(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("control_plane_endpoint is required")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return "", fmt.Errorf("control_plane_endpoint must not contain whitespace")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", fmt.Errorf("must be a valid https:// host, IP, or DNS name")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", fmt.Errorf("loopback hostname %q is not allowed", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return "", fmt.Errorf("loopback or unspecified IP %q is not allowed", host)
		}
	}
	port := u.Port()
	if port == "" {
		port = "6443"
	}
	return "https://" + net.JoinHostPort(u.Hostname(), port), nil
}

func randomTalosToken() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := make([]byte, 22)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	for i := 0; i < 6; i++ {
		b.WriteByte(alphabet[int(raw[i])%len(alphabet)])
	}
	b.WriteByte('.')
	for i := 6; i < 22; i++ {
		b.WriteByte(alphabet[int(raw[i])%len(alphabet)])
	}
	return b.String(), nil
}

func randomBase64Bytes(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}

func generateSelfSignedEd25519CA(cn string) (crtB64, keyB64 string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	crtPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: keyDER})
	return base64.StdEncoding.EncodeToString(crtPEM), base64.StdEncoding.EncodeToString(keyPEM), nil
}

func buildTalosAdminConfig(clusterName, endpointHost string, sec *talosClusterSecrets) (string, error) {
	caCrtPEM, err := base64.StdEncoding.DecodeString(sec.OSCACrt)
	if err != nil {
		return "", err
	}
	caKeyPEM, err := base64.StdEncoding.DecodeString(sec.OSCAKey)
	if err != nil {
		return "", err
	}
	crtBlk, _ := pem.Decode(caCrtPEM)
	keyBlk, _ := pem.Decode(caKeyPEM)
	if crtBlk == nil || keyBlk == nil {
		return "", fmt.Errorf("invalid OS CA PEM")
	}
	caCert, err := x509.ParseCertificate(crtBlk.Bytes)
	if err != nil {
		return "", err
	}
	caSigner, err := x509.ParsePKCS8PrivateKey(keyBlk.Bytes)
	if err != nil {
		return "", err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "incuscenter-admin",
			Organization: []string{"os:admin"},
		},
		NotBefore:   now.Add(-5 * time.Minute),
		NotAfter:    now.Add(365 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, pub, caSigner)
	if err != nil {
		return "", err
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", err
	}
	clientCrtB64 := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	clientKeyB64 := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: privDER}))

	return fmt.Sprintf(`context: %s
contexts:
  %s:
    endpoints:
      - %s
    nodes:
      - %s
    ca: %s
    crt: %s
    key: %s
`, clusterName, clusterName, endpointHost, endpointHost, sec.OSCACrt, clientCrtB64, clientKeyB64), nil
}

func generateSelfSignedECDSACA(cn string) (crtB64, keyB64 string, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", err
	}
	crtPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return base64.StdEncoding.EncodeToString(crtPEM), base64.StdEncoding.EncodeToString(keyPEM), nil
}

func generateTalosClusterSecrets(clusterName, installDisk string) (*talosClusterSecrets, error) {
	cid, err := randomBase64Bytes(32)
	if err != nil {
		return nil, err
	}
	csec, err := randomBase64Bytes(32)
	if err != nil {
		return nil, err
	}
	aesKey, err := randomBase64Bytes(32)
	if err != nil {
		return nil, err
	}
	btok, err := randomTalosToken()
	if err != nil {
		return nil, err
	}
	ttok, err := randomTalosToken()
	if err != nil {
		return nil, err
	}
	osCrt, osKey, err := generateSelfSignedEd25519CA(clusterName + "-talos-os-ca")
	if err != nil {
		return nil, err
	}
	k8sCrt, k8sKey, err := generateSelfSignedECDSACA(clusterName + "-kubernetes-ca")
	if err != nil {
		return nil, err
	}
	aggCrt, aggKey, err := generateSelfSignedECDSACA(clusterName + "-front-proxy-ca")
	if err != nil {
		return nil, err
	}
	etcdCrt, etcdKey, err := generateSelfSignedECDSACA(clusterName + "-etcd-ca")
	if err != nil {
		return nil, err
	}
	saPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	saDER, err := x509.MarshalECPrivateKey(saPriv)
	if err != nil {
		return nil, err
	}
	saPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: saDER})
	if installDisk == "" {
		installDisk = "/dev/sda"
	}
	return &talosClusterSecrets{
		ClusterID:         cid,
		ClusterSecret:     csec,
		AESCBCKey:         aesKey,
		BootstrapToken:    btok,
		TrustdToken:       ttok,
		InstallDisk:       installDisk,
		OSCACrt:           osCrt,
		OSCAKey:           osKey,
		K8sCACrt:          k8sCrt,
		K8sCAKey:          k8sKey,
		AggCACrt:          aggCrt,
		AggCAKey:          aggKey,
		EtcdCACrt:         etcdCrt,
		EtcdCAKey:         etcdKey,
		ServiceAccountKey: base64.StdEncoding.EncodeToString(saPEM),
	}, nil
}

// buildTalosMachineConfig generates a complete Talos v1alpha1 machine configuration
// with real cryptographic PKI CAs, cluster.id, cluster.secret, bootstrap tokens,
// and a fixed cluster-wide controlPlane.endpoint (never 127.0.0.1).
// Requires a Talos nocloud VM image so cloud-init.user-data is consumed at boot.
func buildTalosMachineConfig(clusterName, machineType, k8sVersion string, sec *talosClusterSecrets, fixedEndpoint string) string {
	disk := sec.InstallDisk
	if disk == "" {
		disk = "/dev/sda"
	}
	if machineType == "worker" {
		return fmt.Sprintf(`version: v1alpha1
debug: false
persist: true
machine:
  type: worker
  token: %s
  ca:
    crt: %s
  kubelet:
    image: ghcr.io/siderolabs/kubelet:%s
  install:
    disk: %s
    wipe: false
cluster:
  id: %s
  secret: %s
  controlPlane:
    endpoint: %s
  clusterName: %s
  network:
    dnsDomain: cluster.local
    podSubnets:
      - 10.244.0.0/16
    serviceSubnets:
      - 10.96.0.0/12
  token: %s
  ca:
    crt: %s
`, sec.TrustdToken, sec.OSCACrt, k8sVersion, disk, sec.ClusterID, sec.ClusterSecret, fixedEndpoint, clusterName, sec.BootstrapToken, sec.K8sCACrt)
	}
	return fmt.Sprintf(`version: v1alpha1
debug: false
persist: true
machine:
  type: controlplane
  token: %s
  ca:
    crt: %s
    key: %s
  kubelet:
    image: ghcr.io/siderolabs/kubelet:%s
  install:
    disk: %s
    wipe: false
cluster:
  id: %s
  secret: %s
  controlPlane:
    endpoint: %s
  clusterName: %s
  network:
    dnsDomain: cluster.local
    podSubnets:
      - 10.244.0.0/16
    serviceSubnets:
      - 10.96.0.0/12
  token: %s
  aescbcEncryptionSecret: %s
  apiServer:
    image: registry.k8s.io/kube-apiserver:%s
    disablePodSecurityPolicy: true
  controllerManager:
    image: registry.k8s.io/kube-controller-manager:%s
  scheduler:
    image: registry.k8s.io/kube-scheduler:%s
  proxy:
    image: registry.k8s.io/kube-proxy:%s
  ca:
    crt: %s
    key: %s
  aggregatorCA:
    crt: %s
    key: %s
  serviceAccount:
    key: %s
  etcd:
    ca:
      crt: %s
      key: %s
`, sec.TrustdToken, sec.OSCACrt, sec.OSCAKey, k8sVersion, disk,
		sec.ClusterID, sec.ClusterSecret, fixedEndpoint, clusterName,
		sec.BootstrapToken, sec.AESCBCKey,
		k8sVersion, k8sVersion, k8sVersion, k8sVersion,
		sec.K8sCACrt, sec.K8sCAKey,
		sec.AggCACrt, sec.AggCAKey,
		sec.ServiceAccountKey,
		sec.EtcdCACrt, sec.EtcdCAKey)
}
