package proxmox

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// ConvertLXCBackupToIncusImage streams a Proxmox vzdump LXC tarball (gzip or plain tar) into an
// Incus unified image tarball (gzip) consisting of metadata.yaml plus every rootfs entry prefixed with "rootfs/".
// The Proxmox-specific ./etc/vzdump/ directory is stripped. It returns the number of rootfs entries written.
func ConvertLXCBackupToIncusImage(src io.Reader, gzipped bool, dst io.Writer, arch, description string) (int, error) {
	var in io.Reader = src
	if gzipped {
		gz, err := gzip.NewReader(src)
		if err != nil {
			return 0, fmt.Errorf("open gzip stream: %w", err)
		}
		defer gz.Close()
		in = gz
	}
	if arch == "" {
		arch = "x86_64"
	}

	gzOut := gzip.NewWriter(dst)
	tw := tar.NewWriter(gzOut)

	meta := fmt.Sprintf("architecture: %s\ncreation_date: %d\nproperties:\n  description: %q\n  os: proxmox-import\n",
		arch, time.Now().Unix(), description)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "metadata.yaml",
		Mode:     0o644,
		Size:     int64(len(meta)),
		ModTime:  time.Now(),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return 0, err
	}
	if _, err := tw.Write([]byte(meta)); err != nil {
		return 0, err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "rootfs/", Mode: 0o755, Typeflag: tar.TypeDir, ModTime: time.Now()}); err != nil {
		return 0, err
	}

	tr := tar.NewReader(in)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return count, fmt.Errorf("read source tar: %w", err)
		}
		// Reject path traversal attempts outright instead of silently re-rooting them.
		if hasDotDotSegment(hdr.Name) {
			continue
		}
		clean := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(hdr.Name, "./")), "/")
		if clean == "" || clean == "." {
			continue
		}
		if clean == "etc/vzdump" || strings.HasPrefix(clean, "etc/vzdump/") {
			continue
		}
		newHdr := *hdr
		newHdr.Name = "rootfs/" + clean
		if hdr.Typeflag == tar.TypeDir && !strings.HasSuffix(newHdr.Name, "/") {
			newHdr.Name += "/"
		}
		if hdr.Typeflag == tar.TypeLink && hdr.Linkname != "" {
			newHdr.Linkname = "rootfs/" + strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(hdr.Linkname, "./")), "/")
		}
		// PAX/GNU long names are re-encoded by the writer automatically.
		newHdr.Format = tar.FormatPAX
		if err := tw.WriteHeader(&newHdr); err != nil {
			return count, fmt.Errorf("write header %s: %w", newHdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeRegA {
			if _, err := io.Copy(tw, tr); err != nil {
				return count, fmt.Errorf("copy %s: %w", clean, err)
			}
		}
		count++
	}
	if err := tw.Close(); err != nil {
		return count, err
	}
	if err := gzOut.Close(); err != nil {
		return count, err
	}
	if count == 0 {
		return 0, fmt.Errorf("source archive contains no root filesystem entries")
	}
	return count, nil
}

func hasDotDotSegment(name string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(name, "\\", "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
