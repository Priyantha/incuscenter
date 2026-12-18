#!/usr/bin/env bash
# IncusCenter 3-Node Real IncusOS (Immutable) Cluster Acceptance Lab
# Spins up 3 isolated nested-KVM IncusOS VMs (icos-lab-node1..3) with vTPM 2.0
# on a dedicated bridge (icoslab0: 10.239.98.0/24) and forms a real 3-node
# immutable IncusOS Dqlite cluster purely via mTLS REST API (zero SSH).
#
# Usage:
#   sudo bash scripts/lab-3node-incusos.sh up      # Download IncusOS stable ISO, seed, install & cluster
#   sudo bash scripts/lab-3node-incusos.sh status  # Show IncusOS cluster members & /os/1.0 status
#   sudo bash scripts/lab-3node-incusos.sh down    # Cleanly remove all 3 IncusOS VMs, ISO volume, bridge & UFW rules

set -euo pipefail
exec </dev/null

NET_NAME="icoslab0"
SUBNET_PREFIX="10.239.98"
POOL_NAME="${LAB_STORAGE_POOL:-local}"
ISO_VOL="incusos-lab-iso"
WORK_DIR="/var/lib/incuscenter-incusos-lab"
NODES=(icos-lab-node1 icos-lab-node2 icos-lab-node3)
IPS=("${SUBNET_PREFIX}.11" "${SUBNET_PREFIX}.12" "${SUBNET_PREFIX}.13")

ACTION="${1:-status}"

require_root() {
  if [ "$(id -u)" -ne 0 ]; then
    echo "ERROR: Run with sudo (e.g. sudo bash $0 up)" >&2
    exit 1
  fi
}

mtls_curl() {
  local method="$1"
  local url="$2"
  local data="${3:-}"
  if [ -n "$data" ]; then
    curl -k -sS --max-time 20 \
      --cert "${WORK_DIR}/client.crt" \
      --key "${WORK_DIR}/client.key" \
      -X "$method" -H "Content-Type: application/json" \
      -d "$data" "$url"
  else
    curl -k -sS --max-time 20 \
      --cert "${WORK_DIR}/client.crt" \
      --key "${WORK_DIR}/client.key" \
      -X "$method" "$url"
  fi
}

wait_incusos_api() {
  local name="$1"
  local ip="$2"
  echo "  Waiting for IncusOS auto-install, reboot & mTLS API on ${name} (https://${ip}:8443)..."
  for i in $(seq 1 180); do
    if resp="$(mtls_curl GET "https://${ip}:8443/1.0" 2>/dev/null)" && echo "$resp" | grep -q '"auth":"trusted"'; then
      echo "  -> ${name} (${ip}) is UP and mTLS-trusted! (after $((i*3))s)"
      return 0
    fi
    sleep 3
  done
  echo "ERROR: Timed out waiting for IncusOS mTLS API on ${name} (${ip}:8443)" >&2
  return 1
}

wait_operation() {
  local ip="$1"
  local op_url="$2"
  for _ in $(seq 1 90); do
    st="$(mtls_curl GET "https://${ip}:8443${op_url}" | jq -r '.metadata.status // empty' 2>/dev/null || true)"
    case "$st" in
      Success) return 0 ;;
      Failure|Cancelled)
        echo "ERROR: Operation ${op_url} on ${ip} failed: $(mtls_curl GET "https://${ip}:8443${op_url}")" >&2
        return 1
        ;;
    esac
    sleep 2
  done
  echo "ERROR: Timed out waiting for operation ${op_url} on ${ip}" >&2
  return 1
}

prepare_seeded_iso() {
  mkdir -p "$WORK_DIR"
  if [ ! -f "${WORK_DIR}/client.crt" ] || [ ! -f "${WORK_DIR}/client.key" ]; then
    echo "==> Generating mTLS client certificate for IncusOS lab..."
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
      -keyout "${WORK_DIR}/client.key" \
      -out "${WORK_DIR}/client.crt" \
      -days 30 -subj "/CN=incuscenter-incusos-lab" 2>/dev/null
    chmod 600 "${WORK_DIR}/client.key"
  fi

  if incus storage volume list "$POOL_NAME" -f csv -c n | grep -qx "$ISO_VOL"; then
    echo "  Seeded IncusOS ISO volume '${ISO_VOL}' already imported on pool '${POOL_NAME}'."
    return 0
  fi

  echo "==> Discovering latest stable x86_64 IncusOS ISO from images.linuxcontainers.org/os/index.json..."
  local meta
  meta="$(curl -fsSL https://images.linuxcontainers.org/os/index.json | jq -r '
    (.updates[] | select(.channels | index("stable")) | {
      version: .version,
      file: (.files[] | select(.architecture=="x86_64" and .type=="image-iso") | .filename)
    }) | "\(.version) \(.file)"
  ' | head -n 1)"
  local ver file url
  ver="$(echo "$meta" | awk '{print $1}')"
  file="$(echo "$meta" | awk '{print $2}')"
  if [ -z "$ver" ] || [ -z "$file" ]; then
    echo "ERROR: Could not resolve stable x86_64 IncusOS ISO from index.json" >&2
    exit 1
  fi
  url="https://images.linuxcontainers.org/os/${ver}/${file}"
  local raw_iso="${WORK_DIR}/IncusOS_${ver}.iso"
  if [ ! -f "$raw_iso" ]; then
    echo "==> Downloading IncusOS ${ver} (${url})..."
    curl -fL --progress-bar "$url" -o "${raw_iso}.gz"
    gunzip -f "${raw_iso}.gz"
  fi

  echo "==> Building IncusOS installation seed (install.yaml, applications.yaml, incus.yaml)..."
  local seed_dir="${WORK_DIR}/seed"
  rm -rf "$seed_dir" && mkdir -p "$seed_dir"

  cat > "${seed_dir}/install.yaml" <<'EOF'
version: "1"
force_install: true
force_reboot: true
EOF

  cat > "${seed_dir}/applications.yaml" <<'EOF'
version: "1"
applications:
  - name: incus
EOF

  # Indent PEM certificate for YAML block scalar
  {
    echo 'version: "1"'
    echo 'apply_defaults: true'
    echo 'preseed:'
    echo '  certificates:'
    echo '    - name: incuscenter-incusos-lab'
    echo '      type: client'
    echo '      certificate: |'
    sed 's/^/        /' "${WORK_DIR}/client.crt"
  } > "${seed_dir}/incus.yaml"

  tar -cf "${WORK_DIR}/seed.tar" -C "$seed_dir" install.yaml applications.yaml incus.yaml

  local seeded_iso="${WORK_DIR}/IncusOS_${ver}_seeded.iso"
  cp "$raw_iso" "$seeded_iso"
  # Official IncusOS seed partition offset = 2148532224 bytes = 2049 MiB (see flasher-tool injectSeedIntoImage)
  dd if="${WORK_DIR}/seed.tar" of="$seeded_iso" bs=1M seek=2049 conv=notrunc status=none

  echo "==> Importing seeded IncusOS ISO into pool '${POOL_NAME}' as '${ISO_VOL}'..."
  incus storage volume import "$POOL_NAME" "$seeded_iso" "$ISO_VOL" --type=iso
}

cmd_up() {
  require_root
  echo "==> 1. Creating isolated IncusOS lab bridge ${NET_NAME} (${SUBNET_PREFIX}.1/24)..."
  if ! incus network show "$NET_NAME" >/dev/null 2>&1; then
    incus network create "$NET_NAME" \
      ipv4.address="${SUBNET_PREFIX}.1/24" \
      ipv4.nat=true \
      ipv6.address=none
  fi
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
    echo "  UFW is active — allowing DHCP/DNS/forwarding on ${NET_NAME}..."
    ufw allow in on "$NET_NAME" to any port 67 proto udp comment "incuscenter-incusos-lab" >/dev/null || true
    ufw allow in on "$NET_NAME" to any port 53 comment "incuscenter-incusos-lab" >/dev/null || true
    ufw route allow in on "$NET_NAME" comment "incuscenter-incusos-lab" >/dev/null || true
  fi

  prepare_seeded_iso

  echo "==> 2. Creating 3 nested-KVM IncusOS VMs with vTPM 2.0 on pool '${POOL_NAME}'..."
  for i in 0 1 2; do
    vm="${NODES[$i]}"
    ip="${IPS[$i]}"
    if ! incus info "$vm" >/dev/null 2>&1; then
      incus init --empty --vm "$vm" \
        -s "$POOL_NAME" \
        -n "$NET_NAME" \
        -c limits.cpu=4 \
        -c limits.memory=4GiB \
        -c security.secureboot=false \
        -d root,size=55GiB
      incus config device set "$vm" root boot.priority=10
      incus config device set "$vm" eth0 ipv4.address="$ip"
      incus config device add "$vm" vtpm tpm
      incus config device add "$vm" boot-media disk pool="$POOL_NAME" source="$ISO_VOL" boot.priority=5
      incus start "$vm"
    else
      echo "  ${vm} already exists — ensuring it is started..."
      incus start "$vm" >/dev/null 2>&1 || true
    fi
  done

  echo "==> 3. Waiting for all 3 IncusOS nodes to finish auto-install & expose mTLS :8443..."
  for i in 0 1 2; do
    wait_incusos_api "${NODES[$i]}" "${IPS[$i]}"
  done

  echo "==> 4. Detaching installer ISO (boot-media) from all 3 IncusOS VMs..."
  for vm in "${NODES[@]}"; do
    if incus config device show "$vm" | grep -q "^boot-media:"; then
      incus config device remove "$vm" boot-media || true
    fi
  done

  echo "==> 5. Forming 3-node IncusOS Dqlite cluster via mTLS REST API..."
  local leader_ip="${IPS[0]}"
  local leader_name="${NODES[0]}"
  local cl_enabled
  cl_enabled="$(mtls_curl GET "https://${leader_ip}:8443/1.0/cluster" | jq -r '.metadata.enabled // false')"
  if [ "$cl_enabled" != "true" ]; then
    echo "  Enabling cluster on ${leader_name} (${leader_ip}:8443)..."
    # Set cluster.https_address first
    mtls_curl PATCH "https://${leader_ip}:8443/1.0" \
      "{\"config\":{\"cluster.https_address\":\"${leader_ip}:8443\",\"core.https_address\":\":8443\"}}" >/dev/null
    op="$(mtls_curl PUT "https://${leader_ip}:8443/1.0/cluster" \
      "{\"server_name\":\"${leader_name}\",\"enabled\":true}" | jq -r '.operation // empty')"
    [ -n "$op" ] && wait_operation "$leader_ip" "$op"
  fi

  local leader_cert
  leader_cert="$(mtls_curl GET "https://${leader_ip}:8443/1.0" | jq -r '.metadata.environment.certificate')"

  for i in 1 2; do
    vm="${NODES[$i]}"
    ip="${IPS[$i]}"
    if ! mtls_curl GET "https://${leader_ip}:8443/1.0/cluster/members" | grep -q "/1.0/cluster/members/${vm}"; then
      echo "  Joining ${vm} (${ip}) into IncusOS cluster..."
      mtls_curl PATCH "https://${ip}:8443/1.0" \
        "{\"config\":{\"cluster.https_address\":\"${ip}:8443\",\"core.https_address\":\":8443\"}}" >/dev/null
      # Request join token from leader
      tok_op="$(mtls_curl POST "https://${leader_ip}:8443/1.0/cluster/members" "{\"server_name\":\"${vm}\"}")"
      secret="$(echo "$tok_op" | jq -r '.metadata.metadata.secret // empty')"
      fp="$(echo "$tok_op" | jq -r '.metadata.metadata.fingerprint // empty')"
      token="$(jq -nc --arg sn "$vm" --arg fp "$fp" --arg addr "${leader_ip}:8443" --arg sec "$secret" \
        '{server_name:$sn, fingerprint:$fp, addresses:[$addr], secret:$sec}' | base64 -w0)"
      join_payload="$(jq -nc \
        --arg sn "$vm" \
        --arg sa "${ip}:8443" \
        --arg ca "${leader_ip}:8443" \
        --arg cert "$leader_cert" \
        --arg tok "$token" \
        '{server_name:$sn, enabled:true, server_address:$sa, cluster_address:$ca, cluster_certificate:$cert, cluster_token:$tok, member_config:[]}')"
      op="$(mtls_curl PUT "https://${ip}:8443/1.0/cluster" "$join_payload" | jq -r '.operation // empty')"
      [ -n "$op" ] && wait_operation "$ip" "$op"
    fi
  done

  echo ""
  cmd_status
}

cmd_status() {
  echo "=== 3-Node IncusOS Acceptance Lab Status ==="
  incus list "^icos-lab-node" -f compact || true
  echo ""
  if [ -f "${WORK_DIR}/client.crt" ]; then
    echo "=== IncusOS /os/1.0 Identity (${NODES[0]}) ==="
    mtls_curl GET "https://${IPS[0]}:8443/os/1.0" | jq '.metadata // .' 2>/dev/null || true
    echo ""
    echo "=== IncusOS Cluster Members ==="
    mtls_curl GET "https://${IPS[0]}:8443/1.0/cluster/members?recursion=1" | jq -r '.metadata[] | "\(.server_name)\t\(.url)\t\(.status)\t\(.roles | join(","))"' 2>/dev/null || true
    echo ""
    echo "Client cert: ${WORK_DIR}/client.crt"
    echo "Client key:  ${WORK_DIR}/client.key"
    echo "Endpoints:   https://${IPS[0]}:8443, https://${IPS[1]}:8443, https://${IPS[2]}:8443"
  fi
}

cmd_down() {
  require_root
  echo "==> Tearing down 3-node IncusOS Acceptance Lab..."
  for vm in "${NODES[@]}"; do
    if incus info "$vm" >/dev/null 2>&1; then
      incus delete -f "$vm"
    fi
  done
  if incus storage volume list "$POOL_NAME" -f csv -c n | grep -qx "$ISO_VOL"; then
    incus storage volume delete "$POOL_NAME" "$ISO_VOL"
  fi
  if incus network show "$NET_NAME" >/dev/null 2>&1; then
    incus network delete "$NET_NAME"
  fi
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
    ufw delete allow in on "$NET_NAME" to any port 67 proto udp >/dev/null 2>&1 || true
    ufw delete allow in on "$NET_NAME" to any port 53 >/dev/null 2>&1 || true
    ufw route delete allow in on "$NET_NAME" >/dev/null 2>&1 || true
  fi
  echo "==> IncusOS lab completely removed. Production workloads and iclab0 untouched."
}

case "$ACTION" in
  up) cmd_up ;;
  status) cmd_status ;;
  down) cmd_down ;;
  *)
    echo "Usage: $0 {up|status|down}" >&2
    exit 1
    ;;
esac
