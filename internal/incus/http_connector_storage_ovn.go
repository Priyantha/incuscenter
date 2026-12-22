package incus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
)

// StorageBucket represents an Incus S3-compatible storage bucket (ST10).
type StorageBucket struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Size        string            `json:"size,omitempty"`
	S3URL       string            `json:"s3_url,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
	Location    string            `json:"location,omitempty"`
}

// StorageBucketKey represents an access/secret key pair for an Incus S3 bucket (ST10).
type StorageBucketKey struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Role        string `json:"role"` // "admin" or "read-only"
	AccessKey   string `json:"access-key,omitempty"`
	SecretKey   string `json:"secret-key,omitempty"`
}

// NetworkPeer represents an Incus OVN network peering relationship (SD04).
type NetworkPeer struct {
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Type              string            `json:"type,omitempty"`
	TargetProject     string            `json:"target_project,omitempty"`
	TargetNetwork     string            `json:"target_network,omitempty"`
	TargetIntegration string            `json:"target_integration,omitempty"`
	Status            string            `json:"status,omitempty"`
	Config            map[string]string `json:"config,omitempty"`
}

// NetworkLoadBalancerBackend describes a backend target for an OVN load balancer (SD06).
type NetworkLoadBalancerBackend struct {
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	TargetAddress string `json:"target_address"`
	TargetPort    string `json:"target_port,omitempty"`
}

// NetworkLoadBalancerPort maps a frontend port to one or more backends (SD06).
type NetworkLoadBalancerPort struct {
	Description   string   `json:"description,omitempty"`
	Protocol      string   `json:"protocol"` // tcp or udp
	ListenPort    string   `json:"listen_port"`
	TargetBackend []string `json:"target_backend"`
}

// NetworkLoadBalancer represents an Incus OVN network load balancer (SD06).
type NetworkLoadBalancer struct {
	ListenAddress string                       `json:"listen_address"`
	Description   string                       `json:"description,omitempty"`
	Backends      []NetworkLoadBalancerBackend `json:"backends,omitempty"`
	Ports         []NetworkLoadBalancerPort    `json:"ports,omitempty"`
	Config        map[string]string            `json:"config,omitempty"`
	Location      string                       `json:"location,omitempty"`
}

// UploadISOVolume streams an ISO file directly into an Incus storage pool as a custom ISO volume (VM02).
func (c *HTTPConnector) UploadISOVolume(ctx context.Context, pool, name string, r io.Reader, size int64) (*Operation, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom", url.PathEscape(pool))
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Incus-name", name)
	req.Header.Set("X-Incus-type", "iso")
	if size > 0 {
		req.ContentLength = size
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upload ISO HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env incusEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil
	}
	if env.Type == "async" && len(env.Metadata) > 0 {
		var op Operation
		if json.Unmarshal(env.Metadata, &op) == nil {
			return &op, nil
		}
	}
	return nil, nil
}

// ImportVolumeBackup streams a custom volume backup tarball into a target storage pool in the default project (MI09).
func (c *HTTPConnector) ImportVolumeBackup(ctx context.Context, pool, name string, r io.Reader) (*Operation, error) {
	return c.ImportVolumeBackupInProject(ctx, "default", pool, name, r)
}

// ImportVolumeBackupInProject streams a custom volume backup tarball into a target storage pool and project.
func (c *HTTPConnector) ImportVolumeBackupInProject(ctx context.Context, project, pool, name string, r io.Reader) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom?project=%s", url.PathEscape(pool), url.QueryEscape(project))
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if name != "" {
		req.Header.Set("X-Incus-name", name)
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("import volume backup HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env incusEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil
	}
	if env.Type == "async" && len(env.Metadata) > 0 {
		var op Operation
		if json.Unmarshal(env.Metadata, &op) == nil {
			return &op, nil
		}
	}
	return nil, nil
}

// --- Incus Storage Buckets (S3) (ST10) ---

func (c *HTTPConnector) ListStorageBuckets(ctx context.Context, pool string) ([]StorageBucket, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets?recursion=1", url.PathEscape(pool))
	var out []StorageBucket
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *HTTPConnector) CreateStorageBucket(ctx context.Context, pool, name, size, description string) (*StorageBucket, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets", url.PathEscape(pool))
	cfg := map[string]string{}
	if strings.TrimSpace(size) != "" {
		cfg["size"] = strings.TrimSpace(size)
	}
	body := map[string]any{
		"name":        name,
		"description": description,
		"config":      cfg,
	}
	var out StorageBucket
	if _, _, err := c.doJSON(ctx, http.MethodPost, p, body, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *HTTPConnector) DeleteStorageBucket(ctx context.Context, pool, name string) error {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets/%s", url.PathEscape(pool), url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

func (c *HTTPConnector) ListStorageBucketKeys(ctx context.Context, pool, bucket string) ([]StorageBucketKey, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets/%s/keys?recursion=1", url.PathEscape(pool), url.PathEscape(bucket))
	var out []StorageBucketKey
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *HTTPConnector) CreateStorageBucketKey(ctx context.Context, pool, bucket, name, role, description string) (*StorageBucketKey, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets/%s/keys", url.PathEscape(pool), url.PathEscape(bucket))
	if role != "admin" {
		role = "read-only"
	}
	body := map[string]any{
		"name":        name,
		"role":        role,
		"description": description,
	}
	var out StorageBucketKey
	if _, _, err := c.doJSON(ctx, http.MethodPost, p, body, "", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *HTTPConnector) DeleteStorageBucketKey(ctx context.Context, pool, bucket, keyName string) error {
	p := fmt.Sprintf("/1.0/storage-pools/%s/buckets/%s/keys/%s", url.PathEscape(pool), url.PathEscape(bucket), url.PathEscape(keyName))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// --- OVN Network Peers (SD04), Load Balancers (SD06) & BGP Config (SD07) ---

func (c *HTTPConnector) ListNetworkPeers(ctx context.Context, network string) ([]NetworkPeer, error) {
	p := fmt.Sprintf("/1.0/networks/%s/peers?recursion=1", url.PathEscape(network))
	var out []NetworkPeer
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *HTTPConnector) CreateNetworkPeer(ctx context.Context, network string, peer NetworkPeer) error {
	p := fmt.Sprintf("/1.0/networks/%s/peers", url.PathEscape(network))
	_, _, err := c.doJSON(ctx, http.MethodPost, p, peer, "", nil)
	return err
}

func (c *HTTPConnector) DeleteNetworkPeer(ctx context.Context, network, peerName string) error {
	p := fmt.Sprintf("/1.0/networks/%s/peers/%s", url.PathEscape(network), url.PathEscape(peerName))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

func (c *HTTPConnector) ListNetworkLoadBalancers(ctx context.Context, network string) ([]NetworkLoadBalancer, error) {
	p := fmt.Sprintf("/1.0/networks/%s/load-balancers?recursion=1", url.PathEscape(network))
	var out []NetworkLoadBalancer
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *HTTPConnector) CreateNetworkLoadBalancer(ctx context.Context, network string, lb NetworkLoadBalancer) error {
	p := fmt.Sprintf("/1.0/networks/%s/load-balancers", url.PathEscape(network))
	_, _, err := c.doJSON(ctx, http.MethodPost, p, lb, "", nil)
	return err
}

func (c *HTTPConnector) DeleteNetworkLoadBalancer(ctx context.Context, network, listenAddr string) error {
	p := fmt.Sprintf("/1.0/networks/%s/load-balancers/%s", url.PathEscape(network), url.PathEscape(listenAddr))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// PatchNetworkConfig updates network-level configuration keys (such as bgp.peers.* / ipv4.nat / etc.) (SD07).
func (c *HTTPConnector) PatchNetworkConfig(ctx context.Context, network string, config map[string]string) error {
	p := fmt.Sprintf("/1.0/networks/%s", url.PathEscape(network))
	body := map[string]any{"config": config}
	_, _, err := c.doJSON(ctx, http.MethodPatch, p, body, "", nil)
	return err
}

// PatchServerBGP updates server-level BGP settings (core.bgp_address, core.bgp_asn, core.bgp_routerid) (SD07).
func (c *HTTPConnector) PatchServerBGP(ctx context.Context, config map[string]string) error {
	body := map[string]any{"config": config}
	_, _, err := c.doJSON(ctx, http.MethodPatch, "/1.0", body, "", nil)
	return err
}

// CreateConsoleOperation starts an Incus VM console operation (e.g. type="vga") and returns the
// operation ID and websocket secrets so multi-channel SPICE clients can dial each channel (GS03).
func (c *HTTPConnector) CreateConsoleOperation(ctx context.Context, project, name, consoleType string, width, height int) (string, string, string, error) {
	if consoleType == "" {
		consoleType = "vga"
	}
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 800
	}
	p := fmt.Sprintf("/1.0/instances/%s/console", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"type":   consoleType,
		"width":  width,
		"height": height,
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	if err != nil {
		return "", "", "", err
	}
	if op == nil || op.ID == "" {
		return "", "", "", fmt.Errorf("incus did not return an async console operation")
	}
	var meta struct {
		FDS map[string]string `json:"fds"`
	}
	if err := json.Unmarshal(op.Metadata, &meta); err != nil {
		return "", "", "", fmt.Errorf("parse console metadata: %w", err)
	}
	secretIO := meta.FDS["0"]
	if secretIO == "" {
		return "", "", "", fmt.Errorf("missing fd 0 websocket secret in console operation")
	}
	return op.ID, secretIO, meta.FDS["control"], nil
}

// ImportVMImage uploads a split metadata.tar.gz + raw rootfs.img as an Incus virtual-machine image (IM08).
func (c *HTTPConnector) ImportVMImage(ctx context.Context, project string, metaReader, rootfsReader io.Reader, alias string) (*Operation, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)

	go func() {
		defer pw.Close()
		defer mw.Close()
		if p1, err := mw.CreateFormFile("metadata", "metadata.tar.gz"); err != nil {
			_ = pw.CloseWithError(err)
			return
		} else if _, err := io.Copy(p1, metaReader); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if p2, err := mw.CreateFormFile("rootfs.img", "rootfs.img"); err != nil {
			_ = pw.CloseWithError(err)
			return
		} else if _, err := io.Copy(p2, rootfsReader); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
	}()

	p := "/1.0/images"
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, pr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if alias != "" {
		req.Header.Set("X-Incus-alias", alias)
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("import VM image HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env incusEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil
	}
	if env.Type == "async" && len(env.Metadata) > 0 {
		var op Operation
		if json.Unmarshal(env.Metadata, &op) == nil {
			return &op, nil
		}
	}
	return nil, nil
}
