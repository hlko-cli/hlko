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

	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/sshx"
)

type state int

const (
	stateLogin state = iota
	stateConnecting
	stateDashboard
	stateNewVM
	stateSession
)

// Model is the root Bubble Tea model.
type Model struct {
	ctx    context.Context
	cancel context.CancelFunc
	cfg    config.Config
	log    *slog.Logger

	state         state
	width, height int
	spinner       spinner.Model
	errMsg        string // transient notice for the current screen

	login form
	newVM form

	creds  sshx.Credentials
	client *sshx.Client
	mgr    *firecracker.Manager
	limits firecracker.HostLimits

	vms       []*vmEntry
	sel       int
	confirmID string // VM awaiting a destroy confirmation
}

// New builds the initial model.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) *Model {
	ctx, cancel := context.WithCancel(ctx)
	sp := spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(styleAccent))
	return &Model{
		ctx: ctx, cancel: cancel, cfg: cfg, log: log, spinner: sp,
		login: newForm([]field{
			{label: "Username", placeholder: "ubuntu"},
			{label: "Server IP address or hostname", placeholder: "192.168.122.10  or  ec2-3-81-87-140.compute-1.amazonaws.com"},
			{label: "Password or .pem key file path", placeholder: "password, or ~/for-firecracker.pem", password: true},
		}),
	}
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

	case connectedMsg:
		m.client, m.mgr, m.limits, m.vms = msg.client, msg.mgr, msg.limits, msg.vms
		m.sel, m.errMsg = 0, ""
		m.state = stateDashboard
		return m, nil

	case connectFailedMsg:
		m.log.Warn("connect failed", "err", msg.err)
		m.state = stateLogin
		m.errMsg = msg.err.Error()
		m.login.inputs[2].SetValue("")
		return m, m.login.setFocus(2)

	case limitsMsg:
		if m.state != stateDashboard {
			return m, nil
		}
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.limits = msg.limits
		m.openNewVMForm()
		return m, textinput.Blink

	case keysReadyMsg:
		e := m.entry(msg.id)
		if e == nil {
			return m, nil
		}
		e.keys = msg.keys
		e.label = "creating microVM on the host (disk, key, network, boot)…"
		return m, m.provisionCmd(e)

	case provisionedMsg:
		e := m.entry(msg.id)
		if e == nil {
			return m, nil
		}
		e.vm = msg.vm
		e.label = "waiting for the microVM's SSH…"
		return m, m.dialGuestCmd(e, false, m.cfg.BootTimeout)

	case guestReadyMsg:
		e := m.entry(msg.id)
		if e == nil {
			_ = msg.guest.Close()
			return m, nil
		}
		e.guest, e.working, e.err = msg.guest, false, ""
		if e.state == vmCreating {
			e.state = vmRunning
		}
		if msg.open {
			m.state = stateSession
			return m, m.openShell(e)
		}
		return m, nil

	case guestFailedMsg:
		e := m.entry(msg.id)
		if e == nil {
			return m, nil
		}
		m.log.Warn("guest connect failed", "id", e.id, "err", msg.err)
		e.working = false
		e.err = msg.err.Error()
		if e.state == vmCreating {
			e.state = vmFailed // the VM exists but never became reachable; it can be destroyed
		}
		return m, nil

	case stepFailedMsg:
		e := m.entry(msg.id)
		if e == nil {
			return m, nil
		}
		m.log.Error("create step failed", "id", e.id, "err", msg.err)
		e.state, e.err = vmFailed, msg.err.Error()
		if e.vm == nil && e.keys != nil { // nothing was created remotely; drop the unused key
			_ = os.RemoveAll(m.keyDir(e.id))
			e.keys = nil
		}
		return m, nil

	case sessionEndedMsg:
		m.state = stateDashboard
		if e := m.entry(msg.id); e != nil && msg.err != nil {
			e.err = "session error: " + msg.err.Error()
			e.closeGuest() // probably a dead connection; the next enter reconnects
		}
		return m, nil

	case destroyedMsg:
		e := m.entry(msg.id)
		if e == nil {
			return m, nil
		}
		if msg.err != nil {
			e.state, e.err = vmFailed, msg.err.Error()
			return m, nil
		}
		m.removeEntry(msg.id)
		return m, nil
	}

	switch m.state {
	case stateLogin:
		return m.updateLogin(msg)
	case stateDashboard:
		return m.updateDashboard(msg)
	case stateNewVM:
		return m.updateNewVM(msg)
	}
	return m, nil
}

func (m *Model) busy() bool {
	if m.state == stateConnecting {
		return true
	}
	for _, e := range m.vms {
		if e.busy() {
			return true
		}
	}
	return false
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
	if m.sel < 0 || m.sel >= len(m.vms) {
		return nil
	}
	return m.vms[m.sel]
}

func (m *Model) removeEntry(id string) {
	for i, e := range m.vms {
		if e.id == id {
			e.closeGuest()
			m.vms = append(m.vms[:i], m.vms[i+1:]...)
			break
		}
	}
	if m.sel >= len(m.vms) {
		m.sel = max(len(m.vms)-1, 0)
	}
}

// shutdown cancels in-flight work, closes connections and quits. Running
// microVMs are left running; they are rediscovered on the next login.
func (m *Model) shutdown() tea.Cmd {
	m.cancel()
	for _, e := range m.vms {
		e.closeGuest()
	}
	if m.client != nil {
		_ = m.client.Close()
	}
	return tea.Quit
}

// ---- login ------------------------------------------------------------------

func (m *Model) updateLogin(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "tab", "down":
			return m, m.login.next()
		case "shift+tab", "up":
			return m, m.login.prev()
		case "enter":
			if !m.login.onLast() {
				return m, m.login.next()
			}
			return m.submitLogin()
		}
	}
	cmd := m.login.update(msg)
	m.syncSecretEcho()
	return m, cmd
}

// syncSecretEcho masks the secret field like a password unless it looks like
// a key-file path, which is shown in clear so it can be checked.
func (m *Model) syncSecretEcho() {
	in := &m.login.inputs[2]
	if sshx.LooksLikePath(in.Value()) {
		in.EchoMode = textinput.EchoNormal
	} else {
		in.EchoMode = textinput.EchoPassword
	}
}

func (m *Model) submitLogin() (tea.Model, tea.Cmd) {
	user := strings.TrimSpace(m.login.value(0))
	addr := m.login.value(1)
	pass := m.login.value(2)
	if user == "" || strings.TrimSpace(addr) == "" || pass == "" {
		m.errMsg = "Username, server address and password (or .pem path) are all required."
		return m, nil
	}
	host, port, err := sshx.ParseTarget(addr, m.cfg.DefaultSSHPort)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	password, keyPath, err := sshx.ParseSecret(pass)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.creds = sshx.Credentials{Host: host, Port: port, User: user, Password: password, KeyPath: keyPath}
	m.errMsg = ""
	m.state = stateConnecting
	return m, tea.Batch(m.spinner.Tick, m.connectCmd(m.creds))
}

// ---- dashboard --------------------------------------------------------------

func (m *Model) updateDashboard(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}

	if m.confirmID != "" { // destroy confirmation: only "y" proceeds
		id := m.confirmID
		m.confirmID = ""
		if e := m.entry(id); k.String() == "y" && e != nil && !e.busy() {
			e.state, e.err = vmDestroying, ""
			e.closeGuest()
			return m, tea.Batch(m.spinner.Tick, m.destroyCmd(e))
		}
		return m, nil
	}

	m.errMsg = ""
	switch k.String() {
	case "up", "k":
		if m.sel > 0 {
			m.sel--
		}
	case "down", "j":
		if m.sel < len(m.vms)-1 {
			m.sel++
		}
	case "n":
		return m, m.refreshLimitsCmd()
	case "enter":
		return m.enterSelected()
	case "d":
		if e := m.selected(); e != nil {
			if e.busy() {
				m.errMsg = e.id + " is busy; wait for it to finish."
			} else {
				m.confirmID = e.id
			}
		}
	case "q":
		return m, m.shutdown()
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
		m.state = stateSession
		return m, m.openShell(e)
	}
	e.working, e.label, e.err = true, "reconnecting through the host…", ""
	return m, tea.Batch(m.spinner.Tick, m.dialGuestCmd(e, true, 15*time.Second))
}

// ---- new microVM form -------------------------------------------------------

func (m *Model) openNewVMForm() {
	m.errMsg = ""
	m.state = stateNewVM
	m.newVM = newForm([]field{
		{label: fmt.Sprintf("RAM in MiB   (max %d)", m.limits.MemMiB), value: strconv.Itoa(min(512, m.limits.MemMiB))},
		{label: fmt.Sprintf("Disk in MiB  (max %d)", m.limits.DiskMiB), value: strconv.Itoa(min(2048, m.limits.DiskMiB))},
		{label: fmt.Sprintf("CPU cores    (max %d)", min(m.limits.CPUs, firecracker.MaxVCPUs)), value: strconv.Itoa(min(1, m.limits.CPUs))},
	})
}

func (m *Model) updateNewVM(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "tab", "down":
			return m, m.newVM.next()
		case "shift+tab", "up":
			return m, m.newVM.prev()
		case "esc":
			m.errMsg = ""
			m.state = stateDashboard
			return m, nil
		case "enter":
			if !m.newVM.onLast() {
				return m, m.newVM.next()
			}
			return m.submitNewVM()
		}
	}
	return m, m.newVM.update(msg)
}

func (m *Model) submitNewVM() (tea.Model, tea.Cmd) {
	ram, e1 := strconv.Atoi(strings.TrimSpace(m.newVM.value(0)))
	disk, e2 := strconv.Atoi(strings.TrimSpace(m.newVM.value(1)))
	cpu, e3 := strconv.Atoi(strings.TrimSpace(m.newVM.value(2)))
	if e1 != nil || e2 != nil || e3 != nil {
		m.errMsg = "RAM, disk and CPU cores must be whole numbers."
		return m, nil
	}
	spec := firecracker.Spec{VCPUs: cpu, MemMiB: ram, DiskMiB: disk}
	if err := spec.Validate(m.limits); err != nil {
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
	m.sel = len(m.vms) - 1
	m.errMsg = ""
	m.state = stateDashboard
	return m, tea.Batch(m.spinner.Tick, m.keygenCmd(e))
}
