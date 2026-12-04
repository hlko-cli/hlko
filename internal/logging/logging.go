// Package logging builds the file logger. The TUI owns the terminal, so logs
// never go to stdout/stderr. Secrets (passwords, private keys) are never logged.
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// New opens (appending) the log file at path and returns a logger and a close func.
func New(path string) (*slog.Logger, func() error, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("open log file: %w", err)
	}
	h := slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo})
	return slog.New(h), f.Close, nil
}
