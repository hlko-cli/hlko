// Command fc-launcher is a terminal UI that logs in to a Firecracker host over
// SSH, provisions a microVM there, and drops you into a shell inside it using
// the host as an SSH jump server.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/logging"
	"github.com/saumyadip/fc-launcher/internal/tui"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() { os.Exit(run()) }

func run() int {
	cfg, err := config.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	var showVersion bool
	flag.StringVar(&cfg.BaseDir, "base-dir", cfg.BaseDir, "directory on the host holding vmlinux, rootfs.ext4 and per-VM state")
	flag.StringVar(&cfg.FirecrackerBin, "firecracker-bin", cfg.FirecrackerBin, "path to the firecracker binary on the host")
	flag.DurationVar(&cfg.BootTimeout, "boot-timeout", cfg.BootTimeout, "how long to wait for the microVM's sshd")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Println("fc-launcher", version)
		return 0
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		return 2
	}

	log, closeLog, err := logging.New(cfg.LogPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer closeLog()
	log.Info("starting", "version", version)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	prog := tea.NewProgram(tui.New(ctx, cfg, log), tea.WithAltScreen(), tea.WithContext(ctx))
	if _, err := prog.Run(); err != nil {
		log.Error("program exited with error", "err", err)
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}
