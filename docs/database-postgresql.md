# Optional PostgreSQL 17 Backend

IncusCenter ships as a **zero-dependency single binary** with embedded **SQLite (WAL mode)** enabled by default. For homelabs, SMBs, and single-node deployments, SQLite requires zero external services and zero maintenance.

For larger multi-tenant CSP deployments, high-frequency telemetry retention, or organizations that already operate managed PostgreSQL clusters (e.g., Patroni, CloudNativePG, RDS, or self-hosted PostgreSQL 17), IncusCenter includes an **opt-in PostgreSQL 17 backend** powered by the pure-Go [`pgx/v5`](https://github.com/jackc/pgx) driver (`CGO_ENABLED=0` single-binary portability is 100% preserved).

> **Licensing:** Both PostgreSQL (PostgreSQL License) and `pgx/v5` (MIT License) are fully permissive and 100% compatible with IncusCenter's **Apache License 2.0**.

---

## Quick Demo with Docker Compose (Local Testing)

You can spin up a local PostgreSQL 17 demo server in seconds using the included Compose file:

```bash
docker compose -f deploy/docker-compose.postgres.yml up -d
```

Wait until PostgreSQL reports healthy, then start IncusCenter pointing to PostgreSQL (example with simulated **IncusOS** demo hosts):

### Linux / macOS
```bash
./incuscenter \
  --db-driver=postgres \
  --db-dsn="postgres://incuscenter:incuscenter_demo@127.0.0.1:5432/incuscenter?sslmode=disable" \
  --demo \
  --demo-os=incusos
```

### Windows (PowerShell)
```powershell
.\incuscenter-windows-amd64.exe `
  --db-driver=postgres `
  --db-dsn="postgres://incuscenter:incuscenter_demo@127.0.0.1:5432/incuscenter?sslmode=disable" `
  --demo `
  --demo-os=incusos
```

On first startup, IncusCenter automatically creates all tables and indexes in PostgreSQL (`BIGSERIAL`, `BIGINT`, `TIMESTAMPTZ`, `DOUBLE PRECISION`) and logs:

```text
IncusCenter listening on http://127.0.0.1:8080 (db=postgres:postgres://incuscenter:***@127.0.0.1:5432/incuscenter?sslmode=disable, demo_seed=true, demo_os=incusos)
```

To tear down the demo database and wipe its volume:

```bash
docker compose -f deploy/docker-compose.postgres.yml down -v
```

---

## Configuration Reference

| CLI Flag | Environment Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `--db-driver` | `INCUSCENTER_DB_DRIVER` | `sqlite` | Database backend: `sqlite` (default) or `postgres`. |
| `--db-dsn` | `INCUSCENTER_DB_DSN` | *(empty)* | PostgreSQL connection URI (required when `--db-driver=postgres`). |
| `--data-dir` | `INCUSCENTER_DATA_DIR` | `./data` | Still used to store `master.key` (AES-256-GCM credential vault key) unless `INCUSCENTER_MASTER_KEY` is provided. |

### Production Recommendations

1. **Enable TLS (`sslmode=require` or `verify-full`)** when connecting to PostgreSQL over a network:
   ```bash
   export INCUSCENTER_DB_DRIVER=postgres
   export INCUSCENTER_DB_DSN="postgres://incuscenter:STRONG_PASSWORD@pg.internal:5432/incuscenter?sslmode=require"
   ```
2. **Persist `INCUSCENTER_MASTER_KEY`:** Because host SSH keys, mTLS certificates, TOTP secrets, and Federation Ed25519 keys are encrypted with AES-256-GCM before being written to PostgreSQL, make sure you back up `data/master.key` (or supply a fixed 64-character hex `INCUSCENTER_MASTER_KEY` via your secrets manager).
3. **Connection Pool:** IncusCenter automatically configures a bounded connection pool (`MaxOpenConns=25`, `MaxIdleConns=10`, `ConnMaxLifetime=30m`) suitable for multi-host collectors and concurrent self-service tenant portals.
4. **Backups:** Standard `pg_dump` or continuous WAL archiving (`pgBackRest` / `Barman`) can be used directly on the `incuscenter` database.

---

## Running PostgreSQL 17 Inside an Incus Container

If you prefer not to use Docker and want to run PostgreSQL 17 natively in an Incus container:

```bash
incus launch images:debian/13 incuscenter-pg
incus exec incuscenter-pg -- apt-get update
incus exec incuscenter-pg -- apt-get install -y postgresql-17
incus exec incuscenter-pg -- su - postgres -c "psql -c \"CREATE USER incuscenter WITH PASSWORD 'change_me';\""
incus exec incuscenter-pg -- su - postgres -c "psql -c \"CREATE DATABASE incuscenter OWNER incuscenter;\""
```

Then configure `listen_addresses` in `/etc/postgresql/17/main/postgresql.conf` and `pg_hba.conf` to allow connections from your IncusCenter host.
