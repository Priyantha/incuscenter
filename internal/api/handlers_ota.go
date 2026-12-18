package api

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"incuscenter/internal/auth"
)

// --- Feature 6: 1-Click Self-Update (OTA) with SHA-256 Verification & Rollback ---

const otaGitHubRepo = "Priyantha/incuscenter"

var otaSemverRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

func expectedOTAAssetName(goos, goarch string) string {
	name := fmt.Sprintf("incuscenter-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// ParseSHA256Sums parses a standard sha256sum file ("<hex>  <filename>") into a filename -> hex map.
func ParseSHA256Sums(content string) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			sum := strings.ToLower(fields[0])
			fname := strings.TrimPrefix(fields[1], "*")
			fname = filepath.Base(fname)
			out[fname] = sum
		}
	}
	return out
}

func (s *Server) handleOTAStatus(w http.ResponseWriter, r *http.Request) {
	exePath, _ := os.Executable()
	resolved, err := filepath.EvalSymlinks(exePath)
	if err == nil {
		exePath = resolved
	}
	bakPath := exePath + ".bak"
	_, bakErr := os.Stat(bakPath)
	canRollback := bakErr == nil

	writable := false
	if exePath != "" {
		dir := filepath.Dir(exePath)
		testFile := filepath.Join(dir, fmt.Sprintf(".incuscenter-ota-probe-%d", time.Now().UnixNano()))
		if f, err := os.OpenFile(testFile, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600); err == nil {
			_ = f.Close()
			_ = os.Remove(testFile)
			writable = true
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"current_version": BuildVersion,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"asset_name":      expectedOTAAssetName(runtime.GOOS, runtime.GOARCH),
		"executable_path": exePath,
		"writable":        writable,
		"can_rollback":    canRollback,
		"rollback_path":        bakPath,
		"installer_cmd":        "curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh",
		"checksum_trust_model": "SHA-256 verified against SHA256SUMS published in the same GitHub release (no separate signing key)",
	})
}

func (s *Server) handleOTAApply(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	var req struct {
		Version string `json:"version"` // optional semver tag e.g. "v0.5.0-rc.1"; empty = latest
		DryRun  bool   `json:"dry_run"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	client := &http.Client{Timeout: 60 * time.Second}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", otaGitHubRepo)
	if v := strings.TrimSpace(req.Version); v != "" {
		if !otaSemverRe.MatchString(v) {
			writeError(w, http.StatusBadRequest, "invalid version tag: must match vMAJOR.MINOR.PATCH (optional prerelease suffix)")
			return
		}
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", otaGitHubRepo, url.PathEscape(v))
	}
	ghReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, apiURL, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ghReq.Header.Set("User-Agent", "IncusCenter-OTA/"+BuildVersion)
	ghReq.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(ghReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, "fetch GitHub release metadata: "+err.Error())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("GitHub releases API returned HTTP %d", resp.StatusCode))
		return
	}

	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		writeError(w, http.StatusBadGateway, "decode release JSON: "+err.Error())
		return
	}

	assetName := expectedOTAAssetName(runtime.GOOS, runtime.GOARCH)
	var binURL, sumsURL string
	for _, a := range rel.Assets {
		if a.Name == assetName {
			binURL = a.BrowserDownloadURL
		}
		if a.Name == "SHA256SUMS" {
			sumsURL = a.BrowserDownloadURL
		}
	}
	if binURL == "" || sumsURL == "" {
		writeError(w, http.StatusNotFound, fmt.Sprintf("release %s does not include %s and SHA256SUMS", rel.TagName, assetName))
		return
	}

	// 1. Download SHA256SUMS
	sumsReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, sumsURL, nil)
	sumsReq.Header.Set("User-Agent", "IncusCenter-OTA/"+BuildVersion)
	sumsResp, err := client.Do(sumsReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, "download SHA256SUMS: "+err.Error())
		return
	}
	sumsBytes, _ := io.ReadAll(io.LimitReader(sumsResp.Body, 1<<20))
	_ = sumsResp.Body.Close()
	sums := ParseSHA256Sums(string(sumsBytes))
	expectedSum, ok := sums[assetName]
	if !ok || len(expectedSum) != 64 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("SHA256SUMS missing valid checksum for %s", assetName))
		return
	}

	if req.DryRun {
		s.authSvc.RecordAudit(r.Context(), actor, "system.ota.dry_run", "system", rel.TagName, "success", map[string]any{
			"asset":  assetName,
			"sha256": expectedSum,
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"dry_run":         true,
			"target_version":  rel.TagName,
			"asset_name":      assetName,
			"expected_sha256": expectedSum,
			"download_url":    binURL,
			"status":          "verified_manifest",
		})
		return
	}

	// 2. Download binary to temp file alongside executable and compute SHA-256
	exePath, err := os.Executable()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "resolve executable path: "+err.Error())
		return
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		exePath = resolved
	}
	dir := filepath.Dir(exePath)
	tmpPath := filepath.Join(dir, fmt.Sprintf(".incuscenter-ota-%d.tmp", time.Now().UnixNano()))

	binReq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, binURL, nil)
	binReq.Header.Set("User-Agent", "IncusCenter-OTA/"+BuildVersion)
	binResp, err := client.Do(binReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, "download release binary: "+err.Error())
		return
	}
	defer binResp.Body.Close()
	if binResp.StatusCode >= 400 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("download binary returned HTTP %d", binResp.StatusCode))
		return
	}

	tmpFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		writeError(w, http.StatusForbidden, "cannot write update binary to "+dir+": "+err.Error())
		return
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), binResp.Body)
	_ = tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		writeError(w, http.StatusBadGateway, "write update binary: "+copyErr.Error())
		return
	}
	actualSum := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(actualSum, expectedSum) {
		_ = os.Remove(tmpPath)
		writeError(w, http.StatusBadGateway, fmt.Sprintf("SHA-256 mismatch! expected %s, got %s — update aborted", expectedSum, actualSum))
		return
	}

	// 3. Atomic swap with .bak backup for instant rollback
	bakPath := exePath + ".bak"
	_ = os.Remove(bakPath)
	if err := os.Rename(exePath, bakPath); err != nil {
		_ = os.Remove(tmpPath)
		writeError(w, http.StatusInternalServerError, "backup current binary: "+err.Error())
		return
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		// Restore backup immediately on failure
		_ = os.Rename(bakPath, exePath)
		_ = os.Remove(tmpPath)
		writeError(w, http.StatusInternalServerError, "activate new binary (rolled back): "+err.Error())
		return
	}

	s.authSvc.RecordAudit(r.Context(), actor, "system.ota.apply", "system", rel.TagName, "success", map[string]any{
		"asset":      assetName,
		"sha256":     actualSum,
		"size_bytes": written,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "installed",
		"target_version":   rel.TagName,
		"sha256_verified":  true,
		"sha256":           actualSum,
		"size_bytes":       written,
		"rollback_backup":  bakPath,
		"restart_required": true,
		"message":          fmt.Sprintf("Verified & installed IncusCenter %s. Restart the incuscenter systemd service to activate.", rel.TagName),
	})
}

func (s *Server) handleOTARollback(w http.ResponseWriter, r *http.Request) {
	actor := auth.UserFromContext(r.Context())
	exePath, err := os.Executable()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		exePath = resolved
	}
	bakPath := exePath + ".bak"
	if _, err := os.Stat(bakPath); err != nil {
		writeError(w, http.StatusNotFound, "no rollback backup binary (.bak) found")
		return
	}
	failedPath := exePath + ".failed"
	_ = os.Remove(failedPath)
	if err := os.Rename(exePath, failedPath); err != nil {
		writeError(w, http.StatusInternalServerError, "move current binary: "+err.Error())
		return
	}
	if err := os.Rename(bakPath, exePath); err != nil {
		_ = os.Rename(failedPath, exePath)
		writeError(w, http.StatusInternalServerError, "restore backup binary: "+err.Error())
		return
	}
	_ = os.Remove(failedPath)
	s.authSvc.RecordAudit(r.Context(), actor, "system.ota.rollback", "system", exePath, "success", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "rolled_back",
		"restart_required": true,
		"message":          "Previous binary restored from .bak. Restart the incuscenter service to complete rollback.",
	})
}
