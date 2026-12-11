// Package vault implements client-side two-key envelope encryption.
//
// A random 256-bit vault key encrypts the sensitive fields (SSH passwords and
// private keys) with AES-256-GCM. The vault key itself is stored only in
// wrapped form: encrypted with a key-encryption key (KEK) derived from the
// user's password with Argon2id. Changing the password re-wraps the vault key
// and leaves all encrypted credentials untouched.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
)

const keyLen = 32

// ErrWrongPassword is returned when the vault key cannot be unwrapped.
var ErrWrongPassword = errors.New("wrong password")

var wrapAAD = []byte("fc-launcher/vault-key/v1")

// Params are the Argon2id cost parameters, stored with the wrapped key so they
// can be raised later without breaking existing vaults.
type Params struct {
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memoryKiB"`
	Threads   uint8  `json:"threads"`
}

// DefaultParams follow the Argon2id RFC 9106 "second recommended" profile.
var DefaultParams = Params{Time: 3, MemoryKiB: 64 * 1024, Threads: 4}

// WrappedKey is the vault key encrypted under a password-derived KEK. It
// contains no secret and can be stored locally or on an account server.
type WrappedKey struct {
	Version    int    `json:"v"`
	KDF        string `json:"kdf"`
	Params     Params `json:"params"`
	Salt       []byte `json:"salt"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
}

// New creates a random vault key and returns it with its wrapped form.
func New(password string) (key []byte, w WrappedKey, err error) {
	key = make([]byte, keyLen)
	if _, err = rand.Read(key); err != nil {
		return nil, WrappedKey{}, err
	}
	w, err = wrap(password, key, DefaultParams)
	if err != nil {
		Zero(key)
		return nil, WrappedKey{}, err
	}
	return key, w, nil
}

// Unwrap recovers the vault key using the password.
func Unwrap(password string, w WrappedKey) ([]byte, error) {
	if w.Version != 1 || w.KDF != "argon2id" {
		return nil, fmt.Errorf("unsupported vault format (version %d, kdf %q)", w.Version, w.KDF)
	}
	// Parameters come from storage (possibly a remote server): bound them so a
	// hostile server cannot make the client allocate unbounded memory.
	p := w.Params
	if p.Time < 1 || p.Time > 10 || p.MemoryKiB < 8 || p.MemoryKiB > 1<<20 || p.Threads < 1 || len(w.Salt) < 16 {
		return nil, errors.New("vault parameters out of range")
	}
	kek := argon2.IDKey([]byte(password), w.Salt, p.Time, p.MemoryKiB, p.Threads, keyLen)
	defer Zero(kek)
	aead, err := newGCM(kek)
	if err != nil {
		return nil, err
	}
	key, err := aead.Open(nil, w.Nonce, w.Ciphertext, wrapAAD)
	if err != nil {
		return nil, ErrWrongPassword
	}
	return key, nil
}

// Rewrap unwraps with the old password and wraps the same vault key with the
// new one (fresh salt and nonce).
func Rewrap(oldPassword, newPassword string, w WrappedKey) (key []byte, nw WrappedKey, err error) {
	key, err = Unwrap(oldPassword, w)
	if err != nil {
		return nil, WrappedKey{}, err
	}
	nw, err = wrap(newPassword, key, DefaultParams)
	if err != nil {
		Zero(key)
		return nil, WrappedKey{}, err
	}
	return key, nw, nil
}

func wrap(password string, key []byte, p Params) (WrappedKey, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return WrappedKey{}, err
	}
	kek := argon2.IDKey([]byte(password), salt, p.Time, p.MemoryKiB, p.Threads, keyLen)
	defer Zero(kek)
	aead, err := newGCM(kek)
	if err != nil {
		return WrappedKey{}, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return WrappedKey{}, err
	}
	return WrappedKey{
		Version: 1, KDF: "argon2id", Params: p, Salt: salt, Nonce: nonce,
		Ciphertext: aead.Seal(nil, nonce, key, wrapAAD),
	}, nil
}

// Seal encrypts plaintext with the vault key (AES-256-GCM). The output is
// nonce || ciphertext. aad binds the ciphertext to its context (e.g. a record id).
func Seal(key, plaintext, aad []byte) ([]byte, error) {
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plaintext, aad), nil
}

// Open decrypts the output of Seal.
func Open(key, blob, aad []byte) ([]byte, error) {
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(blob) < aead.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := blob[:aead.NonceSize()], blob[aead.NonceSize():]
	pt, err := aead.Open(nil, nonce, ct, aad)
	if err != nil {
		return nil, errors.New("decryption failed (corrupted data or wrong key)")
	}
	return pt, nil
}

// Zero overwrites b.
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != keyLen {
		return nil, errors.New("key must be 256 bits")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
