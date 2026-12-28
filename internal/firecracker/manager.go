package firecracker

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/saumyadip/hlko/internal/config"
)

//go:embed scripts/provision.sh
var provisionScript []byte

//go:embed scripts/destroy.sh
var destroyScript []byte

//go:embed scripts/control.sh
var controlScript []byte

var templatePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,60}$`)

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

// Limits queries the host's CPU count, available RAM, free disk space and the
// smallest disk the base root filesystem fits on.
func (m *Manager) Limits(ctx context.Context) (HostLimits, error) {
	cmd := fmt.Sprintf(
		`nproc; awk '/^MemAvailable:/{print int($2/1024)}' /proc/meminfo; `+
			`d=%[1]s; while [ ! -d "$d" ]; do d=$(dirname "$d"); done; df -Pm "$d" | awk 'NR==2{print $4}'; `+
			`if [ -f %[1]s/rootfs.min-mib ]; then cat %[1]s/rootfs.min-mib; `+
			`elif [ -d %[1]s/rootfs.d ]; then echo $(( $(du -sm %[1]s/rootfs.d | cut -f1) * 115 / 100 + 96 )); `+
			`elif [ -f %[1]s/rootfs.ext4 ]; then echo $(( ($(stat -c %%s %[1]s/rootfs.ext4) + 1048575) / 1048576 )); `+
			`else echo 0; fi`,
		shQuote(m.cfg.BaseDir))
	out, err := m.remote.Run(ctx, cmd, nil)
	if err != nil {
		return HostLimits{}, fmt.Errorf("query host resources: %w", err)
	}
	f := strings.Fields(out)
	if len(f) != 4 {
		return HostLimits{}, fmt.Errorf("unexpected resource output: %q", out)
	}
	var n [4]int
	for i := range n {
		if n[i], err = strconv.Atoi(f[i]); err != nil {
			return HostLimits{}, fmt.Errorf("parse host resources %q: %w", out, err)
		}
	}
	return HostLimits{CPUs: n[0], MemMiB: n[1], DiskMiB: n[2], MinDiskMiB: n[3]}, nil
}

// Status says which of the things a microVM needs are present on the host.
type Status struct {
	KVM         bool // /dev/kvm
	Firecracker bool // the firecracker binary
	Kernel      bool // vmlinux
	Rootfs      bool // an OS template (or an older single rootfs)
}

// Missing lists what is absent, in plain words.
func (s Status) Missing() []string {
	var out []string
	if !s.KVM {
		out = append(out, "/dev/kvm")
	}
	if !s.Firecracker {
		out = append(out, "firecracker")
	}
	if !s.Kernel {
		out = append(out, "kernel")
	}
	if !s.Rootfs {
		out = append(out, "root filesystem")
	}
	return out
}

// Status checks the host for KVM, the firecracker binary, the kernel and an OS template.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	base, bin := shQuote(m.cfg.BaseDir), shQuote(m.cfg.FirecrackerBin)
	cmd := fmt.Sprintf(
		`t() { if "$@"; then echo 1; else echo 0; fi; }; `+
			`t [ -e /dev/kvm ]; `+
			`if [ -x %[2]s ] || command -v %[2]s >/dev/null 2>&1; then echo 1; else echo 0; fi; `+
			`t [ -f %[1]s/vmlinux ]; `+
			`if [ -d %[1]s/rootfs.d ] || [ -f %[1]s/rootfs.ext4 ] || ls -d %[1]s/templates/*/rootfs.d >/dev/null 2>&1; then echo 1; else echo 0; fi`, base, bin)
	out, err := m.remote.Run(ctx, cmd, nil)
	if err != nil {
		return Status{}, fmt.Errorf("check host setup: %w", err)
	}
	f := strings.Fields(out)
	if len(f) != 4 {
		return Status{}, fmt.Errorf("unexpected status output: %q", out)
	}
	return Status{KVM: f[0] == "1", Firecracker: f[1] == "1", Kernel: f[2] == "1", Rootfs: f[3] == "1"}, nil
}

// CheckAccess verifies that privileged commands work (root, or sudo with the given password).
func (m *Manager) CheckAccess(ctx context.Context) error {
	cmd, stdin, err := m.elevate(ctx, "true")
	if err != nil {
		return err
	}
	if _, err := m.remote.Run(ctx, cmd, stdin); err != nil {
		return fmt.Errorf("sudo check failed (wrong password, or this user cannot use sudo): %w", err)
	}
	return nil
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

// Template is an OS image the host can build microVM disks from.
type Template struct {
	Name       string
	MinDiskMiB int // smallest disk the template fits on (0 = unknown)
}

// Templates lists the OS templates on the host: those installed under
// <base>/templates/<name>/, plus an older single tree or fixed-size image.
func (m *Manager) Templates(ctx context.Context) ([]Template, error) {
	cmd := fmt.Sprintf(
		`b=%[1]s; for d in "$b"/templates/*/; do d=${d%%/}; [ -d "$d/rootfs.d" ] || continue; `+
			`echo "${d##*/} $(cat "$d/min-mib" 2>/dev/null || echo 0)"; done; `+
			`if [ -d "$b/rootfs.d" ]; then echo "default $(cat "$b/rootfs.min-mib" 2>/dev/null || echo 0)"; `+
			`elif [ -f "$b/rootfs.ext4" ]; then echo "legacy-image $(( ($(stat -c %%s "$b/rootfs.ext4") + 1048575) / 1048576 ))"; fi`,
		shQuote(m.cfg.BaseDir))
	out, err := m.remote.Run(ctx, cmd, nil)
	if err != nil {
		return nil, fmt.Errorf("list templates: %w", err)
	}
	return parseTemplates(out), nil
}

func parseTemplates(out string) []Template {
	var res []Template
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		if f[0] != "default" && f[0] != "legacy-image" && !templatePattern.MatchString(f[0]) {
			continue
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 0 {
			continue
		}
		res = append(res, Template{Name: f[0], MinDiskMiB: n})
	}
	return res
}

// Control starts, stops or restarts an existing microVM (its disk is kept).
func (m *Manager) Control(ctx context.Context, vm *VM, action string) error {
	if action != "start" && action != "stop" && action != "restart" {
		return fmt.Errorf("unknown action %q", action)
	}
	if !idPattern.MatchString(vm.ID) {
		return fmt.Errorf("invalid VM id %q", vm.ID)
	}
	script := "/tmp/hlko-control-" + vm.ID + ".sh"
	defer m.removeTemp(script)
	if err := m.remote.WriteFile(ctx, script, controlScript, 0o700); err != nil {
		return fmt.Errorf("upload controller: %w", err)
	}
	cmd, stdin, err := m.elevate(ctx, fmt.Sprintf("bash %s %s %s %s %s",
		shQuote(script), shQuote(vm.ID), action, shQuote(m.cfg.BaseDir), shQuote(m.cfg.FirecrackerBin)))
	if err != nil {
		return err
	}
	if _, err := m.remote.Run(ctx, cmd, stdin); err != nil {
		return fmt.Errorf("%s microVM: %w", action, err)
	}
	return nil
}

// Install installs Firecracker, the guest kernel and an Ubuntu template on the
// host by uploading binary (this program, which has an `install` subcommand)
// and running it as root. The host must have the same CPU architecture.
func (m *Manager) Install(ctx context.Context, binary []byte) error {
	out, err := m.remote.Run(ctx, "uname -m", nil)
	if err != nil {
		return fmt.Errorf("detect architecture: %w", err)
	}
	remoteArch := strings.TrimSpace(out)
	want := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if remoteArch != want {
		return fmt.Errorf("the server is %s but this program is built for %s; run 'sudo hlko install' on the server instead", remoteArch, runtime.GOARCH)
	}
	id, err := NewVMID()
	if err != nil {
		return err
	}
	bin := "/tmp/hlko-installer-" + id
	defer m.removeTemp(bin)
	if err := m.remote.WriteFile(ctx, bin, binary, 0o700); err != nil {
		return fmt.Errorf("upload installer: %w", err)
	}
	cmd, stdin, err := m.elevate(ctx, fmt.Sprintf("%s install -dir %s -bin-dir %s",
		shQuote(bin), shQuote(m.cfg.BaseDir), shQuote(pathDir(m.cfg.FirecrackerBin))))
	if err != nil {
		return err
	}
	m.log.Info("installing Firecracker on the host")
	if _, err := m.remote.Run(ctx, cmd, stdin); err != nil {
		return fmt.Errorf("install: %w", err)
	}
	return nil
}

func pathDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "/usr/local/bin"
}

// Provision creates and boots a microVM: builds (or copies and resizes) the
// root disk at the requested size, installs authorizedKey for root, creates a
// tap device and /30 network, and starts Firecracker. It returns once the VM
// process is running; the caller should wait for sshd separately.
func (m *Manager) Provision(ctx context.Context, id string, spec Spec, authorizedKey []byte) (*VM, error) {
	if !idPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid VM id %q", id)
	}
	tmp := "/tmp/hlko-" + id
	script, keyFile := tmp+".sh", tmp+".pub"
	defer m.removeTemp(script, keyFile)

	if err := m.remote.WriteFile(ctx, script, provisionScript, 0o700); err != nil {
		return nil, fmt.Errorf("upload provisioner: %w", err)
	}
	if err := m.remote.WriteFile(ctx, keyFile, authorizedKey, 0o644); err != nil {
		return nil, fmt.Errorf("upload public key: %w", err)
	}

	tpl := spec.Template
	if tpl == "" {
		tpl = "default"
	}
	if tpl != "default" && tpl != "legacy-image" && !templatePattern.MatchString(tpl) {
		return nil, fmt.Errorf("invalid template name %q", tpl)
	}
	argv := fmt.Sprintf("bash %s %s %d %d %d %s %s %s %s",
		shQuote(script), shQuote(id), spec.VCPUs, spec.MemMiB, spec.DiskMiB,
		shQuote(keyFile), shQuote(m.cfg.BaseDir), shQuote(m.cfg.FirecrackerBin), shQuote(tpl))
	cmd, stdin, err := m.elevate(ctx, argv)
	if err != nil {
		return nil, err
	}
	m.log.Info("provisioning microVM", "id", id, "vcpus", spec.VCPUs, "mem_mib", spec.MemMiB, "disk_mib", spec.DiskMiB, "template", tpl)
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
	script := "/tmp/hlko-destroy-" + vm.ID + ".sh"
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

// SetSudoPassword replaces the password used for sudo (e.g. after the user typed it).
func (m *Manager) SetSudoPassword(p string) {
	m.mu.Lock()
	m.sudoPassword = p
	m.mu.Unlock()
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
	m.mu.Lock()
	pw := m.sudoPassword
	m.mu.Unlock()
	return "sudo -S -p '' " + argv, strings.NewReader(pw + "\n"), nil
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
