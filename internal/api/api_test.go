package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestLoginRequiresOTP(t *testing.T) {
	var sentOTP bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case pathSignIn:
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if strings.Contains(in["email"], "nootp") {
				_, _ = w.Write([]byte(`{"user":{}}`)) // server logs in without a second factor
				return
			}
			_, _ = w.Write([]byte(`{"twoFactorRedirect":true}`))
		case pathTwoFactorSend:
			sentOTP = true
		case pathSignOut:
		default:
			http.Error(w, `{"message":"nope"}`, http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.LoginPassword(context.Background(), "a@b.c", "pw"); err != nil || !sentOTP {
		t.Fatalf("expected OTP to be requested: %v sent=%v", err, sentOTP)
	}
	if err := c.LoginPassword(context.Background(), "nootp@b.c", "pw"); err == nil {
		t.Fatal("a server that skips the email code must be rejected")
	}
	err = c.VerifyEmail(context.Background(), "a@b.c", "123")
	if ae, ok := err.(*Error); !ok || ae.Status != 400 || ae.Message != "nope" {
		t.Fatalf("error mapping: %v", err)
	}
}
