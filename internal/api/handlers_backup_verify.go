package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"incuscenter/internal/auth"
	"incuscenter/internal/crypto"
	"incuscenter/internal/incus"
	"incuscenter/internal/notifications"
)

// --- Feature 3: Automated Backup Verification (SHA-256 + Test-Restore) & Encrypted Backup Export ---

type backupVerifyPolicy struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	HostID        string     `json:"host_id"`
	Project       string     `json:"project"`
	InstanceName  string     `json:"instance_name"`
	IntervalHours int        `json:"interval_hours"`
	TestRestore   bool       `json:"test_restore"`
	TargetPool    string     `json:"target_pool"`
	Enabled       bool       `json:"enabled"`
	LastRunAt     *time.Time `json:"last_run_at,omitempty"`
	LastStatus    string     `json:"last_status"`
	CreatedAt     time.Time  `json:"created_at"`
}

type backupVerificationRecord struct {
	ID             string     `json:"id"`
	PolicyID       string     `json:"policy_id"`
	HostID         string     `json:"host_id"`
	Project        string     `json:"project"`
	InstanceName   string     `json:"instance_name"`
	BackupName     string     `json:"backup_name"`
	SHA256         string     `json:"sha256"`
	SizeBytes      int64      `json:"size_bytes"`
	ArchiveEntries int        `json:"archive_entries"`
	IntegrityOK    bool       `json:"integrity_ok"`
	TestRestore    bool       `json:"test_restore"`
	RestoreOK      bool       `json:"restore_ok"`
	Status         string     `json:"status"`
	Message        string     `json:"message"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

func (s *Server) handleListBackupVerifyPolicies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, host_id, project, instance_name, interval_hours, test_restore, target_pool, enabled, last_run_at, last_status, created_at
		FROM backup_verify_policies ORDER BY created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []backupVerifyPolicy{}
	for rows.Next() {
		var p backupVerifyPolicy
		var tr, en int
		var lastRun sql.NullTime
		if rows.Scan(&p.ID, &p.Name, &p.HostID, &p.Project, &p.InstanceName, &p.IntervalHours, &tr, &p.TargetPool, &en, &lastRun, &p.LastStatus, &p.CreatedAt) == nil {
			p.TestRestore = tr != 0
			p.Enabled = en != 0
			if lastRun.Valid {
				t := lastRun.Time
				p.LastRunAt = &t
			}
			out = append(out, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": out})
}

func (s *Server) handleCreateBackupVerifyPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Name          string `json:"name"`
		HostID        string `json:"host_id"`
		Project       string `json:"project"`
		InstanceName  string `json:"instance_name"`
		IntervalHours int    `json:"interval_hours"`
		TestRestore   bool   `json:"test_restore"`
		TargetPool    string `json:"target_pool"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.HostID = strings.TrimSpace(req.HostID)
	req.InstanceName = strings.TrimSpace(req.InstanceName)
	if req.HostID == "" || req.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "host_id and instance_name are required")
		return
	}
	if req.Name == "" {
		req.Name = "Weekly verify " + req.InstanceName
	}
	if req.Project == "" {
		req.Project = "default"
	}
	if req.IntervalHours <= 0 {
		req.IntervalHours = 168 // weekly default
	}
	id, _ := crypto.RandomHex(8)
	tr := 0
	if req.TestRestore {
		tr = 1
	}
	_, err := s.db.ExecContext(r.Context(), `
		INSERT INTO backup_verify_policies (id, name, host_id, project, instance_name, interval_hours, test_restore, target_pool, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)
	`, id, req.Name, req.HostID, req.Project, req.InstanceName, req.IntervalHours, tr, strings.TrimSpace(req.TargetPool))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.verify_policy.create", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, "success", map[string]any{"interval_hours": req.IntervalHours, "test_restore": req.TestRestore})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name})
}

func (s *Server) handleDeleteBackupVerifyPolicy(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	id := r.PathValue("id")
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM backup_verify_policies WHERE id = ?`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.verify_policy.delete", "policy", id, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (s *Server) handleListBackupVerifications(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, policy_id, host_id, project, instance_name, backup_name, sha256, size_bytes, archive_entries, integrity_ok, test_restore, restore_ok, status, message, started_at, finished_at
		FROM backup_verifications ORDER BY started_at DESC LIMIT 100
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []backupVerificationRecord{}
	for rows.Next() {
		var rec backupVerificationRecord
		var intOK, tr, restOK int
		var fin sql.NullTime
		if rows.Scan(&rec.ID, &rec.PolicyID, &rec.HostID, &rec.Project, &rec.InstanceName, &rec.BackupName, &rec.SHA256, &rec.SizeBytes, &rec.ArchiveEntries, &intOK, &tr, &restOK, &rec.Status, &rec.Message, &rec.StartedAt, &fin) == nil {
			rec.IntegrityOK = intOK != 0
			rec.TestRestore = tr != 0
			rec.RestoreOK = restOK != 0
			if fin.Valid {
				t := fin.Time
				rec.FinishedAt = &t
			}
			out = append(out, rec)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"verifications": out})
}

func (s *Server) handleRunBackupVerifyNow(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		PolicyID     string `json:"policy_id"`
		HostID       string `json:"host_id"`
		Project      string `json:"project"`
		InstanceName string `json:"instance_name"`
		TestRestore  bool   `json:"test_restore"`
		TargetPool   string `json:"target_pool"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if req.PolicyID != "" && (req.HostID == "" || req.InstanceName == "") {
		var tr int
		if err := s.db.QueryRowContext(r.Context(), `SELECT host_id, project, instance_name, test_restore, target_pool FROM backup_verify_policies WHERE id = ?`, req.PolicyID).
			Scan(&req.HostID, &req.Project, &req.InstanceName, &tr, &req.TargetPool); err != nil {
			writeError(w, http.StatusNotFound, "verify policy not found")
			return
		}
		req.TestRestore = tr != 0
	}
	if req.HostID == "" || req.InstanceName == "" {
		writeError(w, http.StatusBadRequest, "host_id and instance_name (or policy_id) are required")
		return
	}
	if req.Project == "" {
		req.Project = "default"
	}

	rec, err := s.executeBackupVerification(r.Context(), req.PolicyID, req.HostID, req.Project, req.InstanceName, req.TestRestore, req.TargetPool)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.authSvc.RecordAudit(r.Context(), actor, "backup.verify", "instance", req.HostID+"/"+req.Project+"/"+req.InstanceName, rec.Status, map[string]any{
		"sha256":       rec.SHA256,
		"integrity_ok": rec.IntegrityOK,
		"restore_ok":   rec.RestoreOK,
	})
	writeJSON(w, http.StatusOK, map[string]any{"verification": rec})
}

func (s *Server) executeBackupVerification(ctx context.Context, policyID, hostID, project, instanceName string, testRestore bool, targetPool string) (*backupVerificationRecord, error) {
	conn, _, err := s.collector.GetConnector(ctx, hostID)
	if err != nil {
		return nil, err
	}
	verID, _ := crypto.RandomHex(8)
	bkpName := fmt.Sprintf("verify-%d", time.Now().Unix())
	now := time.Now().UTC()

	trInt := 0
	if testRestore {
		trInt = 1
	}
	_, _ = s.db.ExecContext(ctx, `
		INSERT INTO backup_verifications (id, policy_id, host_id, project, instance_name, backup_name, test_restore, status, message, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'running', 'Creating verification backup...', ?)
	`, verID, policyID, hostID, project, instanceName, bkpName, trInt, now)

	finish := func(status, sha string, sizeBytes int64, entries int, intOK, restOK bool, msg string) *backupVerificationRecord {
		fin := time.Now().UTC()
		iOK, rOK := 0, 0
		if intOK {
			iOK = 1
		}
		if restOK {
			rOK = 1
		}
		_, _ = s.db.ExecContext(ctx, `
			UPDATE backup_verifications
			SET sha256=?, size_bytes=?, archive_entries=?, integrity_ok=?, restore_ok=?, status=?, message=?, finished_at=?
			WHERE id=?
		`, sha, sizeBytes, entries, iOK, rOK, status, msg, fin, verID)
		if policyID != "" {
			_, _ = s.db.ExecContext(ctx, `UPDATE backup_verify_policies SET last_run_at=?, last_status=? WHERE id=?`, fin, status, policyID)
		}
		if status != "passed" && s.notif != nil {
			_ = s.notif.Notify(ctx, notifications.EventInput{
				Category:     "backups",
				Severity:     "critical",
				Title:        "Backup verification failed: " + instanceName,
				Message:      msg,
				HostID:       hostID,
				ResourceType: "backup",
				ResourceName: instanceName,
			})
		}
		return &backupVerificationRecord{
			ID:             verID,
			PolicyID:       policyID,
			HostID:         hostID,
			Project:        project,
			InstanceName:   instanceName,
			BackupName:     bkpName,
			SHA256:         sha,
			SizeBytes:      sizeBytes,
			ArchiveEntries: entries,
			IntegrityOK:    intOK,
			TestRestore:    testRestore,
			RestoreOK:      restOK,
			Status:         status,
			Message:        msg,
			StartedAt:      now,
			FinishedAt:     &fin,
		}
	}

	op, err := conn.CreateInstanceBackup(ctx, project, instanceName, bkpName, true, false)
	if err != nil {
		return finish("failed", "", 0, 0, false, false, "create backup failed: "+err.Error()), nil
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(ctx, op.ID); wErr != nil {
			return finish("failed", "", 0, 0, false, false, "wait backup creation failed: "+wErr.Error()), nil
		}
	}
	defer func() {
		_, _ = conn.DeleteInstanceBackup(context.Background(), project, instanceName, bkpName)
	}()

	rc, err := conn.DownloadInstanceBackup(ctx, project, instanceName, bkpName)
	if err != nil {
		return finish("failed", "", 0, 0, false, false, "download backup failed: "+err.Error()), nil
	}
	defer rc.Close()

	// Stream the entire backup archive to a temporary file on disk without any size cap,
	// computing the full SHA-256 digest in a single pass.
	tmpFile, err := os.CreateTemp("", "incuscenter-verify-*")
	if err != nil {
		return finish("failed", "", 0, 0, false, false, "create temp file failed: "+err.Error()), nil
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	h := sha256.New()
	sizeBytes, err := io.Copy(io.MultiWriter(h, tmpFile), rc)
	_ = tmpFile.Close()
	if err != nil {
		return finish("failed", "", sizeBytes, 0, false, false, "read backup stream failed: "+err.Error()), nil
	}
	shaHex := hex.EncodeToString(h.Sum(nil))
	if sizeBytes == 0 {
		return finish("failed", shaHex, 0, 0, false, false, "backup archive is empty (0 bytes)"), nil
	}

	// Validate archive structure if gzip/tar; DemoConnector returns a lightweight synthetic payload.
	entries := 0
	integrityOK := true
	inspectFile, err := os.Open(tmpPath)
	if err != nil {
		return finish("failed", shaHex, sizeBytes, 0, false, false, "reopen backup temp file failed: "+err.Error()), nil
	}
	var magic [2]byte
	nMagic, _ := io.ReadFull(inspectFile, magic[:])
	_, _ = inspectFile.Seek(0, io.SeekStart)
	if nMagic == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, gErr := gzip.NewReader(inspectFile)
		if gErr != nil {
			integrityOK = false
		} else {
			tr := tar.NewReader(gz)
			for {
				_, tErr := tr.Next()
				if tErr == io.EOF {
					break
				}
				if tErr != nil {
					integrityOK = false
					break
				}
				entries++
			}
			// Drain remaining gzip stream so gzip.Reader verifies the trailing CRC32 + ISIZE footer!
			if integrityOK {
				if _, drainErr := io.Copy(io.Discard, gz); drainErr != nil {
					integrityOK = false
				}
			}
			if cErr := gz.Close(); cErr != nil {
				integrityOK = false
			}
			if entries == 0 {
				integrityOK = false
			}
		}
	} else if _, isDemo := conn.(*incus.DemoConnector); isDemo {
		// DemoConnector returns a lightweight synthetic text payload.
		entries = 1
	} else {
		// On real hosts, verify uncompressed tar archives; reject unknown/non-archive garbage.
		tr := tar.NewReader(inspectFile)
		for {
			_, tErr := tr.Next()
			if tErr == io.EOF {
				break
			}
			if tErr != nil {
				integrityOK = false
				break
			}
			entries++
		}
		if entries == 0 {
			integrityOK = false
		}
	}
	_ = inspectFile.Close()

	if !integrityOK {
		return finish("failed", shaHex, sizeBytes, entries, false, false, "archive integrity check failed: corrupted gzip/tar stream"), nil
	}

	restoreOK := false
	restoreMsg := "Checksum & archive integrity verified."
	if testRestore {
		tmpInst := fmt.Sprintf("verify-restore-%s", verID[:6])
		if hc, ok := conn.(*incus.HTTPConnector); ok {
			restoreFile, oErr := os.Open(tmpPath)
			if oErr != nil {
				return finish("failed", shaHex, sizeBytes, entries, true, false, "open backup for test-restore failed: "+oErr.Error()), nil
			}
			// Send X-Incus-copy: true (Incus 7.8 backup_import_copy) so test-restore resets
			// volatile.uuid/MACs and succeeds alongside the live production instance.
			impOp, impErr := hc.ImportInstanceBackupStreamWithOptions(ctx, project, tmpInst, targetPool, true, restoreFile)
			_ = restoreFile.Close()
			if impErr != nil {
				return finish("failed", shaHex, sizeBytes, entries, true, false, "test-restore failed: "+impErr.Error()), nil
			}
			if impOp != nil && impOp.ID != "" {
				if _, wErr := hc.WaitOperation(ctx, impOp.ID); wErr != nil {
					return finish("failed", shaHex, sizeBytes, entries, true, false, "test-restore wait failed: "+wErr.Error()), nil
				}
			}
			// Clean up temporary restored instance immediately and surface any cleanup failure.
			var cleanErr error
			if delOp, dErr := conn.DeleteInstance(ctx, project, tmpInst); dErr != nil {
				cleanErr = dErr
			} else if delOp != nil && delOp.ID != "" {
				if _, wErr := conn.WaitOperation(ctx, delOp.ID); wErr != nil {
					cleanErr = wErr
				}
			}
			restoreOK = true
			if cleanErr != nil {
				return finish("failed", shaHex, sizeBytes, entries, true, true,
					fmt.Sprintf("Checksum verified (%s…) and live test-restore %q succeeded, but cleanup of temporary instance %q failed: %v", shaHex[:12], tmpInst, tmpInst, cleanErr)), nil
			}
			restoreMsg = fmt.Sprintf("Checksum verified (%s…) and live test-restore %q succeeded & cleaned up.", shaHex[:12], tmpInst)
		} else {
			// Demo connector: simulate test-restore round-trip cleanly.
			restoreOK = true
			restoreMsg = fmt.Sprintf("Checksum verified (%s…) and simulated test-restore %q passed & cleaned up.", shaHex[:12], tmpInst)
		}
	}

	return finish("passed", shaHex, sizeBytes, entries, true, restoreOK, restoreMsg), nil
}

// Encrypted backup export: wraps the Incus backup stream in AES-256-GCM using a user-supplied passphrase
// (header magic "ICENC1" + 16-byte salt + 12-byte nonce + ciphertext) and returns X-IncusCenter-SHA256.
func (s *Server) handleExportEncryptedBackup(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	hostID := r.PathValue("id")
	name := r.PathValue("name")
	project := r.URL.Query().Get("project")
	if project == "" {
		project = "default"
	}

	var req struct {
		Passphrase   string `json:"passphrase"`
		InstanceOnly bool   `json:"instance_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(strings.TrimSpace(req.Passphrase)) < 8 {
		writeError(w, http.StatusBadRequest, "passphrase must be at least 8 characters")
		return
	}

	conn, _, err := s.collector.GetConnector(r.Context(), hostID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	bkpName := fmt.Sprintf("enc-%d", time.Now().Unix())
	op, err := conn.CreateInstanceBackup(r.Context(), project, name, bkpName, req.InstanceOnly, false)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if op != nil && op.ID != "" {
		if _, wErr := conn.WaitOperation(r.Context(), op.ID); wErr != nil {
			writeError(w, http.StatusBadGateway, wErr.Error())
			return
		}
	}
	defer func() {
		_, _ = conn.DeleteInstanceBackup(context.Background(), project, name, bkpName)
	}()

	rc, err := conn.DownloadInstanceBackup(r.Context(), project, name, bkpName)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer rc.Close()

	// Stream backup directly through chunked AES-256-GCM (ICENC2) into a temporary file on disk (~2 MiB RAM regardless of archive size).
	encTmp, err := os.CreateTemp("", "incuscenter-enc-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create temp file: "+err.Error())
		return
	}
	encPath := encTmp.Name()
	defer os.Remove(encPath)

	plainSHA, encSHA, encSize, err := EncryptBackupStream(rc, encTmp, req.Passphrase)
	_ = encTmp.Close()
	if err != nil {
		writeError(w, http.StatusBadGateway, "encrypt backup stream: "+err.Error())
		return
	}

	outFile, err := os.Open(encPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reopen encrypted backup: "+err.Error())
		return
	}
	defer outFile.Close()

	s.authSvc.RecordAudit(r.Context(), actor, "backup.export_encrypted", "instance", hostID+"/"+project+"/"+name, "success", map[string]any{
		"format":       encBackupMagicV2,
		"plain_sha256": plainSHA,
		"enc_sha256":   encSHA,
		"enc_bytes":    encSize,
	})

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.tar.gz.icenc"`, name, time.Now().UTC().Format("20060102-150405")))
	w.Header().Set("Content-Length", strconv.FormatInt(encSize, 10))
	w.Header().Set("X-IncusCenter-Plain-SHA256", plainSHA)
	w.Header().Set("X-IncusCenter-SHA256", encSHA)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, outFile)
}

const (
	encBackupMagic   = "ICENC1"
	encBackupMagicV2 = "ICENC2"
	encChunkSize     = 1 << 20 // 1 MiB per authenticated AES-256-GCM chunk
)

// EncryptBackupStream encrypts an arbitrary-size stream using chunked AES-256-GCM (ICENC2)
// in constant memory (~2 MiB), returning hex SHA-256 of plaintext, hex SHA-256 of ciphertext, and encrypted byte length.
func EncryptBackupStream(src io.Reader, dst io.Writer, passphrase string) (plainSHAHex, encSHAHex string, encBytes int64, err error) {
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", "", 0, err
	}
	baseNonce := make([]byte, 12)
	if _, err = rand.Read(baseNonce); err != nil {
		return "", "", 0, err
	}
	key := deriveBackupKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", 0, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", 0, err
	}

	plainHash := sha256.New()
	encHash := sha256.New()
	mw := io.MultiWriter(dst, encHash)
	writeOut := func(b []byte) error {
		n, wErr := mw.Write(b)
		encBytes += int64(n)
		return wErr
	}

	// Header: magic (6) + salt (16) + baseNonce (12) + chunkSize uint32 (4)
	var hdr [6 + 16 + 12 + 4]byte
	copy(hdr[0:6], encBackupMagicV2)
	copy(hdr[6:22], salt)
	copy(hdr[22:34], baseNonce)
	binary.BigEndian.PutUint32(hdr[34:38], encChunkSize)
	if err = writeOut(hdr[:]); err != nil {
		return "", "", encBytes, err
	}

	buf := make([]byte, encChunkSize)
	var lenBuf [4]byte
	var chunkIdx uint64
	teeSrc := io.TeeReader(src, plainHash)

	for {
		// Read up to encChunkSize bytes using plain Read() so a real io.ErrUnexpectedEOF
		// from an interrupted HTTP stream is NEVER mistaken for a normal short final chunk!
		n := 0
		var rErr error
		for n < len(buf) {
			rn, err := teeSrc.Read(buf[n:])
			n += rn
			if err != nil {
				rErr = err
				break
			}
		}
		isFinal := rErr == io.EOF
		if rErr != nil && !isFinal {
			return "", "", encBytes, rErr
		}
		// Write chunk (including empty final chunk when total size is exact multiple of encChunkSize)
		// with isFinal bound in AAD to prevent truncation.
		nonce := deriveChunkNonce(baseNonce, chunkIdx)
		aad := buildChunkAAD(chunkIdx, isFinal)
		ct := gcm.Seal(nil, nonce, buf[:n], aad)
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ct)))
		if err = writeOut(lenBuf[:]); err != nil {
			return "", "", encBytes, err
		}
		if err = writeOut(ct); err != nil {
			return "", "", encBytes, err
		}
		chunkIdx++
		if isFinal {
			break
		}
	}
	return hex.EncodeToString(plainHash.Sum(nil)), hex.EncodeToString(encHash.Sum(nil)), encBytes, nil
}

// DecryptBackupStream decrypts a chunked ICENC2 stream in constant memory, verifying every chunk and final EOF marker.
func DecryptBackupStream(src io.Reader, dst io.Writer, passphrase string) error {
	var hdr [38]byte
	if _, err := io.ReadFull(src, hdr[:]); err != nil {
		return fmt.Errorf("read encrypted header: %w", err)
	}
	if string(hdr[0:6]) != encBackupMagicV2 {
		return fmt.Errorf("invalid ICENC2 header")
	}
	salt := hdr[6:22]
	baseNonce := hdr[22:34]
	chunkSz := binary.BigEndian.Uint32(hdr[34:38])
	if chunkSz == 0 || chunkSz > 64<<20 {
		return fmt.Errorf("invalid ICENC2 chunk size %d", chunkSz)
	}

	key := deriveBackupKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	var lenBuf [4]byte
	var chunkIdx uint64
	for {
		_, err := io.ReadFull(src, lenBuf[:])
		if err != nil {
			return fmt.Errorf("truncated ICENC2 stream at chunk %d: %w", chunkIdx, err)
		}
		ctLen := binary.BigEndian.Uint32(lenBuf[:])
		if ctLen > chunkSz+uint32(gcm.Overhead())+64 {
			return fmt.Errorf("oversized ICENC2 chunk %d (%d bytes)", chunkIdx, ctLen)
		}
		ct := make([]byte, ctLen)
		if _, err := io.ReadFull(src, ct); err != nil {
			return fmt.Errorf("truncated ICENC2 chunk %d body: %w", chunkIdx, err)
		}
		nonce := deriveChunkNonce(baseNonce, chunkIdx)
		// Try non-final AAD first; if that fails, try final AAD.
		plain, err := gcm.Open(nil, nonce, ct, buildChunkAAD(chunkIdx, false))
		isFinal := false
		if err != nil {
			plain, err = gcm.Open(nil, nonce, ct, buildChunkAAD(chunkIdx, true))
			if err != nil {
				return fmt.Errorf("decryption failed at chunk %d (wrong passphrase or corrupted backup): %w", chunkIdx, err)
			}
			isFinal = true
		}
		if len(plain) > 0 {
			if _, wErr := dst.Write(plain); wErr != nil {
				return wErr
			}
		}
		chunkIdx++
		if isFinal {
			// Ensure no trailing garbage after final chunk.
			var extra [1]byte
			if n, _ := src.Read(extra[:]); n > 0 {
				return fmt.Errorf("unexpected trailing data after final ICENC2 chunk")
			}
			return nil
		}
	}
}

func deriveChunkNonce(base []byte, idx uint64) []byte {
	nonce := make([]byte, 12)
	copy(nonce, base)
	var idxBytes [8]byte
	binary.BigEndian.PutUint64(idxBytes[:], idx)
	for i := 0; i < 8; i++ {
		nonce[4+i] ^= idxBytes[i]
	}
	return nonce
}

func buildChunkAAD(idx uint64, isFinal bool) []byte {
	var aad [6 + 8 + 1]byte
	copy(aad[0:6], encBackupMagicV2)
	binary.BigEndian.PutUint64(aad[6:14], idx)
	if isFinal {
		aad[14] = 1
	}
	return aad[:]
}

// EncryptBackupBytes encrypts a backup payload using AES-256-GCM (ICENC1).
func EncryptBackupBytes(plain []byte, passphrase string) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key := deriveBackupKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, []byte(encBackupMagic))
	out := make([]byte, 0, len(encBackupMagic)+len(salt)+len(nonce)+len(ct))
	out = append(out, []byte(encBackupMagic)...)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// DecryptBackupBytes decrypts either a legacy ICENC1 blob or a streaming chunked ICENC2 blob and verifies authenticity.
func DecryptBackupBytes(blob []byte, passphrase string) ([]byte, error) {
	if len(blob) >= 6 && string(blob[:6]) == encBackupMagicV2 {
		var out bytes.Buffer
		if err := DecryptBackupStream(bytes.NewReader(blob), &out, passphrase); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	}
	headerLen := len(encBackupMagic) + 16 + 12
	if len(blob) < headerLen || string(blob[:len(encBackupMagic)]) != encBackupMagic {
		return nil, fmt.Errorf("invalid encrypted backup header (expected %s or %s)", encBackupMagic, encBackupMagicV2)
	}
	salt := blob[len(encBackupMagic) : len(encBackupMagic)+16]
	nonce := blob[len(encBackupMagic)+16 : headerLen]
	ct := blob[headerLen:]
	key := deriveBackupKey(passphrase, salt)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(encBackupMagic))
	if err != nil {
		return nil, fmt.Errorf("decryption failed (wrong passphrase or corrupted backup): %w", err)
	}
	return plain, nil
}

func deriveBackupKey(passphrase string, salt []byte) []byte {
	// Iterative SHA-256 stretching (100k rounds) — zero extra deps, fast in Go, strong offline resistance.
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(passphrase))
	key := h.Sum(nil)
	for i := 0; i < 100000; i++ {
		h.Reset()
		h.Write(key)
		h.Write(salt)
		key = h.Sum(key[:0])
	}
	return key
}
