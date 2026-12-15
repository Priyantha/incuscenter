# Security Policy

## Security Architecture

IncusCenter is designed to manage production Incus 7.x infrastructure without widening the host attack surface:
- **Zero exposed `:8443` ports:** Recommended host transport tunnels HTTP/WebSocket directly over SSH to `/var/lib/incus/unix.socket` with pinned SSH host key fingerprints.
- **Encryption at rest:** All SSH private keys, mTLS keys, OIDC secrets, SMTP passwords, private registry credentials, and backup/integration secrets are encrypted with **AES-256-GCM** in SQLite.
- **Authentication:** Local passwords are hashed with **Argon2id**; sessions use `HttpOnly`, `SameSite=Lax` cookies; OIDC uses **PKCE**.
- **RBAC & Audit:** Every mutating API route enforces role-based access control (`viewer` / `operator` / `admin`) and records an immutable audit trail entry.

## Reporting a Vulnerability

If you discover a security vulnerability in IncusCenter, please do **not** open a public issue. Instead, report it privately to the repository maintainers via GitHub Security Advisories (or private security contact) with:
- A clear description of the vulnerability and affected component
- Steps to reproduce or proof-of-concept
- Potential impact

We will acknowledge receipt promptly and work with you on a coordinated fix and disclosure.
