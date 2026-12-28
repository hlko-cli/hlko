// Package sshx wraps golang.org/x/crypto/ssh with the pieces this app needs:
// password or key login with fingerprint-pinned host keys, remote command
// execution, and a jump (direct-tcpip) hop to the microVM.
package sshx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Credentials identify the SSH login.
type Credentials struct {
	Host        string
	Port        int
	User        string
	Password    string // used when KeyPEM is empty
	KeyPEM      []byte // private key; takes precedence over Password
	Fingerprint string // trusted host key, "SHA256:..."; empty means unknown
}

// HostKeyError reports a host key that is not trusted yet (Known empty) or
// that differs from the trusted fingerprint (Known set).
type HostKeyError struct {
	Host        string
	Fingerprint string // what the server presented
	Known       string // what was trusted before, if anything
}

func (e *HostKeyError) Error() string {
	if e.Known == "" {
		return fmt.Sprintf("host key of %s is not trusted yet (%s)", e.Host, e.Fingerprint)
	}
	return fmt.Sprintf("host key of %s changed: expected %s, got %s (possible MITM)", e.Host, e.Known, e.Fingerprint)
}

// Client is an authenticated SSH connection to a server.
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
		return fmt.Sprintf("command failed: %v (the command printed no output)", e.Err)
	}
	return fmt.Sprintf("command failed: %v\n%s", e.Err, out)
}

func (e *CommandError) Unwrap() error { return e.Err }

// Dial connects and authenticates. The server's host key must match
// c.Fingerprint; otherwise a *HostKeyError is returned so the caller can ask
// the user whether to trust it. Cancelling ctx stops the wait immediately.
func Dial(ctx context.Context, c Credentials, timeout time.Duration) (*Client, error) {
	auth, err := authMethods(c)
	if err != nil {
		return nil, err
	}
	var hkErr *HostKeyError
	cfg := &ssh.ClientConfig{
		User: c.User,
		Auth: auth,
		HostKeyCallback: func(hostname string, _ net.Addr, key ssh.PublicKey) error {
			got := ssh.FingerprintSHA256(key)
			if c.Fingerprint != "" && got == c.Fingerprint {
				return nil
			}
			hkErr = &HostKeyError{Host: hostname, Fingerprint: got, Known: c.Fingerprint}
			return hkErr
		},
		Timeout: timeout,
	}
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	d := net.Dialer{Timeout: timeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	_ = nc.SetDeadline(time.Now().Add(timeout)) // bound the handshake

	// Run the handshake in the background so that cancelling ctx (the user
	// pressing esc twice while connecting) stops the wait at once.
	type handshake struct {
		sc    ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
		err   error
	}
	done := make(chan handshake, 1)
	go func() {
		sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
		done <- handshake{sc, chans, reqs, err}
	}()
	var hs handshake
	select {
	case <-ctx.Done():
		nc.Close()
		go func() { // a handshake that finished anyway must not leak its connection
			if h := <-done; h.err == nil {
				h.sc.Close()
			}
		}()
		return nil, ctx.Err()
	case hs = <-done:
	}
	if hs.err != nil {
		nc.Close()
		if hkErr != nil {
			return nil, hkErr
		}
		return nil, fmt.Errorf("ssh handshake with %s: %w", addr, hs.err)
	}
	_ = nc.SetDeadline(time.Time{})
	return &Client{conn: ssh.NewClient(hs.sc, hs.chans, hs.reqs)}, nil
}

// Dial opens a direct-tcpip channel through the host to addr.
func (c *Client) Dial(network, addr string) (net.Conn, error) { return c.conn.Dial(network, addr) }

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
			return stdout.String(), &CommandError{
				Stderr: strings.TrimSpace(stderr.String()),
				Stdout: strings.TrimSpace(stdout.String()),
				Err:    err,
			}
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
