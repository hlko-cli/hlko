// Package sshx wraps golang.org/x/crypto/ssh with the pieces this app needs:
// password login with trust-on-first-use host keys, remote command execution,
// and a jump (direct-tcpip) hop to the microVM.
package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Credentials identify the Firecracker host login.
type Credentials struct {
	Host     string
	Port     int
	User     string
	Password string // used when KeyPath is empty
	KeyPath  string // private key file (e.g. an EC2 .pem); takes precedence over Password
}

// Client is an authenticated SSH connection to the Firecracker host.
type Client struct {
	conn *ssh.Client
}

// CommandError is returned when a remote command exits non-zero. It carries
// the command's own output so the user sees what actually failed.
type CommandError struct {
	Stderr string
	Stdout string
	Err    error
}

func (e *CommandError) Error() string {
	out := e.Stderr
	if out == "" {
		out = e.Stdout // some tools report errors on stdout
	}
	if len(out) > 3000 {
		out = "…" + out[len(out)-3000:]
	}
	if out == "" {
		return fmt.Sprintf("remote command failed: %v (the command printed no output)", e.Err)
	}
	return fmt.Sprintf("remote command failed: %v\n%s", e.Err, out)
}

func (e *CommandError) Unwrap() error { return e.Err }

// Dial connects and authenticates to the host with a password.
func Dial(ctx context.Context, c Credentials, knownHostsPath string, timeout time.Duration) (*Client, error) {
	hostKey, err := tofuCallback(knownHostsPath)
	if err != nil {
		return nil, err
	}
	auth, err := authMethods(c)
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{
		User:            c.User,
		Auth:            auth,
		HostKeyCallback: hostKey,
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	d := net.Dialer{Timeout: timeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	_ = nc.SetDeadline(time.Now().Add(timeout)) // bound the handshake
	sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("ssh handshake with %s: %w", addr, err)
	}
	_ = nc.SetDeadline(time.Time{})
	return &Client{conn: ssh.NewClient(sc, chans, reqs)}, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Run executes cmd on the host and returns its stdout. stdin may be nil.
func (c *Client) Run(ctx context.Context, cmd string, stdin io.Reader) (string, error) {
	sess, err := c.conn.NewSession()
	if err != nil {
		return "", fmt.Errorf("open session: %w", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout, sess.Stderr = &stdout, &stderr
	if stdin != nil {
		sess.Stdin = stdin
	}

	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		_ = sess.Close()
		return "", ctx.Err()
	case err := <-done:
		if err != nil {
			return stdout.String(), &CommandError{Stderr: strings.TrimSpace(stderr.String()), Stdout: strings.TrimSpace(stdout.String()), Err: err}
		}
		return stdout.String(), nil
	}
}

// WriteFile writes data to path on the host with the given mode.
func (c *Client) WriteFile(ctx context.Context, path string, data []byte, mode os.FileMode) error {
	q := shellQuote(path)
	cmd := fmt.Sprintf("umask 077 && cat > %s && chmod %04o %s", q, mode.Perm(), q)
	_, err := c.Run(ctx, cmd, bytes.NewReader(data))
	return err
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// tofuCallback implements trust-on-first-use: unknown hosts are recorded in
// path; a changed key for a known host is rejected.
func tofuCallback(path string) (ssh.HostKeyCallback, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create known_hosts dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open known_hosts: %w", err)
	}
	f.Close()

	var mu sync.Mutex
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		mu.Lock()
		defer mu.Unlock()
		check, err := knownhosts.New(path)
		if err != nil {
			return err
		}
		err = check(hostname, remote, key)
		var ke *knownhosts.KeyError
		if !errors.As(err, &ke) {
			return err // nil (known & matching) or an unrelated error
		}
		if len(ke.Want) > 0 {
			return fmt.Errorf("host key for %s changed (possible MITM); if expected, remove its entry from %s", hostname, path)
		}
		kf, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer kf.Close()
		_, err = fmt.Fprintln(kf, knownhosts.Line([]string{hostname}, key))
		return err
	}, nil
}
