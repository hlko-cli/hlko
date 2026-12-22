// Package config holds runtime configuration and defaults.
package config

import (
	"errors"
	"os"
	"path/filepath"
	"time"
)

// GuestUser is the account inside the microVM that receives the generated
// public key. The base rootfs must permit key-based root login.
const GuestUser = "root"

const appName = "hlko"

// legacyAppName is the name data was stored under before the rename to HLKO.
const legacyAppName = "fc-launcher"

// Config is the application configuration.
type Config struct {
	// Remote (Firecracker host) settings.
	BaseDir        string // holds vmlinux, rootfs.ext4 and vms/<id>/
	FirecrackerBin string

	// SSH settings.
	DefaultSSHPort int // port used when the user types a bare IP
	GuestSSHPort   int // sshd port inside the microVM
	ConnectTimeout time.Duration
	BootTimeout    time.Duration

	// Local settings.
	DataDir string // generated keys live under DataDir/keys/<vm-id>/
	LogPath string
	DBPath  string // SQLite: account servers, local-mode vault and servers
}

// Default returns the default configuration.
func Default() (Config, error) {
	dataHome, err := xdgDir("XDG_DATA_HOME", ".local/share")
	if err != nil {
		return Config{}, err
	}
	dataDir := filepath.Join(dataHome, appName)
	return Config{
		BaseDir:        "/var/lib/fc-launcher",
		FirecrackerBin: "/usr/local/bin/firecracker",
		DefaultSSHPort: 22,
		GuestSSHPort:   22,
		ConnectTimeout: 15 * time.Second,
		BootTimeout:    60 * time.Second,
		DataDir:        dataDir,
		LogPath:        filepath.Join(dataDir, appName+".log"),
		DBPath:         filepath.Join(dataDir, appName+".db"),
	}, nil
}

// MigrateLegacy moves data stored by the old "fc-launcher" build (saved
// servers, vault, keys, log) to the HLKO data directory. It does nothing if
// the new directory already exists or there is no old one.
func MigrateLegacy(c Config) error {
	legacyDir := filepath.Join(filepath.Dir(c.DataDir), legacyAppName)
	if _, err := os.Stat(c.DataDir); err == nil {
		return nil
	}
	if _, err := os.Stat(legacyDir); err != nil {
		return nil
	}
	if err := os.Rename(legacyDir, c.DataDir); err != nil {
		return err
	}
	for _, suffix := range []string{".db", ".db-wal", ".db-shm", ".log"} {
		old := filepath.Join(c.DataDir, legacyAppName+suffix)
		if _, err := os.Stat(old); err == nil {
			if err := os.Rename(old, filepath.Join(c.DataDir, appName+suffix)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate reports configuration problems.
func (c Config) Validate() error {
	var errs []error
	if !filepath.IsAbs(c.BaseDir) {
		errs = append(errs, errors.New("base-dir must be an absolute path"))
	}
	if c.FirecrackerBin == "" {
		errs = append(errs, errors.New("firecracker-bin must not be empty"))
	}
	if c.BootTimeout <= 0 || c.ConnectTimeout <= 0 {
		errs = append(errs, errors.New("timeouts must be positive"))
	}
	return errors.Join(errs...)
}

func xdgDir(env, fallback string) (string, error) {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, fallback), nil
}
