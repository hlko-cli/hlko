package sshx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseSecret(t *testing.T) {
	dir := t.TempDir()
	pem := filepath.Join(dir, "for-firecracker.pem")
	if err := os.WriteFile(pem, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if pw, kp, err := ParseSecret("hunter2"); err != nil || pw != "hunter2" || kp != "" {
		t.Fatalf("password: got %q %q %v", pw, kp, err)
	}
	if pw, kp, err := ParseSecret(pem); err != nil || pw != "" || kp != pem {
		t.Fatalf("key path: got %q %q %v", pw, kp, err)
	}
	if _, _, err := ParseSecret(filepath.Join(dir, "missing.pem")); err == nil {
		t.Fatal("expected error for missing key file")
	}
	t.Setenv("HOME", dir)
	if _, kp, err := ParseSecret("~/for-firecracker.pem"); err != nil || kp != pem {
		t.Fatalf("~ expansion: got %q %v", kp, err)
	}
}

func TestLooksLikePath(t *testing.T) {
	for in, want := range map[string]bool{
		"hunter2": false, "/etc/key": true, "~/k.pem": true, "k.pem": true, "./k": true, "p@ss.word": false,
	} {
		if got := LooksLikePath(in); got != want {
			t.Errorf("LooksLikePath(%q) = %v, want %v", in, got, want)
		}
	}
}
