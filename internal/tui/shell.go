package tui

import (
	"context"
	"fmt"
	"io"
	"os"
)

// shellCmd adapts an interactive shell to Bubble Tea's ExecCommand, so the TUI
// releases the terminal while the shell runs and restores it after.
type shellCmd struct {
	ctx    context.Context
	run    func(ctx context.Context, in, out *os.File) error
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
	fmt.Fprintf(out, "Connected to %s. Type 'exit' (or Ctrl-D) to return to the launcher.\n", s.label)
	return s.run(s.ctx, in, out)
}
