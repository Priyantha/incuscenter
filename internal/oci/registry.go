// Package oci provides a server-side OCI container registry proxy for Docker Hub and GHCR,
// including repository search, tag listing, platform validation (RG06), and digest pinning (RG05).
package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SearchResult represents a repository returned from Docker Hub search (RG01, RG04).
type SearchResult struct {
	Registry    string `json:"registry"`
	Repository  string `json:"repository"`
	Description string `json:"description"`
	IsOfficial  bool   `json:"is_official"`
	StarCount   int    `json:"star_count"`
	PullCount   int64  `json:"pull_count"`
}

// TagInfo represents an image tag in a registry.
type TagInfo struct {
	Name        string `json:"name"`
	LastUpdated string `json:"last_updated,omitempty"`
	FullSize    int64  `json:"full_size,omitempty"`
}

// DigestResolution contains the pinned SHA-256 manifest digest and matched platform (RG05, RG06).
type DigestResolution struct {
	Registry       string   `json:"registry"`
	Repository     string   `json:"repository"`
	Tag            string   `json:"tag"`
	ManifestDigest string   `json:"manifest_digest"`
	PlatformDigest string   `json:"platform_digest"`
	TargetOS       string   `json:"target_os"`
	TargetArch     string   `json:"target_arch"`
	Compatible     bool     `json:"compatible"`
	AvailableArchs []string `json:"available_archs"`
	MediaType      string   `json:"media_type"`
	Error          string   `json:"error,omitempty"`
}

// Client queries public OCI registries without exposing browser CORS or registry tokens.
type Client struct {
	http *http.Client
}

// NewClient creates an OCI registry proxy client.
func NewClient() *Client {
	return &Client{
		http: &http.Client{Timeout: 12 * time.Second},
	}
}

// SearchDockerHub searches Docker Hub repositories by keyword (RG01, RG04).
func (c *Client) SearchDockerHub(ctx context.Context, query string, limit int) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchResult{}, nil
	}
	if limit <= 0 || limit > 25 {
		limit = 15
	}
	u := fmt.Sprintf("https://hub.docker.com/v2/search/repositories/?query=%s&page_size=%d",
		url.QueryEscape(query), limit)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("docker hub search: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("docker hub search HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Results []struct {
			RepoName    string `json:"repo_name"`
			ShortDesc   string `json:"short_description"`
			IsOfficial  bool   `json:"is_official"`
			StarCount   int    `json:"star_count"`
			PullCount   int64  `json:"pull_count"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}

	out := make([]SearchResult, 0, len(payload.Results))
	for _, r := range payload.Results {
		out = append(out, SearchResult{
			Registry:    "docker.io",
			Repository:  r.RepoName,
			Description: r.ShortDesc,
			IsOfficial:  r.IsOfficial,
			StarCount:   r.StarCount,
			PullCount:   r.PullCount,
		})
	}
	return out, nil
}

// ListTags returns available tags for a Docker Hub or generic OCI repository (RG04).
func (c *Client) ListTags(ctx context.Context, registry, repo string, limit int) ([]TagInfo, error) {
	registry, normRepo := NormalizeReference(registry, repo)
	if limit <= 0 || limit > 50 {
		limit = 20
	}

	if registry == "docker.io" || registry == "registry-1.docker.io" {
		u := fmt.Sprintf("https://hub.docker.com/v2/repositories/%s/tags?page_size=%d&ordering=last_updated",
			normRepo, limit)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("docker hub tags: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("docker hub tags HTTP %d", resp.StatusCode)
		}
		var payload struct {
			Results []struct {
				Name        string `json:"name"`
				LastUpdated string `json:"last_updated"`
				FullSize    int64  `json:"full_size"`
			} `json:"results"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			return nil, err
		}
		out := make([]TagInfo, 0, len(payload.Results))
		for _, t := range payload.Results {
			out = append(out, TagInfo{Name: t.Name, LastUpdated: t.LastUpdated, FullSize: t.FullSize})
		}
		return out, nil
	}

	// Generic OCI v2 tags list (e.g. ghcr.io, quay.io).
	token, err := c.fetchBearerToken(ctx, registry, normRepo)
	if err != nil {
		return nil, err
	}
	u := fmt.Sprintf("https://%s/v2/%s/tags/list?n=%d", registry, normRepo, limit)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("registry tags HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	out := make([]TagInfo, 0, len(payload.Tags))
	for _, t := range payload.Tags {
		out = append(out, TagInfo{Name: t})
	}
	return out, nil
}

// ResolveManifestDigest resolves a tag to an immutable SHA-256 digest and verifies target host arch (RG05, RG06).
func (c *Client) ResolveManifestDigest(ctx context.Context, registry, repo, tag, targetArch string) (*DigestResolution, error) {
	if tag == "" {
		tag = "latest"
	}
	ociArch := NormalizeArch(targetArch)
	apiHost, normRepo := NormalizeReference(registry, repo)
	displayReg := registry
	if displayReg == "" {
		displayReg = "docker.io"
	}

	token, err := c.fetchBearerToken(ctx, apiHost, normRepo)
	if err != nil {
		return nil, err
	}

	u := fmt.Sprintf("https://%s/v2/%s/manifests/%s", apiHost, normRepo, url.PathEscape(tag))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", strings.Join([]string{
		"application/vnd.oci.image.index.v1+json",
		"application/vnd.docker.distribution.manifest.list.v2+json",
		"application/vnd.oci.image.manifest.v1+json",
		"application/vnd.docker.distribution.manifest.v2+json",
	}, ", "))

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("manifest HTTP %d for %s/%s:%s", resp.StatusCode, displayReg, normRepo, tag)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}

	topDigest := resp.Header.Get("Docker-Content-Digest")
	mediaType := resp.Header.Get("Content-Type")

	var index struct {
		MediaType string `json:"mediaType"`
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
				Variant      string `json:"variant"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	_ = json.Unmarshal(raw, &index)
	if index.MediaType != "" {
		mediaType = index.MediaType
	}

	res := &DigestResolution{
		Registry:       displayReg,
		Repository:     normRepo,
		Tag:            tag,
		ManifestDigest: topDigest,
		TargetOS:       "linux",
		TargetArch:     ociArch,
		MediaType:      mediaType,
		AvailableArchs: []string{},
	}

	if len(index.Manifests) > 0 {
		seen := make(map[string]bool)
		for _, m := range index.Manifests {
			if m.Platform.OS == "" || m.Platform.Architecture == "" || m.Platform.Architecture == "unknown" {
				continue
			}
			label := m.Platform.OS + "/" + m.Platform.Architecture
			if !seen[label] {
				seen[label] = true
				res.AvailableArchs = append(res.AvailableArchs, label)
			}
			if m.Platform.OS == "linux" && m.Platform.Architecture == ociArch && res.PlatformDigest == "" {
				res.PlatformDigest = m.Digest
				res.Compatible = true
			}
		}
		if !res.Compatible {
			res.Error = fmt.Sprintf("image does not support linux/%s (available: %s)", ociArch, strings.Join(res.AvailableArchs, ", "))
		}
		return res, nil
	}

	// Single-arch manifest fallback
	res.PlatformDigest = topDigest
	res.Compatible = true
	res.AvailableArchs = []string{"linux/" + ociArch}
	return res, nil
}

func (c *Client) fetchBearerToken(ctx context.Context, registryHost, repo string) (string, error) {
	var tokenURL string
	switch registryHost {
	case "registry-1.docker.io", "docker.io":
		tokenURL = fmt.Sprintf("https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull", url.QueryEscape(repo))
	case "ghcr.io":
		tokenURL = fmt.Sprintf("https://ghcr.io/token?service=ghcr.io&scope=repository:%s:pull", url.QueryEscape(repo))
	default:
		return "", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch registry token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("registry token HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.Token != "" {
		return payload.Token, nil
	}
	return payload.AccessToken, nil
}

// NormalizeReference converts a user-entered registry + repo into OCI API host and normalized path.
func NormalizeReference(registry, repo string) (string, string) {
	reg := strings.TrimSpace(strings.ToLower(registry))
	r := strings.Trim(strings.TrimSpace(repo), "/")
	if reg == "" || reg == "docker.io" || reg == "index.docker.io" || reg == "hub.docker.com" {
		reg = "registry-1.docker.io"
		if !strings.Contains(r, "/") {
			r = "library/" + r
		}
	}
	return reg, r
}

// NormalizeArch maps Incus architecture strings (x86_64, aarch64) to OCI platform arch names.
func NormalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "", "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(arch)
	}
}
