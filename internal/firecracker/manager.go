package firecracker

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/saumyadip/fc-launcher/internal/config"
)

//go:embed scripts/provision.sh
var provisionScript []byte

//go:embed scripts/destroy.sh
var destroyScript []byte

// Remote is the subset of sshx.Client the manager needs (also eases testing).
type Remote interface {
	Run(ctx context.Context, cmd string, stdin io.Reader) (string, error)
	WriteFile(ctx context.Context, path string, data []byte, mode os.FileMode) error
}

// Manager provisions microVMs on the host behind Remote.
type Manager struct {
	remote       Remote
	cfg          config.Config
	sudoPassword string
	log          *slog.Logger

	mu        sync.Mutex
	rootKnown bool
	isRoot    bool
}

// NewManager creates a Manager. sudoPassword is used (via sudo -S) when the
// login user is not root; it is never logged or placed on a command line.
func NewManager(r Remote, cfg config.Config, sudoPassword string, log *slog.Logger) *Manager {
	return &Manager{remote: r, cfg: cfg, sudoPassword: sudoPassword, log: log}
}

// Limits queries the host's CPU count, available RAM and free disk space.
func (m *Manager) Limits(ctx context.Context) (HostLimits, error) {
	cmd := fmt.Sprintf(
		`nproc; awk '/^MemAvailable:/{print int($2/1024)}' /proc/meminfo; `+
			`d=%s; while [ ! -d "$d" ]; do d=$(dirname "$d"); done; df -Pm "$d" | awk 'NR==2{print $4}'`,
		shQuote(m.cfg.BaseDir))
	out, err := m.remote.Run(ctx, cmd, nil)
	if err != nil {
		return HostLimits{}, fmt.Errorf("query host resources: %w", err)
	}
	f := strings.Fields(out)
	if len(f) != 3 {
		return HostLimits{}, fmt.Errorf("unexpected resource output: %q", out)
	}
	var n [3]int
	for i := range n {
		if n[i], err = strconv.Atoi(f[i]); err != nil {
			return HostLimits{}, fmt.Errorf("parse host resources %q: %w", out, err)
		}
	}
	return HostLimits{CPUs: n[0], MemMiB: n[1], DiskMiB: n[2]}, nil
}

// List returns the microVMs that exist on the host (running or not).
func (m *Manager) List(ctx context.Context) ([]Info, error) {
	cmd := fmt.Sprintf(`for d in %s/vms/fc-*/; do d=${d%%/}; [ -f "$d/index" ] || continue; `+
		`id=${d##*/}; idx=$(cat "$d/index"); pid=$(cat "$d/firecracker.pid" 2>/dev/null); `+
		`alive=0; [ -n "$pid" ] && [ -d "/proc/$pid" ] && alive=1; `+
		`v=$(sed -n 's/.*"vcpu_count": *\([0-9]*\).*/\1/p' "$d/config.json" 2>/dev/null); `+
		`mem=$(sed -n 's/.*"mem_size_mib": *\([0-9]*\).*/\1/p' "$d/config.json" 2>/dev/null); `+
		`dsk=$(( $(stat -c %%s "$d/rootfs.ext4" 2>/dev/null || echo 0) / 1048576 )); `+
		`echo "$id $idx $alive ${v:-0} ${mem:-0} $dsk"; done`, shQuote(m.cfg.BaseDir))
	out, err := m.remote.Run(ctx, cmd, nil)
	if err != nil {
		return nil, fmt.Errorf("list microVMs: %w", err)
	}
	return parseList(out, m.cfg.BaseDir), nil
}

// Provision creates and boots a microVM: copies and resizes the base rootfs,
// installs authorizedKey for root, creates a tap device and /30 network, and
// starts Firecracker. It returns once the VM process is running; the caller
// should wait for sshd separately.
func (m *Manager) Provision(ctx context.Context, id string, spec Spec, authorizedKey []byte) (*VM, error) {
	if !idPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid VM id %q", id)
	}
	tmp := "/tmp/fc-launcher-" + id
	script, keyFile := tmp+".sh", tmp+".pub"
	defer m.removeTemp(script, keyFile)

	if err := m.remote.WriteFile(ctx, script, provisionScript, 0o700); err != nil {
		return nil, fmt.Errorf("upload provisioner: %w", err)
	}
	if err := m.remote.WriteFile(ctx, keyFile, authorizedKey, 0o644); err != nil {
		return nil, fmt.Errorf("upload public key: %w", err)
	}

	argv := fmt.Sprintf("bash %s %s %d %d %d %s %s %s",
		shQuote(script), shQuote(id), spec.VCPUs, spec.MemMiB, spec.DiskMiB,
		shQuote(keyFile), shQuote(m.cfg.BaseDir), shQuote(m.cfg.FirecrackerBin))
	cmd, stdin, err := m.elevate(ctx, argv)
	if err != nil {
		return nil, err
	}
	m.log.Info("provisioning microVM", "id", id, "vcpus", spec.VCPUs, "mem_mib", spec.MemMiB, "disk_mib", spec.DiskMiB)
	out, err := m.remote.Run(ctx, cmd, stdin)
	if err != nil {
		return nil, fmt.Errorf("provision microVM: %w", err)
	}
	vm, err := parseVM(out)
	if err != nil {
		return nil, err
	}
	m.log.Info("microVM running", "id", vm.ID, "guest_ip", vm.GuestIP)
	return vm, nil
}

// Destroy stops the microVM and removes its network and disk on the host.
func (m *Manager) Destroy(ctx context.Context, vm *VM) error {
	if !idPattern.MatchString(vm.ID) {
		return fmt.Errorf("invalid VM id %q", vm.ID)
	}
	script := "/tmp/fc-launcher-destroy-" + vm.ID + ".sh"
	defer m.removeTemp(script)
	if err := m.remote.WriteFile(ctx, script, destroyScript, 0o700); err != nil {
		return fmt.Errorf("upload destroyer: %w", err)
	}
	cmd, stdin, err := m.elevate(ctx, fmt.Sprintf("bash %s %s %s", shQuote(script), shQuote(vm.ID), shQuote(m.cfg.BaseDir)))
	if err != nil {
		return err
	}
	if _, err := m.remote.Run(ctx, cmd, stdin); err != nil {
		return fmt.Errorf("destroy microVM: %w", err)
	}
	m.log.Info("microVM destroyed", "id", vm.ID)
	return nil
}

// elevate prefixes argv with sudo unless the login user is already root.
func (m *Manager) elevate(ctx context.Context, argv string) (string, io.Reader, error) {
	root, err := m.root(ctx)
	if err != nil {
		return "", nil, err
	}
	if root {
		return argv, nil, nil
	}
	return "sudo -S -p '' " + argv, strings.NewReader(m.sudoPassword + "\n"), nil
}

func (m *Manager) root(ctx context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rootKnown {
		return m.isRoot, nil
	}
	out, err := m.remote.Run(ctx, "id -u", nil)
	if err != nil {
		return false, fmt.Errorf("detect privileges: %w", err)
	}
	m.isRoot, m.rootKnown = strings.TrimSpace(out) == "0", true
	return m.isRoot, nil
}

func (m *Manager) removeTemp(paths ...string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	q := make([]string, len(paths))
	for i, p := range paths {
		q[i] = shQuote(p)
	}
	if _, err := m.remote.Run(ctx, "rm -f "+strings.Join(q, " "), nil); err != nil {
		m.log.Warn("cleanup of temp files failed", "err", err)
	}
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
