# IncusCenter Public Roadmap

IncusCenter is an open-source (Apache 2.0), self-hosted, single-binary management plane for **Incus 7.x**, **IncusOS**, and **LXD** clusters. This roadmap tracks what is already shipped, what is planned next, and our explicit scope boundaries.

## Shipped (`v0.5.0` – `v0.10.0`)

- **Multi-Host & Multi-Cluster Core:** Unified inventory for Incus 7.x, IncusOS, and LXD; inventory folders; global and per-host/per-project RBAC; OIDC/SSO; TOTP MFA; login & TOTP throttling; AES-256-GCM secrets vault; full audit trail.
- **Control-Plane HA & Storage:** Active/Standby Control-Plane HA on PostgreSQL 17, Redfish fencing, live compute migration, cross-member live storage migration, telemetry-driven Storage DRS with realized gain tracking, hierarchical Resource Pools, rolling cluster maintenance, and scheduled snapshots with fail-closed retention pruning.
- **Opt-In Autonomous Operations & Schedulers (`v0.10.0`):**
  - Opt-in execution for shared-storage HA restart (fencing-gated, server-side storage driver verification), shared-storage Maintenance live migration, and cooldown-gated Compute DRS (verified against online cluster members).
  - Leader-gated background schedulers with UTC maintenance windows and circuit breakers (`image_sync`, `ha_restart` scoped to strictly `Offline` members in project `default`, and `compute_drs` evaluation).
- **Virtual Hardware & CPU Topology (`v0.10.0`):** Instance-integrated **Edit Hardware** modal with live host GPU/PCI (including IOMMU groups)/USB dropdowns from `/1.0/resources`, SR-IOV/mdev/MIG GPU attachment, PCI ReBAR, vTPM 2.0, UEFI SecureBoot/CSM, CPU/NUMA topology, and one-click device detach.
- **Content Library & Incus 7.8 Day-1 Support (`v0.9.0` – `v0.10.0`):**
  - Multi-host golden image sync with `X-Incus-aliases` (alias + description) and live sync-drift overview (`synced` / `missing` / `unreachable`).
  - Cluster-wide managed `routed` networks, AMD SEV-SNP, backup import-as-copy (`X-Incus-copy: true`), safe project restriction `PATCH`, `HEAD` file info, recursive directory copy (`-r`) with symlink preservation (fail-closed `413` with zero writes), project-aware custom volume backup export/import & relay, QCOW2 block volume growth UI, multi-tenant Loki, IncusOS native metrics, daemon lock diagnostics, and Go 1.27 ML-DSA client key support.
- **Unified Backup & Restore Center (`v0.10.0`):** Unified dashboard covering VMs, LXC containers, and OCI containers; scheduled off-host backup policies (`local_dir` / mounted `nfs_path`) with automatic disk retention pruning, SHA-256 integrity checks, and one-click **Restore as Copy** (`X-Incus-copy: true`).
- **Networking, Operations & Kubernetes:** OVN Tenant VPCs, peering, ACL microsegmentation, OVN L4 load balancer, L7 config renderer, DHCP reservations, non-NULL rightsizing, fail-closed What-If capacity simulation, log correlation, chargeback quotes, automated `k3s` lifecycle, and single-node `Talos Linux` provisioning.

## Planned (`v0.11.0` — Multi-Node Talos, Direct S3 & Multi-Project HA)

- **Multi-Node Talos Linux HA:** 3/5 control-plane orchestration with a VIP/load-balancer endpoint, plus in-API `talosctl bootstrap` and kubeconfig retrieval.
- **Direct S3-Compatible Off-Host Backups:** Encrypted S3 SigV4 credential vault and streaming uploads to S3/MinIO/Ceph RGW (alongside existing `local_dir` / mounted `nfs_path` targets) plus optional archive encryption on off-host policies.
- **Multi-Project HA Scheduler & Autonomous DRS Selection:** Extend the `ha_restart` background loop beyond project `default` and add opt-in workload selection for autonomous scheduled Compute DRS moves.

## Target (`v1.0.0` — Production Hardening & Ecosystem)

- **Bare-Metal Community Validation:** Hardware compatibility & BMC/Redfish test matrix built from community bare-metal reports.
- **Auth & Security Polish:** UI for linking existing local accounts to OIDC `oidc_sub` (with unique index), outbound SSRF guard on webhooks, and a single shared SQLite/PostgreSQL migration runner.
- **Continuous Incus Tracking:** Day-1 support for upcoming Incus 7.x and 7.0 LTS releases.

## Explicit Non-Goals

- **No custom distributed storage engine:** IncusCenter orchestrates native Incus storage drivers (Ceph, ZFS, Btrfs, LVM, Linstor) rather than re-implementing distributed storage.
- **No lock-step VM Fault Tolerance or proprietary Changed-Block Tracking:** High availability relies on fencing + shared storage or scheduled replication and backups.
- **No bare-metal firmware/HCL lifecycle management:** OS and firmware updates remain delegated to IncusOS or host package managers.
