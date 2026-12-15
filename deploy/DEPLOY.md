# IncusCenter — Deployment Guide

IncusCenter compiles to a single static Linux binary (`incuscenter`) with the React web UI embedded and one local SQLite database (`/var/lib/incuscenter/incuscenter.db`). You can run it inside a lightweight Incus container or directly on any Linux management host.

## Option A: Deploy inside an Incus container (Recommended)

1. Build the frontend and cross-compile the Linux binary:
   ```bash
   cd frontend && npm ci && npm run build && cd ..
   GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -ldflags="-s -w" -o incuscenter ./cmd/incuscenter
   ```

2. Create a dedicated Debian 12 container on one of your Incus hosts:
   ```bash
   incus launch images:debian/12 incus-center -c limits.cpu=2 -c limits.memory=2GiB
   incus exec incus-center -- mkdir -p /var/lib/incuscenter /etc/incuscenter
   ```

3. Push the binary and systemd unit:
   ```bash
   incus file push incuscenter incus-center/usr/local/bin/incuscenter --mode 0755
   incus file push deploy/incuscenter.service incus-center/etc/systemd/system/incuscenter.service
   ```

4. Generate a dedicated SSH keypair for IncusCenter to reach your Incus hosts over SSH Unix-socket tunneling (zero public `:8443` ports required):
   ```bash
   incus exec incus-center -- ssh-keygen -t ed25519 -N "" -f /etc/incuscenter/id_ed25519_incuscenter -C "incuscenter"
   incus exec incus-center -- cat /etc/incuscenter/id_ed25519_incuscenter.pub
   ```
   Add the public key to `~/.ssh/authorized_keys` of a user in the `incus-admin` (or `incus`) group on each managed host, optionally restricted by source IP:
   ```
   from="<INCUSCENTER_IP>",no-pty,no-agent-forwarding,no-X11-forwarding ssh-ed25519 AAAA... incuscenter
   ```

5. Start and enable the service:
   ```bash
   incus exec incus-center -- systemctl daemon-reload
   incus exec incus-center -- systemctl enable --now incuscenter
   incus exec incus-center -- systemctl status incuscenter
   ```

6. Place your preferred TLS reverse proxy (Nginx, Caddy, Traefik, or HAProxy) in front of `http://<container-ip>:8080` with WebSocket upgrade headers enabled for the interactive console.

## Option B: Deploy directly on a Linux host

1. Copy the `incuscenter` binary to `/usr/local/bin/incuscenter` (`chmod 0755`).
2. Copy `deploy/incuscenter.service` to `/etc/systemd/system/incuscenter.service`.
3. Create `/var/lib/incuscenter` and run `systemctl daemon-reload && systemctl enable --now incuscenter`.
4. Open `http://127.0.0.1:8080` (or your reverse proxy URL) and complete the initial admin account setup.
