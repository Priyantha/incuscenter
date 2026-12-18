# Security Policy

## Security Architecture

IncusCenter is designed to manage production Incus 7.x infrastructure without widening the host attack surface:
- **Zero exposed `:8443` ports:** Recommended host transport tunnels HTTP/WebSocket directly over SSH to `/var/lib/incus/unix.socket` with pinned SSH host key fingerprints.
- **Encryption at rest:** All SSH private keys, mTLS keys, OIDC secrets, SMTP passwords, private registry credentials, and backup/integration secrets are encrypted with **AES-256-GCM** in SQLite.
- **Authentication & Throttling:** Local passwords are hashed with **Argon2id**; sessions use `HttpOnly`, `SameSite=Lax` cookies (with `Secure=true` enabled by default in `scripts/install.sh`); OIDC uses **PKCE**. Failed logins are throttled per `username+IP` (5 failures within 10 minutes trigger a 5-minute lockout, logged in the audit trail without changing the generic `"invalid username or password"` response).
- **Network Binding & TLS:** `scripts/install.sh` binds IncusCenter to `127.0.0.1:8080` by default. Production deployments should always terminate TLS in front of IncusCenter via a reverse proxy (Caddy or nginx) with `INCUSCENTER_COOKIE_SECURE=true`.
- **RBAC, Scoped Grants & Audit:** Every mutating route enforces global RBAC (`viewer` / `operator` / `admin`) and records a hash-chained audit trail entry. Per-host/per-project `user_grants` currently apply to **instance lifecycle** (`create`, `state`, `config`, `delete`), **snapshot management** (`create`, `restore`, `delete`), and **guest file/log reads** (`files/list`, `files/download`, `logs`, `logs/{file}`). Other host-scoped operations (interactive console/exec, file writes/uploads, live migration, storage/network mutations, and `GET /api/v1/guest-scripts`) require global `operator` or `admin`.
- **OTA Self-Updates:** The optional admin-only OTA updater validates strict `vMAJOR.MINOR.PATCH` semver tags and verifies the downloaded binary's SHA-256 digest against `SHA256SUMS` published in the **same GitHub release** (no separate out-of-band signing key). Because OTA replaces `/usr/local/bin/incuscenter`, the generated systemd unit includes `/usr/local/bin` in `ReadWritePaths`; operators who prefer upgrading exclusively via `install.sh --upgrade` should remove `/usr/local/bin` from `ReadWritePaths`.

## Reporting a Vulnerability

If you discover a security vulnerability in IncusCenter, please do **not** open a public issue. Instead, report it privately to the repository maintainers via GitHub Security Advisories (or private security contact) with:
- A clear description of the vulnerability and affected component
- Steps to reproduce or proof-of-concept
- Potential impact

We will acknowledge receipt promptly and work with you on a coordinated fix and disclosure.
