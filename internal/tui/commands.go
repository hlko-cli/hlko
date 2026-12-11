package tui

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/keygen"
	"github.com/saumyadip/fc-launcher/internal/servers"
	"github.com/saumyadip/fc-launcher/internal/sshx"
	"github.com/saumyadip/fc-launcher/internal/storage"
	"github.com/saumyadip/fc-launcher/internal/vault"
)

// Each command captures what it needs up front so the goroutine never touches
// the Model (which belongs to the Bubble Tea event loop).

// ---- account servers (local database) ----

func (m *Model) accountServersCmd() tea.Cmd {
	ctx, db := m.ctx, m.db
	return func() tea.Msg {
		l, err := db.AccountServers(ctx)
		return accountServersMsg{l, err}
	}
}

func (m *Model) addAccountServerCmd(name, url string) tea.Cmd {
	ctx, db := m.ctx, m.db
	return func() tea.Msg {
		return accountServerSavedMsg{db.AddAccountServer(ctx, storage.AccountServer{Name: name, URL: url})}
	}
}

func (m *Model) deleteAccountServerCmd(url string) tea.Cmd {
	ctx, db := m.ctx, m.db
	return func() tea.Msg { return accountServerSavedMsg{db.DeleteAccountServer(ctx, url)} }
}

// ---- account authentication ----

func (m *Model) registerCmd(email, password string) tea.Cmd {
	ctx, c := m.ctx, m.acct.client
	return func() tea.Msg { return registerDoneMsg{c.Register(ctx, email, password)} }
}

func (m *Model) verifyCmd(email, code string) tea.Cmd {
	ctx, c := m.ctx, m.acct.client
	return func() tea.Msg { return verifyDoneMsg{c.VerifyEmail(ctx, email, code)} }
}

func (m *Model) resendCmd(email string) tea.Cmd {
	ctx, c := m.ctx, m.acct.client
	return func() tea.Msg { return resendDoneMsg{c.ResendVerification(ctx, email)} }
}

func (m *Model) loginPasswordCmd(email, password string) tea.Cmd {
	ctx, c := m.ctx, m.acct.client
	return func() tea.Msg { return loginPasswordDoneMsg{c.LoginPassword(ctx, email, password)} }
}

// loginFinishCmd completes login with the emailed code, then opens the vault
// with the account password (creating it on first login) and loads the servers.
func (m *Model) loginFinishCmd(code string) tea.Cmd {
	ctx, c, password := m.ctx, m.acct.client, m.pending.password
	return func() tea.Msg {
		if err := c.LoginOTP(ctx, code); err != nil {
			return unlockedMsg{stage: "otp", err: err}
		}
		fail := func(err error) tea.Msg {
			_ = c.Logout(ctx)
			return unlockedMsg{stage: "vault", err: err}
		}
		w, err := c.GetVault(ctx)
		if err != nil {
			return fail(err)
		}
		var key []byte
		if w == nil { // first login: create the vault and upload only its wrapped form
			var nw vault.WrappedKey
			if key, nw, err = vault.New(password); err != nil {
				return fail(err)
			}
			if err = c.PutVault(ctx, nw); err != nil {
				vault.Zero(key)
				return fail(err)
			}
		} else if key, err = vault.Unwrap(password, *w); err != nil {
			return fail(errors.New("could not unlock your credential vault with this password: " + err.Error()))
		}
		svc := servers.NewService(c.Servers(), key)
		records, err := svc.List(ctx)
		if err != nil {
			vault.Zero(key)
			return fail(err)
		}
		return unlockedMsg{key: key, svc: svc, records: records, online: true}
	}
}

// resumeCmd reloads the server list for a retained session.
func (m *Model) resumeCmd(s *accountSession) tea.Cmd {
	ctx := m.ctx
	svc := servers.NewService(s.client.Servers(), s.key)
	return func() tea.Msg {
		records, err := svc.List(ctx)
		if err != nil {
			return unlockedMsg{stage: "vault", err: err}
		}
		return unlockedMsg{key: s.key, svc: svc, records: records, online: true}
	}
}

func (m *Model) logoutCmd(s *accountSession) tea.Cmd {
	c := s.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.Logout(ctx)
		return logoutDoneMsg{}
	}
}

// changePasswordCmd re-wraps the vault key under the new password. Online it
// also changes the account password; credentials themselves are not touched.
func (m *Model) changePasswordCmd(current, next string) tea.Cmd {
	ctx, db, acct := m.ctx, m.db, m.acct
	return func() tea.Msg {
		if acct == nil { // local mode: master password
			w, err := db.LocalVault(ctx)
			if err != nil || w == nil {
				return passwordChangedMsg{errors.New("local vault not found")}
			}
			key, nw, err := vault.Rewrap(current, next, *w)
			if err != nil {
				return passwordChangedMsg{err}
			}
			vault.Zero(key)
			return passwordChangedMsg{db.SaveLocalVault(ctx, nw)}
		}
		w, err := acct.client.GetVault(ctx)
		if err != nil {
			return passwordChangedMsg{err}
		}
		if w == nil {
			return passwordChangedMsg{errors.New("no vault on the account server")}
		}
		key, nw, err := vault.Rewrap(current, next, *w) // fails fast on a wrong current password
		if err != nil {
			return passwordChangedMsg{err}
		}
		vault.Zero(key)
		if err := acct.client.ChangePassword(ctx, current, next); err != nil {
			return passwordChangedMsg{err}
		}
		// The two server calls are not atomic: retry the vault upload so the
		// wrapped key follows the new password.
		for i := 0; i < 3; i++ {
			if err = acct.client.PutVault(ctx, nw); err == nil {
				return passwordChangedMsg{nil}
			}
			time.Sleep(time.Second)
		}
		return passwordChangedMsg{errors.New("password changed, but uploading the re-encrypted vault failed: " + err.Error())}
	}
}

// ---- local mode vault ----

func (m *Model) localVaultCmd() tea.Cmd {
	ctx, db := m.ctx, m.db
	return func() tea.Msg {
		w, err := db.LocalVault(ctx)
		return localVaultMsg{exists: w != nil, err: err}
	}
}

func (m *Model) localUnlockCmd(password string, create bool) tea.Cmd {
	ctx, db := m.ctx, m.db
	return func() tea.Msg {
		var key []byte
		if create {
			k, w, err := vault.New(password)
			if err != nil {
				return unlockedMsg{stage: "vault", err: err}
			}
			if err := db.SaveLocalVault(ctx, w); err != nil {
				vault.Zero(k)
				return unlockedMsg{stage: "vault", err: err}
			}
			key = k
		} else {
			w, err := db.LocalVault(ctx)
			if err != nil || w == nil {
				return unlockedMsg{stage: "vault", err: errors.New("local vault not found")}
			}
			if key, err = vault.Unwrap(password, *w); err != nil {
				return unlockedMsg{stage: "vault", err: err}
			}
		}
		svc := servers.NewService(db.LocalServers(), key)
		records, err := svc.List(ctx)
		if err != nil {
			vault.Zero(key)
			return unlockedMsg{stage: "vault", err: err}
		}
		return unlockedMsg{key: key, svc: svc, records: records}
	}
}

// ---- saved SSH servers ----

func (m *Model) recordsCmd(notice string) tea.Cmd {
	ctx, svc := m.ctx, m.svc
	return func() tea.Msg {
		r, err := svc.List(ctx)
		return recordsMsg{records: r, notice: notice, err: err}
	}
}

func (m *Model) saveServerCmd(srv servers.Server) tea.Cmd {
	ctx, svc := m.ctx, m.svc
	return func() tea.Msg {
		if _, err := svc.Save(ctx, srv); err != nil {
			return recordsMsg{err: err}
		}
		r, err := svc.List(ctx)
		return recordsMsg{records: r, notice: "Saved " + srv.Name + ".", err: err}
	}
}

func (m *Model) deleteServerCmd(id string) tea.Cmd {
	ctx, svc := m.ctx, m.svc
	return func() tea.Msg {
		if err := svc.Delete(ctx, id); err != nil {
			return recordsMsg{err: err}
		}
		r, err := svc.List(ctx)
		return recordsMsg{records: r, notice: "Deleted.", err: err}
	}
}

// ---- ssh connection ----

// sshConnectCmd decrypts the credentials and connects. If trustFP is set it is
// first saved as the server's trusted fingerprint.
func (m *Model) sshConnectCmd(rec servers.Record, trustFP string) tea.Cmd {
	ctx, svc, cfg, log := m.ctx, m.svc, m.cfg, m.log
	return func() tea.Msg {
		var updated *servers.Record
		if trustFP != "" {
			if err := svc.SetFingerprint(ctx, rec, trustFP); err != nil {
				return sshFailedMsg{err}
			}
			rec.Fingerprint = trustFP
			updated = &rec
		}
		srv, err := svc.Open(rec)
		if err != nil {
			return sshFailedMsg{err}
		}
		creds := sshx.Credentials{Host: srv.Host, Port: srv.Port, User: srv.Username, Fingerprint: srv.Fingerprint}
		if srv.Auth == servers.AuthKey {
			creds.KeyPEM = []byte(srv.Secret)
		} else {
			creds.Password = srv.Secret
		}
		log.Info("connecting", "server", srv.Name, "host", srv.Host, "port", srv.Port)
		cl, err := sshx.Dial(ctx, creds, cfg.ConnectTimeout)
		var hk *sshx.HostKeyError
		if errors.As(err, &hk) {
			return hostKeyMsg{err: hk, srv: srv}
		}
		if err != nil {
			return sshFailedMsg{err}
		}
		return sshConnectedMsg{client: cl, srv: srv, updated: updated}
	}
}

// ---- firecracker host ----

// fcBootstrapCmd verifies privileges, then reads limits, setup status, OS
// templates and the microVMs that already exist.
func (m *Model) fcBootstrapCmd() tea.Cmd {
	ctx, mgr, cfg, log := m.ctx, m.mgr, m.cfg, m.log
	return func() tea.Msg {
		if err := mgr.CheckAccess(ctx); err != nil {
			return fcSudoMsg{err}
		}
		limits, err := mgr.Limits(ctx)
		if err != nil {
			return fcFailedMsg{err}
		}
		status, err := mgr.Status(ctx)
		if err != nil {
			return fcFailedMsg{err}
		}
		tpls, err := mgr.Templates(ctx)
		if err != nil {
			return fcFailedMsg{err}
		}
		var vms []*vmEntry
		infos, err := mgr.List(ctx)
		if err != nil {
			log.Warn("could not list existing microVMs", "err", err)
		}
		for _, info := range infos {
			vms = append(vms, entryFromInfo(info, filepath.Join(cfg.DataDir, "keys", info.VM.ID)))
		}
		return fcReadyMsg{limits: limits, status: status, templates: tpls, vms: vms}
	}
}

func (m *Model) fcRefreshCmd(openForm bool) tea.Cmd {
	ctx, mgr := m.ctx, m.mgr
	return func() tea.Msg {
		l, err := mgr.Limits(ctx)
		if err != nil {
			return fcRefreshMsg{err: err}
		}
		s, err := mgr.Status(ctx)
		if err != nil {
			return fcRefreshMsg{err: err}
		}
		t, err := mgr.Templates(ctx)
		return fcRefreshMsg{limits: l, status: s, templates: t, err: err, openForm: openForm}
	}
}

// installCmd uploads this binary to the server and runs `install` there.
func (m *Model) installCmd() tea.Cmd {
	ctx, mgr := m.ctx, m.mgr
	return func() tea.Msg {
		exe, err := os.Executable()
		if err != nil {
			return installDoneMsg{err}
		}
		bin, err := os.ReadFile(exe)
		if err != nil {
			return installDoneMsg{err}
		}
		return installDoneMsg{mgr.Install(ctx, bin)}
	}
}

func (m *Model) controlCmd(e *vmEntry, action string) tea.Cmd {
	ctx, mgr, id, vm := m.ctx, m.mgr, e.id, e.vm
	return func() tea.Msg { return controlDoneMsg{id, action, mgr.Control(ctx, vm, action)} }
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
	ctx, dial, cfg, id, vm, keys := m.ctx, m.client.Dial, m.cfg, e.id, e.vm, e.keys
	return func() tea.Msg {
		g := sshx.GuestConfig{
			Addr:    net.JoinHostPort(vm.GuestIP, strconv.Itoa(cfg.GuestSSHPort)),
			User:    config.GuestUser,
			Signer:  keys.Signer,
			Timeout: 10 * time.Second,
		}
		guest, err := sshx.WaitForGuest(ctx, dial, g, total)
		if err != nil {
			return guestFailedMsg{id, err}
		}
		return guestReadyMsg{id, guest, open}
	}
}

func (m *Model) openShell(e *vmEntry) tea.Cmd {
	id, guest := e.id, e.guest
	return tea.Exec(
		&shellCmd{
			ctx:   m.ctx,
			label: "microVM " + e.id + " (" + e.vm.GuestIP + ")",
			run:   func(ctx context.Context, in, out *os.File) error { return sshx.Interactive(ctx, guest, in, out) },
		},
		func(err error) tea.Msg { return sessionEndedMsg{id, err} },
	)
}

// openHostShell opens a normal interactive terminal on the server ("Main Server").
func (m *Model) openHostShell() tea.Cmd {
	client := m.client
	return tea.Exec(
		&shellCmd{ctx: m.ctx, label: m.srv.Name, run: client.Shell},
		func(err error) tea.Msg { return sessionEndedMsg{"", err} },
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

