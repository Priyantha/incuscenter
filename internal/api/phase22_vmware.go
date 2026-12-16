package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/migrate"
	"incuscenter/internal/vmware"
)

type vmwareSourceRecord struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Username    string    `json:"username"`
	InsecureTLS bool      `json:"insecure_tls"`
	CreatedAt   time.Time `json:"created_at"`
}

func (s *Server) loadVMwareSourceConfig(ctx context.Context, id string) (vmware.SourceConfig, error) {
	var u, user string
	var passEnc sql.NullString
	var insec int
	if err := s.db.QueryRowContext(ctx, `SELECT url, username, password_enc, insecure_tls FROM vmware_sources WHERE id = ?`, id).Scan(&u, &user, &passEnc, &insec); err != nil {
		return vmware.SourceConfig{}, fmt.Errorf("VMware source not found")
	}
	pass := ""
	if passEnc.Valid && passEnc.String != "" {
		if plain, err := s.vault.Decrypt(passEnc.String); err == nil {
			pass = string(plain)
		}
	}
	return vmware.SourceConfig{
		URL:         u,
		Username:    user,
		Password:    pass,
		InsecureTLS: insec != 0,
	}, nil
}

func (s *Server) handleListVMwareSources(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT id, name, url, username, insecure_tls, created_at FROM vmware_sources ORDER BY name ASC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []vmwareSourceRecord{}
	for rows.Next() {
		var rec vmwareSourceRecord
		var insec int
		if rows.Scan(&rec.ID, &rec.Name, &rec.URL, &rec.Username, &insec, &rec.CreatedAt) == nil {
			rec.InsecureTLS = insec != 0
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": out})
}

func (s *Server) handleCreateVMwareSource(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		InsecureTLS bool   `json:"insecure_tls"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.URL = strings.TrimSpace(req.URL)
	req.Username = strings.TrimSpace(req.Username)
	if req.Name == "" || req.URL == "" || req.Username == "" {
		writeError(w, http.StatusBadRequest, "name, url, and username are required")
		return
	}
	passEnc := ""
	if req.Password != "" {
		passEnc, _ = s.vault.Encrypt([]byte(req.Password))
	}
	insecInt := 0
	if req.InsecureTLS {
		insecInt = 1
	}
	idHex, _ := crypto.RandomHex(6)
	id := "vmw-" + idHex
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO vmware_sources (id, name, url, username, password_enc, insecure_tls) VALUES (?, ?, ?, ?, ?, ?)
	`, id, req.Name, req.URL, req.Username, passEnc, insecInt)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "vmware.source.create", "vmware_source", req.Name, "success", nil)
	writeJSON(w, http.StatusCreated, map[string]string{"id": id})
}

func (s *Server) handleDeleteVMwareSource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	_, _ = s.db.ExecContext(r.Context(), `DELETE FROM vmware_sources WHERE id = ?`, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListVMwareVMs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, err := s.loadVMwareSourceConfig(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	vms, err := vmware.ListVMs(ctx, cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vms": vms})
}

func (s *Server) handleMigrateVMwareVM(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	sourceID := r.PathValue("id")
	var req struct {
		VMMoRef      string `json:"vm_moref"`
		TargetHostID string `json:"target_host_id"`
		TargetProj   string `json:"target_project"`
		TargetName   string `json:"target_name"`
		TargetPool   string `json:"target_pool"`
		TargetNet    string `json:"target_network"`
		DiskBus      string `json:"disk_bus"` // nvme, virtio-scsi, virtio-blk
		SecureBoot   bool   `json:"secure_boot"`
		StartNow     bool   `json:"start_now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.VMMoRef = strings.TrimSpace(req.VMMoRef)
	req.TargetName = strings.TrimSpace(req.TargetName)
	if req.VMMoRef == "" || req.TargetHostID == "" || req.TargetName == "" {
		writeError(w, http.StatusBadRequest, "vm_moref, target_host_id, and target_name are required")
		return
	}
	if req.TargetProj == "" {
		req.TargetProj = "default"
	}
	if req.DiskBus == "" {
		req.DiskBus = "nvme"
	}

	vmwCfg, err := s.loadVMwareSourceConfig(r.Context(), sourceID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	hc := s.getHTTPConnector(w, r, req.TargetHostID)
	if hc == nil {
		return
	}

	task, _ := s.tasks.Create(r.Context(), req.TargetHostID, actor, "vmware.migrate", req.TargetProj, "instance", req.TargetName)
	go func(tID string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		fail := func(msg string) {
			s.tasks.Complete(ctx, tID, "", "failed", msg)
		}

		tmpDir, err := os.MkdirTemp("", "incuscenter-vmware-*")
		if err != nil {
			fail("create temp dir: " + err.Error())
			return
		}
		defer os.RemoveAll(tmpDir)

		vmdkPath := filepath.Join(tmpDir, "disk.vmdk")
		vmInfo, err := vmware.ExportPrimaryVMDK(ctx, vmwCfg, req.VMMoRef, vmdkPath, func(pct int, msg string) {
			s.tasks.UpdateProgress(ctx, tID, pct, msg)
		})
		if err != nil {
			fail(err.Error())
			return
		}

		s.tasks.UpdateProgress(ctx, tID, 45, "Converting VMware VMDK to raw disk image via qemu-img...")
		rawPath, err := migrate.ConvertDiskToRaw(ctx, vmdkPath, filepath.Join(tmpDir, "rootfs.img"))
		if err != nil {
			fail(err.Error())
			return
		}
		_ = os.Remove(vmdkPath)

		metaTarPath := filepath.Join(tmpDir, "metadata.tar.gz")
		if err := migrate.WriteIncusVMMetadataTar(metaTarPath, "Migrated from VMware: "+vmInfo.Name, "x86_64"); err != nil {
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

		alias := fmt.Sprintf("vmware-%s-%d", req.TargetName, time.Now().Unix())
		s.tasks.UpdateProgress(ctx, tID, 65, "Uploading converted VM image to Incus host...")
		op, err := hc.ImportVMImage(ctx, req.TargetProj, metaFile, rawFile, alias)
		if err != nil {
			fail("upload VM image: " + err.Error())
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

		s.tasks.UpdateProgress(ctx, tID, 85, fmt.Sprintf("Provisioning Incus VM %s (%d vCPU, %d MiB RAM)...", req.TargetName, vmInfo.NumCPU, vmInfo.MemoryMB))
		cpuStr := fmt.Sprintf("%d", vmInfo.NumCPU)
		if vmInfo.NumCPU <= 0 {
			cpuStr = "2"
		}
		memStr := fmt.Sprintf("%dMiB", vmInfo.MemoryMB)
		if vmInfo.MemoryMB <= 0 {
			memStr = "2GiB"
		}
		secBoot := req.SecureBoot
		spec := incus.InstanceCreateSpec{
			Project:          req.TargetProj,
			Name:             req.TargetName,
			Description:      fmt.Sprintf("Migrated from VMware ESXi/vCenter (%s)", vmInfo.GuestOS),
			Type:             "virtual-machine",
			SourceType:       "local",
			ImageFingerprint: fingerprint,
			Profiles:         []string{"default"},
			Pool:             req.TargetPool,
			RootDiskBus:      req.DiskBus,
			Network:          req.TargetNet,
			CPULimit:         cpuStr,
			MemoryLimit:      memStr,
			SecureBoot:       &secBoot,
			StartNow:         req.StartNow,
		}
		cOp, err := hc.CreateInstance(ctx, spec)
		if err != nil {
			fail("create Incus VM: " + err.Error())
			return
		}
		if cOp != nil && cOp.ID != "" {
			if _, wErr := hc.WaitOperation(ctx, cOp.ID); wErr != nil {
				fail("wait VM creation: " + wErr.Error())
				return
			}
		}
		s.collector.PollHost(ctx, req.TargetHostID)
		s.tasks.UpdateProgress(ctx, tID, 100, fmt.Sprintf("VMware VM %s migrated to Incus VM %s!", vmInfo.Name, req.TargetName))
		s.tasks.Complete(ctx, tID, "", "succeeded", "")
	}(task.ID)

	s.authSvc.RecordAudit(r.Context(), actor, "vmware.migrate", "instance", req.TargetHostID+"/"+req.TargetProj+"/"+req.TargetName, "success", map[string]any{"vm_moref": req.VMMoRef})
	writeJSON(w, http.StatusAccepted, map[string]any{"task": task})
}
