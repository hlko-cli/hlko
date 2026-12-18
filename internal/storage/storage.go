// Package storage is the local SQLite database: saved account servers, the
// local-mode vault (wrapped key only) and local-mode SSH servers (credentials
// encrypted by the servers package before they reach this layer).
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver (no CGO)

	"github.com/saumyadip/fc-launcher/internal/servers"
	"github.com/saumyadip/fc-launcher/internal/vault"
)

// AccountServer is a self-hosted account server the user added.
type AccountServer struct {
	Name string
	URL  string
}

// DB is the local database.
type DB struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS account_servers (
	url  TEXT PRIMARY KEY,
	name TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS local_vault (
	id      INTEGER PRIMARY KEY CHECK (id = 1),
	wrapped TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS ssh_servers (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	host        TEXT NOT NULL,
	port        INTEGER NOT NULL,
	username    TEXT NOT NULL,
	auth        TEXT NOT NULL,
	fingerprint TEXT NOT NULL DEFAULT '',
	secret_enc  BLOB NOT NULL,
	created_at  INTEGER NOT NULL
);`

// Open opens (creating if needed) the database at path with mode 0600.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; avoids SQLITE_BUSY in a single-user app
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init database: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	return &DB{db: db}, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// ---- account servers ----

// AccountServers lists self-hosted account servers.
func (d *DB) AccountServers(ctx context.Context) ([]AccountServer, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT name, url FROM account_servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AccountServer
	for rows.Next() {
		var s AccountServer
		if err := rows.Scan(&s.Name, &s.URL); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// AddAccountServer saves (or renames) an account server.
func (d *DB) AddAccountServer(ctx context.Context, s AccountServer) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO account_servers (url, name) VALUES (?, ?) ON CONFLICT(url) DO UPDATE SET name = excluded.name`,
		s.URL, s.Name)
	return err
}

// DeleteAccountServer forgets an account server.
func (d *DB) DeleteAccountServer(ctx context.Context, url string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM account_servers WHERE url = ?`, url)
	return err
}

// ---- local vault ----

// LocalVault returns the local-mode wrapped vault key, or nil if none exists yet.
func (d *DB) LocalVault(ctx context.Context) (*vault.WrappedKey, error) {
	var raw string
	err := d.db.QueryRowContext(ctx, `SELECT wrapped FROM local_vault WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var w vault.WrappedKey
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		return nil, fmt.Errorf("corrupt local vault: %w", err)
	}
	return &w, nil
}

// SaveLocalVault stores the wrapped vault key (create or replace after a password change).
func (d *DB) SaveLocalVault(ctx context.Context, w vault.WrappedKey) error {
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = d.db.ExecContext(ctx,
		`INSERT INTO local_vault (id, wrapped) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET wrapped = excluded.wrapped`,
		string(raw))
	return err
}

// ResetLocal permanently deletes the local vault and every local-mode SSH
// server, in one transaction. Used when the master password is forgotten: the
// credentials cannot be decrypted without it, so they are removed.
func (d *DB) ResetLocal(ctx context.Context) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.ExecContext(ctx, `DELETE FROM ssh_servers`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM local_vault`); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- local SSH servers ----

// LocalServers returns the servers.Store backed by this database.
func (d *DB) LocalServers() servers.Store { return localStore{d} }

type localStore struct{ d *DB }

func (s localStore) List(ctx context.Context) ([]servers.Record, error) {
	rows, err := s.d.db.QueryContext(ctx,
		`SELECT id, name, host, port, username, auth, fingerprint, secret_enc FROM ssh_servers ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []servers.Record
	for rows.Next() {
		var r servers.Record
		var auth string
		if err := rows.Scan(&r.ID, &r.Name, &r.Host, &r.Port, &r.Username, &auth, &r.Fingerprint, &r.SecretEnc); err != nil {
			return nil, err
		}
		r.Auth = servers.AuthMethod(auth)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s localStore) Save(ctx context.Context, r servers.Record) error {
	_, err := s.d.db.ExecContext(ctx, `
INSERT INTO ssh_servers (id, name, host, port, username, auth, fingerprint, secret_enc, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET name = excluded.name, host = excluded.host, port = excluded.port,
	username = excluded.username, auth = excluded.auth, fingerprint = excluded.fingerprint,
	secret_enc = excluded.secret_enc`,
		r.ID, r.Name, r.Host, r.Port, r.Username, string(r.Auth), r.Fingerprint, r.SecretEnc, time.Now().Unix())
	return err
}

func (s localStore) Delete(ctx context.Context, id string) error {
	_, err := s.d.db.ExecContext(ctx, `DELETE FROM ssh_servers WHERE id = ?`, id)
	return err
}
