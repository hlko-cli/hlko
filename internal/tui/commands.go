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
		return connectedMsg{client: cl, mgr: mgr, limits: limits}
	}
}

func (m *Model) keygenCmd() tea.Cmd {
	dir, id := m.keyDir(), m.vmID
	return func() tea.Msg {
		kp, err := keygen.Generate(dir, "fc-launcher-"+id)
		if err != nil {
			return stepFailedMsg{idxKeygen, err}
		}
		return keysReadyMsg{kp}
	}
}

func (m *Model) provisionCmd() tea.Cmd {
	ctx, mgr, id, spec, key := m.ctx, m.mgr, m.vmID, m.spec, m.keys.AuthorizedKey
	return func() tea.Msg {
		vm, err := mgr.Provision(ctx, id, spec, key)
		if err != nil {
			return stepFailedMsg{idxProvision, err}
		}
		return provisionedMsg{vm}
	}
}

func (m *Model) waitGuestCmd() tea.Cmd {
	ctx, client, cfg, vm, keys := m.ctx, m.client, m.cfg, m.vm, m.keys
	return func() tea.Msg {
		g := sshx.GuestConfig{
			Addr:    net.JoinHostPort(vm.GuestIP, strconv.Itoa(cfg.GuestSSHPort)),
			User:    config.GuestUser,
			Signer:  keys.Signer,
			Timeout: 10 * time.Second,
		}
		guest, err := client.WaitForGuest(ctx, g, cfg.BootTimeout)
		if err != nil {
			return stepFailedMsg{idxConnect, err}
		}
		return guestReadyMsg{guest}
	}
}

func (m *Model) openShell() tea.Cmd {
	return tea.Exec(
		&shellCmd{ctx: m.ctx, guest: m.guest, label: m.vm.ID + " (" + m.vm.GuestIP + ")"},
		func(err error) tea.Msg { return sessionEndedMsg{err} },
	)
}

func (m *Model) destroyCmd() tea.Cmd {
	ctx, mgr, vm, dir := m.ctx, m.mgr, m.vm, m.keyDir()
	return func() tea.Msg {
		if err := mgr.Destroy(ctx, vm); err != nil {
			return destroyedMsg{err}
		}
		_ = os.RemoveAll(dir) // the key is useless once the VM is gone
		return destroyedMsg{nil}
	}
}

func (m *Model) keyDir() string { return filepath.Join(m.cfg.DataDir, "keys", m.vmID) }
