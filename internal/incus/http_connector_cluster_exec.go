package incus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// --- ST06: Copy Custom Storage Volume across Pools ---

func (c *HTTPConnector) CopyStorageVolume(ctx context.Context, srcPool, srcName, dstPool, dstName string, volumeOnly bool) (*Operation, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom", url.PathEscape(dstPool))
	body := map[string]any{
		"name": dstName,
		"source": map[string]any{
			"type":        "copy",
			"pool":        srcPool,
			"name":        srcName,
			"volume_only": volumeOnly,
		},
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// --- CL05, CL06, CL09: Cluster Failure Domains, Cluster Groups & Member Removal ---

type ClusterGroup struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Members     []string `json:"members"`
}

func (c *HTTPConnector) ListClusterGroups(ctx context.Context) ([]ClusterGroup, error) {
	var out []ClusterGroup
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/cluster/groups?recursion=1", nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *HTTPConnector) CreateClusterGroup(ctx context.Context, g ClusterGroup) error {
	_, _, err := c.doJSON(ctx, http.MethodPost, "/1.0/cluster/groups", g, "", nil)
	return err
}

func (c *HTTPConnector) DeleteClusterGroup(ctx context.Context, name string) error {
	p := fmt.Sprintf("/1.0/cluster/groups/%s", url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

func (c *HTTPConnector) PatchClusterMemberFailureDomain(ctx context.Context, member, failureDomain string) error {
	p := fmt.Sprintf("/1.0/cluster/members/%s", url.PathEscape(member))
	body := map[string]any{"failure_domain": failureDomain}
	_, _, err := c.doJSON(ctx, http.MethodPatch, p, body, "", nil)
	return err
}

func (c *HTTPConnector) DeleteClusterMember(ctx context.Context, member string, force bool) error {
	p := fmt.Sprintf("/1.0/cluster/members/%s", url.PathEscape(member))
	if force {
		p += "?force=1"
	}
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// --- SE02: Incus TLS Certificate Inventory ---

type IncusCertificate struct {
	Fingerprint string   `json:"fingerprint"`
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Restricted  bool     `json:"restricted"`
	Projects    []string `json:"projects"`
	Certificate string   `json:"certificate"`
}

func (c *HTTPConnector) ListCertificates(ctx context.Context) ([]IncusCertificate, error) {
	var out []IncusCertificate
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/certificates?recursion=1", nil, "", &out); err != nil {
		return nil, err
	}
	return out, nil
}

// --- GS05 / GS09: Non-Interactive Exec with Captured Stdout/Stderr ---

type ExecResult struct {
	ReturnCode int    `json:"return_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
}

func (c *HTTPConnector) ExecCommandCapture(ctx context.Context, project, name string, command []string) (*ExecResult, error) {
	p := fmt.Sprintf("/1.0/instances/%s/exec", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"command":       command,
		"interactive":   false,
		"record-output": true,
		"environment":   map[string]string{"DEBIAN_FRONTEND": "noninteractive"},
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	if err != nil {
		return nil, err
	}
	if op == nil || op.ID == "" {
		return nil, fmt.Errorf("incus did not return an async exec operation")
	}
	doneOp, err := c.WaitOperation(ctx, op.ID)
	if err != nil {
		return nil, err
	}
	var meta struct {
		Return int               `json:"return"`
		Output map[string]string `json:"output"`
	}
	if doneOp != nil && len(doneOp.Metadata) > 0 {
		_ = json.Unmarshal(doneOp.Metadata, &meta)
	}
	readLog := func(logPath string) string {
		if logPath == "" {
			return ""
		}
		if project != "" && !strings.Contains(logPath, "project=") {
			logPath += "?project=" + url.QueryEscape(project)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+logPath, nil)
		if err != nil {
			return ""
		}
		resp, err := c.client.Do(req)
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		return string(b)
	}
	return &ExecResult{
		ReturnCode: meta.Return,
		Stdout:     readLog(meta.Output["1"]),
		Stderr:     readLog(meta.Output["2"]),
	}, nil
}

// --- IM05 / IM07: Cross-Host Image Export & Import ---

func (c *HTTPConnector) ExportImageStream(ctx context.Context, project, fingerprint string) (io.ReadCloser, string, error) {
	p := fmt.Sprintf("/1.0/images/%s/export", url.PathEscape(fingerprint))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, "", fmt.Errorf("export image HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}

func (c *HTTPConnector) ImportImageStream(ctx context.Context, project, contentType, alias string, r io.Reader) (*Operation, error) {
	p := "/1.0/images"
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, r)
	if err != nil {
		return nil, err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req.Header.Set("Content-Type", contentType)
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
		return nil, fmt.Errorf("import image HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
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

// GetServerConfig reads the Incus daemon's top-level /1.0 config map (including cluster.rebalance.* settings).
func (c *HTTPConnector) GetServerConfig(ctx context.Context) (map[string]string, error) {
	var resp struct {
		Config map[string]string `json:"config"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0", nil, "", &resp); err != nil {
		return nil, err
	}
	if resp.Config == nil {
		resp.Config = map[string]string{}
	}
	return resp.Config, nil
}

// PatchServerConfig updates Incus daemon /1.0 config keys (e.g. cluster.rebalance.*).
func (c *HTTPConnector) PatchServerConfig(ctx context.Context, updates map[string]string) error {
	_, _, err := c.doJSON(ctx, http.MethodPatch, "/1.0", map[string]any{"config": updates}, "", nil)
	return err
}
