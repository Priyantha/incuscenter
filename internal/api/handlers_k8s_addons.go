package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
)

// Managed Kubernetes CSI & Platform Add-on Catalog & Lifecycle (KU06-KU08, J5).

type K8sAddonCatalogEntry struct {
	Name           string `json:"name"`
	Category       string `json:"category"` // storage | network | security
	Version        string `json:"version"`
	ManifestURL    string `json:"manifest_url"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Description    string `json:"description"`
}

type K8sClusterAddon struct {
	ID            string `json:"id"`
	ClusterID     string `json:"cluster_id"`
	AddonName     string `json:"addon_name"`
	Category      string `json:"category"`
	Version       string `json:"version"`
	ManifestURL   string `json:"manifest_url"`
	Status        string `json:"status"`
	StatusMessage string `json:"status_message"`
	InstalledAt   string `json:"installed_at"`
	UpdatedAt     string `json:"updated_at"`
}

var k8sAddonCatalog = map[string]K8sAddonCatalogEntry{
	"local-path-csi": {
		Name:           "local-path-csi",
		Category:       "storage",
		Version:        "v0.0.30",
		ManifestURL:    "https://raw.githubusercontent.com/rancher/local-path-provisioner/v0.0.30/deploy/local-path-storage.yaml",
		ManifestSHA256: "fe682186b00400fe7e2b72bae16f63e47a56a6dcc677938c6642139ef670045e",
		Description:    "Dynamic PersistentVolume CSI provisioner backed by node local storage",
	},
	"metallb": {
		Name:           "metallb",
		Category:       "network",
		Version:        "v0.14.9",
		ManifestURL:    "https://raw.githubusercontent.com/metallb/metallb/v0.14.9/config/manifests/metallb-native.yaml",
		ManifestSHA256: "951065e85692aa106f1bb5d5a487d9306154923a794ab1d82122881cbaf588e4",
		Description:    "L2/BGP bare-metal LoadBalancer service controller for Kubernetes",
	},
	"cert-manager": {
		Name:           "cert-manager",
		Category:       "security",
		Version:        "v1.16.2",
		ManifestURL:    "https://github.com/cert-manager/cert-manager/releases/download/v1.16.2/cert-manager.yaml",
		ManifestSHA256: "1d51cdecd442f1f5f89783e9e0169b95d372724da203cc75dd7a5c4e50a10ce6",
		Description:    "Automated X.509 TLS certificate issuance and renewal controller",
	},
	"ingress-nginx": {
		Name:           "ingress-nginx",
		Category:       "network",
		Version:        "v1.12.0",
		ManifestURL:    "https://raw.githubusercontent.com/kubernetes/ingress-nginx/controller-v1.12.0/deploy/static/provider/cloud/deploy.yaml",
		ManifestSHA256: "be87a73c1e51bf34cd5266c4304c60d6999078f1381bd9e7d0e4c6dd261bdeff",
		Description:    "Kubernetes L7 HTTP/HTTPS Ingress controller",
	},
}

func (s *Server) registerK8sAddonRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/k8s/addons/catalog", s.authSvc.RequireRole(auth.RoleViewer, s.handleListK8sAddonCatalog))
	mux.HandleFunc("GET /api/v1/k8s/clusters/{id}/addons", s.authSvc.RequireRole(auth.RoleViewer, s.handleListK8sClusterAddons))
	mux.HandleFunc("POST /api/v1/k8s/clusters/{id}/addons", s.authSvc.RequireRole(auth.RoleOperator, s.handleInstallK8sAddon))
	mux.HandleFunc("DELETE /api/v1/k8s/clusters/{id}/addons/{addon}", s.authSvc.RequireRole(auth.RoleOperator, s.handleUninstallK8sAddon))
}

func (s *Server) handleListK8sAddonCatalog(w http.ResponseWriter, r *http.Request) {
	out := make([]K8sAddonCatalogEntry, 0, len(k8sAddonCatalog))
	for _, key := range []string{"local-path-csi", "metallb", "cert-manager", "ingress-nginx"} {
		out = append(out, k8sAddonCatalog[key])
	}
	writeJSON(w, http.StatusOK, map[string]any{"addons": out})
}

func (s *Server) handleListK8sClusterAddons(w http.ResponseWriter, r *http.Request) {
	clusterID := r.PathValue("id")
	rows, err := s.db.Query(`
		SELECT id, cluster_id, addon_name, category, version, manifest_url, status, status_message, installed_at, updated_at
		FROM k8s_cluster_addons
		WHERE cluster_id = ?
		ORDER BY addon_name ASC
	`, clusterID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	out := make([]K8sClusterAddon, 0)
	for rows.Next() {
		var a K8sClusterAddon
		if rows.Scan(&a.ID, &a.ClusterID, &a.AddonName, &a.Category, &a.Version, &a.ManifestURL,
			&a.Status, &a.StatusMessage, &a.InstalledAt, &a.UpdatedAt) == nil {
			out = append(out, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"addons": out})
}

func (s *Server) handleInstallK8sAddon(w http.ResponseWriter, r *http.Request) {
	clusterID := r.PathValue("id")
	var req struct {
		AddonName string `json:"addon_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	entry, ok := k8sAddonCatalog[strings.TrimSpace(req.AddonName)]
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported addon_name; choose from local-path-csi, metallb, cert-manager, ingress-nginx")
		return
	}

	var name, hostID, project, distro string
	if err := s.db.QueryRow(`SELECT name, host_id, project, distro FROM k8s_managed_clusters WHERE id = ?`, clusterID).Scan(&name, &hostID, &project, &distro); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if distro != "k3s" {
		writeError(w, http.StatusNotImplemented, fmt.Sprintf("in-guest addon installation via k3s kubectl is not supported for distro %q; apply manifests externally with kubectl", distro))
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "host connector unavailable: "+err.Error())
		return
	}
	execConn, ok := conn.(interface {
		ExecCommandCapture(ctx context.Context, project, name string, command []string) (*incus.ExecResult, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "host connector does not support in-guest command execution")
		return
	}

	cpName := name + "-cp-1"
	for _, n := range s.loadK8sNodes(clusterID) {
		if n.Role == "control-plane" {
			cpName = n.InstanceName
			break
		}
	}

	if entry.ManifestSHA256 == "" {
		writeError(w, http.StatusBadRequest, "addon has no pinned manifest digest")
		return
	}
	cmd, err := addonApplyCommand(entry.ManifestURL, entry.ManifestSHA256)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, execErr := execConn.ExecCommandCapture(r.Context(), project, cpName, cmd)
	now := time.Now().UTC().Format(time.RFC3339)
	addonID := "k8a-" + v07RandomHex(6)

	if execErr != nil || res == nil || res.ReturnCode != 0 {
		detail := ""
		if execErr != nil {
			detail = execErr.Error()
		} else if res != nil {
			detail = fmt.Sprintf("exit code %d: %s", res.ReturnCode, strings.TrimSpace(res.Stderr))
		} else {
			detail = "empty exec result"
		}
		_, _ = s.db.Exec(`
			INSERT INTO k8s_cluster_addons (id, cluster_id, addon_name, category, version, manifest_url, manifest_sha256, status, status_message, installed_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'failed', ?, ?, ?)
			ON CONFLICT(cluster_id, addon_name) DO UPDATE SET status='failed', status_message=excluded.status_message, manifest_sha256=excluded.manifest_sha256, updated_at=excluded.updated_at
		`, addonID, clusterID, entry.Name, entry.Category, entry.Version, entry.ManifestURL, entry.ManifestSHA256, detail, now, now)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"cluster_id": clusterID,
			"addon_name": entry.Name,
			"status":     "failed",
			"error":      "failed to apply addon manifest on " + cpName + ": " + detail,
		})
		return
	}

	msg := fmt.Sprintf("applied %s %s on %s (sha256 %s)", entry.Name, entry.Version, cpName, entry.ManifestSHA256)
	_, _ = s.db.Exec(`
		INSERT INTO k8s_cluster_addons (id, cluster_id, addon_name, category, version, manifest_url, manifest_sha256, status, status_message, installed_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'installed', ?, ?, ?)
		ON CONFLICT(cluster_id, addon_name) DO UPDATE SET version=excluded.version, manifest_url=excluded.manifest_url, manifest_sha256=excluded.manifest_sha256, status='installed', status_message=excluded.status_message, updated_at=excluded.updated_at
	`, addonID, clusterID, entry.Name, entry.Category, entry.Version, entry.ManifestURL, entry.ManifestSHA256, msg, now, now)

	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.addon.install", "k8s_cluster", clusterID, "success", map[string]any{"addon": entry.Name, "version": entry.Version, "sha256": entry.ManifestSHA256, "node": cpName})
	writeJSON(w, http.StatusCreated, K8sClusterAddon{
		ID:            addonID,
		ClusterID:     clusterID,
		AddonName:     entry.Name,
		Category:      entry.Category,
		Version:       entry.Version,
		ManifestURL:   entry.ManifestURL,
		Status:        "installed",
		StatusMessage: msg,
		InstalledAt:   now,
		UpdatedAt:     now,
	})
}

func (s *Server) handleUninstallK8sAddon(w http.ResponseWriter, r *http.Request) {
	clusterID := r.PathValue("id")
	addonName := strings.TrimSpace(r.PathValue("addon"))

	var manifestURL string
	if err := s.db.QueryRow(`SELECT manifest_url FROM k8s_cluster_addons WHERE cluster_id = ? AND addon_name = ?`, clusterID, addonName).Scan(&manifestURL); err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "addon not installed on this cluster")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var name, hostID, project, distro string
	if err := s.db.QueryRow(`SELECT name, host_id, project, distro FROM k8s_managed_clusters WHERE id = ?`, clusterID).Scan(&name, &hostID, &project, &distro); err != nil {
		writeError(w, http.StatusNotFound, "Kubernetes cluster not found")
		return
	}
	if distro != "k3s" {
		writeError(w, http.StatusNotImplemented, "in-guest addon uninstall is only supported for k3s clusters")
		return
	}
	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "host connector unavailable: "+err.Error())
		return
	}
	execConn, ok := conn.(interface {
		ExecCommandCapture(ctx context.Context, project, name string, command []string) (*incus.ExecResult, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "host connector does not support in-guest command execution")
		return
	}

	cpName := name + "-cp-1"
	for _, n := range s.loadK8sNodes(clusterID) {
		if n.Role == "control-plane" {
			cpName = n.InstanceName
			break
		}
	}

	cmd := []string{"/bin/sh", "-c", "k3s kubectl delete -f \"$1\" --ignore-not-found=true", "_", manifestURL}
	res, execErr := execConn.ExecCommandCapture(r.Context(), project, cpName, cmd)
	if execErr != nil || res == nil || res.ReturnCode != 0 {
		detail := ""
		if execErr != nil {
			detail = execErr.Error()
		} else if res != nil {
			detail = fmt.Sprintf("exit code %d: %s", res.ReturnCode, strings.TrimSpace(res.Stderr))
		}
		writeError(w, http.StatusBadGateway, "failed to uninstall addon on "+cpName+": "+detail)
		return
	}

	_, _ = s.db.Exec(`DELETE FROM k8s_cluster_addons WHERE cluster_id = ? AND addon_name = ?`, clusterID, addonName)
	u := auth.UserFromContext(r.Context())
	s.authSvc.RecordAudit(r.Context(), u, "k8s.addon.uninstall", "k8s_cluster", clusterID, "success", map[string]any{"addon": addonName, "node": cpName})
	writeJSON(w, http.StatusOK, map[string]string{"status": "uninstalled", "addon_name": addonName})
}

func addonApplyCommand(manifestURL, digest string) ([]string, error) {
	digest = strings.TrimSpace(strings.ToLower(digest))
	if len(digest) != 64 {
		return nil, fmt.Errorf("manifest digest must be a sha256 hex string")
	}
	for _, c := range digest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil, fmt.Errorf("manifest digest must be hexadecimal")
		}
	}
	script := `set -eu; tmp=$(mktemp); curl -fsSL "$1" -o "$tmp"; echo "$2  $tmp" | sha256sum -c -; k3s kubectl apply -f "$tmp"`
	return []string{"/bin/sh", "-c", script, "_", manifestURL, digest}, nil
}
