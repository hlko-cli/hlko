// Command hlko (HLKO: Hybrid LLM & Kernel Orchestrator) is a terminal
// application for managing SSH servers and Firecracker microVMs on them. Saved
// servers live in a local encrypted vault (Local Mode) or on an hlko-server;
// credentials are encrypted client-side.
//
// Keys: esc goes back; ctrl+c is the only key that closes the application.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/saumyadip/hlko/internal/config"
	"github.com/saumyadip/hlko/internal/installer"
	"github.com/saumyadip/hlko/internal/logging"
	"github.com/saumyadip/hlko/internal/storage"
	"github.com/saumyadip/hlko/internal/tui"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() { os.Exit(run()) }

func run() int {
	if len(os.Args) > 1 && os.Args[1] == "install" {
		return runInstall(os.Args[2:])
	}
	cfg, err := config.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}

	var showVersion bool
	flag.StringVar(&cfg.BaseDir, "base-dir", cfg.BaseDir, "directory on the SSH server holding vmlinux, OS templates and per-VM state")
	flag.StringVar(&cfg.FirecrackerBin, "firecracker-bin", cfg.FirecrackerBin, "path to the firecracker binary on the SSH server")
	flag.DurationVar(&cfg.BootTimeout, "boot-timeout", cfg.BootTimeout, "how long to wait for the microVM's sshd")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.Parse()

	if showVersion {
		fmt.Println("hlko", version)
		return 0
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		return 2
	}
	if err := config.MigrateLegacy(cfg); err != nil {
		fmt.Fprintln(os.Stderr, "warning: could not move data from the old fc-launcher folder:", err)
	}

	log, closeLog, err := logging.New(cfg.LogPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer closeLog()
	log.Info("starting", "version", version)

	db, err := storage.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer db.Close()

	// Ctrl+C reaches the TUI as a key press (raw mode); SIGTERM still stops the program cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()

	prog := tea.NewProgram(tui.New(ctx, cfg, log, db), tea.WithAltScreen(), tea.WithContext(ctx))
	if _, err := prog.Run(); err != nil {
		log.Error("program exited with error", "err", err)
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

// runInstall implements `hlko install`: it installs Firecracker, the guest
// kernel and an Ubuntu OS template on this machine. Needs root.
func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	var o installer.Options
	var verbose bool
	fs.StringVar(&o.Dir, "dir", "/var/lib/fc-launcher", "state directory")
	fs.StringVar(&o.BinDir, "bin-dir", "/usr/local/bin", "where firecracker and jailer are installed")
	fs.StringVar(&o.FCVersion, "fc-version", "", "Firecracker release tag, e.g. v1.13.1 (default: latest)")
	fs.StringVar(&o.KernelSeries, "kernel-series", "", "guest kernel series, e.g. 6.1 (default: newest)")
	fs.StringVar(&o.UbuntuRelease, "ubuntu-release", "", "Ubuntu codename, e.g. noble (default: latest LTS)")
	fs.StringVar(&o.Components, "components", "firecracker,kernel,rootfs", "comma separated subset of: firecracker,kernel,rootfs")
	fs.BoolVar(&o.Force, "force", false, "reinstall, or add another OS template, even if already present")
	fs.BoolVar(&verbose, "v", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := installer.Run(ctx, o); err != nil {
		slog.Error("install failed", "err", err)
		return 1
	}
	return 0
}
