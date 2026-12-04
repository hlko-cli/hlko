# fc-launcher

A terminal UI that logs in to a Firecracker host over SSH, creates a microVM with the
resources you choose, and drops you into a shell inside it using the host as an SSH jump server.

```
┌──────────────┐  ssh (password)   ┌────────────────────┐  direct-tcpip   ┌──────────────┐
│ your machine │ ────────────────▶ │ Firecracker host   │ ──────────────▶ │ microVM      │
│ fc-launcher  │   key-auth over the jump channel          │ 172.16.x.2   │
└──────────────┘ ────────────────────────────────────────────────────────▶ └──────────────┘
```

## Flow

1. Prompt for **username**, **server IP** (`ip` or `ip:port`) and **password**; connect (host key is trusted on first use and stored in `~/.config/fc-launcher/known_hosts`).
2. Read host limits (CPUs, `MemAvailable`, free disk) and prompt for **RAM**, **disk**, **CPU cores**. Values must be ≥ the minimum and ≤ what the host has.
3. Generate an ed25519 key pair **locally** (`~/.local/share/fc-launcher/keys/<vm-id>/`, mode 0600).
4. On the host (via `sudo` unless you log in as root): copy the base rootfs, grow it to the requested size, write the public key into `/root/.ssh/authorized_keys` of the microVM disk, create a tap device with a private /30, and start Firecracker.
5. Wait for the microVM's sshd by dialing through the host, authenticate with the generated key, and open an interactive shell.
6. When the shell exits: reopen it, destroy the VM (stops Firecracker, removes tap/NAT/disk and the local key), or quit leaving it running. A plain `ssh -J` command for reconnecting is shown.

## Host requirements (the VM you log in to)

- Linux with `/dev/kvm` (nested virtualization if the host is itself a VM)
- `firecracker` binary (default `/usr/local/bin/firecracker`, see `--firecracker-bin`)
- Tools: `ip`, `mount`, `e2fsck`, `resize2fs`, `flock`, `iptables` (optional, for NAT), `bash`
- Under the base dir (default `/var/lib/fc-launcher`, see `--base-dir`):
  - `vmlinux` – a Firecracker-compatible guest kernel with `CONFIG_IP_PNP` (the VM IP is set via the kernel `ip=` boot arg)
  - `rootfs.ext4` – an ext4 root filesystem with **sshd installed and enabled** and root key login allowed (`PermitRootLogin prohibit-password`)
- The login user must be root or have `sudo` (the login password is used for `sudo -S`)

## Build & run

```sh
make tidy      # resolves dependencies, writes go.sum (needs network once)
make test
make build     # → bin/fc-launcher
./bin/fc-launcher
```

Flags: `--base-dir`, `--firecracker-bin`, `--boot-timeout`, `--version`. Logs go to `~/.local/share/fc-launcher/fc-launcher.log` (never the terminal, never secrets). Linux/macOS only.

## Layout

```
cmd/fc-launcher/        entrypoint, flags, wiring
internal/config/        defaults + validation
internal/logging/       file logger (slog)
internal/keygen/        ed25519 key generation
internal/sshx/          ssh client, TOFU host keys, jump hop, interactive shell
internal/firecracker/   Spec/limits validation, Manager, embedded provision.sh / destroy.sh
internal/tui/           Bubble Tea model, forms, commands, views
```

## Security notes

- Host keys: trust-on-first-use; a changed key is rejected.
- The microVM's host key is not pinned (new VM, private /30, reached only through the authenticated host connection).
- The password is held in memory only and is sent to `sudo` over stdin, never on a command line.
- Firecracker runs without the jailer in this version; use it for local/dev VMs.
- All remote arguments are shell-quoted and VM IDs are validated (`fc-xxxxxx`) in Go and in the scripts.
