// Package vmware implements a pure-Go VMware ESXi / vCenter client using govmomi
// for live VM inventory discovery and direct HttpNfcLease VMDK streaming export.
package vmware

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/vmware/govmomi"
	"github.com/vmware/govmomi/object"
	"github.com/vmware/govmomi/view"
	"github.com/vmware/govmomi/vim25/mo"
	"github.com/vmware/govmomi/vim25/types"
)

// SourceConfig defines connection parameters for an ESXi host or vCenter Server.
type SourceConfig struct {
	URL         string
	Username    string
	Password    string
	InsecureTLS bool
}

// VMInfo summarizes a discovered VMware virtual machine.
type VMInfo struct {
	MoRef        string  `json:"moref"`
	Name         string  `json:"name"`
	PowerState   string  `json:"power_state"`
	GuestOS      string  `json:"guest_os"`
	NumCPU       int32   `json:"num_cpu"`
	MemoryMB     int32   `json:"memory_mb"`
	Firmware     string  `json:"firmware"`
	DiskCount    int     `json:"disk_count"`
	TotalDiskGiB float64 `json:"total_disk_gib"`
	Annotation   string  `json:"annotation"`
}

func connect(ctx context.Context, cfg SourceConfig) (*govmomi.Client, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" {
		return nil, errors.New("vSphere / ESXi URL is required")
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		rawURL = "https://" + rawURL
	}
	if !strings.HasSuffix(rawURL, "/sdk") {
		rawURL = strings.TrimRight(rawURL, "/") + "/sdk"
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse ESXi/vCenter URL: %w", err)
	}
	u.User = url.UserPassword(cfg.Username, cfg.Password)
	c, err := govmomi.NewClient(ctx, u, cfg.InsecureTLS)
	if err != nil {
		return nil, fmt.Errorf("connect to ESXi/vCenter: %w", err)
	}
	return c, nil
}

// ListVMs connects to ESXi or vCenter and returns all non-template VirtualMachines.
func ListVMs(ctx context.Context, cfg SourceConfig) ([]VMInfo, error) {
	c, err := connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer c.Logout(context.Background())

	m := view.NewManager(c.Client)
	v, err := m.CreateContainerView(ctx, c.ServiceContent.RootFolder, []string{"VirtualMachine"}, true)
	if err != nil {
		return nil, fmt.Errorf("create VM container view: %w", err)
	}
	defer v.Destroy(context.Background())

	var vms []mo.VirtualMachine
	if err := v.Retrieve(ctx, []string{"VirtualMachine"}, []string{"summary", "config"}, &vms); err != nil {
		return nil, fmt.Errorf("retrieve VMs: %w", err)
	}

	out := make([]VMInfo, 0, len(vms))
	for _, vm := range vms {
		if vm.Summary.Config.Template {
			continue
		}
		var diskKB int64
		diskCount := 0
		if vm.Config != nil {
			for _, dev := range vm.Config.Hardware.Device {
				if vd, ok := dev.(*types.VirtualDisk); ok {
					diskKB += vd.CapacityInKB
					diskCount++
				}
			}
		}
		fw := "bios"
		if vm.Config != nil && vm.Config.Firmware != "" {
			fw = vm.Config.Firmware
		}
		out = append(out, VMInfo{
			MoRef:        vm.Reference().Value,
			Name:         vm.Summary.Config.Name,
			PowerState:   string(vm.Summary.Runtime.PowerState),
			GuestOS:      vm.Summary.Config.GuestFullName,
			NumCPU:       vm.Summary.Config.NumCpu,
			MemoryMB:     vm.Summary.Config.MemorySizeMB,
			Firmware:     fw,
			DiskCount:    diskCount,
			TotalDiskGiB: float64(diskKB) / (1024 * 1024),
			Annotation:   vm.Summary.Config.Annotation,
		})
	}
	return out, nil
}

// ExportPrimaryVMDK streams the primary VMDK disk of a powered-off VMware VM via HttpNfcLease into destPath.
func ExportPrimaryVMDK(ctx context.Context, cfg SourceConfig, vmMoRef, destPath string, progress func(pct int, msg string)) (*VMInfo, error) {
	c, err := connect(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer c.Logout(context.Background())

	ref := types.ManagedObjectReference{Type: "VirtualMachine", Value: vmMoRef}
	vmObj := object.NewVirtualMachine(c.Client, ref)

	var vmMO mo.VirtualMachine
	if err := vmObj.Properties(ctx, ref, []string{"summary", "config"}, &vmMO); err != nil {
		return nil, fmt.Errorf("load VM %s: %w", vmMoRef, err)
	}
	if vmMO.Summary.Runtime.PowerState != types.VirtualMachinePowerStatePoweredOff {
		return nil, fmt.Errorf("VM %q is %s; please power it off on ESXi/vCenter before migrating", vmMO.Summary.Config.Name, vmMO.Summary.Runtime.PowerState)
	}

	fw := "bios"
	diskCount := 0
	if vmMO.Config != nil {
		if vmMO.Config.Firmware != "" {
			fw = vmMO.Config.Firmware
		}
		for _, dev := range vmMO.Config.Hardware.Device {
			if _, ok := dev.(*types.VirtualDisk); ok {
				diskCount++
			}
		}
	}
	if diskCount > 1 {
		return nil, fmt.Errorf("VM %q has %d virtual disks; direct single-disk VMDK migration is blocked to prevent silent loss of secondary data disks — export secondary disks separately or convert via OVF/OVA", vmMO.Summary.Config.Name, diskCount)
	}
	info := &VMInfo{
		MoRef:      vmMoRef,
		Name:       vmMO.Summary.Config.Name,
		PowerState: string(vmMO.Summary.Runtime.PowerState),
		GuestOS:    vmMO.Summary.Config.GuestFullName,
		NumCPU:     vmMO.Summary.Config.NumCpu,
		MemoryMB:   vmMO.Summary.Config.MemorySizeMB,
		Firmware:   fw,
		DiskCount:  diskCount,
	}

	progress(10, fmt.Sprintf("Opening vSphere HttpNfcLease for %s...", info.Name))
	lease, err := vmObj.Export(ctx)
	if err != nil {
		return nil, fmt.Errorf("start HttpNfcLease export: %w", err)
	}
	leaseInfo, err := lease.Wait(ctx, nil)
	if err != nil {
		_ = lease.Abort(context.Background(), nil)
		return nil, fmt.Errorf("wait HttpNfcLease ready: %w", err)
	}

	// Pick the first VMDK device URL exposed by the lease
	var diskURL string
	for _, dev := range leaseInfo.DeviceUrl {
		if strings.HasSuffix(strings.ToLower(dev.Url), ".vmdk") || (dev.Disk != nil && *dev.Disk) {
			diskURL = dev.Url
			break
		}
	}
	if diskURL == "" && len(leaseInfo.DeviceUrl) > 0 {
		diskURL = leaseInfo.DeviceUrl[0].Url
	}
	if diskURL == "" {
		_ = lease.Abort(context.Background(), nil)
		return nil, errors.New("no exportable VMDK disk URL returned by ESXi/vCenter HttpNfcLease")
	}

	// Replace "*" wildcard host in ESXi NFC URLs with the actual ESXi hostname
	if strings.Contains(diskURL, "https://*/") || strings.Contains(diskURL, "http://*/") {
		rawBase := strings.TrimSpace(cfg.URL)
		if !strings.HasPrefix(rawBase, "http://") && !strings.HasPrefix(rawBase, "https://") {
			rawBase = "https://" + rawBase
		}
		if parsed, pErr := url.Parse(rawBase); pErr == nil && parsed.Host != "" {
			diskURL = strings.Replace(diskURL, "://*/", "://"+parsed.Host+"/", 1)
		}
	}

	progress(15, fmt.Sprintf("Streaming VMDK from ESXi/vCenter (%s)...", info.Name))
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: cfg.InsecureTLS},
		},
		Timeout: 0,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, diskURL, nil)
	if err != nil {
		_ = lease.Abort(context.Background(), nil)
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		_ = lease.Abort(context.Background(), nil)
		return nil, fmt.Errorf("download VMDK stream: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		_ = lease.Abort(context.Background(), nil)
		return nil, fmt.Errorf("ESXi VMDK download HTTP %d", resp.StatusCode)
	}

	outFile, err := os.Create(destPath)
	if err != nil {
		_ = lease.Abort(context.Background(), nil)
		return nil, err
	}
	defer outFile.Close()

	// Keep HttpNfcLease alive while streaming large VMDKs
	stopPing := make(chan struct{})
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		pct := int32(25)
		for {
			select {
			case <-stopPing:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				if pct < 90 {
					pct += 5
				}
				_ = lease.Progress(context.Background(), pct)
			}
		}
	}()

	_, copyErr := io.Copy(outFile, resp.Body)
	close(stopPing)
	if copyErr != nil {
		_ = lease.Abort(context.Background(), nil)
		return nil, fmt.Errorf("stream VMDK to disk: %w", copyErr)
	}
	_ = lease.Complete(context.Background())
	return info, nil
}
