// Package api talks to an account server over HTTPS REST. Authentication uses
// the Better Auth endpoints (username + password, then a TOTP code from an
// authenticator app); the session lives only in this client's in-memory cookie jar.
//
// The Better Auth paths below are its documented defaults. The /api/vault and
// /api/servers endpoints are this app's own contract with the account server.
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
	pathSignUp            = "/api/auth/sign-up/email"
	pathUsernameAvailable = "/api/auth/is-username-available"
	pathSignInUsername    = "/api/auth/sign-in/username"
	pathTwoFactorEnable   = "/api/auth/two-factor/enable"
	pathTwoFactorVerify   = "/api/auth/two-factor/verify-totp"
	pathTwoFactorBackup   = "/api/auth/two-factor/verify-backup-code"
	pathSignOut           = "/api/auth/sign-out"
	pathChangePassword    = "/api/auth/change-password"
	pathVault             = "/api/vault"
	pathServers           = "/api/servers"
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

// NormalizeURL turns what the user typed (an IP, host:port or URL) into a base
// URL. HTTPS is the default and the only scheme allowed except for loopback
// development servers.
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
	req.Header.Set("User-Agent", "fc-launcher")
	// Better Auth rejects cookie-bearing requests without an Origin header.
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

// ---- registration and login (username + password + authenticator code) ----

// TOTPSetup is what the server returns when authenticator (TOTP) login is switched on.
type TOTPSetup struct {
	URI         string   // otpauth:// URI, shown as a QR code
	Secret      string   // base32 secret for manual entry
	BackupCodes []string // one-time codes for when the authenticator is lost
}

// placeholderEmail fills the email slot Better Auth requires. Accounts here
// have no email: this reserved, never-delivered address is derived from the
// username (the account server must not require email verification).
func placeholderEmail(username string) string {
	return strings.ToLower(username) + "@users.fc-launcher.invalid"
}

// UsernameAvailable asks whether a username is free (Better Auth username plugin).
func (c *Client) UsernameAvailable(ctx context.Context, username string) (bool, error) {
	var res struct {
		Available bool `json:"available"`
	}
	if err := c.do(ctx, http.MethodPost, pathUsernameAvailable, map[string]any{"username": username}, &res); err != nil {
		return false, err
	}
	return res.Available, nil
}

// Register creates an account and switches on authenticator login. The caller
// must show the returned setup and then confirm a code with VerifyTOTP.
func (c *Client) Register(ctx context.Context, username, password string) (*TOTPSetup, error) {
	if ok, err := c.UsernameAvailable(ctx, username); err == nil && !ok {
		return nil, errors.New("that username is already taken")
	}
	body := map[string]any{"email": placeholderEmail(username), "password": password, "name": username, "username": username}
	if err := c.do(ctx, http.MethodPost, pathSignUp, body, nil); err != nil {
		return nil, err
	}
	setup, err := c.EnableTOTP(ctx, password)
	if err != nil {
		_ = c.Logout(ctx)
		return nil, err
	}
	return setup, nil
}

// EnableTOTP starts authenticator setup for the signed-in account.
func (c *Client) EnableTOTP(ctx context.Context, password string) (*TOTPSetup, error) {
	var res struct {
		TotpURI     string   `json:"totpURI"`
		BackupCodes []string `json:"backupCodes"`
	}
	if err := c.do(ctx, http.MethodPost, pathTwoFactorEnable, map[string]any{"password": password, "issuer": "fc-launcher"}, &res); err != nil {
		return nil, err
	}
	secret := ""
	if u, err := url.Parse(res.TotpURI); err == nil {
		secret = u.Query().Get("secret")
	}
	if res.TotpURI == "" || secret == "" {
		return nil, errors.New("the account server did not return an authenticator secret")
	}
	return &TOTPSetup{URI: res.TotpURI, Secret: secret, BackupCodes: res.BackupCodes}, nil
}

// LoginPassword checks username and password. It returns nil when the server
// now wants a code from the authenticator app. If the account has no
// authenticator yet (an unfinished registration), the session is already open,
// so authenticator setup starts right away and its details are returned.
func (c *Client) LoginPassword(ctx context.Context, username, password string) (*TOTPSetup, error) {
	var res struct {
		TwoFactorRedirect bool `json:"twoFactorRedirect"`
	}
	if err := c.do(ctx, http.MethodPost, pathSignInUsername, map[string]any{"username": username, "password": password}, &res); err != nil {
		return nil, err
	}
	if res.TwoFactorRedirect {
		return nil, nil
	}
	setup, err := c.EnableTOTP(ctx, password)
	if err != nil {
		_ = c.Logout(ctx)
		return nil, fmt.Errorf("this account has no authenticator app yet, and setting one up failed: %w", err)
	}
	return setup, nil
}

// VerifyTOTP completes login (or confirms setup) with a 6-digit authenticator
// code. A backup code (it contains a dash) is accepted at login too.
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
