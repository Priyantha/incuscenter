package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/incus"
	"incuscenter/internal/migrate"
)

// handleImportCapabilities reports whether qemu-img is available on IncusCenter for VMDK/QCOW2/OVA conversion (IM08).
func (s *Server) handleImportCapabilities(w http.ResponseWriter, r *http.Request) {
	hasQemu := migrate.HasQemuImg()
	formats := []string{".raw", ".img"}
	if hasQemu {
		formats = append([]string{".ova", ".vmdk", ".qcow2", ".vdi", ".vhdx"}, formats...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"qemu_img_available": hasQemu,
		"supported_formats":  formats,
	})
}

// handleImportVM accepts an uploaded .ova, .vmdk, .qcow2, .raw, or .img file, converts it to raw if needed,
// imports it as an Incus VM image, and launches a new virtual machine on the selected host (IM08).
func (s *Server) handleImportVM(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	hc := s.getHTTPConnector(w, r, hostID)
	if hc == nil {
		return
	}

	tmpDir, err := os.MkdirTemp("", "incuscenter-import-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		writeError(w, http.StatusBadRequest, "expected multipart/form-data: "+err.Error())
		return
	}

	fields := map[string]string{}
	var uploadedPath, uploadedName string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			writeError(w, http.StatusBadRequest, "multipart read error: "+err.Error())
			return
		}
		if part.FormName() == "file" {
			uploadedName = filepath.Base(part.FileName())
			if uploadedName == "" || uploadedName == "." {
				uploadedName = "disk.raw"
			}
			uploadedPath = filepath.Join(tmpDir, uploadedName)
			f, err := os.Create(uploadedPath)
			if err != nil {
				_ = part.Close()
				_ = os.RemoveAll(tmpDir)
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			_, cpErr := io.Copy(f, part)
			_ = f.Close()
			_ = part.Close()
			if cpErr != nil {
				_ = os.RemoveAll(tmpDir)
				writeError(w, http.StatusBadRequest, "upload stream interrupted: "+cpErr.Error())
				return
			}
			continue
		}
		val, _ := io.ReadAll(io.LimitReader(part, 8192))
		fields[part.FormName()] = strings.TrimSpace(string(val))
		_ = part.Close()
	}

	if uploadedPath == "" {
		_ = os.RemoveAll(tmpDir)
		writeError(w, http.StatusBadRequest, "missing 'file' upload")
		return
	}

	project := fields["project"]
	if project == "" {
		project = "default"
	}
	vmName := fields["name"]
	if vmName == "" {
		vmName = strings.TrimSuffix(uploadedName, filepath.Ext(uploadedName))
	}
	vmName = strings.ToLower(strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, vmName))
	vmName = strings.Trim(vmName, "-")
	if vmName == "" {
		vmName = fmt.Sprintf("imported-vm-%d", time.Now().Unix())
	}

	task, err := s.tasks.Create(r.Context(), hostID, actor, "vm.import", project, "instance", vmName)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.tasks.UpdateProgress(r.Context(), task.ID, 10, fmt.Sprintf("Received %s, preparing import...", uploadedName))

	go func(tID, hID, proj, name, upPath, upName, tmp string, flds map[string]string, u *auth.User) {
		defer os.RemoveAll(tmp)
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
		defer cancel()

		fail := func(msg string) {
			s.tasks.Complete(ctx, tID, "", "failed", msg)
			s.authSvc.RecordAudit(ctx, u, "vm.import", "instance", hID+"/"+proj+"/"+name, "failed", map[string]any{"error": msg})
		}

		diskPath := upPath
		cpu := flds["cpu"]
		mem := flds["memory"]

		if strings.HasSuffix(strings.ToLower(upName), ".ova") {
			s.tasks.UpdateProgress(ctx, tID, 20, "Extracting OVA archive and parsing OVF descriptor...")
			ovf, extractedDisk, err := migrate.ExtractOVA(upPath, tmp)
			if err != nil {
				fail(err.Error())
				return
			}
			diskPath = extractedDisk
			if ovf != nil {
				if cpu == "" && ovf.VCPUs > 0 {
					cpu = strconv.Itoa(ovf.VCPUs)
				}
				if mem == "" && ovf.MemoryMB > 0 {
					mem = fmt.Sprintf("%dMiB", ovf.MemoryMB)
				}
			}
		}

		s.tasks.UpdateProgress(ctx, tID, 35, fmt.Sprintf("Converting %s to raw disk format...", filepath.Base(diskPath)))
		rawPath, err := migrate.ConvertDiskToRaw(ctx, diskPath, filepath.Join(tmp, "rootfs.img"))
		if err != nil {
			fail(err.Error())
			return
		}

		metaTarPath := filepath.Join(tmp, "metadata.tar.gz")
		if err := migrate.WriteIncusVMMetadataTar(metaTarPath, "Imported from "+upName, "x86_64"); err != nil {
			fail("build metadata tarball: " + err.Error())
			return
		}

		metaFile, err := os.Open(metaTarPath)
		if err != nil {
			fail(err.Error())
			return
		}
		defer metaFile.Close()
		rawFile, err := os.Open(rawPath)
		if err != nil {
			fail(err.Error())
			return
		}
		defer rawFile.Close()

		alias := fmt.Sprintf("import-%s-%d", name, time.Now().Unix())
		s.tasks.UpdateProgress(ctx, tID, 55, "Uploading converted VM image to Incus host...")
		op, err := hc.ImportVMImage(ctx, proj, metaFile, rawFile, alias)
		if err != nil {
			fail(err.Error())
			return
		}
		fingerprint := ""
		if op != nil && op.ID != "" {
			doneOp, wErr := hc.WaitOperation(ctx, op.ID)
			if wErr != nil {
				fail("wait image import: " + wErr.Error())
				return
			}
			if doneOp != nil && len(doneOp.Metadata) > 0 {
				var imMeta struct {
					Fingerprint string `json:"fingerprint"`
				}
				if json.Unmarshal(doneOp.Metadata, &imMeta) == nil {
					fingerprint = imMeta.Fingerprint
				}
			}
		}

		if flds["image_only"] == "true" {
			s.collector.PollHost(ctx, hID)
			s.tasks.UpdateProgress(ctx, tID, 100, "Imported VM image as alias "+alias)
			s.tasks.Complete(ctx, tID, "", "succeeded", "")
			s.authSvc.RecordAudit(ctx, u, "vm.import", "image", hID+"/"+proj+"/"+alias, "success", map[string]any{"source": upName})
			return
		}

		s.tasks.UpdateProgress(ctx, tID, 80, fmt.Sprintf("Provisioning virtual machine %s from imported image...", name))
		secBoot := flds["secure_boot"] == "true"
		spec := incus.InstanceCreateSpec{
			Project:          proj,
			Name:             name,
			Description:      "Imported from " + upName,
			Type:             "virtual-machine",
			SourceType:       "local",
			ImageFingerprint: fingerprint,
			Profiles:         []string{"default"},
			Pool:             flds["pool"],
			Network:          flds["network"],
			CPULimit:         cpu,
			MemoryLimit:      mem,
			SecureBoot:       &secBoot,
			StartNow:         flds["start_now"] == "true",
		}
		if spec.ImageFingerprint == "" {
			// Fallback to image alias lookup
			if imgs, err := hc.ListImages(ctx, proj); err == nil {
				for _, im := range imgs {
					for _, a := range im.Aliases {
						if a.Name == alias {
							spec.ImageFingerprint = im.Fingerprint
							break
						}
					}
				}
			}
		}
		if spec.ImageFingerprint == "" {
			fail("image imported but fingerprint could not be resolved")
			return
		}
		cOp, err := hc.CreateInstance(ctx, spec)
		if err != nil {
			fail("create VM from imported image: " + err.Error())
			return
		}
		if cOp != nil && cOp.ID != "" {
			if _, wErr := hc.WaitOperation(ctx, cOp.ID); wErr != nil {
				fail("wait VM creation: " + wErr.Error())
				return
			}
		}
		s.collector.PollHost(ctx, hID)
		s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("Imported and provisioned VM %s", name))
		s.tasks.Complete(ctx, tID, "", "succeeded", "")
		s.authSvc.RecordAudit(ctx, u, "vm.import", "instance", hID+"/"+proj+"/"+name, "success", map[string]any{"source": upName, "alias": alias})
	}(task.ID, hostID, project, vmName, uploadedPath, uploadedName, tmpDir, fields, actor)

	writeJSON(w, http.StatusAccepted, map[string]any{"task": task, "name": vmName})
}
