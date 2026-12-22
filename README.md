# HLKO : Hybrid LLM & Kernel Orchestrator

A terminal app (Go + Bubble Tea) for managing SSH servers and Firecracker microVMs on them.

```
main menu ─┬─ <saved account server> ─ log in (username + password + authenticator code) ─┐
           ├─ Add Server  (adds an account server to this list)                           ├─ saved SSH servers ─ connect
           └─ Local Mode ─ master password (local SQLite) ────────────────────────────────┘        │
                                                         ┌─────────────────────────────────────────┤
                                                    Main Server (terminal)              Firecracker (microVMs)
```

## Build

```sh
go get modernc.org/sqlite@latest            # pure-Go SQLite driver, no CGO
go get github.com/skip2/go-qrcode@latest    # QR code for the authenticator setup
go mod tidy
make test && make build   # builds bin/hlko
```

Flags: `--base-dir`, `--firecracker-bin`, `--boot-timeout`, `--version`.
`hlko install [-dir ... -force]` installs Firecracker, the guest kernel and an Ubuntu OS template on the machine it runs on (root). The launcher uses it to install on a server.

## Security model

- A random 256-bit **vault key** encrypts SSH passwords/private keys with AES-256-GCM (bound to the record id).
- The vault key is stored only **wrapped** by a KEK derived from your password with Argon2id. Changing the password re-wraps the vault key; credentials are not re-encrypted.
- Encryption and decryption happen on this machine, for both local storage (SQLite) and the account server.
- Session cookies live only in memory and are dropped at exit (the app also signs out). There is no vault recovery for an account. In Local Mode a forgotten master password (minimum 6 characters) can be reset, which deletes everything saved under the old one.
- SSH goes directly from this machine to your server. Host keys are pinned per saved server by SHA-256 fingerprint; an unknown key asks you, a changed key is refused.
- Accounts have no email: a unique username, a password and a TOTP authenticator app (scan a QR code or type the key; backup codes are shown once). Login always needs the authenticator code.

## Account server contract

Authentication uses Better Auth with the **username** and **two-factor (TOTP)** plugins, and email verification turned off: `/api/auth/sign-up/email` (the app sends a reserved placeholder address derived from the username, which is never used), `/api/auth/is-username-available`, `/api/auth/sign-in/username`, `/api/auth/two-factor/enable`, `/verify-totp` and `/verify-backup-code`, `/api/auth/change-password`, `/api/auth/sign-out`. An account whose authenticator setup was never finished is completed at its next login. Two endpoints are this app's own and must be implemented on the account server:

| Method | Path | Body / response |
|---|---|---|
| GET | `/api/vault` | `{"wrapped": {...}}` or 404 when none |
| PUT | `/api/vault` | `{"wrapped": {...}}` (the wrapped vault key) |
| GET | `/api/servers` | `{"servers": [Record]}` |
| PUT | `/api/servers/{id}` | a `Record` (upsert) |
| DELETE | `/api/servers/{id}` | |

A `Record` is `{id, name, host, port, username, auth, fingerprint, secretEnc}`; `secretEnc` is ciphertext. Changing a password calls change-password and then uploads the re-wrapped vault; these two calls are not atomic.

## Firecracker

Everything runs over the SSH connection; no agent is needed. OS templates live in `<base>/templates/<name>/rootfs.d`; each microVM's ext4 disk is built at exactly the size you enter (down to the template's minimum). microVMs can be created, started, stopped, restarted and destroyed; destroying removes the disk, tap device, NAT rule and the local key.

## Layout

```
cmd/hlko/               entrypoint (binary: hlko), flags, `install` subcommand
internal/vault/         Argon2id + AES-256-GCM envelope encryption
internal/storage/       local SQLite (account servers, local vault, local SSH servers)
internal/servers/       saved-server model, validation, credential encryption
internal/api/           account server HTTPS client (Better Auth + vault/servers endpoints)
internal/sshx/          SSH client, fingerprint pinning, jump hop, interactive shell
internal/firecracker/   microVM manager + embedded provision/control/destroy scripts
internal/installer/     Firecracker / kernel / Ubuntu template installer
internal/tui/           Bubble Tea screens
```

While connecting (or any other wait), press esc twice to cancel.

Data lives in `~/.local/share/hlko/` (it is moved there automatically from the old `fc-launcher` folder).

Not implemented yet (architecture leaves room): folder sync, LLM sharing over SSH tunnels, multi-user collaboration, shared microVMs/terminals.
