//go:build unix

package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/muesli/cancelreader"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

// Interactive runs an interactive login shell on cl, wired to the given
// terminal files, until the shell exits. The terminal is put in raw mode for
// the duration and window resizes are forwarded. Ctrl+C goes to the remote shell.
func Interactive(ctx context.Context, cl *ssh.Client, in, out *os.File) error {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("stdin is not a terminal")
	}
	w, h, err := term.GetSize(fd)
	if err != nil {
		return fmt.Errorf("terminal size: %w", err)
	}

	sess, err := cl.NewSession()
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}
	defer sess.Close()

	termName := os.Getenv("TERM")
	if termName == "" {
		termName = "xterm-256color"
	}
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := sess.RequestPty(termName, h, w, modes); err != nil {
		return fmt.Errorf("request pty: %w", err)
	}
	sess.Stdout, sess.Stderr = out, out
	stdin, err := sess.StdinPipe()
	if err != nil {
		return fmt.Errorf("stdin pipe: %w", err)
	}

	state, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("raw mode: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()

	// A cancelable reader lets us stop reading the keyboard the moment the
	// shell exits, so no keystroke is swallowed after we hand the TTY back.
	reader, err := cancelreader.NewReader(in)
	if err != nil {
		return fmt.Errorf("input reader: %w", err)
	}
	defer reader.Close()

	if err := sess.Shell(); err != nil {
		return fmt.Errorf("start shell: %w", err)
	}
	go func() { _, _ = io.Copy(stdin, reader) }()

	stop := make(chan struct{})
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	go func() {
		for {
			select {
			case <-winch:
				if w, h, err := term.GetSize(fd); err == nil {
					_ = sess.WindowChange(h, w)
				}
			case <-ctx.Done():
				_ = sess.Close()
				return
			case <-stop:
				return
			}
		}
	}()

	err = sess.Wait()
	close(stop)
	reader.Cancel()

	var exit *ssh.ExitError
	var missing *ssh.ExitMissingError
	if errors.As(err, &exit) || errors.As(err, &missing) {
		return nil // a non-zero exit from the user's shell is not an app error
	}
	return err
}

// Shell runs an interactive login shell on the host itself ("Main Server").
func (c *Client) Shell(ctx context.Context, in, out *os.File) error {
	return Interactive(ctx, c.conn, in, out)
}
