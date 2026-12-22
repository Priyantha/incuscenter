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
	return c.ImportInstanceBackupStreamWithOptions(ctx, project, targetName, targetPool, false, body)
}

// ImportInstanceBackupStreamWithOptions imports an instance backup archive with optional Incus 7.8
// backup_import_copy semantics (X-Incus-copy: true), which resets volatile.uuid and MAC addresses so
// a test-restore or clone can coexist alongside the original instance.
func (c *HTTPConnector) ImportInstanceBackupStreamWithOptions(ctx context.Context, project, targetName, targetPool string, asCopy bool, body io.Reader) (*Operation, error) {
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
	if asCopy && !isLXD {
		req.Header.Set("X-Incus-copy", "true")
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

// StorageVolumeSnapshotState represents the Incus 7.8 storage_volume_snapshot_state response.
type StorageVolumeSnapshotState struct {
	Usage struct {
		Total int64 `json:"total"`
	} `json:"usage"`
}

// GetStorageVolumeSnapshotState queries the actual disk usage of a custom storage volume snapshot (Incus 7.8).
func (c *HTTPConnector) GetStorageVolumeSnapshotState(ctx context.Context, project, pool, volType, volume, snapshot string) (*StorageVolumeSnapshotState, error) {
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/snapshots/%s/state",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume), url.PathEscape(snapshot))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	var state StorageVolumeSnapshotState
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// RepairInstance invokes an Incus 7.8 low-level instance repair action (discard-bitmaps, rebuild-config-volume, rebuild-nvram).
func (c *HTTPConnector) RepairInstance(ctx context.Context, project, name, action string) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s/debug/repair", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, map[string]string{"action": action}, "", nil)
	return op, err
}

// InstanceFileInfo holds metadata returned by HEAD /1.0/instances/{name}/files (Incus 7.8 file info).
type InstanceFileInfo struct {
	Path string `json:"path"`
	Type string `json:"type"`
	UID  string `json:"uid"`
	GID  string `json:"gid"`
	Mode string `json:"mode"`
	Size int64  `json:"size"`
}

// GetInstanceFileInfo performs a HEAD request on /1.0/instances/{name}/files to inspect
// type, ownership, mode, and size without downloading the file payload.
func (c *HTTPConnector) GetInstanceFileInfo(ctx context.Context, project, name, filePath string) (*InstanceFileInfo, error) {
	p := fmt.Sprintf("/1.0/instances/%s/files?path=%s", url.PathEscape(name), url.QueryEscape(filePath))
	if project != "" {
		p += "&project=" + url.QueryEscape(project)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.baseURL+p, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("file info HTTP %d", resp.StatusCode)
	}
	fileType := resp.Header.Get("X-Incus-type")
	if fileType == "" {
		fileType = resp.Header.Get("X-LXD-type")
	}
	uid := resp.Header.Get("X-Incus-uid")
	if uid == "" {
		uid = resp.Header.Get("X-LXD-uid")
	}
	gid := resp.Header.Get("X-Incus-gid")
	if gid == "" {
		gid = resp.Header.Get("X-LXD-gid")
	}
	mode := resp.Header.Get("X-Incus-mode")
	if mode == "" {
		mode = resp.Header.Get("X-LXD-mode")
	}
	return &InstanceFileInfo{
		Path: filePath,
		Type: fileType,
		UID:  uid,
		GID:  gid,
		Mode: mode,
		Size: resp.ContentLength,
	}, nil
}

// GetDebugLocks queries Incus 7.8's /internal/debug/locks endpoint for active daemon lock diagnostics.
func (c *HTTPConnector) GetDebugLocks(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/internal/debug/locks", nil)
	if err != nil {
		return "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("debug locks HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return string(raw), nil
}

// PatchProject merges only the specified config keys (and optional description) into an Incus project
// via PATCH /1.0/projects/{name}, preserving all existing project limits and restrictions.
func (c *HTTPConnector) PatchProject(ctx context.Context, name string, description *string, config map[string]string) error {
	body := map[string]any{}
	if description != nil {
		body["description"] = *description
	}
	if len(config) > 0 {
		body["config"] = config
	}
	_, _, err := c.doJSON(ctx, http.MethodPatch, "/1.0/projects/"+url.PathEscape(name), body, "", nil)
	return err
}

// ReadInstanceFileBounded reads a file from an instance up to maxBytes.
// If the file exceeds maxBytes, it returns (nil, true, nil) so callers can fail closed (HTTP 413)
// instead of silently truncating the payload.
func (c *HTTPConnector) ReadInstanceFileBounded(ctx context.Context, project, name, filePath string, maxBytes int64) ([]byte, bool, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?project=%s&path=%s",
		url.PathEscape(name), url.QueryEscape(project), url.QueryEscape(filePath))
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
		return nil, false, fmt.Errorf("incus read file HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if resp.ContentLength > maxBytes {
		return nil, true, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	return data, false, nil
}

// GetVolumeFileInfo performs a HEAD request on /1.0/storage-pools/{pool}/volumes/{type}/{volume}/files
// to inspect metadata (type, UID, GID, mode, size) without downloading file contents (Incus 7.8 #7).
func (c *HTTPConnector) GetVolumeFileInfo(ctx context.Context, project, pool, volType, volume, filePath string) (*InstanceFileInfo, error) {
	if project == "" {
		project = "default"
	}
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/files?project=%s&path=%s",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume),
		url.QueryEscape(project), url.QueryEscape(filePath))
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.baseURL+p, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("volume file info HTTP %d", resp.StatusCode)
	}
	fileType := resp.Header.Get("X-Incus-type")
	if fileType == "" {
		fileType = resp.Header.Get("X-LXD-type")
	}
	uid := resp.Header.Get("X-Incus-uid")
	if uid == "" {
		uid = resp.Header.Get("X-LXD-uid")
	}
	gid := resp.Header.Get("X-Incus-gid")
	if gid == "" {
		gid = resp.Header.Get("X-LXD-gid")
	}
	mode := resp.Header.Get("X-Incus-mode")
	if mode == "" {
		mode = resp.Header.Get("X-LXD-mode")
	}
	return &InstanceFileInfo{
		Path: filePath,
		Type: fileType,
		UID:  uid,
		GID:  gid,
		Mode: mode,
		Size: resp.ContentLength,
	}, nil
}

// ReadVolumeFileBounded reads a file from a custom storage volume up to maxBytes.
// Returns (nil, true, nil) if the file exceeds maxBytes so callers fail closed (HTTP 413).
func (c *HTTPConnector) ReadVolumeFileBounded(ctx context.Context, project, pool, volType, volume, filePath string, maxBytes int64) ([]byte, bool, error) {
	if project == "" {
		project = "default"
	}
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/files?project=%s&path=%s",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume),
		url.QueryEscape(project), url.QueryEscape(filePath))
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
		return nil, false, fmt.Errorf("incus read volume file HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if resp.ContentLength > maxBytes {
		return nil, true, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	return data, false, nil
}

// WriteVolumeFile writes a file into a custom storage volume via POST /1.0/storage-pools/{pool}/volumes/{type}/{volume}/files.
func (c *HTTPConnector) WriteVolumeFile(ctx context.Context, project, pool, volType, volume, filePath string, data []byte, mode string) error {
	if project == "" {
		project = "default"
	}
	if volType == "" {
		volType = "custom"
	}
	if mode == "" {
		mode = "0644"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/files?project=%s&path=%s",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume),
		url.QueryEscape(project), url.QueryEscape(filePath))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Incus-type", "file")
	req.Header.Set("X-Incus-mode", mode)
	req.Header.Set("X-Incus-write", "overwrite")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("incus write volume file HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// ImageAliasSpec represents an alias name and optional description for Incus 7.8 image_import_alias_description.
type ImageAliasSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// UploadImageWithAliases uploads an image archive to POST /1.0/images with Incus 7.8
// X-Incus-aliases header carrying URL-encoded alias and description pairs.
func (c *HTTPConnector) UploadImageWithAliases(ctx context.Context, project string, aliases []ImageAliasSpec, public bool, contentType string, body io.Reader) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	p := "/1.0/images?project=" + url.QueryEscape(project)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	if public {
		req.Header.Set("X-Incus-public", "1")
	}
	if len(aliases) > 0 {
		vals := url.Values{}
		for _, a := range aliases {
			name := strings.TrimSpace(a.Name)
			if name == "" {
				continue
			}
			vals.Add("alias", name)
			vals.Add("description", strings.TrimSpace(a.Description))
		}
		if encoded := vals.Encode(); encoded != "" {
			req.Header.Set("X-Incus-aliases", encoded)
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
		return nil, fmt.Errorf("incus upload image HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var env struct {
		Metadata Operation `json:"metadata"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	return &env.Metadata, nil
}

// WriteInstanceEntry creates a directory or symlink inside an instance (X-Incus-type: directory|symlink).
func (c *HTTPConnector) WriteInstanceEntry(ctx context.Context, project, name, filePath, entryType, content, mode string) error {
	if project == "" {
		project = "default"
	}
	if mode == "" {
		mode = "0755"
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?project=%s&path=%s",
		url.PathEscape(name), url.QueryEscape(project), url.QueryEscape(filePath))
	var body io.Reader
	if content != "" {
		body = strings.NewReader(content)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Incus-type", entryType)
	req.Header.Set("X-Incus-mode", mode)
	req.Header.Set("X-Incus-write", "overwrite")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("incus write instance %s HTTP %d: %s", entryType, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// ListVolumeDirectory lists entries in a custom storage volume directory.
func (c *HTTPConnector) ListVolumeDirectory(ctx context.Context, project, pool, volType, volume, dirPath string) ([]string, bool, error) {
	if project == "" {
		project = "default"
	}
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/files?project=%s&path=%s",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume),
		url.QueryEscape(project), url.QueryEscape(dirPath))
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
		return nil, false, fmt.Errorf("incus list volume dir HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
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

// WriteVolumeEntry creates a directory or symlink inside a custom storage volume.
func (c *HTTPConnector) WriteVolumeEntry(ctx context.Context, project, pool, volType, volume, filePath, entryType, content, mode string) error {
	if project == "" {
		project = "default"
	}
	if volType == "" {
		volType = "custom"
	}
	if mode == "" {
		mode = "0755"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/files?project=%s&path=%s",
		url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(volume),
		url.QueryEscape(project), url.QueryEscape(filePath))
	var body io.Reader
	if content != "" {
		body = strings.NewReader(content)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Incus-type", entryType)
	req.Header.Set("X-Incus-mode", mode)
	req.Header.Set("X-Incus-write", "overwrite")
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("incus write volume %s HTTP %d: %s", entryType, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// PatchInstanceHardware merges device/config patches and removes listed devices via PATCH /1.0/instances/{name}.
func (c *HTTPConnector) PatchInstanceHardware(ctx context.Context, project, name string, config map[string]string, devices map[string]map[string]string, removeDevices []string) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/instances/%s?project=%s", url.PathEscape(name), url.QueryEscape(project))
	body := map[string]any{}
	if len(config) > 0 {
		body["config"] = config
	}
	if len(devices) > 0 || len(removeDevices) > 0 {
		devPatch := map[string]any{}
		for k, v := range devices {
			devPatch[k] = v
		}
		for _, rem := range removeDevices {
			rem = strings.TrimSpace(rem)
			if rem != "" {
				devPatch[rem] = nil
			}
		}
		if len(devPatch) > 0 {
			body["devices"] = devPatch
		}
	}
	_, op, err := c.doJSON(ctx, http.MethodPatch, p, body, "", nil)
	return op, err
}
