package proxmox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"testing"
)

func TestConvertLXCBackupToIncusImage(t *testing.T) {
	var src bytes.Buffer
	gz := gzip.NewWriter(&src)
	tw := tar.NewWriter(gz)
	write := func(name string, typ byte, body string) {
		h := &tar.Header{Name: name, Typeflag: typ, Mode: 0o644, Size: int64(len(body))}
		if typ == tar.TypeDir {
			h.Size = 0
			h.Mode = 0o755
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			_, _ = tw.Write([]byte(body))
		}
	}
	write("./", tar.TypeDir, "")
	write("./etc/", tar.TypeDir, "")
	write("./etc/hostname", tar.TypeReg, "web01\n")
	write("./etc/vzdump/", tar.TypeDir, "")
	write("./etc/vzdump/pct.conf", tar.TypeReg, "hostname: web01\n")
	write("../evil", tar.TypeReg, "x")
	_ = tw.Close()
	_ = gz.Close()

	var out bytes.Buffer
	n, err := ConvertLXCBackupToIncusImage(&src, true, &out, "x86_64", "test")
	if err != nil {
		t.Fatalf("convert failed: %v", err)
	}
	if n != 2 {
		t.Fatalf("expected 2 rootfs entries (etc/, etc/hostname), got %d", n)
	}

	gr, err := gzip.NewReader(&out)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	names := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		names[h.Name] = string(b)
	}
	if _, ok := names["metadata.yaml"]; !ok {
		t.Fatalf("metadata.yaml missing: %v", names)
	}
	if names["rootfs/etc/hostname"] != "web01\n" {
		t.Fatalf("rootfs/etc/hostname missing or wrong: %v", names)
	}
	for n := range names {
		if bytes.Contains([]byte(n), []byte("vzdump")) || bytes.Contains([]byte(n), []byte("evil")) {
			t.Fatalf("unexpected entry %s leaked into image", n)
		}
	}
}
