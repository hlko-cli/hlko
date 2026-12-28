// Package api talks to an account server (hlko-server) over HTTPS REST.
// Sign-in is username + password, then a code from an authenticator app; the
// session lives only in this client's in-memory cookie jar. The server has one
// account that is created on the server itself, so there is no registration here.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

// Endpoint paths.
const (
	pathSignInUsername  = "/api/auth/sign-in/username"
	pathTwoFactorVerify = "/api/auth/two-factor/verify-totp"
	pathTwoFactorBackup = "/api/auth/two-factor/verify-backup-code"
	pathSignOut         = "/api/auth/sign-out"
	pathChangePassword  = "/api/auth/change-password"
	pathVault           = "/api/vault"
	pathServers         = "/api/servers"
)

const maxBody = 4 << 20

// Error is a non-2xx response from the account server.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("account server returned HTTP %d", e.Status)
	}
	return fmt.Sprintf("account server: %s (HTTP %d)", e.Message, e.Status)
}

// Client is a session with one account server.
type Client struct {
	base *url.URL
	http *http.Client
}

// NormalizeURL turns what the user typed (a host, host:port or URL) into a
// base URL. HTTPS is the default and the only scheme allowed except for
// loopback development servers.
func NormalizeURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", errors.New("server address is empty")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid server address %q", s)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", errors.New("account servers must use HTTPS (plain http is only allowed for localhost)")
		}
	default:
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"), nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// New creates a client for the account server at rawURL.
func New(rawURL string) (*Client, error) {
	norm, err := NormalizeURL(rawURL)
	if err != nil {
		return nil, err
	}
	u, _ := url.Parse(norm)
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &Client{base: u, http: &http.Client{Timeout: 20 * time.Second, Jar: jar}}, nil
}

// do sends a JSON request and decodes a JSON response into out (may be nil).
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "hlko")
	// The server refuses writes whose Origin is not its own public address.
	req.Header.Set("Origin", c.base.Scheme+"://"+c.base.Host)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("reach account server: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		msg := e.Message
		if msg == "" {
			msg = e.Error
		}
		return &Error{Status: resp.StatusCode, Message: msg}
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("unexpected response from account server: %w", err)
		}
	}
	return nil
}

// LoginPassword checks username and password. The app requires a second
// factor, so a server that signs the user in without asking for the
// authenticator code is refused.
func (c *Client) LoginPassword(ctx context.Context, username, password string) error {
	var res struct {
		TwoFactorRedirect bool `json:"twoFactorRedirect"`
	}
	if err := c.do(ctx, http.MethodPost, pathSignInUsername, map[string]any{"username": username, "password": password}, &res); err != nil {
		return err
	}
	if !res.TwoFactorRedirect {
		_ = c.Logout(ctx)
		return errors.New("this account server did not ask for an authenticator code, which HLKO requires; refusing to continue")
	}
	return nil
}

// VerifyTOTP completes login with a 6-digit authenticator code. A backup code
// (it contains a dash) is accepted too.
func (c *Client) VerifyTOTP(ctx context.Context, code string) error {
	code = strings.TrimSpace(code)
	path := pathTwoFactorVerify
	if strings.Contains(code, "-") || len(code) > 8 {
		path = pathTwoFactorBackup
	}
	return c.do(ctx, http.MethodPost, path, map[string]any{"code": code, "trustDevice": false}, nil)
}

// Logout ends the session on the server and drops all cookies from memory.
func (c *Client) Logout(ctx context.Context) error {
	err := c.do(ctx, http.MethodPost, pathSignOut, map[string]any{}, nil)
	if jar, jerr := cookiejar.New(nil); jerr == nil {
		c.http.Jar = jar
	}
	return err
}

// ChangePassword changes the account password.
func (c *Client) ChangePassword(ctx context.Context, current, next string) error {
	return c.do(ctx, http.MethodPost, pathChangePassword,
		map[string]any{"currentPassword": current, "newPassword": next, "revokeOtherSessions": false}, nil)
}
