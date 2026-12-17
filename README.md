# IncusCenter

**A self-hosted, vCenter-inspired multi-host management plane for [Incus 7.x](https://linuxcontainers.org/incus/).**

IncusCenter brings enterprise-style multi-host inventory, real-time & historical telemetry, OCI/Docker & Compose lifecycle management, cross-host vMotion-style workload migration, snapshots, backups, SDN networking, and RBAC to standalone Incus hosts and native Incus clusters — packaged as a **single static Go binary** with an embedded React UI and SQLite database.

[![License](https://img.shields.io/badge/License-Apache_2.0-teal.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](https://go.dev/)
[![Incus](https://img.shields.io/badge/Incus-7.x-087363.svg)](https://linuxcontainers.org/incus/)

---

## Screenshots

All screenshots below were taken in the built-in demo mode with simulated hosts and example data.

| | |
|---|---|
| ![Datacenter overview](docs/screenshots/01-datacenter-overview.png) | ![Interactive topology](docs/screenshots/02-topology.png) |
| **Datacenter overview** across all managed hosts | **Interactive topology** of networks, workloads and volumes |
| ![Host monitoring](docs/screenshots/03-host-monitoring.png) | ![Workloads](docs/screenshots/04-workloads.png) |
| **Performance telemetry**: CPU, memory, disk IOPS and network | **Workloads**: LXC containers, OCI applications and VMs |
| ![Storage](docs/screenshots/05-storage.png) | ![Networks](docs/screenshots/06-networks.png) |
| **Storage**: volumes, usage vs. quota, S3 buckets | **Networks**: bridges, OVN, forwards, ACLs, peers, load balancers, BGP |

![OCI and Compose](docs/screenshots/07-oci-compose.png)

**OCI / Docker applications and Compose planner** running natively on Incus.

---

## Key Features

### Multi-Host Inventory, Topology & Monitoring
- **Zero-Exposure Connectivity:** Manage standalone hosts or native Incus clusters over **SSH Unix-socket tunneling** (`/var/lib/incus/unix.socket` with pinned SSH host keys — no exposed `:8443` ports) or **mTLS HTTPS**.
- **Unified Datacenter View:** Manage KVM Virtual Machines, LXC System Containers, and OCI/Docker applications side-by-side with interactive network/storage topology (`@xyflow/react`).
- **Real-Time & Historical Telemetry:** CPU, memory, disk IOPS, and network RX/TX charts (1h / 6h / 24h / 7d) stored locally in SQLite, plus live Incus lifecycle events over Server-Sent Events (SSE).
- **Alerts & Capacity Planning:** Threshold alert rules, SMTP e-mail notifications, 7-day capacity reports, DRS placement scores, and fleet compliance/drift detection.

### Compute, Migration (vMotion) & Backups
- **VM & Container Provisioning:** Wizard for LXC containers, KVM VMs (with cloud-init, Secure Boot, vTPM 2.0, UEFI), and empty VMs with streaming `.iso` upload & boot-disk attachment.
- **Cross-Host Workload Migration:** Supports both **native Incus cluster moves** and **standalone host-to-host migration via IncusCenter's bidirectional SSH/mTLS WebSocket relay** — Warm, Live, and Cold modes, pre-flight checks, target project selection, automatic custom volume follow-migration, concurrency caps, and MB/s bandwidth throttling.
- **Snapshots, Backups & Replication:** Stateful/stateless snapshots, automated snapshot schedules & retention, instance & custom volume `.tar.gz` backup exports, and scheduled incremental host-to-host replication.
- **Interactive Consoles & Guest Operations:** WebSocket PTY exec shell, serial boot console (`xterm.js`), and in-guest file read/write browser.
- **Hardware Passthrough:** Host GPU, PCI, physical NIC, and USB inventory with exclusive PCI ownership enforcement.

### OCI / Docker Containers & Compose Stacks
- **Registry Browser & Deployment Wizard:** Search Docker Hub or private registries (credentials encrypted in AES-256-GCM vault), resolve immutable SHA-256 digests, configure env vars/secrets, persistent custom volumes, bind mounts, and port proxies.
- **Day-2 Lifecycle & Scaling:** Readiness probes, 1-click rollback, in-place upgrades preserving custom volumes, multi-replica App Groups with horizontal scaling and rolling updates.
- **Docker Compose Analyzer & Executor:** Non-destructive translation plan with `.env` substitution (`${VAR:-default}`), Compose `profiles:` filtering, inline `configs:`/`secrets:` resolution, and `depends_on` topological execution.

### Storage, SDN & Enterprise Integrations
- **Storage Management:** Storage pools CRUD, thin-provisioning usage vs. quota tracking (honestly reporting `Unknown` on `dir`/NFS pools), custom volume resize, and native **Incus S3 Storage Buckets & Keys**.
- **Networking & SDN:** Bridge & OVN networks, DHCP/IPAM leases, NAT port forwards, Network ACLs, **OVN Network Peers**, **OVN Load Balancers**, and **Host/Network BGP** configuration.
- **Optional Protocol-Native Adapters:** Real API clients (no stubs) for **DMTF Redfish 1.x BMC**, **Kubernetes REST API**, **TrueNAS SCALE v2.0**, **LINSTOR v1**, and **Ceph Dashboard**.

### Security, Governance & Appliance Ops
- **Authentication & RBAC:** Local Argon2id accounts, **OIDC / OAuth2 SSO (PKCE)**, Admin/Operator/Viewer roles, active session revocation, effective permissions matrix, and immutable audit trail.
- **Self-Backup:** Consistent online SQLite backup (`VACUUM INTO` + gzip) with 1-click download or automated scheduled uploads to Local/NFS mount, remote SSH/SFTP, or S3-compatible object storage (SigV4).
- **Automation & IaC:** Built-in interactive REST API Explorer, OpenTofu/Terraform HCL & `incus` CLI export, Self-Service Blueprint Catalog, and vApps ordered start/stop.

---

## Architecture

```
Browser (React 19 + TypeScript + Tailwind + xterm.js + xyflow)
   │  HTTPS / WebSocket / SSE (served embedded from Go binary)
   ▼
IncusCenter Server (Go 1.26 single binary)
   ├── SQLite (incuscenter.db — inventory, metrics, tasks, audit, AES-256-GCM vault)
   ├── Collector & Alert Evaluator & Replication / Self-Backup Schedulers
   ├── Bidirectional Migration Relay (SSH/mTLS WebSocket)
   └── Connectors ──► SSH → /var/lib/incus/unix.socket (or mTLS :8443) ──► Incus 7.x Hosts / Clusters
```

---

## Quick Start (Local Development)

### Prerequisites
- Go 1.26+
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

# 3. Build and start IncusCenter (configured via environment variables)
go build -o incuscenter ./cmd/incuscenter
INCUSCENTER_LISTEN=127.0.0.1:8080 INCUSCENTER_DATA_DIR=./data ./incuscenter
```

Open `http://127.0.0.1:8080` to create the initial administrator account and register your first Incus host. Demo mode with simulated hosts is enabled by default (`INCUSCENTER_DEMO=true`); set `INCUSCENTER_DEMO=false` to disable it. See [deploy/incuscenter.env.example](deploy/incuscenter.env.example) for all options.

### Quick Demo on Windows / macOS / Linux (Single Binary)

IncusCenter is 100% pure Go (`CGO_ENABLED=0`) with the web UI and SQLite embedded. You can build or download a standalone executable for Windows (`incuscenter-windows-amd64.exe`), macOS, or Linux and run it directly on your laptop with zero dependencies:

```powershell
# Windows (starts on http://127.0.0.1:8080 with built-in demo hosts enabled)
.\incuscenter-windows-amd64.exe

# Optional CLI flags (override INCUSCENTER_* environment variables)
.\incuscenter-windows-amd64.exe --listen 0.0.0.0:8080 --data-dir .\data --demo
```

You can also connect real remote Incus 7.x / LXD hosts over SSH directly from the Windows/macOS executable.

> **Interactive 2-Node Demo Lab:** Want to evaluate Multi-Tenancy, Quotas, Customer Self-Service, Hourly Billing/PDF Invoices, and Hub ↔ Provider Federation locally without needing real Incus clusters? Follow the step-by-step **[2-Node Demo Lab Walkthrough](docs/demo-walkthrough.md)**.

### Production Deployment
See [deploy/DEPLOY.md](deploy/DEPLOY.md) for deploying IncusCenter as a single static Linux binary inside an Incus container or directly on a Linux host with `systemd`.

---

## Contributing & Security
- Contributions are welcome! See [CONTRIBUTING.md](CONTRIBUTING.md).
- To report a security vulnerability, see [SECURITY.md](SECURITY.md).

## License

Licensed under the **Apache License, Version 2.0**. See [LICENSE](LICENSE) for full details.
