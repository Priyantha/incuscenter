package oci

import "testing"

func TestNormalizeReferenceAndArch(t *testing.T) {
	host, repo := NormalizeReference("docker.io", "nginx")
	if host != "registry-1.docker.io" || repo != "library/nginx" {
		t.Fatalf("unexpected normalization: host=%q repo=%q", host, repo)
	}
	host2, repo2 := NormalizeReference("ghcr.io", "linuxcontainers/incus")
	if host2 != "ghcr.io" || repo2 != "linuxcontainers/incus" {
		t.Fatalf("unexpected ghcr normalization: host=%q repo=%q", host2, repo2)
	}
	if NormalizeArch("x86_64") != "amd64" {
		t.Fatalf("expected x86_64 -> amd64")
	}
	if NormalizeArch("aarch64") != "arm64" {
		t.Fatalf("expected aarch64 -> arm64")
	}
}
