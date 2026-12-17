package incus

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RebuildInstance reinstalls an existing container or virtual machine from a new image while preserving
// its name, IP address, profiles, and attached devices via Incus's native POST /1.0/instances/{name}/rebuild API.
func (c *HTTPConnector) RebuildInstance(ctx context.Context, project, name, remoteServer, remoteAlias, fingerprint string) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	source := map[string]any{
		"type": "image",
	}
	if strings.TrimSpace(fingerprint) != "" {
		source["fingerprint"] = strings.TrimSpace(fingerprint)
	} else {
		if strings.TrimSpace(remoteServer) == "" {
			remoteServer = "https://images.linuxcontainers.org"
		}
		source["mode"] = "pull"
		source["protocol"] = "simplestreams"
		source["server"] = strings.TrimSpace(remoteServer)
		source["alias"] = strings.TrimSpace(remoteAlias)
	}
	body := map[string]any{
		"source": source,
	}
	p := fmt.Sprintf("/1.0/instances/%s/rebuild?project=%s", url.PathEscape(name), url.QueryEscape(project))
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// RebuildInstance simulates an OS rebuild on a DemoConnector instance while preserving network, name, and profiles.
func (d *DemoConnector) RebuildInstance(_ context.Context, _, name, remoteServer, remoteAlias, fingerprint string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst, ok := d.instances[name]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	if strings.EqualFold(inst.Status, "Running") {
		return nil, fmt.Errorf("instance %q must be stopped before rebuilding", name)
	}
	if inst.Config == nil {
		inst.Config = map[string]string{}
	}
	imgLabel := remoteAlias
	if imgLabel == "" {
		imgLabel = fingerprint
	}
	if imgLabel == "" {
		imgLabel = "ubuntu/26.04"
	}
	inst.Config["image.description"] = imgLabel
	inst.Config["user.incuscenter.rebuilt_at"] = time.Now().UTC().Format(time.RFC3339)
	if remoteServer != "" {
		inst.Config["user.incuscenter.rebuild_source"] = remoteServer
	}
	return d.newOperationLocked("Rebuilding instance "+name+" from "+imgLabel, "Success"), nil
}

// ExecCommandCapture simulates running a command inside a demo instance for batch scripts & SSH key injection.
func (d *DemoConnector) ExecCommandCapture(_ context.Context, _, name string, command []string) (*ExecResult, error) {
	d.mu.RLock()
	inst, ok := d.instances[name]
	d.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	if !strings.EqualFold(inst.Status, "Running") {
		return &ExecResult{
			ReturnCode: 1,
			Stderr:     fmt.Sprintf("instance %q is not running (status=%s)", name, inst.Status),
		}, nil
	}
	cmdStr := strings.Join(command, " ")
	return &ExecResult{
		ReturnCode: 0,
		Stdout:     fmt.Sprintf("[demo:%s] executed: %s\nOK (%s)\n", name, cmdStr, time.Now().UTC().Format(time.RFC3339)),
		Stderr:     "",
	}, nil
}

// UploadISOVolume simulates uploading a custom ISO image into a demo storage pool.
func (d *DemoConnector) UploadISOVolume(_ context.Context, pool, name string, r io.Reader, _ int64) (*Operation, error) {
	n, _ := io.Copy(io.Discard, io.LimitReader(r, 64<<20))
	d.mu.Lock()
	defer d.mu.Unlock()
	d.volumes = append(d.volumes, StorageVolume{
		Name:        name,
		Type:        "custom",
		ContentType: "iso",
		Pool:        pool,
		Description: fmt.Sprintf("Uploaded ISO (%d bytes)", n),
		Config:      map[string]string{"size": fmt.Sprintf("%d", n)},
	})
	return d.newOperationLocked("Uploading ISO "+name+" to pool "+pool, "Success"), nil
}
