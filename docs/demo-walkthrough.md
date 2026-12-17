# Interactive 2-Node Demo Lab Walkthrough

You do **not** need a real Incus server or multi-node cluster to evaluate IncusCenter's enterprise, CSP/VPS, billing, and federation capabilities.

Because IncusCenter ships as a single zero-dependency binary with an embedded database and simulated demo hosts (`--demo`), you can spin up a complete **2-node local lab** on your laptop in under 60 seconds and test every workflow end-to-end:

1. **Multi-Tenancy, Auto-Provisioned Incus Projects & Hard Quotas**
2. **Customer Self-Service Cloud Portal, Quota Gate & Team Invitations**
3. **Hourly Usage Metering, Live Cost Estimator & Printable HTML/PDF Invoices**
4. **Hub ↔ Provider Federation (Ed25519 Keypairs & Signed EdDSA JWT Heartbeats)**

---

## Prerequisites

Download the latest single binary for your platform from the [GitHub Releases](https://github.com/Priyantha/incuscenter/releases) page (or build from source with `go build -o incuscenter ./cmd/incuscenter`):

- Linux: `./incuscenter-linux-amd64` (or `arm64`)
- macOS: `./incuscenter-darwin-arm64` (or `amd64`)
- Windows: `.\incuscenter-windows-amd64.exe`

---

## Step 1 — Start Two Isolated Local Nodes

Open **two terminal windows** in the folder containing your binary.

### Terminal 1 — Node A (CSP Control Plane & Federation Hub on port `8080`)

**Linux / macOS:**
```bash
./incuscenter-linux-amd64 --listen 127.0.0.1:8080 --data-dir ./demo-hub --demo
```

**Windows (PowerShell):**
```powershell
.\incuscenter-windows-amd64.exe --listen 127.0.0.1:8080 --data-dir .\demo-hub --demo
```

### Terminal 2 — Node B (Remote Federation Provider on port `8081`)

**Linux / macOS:**
```bash
./incuscenter-linux-amd64 --listen 127.0.0.1:8081 --data-dir ./demo-provider --demo
```

**Windows (PowerShell):**
```powershell
.\incuscenter-windows-amd64.exe --listen 127.0.0.1:8081 --data-dir .\demo-provider --demo
```

### Initial Administrator Setup
1. Open **`http://127.0.0.1:8080`** (Node A) in your browser and create the initial `admin` account.
2. Open **`http://127.0.0.1:8081`** (Node B) in a second browser tab and create its `admin` account as well.

> **Tip:** Both nodes boot with 2 simulated demo Incus hosts (`incus01.example.com` and `incus02.example.com`) and 20 sample workloads so charts, topology, metering, and federation manifests immediately show realistic data.

---

## Step 2 — Multi-Tenancy, Project Provisioning & Quotas (Node A · `:8080`)

In your **Provider Admin** browser tab on `http://127.0.0.1:8080`:

1. In the left sidebar under **Administration**, click **Tenants & Catalog**.
2. In **Create Customer Tenant**, fill in:
   - **Tenant Slug:** `acme`
   - **Organization / Customer Name:** `Acme Corp`
   - **Contact Email:** `ops@acme.test`
   - Click **Create Tenant**.
3. Click **`Acme Corp`** in the **Tenants** list on the left to open its management panels on the right:
   - **Isolated Incus Projects:** Select `incus01.example.com`, enter `tenant-acme` as **Incus Project Name**, keep **`Auto-create`** checked, and click **Provision & Bind**. *(Unchecking `Auto-create` lets you bind an existing Incus project instead.)*
   - **Hard Resource Quotas:** Set **Max Instances** to `1`, uncheck **Allow VMs (IaaS/VPS)**, and click **Save Quotas**. You will see an inline green confirmation next to the button.
   - **Tenant User Accounts:** Create an account with username `alice`, display name `Alice Smith`, email `alice@acme.test`, a password (min. 8 characters), and role **Tenant Admin**, then click **Create User**. Alice now appears in the **Tenant User Accounts** table below (where you can also edit her role, reset her password, reset 2FA, or delete the account).

---

## Step 3 — Customer Self-Service Cloud Portal & Quota Gate

To avoid any cookie overlap with your Provider Admin session, use an **Incognito / Private browser window** (or a second browser):

1. Open **`http://127.0.0.1:8080`** in an **Incognito window** and sign in as **`alice`**.
   - IncusCenter automatically switches to the isolated **IncusCenter Cloud Portal** — `alice` sees only her own tenant quotas and workloads, with zero access to provider hosts, SSH settings, or other tenants.
2. Click the **Deploy from Catalog** tab:
   - Click **Deploy** on **`VPS Small (Ubuntu 24.04 VM)`**, enter `test-vm`, and click **Launch Now**.
   - **Expected result:** The modal closes and a red alert banner explains that virtual machines are not enabled on this tenant plan (Quota Gate).
   - Now click **Deploy** on **`Linux Container (Ubuntu 24.04)`**, enter `web-01`, and click **Launch Now**.
   - **Expected result:** `web-01` deploys into `tenant-acme` and appears under **My Workloads**.
   - Try deploying a second container (`web-02`): the Quota Gate blocks it with a clear message showing you reached your `1/1` instance limit.
3. **Test Self-Service Team Invitations & Role Separation** (still logged in as `alice` in the Incognito window):
   - Open the **Team, Invitations & SSO** tab.
   - Invite `bob@acme.test` with role **User** and click **Invite**.
   - Click **Copy** next to the generated `http://127.0.0.1:8080/?invite=...` link.
   - Sign out as `alice` (or open a second private window in another browser) and paste the invite URL.
   - Complete registration for `bob`. Once signed in, verify that `bob` (as a `Tenant User`) can manage workloads in `Acme Corp`, while **Team, Invitations & SSO** and **Usage & Invoices** are hidden and blocked (`403 Forbidden`).

---

## Step 4 — Hourly Usage Metering, Live Cost Estimator & PDF Invoices

Return to your **Provider Admin** tab on `http://127.0.0.1:8080` → **Tenants & Catalog** → **Metering & Billing**:

1. **Live Cost Estimator:** Adjust vCPU, RAM, Disk, GPUs, and Public IPs and watch the estimated hourly and monthly (730h) costs update live from your active Rate Card.
2. **Idempotent Hourly Metering:** Under **Hourly Usage Ledger**, click **Meter Current Hour**.
   - The ledger records one usage entry per running/stopped instance for the current UTC hour.
   - Click **Meter Current Hour** a second time: IncusCenter reports that the current hour was already metered and creates **zero duplicate rows**.
3. **Invoice Generation & Printable PDF:**
   - Under **Invoices**, select **`Acme Corp`**, set your VAT/tax percentage (e.g. `21%`), and click **Generate Invoice**.
   - Click **Print / PDF** on the generated invoice to open the formatted printable invoice document.
4. **Tenant Invoice Visibility:**
   - In your Incognito window logged in as `alice` (`Tenant Admin`), open **Usage & Invoices** to confirm she can view and print her own invoice and export her usage CSV — while invoices belonging to any other tenant are strictly isolated (`403 Forbidden`).

---

## Step 5 — Hub ↔ Provider Federation (`:8080` ↔ `:8081`)

Federation lets independent IncusCenter installations register with a central **Federation Hub** to report regional capacity and health using Ed25519 keys and signed EdDSA JWTs.

1. **Configure Node A (`http://127.0.0.1:8080`) as the Hub:**
   - Open **Enterprise Integrations** in the left sidebar and scroll down to the **Federation (Optional Hub / Provider Mode)** panel.
   - Set **Node Role** to **`Federation Hub`**.
   - Set **Node Name** to `EU Central Hub`, **Region** to `eu-west`, **Public Endpoint URL** to `http://127.0.0.1:8080`, and **Hub Fee (%)** to `3`.
   - Click **Save Federation Config**.
   - Click **Rotate Registration Token** and copy the generated `icfed_...` token.
2. **Configure Node B (`http://127.0.0.1:8081`) as a Remote Provider:**
   - Open **Enterprise Integrations** on `:8081` and scroll down to the **Federation** panel.
   - Set **Node Role** to **`Federation Provider`**.
   - Set **Node Name** to `AMS Demo Provider`, **Region** to `nl-ams`, and **Public Endpoint URL** to `http://127.0.0.1:8081`.
   - Click **Save Federation Config**.
   - Under **Register with Federation Hub**, paste `http://127.0.0.1:8080` as Hub URL and paste your `icfed_...` registration token, then click **Join Hub**.
   - Click **Heartbeat Now** to send a signed EdDSA JWT manifest immediately (heartbeats also run automatically every 60 seconds).
3. **Verify on Node A (`http://127.0.0.1:8080`):**
   - Return to **Enterprise Integrations → Federation** on `:8080` and click **Refresh**.
   - **`AMS Demo Provider`** now appears as **`online`** in region `nl-ams` reporting Node B's total simulated infrastructure capacity (`2 hosts · 64 vCPU · 256 GiB · 20 workloads`). *(Note: these 20 workloads are Node B's full simulated provider capacity, independent of `Acme Corp`'s tenant quota on Node A.)*

---

## Scaling Beyond 2 Nodes (Multi-Region Labs & Real Clusters)

You are not limited to 2 nodes — each IncusCenter instance uses only ~30–50 MB of RAM:

- **Multi-Region Federation Labs (1 Hub + N Providers):** Start as many additional provider instances as you need on separate ports (`8082`, `8083`, `8084`, ...) with separate `--data-dir` folders (e.g. `./demo-provider-fra`, `./demo-provider-nyc`) and register all of them against the same Hub (`:8080`) using the Hub's registration token.
- **Simulating Larger Fleets (e.g. 12 Hosts Across 3 Datacenters):** Each `--demo` instance seeds 2 simulated hosts by default, and you can register unlimited additional simulated hosts via **Hosts & Connectors → Add Host** (select **Demo** transport) with custom **Location / Datacenter** tags (e.g. `DC-AMS`, `DC-FRA`, `DC-NYC`) to test large inventories, multi-tenant project placement, billing, and topology views.
- **Testing Real Multi-Node Incus Clusters:** Note that `--demo` simulates the Incus API in memory and does not run real Linux kernel Dqlite quorum or live VM/container migrations. To test genuine multi-node clusters (for example, 3 clusters of 4 Incus nodes each) without physical servers, run nested Incus nodes inside VMs/containers and connect them to IncusCenter via SSH Unix-socket or mTLS.

---

## Cleanup

Stop both terminals with `Ctrl+C` and remove the temporary demo data folders:

```bash
rm -rf ./demo-hub ./demo-provider
```

```powershell
Remove-Item -Recurse -Force .\demo-hub, .\demo-provider
```
