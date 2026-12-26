package incus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

// ErrConflict is returned when an ETag / If-Match precondition fails (AU05).
var ErrConflict = errors.New("configuration conflict: resource was modified concurrently")

// ErrProtected is returned when attempting to delete a protected instance (VM10).
var ErrProtected = errors.New("instance is protected against deletion (security.protection.delete=true)")

// HTTPConnector communicates with a live Incus daemon over SSH Unix-socket or mTLS HTTPS.
type HTTPConnector struct {
	host      HostRecord
	creds     HostCredentials
	baseURL   string
	client    *http.Client
	sshMu     sync.Mutex
	sshClient *ssh.Client
}

// ProbeResult reports connection test details including observed SSH/TLS fingerprints.
type ProbeResult struct {
	Reachable           bool     `json:"reachable"`
	IncusVersion        string   `json:"incus_version,omitempty"`
	OSName              string   `json:"os_name,omitempty"`
	APIExtensionsCount  int      `json:"api_extensions_count"`
	APIExtensions       []string `json:"api_extensions,omitempty"`
	ObservedFingerprint string   `json:"observed_fingerprint,omitempty"`
	FingerprintMatched  bool     `json:"fingerprint_matched"`
	Error               string   `json:"error,omitempty"`
}

// NewHTTPConnector initializes a live Incus connector for either ssh_unix or mtls.
func NewHTTPConnector(host HostRecord, creds HostCredentials) (*HTTPConnector, error) {
	c := &HTTPConnector{
		host:  host,
		creds: creds,
	}
	if err := c.initTransport(false, nil); err != nil {
		return nil, err
	}
	return c, nil
}

// ProbeHost tests connectivity to a live host and captures its SSH or TLS SHA-256 fingerprint.
func ProbeHost(ctx context.Context, host HostRecord, creds HostCredentials) ProbeResult {
	if host.TransportType == TransportDemo {
		return ProbeResult{
			Reachable:          true,
			IncusVersion:       "7.0.2",
			OSName:             "Ubuntu 26.04.1 LTS",
			APIExtensionsCount: 12,
			APIExtensions:      []string{"instance_oci", "instance_oci_entrypoint", "storage_buckets", "cluster_rebalance"},
			FingerprintMatched: true,
		}
	}

	var observedFP string
	c := &HTTPConnector{host: host, creds: creds}
	if err := c.initTransport(true, &observedFP); err != nil {
		return ProbeResult{Reachable: false, Error: err.Error()}
	}
	defer c.Close()

	info, err := c.GetServerInfo(ctx)
	if err != nil {
		return ProbeResult{
			Reachable:           false,
			ObservedFingerprint: observedFP,
			Error:               err.Error(),
		}
	}

	expected := strings.TrimSpace(host.SSHHostKeyFingerprint)
	if host.TransportType == TransportMTLS {
		expected = strings.TrimSpace(host.TLSCertFingerprint)
	}
	matched := expected == "" || strings.EqualFold(expected, observedFP)

	return ProbeResult{
		Reachable:           true,
		IncusVersion:        info.Environment.ServerVersion,
		OSName:              strings.TrimSpace(info.Environment.OSName + " " + info.Environment.OSVersion),
		APIExtensionsCount:  len(info.APIExtensions),
		APIExtensions:       info.APIExtensions,
		ObservedFingerprint: observedFP,
		FingerprintMatched:  matched,
	}
}

func (c *HTTPConnector) initTransport(allowUnpinned bool, observedFP *string) error {
	switch c.host.TransportType {
	case TransportSSHUnix:
		c.baseURL = "http://incus.local"
		socketPath := c.host.SocketPath
		if socketPath == "" {
			socketPath = "/var/lib/incus/unix.socket"
		}
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				sc, err := c.ensureSSH(ctx, allowUnpinned, observedFP)
				if err != nil {
					return nil, err
				}
				return dialSSHUnixSocket(sc, socketPath)
			},
			MaxIdleConns:          4,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		}
		c.client = &http.Client{Transport: transport, Timeout: 30 * time.Second}
		return nil

	case TransportMTLS:
		endpoint := strings.TrimRight(c.host.Endpoint, "/")
		if !strings.HasPrefix(endpoint, "https://") {
			endpoint = "https://" + endpoint
		}
		c.baseURL = endpoint

		tlsCfg := &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // Verified explicitly via VerifyPeerCertificate pinning (SE01).
		}
		if c.creds.ClientCertPEM != "" && c.creds.ClientKeyPEM != "" {
			cert, err := tls.X509KeyPair([]byte(c.creds.ClientCertPEM), []byte(c.creds.ClientKeyPEM))
			if err != nil {
				return fmt.Errorf("load mTLS client keypair: %w", err)
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
		if c.creds.ServerCertPEM != "" {
			pool := x509.NewCertPool()
			pool.AppendCertsFromPEM([]byte(c.creds.ServerCertPEM))
			tlsCfg.RootCAs = pool
		}
		tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("server presented no TLS certificate")
			}
			sum := sha256.Sum256(rawCerts[0])
			fp := "SHA256:" + hex.EncodeToString(sum[:])
			if observedFP != nil {
				*observedFP = fp
			}
			expected := strings.TrimSpace(c.host.TLSCertFingerprint)
			if expected == "" {
				if allowUnpinned {
					return nil
				}
				return fmt.Errorf("TLS certificate fingerprint is not pinned (observed %s)", fp)
			}
			normFP := func(s string) string {
				s = strings.ToLower(strings.TrimSpace(s))
				s = strings.TrimPrefix(s, "sha256:")
				s = strings.ReplaceAll(s, ":", "")
				return s
			}
			if normFP(expected) != normFP(fp) {
				return fmt.Errorf("TLS certificate fingerprint mismatch: expected %s, got %s", expected, fp)
			}
			return nil
		}

		transport := &http.Transport{
			TLSClientConfig:       tlsCfg,
			MaxIdleConns:          8,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		}
		c.client = &http.Client{Transport: transport, Timeout: 30 * time.Second}
		return nil

	default:
		return fmt.Errorf("unsupported HTTP transport %q", c.host.TransportType)
	}
}

func (c *HTTPConnector) ensureSSH(ctx context.Context, allowUnpinned bool, observedFP *string) (*ssh.Client, error) {
	c.sshMu.Lock()
	defer c.sshMu.Unlock()

	if c.sshClient != nil {
		// Quick keepalive check
		if _, _, err := c.sshClient.SendRequest("keepalive@incuscenter", true, nil); err == nil {
			return c.sshClient, nil
		}
		_ = c.sshClient.Close()
		c.sshClient = nil
	}

	pemData := strings.TrimSpace(c.creds.SSHPrivateKeyPEM)
	if pemData == "" {
		defaultKeyPath := os.Getenv("INCUSCENTER_DEFAULT_SSH_KEY_PATH")
		if defaultKeyPath == "" {
			defaultKeyPath = "/etc/incuscenter/id_ed25519_incuscenter"
		}
		if b, err := os.ReadFile(defaultKeyPath); err == nil && len(bytes.TrimSpace(b)) > 0 {
			pemData = string(b)
		}
	}
	if pemData == "" {
		return nil, errors.New("SSH private key is not configured for this host (paste a PEM key or place one at /etc/incuscenter/id_ed25519_incuscenter)")
	}
	var signer ssh.Signer
	var err error
	if c.creds.SSHPassphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(pemData), []byte(c.creds.SSHPassphrase))
	} else {
		signer, err = ssh.ParsePrivateKey([]byte(pemData))
	}
	if err != nil {
		return nil, fmt.Errorf("parse SSH private key: %w", err)
	}

	user := c.host.SSHUser
	if user == "" {
		user = "root"
	}
	addr := c.host.Endpoint
	if !strings.Contains(addr, ":") {
		addr += ":22"
	}

	sshCfg := &ssh.ClientConfig{
		User:    user,
		Auth:    []ssh.AuthMethod{ssh.PublicKeys(signer)},
		Timeout: 10 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			if observedFP != nil {
				*observedFP = fp
			}
			expected := strings.TrimSpace(c.host.SSHHostKeyFingerprint)
			if expected == "" {
				if allowUnpinned {
					return nil
				}
				return fmt.Errorf("SSH host key fingerprint is not pinned (observed %s)", fp)
			}
			if expected != fp {
				return fmt.Errorf("SSH host key mismatch: expected %s, got %s", expected, fp)
			}
			return nil
		},
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	rawConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("dial SSH %s: %w", addr, err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, addr, sshCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("SSH handshake %s: %w", addr, err)
	}
	c.sshClient = ssh.NewClient(sshConn, chans, reqs)
	return c.sshClient, nil
}

// dialSSHUnixSocket opens an OpenSSH direct-streamlocal@openssh.com channel to a remote Unix socket.
func dialSSHUnixSocket(client *ssh.Client, socketPath string) (net.Conn, error) {
	type streamLocalPayload struct {
		SocketPath string
		Reserved0  string
		Reserved1  uint32
	}
	payload := ssh.Marshal(streamLocalPayload{SocketPath: socketPath})
	ch, reqs, err := client.OpenChannel("direct-streamlocal@openssh.com", payload)
	if err != nil {
		return nil, fmt.Errorf("open SSH unix-socket channel %s: %w", socketPath, err)
	}
	go ssh.DiscardRequests(reqs)
	return &sshChannelConn{Channel: ch}, nil
}

type sshChannelConn struct {
	ssh.Channel
}

func (s *sshChannelConn) LocalAddr() net.Addr              { return dummyAddr("ssh-local") }
func (s *sshChannelConn) RemoteAddr() net.Addr             { return dummyAddr("ssh-unix") }
func (s *sshChannelConn) SetDeadline(time.Time) error      { return nil }
func (s *sshChannelConn) SetReadDeadline(time.Time) error  { return nil }
func (s *sshChannelConn) SetWriteDeadline(time.Time) error { return nil }

type dummyAddr string

func (d dummyAddr) Network() string { return "unix" }
func (d dummyAddr) String() string  { return string(d) }

type incusEnvelope struct {
	Type       string          `json:"type"`
	Status     string          `json:"status"`
	StatusCode int             `json:"status_code"`
	Operation  string          `json:"operation"`
	ErrorCode  int             `json:"error_code"`
	Error      string          `json:"error"`
	Metadata   json.RawMessage `json:"metadata"`
}

func (c *HTTPConnector) doJSON(ctx context.Context, method, path string, body any, ifMatch string, out any) (string, *Operation, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", nil, err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return "", nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusPreconditionFailed {
		return "", nil, ErrConflict
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", nil, err
	}

	var env incusEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode >= 400 {
			return "", nil, fmt.Errorf("incus HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		return "", nil, fmt.Errorf("decode incus response: %w", err)
	}
	if env.Type == "error" || resp.StatusCode >= 400 {
		return "", nil, fmt.Errorf("incus API error (%d): %s", env.ErrorCode, env.Error)
	}

	etag := resp.Header.Get("ETag")
	if env.Type == "async" {
		var op Operation
		_ = json.Unmarshal(env.Metadata, &op)
		if op.ID == "" && env.Operation != "" {
			parts := strings.Split(strings.TrimRight(env.Operation, "/"), "/")
			op.ID = parts[len(parts)-1]
		}
		return etag, &op, nil
	}

	if out != nil && len(env.Metadata) > 0 {
		if err := json.Unmarshal(env.Metadata, out); err != nil {
			return etag, nil, fmt.Errorf("decode metadata: %w", err)
		}
	}
	return etag, nil, nil
}

func (c *HTTPConnector) GetServerInfo(ctx context.Context) (*ServerInfo, error) {
	var info ServerInfo
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0", nil, "", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (c *HTTPConnector) GetResources(ctx context.Context) (*HostResources, error) {
	var res HostResources
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/resources", nil, "", &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *HTTPConnector) ListProjects(ctx context.Context) ([]Project, error) {
	var projects []Project
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/projects?recursion=1", nil, "", &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *HTTPConnector) ListInstances(ctx context.Context, project string) ([]Instance, error) {
	q := "/1.0/instances?recursion=2"
	if project != "" {
		q += "&project=" + url.QueryEscape(project)
	}
	var raw []Instance
	if _, _, err := c.doJSON(ctx, http.MethodGet, q, nil, "", &raw); err != nil {
		return nil, err
	}
	for i := range raw {
		if raw[i].Project == "" {
			raw[i].Project = project
			if raw[i].Project == "" {
				raw[i].Project = "default"
			}
		}
		raw[i].WorkloadKind = ClassifyWorkload(raw[i].Type, raw[i].Config, raw[i].ExpandedConfig)
		raw[i].Protected = raw[i].Config["security.protection.delete"] == "true" || raw[i].ExpandedConfig["security.protection.delete"] == "true"
	}
	return raw, nil
}

func (c *HTTPConnector) GetInstance(ctx context.Context, project, name string) (*Instance, error) {
	q := fmt.Sprintf("/1.0/instances/%s?recursion=1", url.PathEscape(name))
	if project != "" {
		q += "&project=" + url.QueryEscape(project)
	}
	var inst Instance
	etag, _, err := c.doJSON(ctx, http.MethodGet, q, nil, "", &inst)
	if err != nil {
		return nil, err
	}
	inst.ETag = etag
	if inst.Project == "" {
		inst.Project = project
		if inst.Project == "" {
			inst.Project = "default"
		}
	}
	inst.WorkloadKind = ClassifyWorkload(inst.Type, inst.Config, inst.ExpandedConfig)
	inst.Protected = inst.Config["security.protection.delete"] == "true" || inst.ExpandedConfig["security.protection.delete"] == "true"

	// Fetch live state separately when recursion=1 omits it.
	if inst.State == nil {
		statePath := fmt.Sprintf("/1.0/instances/%s/state", url.PathEscape(name))
		if project != "" {
			statePath += "?project=" + url.QueryEscape(project)
		}
		var st InstanceState
		if _, _, err := c.doJSON(ctx, http.MethodGet, statePath, nil, "", &st); err == nil {
			inst.State = &st
		}
	}
	return &inst, nil
}

func (c *HTTPConnector) CreateOCIInstance(ctx context.Context, spec OCIDeploySpec) (*Operation, error) {
	if spec.Project == "" {
		spec.Project = "default"
	}
	// Ensure any requested new independent custom filesystem volumes exist before instance creation (DN01, DN02).
	for _, vm := range spec.Volumes {
		if !vm.CreateNew || vm.VolumeName == "" {
			continue
		}
		pool := vm.Pool
		if pool == "" {
			pool = "local"
		}
		volBody := map[string]any{
			"name":         vm.VolumeName,
			"type":         "custom",
			"content_type": "filesystem",
			"config":       map[string]string{},
		}
		if vm.Size != "" {
			volBody["config"].(map[string]string)["size"] = vm.Size
		}
		volPath := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom?project=%s", url.PathEscape(pool), url.QueryEscape(spec.Project))
		_, _, _ = c.doJSON(ctx, http.MethodPost, volPath, volBody, "", nil)
	}

	cfg := map[string]string{}
	if spec.CPULimit != "" {
		cfg["limits.cpu"] = spec.CPULimit
	}
	if spec.MemoryLimit != "" {
		cfg["limits.memory"] = spec.MemoryLimit
	}
	if spec.Entrypoint != "" {
		cfg["oci.entrypoint"] = spec.Entrypoint
	}
	if spec.AutoStart {
		cfg["boot.autostart"] = "true"
	}
	for k, v := range spec.Env {
		if strings.TrimSpace(k) != "" {
			cfg["environment."+strings.TrimSpace(k)] = v
		}
	}

	devices := map[string]map[string]string{}
	if spec.Network != "" {
		devices["eth0"] = map[string]string{"type": "nic", "network": spec.Network, "name": "eth0"}
	}
	for i, vm := range spec.Volumes {
		if vm.VolumeName == "" || vm.MountPath == "" {
			continue
		}
		pool := vm.Pool
		if pool == "" {
			pool = "local"
		}
		devices[fmt.Sprintf("vol%d", i)] = map[string]string{
			"type":   "disk",
			"pool":   pool,
			"source": vm.VolumeName,
			"path":   vm.MountPath,
		}
	}
	for i, p := range spec.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		listenAddr := p.ListenAddress
		if listenAddr == "" {
			listenAddr = "127.0.0.1"
		}
		devName := p.Name
		if devName == "" {
			devName = fmt.Sprintf("port-%d", i)
		}
		devices[devName] = map[string]string{
			"type":    "proxy",
			"listen":  fmt.Sprintf("%s:%s:%d", proto, listenAddr, p.ListenPort),
			"connect": fmt.Sprintf("%s:127.0.0.1:%d", proto, p.TargetPort),
		}
	}

	serverURL := strings.TrimSpace(spec.Registry)
	if serverURL == "" || serverURL == "docker.io" {
		serverURL = "https://docker.io"
	} else if !strings.HasPrefix(serverURL, "https://") && !strings.HasPrefix(serverURL, "http://") {
		serverURL = "https://" + serverURL
	}
	alias := spec.Repository
	if spec.Tag != "" {
		alias = fmt.Sprintf("%s:%s", spec.Repository, spec.Tag)
	}
	if spec.ManifestDigest != "" {
		alias = fmt.Sprintf("%s@%s", spec.Repository, spec.ManifestDigest)
	}

	profiles := spec.Profiles
	if len(profiles) == 0 {
		profiles = []string{"default"}
	}

	body := map[string]any{
		"name":        spec.Name,
		"description": spec.Description,
		"type":        "container",
		"profiles":    profiles,
		"config":      cfg,
		"devices":     devices,
		"start":       spec.StartNow,
		"source": map[string]any{
			"type":     "image",
			"protocol": "oci",
			"server":   serverURL,
			"alias":    alias,
		},
	}

	p := "/1.0/instances?project=" + url.QueryEscape(spec.Project)
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// CreateInstance provisions a new LXC system container or virtual machine from a remote/local image or empty disk (VM01, VM02, GS08).
func (c *HTTPConnector) CreateInstance(ctx context.Context, spec InstanceCreateSpec) (*Operation, error) {
	if spec.Project == "" {
		spec.Project = "default"
	}
	if spec.Type != "virtual-machine" {
		spec.Type = "container"
	}
	cfg := map[string]string{}
	if spec.CPULimit != "" {
		cfg["limits.cpu"] = spec.CPULimit
	}
	if spec.MemoryLimit != "" {
		cfg["limits.memory"] = spec.MemoryLimit
	}
	if spec.Type == "virtual-machine" {
		if spec.SecureBoot != nil {
			if *spec.SecureBoot {
				cfg["security.secureboot"] = "true"
			} else {
				cfg["security.secureboot"] = "false"
			}
		}
		if spec.StatefulMigration {
			cfg["migration.stateful"] = "true"
		}
		if spec.SecuritySEV || spec.SecuritySEVES || spec.SecuritySEVSNP {
			cfg["security.sev"] = "true"
		}
		if spec.SecuritySEVES {
			cfg["security.sev.policy.es"] = "true"
		}
		if spec.SecuritySEVSNP {
			cfg["security.sev.policy.snp"] = "true"
		}
	}

	// Build cloud-init user-data if SSH key or custom YAML was provided (GS08)
	userData := strings.TrimSpace(spec.CloudInitUserData)
	if userData == "" && strings.TrimSpace(spec.SSHAuthorizedKey) != "" {
		userData = fmt.Sprintf("#cloud-config\nssh_authorized_keys:\n  - %s\n", strings.TrimSpace(spec.SSHAuthorizedKey))
	}
	if userData != "" {
		cfg["cloud-init.user-data"] = userData
	}

	devices := map[string]map[string]string{}
	if spec.Type == "virtual-machine" && userData != "" {
		devices["cloud-init"] = map[string]string{
			"type":   "disk",
			"source": "cloud-init:config",
		}
	}
	if spec.Pool != "" || spec.RootSize != "" || (spec.Type == "virtual-machine" && spec.RootDiskBus != "") {
		rootDev := map[string]string{"type": "disk", "path": "/"}
		if spec.Pool != "" {
			rootDev["pool"] = spec.Pool
		}
		if spec.RootSize != "" {
			rootDev["size"] = spec.RootSize
		}
		if spec.Type == "virtual-machine" && (spec.RootDiskBus == "virtio-scsi" || spec.RootDiskBus == "virtio-blk" || spec.RootDiskBus == "nvme") {
			rootDev["io.bus"] = spec.RootDiskBus
		}
		devices["root"] = rootDev
	}
	if spec.Type == "virtual-machine" && spec.ISOVolume != "" {
		isoPool := spec.ISOPool
		if isoPool == "" {
			isoPool = spec.Pool
		}
		if isoPool != "" {
			devices["iso-boot"] = map[string]string{
				"type":          "disk",
				"pool":          isoPool,
				"source":        spec.ISOVolume,
				"boot.priority": "10",
			}
		}
	}
	if spec.Network != "" {
		nic := map[string]string{
			"type":    "nic",
			"name":    "eth0",
			"network": spec.Network,
		}
		if spec.StaticIPv4 != "" {
			nic["ipv4.address"] = spec.StaticIPv4
		}
		devices["eth0"] = nic
	}

	var source map[string]any
	switch spec.SourceType {
	case "none":
		source = map[string]any{"type": "none"}
	case "local":
		source = map[string]any{"type": "image"}
		if strings.TrimSpace(spec.ImageFingerprint) != "" {
			source["fingerprint"] = strings.TrimSpace(spec.ImageFingerprint)
		} else if strings.TrimSpace(spec.RemoteAlias) != "" {
			source["alias"] = strings.TrimSpace(spec.RemoteAlias)
		}
	default: // "remote" simplestreams
		srv := strings.TrimSpace(spec.RemoteServer)
		if srv == "" {
			srv = "https://images.linuxcontainers.org"
		}
		source = map[string]any{
			"type":     "image",
			"protocol": "simplestreams",
			"server":   srv,
			"alias":    spec.RemoteAlias,
		}
	}

	profiles := spec.Profiles
	if len(profiles) == 0 {
		profiles = []string{"default"}
	}

	body := map[string]any{
		"name":        spec.Name,
		"description": spec.Description,
		"type":        spec.Type,
		"profiles":    profiles,
		"config":      cfg,
		"devices":     devices,
		"start":       spec.StartNow,
		"source":      source,
	}
	p := "/1.0/instances?project=" + url.QueryEscape(spec.Project)
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

func (c *HTTPConnector) UpdateInstanceState(ctx context.Context, project, name, action string, force bool, timeout int) (*Operation, error) {
	if timeout <= 0 {
		timeout = 30
	}
	p := fmt.Sprintf("/1.0/instances/%s/state", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	payload := map[string]any{
		"action":   action,
		"timeout":  timeout,
		"force":    force,
		"stateful": false,
	}
	_, op, err := c.doJSON(ctx, http.MethodPut, p, payload, "", nil)
	return op, err
}

func (c *HTTPConnector) UpdateInstanceConfig(ctx context.Context, project, name string, patch InstanceConfigPatch) (*Instance, error) {
	current, err := c.GetInstance(ctx, project, name)
	if err != nil {
		return nil, err
	}
	etag := patch.ETag
	if etag == "" {
		etag = current.ETag
	}

	cfg := make(map[string]string, len(current.Config))
	for k, v := range current.Config {
		cfg[k] = v
	}
	for _, k := range patch.UnsetKeys {
		delete(cfg, k)
	}
	for k, v := range patch.Config {
		cfg[k] = v
	}

	devs := make(map[string]map[string]string, len(current.Devices))
	for k, v := range current.Devices {
		cp := make(map[string]string, len(v))
		for dk, dv := range v {
			cp[dk] = dv
		}
		devs[k] = cp
	}
	if patch.RootQuota != nil {
		if devs["root"] == nil {
			devs["root"] = map[string]string{"type": "disk", "path": "/"}
			if expRoot, ok := current.ExpandedDevices["root"]; ok && expRoot["pool"] != "" {
				devs["root"]["pool"] = expRoot["pool"]
			}
		}
		if *patch.RootQuota == "" {
			delete(devs["root"], "size")
		} else {
			devs["root"]["size"] = *patch.RootQuota
		}
	}
	for _, devName := range patch.RemoveDevices {
		delete(devs, devName)
	}
	for devName, devCfg := range patch.Devices {
		cp := make(map[string]string, len(devCfg))
		for dk, dv := range devCfg {
			cp[dk] = dv
		}
		devs[devName] = cp
	}

	desc := current.Description
	if patch.Description != nil {
		desc = *patch.Description
	}

	body := map[string]any{
		"architecture": current.Architecture,
		"config":       cfg,
		"devices":      devs,
		"ephemeral":    current.Ephemeral,
		"profiles":     current.Profiles,
		"description":  desc,
	}

	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodPut, p, body, etag, nil)
	if err != nil {
		return nil, err
	}
	if op != nil && op.ID != "" {
		// Wait briefly for synchronous completion.
		_, _ = c.GetOperation(ctx, op.ID)
	}
	return c.GetInstance(ctx, project, name)
}

func (c *HTTPConnector) RenameInstance(ctx context.Context, project, oldName, newName string) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(oldName))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, map[string]any{"name": newName}, "", nil)
	return op, err
}

func (c *HTTPConnector) DeleteInstance(ctx context.Context, project, name string) (*Operation, error) {
	inst, err := c.GetInstance(ctx, project, name)
	if err != nil {
		return nil, err
	}
	if inst.Protected {
		return nil, ErrProtected
	}
	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return op, err
}

func (c *HTTPConnector) ListSnapshots(ctx context.Context, project, name string) ([]Snapshot, error) {
	p := fmt.Sprintf("/1.0/instances/%s/snapshots?recursion=1", url.PathEscape(name))
	if project != "" {
		p += "&project=" + url.QueryEscape(project)
	}
	var raw []struct {
		Name      string     `json:"name"`
		CreatedAt time.Time  `json:"created_at"`
		ExpiresAt *time.Time `json:"expires_at"`
		Stateful  bool       `json:"stateful"`
		Size      int64      `json:"size"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &raw); err != nil {
		return nil, err
	}
	out := make([]Snapshot, 0, len(raw))
	for _, r := range raw {
		var exp *time.Time
		if r.ExpiresAt != nil && !r.ExpiresAt.IsZero() && r.ExpiresAt.Year() > 1970 {
			exp = r.ExpiresAt
		}
		out = append(out, Snapshot{
			Name:      r.Name,
			CreatedAt: r.CreatedAt,
			ExpiresAt: exp,
			Stateful:  r.Stateful,
			SizeBytes: r.Size,
		})
	}
	return out, nil
}

func (c *HTTPConnector) CreateSnapshot(ctx context.Context, project, name, snapName string, stateful bool, expiresAt *time.Time) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s/snapshots", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"name":     snapName,
		"stateful": stateful,
	}
	if expiresAt != nil {
		body["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

func (c *HTTPConnector) RestoreSnapshot(ctx context.Context, project, name, snapName string, stateful bool) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"restore":  snapName,
		"stateful": stateful,
	}
	_, op, err := c.doJSON(ctx, http.MethodPut, p, body, "", nil)
	return op, err
}

func (c *HTTPConnector) DeleteSnapshot(ctx context.Context, project, name, snapName string) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s/snapshots/%s", url.PathEscape(name), url.PathEscape(snapName))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return op, err
}

// OpenExecWebSockets starts an interactive Incus exec operation and dials its I/O and control WebSockets
// over the exact same SSH Unix-socket or mTLS transport (GS02, BE03).
func (c *HTTPConnector) OpenExecWebSockets(ctx context.Context, project, name string, command []string, width, height int) (*websocket.Conn, *websocket.Conn, string, error) {
	if len(command) == 0 {
		command = []string{"/bin/sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi"}
	}
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 30
	}
	p := fmt.Sprintf("/1.0/instances/%s/exec", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"command":            command,
		"environment":        map[string]string{"TERM": "xterm-256color"},
		"interactive":        true,
		"wait-for-websocket": true,
		"width":              width,
		"height":             height,
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	if err != nil {
		return nil, nil, "", err
	}
	if op == nil || op.ID == "" {
		return nil, nil, "", errors.New("incus did not return an async exec operation")
	}

	var meta struct {
		FDS map[string]string `json:"fds"`
	}
	if err := json.Unmarshal(op.Metadata, &meta); err != nil {
		return nil, nil, op.ID, fmt.Errorf("parse exec operation metadata: %w", err)
	}
	secretIO := meta.FDS["0"]
	secretCtrl := meta.FDS["control"]
	if secretIO == "" {
		return nil, nil, op.ID, errors.New("missing fd 0 websocket secret in exec operation")
	}

	wsBase := strings.Replace(c.baseURL, "https://", "wss://", 1)
	wsBase = strings.Replace(wsBase, "http://", "ws://", 1)

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	if tr, ok := c.client.Transport.(*http.Transport); ok {
		dialer.NetDialContext = tr.DialContext
		dialer.TLSClientConfig = tr.TLSClientConfig
	}

	ioURL := fmt.Sprintf("%s/1.0/operations/%s/websocket?secret=%s", wsBase, url.PathEscape(op.ID), url.QueryEscape(secretIO))
	ioConn, _, err := dialer.DialContext(ctx, ioURL, nil)
	if err != nil {
		return nil, nil, op.ID, fmt.Errorf("dial exec I/O websocket: %w", err)
	}

	var ctrlConn *websocket.Conn
	if secretCtrl != "" {
		ctrlURL := fmt.Sprintf("%s/1.0/operations/%s/websocket?secret=%s", wsBase, url.PathEscape(op.ID), url.QueryEscape(secretCtrl))
		if cc, _, err := dialer.DialContext(ctx, ctrlURL, nil); err == nil {
			ctrlConn = cc
		}
	}
	return ioConn, ctrlConn, op.ID, nil
}

func (c *HTTPConnector) ListStoragePools(ctx context.Context) ([]StoragePool, error) {
	return c.StoragePoolsOn(ctx, "")
}

// StoragePoolsOn obtains pool capacity from the actual destination member.
func (c *HTTPConnector) StoragePoolsOn(ctx context.Context, member string) ([]StoragePool, error) {
	var pools []StoragePool
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/storage-pools?recursion=1", nil, "", &pools); err != nil {
		return nil, err
	}
	for i := range pools {
		var res struct {
			Space struct {
				Used  int64 `json:"used"`
				Total int64 `json:"total"`
			} `json:"space"`
		}
		p := fmt.Sprintf("/1.0/storage-pools/%s/resources", url.PathEscape(pools[i].Name))
		if member != "" {
			p += "?target=" + url.QueryEscape(member)
		}
		if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &res); err == nil && res.Space.Total > 0 {
			u, tot := res.Space.Used, res.Space.Total
			pools[i].SpaceUsed = &u
			pools[i].SpaceTotal = &tot
		}
	}
	return pools, nil
}

func (c *HTTPConnector) ListStorageVolumes(ctx context.Context, pool string) ([]StorageVolume, error) {
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes?recursion=1", url.PathEscape(pool))
	var vols []StorageVolume
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &vols); err != nil {
		return nil, err
	}

	var fetchIdx []int
	for i := range vols {
		vols[i].Pool = pool
		if q := vols[i].Config["size"]; q != "" {
			if b, ok := parseSizeBytes(q); ok {
				vols[i].QuotaBytes = &b
			}
		}
		if (vols[i].Type == "custom" || vols[i].Type == "container" || vols[i].Type == "virtual-machine") && !strings.Contains(vols[i].Name, "/") {
			fetchIdx = append(fetchIdx, i)
		}
	}

	// Fetch /state concurrently with a small bounded worker pool so hosts with
	// 40+ volumes over WAN SSH complete in <1s without starving the poll cycle.
	const maxWorkers = 6
	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	for _, idx := range fetchIdx {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()

			var st struct {
				Usage struct {
					Used  *int64 `json:"used"`
					Total *int64 `json:"total"`
				} `json:"usage"`
			}
			stPath := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s/state",
				url.PathEscape(pool), url.PathEscape(vols[i].Type), url.PathEscape(vols[i].Name))
			if vols[i].Project != "" && vols[i].Project != "default" {
				stPath += "?project=" + url.QueryEscape(vols[i].Project)
			}
			if _, _, err := c.doJSON(callCtx, http.MethodGet, stPath, nil, "", &st); err == nil {
				if st.Usage.Used != nil {
					u := *st.Usage.Used
					vols[i].UsageBytes = &u
				}
				if st.Usage.Total != nil && *st.Usage.Total > 0 && vols[i].QuotaBytes == nil {
					t := *st.Usage.Total
					vols[i].QuotaBytes = &t
				}
			}
		}(idx)
	}
	wg.Wait()
	return vols, nil
}

func (c *HTTPConnector) ListNetworks(ctx context.Context) ([]Network, error) {
	var nets []Network
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/networks?recursion=1", nil, "", &nets); err != nil {
		return nil, err
	}
	return nets, nil
}

func (c *HTTPConnector) ListProfiles(ctx context.Context, project string) ([]Profile, error) {
	p := "/1.0/profiles?recursion=1"
	if project != "" {
		p += "&project=" + url.QueryEscape(project)
	}
	var profs []Profile
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &profs); err != nil {
		return nil, err
	}
	return profs, nil
}

func (c *HTTPConnector) GetMetricsRaw(ctx context.Context) (string, error) {
	return c.GetMetricsRawForTarget(ctx, "")
}

// GetMetricsRawForTarget fetches /1.0/metrics, optionally scoped to a specific cluster member via ?target=.
func (c *HTTPConnector) GetMetricsRawForTarget(ctx context.Context, target string) (string, error) {
	endpoint := c.baseURL + "/1.0/metrics"
	if t := strings.TrimSpace(target); t != "" {
		endpoint += "?target=" + url.QueryEscape(t)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("metrics endpoint HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (c *HTTPConnector) GetOperation(ctx context.Context, id string) (*Operation, error) {
	var op Operation
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/operations/"+url.PathEscape(id), nil, "", &op); err != nil {
		return nil, err
	}
	return &op, nil
}

func (c *HTTPConnector) CreateProject(ctx context.Context, name, description string, config map[string]string) error {
	if config == nil {
		config = map[string]string{}
	}
	body := map[string]any{
		"name":        name,
		"description": description,
		"config":      config,
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, "/1.0/projects", body, "", nil)
	return err
}

func (c *HTTPConnector) UpdateProject(ctx context.Context, name, description string, config map[string]string) error {
	if config == nil {
		config = map[string]string{}
	}
	body := map[string]any{
		"description": description,
		"config":      config,
	}
	_, _, err := c.doJSON(ctx, http.MethodPut, "/1.0/projects/"+url.PathEscape(name), body, "", nil)
	return err
}

func (c *HTTPConnector) DeleteProject(ctx context.Context, name string) error {
	_, _, err := c.doJSON(ctx, http.MethodDelete, "/1.0/projects/"+url.PathEscape(name), nil, "", nil)
	return err
}

// PublishInstanceAsImage publishes a stopped instance as a reusable Incus image template (IM02).
func (c *HTTPConnector) PublishInstanceAsImage(ctx context.Context, project, instanceName, alias, description string, public bool) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := "/1.0/images?project=" + url.QueryEscape(project)
	aliases := []map[string]string{}
	if strings.TrimSpace(alias) != "" {
		aliases = append(aliases, map[string]string{
			"name":        strings.TrimSpace(alias),
			"description": description,
		})
	}
	body := map[string]any{
		"public":  public,
		"aliases": aliases,
		"properties": map[string]string{
			"description": description,
		},
		"source": map[string]any{
			"type": "instance",
			"name": instanceName,
		},
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// ReadInstanceFile reads a file or directory listing inside a running container or VM with incus-agent (GS06).
func (c *HTTPConnector) ReadInstanceFile(ctx context.Context, project, name, filePath string) ([]byte, string, error) {
	q := url.Values{"path": {filePath}}
	if project != "" {
		q.Set("project", project)
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?%s", url.PathEscape(name), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20)) // 16 MiB safety cap
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode >= 400 {
		return nil, "", fmt.Errorf("read file HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	ftype := resp.Header.Get("X-Incus-type")
	if ftype == "" {
		ftype = resp.Header.Get("X-LXD-type")
	}
	if ftype == "" {
		ftype = "file"
	}
	return raw, ftype, nil
}

// WriteInstanceFile pushes file contents into a running container or VM with incus-agent (GS06).
func (c *HTTPConnector) WriteInstanceFile(ctx context.Context, project, name, filePath string, data []byte, mode string) error {
	q := url.Values{"path": {filePath}}
	if project != "" {
		q.Set("project", project)
	}
	p := fmt.Sprintf("/1.0/instances/%s/files?%s", url.PathEscape(name), q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+p, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Incus-type", "file")
	req.Header.Set("X-Incus-write", "overwrite")
	if strings.TrimSpace(mode) != "" {
		req.Header.Set("X-Incus-mode", strings.TrimSpace(mode))
	} else {
		req.Header.Set("X-Incus-mode", "0644")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("write file HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func (c *HTTPConnector) ListImages(ctx context.Context, project string) ([]Image, error) {
	p := "/1.0/images?recursion=1"
	if project != "" {
		p += "&project=" + url.QueryEscape(project)
	}
	var imgs []Image
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &imgs); err != nil {
		return nil, err
	}
	if imgs == nil {
		imgs = []Image{}
	}
	return imgs, nil
}

func (c *HTTPConnector) DeleteImage(ctx context.Context, project, fingerprint string) (*Operation, error) {
	p := "/1.0/images/" + url.PathEscape(fingerprint)
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return op, err
}

func (c *HTTPConnector) CreateStorageVolume(ctx context.Context, pool, name, contentType, size, description string) error {
	if contentType == "" {
		contentType = "filesystem"
	}
	cfg := map[string]string{}
	if strings.TrimSpace(size) != "" {
		cfg["size"] = strings.TrimSpace(size)
	}
	body := map[string]any{
		"name":         name,
		"type":         "custom",
		"content_type": contentType,
		"description":  description,
		"config":       cfg,
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom", url.PathEscape(pool))
	_, _, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return err
}

func (c *HTTPConnector) DeleteStorageVolume(ctx context.Context, pool, volType, name string) error {
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s", url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(name))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

// CreateVolumeBackup creates a compressed backup archive of an independent custom storage volume (BK02).
func (c *HTTPConnector) CreateVolumeBackup(ctx context.Context, project, pool, name, backupName string, volumeOnly bool) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom/%s/backups?project=%s",
		url.PathEscape(pool), url.PathEscape(name), url.QueryEscape(project))
	body := map[string]any{
		"name":                  backupName,
		"volume_only":           volumeOnly,
		"compression_algorithm": "gzip",
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// DownloadVolumeBackup streams the exported custom volume tarball from Incus (BK02).
func (c *HTTPConnector) DownloadVolumeBackup(ctx context.Context, project, pool, name, backupName string) (io.ReadCloser, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom/%s/backups/%s/export?project=%s",
		url.PathEscape(pool), url.PathEscape(name), url.PathEscape(backupName), url.QueryEscape(project))
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return nil, err
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download volume backup HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return resp.Body, nil
}

func (c *HTTPConnector) DeleteVolumeBackup(ctx context.Context, project, pool, name, backupName string) (*Operation, error) {
	if project == "" {
		project = "default"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/custom/%s/backups/%s?project=%s",
		url.PathEscape(pool), url.PathEscape(name), url.PathEscape(backupName), url.QueryEscape(project))
	_, op, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return op, err
}

// SubscribeEvents opens a live WebSocket to /1.0/events?type=operation,lifecycle (OB05, AU04).
func (c *HTTPConnector) SubscribeEvents(ctx context.Context) (*websocket.Conn, error) {
	wsBase := strings.Replace(c.baseURL, "https://", "wss://", 1)
	wsBase = strings.Replace(wsBase, "http://", "ws://", 1)
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	if tr, ok := c.client.Transport.(*http.Transport); ok {
		dialer.NetDialContext = tr.DialContext
		dialer.TLSClientConfig = tr.TLSClientConfig
	}
	conn, _, err := dialer.DialContext(ctx, wsBase+"/1.0/events?type=operation,lifecycle", nil)
	if err != nil {
		return nil, fmt.Errorf("subscribe events: %w", err)
	}
	return conn, nil
}

// GetConsoleLog retrieves the instance console ring-buffer / boot log (GS02).
func (c *HTTPConnector) GetConsoleLog(ctx context.Context, project, name string) (string, error) {
	p := fmt.Sprintf("/1.0/instances/%s/console", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("console log HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return string(raw), nil
}

// OpenConsoleWebSockets connects to the Incus serial ("console") or VGA/SPICE ("vga") console (GS01, GS02).
func (c *HTTPConnector) OpenConsoleWebSockets(ctx context.Context, project, name, consoleType string, width, height int) (*websocket.Conn, *websocket.Conn, string, error) {
	if consoleType == "" {
		consoleType = "console"
	}
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 30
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
		return nil, nil, "", err
	}
	if op == nil || op.ID == "" {
		return nil, nil, "", errors.New("incus did not return an async console operation")
	}
	var meta struct {
		FDS map[string]string `json:"fds"`
	}
	if err := json.Unmarshal(op.Metadata, &meta); err != nil {
		return nil, nil, op.ID, fmt.Errorf("parse console metadata: %w", err)
	}
	secretIO := meta.FDS["0"]
	secretCtrl := meta.FDS["control"]
	if secretIO == "" {
		return nil, nil, op.ID, errors.New("missing fd 0 websocket secret in console operation")
	}
	ioConn, err := c.DialOperationWebSocket(ctx, op.ID, secretIO)
	if err != nil {
		return nil, nil, op.ID, err
	}
	var ctrlConn *websocket.Conn
	if secretCtrl != "" {
		if cc, err := c.DialOperationWebSocket(ctx, op.ID, secretCtrl); err == nil {
			ctrlConn = cc
		}
	}
	return ioConn, ctrlConn, op.ID, nil
}

func (c *HTTPConnector) CreateInstanceBackup(ctx context.Context, project, name, backupName string, instanceOnly, optimized bool) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s/backups", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"name":                  backupName,
		"instance_only":         instanceOnly,
		"optimized_storage":     optimized,
		"compression_algorithm": "gzip",
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

func (c *HTTPConnector) DownloadInstanceBackup(ctx context.Context, project, name, backupName string) (io.ReadCloser, error) {
	p := fmt.Sprintf("/1.0/instances/%s/backups/%s/export", url.PathEscape(name), url.PathEscape(backupName))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	// Use a dedicated client without the 30s timeout for streaming large backup tarballs.
	streamClient := &http.Client{Transport: c.client.Transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+p, nil)
	if err != nil {
		return nil, err
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("download backup HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return resp.Body, nil
}

func (c *HTTPConnector) DeleteInstanceBackup(ctx context.Context, project, name, backupName string) (*Operation, error) {
	p := fmt.Sprintf("/1.0/instances/%s/backups/%s", url.PathEscape(name), url.PathEscape(backupName))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	_, op, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return op, err
}

func (c *HTTPConnector) CreateStoragePool(ctx context.Context, name, driver, description string, config map[string]string) error {
	if config == nil {
		config = map[string]string{}
	}
	body := map[string]any{
		"name":        name,
		"driver":      driver,
		"description": description,
		"config":      config,
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, "/1.0/storage-pools", body, "", nil)
	return err
}

func (c *HTTPConnector) DeleteStoragePool(ctx context.Context, name string) error {
	_, _, err := c.doJSON(ctx, http.MethodDelete, "/1.0/storage-pools/"+url.PathEscape(name), nil, "", nil)
	return err
}

func (c *HTTPConnector) ResizeStorageVolume(ctx context.Context, pool, volType, name, newSize string) error {
	if volType == "" {
		volType = "custom"
	}
	p := fmt.Sprintf("/1.0/storage-pools/%s/volumes/%s/%s", url.PathEscape(pool), url.PathEscape(volType), url.PathEscape(name))
	var cur StorageVolume
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &cur); err != nil {
		return err
	}
	if cur.Config == nil {
		cur.Config = map[string]string{}
	}
	if strings.TrimSpace(newSize) == "" {
		delete(cur.Config, "size")
	} else {
		cur.Config["size"] = strings.TrimSpace(newSize)
	}
	body := map[string]any{
		"description": cur.Description,
		"config":      cur.Config,
	}
	_, _, err := c.doJSON(ctx, http.MethodPut, p, body, "", nil)
	return err
}

func (c *HTTPConnector) CreateNetwork(ctx context.Context, name, netType, description string, config map[string]string) error {
	return c.CreateNetworkForTarget(ctx, "", name, netType, description, config)
}

// CreateNetworkForTarget creates a network on a specific cluster member (?target=<member>)
// or commits a cluster-wide / standalone network when target is empty.
func (c *HTTPConnector) CreateNetworkForTarget(ctx context.Context, target, name, netType, description string, config map[string]string) error {
	if netType == "" {
		netType = "bridge"
	}
	if config == nil {
		config = map[string]string{}
	}
	body := map[string]any{
		"name":        name,
		"type":        netType,
		"description": description,
		"config":      config,
	}
	p := "/1.0/networks"
	if strings.TrimSpace(target) != "" {
		p += "?target=" + url.QueryEscape(strings.TrimSpace(target))
	}
	_, _, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return err
}

func (c *HTTPConnector) DeleteNetwork(ctx context.Context, name string) error {
	_, _, err := c.doJSON(ctx, http.MethodDelete, "/1.0/networks/"+url.PathEscape(name), nil, "", nil)
	return err
}

func (c *HTTPConnector) ListNetworkLeases(ctx context.Context, network string) ([]NetworkLease, error) {
	var leases []NetworkLease
	p := fmt.Sprintf("/1.0/networks/%s/leases", url.PathEscape(network))
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &leases); err != nil {
		return nil, err
	}
	if leases == nil {
		leases = []NetworkLease{}
	}
	return leases, nil
}

func (c *HTTPConnector) ListNetworkForwards(ctx context.Context, network string) ([]NetworkForward, error) {
	var fwds []NetworkForward
	p := fmt.Sprintf("/1.0/networks/%s/forwards?recursion=1", url.PathEscape(network))
	if _, _, err := c.doJSON(ctx, http.MethodGet, p, nil, "", &fwds); err != nil {
		return nil, err
	}
	if fwds == nil {
		fwds = []NetworkForward{}
	}
	return fwds, nil
}

func (c *HTTPConnector) CreateNetworkForward(ctx context.Context, network string, fwd NetworkForward) error {
	p := fmt.Sprintf("/1.0/networks/%s/forwards", url.PathEscape(network))
	_, _, err := c.doJSON(ctx, http.MethodPost, p, fwd, "", nil)
	return err
}

func (c *HTTPConnector) DeleteNetworkForward(ctx context.Context, network, listenAddr string) error {
	p := fmt.Sprintf("/1.0/networks/%s/forwards/%s", url.PathEscape(network), url.PathEscape(listenAddr))
	_, _, err := c.doJSON(ctx, http.MethodDelete, p, nil, "", nil)
	return err
}

func (c *HTTPConnector) ListNetworkACLs(ctx context.Context) ([]NetworkACL, error) {
	var acls []NetworkACL
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/network-acls?recursion=1", nil, "", &acls); err != nil {
		return nil, err
	}
	if acls == nil {
		acls = []NetworkACL{}
	}
	return acls, nil
}

func (c *HTTPConnector) CreateNetworkACL(ctx context.Context, acl NetworkACL) error {
	_, _, err := c.doJSON(ctx, http.MethodPost, "/1.0/network-acls", acl, "", nil)
	return err
}

func (c *HTTPConnector) DeleteNetworkACL(ctx context.Context, name string) error {
	_, _, err := c.doJSON(ctx, http.MethodDelete, "/1.0/network-acls/"+url.PathEscape(name), nil, "", nil)
	return err
}

// CreateClusterJoinToken requests a one-time join token for adding a new member to a native Incus cluster (CL01).
func (c *HTTPConnector) CreateClusterJoinToken(ctx context.Context, memberName string) (string, error) {
	_, op, err := c.doJSON(ctx, http.MethodPost, "/1.0/cluster/members", map[string]any{"server_name": memberName}, "", nil)
	if err != nil {
		return "", err
	}
	if op == nil || len(op.Metadata) == 0 {
		return "", errors.New("cluster did not return a join token")
	}
	return string(op.Metadata), nil
}

// SetClusterMemberState runs evacuate or restore on a cluster member (CL07, CL08).
func (c *HTTPConnector) SetClusterMemberState(ctx context.Context, memberName, action string) (*Operation, error) {
	p := fmt.Sprintf("/1.0/cluster/members/%s/state", url.PathEscape(memberName))
	_, op, err := c.doJSON(ctx, http.MethodPost, p, map[string]any{"action": action}, "", nil)
	return op, err
}

func (c *HTTPConnector) ListClusterMembers(ctx context.Context) ([]ClusterMember, error) {
	var members []ClusterMember
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/cluster/members?recursion=1", nil, "", &members); err != nil {
		return nil, err
	}
	return members, nil
}

// MigrateInstanceIntraCluster moves an instance between members of the same native Incus cluster.
func (c *HTTPConnector) MigrateInstanceIntraCluster(ctx context.Context, project, name, targetMember, targetName, targetPool string, live, instanceOnly bool) (*Operation, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if targetMember != "" {
		q.Set("target", targetMember)
	}
	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(name))
	if encoded := q.Encode(); encoded != "" {
		p += "?" + encoded
	}
	if targetName == "" {
		targetName = name
	}
	body := map[string]any{
		"name":          targetName,
		"migration":     true,
		"live":          live,
		"instance_only": instanceOnly,
	}
	if targetPool != "" {
		body["pool"] = targetPool
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	return op, err
}

// StartMigrationSource initiates an outgoing migration operation on the source Incus host and returns
// its async operation plus the per-channel WebSocket secrets (e.g. "control", "fs", "criu").
func (c *HTTPConnector) StartMigrationSource(ctx context.Context, project, name string, live, instanceOnly, refresh bool) (*Operation, map[string]string, error) {
	p := fmt.Sprintf("/1.0/instances/%s", url.PathEscape(name))
	if project != "" {
		p += "?project=" + url.QueryEscape(project)
	}
	body := map[string]any{
		"migration":     true,
		"live":          live,
		"instance_only": instanceOnly,
		"refresh":       refresh,
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	if err != nil {
		return nil, nil, err
	}
	if op == nil || op.ID == "" {
		return nil, nil, errors.New("source host did not return an async migration operation")
	}
	secrets, err := parseMigrationSecrets(op.Metadata)
	if err != nil {
		return op, nil, fmt.Errorf("parse source migration secrets: %w", err)
	}
	return op, secrets, nil
}

// StartMigrationTarget prepares the target Incus host to receive a pushed migration stream and returns
// its async operation plus the per-channel WebSocket secrets.
func (c *HTTPConnector) StartMigrationTarget(ctx context.Context, project string, spec MigrationTargetSpec) (*Operation, map[string]string, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if spec.TargetMember != "" {
		q.Set("target", spec.TargetMember)
	}
	p := "/1.0/instances"
	if encoded := q.Encode(); encoded != "" {
		p += "?" + encoded
	}

	body := map[string]any{
		"name":         spec.Name,
		"description":  spec.Description,
		"type":         spec.Type,
		"architecture": spec.Architecture,
		"ephemeral":    spec.Ephemeral,
		"profiles":     spec.Profiles,
		"config":       spec.Config,
		"devices":      spec.Devices,
		"source": map[string]any{
			"type":          "migration",
			"mode":          "push",
			"live":          spec.Live,
			"instance_only": spec.InstanceOnly,
			"refresh":       spec.Refresh,
		},
	}
	_, op, err := c.doJSON(ctx, http.MethodPost, p, body, "", nil)
	if err != nil {
		return nil, nil, err
	}
	if op == nil || op.ID == "" {
		return nil, nil, errors.New("target host did not return an async migration operation")
	}
	secrets, err := parseMigrationSecrets(op.Metadata)
	if err != nil {
		return op, nil, fmt.Errorf("parse target migration secrets: %w", err)
	}
	return op, secrets, nil
}

// DialOperationWebSocket opens a WebSocket stream to /1.0/operations/{opID}/websocket?secret=...
// over the exact same SSH Unix-socket or mTLS transport used by this connector.
func (c *HTTPConnector) DialOperationWebSocket(ctx context.Context, opID, secret string) (*websocket.Conn, error) {
	wsBase := strings.Replace(c.baseURL, "https://", "wss://", 1)
	wsBase = strings.Replace(wsBase, "http://", "ws://", 1)

	dialer := websocket.Dialer{
		HandshakeTimeout: 15 * time.Second,
		ReadBufferSize:   65536,
		WriteBufferSize:  65536,
	}
	if tr, ok := c.client.Transport.(*http.Transport); ok {
		dialer.NetDialContext = tr.DialContext
		dialer.TLSClientConfig = tr.TLSClientConfig
	}

	wsURL := fmt.Sprintf("%s/1.0/operations/%s/websocket?secret=%s", wsBase, url.PathEscape(opID), url.QueryEscape(secret))
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("dial operation websocket %s: %w", opID, err)
	}
	return conn, nil
}

// WaitOperation polls GetOperation until the async operation finishes (or ctx is cancelled).
// Polling avoids HTTP client timeout limits on multi-minute storage migrations.
func (c *HTTPConnector) WaitOperation(ctx context.Context, id string) (*Operation, error) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		op, err := c.GetOperation(ctx, id)
		if err != nil {
			// If Incus already pruned a finished operation, return nil error only if not cancelled.
			return nil, err
		}
		// Incus operation status codes: 100=Created, 103=Running, 104=Cancelling, 200=Success, 400=Failure, 401=Cancelled.
		if op.StatusCode >= 200 {
			if op.StatusCode != 200 {
				msg := op.Err
				if msg == "" {
					msg = op.Status
				}
				return op, fmt.Errorf("incus operation %s failed (%d): %s", id, op.StatusCode, msg)
			}
			return op, nil
		}
		select {
		case <-ctx.Done():
			return op, ctx.Err()
		case <-ticker.C:
		}
	}
}

func parseMigrationSecrets(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty operation metadata")
	}
	// Incus returns migration secrets directly as {"control":"...","fs":"..."} in op.Metadata.
	var direct map[string]string
	if err := json.Unmarshal(raw, &direct); err == nil && len(direct) > 0 {
		return direct, nil
	}
	// Fallback: some endpoints nest them under "metadata" or "fds".
	var nested map[string]any
	if err := json.Unmarshal(raw, &nested); err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for k, v := range nested {
		if s, ok := v.(string); ok && s != "" {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no websocket secrets found in operation metadata: %s", string(raw))
	}
	return out, nil
}

func (c *HTTPConnector) CancelOperation(ctx context.Context, id string) error {
	_, _, err := c.doJSON(ctx, http.MethodDelete, "/1.0/operations/"+url.PathEscape(id), nil, "", nil)
	return err
}

func (c *HTTPConnector) Close() error {
	c.sshMu.Lock()
	defer c.sshMu.Unlock()
	if c.sshClient != nil {
		err := c.sshClient.Close()
		c.sshClient = nil
		return err
	}
	return nil
}

// parseSizeBytes parses human-readable Incus sizes like "48GiB", "660GiB", "1024MiB".
func parseSizeBytes(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	units := []struct {
		suffix string
		mult   int64
	}{
		{"TiB", 1 << 40}, {"TB", 1_000_000_000_000},
		{"GiB", 1 << 30}, {"GB", 1_000_000_000},
		{"MiB", 1 << 20}, {"MB", 1_000_000},
		{"KiB", 1 << 10}, {"KB", 1_000},
		{"B", 1},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			var val float64
			if _, err := fmt.Sscanf(numStr, "%f", &val); err == nil {
				return int64(val * float64(u.mult)), true
			}
		}
	}
	return 0, false
}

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

func RootDiskSize(inst *Instance) int64 {
	var usage int64
	if inst.State != nil {
		usage = int64(inst.State.Disk["root"].Usage)
	}
	quota, _ := parseSizeBytes(inst.ExpandedDevices["root"]["size"])
	return max(usage, quota)
}

// ResourcesOn queries the destination, which may differ from the API endpoint.
func (c *HTTPConnector) ResourcesOn(ctx context.Context, member string) (*HostResources, error) {
	var res HostResources
	_, _, err := c.doJSON(ctx, http.MethodGet, "/1.0/resources?target="+url.QueryEscape(member), nil, "", &res)
	return &res, err
}

// MemoryLimitBytes returns zero when no explicit byte quantity is available.
func MemoryLimitBytes(inst *Instance) int64 {
	n, _ := parseSizeBytes(inst.ExpandedConfig["limits.memory"])
	return n
}
