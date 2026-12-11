package vault

import (
	"bytes"
	"errors"
	"testing"
)

func TestWrapUnwrapRewrap(t *testing.T) {
	key, w, err := New("old password")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Unwrap("old password", w)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unwrap: %v", err)
	}
	if _, err := Unwrap("nope", w); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: got %v", err)
	}

	key2, w2, err := Rewrap("old password", "new password", w)
	if err != nil || !bytes.Equal(key2, key) {
		t.Fatalf("rewrap: %v", err)
	}
	if _, err := Unwrap("old password", w2); !errors.Is(err, ErrWrongPassword) {
		t.Fatal("old password must stop working after rewrap")
	}
	if got, err := Unwrap("new password", w2); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("new password must unlock the same vault key: %v", err)
	}
	if bytes.Equal(w.Salt, w2.Salt) {
		t.Fatal("rewrap must use a fresh salt")
	}
}

func TestSealOpen(t *testing.T) {
	key, _, _ := New("pw")
	blob, err := Seal(key, []byte("secret"), []byte("id-1"))
	if err != nil {
		t.Fatal(err)
	}
	if pt, err := Open(key, blob, []byte("id-1")); err != nil || string(pt) != "secret" {
		t.Fatalf("open: %q %v", pt, err)
	}
	if _, err := Open(key, blob, []byte("id-2")); err == nil {
		t.Fatal("ciphertext must be bound to its aad")
	}
	blob[len(blob)-1] ^= 1
	if _, err := Open(key, blob, []byte("id-1")); err == nil {
		t.Fatal("tampered ciphertext must be rejected")
	}
}

func TestUnwrapRejectsHostileParams(t *testing.T) {
	_, w, _ := New("pw")
	w.Params.MemoryKiB = 1 << 30
	if _, err := Unwrap("pw", w); err == nil {
		t.Fatal("expected out-of-range parameters to be rejected")
	}
}
