# 3-Node Real Incus Cluster Acceptance Lab

While IncusCenter's `--demo` mode is great for evaluating the UI, Multi-Tenancy, Billing, and Federation workflows without any hypervisor, **production readiness for cluster evacuation, live/cold migration, and encrypted backup/restore should be verified against a real 3-node Incus cluster**.

You can spin up a completely isolated 3-node Incus cluster on a single Linux host that already runs Incus (e.g. `incus02`, requiring ~12 GiB free RAM and ~90 GiB free pool space) without touching any production workloads.

---

## 1. Spin Up the 3-Node Cluster

On your Incus host:

```bash
curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/lab-3node-incus.sh -o lab-3node-incus.sh
sudo bash lab-3node-incus.sh up
```

This creates:
- Isolated bridge `iclab0` (`10.239.99.1/24`, NAT enabled)
- 3 nested KVM VMs: `ic-lab-node1` (`10.239.99.11`), `ic-lab-node2` (`10.239.99.12`), `ic-lab-node3` (`10.239.99.13`)
- A real 3-node **Dqlite Incus cluster** with `core.https_address` listening on `:8443`
- A fresh mTLS trust token for connecting IncusCenter

Check status at any time:

```bash
sudo bash lab-3node-incus.sh status
```

---

## 2. Connect the Cluster to IncusCenter

1. Open IncusCenter → **Administration → Hosts & Connectors → Add Host**.
2. Choose **mTLS (:8443)**, enter endpoint `https://10.239.99.11:8443` (or SSH to `ic-lab-node1`), paste the printed trust token, and click **Probe & Save**.
3. Verify in **Host Detail → Cluster** that all 3 members (`ic-lab-node1`, `ic-lab-node2`, `ic-lab-node3`) show **Online** with Dqlite database roles.

---

## 3. Acceptance Test Checklist (Real Cluster Verification)

### Test A — Workload with Extra Volume + Live Writing App Data
1. In IncusCenter, create a custom storage volume `appdata` (2 GiB) on `default`.
2. Provision a container/VM `lab-app` on `ic-lab-node2` and attach `appdata` at `/mnt/data`.
3. Inside `lab-app` (via IncusCenter Web Terminal), start writing timestamped records to `/mnt/data/app.log`:
   ```bash
   while true; do date -Iseconds >> /mnt/data/app.log; sleep 1; done &
   ```

### Test B — N+1 HA Admission Control & Member Evacuation
1. Open **Operations & Reports → Live DRS, Affinity & N+1 HA**.
2. Verify **N+1 HA Admission Control** shows `N+1 COMPLIANT` across the 3 nodes.
3. Open **Host Detail → Cluster** and click **Evacuate** on `ic-lab-node2`.
4. Measure the interruption in `/mnt/data/app.log` and confirm `lab-app` automatically resumes on `ic-lab-node1` or `ic-lab-node3` with zero lost data.
5. Click **Restore** on `ic-lab-node2` to bring it back into service.

### Test C — Streaming Encrypted Backup (`ICENC2`) & Full Restore Verification
1. Open **Operations & Reports → Proxmox, ISO, Verify & NAT → Backup Verify & Encrypt**.
2. Click **Verify Now** (with **Test-Restore** enabled) on `lab-app` and confirm SHA-256 + full gzip CRC + temporary restore pass.
3. Click **Export Encrypted Backup** (`ICENC2`) with a strong passphrase, note the `X-IncusCenter-Plain-SHA256` header, and verify the restored instance still contains all `/mnt/data/app.log` entries.

### Test D — Multi-Tenant Isolation & Placement Affinity
1. Create two tenants (`Tenant A` → project `tenant-a`, `Tenant B` → project `tenant-b`) with strict vCPU/RAM quotas.
2. Create an enforced `host_anti_affinity` rule forbidding `db-lab` on `ic-lab-node1`.
3. Confirm both standard creation AND the Tenant Self-Service Catalog return `409 Conflict` when targeting `ic-lab-node1`, and succeed on `ic-lab-node2`.

---

## 4. Verified Reference Results (Incus 7.7 · 3-Node Nested KVM Cluster)

The full suite (including unplanned failure + real Redfish fencing and a nested QEMU KVM VM) was executed end-to-end against IncusCenter `609e5f4` (`--demo=false`, pinned mTLS) on a 3-node Incus 7.7 Dqlite cluster (`ic-lab-node1..3`):

| Scenario | Verified Outcome | Key Metrics |
|---|---|---|
| **Planned Maintenance (Container + Volume)** | `lab-app` (`alpine/3.21`) + custom volume `appdata` | Evacuate **6.0s**, Restore **10.5s**, SHA-256 **100% intact** |
| **Unplanned Failure + Redfish Fencing** | Network partition (`enp5s0 down`) on `ic-lab-node3`, real Redfish `ForceOff` (`HTTP 202` task-monitor polled 5× → `PowerState: Off` via `incus stop --force`) | Grace period blocked premature reset; **0 split-brain**, **1 active replica** on `ic-lab-node2`, **RTO = 7.66s**, **RPO = 3 unsynced records** |
| **Nested QEMU KVM VM (`--vm`)** | `lab-kvm-vm` (`alpine/3.21/cloud`, `/dev/kvm`, `incus-agent`) | Backup verify + live test-restore **98.5 MB** (37 entries) **PASSED**, `ICENC2` export **98.6 MB**, Evacuate **15.4s** (`node3 → node1`), Restore **16.5s**, VM SHA-256 **100% intact** |
| **Multi-Tenant & Affinity Enforcement** | `create_incus_project: true` + enforced `host_anti_affinity` | Real Incus project created; forbidden host blocked (`HTTP 409`), allowed host provisioned (`HTTP 202`) |

---

## 5. Immutable IncusOS 3-Node Cluster Lab (`lab-3node-incusos.sh`)

You can also spin up a **3-node immutable IncusOS cluster** (with vTPM 2.0, LUKS disk encryption, ZFS `local`, zero SSH, 100% mTLS REST API + `/os/1.0`) on a separate isolated bridge (`icoslab0`, `10.239.98.0/24`):

```bash
curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/lab-3node-incusos.sh -o lab-3node-incusos.sh
sudo bash lab-3node-incusos.sh up       # Downloads stable IncusOS ISO, injects seed, installs 3 vTPM VMs & clusters via mTLS
sudo bash lab-3node-incusos.sh status   # Shows /os/1.0 identity, cluster members & mTLS client cert path
sudo bash lab-3node-incusos.sh down     # Removes all 3 IncusOS VMs, ISO volume, icoslab0 & UFW rules
```

### Verified Reference Results (Immutable IncusOS `202612151427` · 3-Node Nested KVM Cluster · Commit `073cecf`)

| Scenario | Verified Outcome | Key Metrics |
|---|---|---|
| **IncusOS `/os/1.0` & Raw-Hex mTLS** | 3/3 nodes (`icos-lab-node1..3`) online over raw-hex pinned mTLS | Native `/os/1.0/overview` detected `IncusOS 202612151427` (`incus` running) |
| **Planned Maintenance (Container + ZFS Volume)** | `lab-app` + custom ZFS volume `appdata` on `local` | Evacuate **6.0s**, Restore **6.0s**, SHA-256 **100% intact**; backup verify + live test-restore **4.07 MB** (811 entries) **PASSED**, `ICENC2` **4.07 MB** |
| **Unplanned Cable-Pull + Redfish Fencing** | Host-side `ip link set tap9222ae36 down` on `icos-lab-node3`, real Redfish `ForceOff` (`HTTP 202` polled 6× → `PowerState: Off` via `incus stop --force`) | Grace period (`30s`) blocked premature reset; **0 split-brain**, **1 active replica** (`ha-app-replica` on `icos-lab-node2`, `failed=0`), **RTO = 3.45s**, **RPO = 3 records** (`SEQ-10` vs `SEQ-13`) |
| **Nested QEMU KVM VM (`--vm`) + In-Guest Downtime** | `icos-kvm-vm` (`alpine/3.21/cloud`, `/dev/kvm`, `incus-agent`, 1s in-guest heartbeat ticker) | Backup verify + live test-restore **98.5 MB** (37 entries) **PASSED**, `ICENC2` **98.5 MB**; Evacuate **9.1s** (`node1 → node2`), Restore **9.0s**, **measured in-guest client downtime = 33s** (cold ZFS-send migration + guest reboot on non-shared local storage), VM SHA-256 **100% intact** |
| **Multi-Tenant & Affinity Enforcement** | `create_incus_project: true` + enforced `host_anti_affinity` | Real Incus project `icos-proj-654` created; forbidden node blocked (`HTTP 409`), allowed node provisioned (`HTTP 202`) |

---

## 6. Tear Down Cleanly

When you finish testing, remove all 3 lab VMs and `iclab0` in one command:

```bash
sudo bash lab-3node-incus.sh down
```
