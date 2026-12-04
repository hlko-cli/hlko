package tui

import (
	"context"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/fc-launcher/internal/sshx"
)

// shellCmd adapts the interactive microVM shell to Bubble Tea's ExecCommand,
// so the TUI releases the terminal while the shell runs and restores it after.
type shellCmd struct {
	ctx    context.Context
	guest  *ssh.Client
	label  string
	stdin  io.Reader
	stdout io.Writer
}

func (s *shellCmd) SetStdin(r io.Reader)  { s.stdin = r }
func (s *shellCmd) SetStdout(w io.Writer) { s.stdout = w }
func (s *shellCmd) SetStderr(io.Writer)   {}

func (s *shellCmd) Run() error {
	in, ok := s.stdin.(*os.File)
	if !ok {
		in = os.Stdin
	}
	out, ok := s.stdout.(*os.File)
	if !ok {
		out = os.Stdout
	}
	fmt.Fprintf(out, "Connected to microVM %s. Type 'exit' (or Ctrl-D) to return to the launcher.\n", s.label)
	return sshx.Interactive(s.ctx, s.guest, in, out)
}
