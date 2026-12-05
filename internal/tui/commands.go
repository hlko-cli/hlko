package tui

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/keygen"
	"github.com/saumyadip/fc-launcher/internal/sshx"
)

// Each command captures what it needs up front so the goroutine never touches
// the Model (which belongs to the Bubble Tea event loop).

func (m *Model) connectCmd(creds sshx.Credentials) tea.Cmd {
	ctx, cfg, log := m.ctx, m.cfg, m.log
	return func() tea.Msg {
		log.Info("connecting to host", "host", creds.Host, "port", creds.Port, "user", creds.User)
		cl, err := sshx.Dial(ctx, creds, cfg.KnownHostsPath, cfg.ConnectTimeout)
		if err != nil {
			return connectFailedMsg{err}
		}
		mgr := firecracker.NewManager(cl, cfg, creds.Password, log)
		limits, err := mgr.Limits(ctx)
		if err != nil {
			_ = cl.Close()
			return connectFailedMsg{err}
		}
		var vms []*vmEntry
		infos, err := mgr.List(ctx)
		if err != nil {
			log.Warn("could not list existing microVMs", "err", err)
		}
		for _, info := range infos {
			vms = append(vms, entryFromInfo(info, filepath.Join(cfg.DataDir, "keys", info.VM.ID)))
		}
		return connectedMsg{client: cl, mgr: mgr, limits: limits, vms: vms}
	}
}

func (m *Model) refreshLimitsCmd() tea.Cmd {
	ctx, mgr := m.ctx, m.mgr
	return func() tea.Msg {
		l, err := mgr.Limits(ctx)
		return limitsMsg{limits: l, err: err}
	}
}

func (m *Model) keygenCmd(e *vmEntry) tea.Cmd {
	id, dir := e.id, m.keyDir(e.id)
	return func() tea.Msg {
		kp, err := keygen.Generate(dir, "fc-launcher-"+id)
		if err != nil {
			return stepFailedMsg{id, err}
		}
		return keysReadyMsg{id, kp}
	}
}

func (m *Model) provisionCmd(e *vmEntry) tea.Cmd {
	ctx, mgr, id, spec, key := m.ctx, m.mgr, e.id, e.spec, e.keys.AuthorizedKey
	return func() tea.Msg {
		vm, err := mgr.Provision(ctx, id, spec, key)
		if err != nil {
			return stepFailedMsg{id, err}
		}
		return provisionedMsg{id, vm}
	}
}

// dialGuestCmd connects to the microVM through the host, retrying for up to total.
func (m *Model) dialGuestCmd(e *vmEntry, open bool, total time.Duration) tea.Cmd {
	ctx, client, cfg, id, vm, keys := m.ctx, m.client, m.cfg, e.id, e.vm, e.keys
	return func() tea.Msg {
		g := sshx.GuestConfig{
			Addr:    net.JoinHostPort(vm.GuestIP, strconv.Itoa(cfg.GuestSSHPort)),
			User:    config.GuestUser,
			Signer:  keys.Signer,
			Timeout: 10 * time.Second,
		}
		guest, err := client.WaitForGuest(ctx, g, total)
		if err != nil {
			return guestFailedMsg{id, err}
		}
		return guestReadyMsg{id, guest, open}
	}
}

func (m *Model) openShell(e *vmEntry) tea.Cmd {
	id := e.id
	return tea.Exec(
		&shellCmd{ctx: m.ctx, guest: e.guest, label: e.id + " (" + e.vm.GuestIP + ")"},
		func(err error) tea.Msg { return sessionEndedMsg{id, err} },
	)
}

func (m *Model) destroyCmd(e *vmEntry) tea.Cmd {
	ctx, mgr, id, vm, dir := m.ctx, m.mgr, e.id, e.vm, m.keyDir(e.id)
	return func() tea.Msg {
		if vm != nil { // nil means nothing was ever created on the host
			if err := mgr.Destroy(ctx, vm); err != nil {
				return destroyedMsg{id, err}
			}
		}
		_ = os.RemoveAll(dir) // the key is useless once the VM is gone
		return destroyedMsg{id, nil}
	}
}

func (m *Model) keyDir(id string) string { return filepath.Join(m.cfg.DataDir, "keys", id) }
