#!/usr/bin/env bash
# IncusCenter 3-Node Real Incus Cluster Acceptance Lab
# Spins up 3 isolated KVM VMs (ic-lab-node1..3) on a dedicated bridge (iclab0: 10.239.99.0/24)
# and forms a real 3-node Incus cluster without touching any production workloads.
#
# Usage:
#   sudo bash scripts/lab-3node-incus.sh up      # Create & form 3-node Incus cluster
#   sudo bash scripts/lab-3node-incus.sh status  # Show cluster members & connection info
#   sudo bash scripts/lab-3node-incus.sh down    # Cleanly remove all 3 lab VMs & iclab0

set -euo pipefail
exec </dev/null

NET_NAME="iclab0"
SUBNET_PREFIX="10.239.99"
POOL_NAME="${LAB_STORAGE_POOL:-local}"
IMAGE="${LAB_VM_IMAGE:-images:debian/13/cloud}"
NODES=(ic-lab-node1 ic-lab-node2 ic-lab-node3)
IPS=("${SUBNET_PREFIX}.11" "${SUBNET_PREFIX}.12" "${SUBNET_PREFIX}.13")
TRUST_PASS="incuscenter-lab-trust"

ACTION="${1:-status}"

require_root() {
  if [ "$(id -u)" -ne 0 ]; then
    echo "ERROR: Run with sudo (e.g. sudo bash $0 up)" >&2
    exit 1
  fi
}

wait_agent() {
  local vm="$1"
  echo "  Waiting for Incus agent & IPv4 inside ${vm}..."
  for _ in $(seq 1 60); do
    if incus exec "$vm" -- sh -c "ip -4 addr show | grep -q 'inet ${SUBNET_PREFIX}\.'" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  echo "ERROR: Timed out waiting for ${vm} agent/IPv4" >&2
  return 1
}

install_incus_on_node() {
  local vm="$1"
  echo "==> Installing Incus (Zabbly stable) inside ${vm}..."
  incus exec "$vm" -- bash -euxc '
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y -qq curl gnupg ca-certificates jq sqlite3 zfsutils-linux || apt-get install -y -qq curl gnupg ca-certificates jq sqlite3
    mkdir -p /etc/apt/keyrings
    curl -fsSL https://pkgs.zabbly.com/key.asc -o /etc/apt/keyrings/zabbly.asc
    . /etc/os-release
    cat > /etc/apt/sources.list.d/zabbly-incus-stable.sources <<EOF
Enabled: yes
Types: deb
URIs: https://pkgs.zabbly.com/incus/stable
Suites: ${VERSION_CODENAME}
Components: main
Architectures: $(dpkg --print-architecture)
Signed-By: /etc/apt/keyrings/zabbly.asc
EOF
    apt-get update -qq
    apt-get install -y -qq incus incus-client
    systemctl enable --now incus
  '
}

cmd_up() {
  require_root
  echo "==> 1. Creating isolated lab bridge ${NET_NAME} (${SUBNET_PREFIX}.1/24)..."
  if ! incus network show "$NET_NAME" </dev/null >/dev/null 2>&1; then
    incus network create "$NET_NAME" \
      ipv4.address="${SUBNET_PREFIX}.1/24" \
      ipv4.nat=true \
      ipv6.address=none </dev/null
  fi
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
    echo "  UFW is active — allowing DHCP/DNS/forwarding on ${NET_NAME}..."
    ufw allow in on "$NET_NAME" to any port 67 proto udp comment "incuscenter-lab" >/dev/null || true
    ufw allow in on "$NET_NAME" to any port 53 comment "incuscenter-lab" >/dev/null || true
    ufw route allow in on "$NET_NAME" comment "incuscenter-lab" >/dev/null || true
  fi

  echo "==> 2. Launching 3 nested-virtualization KVM VMs on pool '${POOL_NAME}'..."
  for i in 0 1 2; do
    vm="${NODES[$i]}"
    ip="${IPS[$i]}"
    if ! incus info "$vm" >/dev/null 2>&1; then
      incus init "$IMAGE" "$vm" --vm \
        -s "$POOL_NAME" \
        -n "$NET_NAME" \
        -c limits.cpu=4 \
        -c limits.memory=4GiB \
        -c security.secureboot=false \
        -d root,size=30GiB
      incus config device set "$vm" eth0 ipv4.address="$ip"
      incus start "$vm"
    else
      echo "  ${vm} already exists — ensuring it is started..."
      incus start "$vm" >/dev/null 2>&1 || true
    fi
  done

  for vm in "${NODES[@]}"; do
    wait_agent "$vm"
  done

  for vm in "${NODES[@]}"; do
    if ! incus exec "$vm" -- command -v incus >/dev/null 2>&1; then
      install_incus_on_node "$vm"
    fi
  done

  echo "==> 3. Bootstrapping 3-node Incus cluster on ${NODES[0]} (${IPS[0]}:8443)..."
  if ! incus exec "${NODES[0]}" -- incus cluster list >/dev/null 2>&1; then
    incus exec "${NODES[0]}" -- incus admin init --preseed <<EOF
config:
  core.https_address: ${IPS[0]}:8443
networks:
- name: incusbr0
  type: bridge
  config:
    ipv4.address: 10.240.1.1/24
    ipv4.nat: "true"
    ipv6.address: none
storage_pools:
- name: default
  driver: dir
profiles:
- name: default
  devices:
    eth0:
      name: eth0
      network: incusbr0
      type: nic
    root:
      path: /
      pool: default
      type: disk
cluster:
  server_name: ${NODES[0]}
  enabled: true
  server_address: ${IPS[0]}:8443
EOF
  fi

  for i in 1 2; do
    vm="${NODES[$i]}"
    ip="${IPS[$i]}"
    if ! incus exec "${NODES[0]}" -- incus cluster list -f csv | grep -q "^${vm},"; then
      echo "==> Joining ${vm} (${ip}) into the cluster..."
      TOKEN="$(incus exec "${NODES[0]}" -- incus cluster add "$vm" --quiet)"
      incus exec "$vm" -- incus admin init --preseed <<EOF
cluster:
  server_name: ${vm}
  enabled: true
  server_address: ${ip}:8443
  cluster_token: ${TOKEN}
EOF
    fi
  done

  echo "==> 4. Creating IncusCenter mTLS trust token on ${NODES[0]}..."
  incus exec "${NODES[0]}" -- incus config trust add incuscenter-lab || true

  echo ""
  cmd_status
}

cmd_status() {
  echo "=== 3-Node Incus Acceptance Lab Status ==="
  incus list "^ic-lab-node" -f compact || true
  echo ""
  if incus exec "${NODES[0]}" -- incus cluster list >/dev/null 2>&1; then
    echo "=== Cluster Members (inside ${NODES[0]}) ==="
    incus exec "${NODES[0]}" -- incus cluster list
    echo ""
    echo "Register in IncusCenter (Hosts & Connectors -> mTLS):"
    echo "  Endpoint: https://${IPS[0]}:8443"
    echo "  Nodes:    ${NODES[0]} (${IPS[0]}), ${NODES[1]} (${IPS[1]}), ${NODES[2]} (${IPS[2]})"
  fi
}

cmd_down() {
  require_root
  echo "==> Tearing down 3-node Incus Acceptance Lab..."
  for vm in "${NODES[@]}"; do
    if incus info "$vm" >/dev/null 2>&1; then
      incus delete -f "$vm"
    fi
  done
  if incus network show "$NET_NAME" >/dev/null 2>&1; then
    incus network delete "$NET_NAME"
  fi
  if command -v ufw >/dev/null 2>&1 && ufw status | grep -q "Status: active"; then
    ufw delete allow in on "$NET_NAME" to any port 67 proto udp >/dev/null 2>&1 || true
    ufw delete allow in on "$NET_NAME" to any port 53 >/dev/null 2>&1 || true
    ufw route delete allow in on "$NET_NAME" >/dev/null 2>&1 || true
  fi
  echo "==> Lab completely removed. Production workloads untouched."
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
