#!/usr/bin/env bash
# Stop a Firecracker microVM and remove its tap device, NAT rule and disk.
# Args: VM_ID BASE_DIR. Must run as root. Idempotent.
set -uo pipefail

VM_ID=$1 BASE_DIR=$2
[[ $VM_ID =~ ^fc-[a-f0-9]{6}$ ]] || { echo "invalid VM id" >&2; exit 2; }
VM_DIR="$BASE_DIR/vms/$VM_ID"
[ -d "$VM_DIR" ] || exit 0

if [ -f "$VM_DIR/firecracker.pid" ]; then
  pid=$(cat "$VM_DIR/firecracker.pid")
  if [ -r "/proc/$pid/cmdline" ] && tr '\0' ' ' < "/proc/$pid/cmdline" | grep -q "$VM_DIR"; then
    kill "$pid" 2>/dev/null || true
    for _ in $(seq 1 20); do kill -0 "$pid" 2>/dev/null || break; sleep 0.25; done
    kill -9 "$pid" 2>/dev/null || true
  fi
fi

if IDX=$(cat "$VM_DIR/index" 2>/dev/null) && [[ $IDX =~ ^[0-9]+$ ]]; then
  OFF=$((IDX * 4)); O3=$((OFF / 256)); O4=$((OFF % 256))
  if command -v iptables >/dev/null; then
    iptables -t nat -D POSTROUTING -s "172.16.$O3.$O4/30" -j MASQUERADE 2>/dev/null
  fi
  ip link del "fc$IDX" 2>/dev/null
fi

rm -rf "$VM_DIR"
exit 0
