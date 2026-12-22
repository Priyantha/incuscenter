# Incus 7.8 Day-1 Support Matrix

IncusCenter tracks and integrates the new API extensions, features, and operational improvements introduced in **Incus 7.8** (December 2026).

## Full 15-Feature Breakdown

| # | Incus 7.8 Feature | Status in IncusCenter | Implementation / Notes |
|---|---|---|---|
| 1 | **Managed `routed` networks** (`network_type_routed`) | ✅ Built | `POST /api/v1/hosts/{id}/networks/routed` (`ipv4.subnets`, `ipv6.subnets`, `parent`, `vlan`, `vrf`) |
| 2 | **AMD SEV-SNP** (`amd_sev_snp`) | ✅ Built | `InstanceCreateSpec` (`security_sev`, `security_sev_es`, `security_sev_snp`) -> `security.sev.policy.snp=true` |
| 3 | **Access control for sensitive config keys** (`authorization_view_sensitive`) | ✅ Built | Redacts `cloud-init.*`, `environment.*`, `systemd.credential.*`, `systemd.credential-binary.*`, `user.*` for read-only viewers |
| 4 | **Importing a backup as a copy** (`backup_import_copy`) | ✅ Built | Sends `X-Incus-copy: true` automatically on test-restore and optionally via `?copy=true` on backup import |
| 5 | **Migration & network peering in restricted projects** | ✅ Built | `PATCH /api/v1/hosts/{id}/projects/{name}/restrictions-78` (`PATCH /1.0/projects/{name}` preserving existing limits/description) |
| 6 | **Copying files between instances & volumes** | ✅ Built | `POST /api/v1/hosts/{id}/instances/{name}/files/copy` & `POST /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/files/copy` (same-host, cross-host & cross-project, fail-closed `413` > 16 MiB) |
| 7 | **File information (instances & volumes)** | ✅ Built | `GET /api/v1/hosts/{id}/instances/{name}/files/info` & `GET /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/files/info` via `HEAD` |
| 8 | **Storage volume snapshot state** (`storage_volume_snapshot_state`) | ✅ Built | `GET /api/v1/hosts/{id}/storage-pools/{pool}/volumes/{type}/{volume}/snapshots/{snap}/state` |
| 9 | **Loki tenant ID** (`logging_loki_tenant`) | ✅ Built | `POST /api/v1/hosts/{id}/logging/loki` (`logging.<name>.target.tenant`) |
| 10 | **ML-DSA certificates** | ✅ Enabled in CI (`Go 1.27`) | `.gitlab-ci.yml` builds all release binaries with `golang:1.27-alpine`; `HTTPConnector` loads PKCS#8 `"PRIVATE KEY"` ML-DSA client certs natively via `tls.X509KeyPair` |
| 11 | **Snapshots of running VMs without a pause** | ✅ Native in Incus 7.8 | Automatically active for all IncusCenter VM snapshots on Incus 7.8 hosts |
| 12 | **Discarding dirty bitmaps** (`instances_debug_repair_discard_bitmaps`) | ✅ Built | `POST /api/v1/hosts/{id}/instances/{name}/repair` (`discard-bitmaps`, `rebuild-config-volume`, `rebuild-nvram`) |
| 13 | **IncusOS metrics (`incusos_*`)** | ✅ Built | Parsed from `/1.0/metrics` into `HostSnapshot.IncusOSMetrics` |
| 14 | **Image alias descriptions on upload** (`image_import_alias_description`) | ✅ Built | `POST /api/v1/hosts/{id}/images/upload?alias=...&alias_description=...` sends URL-encoded `X-Incus-aliases` header |
| 15 | **Line-based progress reporting (`INCUS_PROGRESS=line`)** | ℹ️ CLI-only | Client CLI environment variable; IncusCenter uses native async operation WebSockets |

## Additional Incus 7.8 Improvements Covered
- **`/internal/debug/locks` diagnostics:** Exposed for admins via `GET /api/v1/hosts/{id}/debug/locks`.
- **Cluster schema upgrade guardrail:** `evaluateLifecyclePreflight` blocks rolling upgrades whenever any cluster member is offline (including 2-node clusters).
- **Host capability discovery:** `GET /api/v1/hosts/{id}/capabilities/7.8` reports all 10 Incus 7.8 API extensions live per host.
- **Native Incus 7.8 daemon improvements (automatically active):** Streaming optimized `btrfs`/`zfs` backups, power-state preservation on host shutdown, batched DB queries, live migration of VMs with dependent local custom volumes, OVN uplink baseline ACLs, QCOW2 stopped volume growth, OCI image reuse + `tini`, `pzstd`/`squashfs` capabilities, and improved PCI/SR-IOV IOMMU checks.
