// Package incus — native IncusOS (/os/1.0) API client for mTLS HTTPConnector and DemoConnector simulation.
package incus

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// IncusOSInfo describes a detected IncusOS host environment from GET /os/1.0.
type IncusOSInfo struct {
	IsIncusOS  bool           `json:"is_incus_os"`
	APIVersion string         `json:"api_version,omitempty"`
	OSVersion  string         `json:"os_version,omitempty"`
	Channel    string         `json:"channel,omitempty"`
	Raw        map[string]any `json:"raw,omitempty"`
}

// IncusOSApplication represents a systemd-sysext application managed by incus-osd (/os/1.0/applications).
type IncusOSApplication struct {
	Name        string         `json:"name"`
	Version     string         `json:"version,omitempty"`
	Status      string         `json:"status,omitempty"`
	Initialized bool           `json:"initialized,omitempty"`
	Config      map[string]any `json:"config,omitempty"`
	State       map[string]any `json:"state,omitempty"`
}

// IncusOSClient is implemented by connectors capable of talking to the IncusOS /os/1.0 REST API.
type IncusOSClient interface {
	DetectIncusOS(ctx context.Context) (*IncusOSInfo, error)
	GetIncusOSUpdate(ctx context.Context) (map[string]any, error)
	TriggerIncusOSUpdateCheck(ctx context.Context) (map[string]any, error)
	GetIncusOSNetwork(ctx context.Context) (map[string]any, error)
	UpdateIncusOSNetwork(ctx context.Context, cfg map[string]any) error
	GetIncusOSStorage(ctx context.Context) (map[string]any, error)
	GetIncusOSSecurity(ctx context.Context) (map[string]any, error)
	GetIncusOSLogging(ctx context.Context) (map[string]any, error)
	UpdateIncusOSLogging(ctx context.Context, cfg map[string]any) error
	ListIncusOSApplications(ctx context.Context) ([]IncusOSApplication, error)
	IncusOSApplicationAction(ctx context.Context, name, action string) error
	IncusOSPowerAction(ctx context.Context, action string) error
}

// --- Real HTTPConnector implementation (proxies /os/1.0/... over mTLS :8443) ---

func (c *HTTPConnector) DetectIncusOS(ctx context.Context) (*IncusOSInfo, error) {
	var raw map[string]any
	if _, _, err := c.doJSON(ctx, "GET", "/os/1.0", nil, "", &raw); err != nil {
		return &IncusOSInfo{IsIncusOS: false}, nil
	}
	info := &IncusOSInfo{
		IsIncusOS:  true,
		APIVersion: "1.0",
		Raw:        raw,
	}
	if env, ok := raw["environment"].(map[string]any); ok {
		if v, ok := env["os_version"].(string); ok {
			info.OSVersion = v
		}
	}
	if v, ok := raw["api_version"].(string); ok && v != "" {
		info.APIVersion = v
	}
	return info, nil
}

func (c *HTTPConnector) GetIncusOSUpdate(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "GET", "/os/1.0/system/update", nil, "", &out)
	return out, err
}

func (c *HTTPConnector) TriggerIncusOSUpdateCheck(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "POST", "/os/1.0/system/update/:check", map[string]any{}, "", &out)
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{"status": "check_triggered"}
	}
	return out, nil
}

func (c *HTTPConnector) GetIncusOSNetwork(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "GET", "/os/1.0/system/network", nil, "", &out)
	return out, err
}

func (c *HTTPConnector) UpdateIncusOSNetwork(ctx context.Context, cfg map[string]any) error {
	_, _, err := c.doJSON(ctx, "PUT", "/os/1.0/system/network", cfg, "", nil)
	return err
}

func (c *HTTPConnector) GetIncusOSStorage(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "GET", "/os/1.0/system/storage", nil, "", &out)
	return out, err
}

func (c *HTTPConnector) GetIncusOSSecurity(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "GET", "/os/1.0/system/security", nil, "", &out)
	return out, err
}

func (c *HTTPConnector) GetIncusOSLogging(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, "GET", "/os/1.0/system/logging", nil, "", &out)
	return out, err
}

func (c *HTTPConnector) UpdateIncusOSLogging(ctx context.Context, cfg map[string]any) error {
	_, _, err := c.doJSON(ctx, "PUT", "/os/1.0/system/logging", cfg, "", nil)
	return err
}

func (c *HTTPConnector) ListIncusOSApplications(ctx context.Context) ([]IncusOSApplication, error) {
	var urls []string
	if _, _, err := c.doJSON(ctx, "GET", "/os/1.0/applications", nil, "", &urls); err != nil {
		return nil, err
	}
	out := make([]IncusOSApplication, 0, len(urls))
	for _, u := range urls {
		parts := strings.Split(strings.TrimRight(u, "/"), "/")
		name := parts[len(parts)-1]
		if name == "" {
			continue
		}
		var detail map[string]any
		app := IncusOSApplication{Name: name, Status: "running"}
		if _, _, err := c.doJSON(ctx, "GET", "/os/1.0/applications/"+url.PathEscape(name), nil, "", &detail); err == nil && detail != nil {
			if st, ok := detail["state"].(map[string]any); ok {
				app.State = st
				if v, ok := st["version"].(string); ok {
					app.Version = v
				}
				if b, ok := st["initialized"].(bool); ok {
					app.Initialized = b
				}
			}
			if cfg, ok := detail["config"].(map[string]any); ok {
				app.Config = cfg
			}
		}
		out = append(out, app)
	}
	return out, nil
}

func (c *HTTPConnector) IncusOSApplicationAction(ctx context.Context, name, action string) error {
	switch action {
	case "restart", "check-update", "backup", "start":
	default:
		return fmt.Errorf("unsupported IncusOS application action %q", action)
	}
	_, _, err := c.doJSON(ctx, "POST", fmt.Sprintf("/os/1.0/applications/%s/:%s", url.PathEscape(name), action), map[string]any{}, "", nil)
	return err
}

func (c *HTTPConnector) IncusOSPowerAction(ctx context.Context, action string) error {
	switch action {
	case "reboot", "poweroff":
	default:
		return fmt.Errorf("unsupported IncusOS power action %q", action)
	}
	_, _, err := c.doJSON(ctx, "POST", "/os/1.0/system/:"+action, map[string]any{}, "", nil)
	return err
}

// --- DemoConnector IncusOS Simulation ---

func (d *DemoConnector) initIncusOSDemoState() {
	d.incusOSUpdate = map[string]any{
		"config": map[string]any{
			"channel":           "stable",
			"check_frequency":   "6h",
			"auto_reboot":       false,
			"maintenance_window": "Sun 03:00-05:00 UTC",
		},
		"state": map[string]any{
			"running_version": "20260415.1",
			"active_slot":     "A",
			"standby_slot":    "B (20260401.0)",
			"status":          "up-to-date",
			"last_check":      time.Now().UTC().Add(-42 * time.Minute).Format(time.RFC3339),
			"needs_reboot":    false,
		},
	}
	d.incusOSLogging = map[string]any{
		"config": map[string]any{
			"syslog": map[string]any{
				"address":    "",
				"protocol":   "tls",
				"log_level":  "info",
				"facility":   "daemon",
			},
		},
	}
	d.incusOSNetwork = map[string]any{
		"config": map[string]any{
			"dns": map[string]any{
				"hostname":    d.hostName,
				"nameservers": []string{"1.1.1.1", "9.9.9.9"},
			},
			"time": map[string]any{
				"ntp_servers": []string{"time.cloudflare.com", "pool.ntp.org"},
				"timezone":    "UTC",
			},
			"interfaces": []map[string]any{
				{"name": "enp1s0", "role": "management", "addresses": []string{d.subnetBase + ".254/24"}, "vlan_aware": true, "lldp": true},
				{"name": "bond0", "role": "cluster+storage", "mode": "802.3ad", "members": []string{"enp2s0", "enp3s0"}},
			},
		},
	}
	d.incusOSApps = []IncusOSApplication{
		{Name: "incus", Version: "7.0.2", Status: "running", Initialized: true, Config: map[string]any{"auto_start": true}},
		{Name: "tailscale", Version: "1.82.0", Status: "running", Initialized: true, Config: map[string]any{"accept_routes": false}},
		{Name: "ceph", Version: "19.2.1", Status: "stopped", Initialized: false, Config: map[string]any{"enabled": false}},
	}
}

func (d *DemoConnector) DetectIncusOS(_ context.Context) (*IncusOSInfo, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return &IncusOSInfo{IsIncusOS: false}, nil
	}
	return &IncusOSInfo{
		IsIncusOS:  true,
		APIVersion: "1.0",
		OSVersion:  "20260415.1",
		Channel:    "stable",
	}, nil
}

func (d *DemoConnector) GetIncusOSUpdate(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	return d.incusOSUpdate, nil
}

func (d *DemoConnector) TriggerIncusOSUpdateCheck(_ context.Context) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	if st, ok := d.incusOSUpdate["state"].(map[string]any); ok {
		st["last_check"] = time.Now().UTC().Format(time.RFC3339)
		st["status"] = "up-to-date"
	}
	return map[string]any{"status": "checked", "checked_at": time.Now().UTC().Format(time.RFC3339)}, nil
}

func (d *DemoConnector) GetIncusOSNetwork(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	return d.incusOSNetwork, nil
}

func (d *DemoConnector) UpdateIncusOSNetwork(_ context.Context, cfg map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.demoOS != "incusos" {
		return errors.New("host is not running IncusOS")
	}
	d.incusOSNetwork = cfg
	return nil
}

func (d *DemoConnector) GetIncusOSStorage(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	return map[string]any{
		"state": map[string]any{
			"pools": []map[string]any{
				{"name": "local", "type": "zfs", "raid": "mirror", "devices": []string{"/dev/nvme0n1", "/dev/nvme1n1"}, "encryption": "tpm2-luks+zfs", "health": "ONLINE"},
			},
			"fabrics": map[string]any{
				"iscsi": false, "nvme_tcp": true, "fibre_channel": false, "multipath": true,
			},
		},
	}, nil
}

func (d *DemoConnector) GetIncusOSSecurity(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	return map[string]any{
		"state": map[string]any{
			"immutable_root":      true,
			"ssh_enabled":         false,
			"secure_boot_enabled": true,
			"tpm2_present":        true,
			"tpm2_status":         "PCR7 + LUKS sealed",
			"encryption_mode":     "TPM2 + Recovery Key",
			"recovery_keys_count": 2,
			"tls_min_version":     "TLS 1.3",
		},
	}, nil
}

func (d *DemoConnector) GetIncusOSLogging(_ context.Context) (map[string]any, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	return d.incusOSLogging, nil
}

func (d *DemoConnector) UpdateIncusOSLogging(_ context.Context, cfg map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.demoOS != "incusos" {
		return errors.New("host is not running IncusOS")
	}
	d.incusOSLogging = cfg
	return nil
}

func (d *DemoConnector) ListIncusOSApplications(_ context.Context) ([]IncusOSApplication, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.demoOS != "incusos" {
		return nil, errors.New("host is not running IncusOS")
	}
	out := make([]IncusOSApplication, len(d.incusOSApps))
	copy(out, d.incusOSApps)
	return out, nil
}

func (d *DemoConnector) IncusOSApplicationAction(_ context.Context, name, action string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.demoOS != "incusos" {
		return errors.New("host is not running IncusOS")
	}
	for i := range d.incusOSApps {
		if d.incusOSApps[i].Name == name {
			if action == "start" || action == "restart" {
				d.incusOSApps[i].Status = "running"
				d.incusOSApps[i].Initialized = true
			}
			return nil
		}
	}
	return fmt.Errorf("application %q not found", name)
}

func (d *DemoConnector) IncusOSPowerAction(_ context.Context, action string) error {
	if d.demoOS != "incusos" {
		return errors.New("host is not running IncusOS")
	}
	if action != "reboot" && action != "poweroff" {
		return fmt.Errorf("unsupported action %q", action)
	}
	return nil
}
