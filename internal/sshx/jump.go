package sshx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

// GuestConfig describes the microVM hop.
type GuestConfig struct {
	Addr    string // ip:port as reachable FROM the host
	User    string
	Signer  ssh.Signer
	Timeout time.Duration // per-attempt handshake timeout
}

// DialFunc opens a connection to addr from the host's point of view: an SSH
// direct-tcpip channel for a remote host, a plain TCP dial for this machine.
type DialFunc func(network, addr string) (net.Conn, error)

// DialGuest opens a connection to the microVM through dial (for a remote host
// this is the equivalent of `ssh -J host guest`) and authenticates with the key.
//
// The microVM host key is not pinned: the VM is created seconds earlier, its
// address is a private /30 reachable only through the already-authenticated
// host connection, and its key is regenerated for every VM.
func DialGuest(ctx context.Context, dial DialFunc, g GuestConfig) (*ssh.Client, error) {
	conn, err := dial("tcp", g.Addr)
	if err != nil {
		return nil, fmt.Errorf("jump to %s: %w", g.Addr, err)
	}
	cfg := &ssh.ClientConfig{
		User:            g.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(g.Signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // #nosec G106 -- see doc comment
	}

	type result struct {
		cl  *ssh.Client
		err error
	}
	ch := make(chan result, 1)
	go func() {
		sc, chans, reqs, err := ssh.NewClientConn(conn, g.Addr, cfg)
		if err != nil {
			ch <- result{err: err}
			return
		}
		ch <- result{cl: ssh.NewClient(sc, chans, reqs)}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			conn.Close()
		}
		return r.cl, r.err
	case <-time.After(g.Timeout):
		conn.Close()
		return nil, errors.New("timed out during ssh handshake with microVM")
	case <-ctx.Done():
		conn.Close()
		return nil, ctx.Err()
	}
}

// WaitForGuest retries DialGuest until the microVM's sshd answers or total elapses.
func WaitForGuest(ctx context.Context, dial DialFunc, g GuestConfig, total time.Duration) (*ssh.Client, error) {
	deadline := time.NewTimer(total)
	defer deadline.Stop()
	var last error
	for {
		cl, err := DialGuest(ctx, dial, g)
		if err == nil {
			return cl, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("microVM did not accept SSH within %s: %w", total, last)
		case <-time.After(time.Second):
		}
	}
}
