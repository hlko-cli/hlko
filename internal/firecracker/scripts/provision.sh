#!/usr/bin/env bash
# Provision and boot a Firecracker microVM. Must run as root.
# Args: VM_ID VCPUS MEM_MIB DISK_MIB PUBKEY_FILE BASE_DIR FC_BIN
# Prints FC_* key=value lines on stdout; all logging goes to stderr.
set -Eeuo pipefail

VM_ID=$1 VCPUS=$2 MEM_MIB=$3 DISK_MIB=$4 PUBKEY_FILE=$5 BASE_DIR=$6 FC_BIN=$7

log() { printf '[fc-launcher] %s\n' "$*" >&2; }
die() { log "ERROR: $*"; exit 1; }
# Report exactly which command failed (and where) for any unexpected error.
trap 'rc=$?; log "ERROR: command failed (exit $rc) at line $LINENO: $BASH_COMMAND"' ERR

[[ $VM_ID =~ ^fc-[a-f0-9]{6}$ ]] || die "invalid VM id"
for n in "$VCPUS" "$MEM_MIB" "$DISK_MIB"; do [[ $n =~ ^[0-9]+$ ]] || die "non-numeric resource value"; done

KERNEL="$BASE_DIR/vmlinux"
BASE_ROOTFS="$BASE_DIR/rootfs.ext4"
VM_DIR="$BASE_DIR/vms/$VM_ID"
MNT=""
TAP=""

cleanup() {
  local rc=$?
  if [ -n "$MNT" ]; then
    if mountpoint -q "$MNT"; then umount "$MNT" || true; fi
    rmdir "$MNT" 2>/dev/null || true
  fi
  if [ "$rc" -ne 0 ]; then
    log "provisioning failed; rolling back"
    if [ -n "$TAP" ]; then ip link del "$TAP" 2>/dev/null || true; fi
    rm -rf "$VM_DIR"
  fi
}
trap cleanup EXIT

# ---- preflight -------------------------------------------------------------
[ -e /dev/kvm ] || die "/dev/kvm not found (enable KVM / nested virtualization)"
{ [ -x "$FC_BIN" ] || command -v "$FC_BIN" >/dev/null; } || die "firecracker binary not found: $FC_BIN"
for t in ip mount umount cp truncate e2fsck resize2fs flock stat install; do
  command -v "$t" >/dev/null || die "missing tool: $t"
done
[ -f "$KERNEL" ] || die "kernel image missing: $KERNEL"
[ -f "$BASE_ROOTFS" ] || die "base rootfs missing: $BASE_ROOTFS"
base_mib=$(( ($(stat -c %s "$BASE_ROOTFS") + 1048575) / 1048576 ))
[ "$DISK_MIB" -ge "$base_mib" ] || die "disk (${DISK_MIB} MiB) is smaller than the base rootfs (${base_mib} MiB)"

# ---- allocate an index (tap device + /30 subnet) under a lock --------------
mkdir -p "$BASE_DIR/vms"
exec 9>"$BASE_DIR/.lock"
flock 9
IDX=-1
for i in $(seq 0 4095); do
  if ! ip link show "fc$i" >/dev/null 2>&1 && ! grep -qsx "$i" "$BASE_DIR"/vms/*/index; then
    IDX=$i
    break
  fi
done
[ "$IDX" -ge 0 ] || die "no free network slot"

OFF=$((IDX * 4)); O3=$((OFF / 256)); O4=$((OFF % 256))
HOST_IP="172.16.$O3.$((O4 + 1))"
GUEST_IP="172.16.$O3.$((O4 + 2))"
SUBNET="172.16.$O3.$O4/30"
TAP="fc$IDX"
MAC=$(printf 'AA:FC:%02X:%02X:%02X:%02X' 172 16 "$O3" $((O4 + 2)))

mkdir -p "$VM_DIR"
echo "$IDX" > "$VM_DIR/index"

# ---- disk: copy, grow, inject the public key -------------------------------
ROOTFS="$VM_DIR/rootfs.ext4"
log "creating ${DISK_MIB} MiB root disk"
cp --sparse=always "$BASE_ROOTFS" "$ROOTFS"
truncate -s "${DISK_MIB}M" "$ROOTFS"
e2fsck -fy "$ROOTFS" >/dev/null 2>&1 || [ $? -le 1 ] || die "filesystem check failed"
resize2fs "$ROOTFS" >/dev/null 2>&1 || die "resize2fs failed"

log "installing SSH public key"
MNT=$(mktemp -d)
mount -o loop "$ROOTFS" "$MNT"
install -d -m 700 -o 0 -g 0 "$MNT/root/.ssh"
install -m 600 -o 0 -g 0 "$PUBKEY_FILE" "$MNT/root/.ssh/authorized_keys"
echo "$VM_ID" > "$MNT/etc/hostname" 2>/dev/null || true
sync
umount "$MNT"
rmdir "$MNT"
MNT=""

# ---- network ---------------------------------------------------------------
log "creating tap device $TAP ($HOST_IP <-> $GUEST_IP)"
ip tuntap add dev "$TAP" mode tap
ip addr add "$HOST_IP/30" dev "$TAP"
ip link set "$TAP" up
sysctl -qw net.ipv4.ip_forward=1 || true
if command -v iptables >/dev/null; then
  iptables -t nat -C POSTROUTING -s "$SUBNET" -j MASQUERADE 2>/dev/null \
    || iptables -t nat -A POSTROUTING -s "$SUBNET" -j MASQUERADE || true
fi
exec 9>&-   # release the lock (and do not leak it into firecracker)

# ---- firecracker -----------------------------------------------------------
cat > "$VM_DIR/config.json" <<JSON
{
  "boot-source": {
    "kernel_image_path": "$KERNEL",
    "boot_args": "console=ttyS0 reboot=k panic=1 pci=off ip=$GUEST_IP::$HOST_IP:255.255.255.252:$VM_ID:eth0:off"
  },
  "drives": [
    { "drive_id": "rootfs", "path_on_host": "$ROOTFS", "is_root_device": true, "is_read_only": false }
  ],
  "network-interfaces": [
    { "iface_id": "eth0", "guest_mac": "$MAC", "host_dev_name": "$TAP" }
  ],
  "machine-config": { "vcpu_count": $VCPUS, "mem_size_mib": $MEM_MIB }
}
JSON

log "starting firecracker"
nohup "$FC_BIN" --api-sock "$VM_DIR/api.sock" --config-file "$VM_DIR/config.json" \
  >"$VM_DIR/firecracker.log" 2>&1 </dev/null &
FC_PID=$!
disown "$FC_PID" 2>/dev/null || true
echo "$FC_PID" > "$VM_DIR/firecracker.pid"
sleep 1
kill -0 "$FC_PID" 2>/dev/null || die "firecracker exited immediately: $(tail -n 5 "$VM_DIR/firecracker.log")"

trap - EXIT
cat <<OUT
FC_VM_ID=$VM_ID
FC_GUEST_IP=$GUEST_IP
FC_HOST_IP=$HOST_IP
FC_TAP=$TAP
FC_DIR=$VM_DIR
FC_PID=$FC_PID
OUT
