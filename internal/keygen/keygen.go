// Package keygen creates the ed25519 key pair used to log in to the microVM.
package keygen

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// KeyPair is a freshly generated key pair persisted on the local machine.
type KeyPair struct {
	PrivatePath   string
	PublicPath    string
	AuthorizedKey []byte // one authorized_keys line, newline terminated
	Signer        ssh.Signer
}

// Generate creates dir (0700) and writes id_ed25519 (0600) and id_ed25519.pub (0644).
// It refuses to overwrite existing keys.
func Generate(dir, comment string) (*KeyPair, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create key dir: %w", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("marshal public key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("create signer: %w", err)
	}

	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + comment + "\n"
	kp := &KeyPair{
		PrivatePath:   filepath.Join(dir, "id_ed25519"),
		PublicPath:    filepath.Join(dir, "id_ed25519.pub"),
		AuthorizedKey: []byte(line),
		Signer:        signer,
	}
	if err := writeNew(kp.PrivatePath, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	if err := writeNew(kp.PublicPath, kp.AuthorizedKey, 0o644); err != nil {
		_ = os.Remove(kp.PrivatePath)
		return nil, err
	}
	return kp, nil
}

// Load reads a key pair previously written by Generate.
func Load(dir string) (*KeyPair, error) {
	privPath := filepath.Join(dir, "id_ed25519")
	pubPath := privPath + ".pub"
	raw, err := os.ReadFile(privPath)
	if err != nil {
		return nil, fmt.Errorf("read private key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	pub, err := os.ReadFile(pubPath)
	if err != nil {
		return nil, fmt.Errorf("read public key: %w", err)
	}
	return &KeyPair{PrivatePath: privPath, PublicPath: pubPath, AuthorizedKey: pub, Signer: signer}, nil
}

func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	return f.Close()
}
