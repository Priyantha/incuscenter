package incus

import (
	"context"
	"fmt"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

// DemoConnector simulates realistic OVH Incus 7.0.2 LTS hosts (incus01 production-standby & incus02 dev)
// so IncusCenter can be explored and verified locally without touching production servers.
type DemoConnector struct {
	mu             sync.RWMutex
	hostName       string
	isProd         bool
	demoOS         string // ubuntu, debian, incusos
	subnetBase     string
	startTime      time.Time
	instances      map[string]*Instance
	volumes        []StorageVolume
	networks       []Network
	profiles       []Profile
	counters       map[string]*demoCounterState
	operations     map[string]*Operation
	snapshots      map[string][]Snapshot
	incusOSUpdate  map[string]any
	incusOSLogging map[string]any
	incusOSNetwork map[string]any
	incusOSApps    []IncusOSApplication
	demoServerCfg  map[string]string
}

type demoCounterState struct {
	cpuSec     float64
	diskReads  float64
	diskWrites float64
	diskReadB  float64
	diskWriteB float64
	netRxB     float64
	netTxB     float64
	baseLoad   float64
}

// NewDemoConnector builds a simulated Incus 7.0.2 LTS host (defaults to Ubuntu).
func NewDemoConnector(hostName string, isProd bool) *DemoConnector {
	return NewDemoConnectorWithOS(hostName, isProd, "ubuntu")
}

// NewDemoConnectorWithOS builds a simulated Incus 7.0.2 LTS host running ubuntu, debian, or incusos.
func NewDemoConnectorWithOS(hostName string, isProd bool, demoOS string) *DemoConnector {
	demoOS = strings.ToLower(strings.TrimSpace(demoOS))
	switch demoOS {
	case "debian", "incusos":
	default:
		demoOS = "ubuntu"
	}
	subnetBase := "10.20.2"
	if isProd {
		subnetBase = "10.20.1"
	}

	d := &DemoConnector{
		hostName:   hostName,
		isProd:     isProd,
		demoOS:     demoOS,
		subnetBase: subnetBase,
		startTime:  time.Now().Add(-72 * time.Hour),
		instances:  make(map[string]*Instance),
		counters:   make(map[string]*demoCounterState),
		operations: make(map[string]*Operation),
		snapshots:  make(map[string][]Snapshot),
	}
	d.seed()
	if demoOS == "incusos" {
		d.initIncusOSDemoState()
	}
	return d
}

func (d *DemoConnector) seed() {
	giB := int64(1 << 30)
	miB := int64(1 << 20)

	d.profiles = []Profile{
		{
			Name:        "default",
			Description: "Default unprivileged Incus profile (ZFS local pool)",
			Config: map[string]string{
				"security.nesting":           "false",
				"security.privileged":        "false",
				"limits.cpu":                 "4",
				"limits.memory":              "4GiB",
				"boot.autostart":             "true",
				"snapshots.schedule":         "@daily",
				"snapshots.expiry":           "7d",
			},
			Devices: map[string]map[string]string{
				"root": {"type": "disk", "path": "/", "pool": "local", "size": "32GiB"},
				"eth0": {"type": "nic", "network": "incusbr0", "name": "eth0"},
			},
		},
		{
			Name:        "app-edge",
			Description: "DemoApp isolated application bridge profile with MAC/IP filtering",
			Config: map[string]string{
				"security.protection.delete": "true",
				"boot.autostart":             "true",
				"boot.autostart.priority":    "50",
			},
			Devices: map[string]map[string]string{
				"eth0": {
					"type":                   "nic",
					"network":                "appnet0",
					"security.mac_filtering": "true",
					"security.ipv4_filtering": "true",
				},
			},
		},
	}

	varnishRAM := "4GiB"
	varnishMemTotal := 4 * giB
	if d.isProd {
		varnishRAM = "24GiB"
		varnishMemTotal = 24 * giB
	}

	type spec struct {
		name      string
		ipLast    string
		cpu       string
		mem       string
		memTotal  int64
		memUsed   int64
		rootQuota string
		rootUsed  int64
		desc      string
		kind      WorkloadKind
		baseLoad  float64
		extraVols []string
		protected bool
	}

	specs := []spec{
		{"app-gateway", "5", "2", "2GiB", 2 * giB, 420 * miB, "8GiB", 1800 * miB, "Nginx TLS, HTTP/3 QUIC, SNI host routing", WorkloadContainer, 0.14, []string{"app-acme"}, true},
		{"app-web", "10", "8", "24GiB", 24 * giB, 6800 * miB, "48GiB", 14200 * miB, "Apache, PHP 8.6, Astro frontend & Modern CMS", WorkloadContainer, 0.42, []string{"app-public-artifacts"}, true},
		{"app-db", "20", "8", "24GiB", 24 * giB, 14600 * miB, "16GiB", 4100 * miB, "MariaDB 11.8 & authenticated Redis", WorkloadContainer, 0.55, []string{"app-db-data"}, true},
		{"app-content", "30", "2", "2GiB", 2 * giB, 340 * miB, "16GiB", 2200 * miB, "Read-only media origin for cdn.example.com", WorkloadContainer, 0.08, []string{"app-media-originals", "app-media-published"}, true},
		{"app-varnish", "40", "2", varnishRAM, varnishMemTotal, varnishMemTotal / 3, "8GiB", 1100 * miB, "Varnish photo & LiveUpdates cache", WorkloadContainer, 0.22, nil, true},
		{"app-mediaworker", "50", "4", "8GiB", 8 * giB, 2100 * miB, "24GiB", 6400 * miB, "ImageMagick variant generator & Messenger workers", WorkloadContainer, 0.30, []string{"app-media-originals", "app-media-published", "app-media-inbox", "app-media-work", "app-public-artifacts"}, true},
		{"app-realtime", "60", "2", "2GiB", 2 * giB, 280 * miB, "8GiB", 950 * miB, "Centrifugo WebSocket realtime server", WorkloadContainer, 0.10, nil, true},
		{"app-search", "70", "4", "4GiB", 4 * giB, 1450 * miB, "8GiB", 1300 * miB, "Sphinx full-text search indexes", WorkloadContainer, 0.18, []string{"app-search-data"}, true},
		{"uptime-kuma-oci", "80", "1", "1GiB", 1 * giB, 195 * miB, "4GiB", 420 * miB, "OCI application container (louislam/uptime-kuma:1)", WorkloadOCI, 0.05, []string{"uptime-kuma-data"}, false},
		{"sandbox-docker-vm", "90", "4", "8GiB", 8 * giB, 3200 * miB, "64GiB", 18500 * miB, "Ubuntu 26.04 VM for isolated Docker Compose testing", WorkloadVM, 0.25, nil, false},
	}

	var usedByEdge []string
	for idx, sp := range specs {
		instType := "container"
		if sp.kind == WorkloadVM {
			instType = "virtual-machine"
		}
		cfg := map[string]string{
			"limits.cpu":                 sp.cpu,
			"limits.memory":              sp.mem,
			"image.os":                   "Ubuntu",
			"image.release":              "26.04",
			"security.protection.delete": fmt.Sprintf("%t", sp.protected),
		}
		if sp.kind == WorkloadOCI {
			cfg["volatile.container.oci"] = "true"
			cfg["oci.entrypoint"] = "node server/server.js"
			cfg["environment.UPTIME_KUMA_PORT"] = "3001"
			cfg["image.description"] = "docker.io/louislam/uptime-kuma:1"
		}

		expCfg := map[string]string{
			"security.nesting":    "false",
			"security.privileged": "false",
			"boot.autostart":      "true",
			"snapshots.schedule":  "@daily",
			"snapshots.expiry":    "7d",
		}
		for k, v := range cfg {
			expCfg[k] = v
		}

		ip := fmt.Sprintf("%s.%s", d.subnetBase, sp.ipLast)
		devs := map[string]map[string]string{
			"root": {"type": "disk", "path": "/", "pool": "local", "size": sp.rootQuota},
			"eth0": {"type": "nic", "network": "appnet0", "ipv4.address": ip},
		}
		for _, vName := range sp.extraVols {
			devs[vName] = map[string]string{
				"type":   "disk",
				"pool":   "local",
				"source": vName,
				"path":   "/mnt/" + vName,
			}
		}

		st := &InstanceState{
			Status:     "Running",
			StatusCode: 103,
			PID:        int64(2400 + idx*37),
			Processes:  int64(18 + idx*7),
		}
		st.Memory.Usage = sp.memUsed
		st.Memory.UsagePeak = int64(float64(sp.memUsed) * 1.18)
		st.Memory.Total = sp.memTotal
		st.Disk = map[string]struct {
			Usage int64 `json:"usage"`
			Total int64 `json:"total"`
		}{
			"root": {Usage: sp.rootUsed, Total: mustSize(sp.rootQuota)},
		}
		st.Network = map[string]struct {
			Addresses []struct {
				Family  string `json:"family"`
				Address string `json:"address"`
				Netmask string `json:"netmask"`
				Scope   string `json:"scope"`
			} `json:"addresses"`
			Counters struct {
				BytesReceived   int64 `json:"bytes_received"`
				BytesSent       int64 `json:"bytes_sent"`
				PacketsReceived int64 `json:"packets_received"`
				PacketsSent     int64 `json:"packets_sent"`
			} `json:"counters"`
			Hwaddr string `json:"hwaddr"`
			State  string `json:"state"`
			Type   string `json:"type"`
		}{
			"eth0": {
				Addresses: []struct {
					Family  string `json:"family"`
					Address string `json:"address"`
					Netmask string `json:"netmask"`
					Scope   string `json:"scope"`
				}{
					{Family: "inet", Address: ip, Netmask: "24", Scope: "global"},
				},
				Hwaddr: fmt.Sprintf("00:16:3e:aa:%02x:%02x", boolInt(d.isProd)+1, idx+10),
				State:  "up",
				Type:   "broadcast",
			},
		}

		inst := &Instance{
			Name:            sp.name,
			Project:         "default",
			Description:     sp.desc,
			Type:            instType,
			WorkloadKind:    sp.kind,
			Status:          "Running",
			Architecture:    "x86_64",
			Profiles:        []string{"default", "app-edge"},
			Config:          cfg,
			ExpandedConfig:  expCfg,
			Devices:         devs,
			ExpandedDevices: devs,
			CreatedAt:       d.startTime.Add(time.Duration(idx) * time.Hour),
			LastUsedAt:      time.Now().Add(-time.Duration(idx*3) * time.Minute),
			Location:        d.hostName,
			ETag:            fmt.Sprintf(`"%s-v1"`, sp.name),
			Protected:       sp.protected,
			State:           st,
		}
		d.instances[sp.name] = inst
		d.counters[sp.name] = &demoCounterState{
			cpuSec:     float64(1200 + idx*410),
			diskReads:  float64(45000 + idx*9000),
			diskWrites: float64(22000 + idx*6500),
			diskReadB:  float64((180 + idx*40) * 1024 * 1024),
			diskWriteB: float64((95 + idx*25) * 1024 * 1024),
			netRxB:     float64((640 + idx*120) * 1024 * 1024),
			netTxB:     float64((520 + idx*110) * 1024 * 1024),
			baseLoad:   sp.baseLoad,
		}
		usedByEdge = append(usedByEdge, "/1.0/instances/"+sp.name)
	}

	d.profiles[0].UsedBy = usedByEdge
	d.profiles[1].UsedBy = usedByEdge

	origQuota, origUsed := 32*giB, 6*giB
	pubQuota, pubUsed := 32*giB, 9*giB
	if d.isProd {
		origQuota, origUsed = 660*giB, 512*giB
		pubQuota, pubUsed = 180*giB, 118*giB
	}
	dbQuota, dbUsed := 128*giB, 44*giB
	inboxQuota, inboxUsed := 16*giB, 1*giB
	workQuota, workUsed := 32*giB, 3*giB
	searchQuota, searchUsed := 16*giB, 5*giB
	acmeQuota, acmeUsed := 1*giB, 42*miB
	pubArtQuota, pubArtUsed := 2*giB, 310*miB
	kumaQuota, kumaUsed := 4*giB, 280*miB

	d.volumes = []StorageVolume{
		{Pool: "local", Name: "app-db-data", Type: "custom", ContentType: "filesystem", Description: "MariaDB persistent datadir", Config: map[string]string{"size": "128GiB"}, UsedBy: []string{"/1.0/instances/app-db"}, UsageBytes: &dbUsed, QuotaBytes: &dbQuota},
		{Pool: "local", Name: "app-media-originals", Type: "custom", ContentType: "filesystem", Description: "Original photo archive", Config: map[string]string{"size": fmt.Sprintf("%dGiB", origQuota/giB)}, UsedBy: []string{"/1.0/instances/app-content", "/1.0/instances/app-mediaworker"}, UsageBytes: &origUsed, QuotaBytes: &origQuota},
		{Pool: "local", Name: "app-media-published", Type: "custom", ContentType: "filesystem", Description: "Published media & variant cache", Config: map[string]string{"size": fmt.Sprintf("%dGiB", pubQuota/giB)}, UsedBy: []string{"/1.0/instances/app-content", "/1.0/instances/app-mediaworker"}, UsageBytes: &pubUsed, QuotaBytes: &pubQuota},
		{Pool: "local", Name: "app-media-inbox", Type: "custom", ContentType: "filesystem", Description: "Upload inbox staging", Config: map[string]string{"size": "16GiB"}, UsedBy: []string{"/1.0/instances/app-mediaworker"}, UsageBytes: &inboxUsed, QuotaBytes: &inboxQuota},
		{Pool: "local", Name: "app-media-work", Type: "custom", ContentType: "filesystem", Description: "Disposable transcoding workspace", Config: map[string]string{"size": "32GiB"}, UsedBy: []string{"/1.0/instances/app-mediaworker"}, UsageBytes: &workUsed, QuotaBytes: &workQuota},
		{Pool: "local", Name: "app-search-data", Type: "custom", ContentType: "filesystem", Description: "Sphinx rebuildable indexes", Config: map[string]string{"size": "16GiB"}, UsedBy: []string{"/1.0/instances/app-search"}, UsageBytes: &searchUsed, QuotaBytes: &searchQuota},
		{Pool: "local", Name: "app-acme", Type: "custom", ContentType: "filesystem", Description: "ACME HTTP-01 challenge store", Config: map[string]string{"size": "1GiB"}, UsedBy: []string{"/1.0/instances/app-gateway"}, UsageBytes: &acmeUsed, QuotaBytes: &acmeQuota},
		{Pool: "local", Name: "app-public-artifacts", Type: "custom", ContentType: "filesystem", Description: "Sitemaps & ads.txt shared volume", Config: map[string]string{"size": "2GiB"}, UsedBy: []string{"/1.0/instances/app-web", "/1.0/instances/app-mediaworker"}, UsageBytes: &pubArtUsed, QuotaBytes: &pubArtQuota},
		{Pool: "local", Name: "uptime-kuma-data", Type: "custom", ContentType: "filesystem", Description: "Independent OCI volume for Uptime Kuma", Config: map[string]string{"size": "4GiB"}, UsedBy: []string{"/1.0/instances/uptime-kuma-oci"}, UsageBytes: &kumaUsed, QuotaBytes: &kumaQuota},
	}

	vrackIP := "10.99.0.2/30"
	if d.isProd {
		vrackIP = "10.99.0.1/30"
	}
	d.networks = []Network{
		{
			Name:        "appnet0",
			Type:        "bridge",
			Managed:     true,
			Status:      "Created",
			Description: "Isolated DemoApp application bridge (IPv4-only, MAC/IP filtered)",
			Config: map[string]string{
				"ipv4.address": d.subnetBase + ".1/24",
				"ipv4.nat":     "true",
				"ipv6.address": "none",
			},
			UsedBy: usedByEdge,
		},
		{
			Name:        "incusbr0",
			Type:        "bridge",
			Managed:     true,
			Status:      "Created",
			Description: "Default Incus management bridge",
			Config: map[string]string{
				"ipv4.address": fmt.Sprintf("10.10.%d.1/24", boolInt(!d.isProd)+1),
				"ipv4.nat":     "true",
			},
		},
		{
			Name:        "vlan2370",
			Type:        "physical",
			Managed:     false,
			Status:      "Created",
			Description: "OVH vRack private host interconnect (external)",
			Config: map[string]string{
				"ipv4.address": vrackIP,
				"mtu":          "1500",
			},
		},
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func mustSize(s string) int64 {
	v, _ := parseSizeBytes(s)
	return v
}

func (d *DemoConnector) GetServerInfo(_ context.Context) (*ServerInfo, error) {
	info := &ServerInfo{
		APIExtensions: []string{
			"instance_oci",
			"instance_oci_entrypoint",
			"storage_buckets",
			"cluster_rebalance",
			"projects_limits",
			"network_acls",
			"instances_stateful_stop",
			"storage_volume_dependent",
		},
		APIStatus:  "stable",
		APIVersion: "1.0",
		Auth:       "trusted",
	}
	info.Environment.Architectures = []string{"x86_64"}
	info.Environment.Driver = "lxc | qemu"
	info.Environment.DriverVersion = "6.0.4 | 9.2.1"
	info.Environment.Kernel = "Linux"
	switch d.demoOS {
	case "incusos":
		info.Environment.KernelVersion = "6.12.18-incusos"
		info.Environment.OSName = "IncusOS"
		info.Environment.OSVersion = "20260415.1"
	case "debian":
		info.Environment.KernelVersion = "6.12.12-amd64"
		info.Environment.OSName = "Debian GNU/Linux"
		info.Environment.OSVersion = "13 (trixie)"
	default:
		info.Environment.KernelVersion = "6.14.0-22-generic"
		info.Environment.OSName = "Ubuntu"
		info.Environment.OSVersion = "26.04.1 LTS"
	}
	info.Environment.ServerName = d.hostName
	info.Environment.ServerVersion = "7.0.2"
	info.Environment.Storage = "zfs"
	return info, nil
}

func (d *DemoConnector) GetResources(_ context.Context) (*HostResources, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	giB := int64(1 << 30)
	res := &HostResources{}
	res.CPU.Architecture = "x86_64"
	res.CPU.Total = 32
	res.Memory.Total = 128 * giB

	var sumMem int64 = 16 * giB // Host OS + ZFS ARC (16 GiB)
	for _, inst := range d.instances {
		if inst.Status == "Running" && inst.State != nil {
			sumMem += inst.State.Memory.Usage
		}
	}
	res.Memory.Used = sumMem
	res.Storage.Total = 4
	return res, nil
}

func (d *DemoConnector) ListProjects(_ context.Context) ([]Project, error) {
	return []Project{
		{
			Name:        "default",
			Description: "Primary DemoApp & infrastructure project",
			Config: map[string]string{
				"features.images":          "true",
				"features.profiles":        "true",
				"features.storage.volumes": "true",
			},
		},
	}, nil
}

func (d *DemoConnector) ListInstances(_ context.Context, _ string) ([]Instance, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	out := make([]Instance, 0, len(d.instances))
	for _, inst := range d.instances {
		cp := *inst
		cp.ConfigOrigins = ComputeConfigOrigins(&cp, d.profiles)
		out = append(out, cp)
	}
	return out, nil
}

func (d *DemoConnector) GetInstance(_ context.Context, _, name string) (*Instance, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	inst, ok := d.instances[name]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	cp := *inst
	cp.ConfigOrigins = ComputeConfigOrigins(&cp, d.profiles)
	return &cp, nil
}

func (d *DemoConnector) CreateOCIInstance(_ context.Context, spec OCIDeploySpec) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if spec.Name == "" {
		return nil, fmt.Errorf("instance name is required")
	}
	if _, exists := d.instances[spec.Name]; exists {
		return nil, fmt.Errorf("instance %q already exists", spec.Name)
	}
	if spec.Project == "" {
		spec.Project = "default"
	}

	giB := int64(1 << 30)
	miB := int64(1 << 20)
	cpu := spec.CPULimit
	if cpu == "" {
		cpu = "1"
	}
	mem := spec.MemoryLimit
	if mem == "" {
		mem = "1GiB"
	}
	memTotal := mustSize(mem)
	if memTotal <= 0 {
		memTotal = giB
	}

	cfg := map[string]string{
		"volatile.container.oci": "true",
		"limits.cpu":             cpu,
		"limits.memory":          mem,
		"image.description":      fmt.Sprintf("%s/%s:%s", spec.Registry, spec.Repository, spec.Tag),
	}
	if spec.Entrypoint != "" {
		cfg["oci.entrypoint"] = spec.Entrypoint
	}
	for k, v := range spec.Env {
		cfg["environment."+k] = v
	}

	expCfg := map[string]string{
		"security.nesting":    "false",
		"security.privileged": "false",
	}
	for k, v := range cfg {
		expCfg[k] = v
	}

	netName := spec.Network
	if netName == "" {
		netName = "appnet0"
	}
	ip := fmt.Sprintf("%s.%d", d.subnetBase, 100+len(d.instances))
	devs := map[string]map[string]string{
		"root": {"type": "disk", "path": "/", "pool": "local", "size": "4GiB"},
		"eth0": {"type": "nic", "network": netName, "ipv4.address": ip},
	}

	for i, vm := range spec.Volumes {
		if vm.VolumeName == "" || vm.MountPath == "" {
			continue
		}
		pool := vm.Pool
		if pool == "" {
			pool = "local"
		}
		devs[fmt.Sprintf("vol%d", i)] = map[string]string{
			"type":   "disk",
			"pool":   pool,
			"source": vm.VolumeName,
			"path":   vm.MountPath,
		}
		if vm.CreateNew {
			q := mustSize(vm.Size)
			if q <= 0 {
				q = 4 * giB
			}
			u := 32 * miB
			d.volumes = append(d.volumes, StorageVolume{
				Pool:        pool,
				Name:        vm.VolumeName,
				Type:        "custom",
				ContentType: "filesystem",
				Description: "Independent OCI volume for " + spec.Name,
				Config:      map[string]string{"size": vm.Size},
				UsedBy:      []string{"/1.0/instances/" + spec.Name},
				UsageBytes:  &u,
				QuotaBytes:  &q,
			})
		}
	}

	for i, p := range spec.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		listen := p.ListenAddress
		if listen == "" {
			listen = "127.0.0.1"
		}
		devs[fmt.Sprintf("port-%d", i)] = map[string]string{
			"type":    "proxy",
			"listen":  fmt.Sprintf("%s:%s:%d", proto, listen, p.ListenPort),
			"connect": fmt.Sprintf("%s:127.0.0.1:%d", proto, p.TargetPort),
		}
	}

	status := "Stopped"
	statusCode := 102
	if spec.StartNow {
		status = "Running"
		statusCode = 103
	}

	st := &InstanceState{
		Status:     status,
		StatusCode: statusCode,
		PID:        int64(4200 + len(d.instances)*19),
		Processes:  6,
	}
	st.Memory.Usage = 110 * miB
	st.Memory.Total = memTotal
	st.Disk = map[string]struct {
		Usage int64 `json:"usage"`
		Total int64 `json:"total"`
	}{"root": {Usage: 240 * miB, Total: 4 * giB}}
	st.Network = map[string]struct {
		Addresses []struct {
			Family  string `json:"family"`
			Address string `json:"address"`
			Netmask string `json:"netmask"`
			Scope   string `json:"scope"`
		} `json:"addresses"`
		Counters struct {
			BytesReceived   int64 `json:"bytes_received"`
			BytesSent       int64 `json:"bytes_sent"`
			PacketsReceived int64 `json:"packets_received"`
			PacketsSent     int64 `json:"packets_sent"`
		} `json:"counters"`
		Hwaddr string `json:"hwaddr"`
		State  string `json:"state"`
		Type   string `json:"type"`
	}{
		"eth0": {
			Addresses: []struct {
				Family  string `json:"family"`
				Address string `json:"address"`
				Netmask string `json:"netmask"`
				Scope   string `json:"scope"`
			}{{Family: "inet", Address: ip, Netmask: "24", Scope: "global"}},
			Hwaddr: fmt.Sprintf("00:16:3e:cc:01:%02x", len(d.instances)+20),
			State:  "up",
			Type:   "broadcast",
		},
	}

	now := time.Now().UTC()
	inst := &Instance{
		Name:            spec.Name,
		Project:         spec.Project,
		Description:     spec.Description,
		Type:            "container",
		WorkloadKind:    WorkloadOCI,
		Status:          status,
		Architecture:    "x86_64",
		Profiles:        []string{"default"},
		Config:          cfg,
		ExpandedConfig:  expCfg,
		Devices:         devs,
		ExpandedDevices: devs,
		CreatedAt:       now,
		LastUsedAt:      now,
		Location:        d.hostName,
		ETag:            fmt.Sprintf(`"%s-v1"`, spec.Name),
		State:           st,
	}
	d.instances[spec.Name] = inst
	d.counters[spec.Name] = &demoCounterState{
		cpuSec:     12.0,
		diskReads:  120,
		diskWrites: 80,
		diskReadB:  2 * 1024 * 1024,
		diskWriteB: 1024 * 1024,
		netRxB:     4 * 1024 * 1024,
		netTxB:     3 * 1024 * 1024,
		baseLoad:   0.08,
	}

	op := &Operation{
		ID:          fmt.Sprintf("demo-oci-%d", now.UnixNano()),
		Class:       "task",
		Description: fmt.Sprintf("Deploying OCI container %s (%s:%s)", spec.Name, spec.Repository, spec.Tag),
		Status:      "Success",
		StatusCode:  200,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	d.operations[op.ID] = op
	return op, nil
}

func (d *DemoConnector) UpdateInstanceState(_ context.Context, _, name, action string, _ bool, _ int) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	inst, ok := d.instances[name]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	switch action {
	case "start":
		inst.Status = "Running"
		if inst.State != nil {
			inst.State.Status = "Running"
			inst.State.StatusCode = 103
		}
	case "stop":
		inst.Status = "Stopped"
		if inst.State != nil {
			inst.State.Status = "Stopped"
			inst.State.StatusCode = 102
		}
	case "restart":
		inst.Status = "Running"
		if inst.State != nil {
			inst.State.Status = "Running"
			inst.State.StatusCode = 103
		}
	case "freeze":
		inst.Status = "Frozen"
		if inst.State != nil {
			inst.State.Status = "Frozen"
			inst.State.StatusCode = 110
		}
	case "unfreeze":
		inst.Status = "Running"
		if inst.State != nil {
			inst.State.Status = "Running"
			inst.State.StatusCode = 103
		}
	default:
		return nil, fmt.Errorf("unsupported action %q", action)
	}

	now := time.Now().UTC()
	op := &Operation{
		ID:          fmt.Sprintf("demo-op-%d", now.UnixNano()),
		Class:       "task",
		Description: fmt.Sprintf("%s instance %s", action, name),
		Status:      "Success",
		StatusCode:  200,
		MayCancel:   false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	d.operations[op.ID] = op
	return op, nil
}

func (d *DemoConnector) UpdateInstanceConfig(_ context.Context, _, name string, patch InstanceConfigPatch) (*Instance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	inst, ok := d.instances[name]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	if patch.ETag != "" && patch.ETag != inst.ETag {
		return nil, ErrConflict
	}
	if patch.Description != nil {
		inst.Description = *patch.Description
	}
	for _, k := range patch.UnsetKeys {
		delete(inst.Config, k)
	}
	for k, v := range patch.Config {
		inst.Config[k] = v
		inst.ExpandedConfig[k] = v
	}
	if patch.RootQuota != nil {
		if inst.Devices["root"] != nil {
			inst.Devices["root"]["size"] = *patch.RootQuota
		}
	}
	inst.Protected = inst.Config["security.protection.delete"] == "true"
	inst.ETag = fmt.Sprintf(`"%s-%d"`, name, time.Now().UnixNano())

	cp := *inst
	cp.ConfigOrigins = ComputeConfigOrigins(&cp, d.profiles)
	return &cp, nil
}

func (d *DemoConnector) DeleteInstance(_ context.Context, _, name string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	inst, ok := d.instances[name]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", name)
	}
	if inst.Protected {
		return nil, ErrProtected
	}
	delete(d.instances, name)
	now := time.Now().UTC()
	op := &Operation{
		ID:          fmt.Sprintf("demo-del-%d", now.UnixNano()),
		Class:       "task",
		Description: "Deleting instance " + name,
		Status:      "Success",
		StatusCode:  200,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	d.operations[op.ID] = op
	return op, nil
}

func (d *DemoConnector) ListSnapshots(_ context.Context, _, name string) ([]Snapshot, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	snaps := d.snapshots[name]
	if len(snaps) == 0 {
		exp := time.Now().UTC().Add(6 * 24 * time.Hour)
		return []Snapshot{
			{Name: "daily-auto-01", CreatedAt: time.Now().UTC().Add(-24 * time.Hour), ExpiresAt: &exp, Stateful: false, SizeBytes: 18 * 1024 * 1024},
		}, nil
	}
	out := make([]Snapshot, len(snaps))
	copy(out, snaps)
	return out, nil
}

func (d *DemoConnector) CreateSnapshot(_ context.Context, _, name, snapName string, stateful bool, expiresAt *time.Time) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if snapName == "" {
		snapName = "snap-" + time.Now().UTC().Format("20060102-150405")
	}
	d.snapshots[name] = append(d.snapshots[name], Snapshot{
		Name:      snapName,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: expiresAt,
		Stateful:  stateful,
		SizeBytes: 12 * 1024 * 1024,
	})
	now := time.Now().UTC()
	op := &Operation{ID: fmt.Sprintf("demo-snap-%d", now.UnixNano()), Status: "Success", StatusCode: 200, CreatedAt: now, UpdatedAt: now}
	d.operations[op.ID] = op
	return op, nil
}

func (d *DemoConnector) RestoreSnapshot(_ context.Context, _, name, snapName string, _ bool) (*Operation, error) {
	now := time.Now().UTC()
	return &Operation{ID: fmt.Sprintf("demo-restore-%d", now.UnixNano()), Description: "Restored " + name + " to " + snapName, Status: "Success", StatusCode: 200, CreatedAt: now, UpdatedAt: now}, nil
}

func (d *DemoConnector) DeleteSnapshot(_ context.Context, _, name, snapName string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := d.snapshots[name]
	next := make([]Snapshot, 0, len(list))
	for _, s := range list {
		if s.Name != snapName {
			next = append(next, s)
		}
	}
	d.snapshots[name] = next
	now := time.Now().UTC()
	return &Operation{ID: fmt.Sprintf("demo-delsnap-%d", now.UnixNano()), Status: "Success", StatusCode: 200, CreatedAt: now, UpdatedAt: now}, nil
}

func (d *DemoConnector) ListStoragePools(_ context.Context) ([]StoragePool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	giB := int64(1 << 30)
	total := 1200 * giB
	used := int64(132) * giB
	if d.isProd {
		used = int64(748) * giB
	}
	return []StoragePool{
		{
			Name:        "local",
			Driver:      "zfs",
			Description: "tank/incus (ZFS RAID10 NVMe, 1200 GiB parent quota)",
			Status:      "Created",
			Config: map[string]string{
				"source":                   "tank/incus",
				"zfs.pool_name":            "tank/incus",
				"volume.zfs.remove_snapshots": "false",
			},
			SpaceTotal: &total,
			SpaceUsed:  &used,
		},
	}, nil
}

func (d *DemoConnector) ListStorageVolumes(_ context.Context, _ string) ([]StorageVolume, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]StorageVolume, len(d.volumes))
	copy(out, d.volumes)
	return out, nil
}

func (d *DemoConnector) ListNetworks(_ context.Context) ([]Network, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]Network, len(d.networks))
	copy(out, d.networks)
	return out, nil
}

func (d *DemoConnector) ListProfiles(_ context.Context, _ string) ([]Profile, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]Profile, len(d.profiles))
	copy(out, d.profiles)
	return out, nil
}

// GetMetricsRaw advances realistic monotonic counters and returns Prometheus exposition text.
func (d *DemoConnector) GetMetricsRaw(_ context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	phase := float64(time.Now().Unix()%300) / 300.0 * 2 * math.Pi
	var sb strings.Builder
	for name, inst := range d.instances {
		if inst.Status != "Running" {
			continue
		}
		c := d.counters[name]
		if c == nil {
			c = &demoCounterState{baseLoad: 0.12}
			d.counters[name] = c
		}
		wave := 0.75 + 0.35*math.Sin(phase+c.baseLoad*7)
		c.cpuSec += c.baseLoad * 15.0 * wave
		c.diskReads += (18 + c.baseLoad*240) * wave
		c.diskWrites += (10 + c.baseLoad*160) * wave
		c.diskReadB += (120*1024 + c.baseLoad*6*1024*1024) * wave
		c.diskWriteB += (80*1024 + c.baseLoad*4*1024*1024) * wave
		c.netRxB += (180*1024 + c.baseLoad*9*1024*1024) * wave
		c.netTxB += (140*1024 + c.baseLoad*7*1024*1024) * wave

		var memTotal, memUsed int64 = 1 << 30, 256 << 20
		if inst.State != nil && inst.State.Memory.Total > 0 {
			memTotal = inst.State.Memory.Total
			memUsed = int64(float64(inst.State.Memory.Usage) * (0.94 + 0.08*wave))
		}
		if memUsed > memTotal {
			memUsed = memTotal - (64 << 20)
		}
		if memUsed < 0 {
			memUsed = 0
		}
		memAvail := memTotal - memUsed
		labels := fmt.Sprintf(`name="%s",project="%s",type="%s"`, name, inst.Project, inst.Type)

		fmt.Fprintf(&sb, "incus_cpu_seconds_total{cpu=\"0\",mode=\"user\",%s} %.3f\n", labels, c.cpuSec)
		fmt.Fprintf(&sb, "incus_memory_MemTotal_bytes{%s} %d\n", labels, memTotal)
		fmt.Fprintf(&sb, "incus_memory_MemAvailable_bytes{%s} %d\n", labels, memAvail)
		fmt.Fprintf(&sb, "incus_disk_reads_completed_total{device=\"root\",%s} %.1f\n", labels, c.diskReads)
		fmt.Fprintf(&sb, "incus_disk_writes_completed_total{device=\"root\",%s} %.1f\n", labels, c.diskWrites)
		fmt.Fprintf(&sb, "incus_disk_read_bytes_total{device=\"root\",%s} %.1f\n", labels, c.diskReadB)
		fmt.Fprintf(&sb, "incus_disk_written_bytes_total{device=\"root\",%s} %.1f\n", labels, c.diskWriteB)
		fmt.Fprintf(&sb, "incus_network_receive_bytes_total{device=\"eth0\",%s} %.1f\n", labels, c.netRxB)
		fmt.Fprintf(&sb, "incus_network_transmit_bytes_total{device=\"eth0\",%s} %.1f\n", labels, c.netTxB)
	}
	return sb.String(), nil
}

func (d *DemoConnector) newOperationLocked(desc, status string) *Operation {
	now := time.Now().UTC()
	code := 200
	if status != "Success" {
		code = 400
	}
	op := &Operation{
		ID:          fmt.Sprintf("demo-op-%d", now.UnixNano()),
		Class:       "task",
		Description: desc,
		Status:      status,
		StatusCode:  code,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	d.operations[op.ID] = op
	return op
}

func (d *DemoConnector) CreateInstance(_ context.Context, spec InstanceCreateSpec) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if spec.Project == "" {
		spec.Project = "default"
	}
	if _, exists := d.instances[spec.Name]; exists {
		return nil, fmt.Errorf("instance %q already exists", spec.Name)
	}
	now := time.Now().UTC()
	status := "Stopped"
	if spec.StartNow {
		status = "Running"
	}
	kind := WorkloadContainer
	if spec.Type == "virtual-machine" {
		kind = WorkloadVM
	}
	cfg := map[string]string{}
	if spec.CPULimit != "" {
		cfg["limits.cpu"] = spec.CPULimit
	}
	if spec.MemoryLimit != "" {
		cfg["limits.memory"] = spec.MemoryLimit
	}
	d.instances[spec.Name] = &Instance{
		Name:            spec.Name,
		Project:         spec.Project,
		Description:     spec.Description,
		Type:            spec.Type,
		WorkloadKind:    kind,
		Status:          status,
		Architecture:    "x86_64",
		Profiles:        []string{"default"},
		Config:          cfg,
		ExpandedConfig:  cfg,
		Devices:         map[string]map[string]string{},
		ExpandedDevices: map[string]map[string]string{},
		CreatedAt:       now,
		LastUsedAt:      now,
		Location:        d.hostName,
		ETag:            fmt.Sprintf(`"%s-v1"`, spec.Name),
	}
	return d.newOperationLocked("Creating instance "+spec.Name, "Success"), nil
}

func (d *DemoConnector) CreateProject(_ context.Context, _, _ string, _ map[string]string) error {
	return nil
}

func (d *DemoConnector) UpdateProject(_ context.Context, _, _ string, _ map[string]string) error {
	return nil
}

func (d *DemoConnector) DeleteProject(_ context.Context, _ string) error {
	return nil
}

func (d *DemoConnector) PublishInstanceAsImage(_ context.Context, _, instanceName, alias, _ string, _ bool) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Publishing "+instanceName+" as template "+alias, "Success"), nil
}

func (d *DemoConnector) ReadInstanceFile(_ context.Context, _, name, filePath string) ([]byte, string, error) {
	if strings.HasSuffix(filePath, "/") || filePath == "/etc" {
		return []byte(`{"type":"sync","metadata":["hostname","hosts","os-release"]}`), "directory", nil
	}
	return []byte("# Demo file " + filePath + " inside " + name + "\n"), "file", nil
}

func (d *DemoConnector) WriteInstanceFile(_ context.Context, _, _, _ string, _ []byte, _ string) error {
	return nil
}

func (d *DemoConnector) ListImages(_ context.Context, _ string) ([]Image, error) {
	now := time.Now().UTC()
	return []Image{
		{
			Fingerprint:  "demo-debian12-cloud-00000000000000000000000000000000000000000000",
			Type:         "container",
			Architecture: "x86_64",
			Size:         142 << 20,
			Properties:   map[string]string{"os": "Debian", "release": "bookworm", "variant": "cloud", "description": "Debian bookworm amd64 (cloud)"},
			CreatedAt:    now.Add(-48 * time.Hour),
			UploadedAt:   now.Add(-48 * time.Hour),
		},
	}, nil
}

func (d *DemoConnector) DeleteImage(_ context.Context, _, fp string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Deleting image "+fp, "Success"), nil
}

func (d *DemoConnector) CreateStorageVolume(_ context.Context, pool, name, contentType, size, description string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var u int64 = 0
	var q *int64
	if b, ok := parseSizeBytes(size); ok {
		q = &b
	}
	d.volumes = append(d.volumes, StorageVolume{
		Pool:        pool,
		Name:        name,
		Type:        "custom",
		ContentType: contentType,
		Description: description,
		Config:      map[string]string{"size": size},
		UsageBytes:  &u,
		QuotaBytes:  q,
	})
	return nil
}

func (d *DemoConnector) DeleteStorageVolume(_ context.Context, pool, _, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.volumes[:0]
	for _, v := range d.volumes {
		if !(v.Pool == pool && v.Name == name) {
			out = append(out, v)
		}
	}
	d.volumes = out
	return nil
}

func (d *DemoConnector) GetConsoleLog(_ context.Context, _, name string) (string, error) {
	return fmt.Sprintf("[demo] Linux 6.12.0 boot log for %s\n[  OK  ] Reached target Multi-User System.\n", name), nil
}

func (d *DemoConnector) CreateInstanceBackup(_ context.Context, _, name, backupName string, _, _ bool) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Creating backup "+backupName+" for "+name, "Success"), nil
}

func (d *DemoConnector) DownloadInstanceBackup(_ context.Context, _, name, backupName string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("demo-backup-archive-" + name + "-" + backupName)), nil
}

func (d *DemoConnector) DeleteInstanceBackup(_ context.Context, _, _, backupName string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Deleting backup "+backupName, "Success"), nil
}

func (d *DemoConnector) RenameInstance(_ context.Context, _, oldName, newName string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	inst, ok := d.instances[oldName]
	if !ok {
		return nil, fmt.Errorf("instance %q not found", oldName)
	}
	if _, exists := d.instances[newName]; exists {
		return nil, fmt.Errorf("instance %q already exists", newName)
	}
	delete(d.instances, oldName)
	inst.Name = newName
	d.instances[newName] = inst
	return d.newOperationLocked("Renaming "+oldName+" to "+newName, "Success"), nil
}

func (d *DemoConnector) CreateVolumeBackup(_ context.Context, _, pool, name, backupName string, _ bool) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Creating volume backup "+backupName+" for "+pool+"/"+name, "Success"), nil
}

func (d *DemoConnector) DownloadVolumeBackup(_ context.Context, _, pool, name, backupName string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("demo-volume-backup-" + pool + "-" + name + "-" + backupName)), nil
}

func (d *DemoConnector) DeleteVolumeBackup(_ context.Context, _, _, _, backupName string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked("Deleting volume backup "+backupName, "Success"), nil
}

func (d *DemoConnector) CreateStoragePool(_ context.Context, _, _, _ string, _ map[string]string) error {
	return nil
}

func (d *DemoConnector) DeleteStoragePool(_ context.Context, _ string) error { return nil }

func (d *DemoConnector) ResizeStorageVolume(_ context.Context, pool, _, name, newSize string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range d.volumes {
		if d.volumes[i].Pool == pool && d.volumes[i].Name == name {
			if b, ok := parseSizeBytes(newSize); ok {
				d.volumes[i].QuotaBytes = &b
			}
		}
	}
	return nil
}

func (d *DemoConnector) CreateNetwork(_ context.Context, name, netType, description string, cfg map[string]string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.networks = append(d.networks, Network{Name: name, Type: netType, Managed: true, Status: "Created", Description: description, Config: cfg})
	return nil
}

func (d *DemoConnector) DeleteNetwork(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.networks[:0]
	for _, n := range d.networks {
		if n.Name != name {
			out = append(out, n)
		}
	}
	d.networks = out
	return nil
}

func (d *DemoConnector) ListNetworkLeases(_ context.Context, _ string) ([]NetworkLease, error) {
	return []NetworkLease{
		{Hostname: "app-web", Hwaddr: "00:16:3e:aa:01:10", Address: d.subnetBase + ".10", Type: "dynamic"},
		{Hostname: "app-db", Hwaddr: "00:16:3e:aa:01:20", Address: d.subnetBase + ".20", Type: "static"},
	}, nil
}

func (d *DemoConnector) ListNetworkForwards(_ context.Context, _ string) ([]NetworkForward, error) {
	return []NetworkForward{}, nil
}

func (d *DemoConnector) CreateNetworkForward(_ context.Context, _ string, _ NetworkForward) error {
	return nil
}

func (d *DemoConnector) DeleteNetworkForward(_ context.Context, _, _ string) error { return nil }

func (d *DemoConnector) ListNetworkACLs(_ context.Context) ([]NetworkACL, error) {
	return []NetworkACL{}, nil
}

func (d *DemoConnector) CreateNetworkACL(_ context.Context, _ NetworkACL) error { return nil }
func (d *DemoConnector) DeleteNetworkACL(_ context.Context, _ string) error     { return nil }

func (d *DemoConnector) CreateClusterJoinToken(_ context.Context, memberName string) (string, error) {
	return fmt.Sprintf(`{"server_name":%q,"secret":"demo-join-token"}`, memberName), nil
}

func (d *DemoConnector) SetClusterMemberState(_ context.Context, memberName, action string) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newOperationLocked(fmt.Sprintf("%s cluster member %s", action, memberName), "Success"), nil
}

func (d *DemoConnector) ListClusterMembers(_ context.Context) ([]ClusterMember, error) {
	return []ClusterMember{}, nil
}

func (d *DemoConnector) MigrateInstanceIntraCluster(_ context.Context, _, name, targetMember, _, _ string, _, _ bool) (*Operation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if inst, ok := d.instances[name]; ok && targetMember != "" {
		inst.Location = targetMember
	}
	return d.newOperationLocked("Migrating instance "+name, "Success"), nil
}

func (d *DemoConnector) StartMigrationSource(_ context.Context, _, name string, _, _, _ bool) (*Operation, map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	op := d.newOperationLocked("Migration source "+name, "Success")
	return op, map[string]string{"control": "demo-ctrl", "fs": "demo-fs"}, nil
}

func (d *DemoConnector) StartMigrationTarget(_ context.Context, project string, spec MigrationTargetSpec) (*Operation, map[string]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if project == "" {
		project = "default"
	}
	now := time.Now().UTC()
	d.instances[spec.Name] = &Instance{
		Name:            spec.Name,
		Project:         project,
		Description:     spec.Description,
		Type:            spec.Type,
		WorkloadKind:    ClassifyWorkload(spec.Type, spec.Config, spec.Config),
		Status:          "Stopped",
		Architecture:    spec.Architecture,
		Profiles:        spec.Profiles,
		Config:          spec.Config,
		ExpandedConfig:  spec.Config,
		Devices:         spec.Devices,
		ExpandedDevices: spec.Devices,
		CreatedAt:       now,
		LastUsedAt:      now,
		Location:        d.hostName,
		ETag:            fmt.Sprintf(`"%s-mig"`, spec.Name),
	}
	op := d.newOperationLocked("Migration target "+spec.Name, "Success")
	return op, map[string]string{"control": "demo-ctrl", "fs": "demo-fs"}, nil
}

func (d *DemoConnector) WaitOperation(ctx context.Context, id string) (*Operation, error) {
	return d.GetOperation(ctx, id)
}

func (d *DemoConnector) GetOperation(_ context.Context, id string) (*Operation, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if op, ok := d.operations[id]; ok {
		return op, nil
	}
	return nil, fmt.Errorf("operation %q not found", id)
}

func (d *DemoConnector) CancelOperation(_ context.Context, _ string) error {
	return nil
}

func (d *DemoConnector) Close() error { return nil }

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

// GetServerConfig returns simulated /1.0 server configuration including native cluster.rebalance.* defaults.
func (d *DemoConnector) GetServerConfig(_ context.Context) (map[string]string, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := map[string]string{
		"cluster.rebalance.batch":     "1",
		"cluster.rebalance.cooldown":  "6H",
		"cluster.rebalance.interval":  "0",
		"cluster.rebalance.threshold": "20",
	}
	for k, v := range d.demoServerCfg {
		out[k] = v
	}
	return out, nil
}

// PatchServerConfig persists simulated /1.0 server config updates in memory on the DemoConnector.
func (d *DemoConnector) PatchServerConfig(_ context.Context, updates map[string]string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.demoServerCfg == nil {
		d.demoServerCfg = map[string]string{}
	}
	for k, v := range updates {
		d.demoServerCfg[k] = v
	}
	return nil
}
