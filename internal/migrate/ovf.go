package migrate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// OVFDescriptor holds key VM hardware metadata extracted from a DMTF OVF 1.x XML file (IM08).
type OVFDescriptor struct {
	Name      string `json:"name"`
	VCPUs     int    `json:"vcpus"`
	MemoryMB  int    `json:"memory_mb"`
	DiskHref  string `json:"disk_href"`
	OSDesc    string `json:"os_description,omitempty"`
}

// ParseOVF extracts VM name, vCPU count, memory (MB), and primary disk filename from an OVF XML document.
func ParseOVF(data []byte) (*OVFDescriptor, error) {
	type ovfFile struct {
		Href string `xml:"href,attr"`
	}
	type ovfItem struct {
		ResourceType    string `xml:"ResourceType"`
		VirtualQuantity string `xml:"VirtualQuantity"`
		AllocationUnits string `xml:"AllocationUnits"`
	}
	type ovfEnvelope struct {
		References struct {
			Files []ovfFile `xml:"File"`
		} `xml:"References"`
		VirtualSystem struct {
			ID   string `xml:"id,attr"`
			Name string `xml:"Name"`
			OS   struct {
				Description string `xml:"Description"`
			} `xml:"OperatingSystemSection"`
			Hardware struct {
				Items []ovfItem `xml:"Item"`
			} `xml:"VirtualHardwareSection"`
		} `xml:"VirtualSystem"`
	}

	var env ovfEnvelope
	if err := xml.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("parse OVF XML: %w", err)
	}

	desc := &OVFDescriptor{
		Name:   strings.TrimSpace(env.VirtualSystem.Name),
		OSDesc: strings.TrimSpace(env.VirtualSystem.OS.Description),
	}
	if desc.Name == "" {
		desc.Name = strings.TrimSpace(env.VirtualSystem.ID)
	}

	for _, f := range env.References.Files {
		lower := strings.ToLower(f.Href)
		if strings.HasSuffix(lower, ".vmdk") || strings.HasSuffix(lower, ".qcow2") || strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".img") {
			desc.DiskHref = f.Href
			break
		}
	}

	for _, it := range env.VirtualSystem.Hardware.Items {
		qty, err := strconv.Atoi(strings.TrimSpace(it.VirtualQuantity))
		if err != nil || qty <= 0 {
			continue
		}
		switch strings.TrimSpace(it.ResourceType) {
		case "3": // Processor (vCPU)
			desc.VCPUs = qty
		case "4": // Memory
			units := strings.ToLower(it.AllocationUnits)
			switch {
			case strings.Contains(units, "2^30") || strings.Contains(units, "giga"):
				desc.MemoryMB = qty * 1024
			case strings.Contains(units, "2^10") || strings.Contains(units, "kilo"):
				desc.MemoryMB = qty / 1024
			default: // default MB (byte * 2^20)
				desc.MemoryMB = qty
			}
		}
	}
	return desc, nil
}

// ExtractOVA safely extracts an OVA tar archive into destDir, parses any .ovf descriptor,
// and returns the descriptor plus the extracted primary disk path.
func ExtractOVA(ovaPath, destDir string) (*OVFDescriptor, string, error) {
	f, err := os.Open(ovaPath)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()

	tr := tar.NewReader(f)
	var ovfDesc *OVFDescriptor
	var diskPath string

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("read OVA tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if base == "." || base == ".." || base == "" {
			continue
		}
		lower := strings.ToLower(base)
		if strings.HasSuffix(lower, ".ovf") {
			raw, err := io.ReadAll(io.LimitReader(tr, 8<<20))
			if err != nil {
				return nil, "", err
			}
			if parsed, pErr := ParseOVF(raw); pErr == nil {
				ovfDesc = parsed
			}
			continue
		}
		if strings.HasSuffix(lower, ".vmdk") || strings.HasSuffix(lower, ".qcow2") || strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".img") {
			outPath := filepath.Join(destDir, base)
			out, err := os.Create(outPath)
			if err != nil {
				return nil, "", err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return nil, "", err
			}
			_ = out.Close()
			if diskPath == "" {
				diskPath = outPath
			}
		}
	}

	if diskPath == "" {
		return ovfDesc, "", fmt.Errorf("no virtual disk (.vmdk, .qcow2, .raw, .img) found inside OVA archive")
	}
	return ovfDesc, diskPath, nil
}

// HasQemuImg reports whether qemu-img is available on the IncusCenter host for VMDK/QCOW2 conversion.
func HasQemuImg() bool {
	_, err := exec.LookPath("qemu-img")
	return err == nil
}

// ConvertDiskToRaw converts a virtual disk (.vmdk, .qcow2, .vdi, .vhdx) to a raw disk image using qemu-img.
// If the input is already .raw or .img, it returns srcPath directly without conversion.
func ConvertDiskToRaw(ctx context.Context, srcPath, dstRawPath string) (string, error) {
	lower := strings.ToLower(srcPath)
	if strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".img") {
		return srcPath, nil
	}
	if !HasQemuImg() {
		return "", fmt.Errorf("qemu-img is not installed on the IncusCenter server (install qemu-utils to convert %s, or upload a .raw/.img disk)", filepath.Ext(srcPath))
	}
	cmd := exec.CommandContext(ctx, "qemu-img", "convert", "-O", "raw", srcPath, dstRawPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("qemu-img convert failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return dstRawPath, nil
}

// WriteIncusVMMetadataTar creates a minimal valid Incus VM metadata.tar.gz for POST /1.0/images.
func WriteIncusVMMetadataTar(dstPath, description, arch string) error {
	if arch == "" {
		arch = "x86_64"
	}
	if description == "" {
		description = "Imported VM image"
	}
	metaYAML := fmt.Sprintf("architecture: %s\ncreation_date: %d\nproperties:\n  description: %q\n  os: imported\n",
		arch, time.Now().UTC().Unix(), description)

	f, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer f.Close()

	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	hdr := &tar.Header{
		Name:    "metadata.yaml",
		Mode:    0644,
		Size:    int64(len(metaYAML)),
		ModTime: time.Now().UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = tw.Write([]byte(metaYAML))
	return err
}
