// Package incus provides dual-transport Incus API connectors (SSH Unix-socket and mTLS HTTPS),
// an in-memory demo simulator, and a Prometheus /1.0/metrics parser.
package incus

import (
	"context"
	"encoding/json"
	"io"
	"time"
)

// TransportType identifies how IncusCenter reaches an Incus host.
type TransportType string

const (
	TransportSSHUnix TransportType = "ssh_unix"
	TransportMTLS    TransportType = "mtls"
	TransportDemo    TransportType = "demo"
)

// WorkloadKind distinguishes VMs, system containers, and OCI application containers (IC02).
type WorkloadKind string

const (
	WorkloadVM        WorkloadKind = "vm"
	WorkloadContainer WorkloadKind = "container"
	WorkloadOCI       WorkloadKind = "oci"
)

// HostRecord stores host metadata and encrypted connection settings.
type HostRecord struct {
	ID                    string        `json:"id"`
	Name                  string        `json:"name"`
	Location              string        `json:"location"`
	EnvironmentTag        string        `json:"environment_tag"`
	Description           string        `json:"description"`
	TransportType         TransportType `json:"transport_type"`
	Endpoint              string        `json:"endpoint"`
	SSHUser               string        `json:"ssh_user,omitempty"`
	SSHHostKeyFingerprint string        `json:"ssh_host_key_fingerprint,omitempty"`
	TLSCertFingerprint    string        `json:"tls_cert_fingerprint,omitempty"`
	EncryptedCredentials  string        `json:"-"`
	SocketPath            string        `json:"socket_path,omitempty"`
	APIExtensions         []string      `json:"api_extensions"`
	IncusVersion          string        `json:"incus_version"`
	Status                string        `json:"status"`
	LastSeenAt            *time.Time    `json:"last_seen_at,omitempty"`
	LastError             string        `json:"last_error,omitempty"`
	PollIntervalSec       int           `json:"poll_interval_sec"`
	Enabled               bool          `json:"enabled"`
	CreatedAt             time.Time     `json:"created_at"`
}

// HostCredentials holds sensitive keys serialized and encrypted inside the AES-256-GCM vault.
type HostCredentials struct {
	SSHPrivateKeyPEM string `json:"ssh_private_key_pem,omitempty"`
	SSHPassphrase    string `json:"ssh_passphrase,omitempty"`
	ClientCertPEM    string `json:"client_cert_pem,omitempty"`
	ClientKeyPEM     string `json:"client_key_pem,omitempty"`
	ServerCertPEM    string `json:"server_cert_pem,omitempty"`
}

// ServerInfo represents GET /1.0 capability and environment metadata (AU01).
type ServerInfo struct {
	APIExtensions []string          `json:"api_extensions"`
	APIStatus     string            `json:"api_status"`
	APIVersion    string            `json:"api_version"`
	Auth          string            `json:"auth"`
	Config        map[string]string `json:"config"`
	Environment   struct {
		Architectures []string `json:"architectures"`
		Driver        string   `json:"driver"`
		DriverVersion string   `json:"driver_version"`
		Kernel        string   `json:"kernel"`
		KernelVersion string   `json:"kernel_version"`
		OSName          string   `json:"os_name"`
		OSVersion       string   `json:"os_version"`
		Server          string   `json:"server"` // "incus" or "lxd"
		ServerClustered bool     `json:"server_clustered"`
		ServerName      string   `json:"server_name"`
		ServerVersion   string   `json:"server_version"`
		Storage         string   `json:"storage"`
	} `json:"environment"`
}

// ClusterMember represents a node in a native Incus cluster (GET /1.0/cluster/members?recursion=1).
type ClusterMember struct {
	ServerName   string   `json:"server_name"`
	URL          string   `json:"url"`
	Database     bool     `json:"database"`
	Status       string   `json:"status"`
	Message      string   `json:"message"`
	Roles        []string `json:"roles"`
	Architecture string   `json:"architecture"`
	Groups       []string `json:"groups"`
}

// MigrationTargetSpec defines the target instance payload when receiving a pushed migration stream.
type MigrationTargetSpec struct {
	Name         string                       `json:"name"`
	Description  string                       `json:"description"`
	Type         string                       `json:"type"` // "container" or "virtual-machine"
	Architecture string                       `json:"architecture"`
	Ephemeral    bool                         `json:"ephemeral"`
	Profiles     []string                     `json:"profiles"`
	Config       map[string]string            `json:"config"`
	Devices      map[string]map[string]string `json:"devices"`
	Live         bool                         `json:"live"`
	InstanceOnly bool                         `json:"instance_only"`
	Refresh      bool                         `json:"refresh"`
	TargetMember string                       `json:"target_member,omitempty"`
}

// HasExtension checks if a given Incus API extension is advertised by the host.
func (s *ServerInfo) HasExtension(ext string) bool {
	if s == nil {
		return false
	}
	for _, e := range s.APIExtensions {
		if e == ext {
			return true
		}
	}
	return false
}

// HostResources represents hardware inventory from GET /1.0/resources (HO01).
type HostResources struct {
	CPU struct {
		Architecture string `json:"architecture"`
		Total        int    `json:"total"`
		Sockets      []struct {
			Name    string `json:"name"`
			Vendor  string `json:"vendor"`
			Socket  int    `json:"socket"`
			Cores   []struct {
				Core int `json:"core"`
			} `json:"cores"`
		} `json:"sockets"`
	} `json:"cpu"`
	Memory struct {
		Used  int64 `json:"used"`
		Total int64 `json:"total"`
	} `json:"memory"`
	Storage struct {
		Total int `json:"total"`
		Disks []struct {
			ID     string `json:"id"`
			Model  string `json:"model"`
			Serial string `json:"serial"`
			Size   int64  `json:"size"`
			Type   string `json:"type"`
		} `json:"disks"`
	} `json:"storage"`
	Network struct {
		Total int `json:"total"`
		Cards []struct {
			Driver string `json:"driver"`
			Product string `json:"product"`
			Vendor  string `json:"vendor"`
			Ports  []struct {
				ID           string `json:"id"`
				Address      string `json:"address"`
				LinkDetected bool   `json:"link_detected"`
				LinkSpeed    int64  `json:"link_speed"`
			} `json:"ports"`
		} `json:"cards"`
	} `json:"network"`
	GPU struct {
		Total int `json:"total"`
		Cards []struct {
			Driver     string `json:"driver"`
			Vendor     string `json:"vendor"`
			Product    string `json:"product"`
			PCIAddress string `json:"pci_address"`
			Mdev       map[string]struct {
				API         string `json:"api"`
				Available   int    `json:"available"`
				Description string `json:"description"`
			} `json:"mdev,omitempty"`
		} `json:"cards"`
	} `json:"gpu"`
	PCI struct {
		Total   int `json:"total"`
		Devices []struct {
			Driver     string `json:"driver"`
			Vendor     string `json:"vendor"`
			Product    string `json:"product"`
			PCIAddress string `json:"pci_address"`
			IOMMUGroup int    `json:"iommu_group"`
		} `json:"devices"`
	} `json:"pci"`
	USB struct {
		Total   int `json:"total"`
		Devices []struct {
			Vendor         string `json:"vendor"`
			VendorID       string `json:"vendor_id"`
			Product        string `json:"product"`
			ProductID      string `json:"product_id"`
			BusAddress     int    `json:"bus_address"`
			DeviceAddress  int    `json:"device_address"`
		} `json:"devices"`
	} `json:"usb"`
}

// Project represents an Incus project (OR01).
type Project struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Config      map[string]string `json:"config"`
	UsedBy      []string          `json:"used_by"`
}

// ConfigOrigin tracks whether an effective config key comes from a profile or local override (OR10/IC03).
type ConfigOrigin struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"` // "local" or "profile:<name>"
}

// Instance represents a VM, system container, or OCI container with runtime state.
type Instance struct {
	Name            string                       `json:"name"`
	Project         string                       `json:"project"`
	Description     string                       `json:"description"`
	Type            string                       `json:"type"` // "container" or "virtual-machine"
	WorkloadKind    WorkloadKind                 `json:"workload_kind"`
	Status          string                       `json:"status"`
	Architecture    string                       `json:"architecture"`
	Ephemeral       bool                         `json:"ephemeral"`
	Profiles        []string                     `json:"profiles"`
	Config          map[string]string            `json:"config"`
	ExpandedConfig  map[string]string            `json:"expanded_config"`
	Devices         map[string]map[string]string `json:"devices"`
	ExpandedDevices map[string]map[string]string `json:"expanded_devices"`
	CreatedAt       time.Time                    `json:"created_at"`
	LastUsedAt      time.Time                    `json:"last_used_at"`
	Location        string                       `json:"location"`
	ETag            string                       `json:"etag"`
	Protected       bool                         `json:"protected"`
	ConfigOrigins   []ConfigOrigin               `json:"config_origins,omitempty"`
	State           *InstanceState               `json:"state,omitempty"`
}

// InstanceOSInfo holds guest OS details reported by incus-agent (GS04).
type InstanceOSInfo struct {
	OS            string `json:"os"`
	OSVersion     string `json:"os_version"`
	KernelVersion string `json:"kernel_version"`
	Hostname      string `json:"hostname"`
	FQDN          string `json:"fqdn"`
}

// InstanceState holds live runtime telemetry from Incus instance state.
type InstanceState struct {
	Status     string          `json:"status"`
	StatusCode int             `json:"status_code"`
	PID        int64           `json:"pid"`
	Processes  int64           `json:"processes"`
	OSInfo     *InstanceOSInfo `json:"os_info,omitempty"`
	CPU        struct {
		Usage int64 `json:"usage"` // nanoseconds
	} `json:"cpu"`
	Memory struct {
		Usage     int64 `json:"usage"`
		UsagePeak int64 `json:"usage_peak"`
		Total     int64 `json:"total"`
		SwapUsage int64 `json:"swap_usage"`
	} `json:"memory"`
	Disk map[string]struct {
		Usage int64 `json:"usage"`
		Total int64 `json:"total"`
	} `json:"disk"`
	Network map[string]struct {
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
	} `json:"network"`
}

// ClassifyWorkload determines VM vs system container vs OCI app using volatile.container.oci (IC02).
func ClassifyWorkload(instType string, config, expandedConfig map[string]string) WorkloadKind {
	if instType == "virtual-machine" {
		return WorkloadVM
	}
	if config["volatile.container.oci"] == "true" || expandedConfig["volatile.container.oci"] == "true" {
		return WorkloadOCI
	}
	return WorkloadContainer
}

// StoragePool represents an Incus storage pool with capacity figures (ST01).
type StoragePool struct {
	Name        string            `json:"name"`
	Driver      string            `json:"driver"`
	Description string            `json:"description"`
	Status      string            `json:"status"`
	Config      map[string]string `json:"config"`
	UsedBy      []string          `json:"used_by"`
	SpaceTotal  *int64            `json:"space_total_bytes"`
	SpaceUsed   *int64            `json:"space_used_bytes"`
}

// StorageVolume represents a custom, container, or VM volume inside a pool (ST04).
type StorageVolume struct {
	Pool        string            `json:"pool"`
	Project     string            `json:"project,omitempty"`
	Name        string            `json:"name"`
	Type        string            `json:"type"`         // "custom", "container", "virtual-machine", "image"
	ContentType string            `json:"content_type"` // "filesystem" or "block"
	Description string            `json:"description"`
	Config      map[string]string `json:"config"`
	UsedBy      []string          `json:"used_by"`
	UsageBytes  *int64            `json:"usage_bytes"`
	QuotaBytes  *int64            `json:"quota_bytes"`
	Dependent   bool              `json:"dependent"`
}

// Network represents a managed or external Incus network (IN04, NW01).
type Network struct {
	Name        string            `json:"name"`
	Type        string            `json:"type"` // bridge, ovn, physical, macvlan
	Managed     bool              `json:"managed"`
	Status      string            `json:"status"`
	Description string            `json:"description"`
	Config      map[string]string `json:"config"`
	UsedBy      []string          `json:"used_by"`
}

// NetworkLease represents an active DHCP/IPAM lease on a managed Incus network (SD03).
type NetworkLease struct {
	Hostname string `json:"hostname"`
	Hwaddr   string `json:"hwaddr"`
	Address  string `json:"address"`
	Type     string `json:"type"`
	Location string `json:"location,omitempty"`
}

// NetworkForward represents an Incus NAT/port-forwarding rule on a network (SD05).
type NetworkForward struct {
	ListenAddress string            `json:"listen_address"`
	Description   string            `json:"description"`
	Config        map[string]string `json:"config"`
	Ports         []struct {
		Description   string `json:"description"`
		Protocol      string `json:"protocol"`
		ListenPort    string `json:"listen_port"`
		TargetPort    string `json:"target_port"`
		TargetAddress string `json:"target_address"`
	} `json:"ports"`
}

// NetworkACL represents an Incus network ACL for microsegmentation (SD08).
type NetworkACL struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Ingress     []map[string]any  `json:"ingress"`
	Egress      []map[string]any  `json:"egress"`
	Config      map[string]string `json:"config"`
	UsedBy      []string          `json:"used_by"`
}

// Profile represents an Incus instance profile (IC03, IC04).
type Profile struct {
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Config      map[string]string            `json:"config"`
	Devices     map[string]map[string]string `json:"devices"`
	UsedBy      []string                     `json:"used_by"`
}

// Operation represents an Incus asynchronous operation (OB01, AU06).
type Operation struct {
	ID          string          `json:"id"`
	Class       string          `json:"class"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	StatusCode  int             `json:"status_code"`
	MayCancel   bool            `json:"may_cancel"`
	Err         string          `json:"err"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// InstanceConfigPatch updates selected configuration keys and devices on an instance with ETag protection (AU05, HW05, HW06).
type InstanceConfigPatch struct {
	Description   *string                      `json:"description,omitempty"`
	Config        map[string]string            `json:"config,omitempty"`
	UnsetKeys     []string                     `json:"unset_keys,omitempty"`
	RootQuota     *string                      `json:"root_quota,omitempty"`
	Devices       map[string]map[string]string `json:"devices,omitempty"`
	RemoveDevices []string                     `json:"remove_devices,omitempty"`
	ETag          string                       `json:"etag,omitempty"`
}

// Image represents a local Incus image in the host image store (IM01).
type Image struct {
	Fingerprint  string            `json:"fingerprint"`
	Type         string            `json:"type"` // "container" or "virtual-machine"
	Architecture string            `json:"architecture"`
	Size         int64             `json:"size"`
	Public       bool              `json:"public"`
	AutoUpdate   bool              `json:"auto_update"`
	Properties   map[string]string `json:"properties"`
	Aliases      []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"aliases"`
	CreatedAt  time.Time `json:"created_at"`
	UploadedAt time.Time `json:"uploaded_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}

// InstanceCreateSpec defines parameters for creating a new VM or LXC system container (VM01, VM02, GS08).
type InstanceCreateSpec struct {
	Project           string   `json:"project"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Type              string   `json:"type"`        // "container" or "virtual-machine"
	SourceType        string   `json:"source_type"` // "remote" (simplestreams), "local" (fingerprint), or "none" (empty VM)
	ImageFingerprint  string   `json:"image_fingerprint,omitempty"`
	RemoteServer      string   `json:"remote_server,omitempty"` // default: https://images.linuxcontainers.org
	RemoteAlias       string   `json:"remote_alias,omitempty"`  // e.g. debian/12/cloud, ubuntu/24.04/cloud
	Profiles          []string `json:"profiles"`
	Pool              string   `json:"pool"`
	RootSize          string   `json:"root_size,omitempty"`
	RootDiskBus       string   `json:"root_disk_bus,omitempty"` // HW07: virtio-scsi, virtio-blk, or nvme (VMs)
	Network           string   `json:"network,omitempty"`
	StaticIPv4        string   `json:"static_ipv4,omitempty"`
	CPULimit          string   `json:"cpu_limit,omitempty"`
	MemoryLimit       string   `json:"memory_limit,omitempty"`
	CloudInitUserData string   `json:"cloud_init_user_data,omitempty"`
	SSHAuthorizedKey  string   `json:"ssh_authorized_key,omitempty"`
	SecureBoot        *bool    `json:"secure_boot,omitempty"`
	SecuritySEV       bool     `json:"security_sev,omitempty"`
	SecuritySEVES     bool     `json:"security_sev_es,omitempty"`
	SecuritySEVSNP    bool     `json:"security_sev_snp,omitempty"`
	StatefulMigration bool     `json:"stateful_migration,omitempty"`
	ISOPool           string   `json:"iso_pool,omitempty"`   // VM02: optional pool containing ISO volume
	ISOVolume         string   `json:"iso_volume,omitempty"` // VM02: optional custom ISO volume to attach as boot disk
	StoragePolicyID   string   `json:"storage_policy_id,omitempty"` // SPBM: optional enforced storage policy
	StartNow          bool     `json:"start_now"`
}

// OCIVolumeMount attaches an independent Incus custom filesystem volume to an OCI container (DN01, DN02).
type OCIVolumeMount struct {
	Pool       string `json:"pool"`
	VolumeName string `json:"volume_name"`
	MountPath  string `json:"mount_path"`
	Size       string `json:"size,omitempty"`
	CreateNew  bool   `json:"create_new"`
}

// OCIPortPublish exposes a container port via an Incus proxy device (DN07).
type OCIPortPublish struct {
	Name          string `json:"name"`
	Protocol      string `json:"protocol"`       // tcp or udp
	ListenAddress string `json:"listen_address"` // e.g. 127.0.0.1
	ListenPort    int    `json:"listen_port"`
	TargetPort    int    `json:"target_port"`
}

// OCIConfigFile represents an inline configuration file written into an OCI container before startup (AP07).
type OCIConfigFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    string `json:"mode,omitempty"`
}

// OCIDeploySpec defines a validated OCI application container deployment (RG05, AP01–AP07, DN01–DN07).
type OCIDeploySpec struct {
	Project        string            `json:"project"`
	Name           string            `json:"name"`
	Description    string            `json:"description"`
	Registry       string            `json:"registry"`        // e.g. https://docker.io
	Repository     string            `json:"repository"`      // e.g. louislam/uptime-kuma
	Tag            string            `json:"tag"`             // e.g. 1
	ManifestDigest string            `json:"manifest_digest"` // pinned SHA-256 digest
	Profiles       []string          `json:"profiles"`
	Network        string            `json:"network"`
	Entrypoint     string            `json:"entrypoint"`
	ConfigFiles    []OCIConfigFile   `json:"config_files,omitempty"`
	CPULimit       string            `json:"cpu_limit"`
	MemoryLimit    string            `json:"memory_limit"`
	Env            map[string]string `json:"env"`
	Volumes        []OCIVolumeMount  `json:"volumes"`
	Ports          []OCIPortPublish  `json:"ports"`
	AutoStart      bool              `json:"auto_start"`
	StartNow       bool              `json:"start_now"`
	ProbeURL       string            `json:"probe_url"`
}

// Snapshot represents an Incus instance snapshot (SN04, SN07, SN08).
type Snapshot struct {
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Stateful   bool       `json:"stateful"`
	SizeBytes  int64      `json:"size_bytes"`
}

// ExecSession holds the operation ID and secret tokens for interactive WebSocket exec (GS02, BE03).
type ExecSession struct {
	OperationID string
	SecretIO    string
	SecretCtrl  string
}

// Connector abstracts communication with an Incus host regardless of transport.
type Connector interface {
	GetServerInfo(ctx context.Context) (*ServerInfo, error)
	GetResources(ctx context.Context) (*HostResources, error)
	ListProjects(ctx context.Context) ([]Project, error)
	CreateProject(ctx context.Context, name, description string, config map[string]string) error
	UpdateProject(ctx context.Context, name, description string, config map[string]string) error
	DeleteProject(ctx context.Context, name string) error
	ListInstances(ctx context.Context, project string) ([]Instance, error)
	GetInstance(ctx context.Context, project, name string) (*Instance, error)
	CreateInstance(ctx context.Context, spec InstanceCreateSpec) (*Operation, error)
	CreateOCIInstance(ctx context.Context, spec OCIDeploySpec) (*Operation, error)
	UpdateInstanceState(ctx context.Context, project, name, action string, force bool, timeout int) (*Operation, error)
	UpdateInstanceConfig(ctx context.Context, project, name string, patch InstanceConfigPatch) (*Instance, error)
	RenameInstance(ctx context.Context, project, oldName, newName string) (*Operation, error)
	DeleteInstance(ctx context.Context, project, name string) (*Operation, error)
	ListImages(ctx context.Context, project string) ([]Image, error)
	PublishInstanceAsImage(ctx context.Context, project, instanceName, alias, description string, public bool) (*Operation, error)
	DeleteImage(ctx context.Context, project, fingerprint string) (*Operation, error)
	ReadInstanceFile(ctx context.Context, project, name, filePath string) ([]byte, string, error)
	WriteInstanceFile(ctx context.Context, project, name, filePath string, data []byte, mode string) error
	ListSnapshots(ctx context.Context, project, name string) ([]Snapshot, error)
	CreateSnapshot(ctx context.Context, project, name, snapName string, stateful bool, expiresAt *time.Time) (*Operation, error)
	RestoreSnapshot(ctx context.Context, project, name, snapName string, stateful bool) (*Operation, error)
	DeleteSnapshot(ctx context.Context, project, name, snapName string) (*Operation, error)
	ListStoragePools(ctx context.Context) ([]StoragePool, error)
	CreateStoragePool(ctx context.Context, name, driver, description string, config map[string]string) error
	DeleteStoragePool(ctx context.Context, name string) error
	ListStorageVolumes(ctx context.Context, pool string) ([]StorageVolume, error)
	CreateStorageVolume(ctx context.Context, pool, name, contentType, size, description string) error
	ResizeStorageVolume(ctx context.Context, pool, volType, name, newSize string) error
	DeleteStorageVolume(ctx context.Context, pool, volType, name string) error
	CreateVolumeBackup(ctx context.Context, project, pool, name, backupName string, volumeOnly bool) (*Operation, error)
	DownloadVolumeBackup(ctx context.Context, project, pool, name, backupName string) (io.ReadCloser, error)
	DeleteVolumeBackup(ctx context.Context, project, pool, name, backupName string) (*Operation, error)
	ListNetworks(ctx context.Context) ([]Network, error)
	CreateNetwork(ctx context.Context, name, netType, description string, config map[string]string) error
	DeleteNetwork(ctx context.Context, name string) error
	ListNetworkLeases(ctx context.Context, network string) ([]NetworkLease, error)
	ListNetworkForwards(ctx context.Context, network string) ([]NetworkForward, error)
	CreateNetworkForward(ctx context.Context, network string, fwd NetworkForward) error
	DeleteNetworkForward(ctx context.Context, network, listenAddr string) error
	ListNetworkACLs(ctx context.Context) ([]NetworkACL, error)
	CreateNetworkACL(ctx context.Context, acl NetworkACL) error
	DeleteNetworkACL(ctx context.Context, name string) error
	ListProfiles(ctx context.Context, project string) ([]Profile, error)
	GetConsoleLog(ctx context.Context, project, name string) (string, error)
	CreateInstanceBackup(ctx context.Context, project, name, backupName string, instanceOnly, optimized bool) (*Operation, error)
	DownloadInstanceBackup(ctx context.Context, project, name, backupName string) (io.ReadCloser, error)
	DeleteInstanceBackup(ctx context.Context, project, name, backupName string) (*Operation, error)
	GetMetricsRaw(ctx context.Context) (string, error)
	ListClusterMembers(ctx context.Context) ([]ClusterMember, error)
	CreateClusterJoinToken(ctx context.Context, memberName string) (string, error)
	SetClusterMemberState(ctx context.Context, memberName, action string) (*Operation, error)
	MigrateInstanceIntraCluster(ctx context.Context, project, name, targetMember, targetName, targetPool string, live, instanceOnly bool) (*Operation, error)
	StartMigrationSource(ctx context.Context, project, name string, live, instanceOnly, refresh bool) (*Operation, map[string]string, error)
	StartMigrationTarget(ctx context.Context, project string, spec MigrationTargetSpec) (*Operation, map[string]string, error)
	WaitOperation(ctx context.Context, id string) (*Operation, error)
	GetOperation(ctx context.Context, id string) (*Operation, error)
	CancelOperation(ctx context.Context, id string) error
	Close() error
}

// ComputeConfigOrigins resolves which profile or local override owns each config key (OR10/IC03).
func ComputeConfigOrigins(inst *Instance, profiles []Profile) []ConfigOrigin {
	profileMap := make(map[string]Profile, len(profiles))
	for _, p := range profiles {
		profileMap[p.Name] = p
	}
	origins := make(map[string]ConfigOrigin)
	// Incus applies profiles in order; later profiles override earlier ones.
	for _, pName := range inst.Profiles {
		if p, ok := profileMap[pName]; ok {
			for k, v := range p.Config {
				origins[k] = ConfigOrigin{Key: k, Value: v, Source: "profile:" + pName}
			}
		}
	}
	// Local instance config always overrides profiles.
	for k, v := range inst.Config {
		origins[k] = ConfigOrigin{Key: k, Value: v, Source: "local"}
	}
	out := make([]ConfigOrigin, 0, len(origins))
	for _, o := range origins {
		out = append(out, o)
	}
	return out
}
