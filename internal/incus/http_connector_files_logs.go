package incus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// ListInstanceDirectory lists entries in a guest directory using Incus's native X-Incus-type: directory response.
func (c *HTTPConnector) ListInstanceDirectory(ctx context.Context, project, name, dirPath string) (entries []string, isDir bool, err error) {
	if project == "" {
		project = "default"
	}
	if dirPath == "" {
		dirPath = "/"
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?project=%s&path=%s",
		url.PathEscape(name), url.QueryEscape(project), url.QueryEscape(dirPath))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return nil, false, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, false, fmt.Errorf("incus list dir HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	ftype := strings.ToLower(resp.Header.Get("X-Incus-type"))
	if ftype == "" {
		ftype = strings.ToLower(resp.Header.Get("X-LXD-type"))
	}
	if ftype != "directory" {
		return nil, false, nil
	}
	var env struct {
		Metadata []string `json:"metadata"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, true, err
	}
	return env.Metadata, true, nil
}

// DeleteInstanceFile deletes a file or empty directory inside an instance via DELETE /1.0/instances/{name}/files.
func (c *HTTPConnector) DeleteInstanceFile(ctx context.Context, project, name, filePath string) error {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?project=%s&path=%s",
		url.PathEscape(name), url.QueryEscape(project), url.QueryEscape(filePath))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// ListInstanceLogs lists available Incus/LXC/QEMU log filenames for an instance (GET /1.0/instances/{name}/logs).
func (c *HTTPConnector) ListInstanceLogs(ctx context.Context, project, name string) ([]string, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/instances/%s/logs?project=%s", url.PathEscape(name), url.QueryEscape(project))
	var urls []string
	_, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &urls)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		out = append(out, path.Base(u))
	}
	return out, nil
}

// GetInstanceLogFile fetches the plain-text contents of a specific instance log file (e.g. lxc.log, qemu.log).
func (c *HTTPConnector) GetInstanceLogFile(ctx context.Context, project, name, filename string) (string, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/instances/%s/logs/%s?project=%s",
		url.PathEscape(name), url.PathEscape(filename), url.QueryEscape(project))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("incus log HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	return string(data), err
}

// CloneFromSnapshot creates a new instance directly from an existing instance snapshot (source.type=copy).
func (c *HTTPConnector) CloneFromSnapshot(ctx context.Context, project, sourceInstance, snapshotName, targetName, targetPool string) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	body := map[string]any{
		"name": targetName,
		"source": map[string]any{
			"type":   "copy",
			"source": sourceInstance + "/" + snapshotName,
		},
	}
	if strings.TrimSpace(targetPool) != "" {
		body["devices"] = map[string]map[string]string{
			"root": {"type": "disk", "path": "/", "pool": strings.TrimSpace(targetPool)},
		}
	}
	p := "/1.0/instances?project=" + url.QueryEscape(project)
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// CreateInstanceBackupWithOptions creates an instance backup with configurable compression algorithm and expiry.
func (c *HTTPConnector) CreateInstanceBackupWithOptions(ctx context.Context, project, name, backupName string, instanceOnly, optimized bool, compression string, expiresAt *time.Time) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	body := map[string]any{
		"name":              backupName,
		"instance_only":     instanceOnly,
		"optimized_storage": optimized,
	}
	if compression != "" {
		body["compression_algorithm"] = compression
	}
	if expiresAt != nil {
		body["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	}
	p := fmt.Sprintf("/1.0/instances/%s/backups?project=%s", url.PathEscape(name), url.QueryEscape(project))
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// ImportInstanceBackupStream imports an Incus instance backup archive (.tar.gz/.tar.zst/.tar.xz) directly via POST /1.0/instances.
func (c *HTTPConnector) ImportInstanceBackupStream(ctx context.Context, project, targetName, targetPool string, body io.Reader) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := "/1.0/instances?project=" + url.QueryEscape(project)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	isLXD := strings.Contains(strings.ToLower(c.host.SocketPath), "lxd")
	if strings.TrimSpace(targetName) != "" {
		if isLXD {
			req.Header.Set("X-LXD-name", strings.TrimSpace(targetName))
		} else {
			req.Header.Set("X-Incus-name", strings.TrimSpace(targetName))
			req.Header.Set("X-LXD-name", strings.TrimSpace(targetName))
		}
	}
	if strings.TrimSpace(targetPool) != "" {
		if isLXD {
			req.Header.Set("X-LXD-pool", strings.TrimSpace(targetPool))
		} else {
			req.Header.Set("X-Incus-pool", strings.TrimSpace(targetPool))
			req.Header.Set("X-LXD-pool", strings.TrimSpace(targetPool))
		}
	}
	longClient := &http.Client{Transport: c.client.Transport, Timeout: 0}
	resp, err := longClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("incus import backup HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var env struct {
		Metadata Operation `json:"metadata"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return &env.Metadata, nil
}
