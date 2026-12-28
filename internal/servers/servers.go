// Package servers models saved SSH servers and encrypts their credentials.
// Storage (local SQLite or the account server API) only ever sees Records,
// whose secret is ciphertext.
package servers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/saumyadip/hlko/internal/vault"
)

// AuthMethod is how HLKO authenticates to a saved server.
type AuthMethod string

const (
	AuthPassword AuthMethod = "password"
	AuthKey      AuthMethod = "key"
)

// Record is a saved SSH server as stored. SecretEnc is the password or the
// private key (PEM), encrypted with the vault key. The JSON names are the
// account server's wire format.
type Record struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Host        string     `json:"host"`
	Port        int        `json:"port"`
	Username    string     `json:"username"`
	Auth        AuthMethod `json:"auth"`
	Fingerprint string     `json:"fingerprint"` // SHA256:..., empty until first trusted
	SecretEnc   []byte     `json:"secretEnc"`
}

// Server is a Record with its secret decrypted. It lives in RAM only.
type Server struct {
	Record
	Secret string
}

// Store persists Records. Implementations: storage (SQLite) and api (account server).
type Store interface {
	List(ctx context.Context) ([]Record, error)
	Save(ctx context.Context, r Record) error
	Delete(ctx context.Context, id string) error
}

// Service adds encryption on top of a Store.
type Service struct {
	store Store
	key   []byte
}

// NewService returns a Service using vaultKey (not copied; the caller zeroes it on logout).
func NewService(store Store, vaultKey []byte) *Service { return &Service{store: store, key: vaultKey} }

// List returns the saved servers (secrets stay encrypted).
func (s *Service) List(ctx context.Context) ([]Record, error) { return s.store.List(ctx) }

// Delete removes a saved server.
func (s *Service) Delete(ctx context.Context, id string) error { return s.store.Delete(ctx, id) }

// Save validates and stores srv. A new server (empty ID) gets an ID. If
// srv.Secret is empty the existing ciphertext in srv.SecretEnc is kept (edit
// without retyping the secret); otherwise it is re-encrypted.
func (s *Service) Save(ctx context.Context, srv Server) (Record, error) {
	if err := Validate(srv.Record); err != nil {
		return Record{}, err
	}
	if srv.ID == "" {
		id, err := newID()
		if err != nil {
			return Record{}, err
		}
		srv.ID = id
	}
	if srv.Secret != "" {
		enc, err := vault.Seal(s.key, []byte(srv.Secret), []byte(srv.ID))
		if err != nil {
			return Record{}, err
		}
		srv.SecretEnc = enc
	}
	if len(srv.SecretEnc) == 0 {
		return Record{}, errors.New("a password or private key is required")
	}
	if err := s.store.Save(ctx, srv.Record); err != nil {
		return Record{}, err
	}
	return srv.Record, nil
}

// Open decrypts a record's secret.
func (s *Service) Open(r Record) (Server, error) {
	pt, err := vault.Open(s.key, r.SecretEnc, []byte(r.ID))
	if err != nil {
		return Server{}, fmt.Errorf("decrypt credentials for %q: %w", r.Name, err)
	}
	return Server{Record: r, Secret: string(pt)}, nil
}

// SetFingerprint stores a trusted host fingerprint for r.
func (s *Service) SetFingerprint(ctx context.Context, r Record, fp string) error {
	r.Fingerprint = fp
	return s.store.Save(ctx, r)
}

// Validate checks the non-secret fields.
func Validate(r Record) error {
	switch {
	case strings.TrimSpace(r.Name) == "":
		return errors.New("server name is required")
	case strings.TrimSpace(r.Host) == "" || strings.ContainsAny(r.Host, " /@"):
		return errors.New("host must be an IP address or hostname")
	case r.Port < 1 || r.Port > 65535:
		return errors.New("port must be between 1 and 65535")
	case strings.TrimSpace(r.Username) == "":
		return errors.New("username is required")
	case r.Auth != AuthPassword && r.Auth != AuthKey:
		return errors.New(`authentication must be "password" or "key"`)
	}
	return nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
