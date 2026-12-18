package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/saumyadip/fc-launcher/internal/servers"
	"github.com/saumyadip/fc-launcher/internal/vault"
)

func TestDB(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	if w, err := db.LocalVault(ctx); err != nil || w != nil {
		t.Fatalf("fresh db must have no vault: %v %v", w, err)
	}
	_, w, _ := vault.New("pw")
	if err := db.SaveLocalVault(ctx, w); err != nil {
		t.Fatal(err)
	}
	got, err := db.LocalVault(ctx)
	if err != nil || got == nil || string(got.Salt) != string(w.Salt) {
		t.Fatalf("vault round trip: %v", err)
	}

	if err := db.AddAccountServer(ctx, AccountServer{Name: "mine", URL: "https://a.example"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := db.AccountServers(ctx); len(l) != 1 || l[0].Name != "mine" {
		t.Fatalf("account servers: %+v", l)
	}

	st := db.LocalServers()
	r := servers.Record{ID: "abc", Name: "web", Host: "h", Port: 22, Username: "u", Auth: servers.AuthKey, SecretEnc: []byte{1, 2, 3}}
	if err := st.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	r.Fingerprint = "SHA256:xyz"
	if err := st.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	l, _ := st.List(ctx)
	if len(l) != 1 || l[0].Fingerprint != "SHA256:xyz" || l[0].Auth != servers.AuthKey {
		t.Fatalf("servers: %+v", l)
	}
	if err := db.ResetLocal(ctx); err != nil {
		t.Fatal(err)
	}
	if w, _ := db.LocalVault(ctx); w != nil {
		t.Fatal("reset must delete the vault")
	}
	if l, _ := st.List(ctx); len(l) != 0 {
		t.Fatal("reset must delete local servers")
	}
	if err := db.AddAccountServer(ctx, AccountServer{Name: "mine", URL: "https://a.example"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := db.AccountServers(ctx); len(l) != 1 {
		t.Fatal("reset must not touch account servers")
	}
	if err := st.Save(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, "abc"); err != nil {
		t.Fatal(err)
	}
	if l, _ := st.List(ctx); len(l) != 0 {
		t.Fatal("delete failed")
	}
}
