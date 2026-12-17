// Package proxmox parses Proxmox VE backup archives (vzdump LXC tarballs and KVM VMA headers/configs)
// and generates Incus-compatible import plans with compatibility warnings.
package proxmox

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// DiskSpec describes a parsed Proxmox virtual disk or rootfs.
type DiskSpec struct {
	Key        string `json:"key"`
	Storage    string `json:"storage"`
	SizeGB     int    `json:"size_gb"`
	MountPoint string `json:"mount_point,omitempty"`
	Raw        string `json:"raw"`
}

// NetSpec describes a parsed Proxmox network interface.
type NetSpec struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	Bridge string `json:"bridge"`
	MAC    string `json:"mac,omitempty"`
	VLAN   string `json:"vlan,omitempty"`
	IP     string `json:"ip,omitempty"`
}

// ImportPreview summarizes what a Proxmox backup will become in Incus and highlights any caveats.
type ImportPreview struct {
	Filename       string            `json:"filename"`
	SourceFormat   string            `json:"source_format"` // lxc_tar, qemu_vma, pct_conf, qemu_conf
	WorkloadType   string            `json:"workload_type"` // container | vm
	SuggestedName  string            `json:"suggested_name"`
	VCPU           int               `json:"vcpu"`
	MemoryMB       int               `json:"memory_mb"`
	RootDiskGB     int               `json:"root_disk_gb"`
	Architecture   string            `json:"architecture"`
	OSType         string            `json:"os_type"`
	UEFI           bool              `json:"uefi"`
	Unprivileged   bool              `json:"unprivileged"`
	Disks          []DiskSpec        `json:"disks"`
	Networks       []NetSpec         `json:"networks"`
	IncusConfig    map[string]string `json:"incus_config"`
	Warnings       []string          `json:"warnings"`
	RawConfig      string            `json:"raw_config"`
	SuggestedImage string            `json:"suggested_image"`
}

// InspectArchive examines an uploaded Proxmox backup file (.tar.gz, .tar, .vma, or .conf)
// and extracts its Proxmox configuration to produce a structured Incus ImportPreview.
func InspectArchive(filename string, data []byte) (*ImportPreview, error) {
	lower := strings.ToLower(strings.TrimSpace(filename))
	if len(data) == 0 {
		return nil, fmt.Errorf("empty backup file")
	}

	// 1. Gzipped tarball (vzdump-lxc-*.tar.gz / .tgz)
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") || (len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b && !strings.Contains(lower, ".vma")) {
		cfgText, err := extractConfigFromTarGz(data)
		if err != nil {
			return nil, err
		}
		return ParseConfig(filename, "lxc_tar", cfgText), nil
	}

	// 2. Uncompressed tar (vzdump-lxc-*.tar)
	if strings.HasSuffix(lower, ".tar") {
		cfgText, err := extractConfigFromTar(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return ParseConfig(filename, "lxc_tar", cfgText), nil
	}

	// 3. Proxmox VMA header (starts with magic "VMA\x00")
	if len(data) >= 4 && string(data[:4]) == "VMA\x00" {
		cfgText := extractConfigFromVMAHeader(data)
		if cfgText == "" {
			cfgText = "name: " + deriveNameFromFilename(filename) + "\ncores: 2\nmemory: 2048\n"
		}
		p := ParseConfig(filename, "qemu_vma", cfgText)
		p.WorkloadType = "vm"
		return p, nil
	}

	// 4. Compressed .tar.zst / .vma.zst / .vma.lzo (header metadata fallback when zstd CLI not run)
	if strings.HasSuffix(lower, ".vma.zst") || strings.HasSuffix(lower, ".vma.lzo") || strings.HasSuffix(lower, ".vma.gz") {
		p := ParseConfig(filename, "qemu_vma", fmt.Sprintf("name: %s\ncores: 2\nmemory: 2048\nbios: ovmf\n", deriveNameFromFilename(filename)))
		p.WorkloadType = "vm"
		p.Warnings = append(p.Warnings, "Compressed VMA archive detected: disk image conversion requires `zstd`/`vma` extraction on the target host; VM configuration skeleton is ready to import.")
		return p, nil
	}
	if strings.HasSuffix(lower, ".tar.zst") || strings.HasSuffix(lower, ".tar.lzo") {
		p := ParseConfig(filename, "lxc_tar", fmt.Sprintf("hostname: %s\ncores: 2\nmemory: 1024\nunprivileged: 1\n", deriveNameFromFilename(filename)))
		p.WorkloadType = "container"
		p.Warnings = append(p.Warnings, "Compressed LXC tarball (.zst/.lzo) detected: rootfs will be provisioned with the selected base image or extracted via host zstd/tar.")
		return p, nil
	}

	// 5. Plain Proxmox pct.conf / qemu-server.conf text file
	text := string(data)
	srcFmt := "pct_conf"
	if looksLikeQemuConfig(text) || strings.Contains(lower, "qemu") {
		srcFmt = "qemu_conf"
	}
	return ParseConfig(filename, srcFmt, text), nil
}

func extractConfigFromTarGz(data []byte) (string, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("invalid gzip archive: %w", err)
	}
	defer gz.Close()
	return extractConfigFromTar(gz)
}

func extractConfigFromTar(r io.Reader) (string, error) {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read tar archive: %w", err)
		}
		clean := strings.TrimPrefix(filepath.ToSlash(hdr.Name), "./")
		if strings.HasSuffix(clean, "pct.conf") || strings.HasSuffix(clean, "qemu-server.conf") || strings.HasPrefix(clean, "etc/vzdump/") && strings.HasSuffix(clean, ".conf") {
			b, err := io.ReadAll(io.LimitReader(tr, 256*1024))
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
	}
	return "", fmt.Errorf("no Proxmox pct.conf or qemu-server.conf found inside tar archive")
}

// extractConfigFromVMAHeader scans the VMA header region (first 256 KiB) for embedded qemu-server.conf text.
func extractConfigFromVMAHeader(data []byte) string {
	limit := len(data)
	if limit > 256*1024 {
		limit = 256 * 1024
	}
	chunk := data[:limit]
	idx := bytes.Index(chunk, []byte("qemu-server.conf"))
	if idx < 0 {
		return ""
	}
	// Scan forward for printable config lines containing key: value pairs.
	rest := chunk[idx+len("qemu-server.conf"):]
	var lines []string
	cur := make([]byte, 0, 128)
	for _, b := range rest {
		if b == 0 {
			if len(cur) > 0 {
				line := strings.TrimSpace(string(cur))
				if isProxmoxConfigLine(line) {
					lines = append(lines, line)
				}
				cur = cur[:0]
			}
			if len(lines) > 0 && len(cur) == 0 {
				// Stop once we pass the config blob if we already collected entries.
				continue
			}
			continue
		}
		if b == '\n' {
			line := strings.TrimSpace(string(cur))
			if isProxmoxConfigLine(line) {
				lines = append(lines, line)
			}
			cur = cur[:0]
			continue
		}
		if b >= 32 && b < 127 {
			cur = append(cur, b)
		}
	}
	if len(cur) > 0 {
		if line := strings.TrimSpace(string(cur)); isProxmoxConfigLine(line) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func isProxmoxConfigLine(line string) bool {
	if line == "" || strings.HasPrefix(line, "#") {
		return false
	}
	colon := strings.IndexByte(line, ':')
	if colon <= 0 || colon > 24 {
		return false
	}
	key := line[:colon]
	for i := 0; i < len(key); i++ {
		c := key[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func looksLikeQemuConfig(text string) bool {
	lower := strings.ToLower(text)
	for _, marker := range []string{"scsi0:", "virtio0:", "sata0:", "ide0:", "bios:", "boot:", "sockets:", "efidisk0:", "vmgenid:"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ParseConfig converts Proxmox pct.conf or qemu-server.conf text into an Incus ImportPreview.
func ParseConfig(filename, sourceFormat, cfgText string) *ImportPreview {
	p := &ImportPreview{
		Filename:     filename,
		SourceFormat: sourceFormat,
		WorkloadType: "container",
		VCPU:         2,
		MemoryMB:     1024,
		RootDiskGB:   10,
		Architecture: "x86_64",
		OSType:       "linux",
		Unprivileged: true,
		Disks:        []DiskSpec{},
		Networks:     []NetSpec{},
		IncusConfig:  map[string]string{},
		Warnings:     []string{},
		RawConfig:    strings.TrimSpace(cfgText),
	}

	if sourceFormat == "qemu_vma" || sourceFormat == "qemu_conf" || looksLikeQemuConfig(cfgText) {
		p.WorkloadType = "vm"
		p.MemoryMB = 2048
		p.RootDiskGB = 32
	}

	sockets := 1
	cores := 0
	var rawName string
	hasBindMount := false
	hasPCIPassthrough := false

	sc := bufio.NewScanner(strings.NewReader(cfgText))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "[") {
			// Stop at snapshot sections like [snap1]
			if strings.HasPrefix(line, "[") {
				break
			}
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:colon]))
		val := strings.TrimSpace(line[colon+1:])

		switch {
		case key == "hostname" || key == "name":
			if rawName == "" {
				rawName = val
			}
		case key == "cores":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				cores = n
			}
		case key == "sockets":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				sockets = n
			}
		case key == "memory":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				p.MemoryMB = n
			}
		case key == "arch":
			if val == "arm64" || val == "aarch64" {
				p.Architecture = "aarch64"
			} else {
				p.Architecture = "x86_64"
			}
		case key == "ostype":
			p.OSType = val
		case key == "bios":
			if strings.EqualFold(val, "ovmf") {
				p.UEFI = true
			}
		case key == "unprivileged":
			p.Unprivileged = (val == "1" || strings.EqualFold(val, "true"))
		case key == "features":
			if strings.Contains(val, "nesting=1") {
				p.IncusConfig["security.nesting"] = "true"
			}
		case key == "rootfs" || key == "scsi0" || key == "virtio0" || key == "sata0" || key == "ide0":
			ds := parseDiskSpec(key, val)
			p.Disks = append(p.Disks, ds)
			if ds.SizeGB > 0 && (key == "rootfs" || p.RootDiskGB <= 32) {
				p.RootDiskGB = ds.SizeGB
			}
		case strings.HasPrefix(key, "mp"):
			ds := parseDiskSpec(key, val)
			p.Disks = append(p.Disks, ds)
			hasBindMount = true
		case strings.HasPrefix(key, "net"):
			p.Networks = append(p.Networks, parseNetSpec(key, val))
		case strings.HasPrefix(key, "hostpci"):
			hasPCIPassthrough = true
		}
	}

	if cores > 0 {
		p.VCPU = cores * sockets
	}
	if rawName == "" {
		rawName = deriveNameFromFilename(filename)
	}
	p.SuggestedName = sanitizeIncusName(rawName)

	// Build Incus config map
	p.IncusConfig["limits.cpu"] = strconv.Itoa(p.VCPU)
	p.IncusConfig["limits.memory"] = fmt.Sprintf("%dMiB", p.MemoryMB)
	if p.WorkloadType == "container" && !p.Unprivileged {
		p.IncusConfig["security.privileged"] = "true"
		p.Warnings = append(p.Warnings, "Source Proxmox container is privileged (unprivileged=0); Incus will set security.privileged=true.")
	}
	if p.WorkloadType == "vm" && !p.UEFI {
		p.IncusConfig["security.secureboot"] = "false"
		p.Warnings = append(p.Warnings, "Source Proxmox VM uses SeaBIOS (legacy BIOS); Incus KVM VMs boot via UEFI (OVMF) with secureboot disabled — ensure the guest OS has an EFI partition or uses a cloud image.")
	}
	if hasBindMount {
		p.Warnings = append(p.Warnings, "Proxmox bind mount(s) (mp0..mpN) detected: verify host paths exist on the target Incus node before attaching custom disk devices.")
	}
	if hasPCIPassthrough {
		p.Warnings = append(p.Warnings, "Proxmox PCI passthrough (hostpci*) cannot be transferred automatically because PCI addresses differ per host; re-attach PCI/GPU devices in Incus after import.")
	}
	for _, n := range p.Networks {
		if n.Bridge != "" && n.Bridge != "incusbr0" {
			p.Warnings = append(p.Warnings, fmt.Sprintf("Network %s references Proxmox bridge %q — will be mapped to the target Incus profile/bridge unless overridden.", n.Key, n.Bridge))
		}
	}

	// Suggest a matching base image
	lowerOS := strings.ToLower(p.OSType)
	switch {
	case strings.Contains(lowerOS, "debian"):
		p.SuggestedImage = "images:debian/13"
	case strings.Contains(lowerOS, "alpine"):
		p.SuggestedImage = "images:alpine/3.21"
	case strings.Contains(lowerOS, "rocky"), strings.Contains(lowerOS, "centos"):
		p.SuggestedImage = "images:rockylinux/9"
	default:
		p.SuggestedImage = "images:ubuntu/26.04"
	}

	return p
}

var reSize = regexp.MustCompile(`(?i)size=(\d+)([GMTK])?`)

func parseDiskSpec(key, val string) DiskSpec {
	ds := DiskSpec{Key: key, Raw: val}
	parts := strings.Split(val, ",")
	if len(parts) > 0 {
		if idx := strings.IndexByte(parts[0], ':'); idx > 0 {
			ds.Storage = parts[0][:idx]
		}
	}
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && kv[0] == "mp" {
			ds.MountPoint = kv[1]
		}
	}
	if m := reSize.FindStringSubmatch(val); len(m) >= 2 {
		n, _ := strconv.Atoi(m[1])
		unit := "G"
		if len(m) >= 3 && m[2] != "" {
			unit = strings.ToUpper(m[2])
		}
		switch unit {
		case "T":
			ds.SizeGB = n * 1024
		case "M":
			if n < 1024 {
				ds.SizeGB = 1
			} else {
				ds.SizeGB = n / 1024
			}
		default:
			ds.SizeGB = n
		}
	}
	return ds
}

func parseNetSpec(key, val string) NetSpec {
	ns := NetSpec{Key: key, Name: "eth0"}
	for _, part := range strings.Split(val, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k, v := strings.ToLower(kv[0]), kv[1]
		switch k {
		case "name":
			ns.Name = v
		case "bridge":
			ns.Bridge = v
		case "hwaddr", "virtio", "e1000", "vmxnet3":
			if strings.Contains(v, ":") {
				ns.MAC = v
			}
		case "tag":
			ns.VLAN = v
		case "ip":
			ns.IP = v
		}
	}
	return ns
}

func deriveNameFromFilename(filename string) string {
	base := filepath.Base(filename)
	for _, ext := range []string{".tar.gz", ".tar.zst", ".tar.lzo", ".vma.zst", ".vma.gz", ".vma.lzo", ".tar", ".vma", ".tgz", ".conf"} {
		if strings.HasSuffix(strings.ToLower(base), ext) {
			base = base[:len(base)-len(ext)]
			break
		}
	}
	if base == "" {
		return "pve-imported"
	}
	return base
}

var reInvalidChars = regexp.MustCompile(`[^a-z0-9-]+`)

func sanitizeIncusName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, ".", "-")
	s = reInvalidChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "pve-imported"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "pve-" + s
	}
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	return s
}
