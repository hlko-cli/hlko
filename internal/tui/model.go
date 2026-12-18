// Package tui implements the Bubble Tea user interface.
package tui

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/saumyadip/fc-launcher/internal/api"
	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/servers"
	"github.com/saumyadip/fc-launcher/internal/sshx"
	"github.com/saumyadip/fc-launcher/internal/storage"
	"github.com/saumyadip/fc-launcher/internal/vault"
)

type screen int

const (
	scStartup       screen = iota // Official / Self-hosted / Add Server / Local Mode
	scAccountList                 // saved self-hosted account servers
	scAddAccount                  // form: name + address
	scAuthMenu                    // Log in / Register
	scRegister                    // form
	scLogin                       // form
	scLoginOTP                    // form: authenticator code
	scTOTPSetup                   // QR code + confirmation code
	scMaster                      // form: local-mode master password
	scResetConfirm                // form: type RESET to delete local data
	scSaved                       // saved SSH servers
	scServerForm                  // form: add / edit SSH server
	scChangePw                    // form
	scFingerprint                 // trust a host key?
	scBusy                        // spinner while something runs
	scRemote                      // Main Server / Firecracker
	scSudo                        // form: sudo password
	scFirecracker                 // microVM dashboard
	scNewVM                       // form
	scSession                     // the terminal belongs to a shell
)

// accountSession is a signed-in account server session. Everything here is RAM only.
type accountSession struct {
	name, url string
	client    *api.Client
	username  string
	key       []byte // vault key
	keep      bool   // keep signed in while the app runs
}

type pendingAuth struct {
	username, password string
	keep               bool
}

// Model is the root Bubble Tea model.
type Model struct {
	ctx    context.Context
	cancel context.CancelFunc
	cfg    config.Config
	log    *slog.Logger
	db     *storage.DB

	screen        screen
	width, height int
	spinner       spinner.Model
	errMsg        string
	notice        string
	busyLabel     string
	busyReturn    screen // where to go if the busy operation fails

	f       form
	menuSel int
	confirm string // pending destructive action (id / url / "install"); the next key answers it

	accountServers []storage.AccountServer
	acctSel        int
	acct           *accountSession // nil in local mode
	sessions       map[string]*accountSession
	local          bool
	svc            *servers.Service
	key            []byte
	records        []servers.Record
	sel            int
	pending        pendingAuth
	totp           *api.TOTPSetup // authenticator setup being shown
	totpBackup     bool           // show backup codes instead of the QR code
	editing        *servers.Record
	masterCreate   bool

	srv          servers.Server // the SSH server we are connected to
	client       *sshx.Client
	mgr          *firecracker.Manager
	sudoPrompted bool
	remoteSel    int
	hostKey      *sshx.HostKeyError
	hostKeySrv   servers.Server

	limits      firecracker.HostLimits
	status      firecracker.Status
	statusKnown bool
	templates   []firecracker.Template
	vms         []*vmEntry
	fsel        int
}

// New builds the initial model.
func New(ctx context.Context, cfg config.Config, log *slog.Logger, db *storage.DB) *Model {
	ctx, cancel := context.WithCancel(ctx)
	sp := spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(styleAccent))
	return &Model{ctx: ctx, cancel: cancel, cfg: cfg, log: log, db: db, spinner: sp, sessions: map[string]*accountSession{}}
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return textinput.Blink }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case spinner.TickMsg:
		if !m.busy() {
			return m, nil // let the tick loop die while idle
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, m.shutdown()
		}
	}
	if cmd, ok := m.handleAsync(msg); ok {
		return m, cmd
	}
	return m.handleKey(msg)
}

func (m *Model) busy() bool {
	if m.screen == scBusy {
		return true
	}
	for _, e := range m.vms {
		if e.busy() {
			return true
		}
	}
	return false
}

// goBusy shows a spinner; ret is where a failure returns to.
func (m *Model) goBusy(label string, ret screen) tea.Cmd {
	m.screen, m.busyLabel, m.busyReturn = scBusy, label, ret
	m.errMsg, m.notice = "", ""
	return m.spinner.Tick
}

func (m *Model) fail(ret screen, err error) {
	m.screen, m.errMsg, m.notice = ret, err.Error(), ""
}

// shutdown cancels work, closes connections, signs out of every account
// session and wipes keys from memory. Running microVMs are left running.
func (m *Model) shutdown() tea.Cmd {
	m.cancel()
	for _, e := range m.vms {
		e.closeGuest()
	}
	if m.client != nil {
		_ = m.client.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	all := map[string]*accountSession{}
	for u, s := range m.sessions {
		all[u] = s
	}
	if m.acct != nil {
		all[m.acct.url] = m.acct
	}
	for _, s := range all {
		_ = s.client.Logout(ctx)
		vault.Zero(s.key)
	}
	vault.Zero(m.key)
	return tea.Quit
}

// ---- asynchronous results ---------------------------------------------------

func (m *Model) handleAsync(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case accountServersMsg:
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return nil, true
		}
		m.accountServers = msg.list
		m.acctSel = min(m.acctSel, max(len(msg.list)-1, 0))
		return nil, true

	case accountServerSavedMsg:
		if msg.err != nil {
			m.fail(m.busyReturn, msg.err)
			return nil, true
		}
		m.screen = scAccountList
		return m.accountServersCmd(), true

	case registerDoneMsg:
		if msg.err != nil {
			m.fail(scRegister, msg.err)
			return nil, true
		}
		m.openTOTPSetup(msg.setup)
		m.notice = "Account created. Add it to your authenticator app, then enter a code."
		return textinput.Blink, true

	case loginPasswordDoneMsg:
		if msg.err != nil {
			m.fail(scLogin, msg.err)
			return nil, true
		}
		if msg.setup != nil {
			m.openTOTPSetup(msg.setup)
			m.notice = "This account has no authenticator app yet. Add it now, then enter a code."
			return textinput.Blink, true
		}
		m.openForm(scLoginOTP, []field{{label: "Authenticator code (or a backup code)"}})
		return textinput.Blink, true

	case localVaultMsg:
		if msg.err != nil {
			m.fail(scStartup, msg.err)
			return nil, true
		}
		m.masterCreate = !msg.exists
		if msg.exists {
			m.openMasterUnlock()
		} else {
			m.openMasterCreate()
		}
		return textinput.Blink, true

	case localResetMsg:
		if msg.err != nil {
			m.fail(scResetConfirm, msg.err)
			return nil, true
		}
		m.masterCreate = true
		m.openMasterCreate()
		m.notice = "The old master password and everything saved with it were deleted. Create a new master password."
		return textinput.Blink, true

	case unlockedMsg:
		return m.onUnlocked(msg), true

	case recordsMsg:
		if msg.err != nil {
			m.fail(m.busyReturn, msg.err)
			return nil, true
		}
		m.records, m.screen, m.notice = msg.records, scSaved, msg.notice
		m.sel = min(m.sel, max(len(m.records)-1, 0))
		return nil, true

	case passwordChangedMsg:
		if msg.err != nil {
			m.fail(scChangePw, msg.err)
			return nil, true
		}
		m.screen, m.notice = scSaved, "Password changed."
		return nil, true

	case logoutDoneMsg:
		return nil, true

	case sshConnectedMsg:
		m.client, m.srv, m.remoteSel = msg.client, msg.srv, 0
		if msg.updated != nil {
			for i, r := range m.records {
				if r.ID == msg.updated.ID {
					m.records[i] = *msg.updated
				}
			}
		}
		m.screen = scRemote
		return nil, true

	case sshFailedMsg:
		m.fail(scSaved, msg.err)
		return nil, true

	case hostKeyMsg:
		m.hostKey, m.hostKeySrv, m.screen = msg.err, msg.srv, scFingerprint
		return nil, true

	case fcSudoMsg:
		m.openForm(scSudo, []field{{label: "sudo password for " + m.srv.Username, password: true}})
		if m.sudoPrompted {
			m.errMsg = "sudo rejected that password."
		}
		m.sudoPrompted = true
		return textinput.Blink, true

	case fcFailedMsg:
		m.fail(scRemote, msg.err)
		return nil, true

	case fcReadyMsg:
		m.limits, m.status, m.templates, m.vms = msg.limits, msg.status, msg.templates, msg.vms
		m.statusKnown, m.fsel, m.screen = true, 0, scFirecracker
		return nil, true

	case fcRefreshMsg:
		m.screen = scFirecracker
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return nil, true
		}
		m.limits, m.status, m.templates, m.statusKnown = msg.limits, msg.status, msg.templates, true
		if msg.openForm {
			if len(m.templates) == 0 {
				m.errMsg = "No OS template on the server yet. Press i to install one."
				return nil, true
			}
			m.openNewVMForm()
			return textinput.Blink, true
		}
		return nil, true

	case installDoneMsg:
		m.screen = scFirecracker
		if msg.err != nil {
			m.errMsg = msg.err.Error()
		} else {
			m.notice = "Installation finished."
		}
		return m.fcRefreshCmd(false), true

	case keysReadyMsg:
		if e := m.entry(msg.id); e != nil {
			e.keys = msg.keys
			e.label = "building the disk and starting the microVM…"
			return m.provisionCmd(e), true
		}
		return nil, true

	case provisionedMsg:
		if e := m.entry(msg.id); e != nil {
			e.vm = msg.vm
			e.label = "waiting for the microVM's SSH…"
			return m.dialGuestCmd(e, false, m.cfg.BootTimeout), true
		}
		return nil, true

	case guestReadyMsg:
		e := m.entry(msg.id)
		if e == nil {
			_ = msg.guest.Close()
			return nil, true
		}
		e.guest, e.working, e.err = msg.guest, false, ""
		if e.state == vmCreating || e.state == vmStarting {
			e.state = vmRunning
		}
		if msg.open {
			m.screen = scSession
			return m.openShell(e), true
		}
		return nil, true

	case guestFailedMsg:
		if e := m.entry(msg.id); e != nil {
			m.log.Warn("guest connect failed", "id", e.id, "err", msg.err)
			e.working, e.err = false, msg.err.Error()
			if e.state == vmCreating || e.state == vmStarting {
				e.state = vmFailed // exists but never became reachable; it can be destroyed
			}
		}
		return nil, true

	case stepFailedMsg:
		if e := m.entry(msg.id); e != nil {
			m.log.Error("create step failed", "id", e.id, "err", msg.err)
			e.state, e.err = vmFailed, msg.err.Error()
			if e.vm == nil && e.keys != nil { // nothing was created remotely; drop the unused key
				_ = os.RemoveAll(m.keyDir(e.id))
				e.keys = nil
			}
		}
		return nil, true

	case controlDoneMsg:
		e := m.entry(msg.id)
		if e == nil {
			return nil, true
		}
		if msg.err != nil {
			e.state, e.err = vmFailed, msg.err.Error()
			return nil, true
		}
		if msg.action == "stop" {
			e.state, e.err = vmStopped, ""
			return nil, true
		}
		e.label = "waiting for the microVM's SSH…"
		return m.dialGuestCmd(e, false, m.cfg.BootTimeout), true

	case sessionEndedMsg:
		if msg.id == "" { // the host's own shell
			m.screen = scRemote
			if msg.err != nil {
				m.errMsg = "Session error: " + msg.err.Error()
			}
			return nil, true
		}
		m.screen = scFirecracker
		if e := m.entry(msg.id); e != nil && msg.err != nil {
			e.err = "session error: " + msg.err.Error()
			e.closeGuest() // probably a dead connection; the next enter reconnects
		}
		return nil, true

	case destroyedMsg:
		e := m.entry(msg.id)
		if e == nil {
			return nil, true
		}
		if msg.err != nil {
			e.state, e.err = vmFailed, msg.err.Error()
			return nil, true
		}
		m.removeEntry(msg.id)
		return nil, true
	}
	return nil, false
}

// onUnlocked finishes login / local unlock.
func (m *Model) onUnlocked(msg unlockedMsg) tea.Cmd {
	if msg.err != nil {
		switch {
		case msg.stage == "otp":
			if m.totp != nil {
				m.fail(scTOTPSetup, msg.err)
			} else {
				m.fail(scLoginOTP, msg.err)
			}
		case m.acct != nil && m.pending.username != "": // a fresh login failed after the code step
			m.totp = nil
			m.openLogin(m.pending.username)
			m.errMsg = msg.err.Error()
			return textinput.Blink
		case m.acct != nil: // resuming a retained session failed: it expired
			delete(m.sessions, m.acct.url)
			vault.Zero(m.acct.key)
			m.acct = nil
			m.fail(scStartup, msg.err)
		default:
			m.fail(scMaster, msg.err)
		}
		return nil
	}
	m.key, m.svc, m.records, m.sel = msg.key, msg.svc, msg.records, 0
	if m.acct != nil {
		m.acct.key = msg.key
		if m.pending.username != "" {
			m.acct.username, m.acct.keep = m.pending.username, m.pending.keep
		}
	}
	m.pending, m.totp = pendingAuth{}, nil // forget the typed password and the setup secret
	m.screen, m.errMsg, m.notice = scSaved, "", ""
	return nil
}

// ---- helpers ----------------------------------------------------------------

func (m *Model) openForm(sc screen, fields []field) {
	m.f = newForm(fields)
	m.screen, m.errMsg = sc, ""
}

func (m *Model) openMasterUnlock() {
	m.openForm(scMaster, []field{{label: "Master password", password: true}})
}

func (m *Model) openMasterCreate() {
	m.openForm(scMaster, []field{
		{label: "Create a master password (protects your saved SSH credentials)", password: true},
		{label: "Confirm master password", password: true},
	})
	m.notice = "There is no way to recover this password if you forget it."
}

func (m *Model) openLogin(username string) {
	m.openForm(scLogin, []field{
		{label: "Username", value: username},
		{label: "Password", password: true},
		{label: "Keep me signed in while the app is open (←/→)", choices: []string{"no", "yes"}},
	})
	if username != "" {
		m.f.setFocus(1)
	}
}

// openTOTPSetup shows the authenticator setup (QR code, key, backup codes) with a code field.
func (m *Model) openTOTPSetup(setup *api.TOTPSetup) {
	m.totp, m.totpBackup = setup, false
	m.openForm(scTOTPSetup, []field{{label: "Code from your authenticator app"}})
}

func (m *Model) entry(id string) *vmEntry {
	for _, e := range m.vms {
		if e.id == id {
			return e
		}
	}
	return nil
}

func (m *Model) selected() *vmEntry {
	if m.fsel < 0 || m.fsel >= len(m.vms) {
		return nil
	}
	return m.vms[m.fsel]
}

func (m *Model) removeEntry(id string) {
	for i, e := range m.vms {
		if e.id == id {
			e.closeGuest()
			m.vms = append(m.vms[:i], m.vms[i+1:]...)
			break
		}
	}
	if m.fsel >= len(m.vms) {
		m.fsel = max(len(m.vms)-1, 0)
	}
}

func (m *Model) hostLabel() string { return m.srv.Username + "@" + m.srv.Host }

// moveSel applies up/down keys to a selection index over n items.
func moveSel(key string, sel *int, n int) {
	switch key {
	case "up", "k":
		if *sel > 0 {
			*sel--
		}
	case "down", "j":
		if *sel < n-1 {
			*sel++
		}
	}
}

// leaveSession returns to the startup menu, signing out unless the user chose
// to stay signed in, and wipes the vault key unless the session is retained.
func (m *Model) leaveSession() tea.Cmd {
	var cmd tea.Cmd
	if m.acct != nil {
		if m.acct.keep {
			m.sessions[m.acct.url] = m.acct
		} else {
			cmd = m.logoutCmd(m.acct)
			vault.Zero(m.acct.key)
		}
	} else {
		vault.Zero(m.key)
	}
	m.acct, m.svc, m.key, m.records, m.local = nil, nil, nil, nil, false
	m.screen, m.errMsg, m.notice = scStartup, "", ""
	return cmd
}

// logout always signs out of the current account, even if it was retained.
func (m *Model) logout() tea.Cmd {
	if m.acct == nil {
		return m.leaveSession()
	}
	m.acct.keep = false
	delete(m.sessions, m.acct.url)
	return m.leaveSession()
}

// ---- key handling -----------------------------------------------------------

func (m *Model) handleKey(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m.screen {
	case scStartup:
		return m.keysStartup(msg)
	case scAccountList:
		return m.keysAccountList(msg)
	case scAuthMenu:
		return m.keysAuthMenu(msg)
	case scSaved:
		return m.keysSaved(msg)
	case scFingerprint:
		return m.keysFingerprint(msg)
	case scRemote:
		return m.keysRemote(msg)
	case scFirecracker:
		return m.keysFirecracker(msg)
	case scAddAccount, scRegister, scLogin, scLoginOTP, scTOTPSetup, scMaster, scResetConfirm, scServerForm, scChangePw, scSudo, scNewVM:
		return m.keysForm(msg)
	}
	return m, nil
}

func (m *Model) keysForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, m.f.update(msg)
	}
	switch k.String() {
	case "tab", "down":
		return m, m.f.next()
	case "shift+tab", "up":
		return m, m.f.prev()
	case "esc":
		return m.formBack()
	case "ctrl+r": // forgot the master password
		if m.screen == scMaster && !m.masterCreate {
			m.openForm(scResetConfirm, []field{{label: "Type RESET to confirm"}})
			return m, textinput.Blink
		}
	case "ctrl+t":
		if m.screen == scTOTPSetup {
			m.totpBackup = !m.totpBackup
			return m, nil
		}
	case "enter":
		if !m.f.onLast() {
			return m, m.f.next()
		}
		return m.submitForm()
	}
	cmd := m.f.update(msg)
	if m.screen == scServerForm {
		m.syncSecretEcho()
	}
	return m, cmd
}

func (m *Model) formBack() (tea.Model, tea.Cmd) {
	m.errMsg, m.notice = "", ""
	switch m.screen {
	case scAddAccount:
		m.screen = scStartup
	case scRegister, scLogin:
		m.pending = pendingAuth{}
		m.screen = scAuthMenu
	case scLoginOTP:
		m.openLogin(m.pending.username)
		return m, textinput.Blink
	case scTOTPSetup: // leave unfinished; the next login resumes setup
		m.totp, m.pending = nil, pendingAuth{}
		m.screen = scAuthMenu
		return m, m.logoutCmd(m.acct)
	case scMaster:
		m.screen = scStartup
	case scResetConfirm:
		m.openMasterUnlock()
		return m, textinput.Blink
	case scServerForm, scChangePw:
		m.screen = scSaved
	case scSudo:
		m.screen = scRemote
	case scNewVM:
		m.screen = scFirecracker
	}
	return m, nil
}

func (m *Model) submitForm() (tea.Model, tea.Cmd) {
	switch m.screen {
	case scAddAccount:
		return m.submitAddAccount()
	case scRegister:
		return m.submitRegister()
	case scLogin:
		return m.submitLogin()
	case scLoginOTP, scTOTPSetup:
		code := m.f.text(0)
		if code == "" {
			m.errMsg = "Enter the code from your authenticator app."
			return m, nil
		}
		return m, tea.Batch(m.goBusy("Signing in and unlocking your vault…", m.screen), m.loginFinishCmd(code))
	case scMaster:
		return m.submitMaster()
	case scResetConfirm:
		if m.f.text(0) != "RESET" {
			m.errMsg = "Type RESET in capital letters to confirm, or press esc to go back."
			return m, nil
		}
		return m, tea.Batch(m.goBusy("Deleting local data…", scResetConfirm), m.resetLocalCmd())
	case scServerForm:
		return m.submitServerForm()
	case scChangePw:
		return m.submitChangePw()
	case scSudo:
		m.mgr.SetSudoPassword(m.f.value(0))
		return m, tea.Batch(m.goBusy("Checking the server…", scRemote), m.fcBootstrapCmd())
	case scNewVM:
		return m.submitNewVM()
	}
	return m, nil
}

// ---- startup / account servers ----------------------------------------------

var startupItems = []string{"Official Server", "Self-hosted Servers", "Add Server", "Local Mode"}

func (m *Model) keysStartup(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	m.errMsg = ""
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.menuSel, len(startupItems))
	case "1", "2", "3", "4":
		return m.startupChoose(int(s[0] - '1'))
	case "enter":
		return m.startupChoose(m.menuSel)
	case "q", "esc":
		return m, m.shutdown()
	}
	return m, nil
}

func (m *Model) startupChoose(i int) (tea.Model, tea.Cmd) {
	switch i {
	case 0:
		return m.openAccount("Official Server", m.cfg.OfficialServerURL)
	case 1:
		m.screen, m.acctSel = scAccountList, 0
		return m, m.accountServersCmd()
	case 2:
		m.openForm(scAddAccount, []field{
			{label: "Name", placeholder: "my account server"},
			{label: "IP address or URL", placeholder: "accounts.example.com   or   203.0.113.5:3000"},
		})
		return m, textinput.Blink
	default:
		m.local = true
		return m, tea.Batch(m.goBusy("Opening the local vault…", scStartup), m.localVaultCmd())
	}
}

func (m *Model) openAccount(name, url string) (tea.Model, tea.Cmd) {
	if s := m.sessions[url]; s != nil { // signed in earlier in this app run
		m.acct = s
		return m, tea.Batch(m.goBusy("Loading your servers…", scStartup), m.resumeCmd(s))
	}
	c, err := api.New(url)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.acct = &accountSession{name: name, url: url, client: c}
	m.screen, m.menuSel, m.errMsg = scAuthMenu, 0, ""
	return m, nil
}

func (m *Model) keysAccountList(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if m.confirm != "" {
		url := m.confirm
		m.confirm = ""
		if k.String() == "y" {
			return m, tea.Batch(m.goBusy("Removing…", scAccountList), m.deleteAccountServerCmd(url))
		}
		return m, nil
	}
	m.errMsg, m.notice = "", ""
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.acctSel, len(m.accountServers))
	case "enter":
		if m.acctSel < len(m.accountServers) {
			a := m.accountServers[m.acctSel]
			return m.openAccount(a.Name, a.URL)
		}
	case "d":
		if m.acctSel < len(m.accountServers) {
			m.confirm = m.accountServers[m.acctSel].URL
		}
	case "esc", "q":
		m.screen = scStartup
	}
	return m, nil
}

func (m *Model) submitAddAccount() (tea.Model, tea.Cmd) {
	name := m.f.text(0)
	if name == "" {
		m.errMsg = "Give the server a name."
		return m, nil
	}
	url, err := api.NormalizeURL(m.f.text(1))
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	return m, tea.Batch(m.goBusy("Saving…", scAddAccount), m.addAccountServerCmd(name, url))
}

// ---- account auth -------------------------------------------------------------

var authItems = []string{"Log in", "Register", "Back"}

func (m *Model) keysAuthMenu(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	choose := func(i int) (tea.Model, tea.Cmd) {
		switch i {
		case 0:
			m.openLogin("")
		case 1:
			m.openForm(scRegister, []field{
				{label: "Username (letters, digits, . _ -)"},
				{label: "Password (at least 10 characters)", password: true},
				{label: "Confirm password", password: true},
			})
		default:
			m.acct, m.screen = nil, scStartup
			return m, nil
		}
		return m, textinput.Blink
	}
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.menuSel, len(authItems))
	case "1", "2", "3":
		return choose(int(s[0] - '1'))
	case "enter":
		return choose(m.menuSel)
	case "esc", "q":
		m.acct, m.screen = nil, scStartup
	}
	return m, nil
}

// validUsername allows 3-32 letters, digits, dot, underscore and dash.
func validUsername(s string) bool {
	if len(s) < 3 || len(s) > 32 {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-'
		if !ok {
			return false
		}
	}
	return true
}

func (m *Model) submitRegister() (tea.Model, tea.Cmd) {
	user, pw := m.f.text(0), m.f.value(1)
	switch {
	case !validUsername(user):
		m.errMsg = "The username must be 3-32 characters: letters, digits, dot, underscore or dash."
	case len(pw) < 10:
		m.errMsg = "The password must be at least 10 characters."
	case pw != m.f.value(2):
		m.errMsg = "The passwords do not match."
	default:
		m.pending = pendingAuth{username: user, password: pw}
		return m, tea.Batch(m.goBusy("Creating your account…", scRegister), m.registerCmd(user, pw))
	}
	return m, nil
}

func (m *Model) submitLogin() (tea.Model, tea.Cmd) {
	user, pw := m.f.text(0), m.f.value(1)
	if user == "" || pw == "" {
		m.errMsg = "Enter your username and password."
		return m, nil
	}
	m.pending = pendingAuth{username: user, password: pw, keep: m.f.value(2) == "yes"}
	return m, tea.Batch(m.goBusy("Checking your password…", scLogin), m.loginPasswordCmd(user, pw))
}

func (m *Model) submitMaster() (tea.Model, tea.Cmd) {
	pw := m.f.value(0)
	if pw == "" {
		m.errMsg = "Enter the master password."
		return m, nil
	}
	if m.masterCreate {
		if len(pw) < 10 {
			m.errMsg = "The master password must be at least 10 characters."
			return m, nil
		}
		if pw != m.f.value(1) {
			m.errMsg = "The passwords do not match."
			return m, nil
		}
	}
	return m, tea.Batch(m.goBusy("Unlocking…", scMaster), m.localUnlockCmd(pw, m.masterCreate))
}

func (m *Model) submitChangePw() (tea.Model, tea.Cmd) {
	cur, next := m.f.value(0), m.f.value(1)
	switch {
	case cur == "":
		m.errMsg = "Enter your current password."
	case len(next) < 10:
		m.errMsg = "The new password must be at least 10 characters."
	case next != m.f.value(2):
		m.errMsg = "The new passwords do not match."
	default:
		return m, tea.Batch(m.goBusy("Re-encrypting your vault…", scChangePw), m.changePasswordCmd(cur, next))
	}
	return m, nil
}

// ---- saved SSH servers --------------------------------------------------------

func (m *Model) keysSaved(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if m.confirm != "" {
		id := m.confirm
		m.confirm = ""
		if k.String() == "y" {
			return m, tea.Batch(m.goBusy("Deleting…", scSaved), m.deleteServerCmd(id))
		}
		return m, nil
	}
	m.errMsg, m.notice = "", ""
	var rec *servers.Record
	if m.sel < len(m.records) {
		rec = &m.records[m.sel]
	}
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.sel, len(m.records))
	case "enter":
		if rec != nil {
			return m, tea.Batch(m.goBusy("Connecting to "+rec.Name+"…", scSaved), m.sshConnectCmd(*rec, ""))
		}
	case "n":
		m.openServerForm(nil)
		return m, textinput.Blink
	case "e":
		if rec != nil {
			r := *rec
			m.openServerForm(&r)
			return m, textinput.Blink
		}
	case "d":
		if rec != nil {
			m.confirm = rec.ID
		}
	case "p":
		m.openForm(scChangePw, []field{
			{label: "Current password", password: true},
			{label: "New password (at least 10 characters)", password: true},
			{label: "Confirm new password", password: true},
		})
		return m, textinput.Blink
	case "l":
		if m.acct != nil {
			return m, m.logout()
		}
	case "esc", "q":
		return m, m.leaveSession()
	}
	return m, nil
}

func (m *Model) openServerForm(rec *servers.Record) {
	f := []field{
		{label: "Name"},
		{label: "Host (IP address or hostname)"},
		{label: "SSH port", value: "22"},
		{label: "Username"},
		{label: "Authentication (←/→)", choices: []string{"password", "key"}},
		{label: "Password, or path to the private key file", password: true},
		{label: "Host fingerprint (blank = confirm on first connect)", placeholder: "SHA256:..."},
	}
	if rec != nil {
		f[0].value, f[1].value, f[2].value, f[3].value = rec.Name, rec.Host, strconv.Itoa(rec.Port), rec.Username
		f[4].value, f[6].value = string(rec.Auth), rec.Fingerprint
		f[5].placeholder = "leave blank to keep the saved secret"
	}
	m.openForm(scServerForm, f)
	m.editing = rec
	m.syncSecretEcho()
}

// syncSecretEcho masks the secret field for passwords but shows key-file paths.
func (m *Model) syncSecretEcho() {
	if m.f.value(4) == "key" {
		m.f.inputs[5].EchoMode = textinput.EchoNormal
	} else {
		m.f.inputs[5].EchoMode = textinput.EchoPassword
	}
}

func (m *Model) submitServerForm() (tea.Model, tea.Cmd) {
	port, err := strconv.Atoi(m.f.text(2))
	if err != nil {
		m.errMsg = "The port must be a number."
		return m, nil
	}
	auth := servers.AuthMethod(m.f.text(4))
	rec := servers.Record{
		Name: m.f.text(0), Host: m.f.text(1), Port: port, Username: m.f.text(3),
		Auth: auth, Fingerprint: m.f.text(6),
	}
	secret := m.f.value(5)
	if m.editing != nil {
		rec.ID, rec.SecretEnc = m.editing.ID, m.editing.SecretEnc
		if m.editing.Auth != auth && secret == "" {
			m.errMsg = "Enter the new " + string(auth) + " when you change the authentication method."
			return m, nil
		}
	} else if secret == "" {
		m.errMsg = "A password or private key file is required."
		return m, nil
	}
	if err := servers.Validate(rec); err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	if rec.Fingerprint != "" && !strings.HasPrefix(rec.Fingerprint, "SHA256:") {
		m.errMsg = "The fingerprint must look like SHA256:..."
		return m, nil
	}
	if auth == servers.AuthKey && secret != "" {
		pem, err := sshx.ReadKeyFile(secret)
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		secret = string(pem)
	}
	return m, tea.Batch(m.goBusy("Saving…", scServerForm), m.saveServerCmd(servers.Server{Record: rec, Secret: secret}))
}

func (m *Model) keysFingerprint(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	changed := m.hostKey.Known != ""
	switch k.String() {
	case "y":
		if !changed { // a changed key is never accepted from here
			return m, tea.Batch(m.goBusy("Connecting…", scSaved), m.sshConnectCmd(m.hostKeySrv.Record, m.hostKey.Fingerprint))
		}
	case "n", "esc", "q", "enter":
		m.screen = scSaved
	}
	return m, nil
}

// ---- remote menu ------------------------------------------------------------

var remoteItems = []string{"Main Server (terminal)", "Firecracker (microVMs)", "Disconnect"}

func (m *Model) keysRemote(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	choose := func(i int) (tea.Model, tea.Cmd) {
		m.errMsg = ""
		switch i {
		case 0:
			m.screen = scSession
			return m, m.openHostShell()
		case 1:
			sudoPw := ""
			if m.srv.Auth == servers.AuthPassword {
				sudoPw = m.srv.Secret // the common case: the login password is also the sudo password
			}
			m.mgr = firecracker.NewManager(m.client, m.cfg, sudoPw, m.log)
			m.sudoPrompted = false
			return m, tea.Batch(m.goBusy("Checking the server…", scRemote), m.fcBootstrapCmd())
		default:
			return m, m.disconnect()
		}
	}
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.remoteSel, len(remoteItems))
	case "1", "2", "3":
		return choose(int(s[0] - '1'))
	case "enter":
		return choose(m.remoteSel)
	case "esc", "q":
		return m, m.disconnect()
	}
	return m, nil
}

func (m *Model) disconnect() tea.Cmd {
	for _, e := range m.vms {
		e.closeGuest()
	}
	if m.client != nil {
		_ = m.client.Close()
	}
	m.client, m.mgr, m.vms, m.srv = nil, nil, nil, servers.Server{}
	m.screen, m.errMsg = scSaved, ""
	return nil
}

// ---- firecracker dashboard --------------------------------------------------

func (m *Model) keysFirecracker(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if m.confirm != "" {
		c := m.confirm
		m.confirm = ""
		if k.String() != "y" {
			return m, nil
		}
		if c == "install" {
			return m, tea.Batch(m.goBusy("Installing Firecracker on the server (this can take several minutes)…", scFirecracker), m.installCmd())
		}
		if e := m.entry(c); e != nil && !e.busy() {
			e.state, e.err = vmDestroying, ""
			e.closeGuest()
			return m, tea.Batch(m.spinner.Tick, m.destroyCmd(e))
		}
		return m, nil
	}

	m.errMsg, m.notice = "", ""
	e := m.selected()
	switch s := k.String(); s {
	case "up", "k", "down", "j":
		moveSel(s, &m.fsel, len(m.vms))
	case "n":
		if m.statusKnown {
			if miss := m.status.Missing(); len(miss) > 0 {
				m.errMsg = "Cannot create a microVM: missing " + strings.Join(miss, ", ") + "."
				return m, nil
			}
		}
		return m, tea.Batch(m.goBusy("Reading the server's resources…", scFirecracker), m.fcRefreshCmd(true))
	case "i":
		if m.statusKnown && len(m.status.Missing()) == 0 && len(m.templates) > 0 {
			m.notice = "Firecracker, the kernel and an OS template are already installed."
			return m, nil
		}
		m.confirm = "install"
	case "enter":
		return m.enterSelected()
	case "d":
		if e != nil {
			if e.busy() {
				m.errMsg = e.id + " is busy; wait for it to finish."
			} else {
				m.confirm = e.id
			}
		}
	case "s":
		if e != nil && !e.busy() && e.vm != nil && e.keys != nil && (e.state == vmStopped || e.state == vmFailed) {
			e.state, e.label, e.err = vmStarting, "starting…", ""
			return m, tea.Batch(m.spinner.Tick, m.controlCmd(e, "start"))
		}
		m.errMsg = "Only a stopped microVM that has a local key can be started."
	case "x":
		if e != nil && !e.busy() && e.vm != nil && (e.state == vmRunning || e.state == vmNoKey) {
			e.state, e.label, e.err = vmStopping, "stopping…", ""
			e.closeGuest()
			return m, tea.Batch(m.spinner.Tick, m.controlCmd(e, "stop"))
		}
		m.errMsg = "Only a running microVM can be stopped."
	case "r":
		if e != nil && !e.busy() && e.vm != nil && e.keys != nil && e.state == vmRunning {
			e.state, e.label, e.err = vmStarting, "restarting…", ""
			e.closeGuest()
			return m, tea.Batch(m.spinner.Tick, m.controlCmd(e, "restart"))
		}
		m.errMsg = "Only a running microVM can be restarted."
	case "esc", "q":
		for _, v := range m.vms {
			v.closeGuest()
		}
		m.vms, m.screen = nil, scRemote
	}
	return m, nil
}

func (m *Model) enterSelected() (tea.Model, tea.Cmd) {
	e := m.selected()
	if e == nil {
		return m, nil
	}
	if e.state != vmRunning {
		m.errMsg = fmt.Sprintf("%s is %s; only running microVMs can be opened.", e.id, e.stateText())
		return m, nil
	}
	if e.busy() {
		return m, nil
	}
	if e.guest != nil {
		m.screen = scSession
		return m, m.openShell(e)
	}
	e.working, e.label, e.err = true, "reconnecting…", ""
	return m, tea.Batch(m.spinner.Tick, m.dialGuestCmd(e, true, 15*time.Second))
}

func (m *Model) templateByName(name string) (firecracker.Template, bool) {
	for _, t := range m.templates {
		if t.Name == name {
			return t, true
		}
	}
	return firecracker.Template{}, false
}

func (m *Model) openNewVMForm() {
	names := make([]string, len(m.templates))
	for i, t := range m.templates {
		names[i] = t.Name
	}
	minDisk := max(firecracker.MinDiskMiB, m.templates[0].MinDiskMiB)
	// Any disk size from the template's minimum up works: the disk is built at the size you enter.
	defDisk := min(max(2048, minDisk), max(m.limits.DiskMiB, minDisk))
	m.openForm(scNewVM, []field{
		{label: "OS template (←/→)", choices: names},
		{label: fmt.Sprintf("RAM in MiB   (max %d)", m.limits.MemMiB), value: strconv.Itoa(min(512, m.limits.MemMiB))},
		{label: fmt.Sprintf("Disk in MiB  (max %d)", m.limits.DiskMiB), value: strconv.Itoa(defDisk)},
		{label: fmt.Sprintf("CPU cores    (max %d)", min(m.limits.CPUs, firecracker.MaxVCPUs)), value: strconv.Itoa(min(1, m.limits.CPUs))},
	})
}

func (m *Model) submitNewVM() (tea.Model, tea.Cmd) {
	tpl, ok := m.templateByName(m.f.value(0))
	ram, e1 := strconv.Atoi(m.f.text(1))
	disk, e2 := strconv.Atoi(m.f.text(2))
	cpu, e3 := strconv.Atoi(m.f.text(3))
	if !ok || e1 != nil || e2 != nil || e3 != nil {
		m.errMsg = "RAM, disk and CPU cores must be whole numbers."
		return m, nil
	}
	spec := firecracker.Spec{VCPUs: cpu, MemMiB: ram, DiskMiB: disk, Template: tpl.Name}
	limits := m.limits
	limits.MinDiskMiB = tpl.MinDiskMiB
	if err := spec.Validate(limits); err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	id, err := firecracker.NewVMID()
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	e := &vmEntry{id: id, spec: spec, state: vmCreating, label: "generating SSH key pair…"}
	m.vms = append(m.vms, e)
	m.fsel = len(m.vms) - 1
	m.screen, m.errMsg = scFirecracker, ""
	return m, tea.Batch(m.spinner.Tick, m.keygenCmd(e))
}
