package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"api.example.com":        "https://api.example.com",
		"203.0.113.5:3000":       "https://203.0.113.5:3000",
		"https://a.example/":     "https://a.example",
		"http://localhost:3000":  "http://localhost:3000",
		"http://127.0.0.1:8080/": "http://127.0.0.1:8080",
	} {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "http://example.com", "ftp://x.y", "https://"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) should fail", bad)
		}
	}
}

func TestLoginRegisterAndTOTP(t *testing.T) {
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case pathUsernameAvailable:
			_, _ = w.Write([]byte(`{"available":` + map[bool]string{true: "true", false: "false"}[in["username"] != "taken"] + `}`))
		case pathSignInUsername:
			if in["username"] == "unfinished" { // session without a second factor
				_, _ = w.Write([]byte(`{"user":{}}`))
				return
			}
			_, _ = w.Write([]byte(`{"twoFactorRedirect":true}`))
		case pathTwoFactorEnable:
			_, _ = w.Write([]byte(`{"totpURI":"otpauth://totp/fc-launcher:u?secret=JBSWY3DPEHPK3PXP&issuer=fc-launcher","backupCodes":["aaaaa-bbbbb"]}`))
		case pathSignUp:
			if in["email"] != "newuser@users.fc-launcher.invalid" || in["username"] != "NewUser" {
				http.Error(w, `{"message":"bad sign-up body"}`, http.StatusBadRequest)
			}
		case pathSignOut, pathTwoFactorVerify, pathTwoFactorBackup:
		default:
			http.Error(w, `{"message":"nope"}`, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	if setup, err := c.LoginPassword(ctx, "alice", "pw"); err != nil || setup != nil {
		t.Fatalf("normal login must just ask for a code: %v %v", setup, err)
	}
	setup, err := c.LoginPassword(ctx, "unfinished", "pw")
	if err != nil || setup == nil || setup.Secret != "JBSWY3DPEHPK3PXP" || len(setup.BackupCodes) != 1 {
		t.Fatalf("unfinished account must start authenticator setup: %+v %v", setup, err)
	}
	if _, err := c.Register(ctx, "taken", "pw"); err == nil {
		t.Fatal("a taken username must be rejected")
	}
	if setup, err := c.Register(ctx, "NewUser", "pw"); err != nil || setup == nil {
		t.Fatalf("register: %+v %v", setup, err)
	}

	mu.Lock()
	hits = nil
	mu.Unlock()
	_ = c.VerifyTOTP(ctx, "123456")
	_ = c.VerifyTOTP(ctx, "aaaaa-bbbbb")
	mu.Lock()
	defer mu.Unlock()
	if len(hits) != 2 || hits[0] != pathTwoFactorVerify || hits[1] != pathTwoFactorBackup {
		t.Fatalf("code routing: %v", hits)
	}
}

func TestErrorMapping(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"nope"}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	c, _ := New(srv.URL)
	err := c.VerifyTOTP(context.Background(), "000000")
	if ae, ok := err.(*Error); !ok || ae.Status != 400 || ae.Message != "nope" {
		t.Fatalf("error mapping: %v", err)
	}
}
