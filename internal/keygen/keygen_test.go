package keygen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestGenerate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys", "fc-abc123")
	kp, err := Generate(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(kp.PrivatePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %v, want 0600", st.Mode().Perm())
	}
	if !strings.HasPrefix(string(kp.AuthorizedKey), "ssh-ed25519 ") {
		t.Fatalf("unexpected authorized key: %q", kp.AuthorizedKey)
	}
	raw, _ := os.ReadFile(kp.PrivatePath)
	if _, err := ssh.ParsePrivateKey(raw); err != nil {
		t.Fatalf("private key does not round-trip: %v", err)
	}
	if _, err := Generate(dir, "test"); err == nil {
		t.Fatal("expected refusal to overwrite existing keys")
	}
}

func TestLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k")
	kp, err := Generate(dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.AuthorizedKey) != string(kp.AuthorizedKey) {
		t.Fatal("authorized key mismatch after Load")
	}
	if _, err := Load(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing dir")
	}
}
