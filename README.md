# HLKO : Hybrid LLM & Kernel Orchestrator

A terminal app (Go + Bubble Tea) for managing SSH servers and Firecracker microVMs on them.
One static binary: `hlko`.

```
main menu ─┬─ <your hlko-server> ─ log in (username + password + authenticator code) ─┐
           ├─ Add Server  (adds an hlko-server address to this list)                  ├─ saved SSH servers ─ connect
           └─ Local Mode ─ master password (local SQLite) ────────────────────────────┘        │
                                                         ┌──────────────────────────────────────┤
                                                    Main Server (terminal)            Firecracker (microVMs)
```

## Build

```sh
make deps          # adds modernc.org/sqlite (pure Go, no CGO) and writes go.sum
make test
make build         # → bin/hlko
./bin/hlko
```

Needs Go 1.25+. Flags: `--base-dir`, `--firecracker-bin`, `--boot-timeout`, `--version`.
`hlko install [-dir ... -force]` installs Firecracker, the guest kernel and an Ubuntu OS template on the machine it runs on (root); HLKO uses it to install on a server.

## Keys

- **esc** only ever goes **back**. It never closes the app. While something is loading (for example connecting to a server that is down), press esc **twice** to cancel the wait.
- **ctrl+c** is the only key that closes the app. (Inside a shell, ctrl+c goes to the remote shell as usual; type `exit` to come back.)
- ↑/↓ (or j/k) select, enter confirms, tab moves between form fields, ←/→ change a choice.

## The two ways to store servers

- **hlko-server** (the account server, see the `hlko-server` project): one account with username, password and an authenticator app. Choose **Add Server**, enter its `https://` address (for example the Cloudflare tunnel address), then select it in the main menu to log in. New accounts are created on that server with `sudo hlko-server --login`, not from here. `d` on a server in the main menu removes it from the list; `l` logs out; `p` changes the password.
- **Local Mode**: saved servers are kept in a local SQLite database, encrypted with a master password (at least 6 characters). If you forget it, `ctrl+r` on the unlock screen resets it, which deletes everything saved under the old one.

## Security model

- A random 256-bit **vault key** encrypts SSH passwords/private keys with AES-256-GCM (bound to the record id).
- The vault key is stored only **wrapped** by a key derived from your password with Argon2id. Changing the password re-wraps the vault key; credentials are not re-encrypted.
- Encryption and decryption happen on this machine, for both local storage and the account server (which only stores ciphertext).
- Session cookies live only in memory and are dropped at exit (the app also signs out). HLKO refuses a server that signs you in without asking for the authenticator code.
- SSH goes directly from this machine to your server. Host keys are pinned per saved server by SHA-256 fingerprint; an unknown key asks you, a changed key is refused.

## Firecracker

Everything runs over the SSH connection; no agent is needed. OS templates live in `<base>/templates/<name>/rootfs.d` (base dir default `/var/lib/fc-launcher`); each microVM's ext4 disk is **built at exactly the size you enter** (down to the template's minimum, which is shown). microVMs can be created, started, stopped, restarted and destroyed; destroying removes the disk, tap device, NAT rule and the local key. If Firecracker, the kernel or a template is missing, press `i` on the dashboard to install them (the server must have the same CPU architecture as this machine).

Data lives in `~/.local/share/hlko/` (moved there automatically from the old `fc-launcher` folder).

## Layout

```
cmd/hlko/               entrypoint, flags, `install` subcommand
internal/vault/         Argon2id + AES-256-GCM envelope encryption
internal/storage/       local SQLite (account servers, local vault, local SSH servers)
internal/servers/       saved-server model, validation, credential encryption
internal/api/           hlko-server HTTPS client (sign-in, vault, saved servers)
internal/sshx/          SSH client, fingerprint pinning, jump hop, interactive shell
internal/firecracker/   microVM manager + embedded provision/control/destroy scripts
internal/installer/     Firecracker / kernel / Ubuntu template installer
internal/tui/           Bubble Tea screens
```

Not implemented yet (the architecture leaves room): folder sync, LLM sharing over SSH tunnels, multi-user collaboration, shared microVMs/terminals.
