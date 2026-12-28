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

func TestLoginRequiresSecondFactor(t *testing.T) {
	var mu sync.Mutex
	var hits []string
	var origins []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		hits = append(hits, r.URL.Path)
		origins = append(origins, r.Header.Get("Origin"))
		mu.Unlock()
		switch r.URL.Path {
		case pathSignInUsername:
			if in["username"] == "nofactor" { // a server that signs in without a second factor
				_, _ = w.Write([]byte(`{"user":{}}`))
				return
			}
			if in["password"] != "pw" {
				http.Error(w, `{"message":"Invalid username or password"}`, http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"twoFactorRedirect":true}`))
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

	if err := c.LoginPassword(ctx, "alice", "pw"); err != nil {
		t.Fatalf("normal login: %v", err)
	}
	if err := c.LoginPassword(ctx, "nofactor", "pw"); err == nil {
		t.Fatal("a server that skips the authenticator code must be refused")
	}
	err = c.LoginPassword(ctx, "alice", "wrong")
	if ae, ok := err.(*Error); !ok || ae.Status != 401 || ae.Message != "Invalid username or password" {
		t.Fatalf("error mapping: %v", err)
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
	for _, o := range origins {
		if o != srv.URL {
			t.Fatalf("Origin header = %q, want %q", o, srv.URL)
		}
	}
}
