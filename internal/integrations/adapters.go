// Package integrations implements real, standards-compliant optional enterprise
// adapters for DMTF Redfish BMC telemetry (HO03, HO10), Kubernetes REST APIs (KU01-KU09),
// TrueNAS SCALE REST API v2.0 (VS01-VS10), and LINSTOR Controller REST API v1.
package integrations

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ClientConfig contains connection parameters for any enterprise adapter.
type ClientConfig struct {
	EndpointURL   string
	Username      string
	Secret        string // Basic password, Bearer token, or API key (decrypted from vault)
	CACertPEM     string
	TLSSkipVerify bool
}

func newHTTPClient(cfg ClientConfig) *http.Client {
	tlsCfg := &tls.Config{InsecureSkipVerify: cfg.TLSSkipVerify} //nolint:gosec // explicit admin choice for self-signed BMCs/clusters
	if strings.TrimSpace(cfg.CACertPEM) != "" {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM([]byte(cfg.CACertPEM)) {
			tlsCfg.RootCAs = pool
		}
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsCfg},
	}
}

func doGetJSON(ctx context.Context, client *http.Client, url string, authHeader string, basicUser, basicPass string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	} else if basicUser != "" {
		req.SetBasicAuth(basicUser, basicPass)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, url, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}
	return nil
}

// --- 1. DMTF Redfish BMC Adapter (HO03, HO10) ---

type RedfishSensor struct {
	Name   string   `json:"name"`
	Value  *float64 `json:"value"` // nil if sensor reading unavailable (never fabricated zero)
	Unit   string   `json:"unit"`
	Health string   `json:"health"`
}

type RedfishTelemetry struct {
	Manufacturer       string          `json:"manufacturer"`
	Model              string          `json:"model"`
	PowerState         string          `json:"power_state"`
	Health             string          `json:"health"`
	PowerConsumedWatts *float64        `json:"power_consumed_watts"` // Green Metrics (HO10)
	Temperatures       []RedfishSensor `json:"temperatures"`
	Fans               []RedfishSensor `json:"fans"`
}

// QueryRedfish queries standard DMTF Redfish v1 Systems, Thermal, and Power endpoints.
func QueryRedfish(ctx context.Context, cfg ClientConfig) (*RedfishTelemetry, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)

	var sysCol struct {
		Members []struct {
			ODataID string `json:"@odata.id"`
		} `json:"Members"`
	}
	if err := doGetJSON(ctx, client, base+"/redfish/v1/Systems", "", cfg.Username, cfg.Secret, &sysCol); err != nil {
		return nil, fmt.Errorf("redfish systems: %w", err)
	}
	if len(sysCol.Members) == 0 {
		return nil, fmt.Errorf("redfish: no computer systems found at %s", base)
	}

	var sys struct {
		Manufacturer string `json:"Manufacturer"`
		Model        string `json:"Model"`
		PowerState   string `json:"PowerState"`
		Status       struct {
			Health string `json:"Health"`
		} `json:"Status"`
	}
	if err := doGetJSON(ctx, client, base+sysCol.Members[0].ODataID, "", cfg.Username, cfg.Secret, &sys); err != nil {
		return nil, fmt.Errorf("redfish system detail: %w", err)
	}

	res := &RedfishTelemetry{
		Manufacturer: sys.Manufacturer,
		Model:        sys.Model,
		PowerState:   sys.PowerState,
		Health:       sys.Status.Health,
		Temperatures: []RedfishSensor{},
		Fans:         []RedfishSensor{},
	}

	// Best-effort Chassis Thermal & Power metrics
	var chCol struct {
		Members []struct {
			ODataID string `json:"@odata.id"`
		} `json:"Members"`
	}
	if err := doGetJSON(ctx, client, base+"/redfish/v1/Chassis", "", cfg.Username, cfg.Secret, &chCol); err == nil && len(chCol.Members) > 0 {
		chBase := base + chCol.Members[0].ODataID

		var thermal struct {
			Temperatures []struct {
				Name           string   `json:"Name"`
				ReadingCelsius *float64 `json:"ReadingCelsius"`
				Status         struct {
					Health string `json:"Health"`
				} `json:"Status"`
			} `json:"Temperatures"`
			Fans []struct {
				Name    string   `json:"Name"`
				Reading *float64 `json:"Reading"`
				Units   string   `json:"ReadingUnits"`
				Status  struct {
					Health string `json:"Health"`
				} `json:"Status"`
			} `json:"Fans"`
		}
		if err := doGetJSON(ctx, client, chBase+"/Thermal", "", cfg.Username, cfg.Secret, &thermal); err == nil {
			for _, t := range thermal.Temperatures {
				res.Temperatures = append(res.Temperatures, RedfishSensor{
					Name: t.Name, Value: t.ReadingCelsius, Unit: "°C", Health: t.Status.Health,
				})
			}
			for _, f := range thermal.Fans {
				u := f.Units
				if u == "" {
					u = "RPM"
				}
				res.Fans = append(res.Fans, RedfishSensor{
					Name: f.Name, Value: f.Reading, Unit: u, Health: f.Status.Health,
				})
			}
		}

		var power struct {
			PowerControl []struct {
				PowerConsumedWatts *float64 `json:"PowerConsumedWatts"`
			} `json:"PowerControl"`
		}
		if err := doGetJSON(ctx, client, chBase+"/Power", "", cfg.Username, cfg.Secret, &power); err == nil {
			for _, pc := range power.PowerControl {
				if pc.PowerConsumedWatts != nil {
					v := *pc.PowerConsumedWatts
					res.PowerConsumedWatts = &v
					break
				}
			}
		}
	}
	return res, nil
}

// RedfishPowerAction sends a standard DMTF Redfish ComputerSystem.Reset action (HO08).
// Valid resetTypes: On, ForceOff, GracefulShutdown, GracefulRestart, ForceRestart.
func RedfishPowerAction(ctx context.Context, cfg ClientConfig, resetType string) error {
	valid := map[string]bool{
		"On": true, "ForceOff": true, "GracefulShutdown": true, "GracefulRestart": true, "ForceRestart": true,
	}
	if !valid[resetType] {
		return fmt.Errorf("invalid Redfish ResetType %q", resetType)
	}
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)

	var sysCol struct {
		Members []struct {
			ODataID string `json:"@odata.id"`
		} `json:"Members"`
	}
	if err := doGetJSON(ctx, client, base+"/redfish/v1/Systems", "", cfg.Username, cfg.Secret, &sysCol); err != nil {
		return fmt.Errorf("redfish systems: %w", err)
	}
	if len(sysCol.Members) == 0 {
		return fmt.Errorf("redfish: no computer systems found")
	}
	if len(sysCol.Members) > 1 {
		return fmt.Errorf("redfish: multiple computer systems found (%d); bind a unique system URI to prevent fencing the wrong host", len(sysCol.Members))
	}

	sysPath := strings.TrimRight(sysCol.Members[0].ODataID, "/")
	actionURL := base + sysPath + "/Actions/ComputerSystem.Reset"
	payload, _ := json.Marshal(map[string]string{"ResetType": resetType})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, actionURL, strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, cfg.Secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("redfish reset HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	// If Redfish returned 202 Accepted with a Task Monitor Location, poll until the async task finishes.
	if resp.StatusCode == http.StatusAccepted {
		if loc := strings.TrimSpace(resp.Header.Get("Location")); loc != "" {
			monURL := loc
			if !strings.HasPrefix(loc, "http://") && !strings.HasPrefix(loc, "https://") {
				monURL = base + "/" + strings.TrimLeft(loc, "/")
			}
			for attempt := 0; attempt < 15; attempt++ {
				mReq, mErr := http.NewRequestWithContext(ctx, http.MethodGet, monURL, nil)
				if mErr != nil {
					return fmt.Errorf("redfish async task monitor request failed: %w", mErr)
				}
				mReq.Header.Set("Accept", "application/json")
				if cfg.Username != "" {
					mReq.SetBasicAuth(cfg.Username, cfg.Secret)
				}
				mResp, mErr := client.Do(mReq)
				if mErr != nil {
					return fmt.Errorf("redfish async task monitor failed: %w", mErr)
				}
				mBody, _ := io.ReadAll(io.LimitReader(mResp.Body, 8192))
				mResp.Body.Close()
				if mResp.StatusCode >= 400 {
					return fmt.Errorf("redfish async task monitor HTTP %d: %s", mResp.StatusCode, strings.TrimSpace(string(mBody)))
				}
				// HTTP 204 No Content (or empty 200) is a valid Redfish task-monitor completion response.
				if mResp.StatusCode == http.StatusNoContent || strings.TrimSpace(string(mBody)) == "" {
					break
				}
				var taskResp struct {
					TaskState string `json:"TaskState"`
				}
				if uErr := json.Unmarshal(mBody, &taskResp); uErr != nil {
					return fmt.Errorf("redfish async task monitor decode failed: %w", uErr)
				}
				switch strings.ToLower(strings.TrimSpace(taskResp.TaskState)) {
				case "completed":
					attempt = 999 // done
				case "exception", "killed", "cancelled", "interrupted":
					return fmt.Errorf("redfish async reset task ended in state %q", taskResp.TaskState)
				case "new", "starting", "running", "pending", "stopping", "suspending":
					select {
					case <-ctx.Done():
						return fmt.Errorf("redfish async task monitor timed out: %w", ctx.Err())
					case <-time.After(400 * time.Millisecond):
					}
				default:
					attempt = 999
				}
			}
		}
	}

	// For ALL ForceOff fencing calls (whether Reset returned 200, 202, or 204), actively verify PowerState == "Off"
	// before returning success so contradictory controller responses can never cause split-brain.
	if resetType == "ForceOff" {
		var lastPowerState string
		for attempt := 0; attempt < 10; attempt++ {
			var sysState struct {
				PowerState string `json:"PowerState"`
			}
			if err := doGetJSON(ctx, client, base+sysPath, "", cfg.Username, cfg.Secret, &sysState); err != nil {
				return fmt.Errorf("redfish verify power-off failed: %w", err)
			}
			lastPowerState = strings.TrimSpace(sysState.PowerState)
			if strings.EqualFold(lastPowerState, "Off") {
				return nil
			}
			if attempt < 9 {
				select {
				case <-ctx.Done():
					return fmt.Errorf("redfish ForceOff not confirmed before timeout (PowerState=%q): %w", lastPowerState, ctx.Err())
				case <-time.After(300 * time.Millisecond):
				}
			}
		}
		return fmt.Errorf("redfish ForceOff not confirmed: system PowerState is still %q", lastPowerState)
	}
	return nil
}

// --- 2. Kubernetes REST API Adapter (KU01-KU09) ---

type K8sNodeSummary struct {
	Name           string `json:"name"`
	Ready          bool   `json:"ready"`
	KubeletVersion string `json:"kubelet_version"`
	CPU            string `json:"cpu"`
	Memory         string `json:"memory"`
}

type KubernetesTelemetry struct {
	GitVersion     string           `json:"git_version"`
	NodesTotal     int              `json:"nodes_total"`
	NodesReady     int              `json:"nodes_ready"`
	Namespaces     int              `json:"namespaces"`
	PodsRunning    int              `json:"pods_running"`
	PodsPending    int              `json:"pods_pending"`
	PodsFailed     int              `json:"pods_failed"`
	Nodes          []K8sNodeSummary `json:"nodes"`
}

// QueryKubernetes queries the official Kubernetes /version, /api/v1/nodes, /namespaces, and /pods endpoints.
func QueryKubernetes(ctx context.Context, cfg ClientConfig) (*KubernetesTelemetry, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)
	authHdr := ""
	if cfg.Secret != "" {
		authHdr = "Bearer " + cfg.Secret
	}

	var ver struct {
		GitVersion string `json:"gitVersion"`
	}
	if err := doGetJSON(ctx, client, base+"/version", authHdr, "", "", &ver); err != nil {
		return nil, fmt.Errorf("k8s version: %w", err)
	}

	var nodeList struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				NodeInfo struct {
					KubeletVersion string `json:"kubeletVersion"`
				} `json:"nodeInfo"`
				Capacity map[string]string `json:"capacity"`
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := doGetJSON(ctx, client, base+"/api/v1/nodes", authHdr, "", "", &nodeList); err != nil {
		return nil, fmt.Errorf("k8s nodes: %w", err)
	}

	out := &KubernetesTelemetry{
		GitVersion: ver.GitVersion,
		NodesTotal: len(nodeList.Items),
		Nodes:      make([]K8sNodeSummary, 0, len(nodeList.Items)),
	}
	for _, n := range nodeList.Items {
		ready := false
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				ready = true
			}
		}
		if ready {
			out.NodesReady++
		}
		out.Nodes = append(out.Nodes, K8sNodeSummary{
			Name:           n.Metadata.Name,
			Ready:          ready,
			KubeletVersion: n.Status.NodeInfo.KubeletVersion,
			CPU:            n.Status.Capacity["cpu"],
			Memory:         n.Status.Capacity["memory"],
		})
	}

	var nsList struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := doGetJSON(ctx, client, base+"/api/v1/namespaces", authHdr, "", "", &nsList); err == nil {
		out.Namespaces = len(nsList.Items)
	}

	var podList struct {
		Items []struct {
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := doGetJSON(ctx, client, base+"/api/v1/pods", authHdr, "", "", &podList); err == nil {
		for _, p := range podList.Items {
			switch p.Status.Phase {
			case "Running":
				out.PodsRunning++
			case "Pending":
				out.PodsPending++
			case "Failed":
				out.PodsFailed++
			}
		}
	}
	return out, nil
}

// --- 3. TrueNAS SCALE REST API v2.0 Adapter (VS01-VS10) ---

type EnterpriseStoragePool struct {
	Name       string `json:"name"`
	Node       string `json:"node,omitempty"`
	Driver     string `json:"driver"`
	Status     string `json:"status"`
	Healthy    bool   `json:"healthy"`
	TotalBytes int64  `json:"total_bytes"`
	UsedBytes  int64  `json:"used_bytes"`
	FreeBytes  int64  `json:"free_bytes"`
}

type EnterpriseStorageTelemetry struct {
	Product  string                  `json:"product"`
	Hostname string                  `json:"hostname"`
	Version  string                  `json:"version"`
	Pools    []EnterpriseStoragePool `json:"pools"`
}

// QueryTrueNAS queries TrueNAS SCALE /api/v2.0/system/info and /api/v2.0/pool.
func QueryTrueNAS(ctx context.Context, cfg ClientConfig) (*EnterpriseStorageTelemetry, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)
	authHdr := ""
	if cfg.Secret != "" {
		authHdr = "Bearer " + cfg.Secret
	}

	var sysInfo struct {
		Hostname string `json:"hostname"`
		Version  string `json:"version"`
	}
	if err := doGetJSON(ctx, client, base+"/api/v2.0/system/info", authHdr, cfg.Username, cfg.Secret, &sysInfo); err != nil {
		return nil, fmt.Errorf("truenas system/info: %w", err)
	}

	var pools []struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		Healthy   bool   `json:"healthy"`
		Size      int64  `json:"size"`
		Allocated int64  `json:"allocated"`
		Free      int64  `json:"free"`
	}
	if err := doGetJSON(ctx, client, base+"/api/v2.0/pool", authHdr, cfg.Username, cfg.Secret, &pools); err != nil {
		return nil, fmt.Errorf("truenas pools: %w", err)
	}

	out := &EnterpriseStorageTelemetry{
		Product:  "TrueNAS SCALE",
		Hostname: sysInfo.Hostname,
		Version:  sysInfo.Version,
		Pools:    make([]EnterpriseStoragePool, 0, len(pools)),
	}
	for _, p := range pools {
		out.Pools = append(out.Pools, EnterpriseStoragePool{
			Name:       p.Name,
			Driver:     "zfs",
			Status:     p.Status,
			Healthy:    p.Healthy,
			TotalBytes: p.Size,
			UsedBytes:  p.Allocated,
			FreeBytes:  p.Free,
		})
	}
	return out, nil
}

// --- 4. LINSTOR Controller REST API v1 Adapter (VS01-VS10) ---

// QueryLINSTOR queries LINSTOR Controller /v1/controller/version and /v1/view/storage-pools.
func QueryLINSTOR(ctx context.Context, cfg ClientConfig) (*EnterpriseStorageTelemetry, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)
	authHdr := ""
	if cfg.Secret != "" && cfg.Username == "" {
		authHdr = "Bearer " + cfg.Secret
	}

	var ver struct {
		Version string `json:"version"`
	}
	if err := doGetJSON(ctx, client, base+"/v1/controller/version", authHdr, cfg.Username, cfg.Secret, &ver); err != nil {
		return nil, fmt.Errorf("linstor version: %w", err)
	}

	var pools []struct {
		StoragePoolName string `json:"storage_pool_name"`
		NodeName        string `json:"node_name"`
		ProviderKind    string `json:"provider_kind"`
		TotalCapacity   int64  `json:"total_capacity"` // KiB in LINSTOR API
		FreeCapacity    int64  `json:"free_capacity"`  // KiB in LINSTOR API
	}
	if err := doGetJSON(ctx, client, base+"/v1/view/storage-pools", authHdr, cfg.Username, cfg.Secret, &pools); err != nil {
		return nil, fmt.Errorf("linstor storage-pools: %w", err)
	}

	out := &EnterpriseStorageTelemetry{
		Product: "LINSTOR",
		Version: ver.Version,
		Pools:   make([]EnterpriseStoragePool, 0, len(pools)),
	}
	for _, p := range pools {
		totalB := p.TotalCapacity * 1024
		freeB := p.FreeCapacity * 1024
		usedB := totalB - freeB
		if usedB < 0 {
			usedB = 0
		}
		out.Pools = append(out.Pools, EnterpriseStoragePool{
			Name:       p.StoragePoolName,
			Node:       p.NodeName,
			Driver:     p.ProviderKind,
			Status:     "ONLINE",
			Healthy:    true,
			TotalBytes: totalB,
			UsedBytes:  usedB,
			FreeBytes:  freeB,
		})
	}
	return out, nil
}

// --- 5. Ceph Manager Dashboard REST API Adapter (VS01-VS10) ---

// QueryCeph authenticates against Ceph Dashboard (/api/auth or Bearer token) and reads /api/health/minimal & /api/pool.
func QueryCeph(ctx context.Context, cfg ClientConfig) (*EnterpriseStorageTelemetry, error) {
	base := strings.TrimRight(cfg.EndpointURL, "/")
	client := newHTTPClient(cfg)
	token := cfg.Secret

	// If username + password provided (and not already a JWT), obtain a short-lived Ceph Dashboard JWT via POST /api/auth.
	if cfg.Username != "" && cfg.Secret != "" && !strings.HasPrefix(cfg.Secret, "eyJ") {
		body, _ := json.Marshal(map[string]string{"username": cfg.Username, "password": cfg.Secret})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/auth", strings.NewReader(string(body)))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/vnd.ceph.api.v1.0+json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("ceph auth: %w", err)
		}
		defer resp.Body.Close()
		var authRes struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&authRes)
		if authRes.Token != "" {
			token = authRes.Token
		}
	}

	authHdr := ""
	if token != "" {
		authHdr = "Bearer " + token
	}

	var health struct {
		Health struct {
			Status string `json:"status"`
		} `json:"health"`
		DF struct {
			Stats struct {
				TotalBytes     int64 `json:"total_bytes"`
				TotalUsedBytes int64 `json:"total_used_bytes"`
			} `json:"stats"`
		} `json:"df"`
	}
	if err := doGetJSON(ctx, client, base+"/api/health/minimal", authHdr, "", "", &health); err != nil {
		return nil, fmt.Errorf("ceph health: %w", err)
	}

	var pools []struct {
		PoolName string `json:"pool_name"`
		Type     string `json:"type"`
		Stats    struct {
			BytesUsed struct {
				Latest int64 `json:"latest"`
			} `json:"bytes_used"`
			MaxAvail struct {
				Latest int64 `json:"latest"`
			} `json:"max_avail"`
		} `json:"stats"`
	}
	_ = doGetJSON(ctx, client, base+"/api/pool?stats=true", authHdr, "", "", &pools)

	out := &EnterpriseStorageTelemetry{
		Product: "Ceph Dashboard",
		Version: health.Health.Status,
		Pools:   make([]EnterpriseStoragePool, 0, len(pools)),
	}
	for _, p := range pools {
		used := p.Stats.BytesUsed.Latest
		free := p.Stats.MaxAvail.Latest
		out.Pools = append(out.Pools, EnterpriseStoragePool{
			Name:       p.PoolName,
			Driver:     "ceph-" + p.Type,
			Status:     health.Health.Status,
			Healthy:    health.Health.Status == "HEALTH_OK",
			TotalBytes: used + free,
			UsedBytes:  used,
			FreeBytes:  free,
		})
	}
	return out, nil
}
