#!/usr/bin/env bash
# Start, stop or restart an existing Firecracker microVM (its disk is kept).
# Args: VM_ID ACTION(start|stop|restart) BASE_DIR FC_BIN. Must run as root.
set -Eeuo pipefail

VM_ID=$1 ACTION=$2 BASE_DIR=$3 FC_BIN=$4

log() { printf '[fc-launcher] %s\n' "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }
trap 'rc=$?; log "ERROR: command failed (exit $rc) at line $LINENO: $BASH_COMMAND"' ERR

[[ $VM_ID =~ ^fc-[a-f0-9]{6}$ ]] || die "invalid VM id"
VM_DIR="$BASE_DIR/vms/$VM_ID"
[ -d "$VM_DIR" ] || die "microVM $VM_ID not found"

running() {
  local pid
  pid=$(cat "$VM_DIR/firecracker.pid" 2>/dev/null || true)
  [ -n "$pid" ] && [ -r "/proc/$pid/cmdline" ] && tr '\0' ' ' < "/proc/$pid/cmdline" | grep -q "$VM_DIR"
}

do_stop() {
  if running; then
    local pid; pid=$(cat "$VM_DIR/firecracker.pid")
    log "stopping $VM_ID"
    kill "$pid" 2>/dev/null || true
    for _ in $(seq 1 20); do kill -0 "$pid" 2>/dev/null || break; sleep 0.25; done
    kill -9 "$pid" 2>/dev/null || true
  fi
  rm -f "$VM_DIR/api.sock"
}

do_start() {
  if running; then log "$VM_ID is already running"; return 0; fi
  [ -f "$VM_DIR/config.json" ] || die "missing $VM_DIR/config.json"
  local idx off o3 o4 tap host_ip subnet
  idx=$(cat "$VM_DIR/index")
  [[ $idx =~ ^[0-9]+$ ]] || die "invalid network slot '$idx'"
  off=$((idx * 4)); o3=$((off / 256)); o4=$((off % 256))
  host_ip="172.16.$o3.$((o4 + 1))"; subnet="172.16.$o3.$o4/30"; tap="fc$idx"
  # The tap and NAT rule disappear on host reboot; recreate them if needed.
  if ! ip link show "$tap" >/dev/null 2>&1; then
    log "recreating tap device $tap"
    ip tuntap add dev "$tap" mode tap
    ip addr add "$host_ip/30" dev "$tap"
    ip link set "$tap" up
  fi
  sysctl -qw net.ipv4.ip_forward=1 || true
  if command -v iptables >/dev/null; then
    iptables -t nat -C POSTROUTING -s "$subnet" -j MASQUERADE 2>/dev/null \
      || iptables -t nat -A POSTROUTING -s "$subnet" -j MASQUERADE || true
  fi
  rm -f "$VM_DIR/api.sock"
  log "starting firecracker for $VM_ID"
  nohup "$FC_BIN" --api-sock "$VM_DIR/api.sock" --config-file "$VM_DIR/config.json" \
    >>"$VM_DIR/firecracker.log" 2>&1 </dev/null &
  local pid=$!
  disown "$pid" 2>/dev/null || true
  echo "$pid" > "$VM_DIR/firecracker.pid"
  sleep 1
  kill -0 "$pid" 2>/dev/null || die "firecracker exited immediately: $(tail -n 5 "$VM_DIR/firecracker.log")"
}

case "$ACTION" in
  start)   do_start ;;
  stop)    do_stop ;;
  restart) do_stop; do_start ;;
  *)       die "unknown action '$ACTION'" ;;
esac
