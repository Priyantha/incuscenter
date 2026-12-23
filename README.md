# IncusCenter

> $${\color{red}IMPORTANT}$$ Development will have a short pauze during the Holiday season, development will resume at the end of January 2027..
> 

> 
> 
**A self-hosted, single-binary multi-host management plane for [Incus 7.x](https://linuxcontainers.org/incus/), [IncusOS](https://linuxcontainers.org/incus-os/), and LXD.**

IncusCenter brings unified multi-host & multi-cluster inventory, real-time & historical telemetry, live compute & storage migration, Storage DRS, Control-Plane HA, OCI/Docker & Compose lifecycle management, Managed Kubernetes (`k3s` & `Talos Linux`), OVN Tenant VPCs, a Unified Backup & Restore Center, and RBAC/OIDC/2FA — packaged as a **single static Go binary** (`CGO_ENABLED=0`) with an embedded React UI and SQLite or PostgreSQL 17 backend.

[![License](https://img.shields.io/badge/License-Apache_2.0-teal.svg)](LICENSE)
[![Release](https://img.shields.io/badge/Release-v0.10.2-087363.svg)](https://github.com/Priyantha/incuscenter/releases/latest)
[![Go](https://img.shields.io/badge/Go-1.26%2B%20%7C%201.27-00ADD8.svg)](https://go.dev/)
[![Incus](https://img.shields.io/badge/Incus-7.8%20%2F%20IncusOS-087363.svg)](https://linuxcontainers.org/incus/)
[![Roadmap](https://img.shields.io/badge/Public-Roadmap-slate.svg)](ROADMAP.md)

> **What's next?** See our **[Public Roadmap](ROADMAP.md)** and the **[v0.10.2 Release Notes](docs/releases/v0.10.2.md)**.

---

## Screenshots

All screenshots below were taken in the built-in demo mode (`--demo`) with simulated hosts and example data.

| | |
|---|---|
| ![Datacenter overview](docs/screenshots/01-datacenter-overview.png) | ![Interactive topology](docs/screenshots/02-topology.png) |
| **Datacenter overview** across all managed hosts | **Interactive topology** of networks, workloads and volumes |
| ![Host monitoring](docs/screenshots/03-host-monitoring.png) | ![Workloads](docs/screenshots/04-workloads.png) |
| **Performance telemetry**: CPU, memory, disk IOPS and network | **Workloads**: LXC containers, OCI applications and VMs |
| ![Storage](docs/screenshots/05-storage.png) | ![Networks](docs/screenshots/06-networks.png) |
| **Storage**: volumes, usage vs. quota, S3 buckets | **Networks**: bridges, OVN, routed, ACLs, peers, load balancers, BGP |
| ![OCI and Compose](docs/screenshots/07-oci-compose.png) | ![Dark Mode Overview](docs/screenshots/12-dark-mode-overview.png) |
| **OCI / Docker & Compose**: native OCI apps and Compose planner | **Dark Mode**: full dark theme across dashboards, topology and charts |
| ![Multi-Tenancy & Self-Service Catalog](docs/screenshots/08-tenants-catalog.png) | ![Metering, Live Cost Estimator & Billing](docs/screenshots/09-metering-billing.png) |
| **Multi-Tenancy & Catalog**: isolated Incus projects, hard quotas & tenant accounts | **Metering & Billing**: rate cards, live cost estimator, hourly ledger & PDF invoices |
| ![11-Channel Notifications & Inbox](docs/screenshots/10-notifications-channels.png) | ![Federation Hub & Enterprise Integrations](docs/screenshots/11-federation-hub.png) |
| **Alerts & 11-Channel Notifications**: in-app inbox, quiet hours & delivery channels | **Enterprise Integrations & Federation**: Hub/Provider mode with Ed25519/EdDSA JWTs |

---

## Key Features

### Multi-Host Inventory, IncusOS & Incus 7.8 Day-1 Support
- **Zero-Exposure Connectivity:** Manage standalone hosts, native Incus clusters, and immutable **IncusOS** appliances over **SSH Unix-socket tunneling** (`/var/lib/incus/unix.socket` with pinned SSH host keys) or **mTLS HTTPS** (with pinned server fingerprints and Go 1.27 native ML-DSA client key support).
- **Incus 7.8 Day-1 Capabilities:** Live API extension matrix, **AMD SEV-SNP** confidential VMs, **cluster-wide managed `routed` networks**, backup import-as-copy (`X-Incus-copy: true`), safe project restriction `PATCH`, `HEAD` file metadata, **recursive directory copy (`-r`) with symlink preservation** (fail-closed `413` with zero writes), multi-tenant Loki logging, `incusos_*` native metrics, low-level VM repair (`discard-bitmaps`), and `/internal/debug/locks` diagnostics.
- **Unified Datacenter View & Folders:** Manage KVM Virtual Machines, LXC System Containers, and OCI/Docker applications side-by-side with inventory folders, interactive topology (`@xyflow/react`), real-time & historical telemetry, and live SSE lifecycle events.

### High Availability, Live Migration, Storage DRS & Schedulers
- **Control-Plane High Availability:** Explicit Standalone and Active/Standby modes backed by **PostgreSQL 17**, lease validation, standby fencing (`503` on non-leaders), and leader-gated background workers.
- **Live Compute & Cross-Member Storage Migration:** Native Incus cluster live QEMU migration (with EVC-style CPU baseline checks & concurrency caps), cross-member live storage pool moves, and standalone host-to-host relay migration with project-aware custom volume follow-migration.
- **Telemetry-Driven Storage DRS & Resource Pools:** Realized balance gain reporting (expected, absolute, relative & total IOPS), minimum gain thresholds, persistent cooldowns, live pool evacuation, and hierarchical Resource Pools with reservations, limits, and shares.
- **Opt-In Autonomous Operations & Background Schedulers:** Server-side storage-driver-verified shared-storage HA restart (fencing-gated), Maintenance live migration, cooldown-gated Compute DRS (verified against `Online` cluster members), and leader-gated background schedulers with UTC maintenance windows and circuit breakers (`image_sync`, `ha_restart`, and `compute_drs` evaluation).
- **Rolling Cluster Maintenance & Host Profiles:** Drift detection, remediation, and verified per-member SSH rolling upgrades with member restoration on failure.

### Virtual Hardware, Content Library & Unified Backup Center
- **Instance-Integrated Virtual Hardware Editor:** Direct **Edit Hardware** modal on the Instance Detail toolbar with live host dropdowns from `/1.0/resources` for **GPUs** (`physical`, `sriov`, `mdev`, `mig`), **PCI devices with IOMMU group visibility** + **PCI ReBAR**, **USB devices**, **vTPM 2.0**, **UEFI SecureBoot/CSM**, **CPU/NUMA topology**, and one-click device **Detach**.
- **Content Library Multi-Host Sync:** Upload images with alias descriptions (`X-Incus-aliases`), stream golden images across target hosts, and inspect live sync-drift status (`synced` / `missing` / `unreachable`).
- **Unified Backup & Restore Center (VMs, LXC & OCI):**
  - Single dashboard covering VMs, LXC containers, and OCI containers.
  - Scheduled off-host backup policies (`local_dir` / mounted `nfs_path`) with symlink-safe path validation, automatic disk retention pruning, SHA-256 integrity checks, and one-click **Restore as Copy** (`X-Incus-copy: true`, fail-closed `409` on checksum mismatch).
  - Chunked AES-256-GCM encrypted backup exports (>2 GiB), automated test-restore verification policies, scheduled snapshots with fail-closed retention pruning, project-aware custom volume backup export/import, and explicit **Grow QCOW2** controls for custom block volumes.

### Networking (OVN SDN), Operations & Managed Kubernetes
- **OVN Tenant VPCs & Microsegmentation:** Tenant VPCs, OVN peering with bidirectional ACL sync, OVN L4 load balancers, L7 reverse-proxy config renderer (Caddy/Nginx) with SSRF-safe health probes, DHCP reservations, NAT forwards, and BGP configuration.
- **Operations & Capacity Planning:** Non-NULL rightsizing recommendations, fail-closed What-If failure/growth simulation (vCPU, RAM & disk), correlated event/audit/alert log timeline, and rate-card chargeback quotes.
- **Managed Kubernetes on Incus:** Automated `k3s` cluster provisioning, scaling, upgrades, etcd backups, and digest-pinned add-ons, plus single-node `Talos Linux` provisioning with `GET /talosconfig` and audited bootstrap acknowledgement.

### OCI / Docker Containers, Multi-Tenancy, Security & Integrations
- **OCI / Docker & Compose Stacks:** Registry browser, immutable SHA-256 digest pinning, multi-replica App Groups with rolling updates, and Docker Compose analyzer/executor (`.env`, `profiles:`, `configs:`/`secrets:`, `depends_on`).
- **Security, 2FA & RBAC:** Argon2id passwords, SHA-256 session tokens, login & TOTP throttling (`429` + `Retry-After`), built-in TOTP 2FA (RFC 6238), OIDC/OAuth2 SSO (PKCE), global & object-level RBAC, sensitive config masking (`authorization_view_sensitive`), and immutable audit trail.
- **Multi-Tenancy, Billing & Federation:** Hard tenant isolation, Service Catalog, hourly usage metering & PDF invoices, optional Hub/Provider Federation (Ed25519/EdDSA JWTs), 11-channel notifications, and optional adapters for Redfish 1.x BMC, Kubernetes, TrueNAS SCALE, LINSTOR, Ceph, and ESXi/LXD migration.

---

## Architecture

```
Browser (React 19 + TypeScript + Tailwind + xterm.js + xyflow)
   │  HTTPS / WebSocket / SSE (served embedded from Go binary)
   ▼
IncusCenter Server (Go 1.26+ / 1.27 single binary, CGO_ENABLED=0)
   ├── SQLite (default, WAL) or PostgreSQL 17 (Active/Standby HA, AES-256-GCM vault)
   ├── Collector, Alert Evaluator, Storage DRS, Backup Center & Autonomous Schedulers
   ├── Bidirectional Migration Relay (SSH/mTLS WebSocket)
   └── Connectors ──► SSH → /var/lib/incus/unix.socket (or mTLS :8443) ──► Incus 7.x / IncusOS / LXD
```

---

## Quick Start (Local Development)

### Prerequisites
- Go 1.26+ (Go 1.27 recommended for native `crypto/mldsa` tests)
- Node.js 22+ & npm

### Build & Run
```bash
# 1. Build the embedded frontend
cd frontend
npm ci
npm run build
cd ..

# 2. Run tests
go test ./...

# 3. Build and start IncusCenter (demo mode is OFF by default; pass --demo to evaluate locally)
go build -o incuscenter ./cmd/incuscenter
INCUSCENTER_LISTEN=127.0.0.1:8080 INCUSCENTER_DATA_DIR=./data ./incuscenter --demo
```

Open `http://127.0.0.1:8080` to create the initial administrator account. Demo mode is **disabled by default** (`INCUSCENTER_DEMO=false`) so production binaries never seed simulated hosts; pass `--demo` (and optionally `--demo-os=ubuntu|debian|incusos`) to evaluate locally. See [deploy/incuscenter.env.example](deploy/incuscenter.env.example) for all options.

### Quick Demo on Windows / macOS / Linux (Single Binary)

Download a prebuilt executable from [GitHub Releases](https://github.com/Priyantha/incuscenter/releases/latest) (`linux-amd64`, `linux-arm64`, `darwin-amd64`, `darwin-arm64`, `windows-amd64.exe`) and run it with zero dependencies:

```powershell
# Windows demo mode with IncusOS simulation (starts on http://127.0.0.1:8080)
.\incuscenter-windows-amd64.exe --data-dir .\data --demo --demo-os=incusos
```

Supported `--demo-os` presets: `ubuntu` (Ubuntu 26.04 LTS, default), `debian` (Debian 13 trixie), and `incusos` (IncusOS `/os/1.0` immutable appliance simulation).

### Production Deployment (One-Line Linux Installer)
Install or upgrade IncusCenter on any Debian/Ubuntu/Linux host (`amd64` or `arm64`) with SHA-256 verification and a hardened `systemd` unit (binds to `127.0.0.1:8080` by default; enable `INCUSCENTER_COOKIE_SECURE=true` once placed behind Caddy/nginx HTTPS):

```bash
curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh
# Upgrade later:
curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh -s -- --upgrade
```

---

## Documentation
- **[Public Roadmap](ROADMAP.md)** — shipped milestones, `v0.11.0` / `v1.0.0` plans & explicit non-goals
- **[Latest Release Notes (`v0.10.2`)](docs/releases/v0.10.2.md)**
- **[Incus 7.8 Day-1 Support](docs/incus-7.8-support.md)**
- **[Control-Plane HA & Storage Operations](docs/control-plane-storage.md)**
- **[PostgreSQL 17 Backend Guide](docs/database-postgresql.md)**
- **[2-Node Demo Lab Walkthrough](docs/demo-walkthrough.md)**
- **[3-Node Acceptance Lab Report](docs/acceptance-lab-3node.md)**
- **[Manual Deployment & Reverse Proxy Guide](deploy/DEPLOY.md)**

---

## Contributing & Security
- Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md).
- To report a security vulnerability, see [SECURITY.md](SECURITY.md).

## License

Licensed under the **Apache License, Version 2.0**. See [LICENSE](LICENSE) for full details.


