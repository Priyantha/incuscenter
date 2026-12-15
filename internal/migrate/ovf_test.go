package migrate

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"
)

func TestParseOVFAndExtractOVA(t *testing.T) {
	sampleOVF := `<?xml version="1.0" encoding="UTF-8"?>
<Envelope xmlns="http://schemas.dmtf.org/ovf/envelope/1" xmlns:rasd="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_ResourceAllocationSettingData">
  <References>
    <File ovf:href="web-disk1.vmdk" ovf:id="file1"/>
  </References>
  <VirtualSystem ovf:id="legacy-web">
    <Name>legacy-web-01</Name>
    <OperatingSystemSection>
      <Description>Ubuntu Linux (64-bit)</Description>
    </OperatingSystemSection>
    <VirtualHardwareSection>
      <Item>
        <rasd:ResourceType>3</rasd:ResourceType>
        <rasd:VirtualQuantity>4</rasd:VirtualQuantity>
      </Item>
      <Item>
        <rasd:ResourceType>4</rasd:ResourceType>
        <rasd:AllocationUnits>byte * 2^20</rasd:AllocationUnits>
        <rasd:VirtualQuantity>8192</rasd:VirtualQuantity>
      </Item>
    </VirtualHardwareSection>
  </VirtualSystem>
</Envelope>`

	desc, err := ParseOVF([]byte(sampleOVF))
	if err != nil {
		t.Fatalf("ParseOVF failed: %v", err)
	}
	if desc.Name != "legacy-web-01" || desc.VCPUs != 4 || desc.MemoryMB != 8192 || desc.DiskHref != "web-disk1.vmdk" {
		t.Fatalf("unexpected OVF descriptor: %+v", desc)
	}

	// Build a minimal OVA tar archive and verify ExtractOVA
	tmp := t.TempDir()
	ovaPath := filepath.Join(tmp, "test.ova")
	f, err := os.Create(ovaPath)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for name, content := range map[string]string{
		"vm.ovf":         sampleOVF,
		"web-disk1.vmdk": "dummy-vmdk-bytes",
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = f.Close()

	outDir := filepath.Join(tmp, "extracted")
	_ = os.MkdirAll(outDir, 0755)
	gotDesc, diskPath, err := ExtractOVA(ovaPath, outDir)
	if err != nil {
		t.Fatalf("ExtractOVA failed: %v", err)
	}
	if gotDesc == nil || gotDesc.Name != "legacy-web-01" {
		t.Fatalf("expected parsed OVF from OVA, got %+v", gotDesc)
	}
	if filepath.Base(diskPath) != "web-disk1.vmdk" {
		t.Fatalf("expected extracted web-disk1.vmdk, got %s", diskPath)
	}
}
