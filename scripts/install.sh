#!/bin/sh
# IncusCenter One-Line Linux Installer / Upgrader / Uninstaller
# Usage:
#   Install:   curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh
#   Upgrade:   curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh -s -- --upgrade
#   Uninstall: curl -fsSL https://raw.githubusercontent.com/Priyantha/incuscenter/main/scripts/install.sh | sudo sh -s -- --uninstall

set -eu

REPO="Priyantha/incuscenter"
INSTALL_BIN="/usr/local/bin/incuscenter"
DATA_DIR="/var/lib/incuscenter"
CONF_DIR="/etc/incuscenter"
ENV_FILE="${CONF_DIR}/incuscenter.env"
SERVICE_FILE="/etc/systemd/system/incuscenter.service"
ACTION="install"
VERSION=""
BIND_ADDR="127.0.0.1:8080"
COOKIE_SECURE="false"

for arg in "$@"; do
  case "$arg" in
    --upgrade) ACTION="upgrade" ;;
    --uninstall) ACTION="uninstall" ;;
    --version=*) VERSION="${arg#*=}" ;;
    --bind=*) BIND_ADDR="${arg#*=}" ;;
    --cookie-secure) COOKIE_SECURE="true" ;;
  esac
done

if [ "$(id -u)" -ne 0 ]; then
  echo "ERROR: Please run this installer as root (e.g. with sudo)." >&2
  exit 1
fi

if [ "$ACTION" = "uninstall" ]; then
  echo "==> Stopping and removing IncusCenter service..."
  systemctl stop incuscenter 2>/dev/null || true
  systemctl disable incuscenter 2>/dev/null || true
  rm -f "$SERVICE_FILE" "$INSTALL_BIN" "${INSTALL_BIN}.bak"
  systemctl daemon-reload 2>/dev/null || true
  echo "==> Removed binary and systemd unit. Data preserved in ${DATA_DIR} and ${CONF_DIR}."
  exit 0
fi

# Detect architecture
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *) echo "ERROR: Unsupported architecture: ${ARCH}" >&2; exit 1 ;;
esac
ASSET="incuscenter-linux-${GOARCH}"

# Resolve release tag
if [ -z "$VERSION" ]; then
  VERSION="$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
fi
if [ -z "$VERSION" ]; then
  echo "ERROR: Could not resolve latest IncusCenter release from GitHub." >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
echo "==> Downloading IncusCenter ${VERSION} (${ASSET})..."
curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMP_DIR}/${ASSET}"
curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMP_DIR}/SHA256SUMS"

echo "==> Verifying SHA-256 checksum..."
(
  cd "$TMP_DIR"
  sed 's|  dist/|  |' SHA256SUMS | grep " ${ASSET}\$" | sha256sum -c -
)

if [ -f "$INSTALL_BIN" ]; then
  echo "==> Backing up existing binary to ${INSTALL_BIN}.bak..."
  cp -f "$INSTALL_BIN" "${INSTALL_BIN}.bak"
fi

if systemctl is-active --quiet incuscenter 2>/dev/null; then
  systemctl stop incuscenter
fi

install -m 0755 "${TMP_DIR}/${ASSET}" "$INSTALL_BIN"

if [ "$ACTION" = "install" ]; then
  if ! id -u incuscenter >/dev/null 2>&1; then
    useradd --system --home-dir "$DATA_DIR" --shell /usr/sbin/nologin incuscenter
  fi
  mkdir -p "$DATA_DIR" "$CONF_DIR"
  chown -R incuscenter:incuscenter "$DATA_DIR"
  chmod 0700 "$DATA_DIR"

  if [ ! -f "$ENV_FILE" ]; then
    MASTER_KEY="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
    cat > "$ENV_FILE" <<EOF
# Bind to loopback by default; place a TLS reverse proxy (Caddy/nginx) in front for remote access.
# Set INCUSCENTER_COOKIE_SECURE=true once your reverse proxy terminates HTTPS (browsers drop Secure cookies over plain HTTP).
INCUSCENTER_LISTEN=${BIND_ADDR}
INCUSCENTER_COOKIE_SECURE=${COOKIE_SECURE}
INCUSCENTER_DATA_DIR=${DATA_DIR}
INCUSCENTER_MASTER_KEY=${MASTER_KEY}
INCUSCENTER_DEMO=false
INCUSCENTER_DB_DRIVER=sqlite
EOF
    chown root:incuscenter "$ENV_FILE"
    chmod 0640 "$ENV_FILE"
  fi

  cat > "$SERVICE_FILE" <<EOF
[Unit]
Description=IncusCenter Multi-Host Management Plane
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=incuscenter
Group=incuscenter
EnvironmentFile=${ENV_FILE}
ExecStart=${INSTALL_BIN}
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
ProtectSystem=strict
# /usr/local/bin is writable only to support in-app OTA binary replacement.
# Remove /usr/local/bin from ReadWritePaths if you prefer upgrading exclusively via install.sh --upgrade.
ReadWritePaths=${DATA_DIR} /usr/local/bin

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable incuscenter
fi

systemctl start incuscenter
sleep 2
systemctl --no-pager status incuscenter | head -n 12 || true

echo ""
echo "==> IncusCenter ${VERSION} is installed and running on ${BIND_ADDR} (cookie_secure=${COOKIE_SECURE})!"
echo "    Local access via SSH tunnel: ssh -L 8080:127.0.0.1:8080 <user>@<server> -> http://127.0.0.1:8080"
echo "    Production HTTPS: place Caddy/nginx in front of http://${BIND_ADDR}, then set INCUSCENTER_COOKIE_SECURE=true in ${ENV_FILE} and restart incuscenter."
echo "    Config: ${ENV_FILE}"
