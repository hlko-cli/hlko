package servers

import (
	"context"
	"testing"

	"github.com/saumyadip/fc-launcher/internal/vault"
)

type memStore struct{ m map[string]Record }

func (s *memStore) List(context.Context) ([]Record, error) {
	var out []Record
	for _, r := range s.m {
		out = append(out, r)
	}
	return out, nil
}
func (s *memStore) Save(_ context.Context, r Record) error { s.m[r.ID] = r; return nil }
func (s *memStore) Delete(_ context.Context, id string) error {
	delete(s.m, id)
	return nil
}

func TestServiceEncryptsAndKeepsSecretOnEdit(t *testing.T) {
	key, _, _ := vault.New("pw")
	st := &memStore{m: map[string]Record{}}
	svc := NewService(st, key)
	ctx := context.Background()

	rec, err := svc.Save(ctx, Server{Record: Record{Name: "web", Host: "10.0.0.5", Port: 22, Username: "ubuntu", Auth: AuthPassword}, Secret: "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if string(st.m[rec.ID].SecretEnc) == "hunter2" || len(st.m[rec.ID].SecretEnc) == 0 {
		t.Fatal("stored secret must be ciphertext")
	}
	got, err := svc.Open(rec)
	if err != nil || got.Secret != "hunter2" {
		t.Fatalf("open: %v %q", err, got.Secret)
	}

	// Edit without a new secret keeps the old ciphertext.
	rec.Name = "web-2"
	rec2, err := svc.Save(ctx, Server{Record: rec})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Open(rec2); got.Secret != "hunter2" {
		t.Fatal("secret lost on edit")
	}
	if _, err := svc.Save(ctx, Server{Record: Record{Name: "x", Host: "h", Port: 22, Username: "u", Auth: AuthKey}}); err == nil {
		t.Fatal("new server without a secret must be rejected")
	}
	if err := Validate(Record{Name: "x", Host: "h", Port: 0, Username: "u", Auth: AuthKey}); err == nil {
		t.Fatal("port 0 must be rejected")
	}
}
