// Package tui implements the Bubble Tea user interface.
package tui

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/crypto/ssh"

	"github.com/saumyadip/fc-launcher/internal/config"
	"github.com/saumyadip/fc-launcher/internal/firecracker"
	"github.com/saumyadip/fc-launcher/internal/keygen"
	"github.com/saumyadip/fc-launcher/internal/sshx"
)

type state int

const (
	stateLogin state = iota
	stateConnecting
	stateResources
	stateProvisioning
	stateSession
	stateEnded
	stateFailed
	stateDestroying
)

type stepStatus int

const (
	statusPending stepStatus = iota
	statusRunning
	statusDone
	statusFailed
)

type step struct {
	label  string
	status stepStatus
}

// Model is the root Bubble Tea model.
type Model struct {
	ctx    context.Context
	cancel context.CancelFunc
	cfg    config.Config
	log    *slog.Logger

	state         state
	width, height int
	spinner       spinner.Model
	errMsg        string

	login     form
	resources form

	creds  sshx.Credentials
	client *sshx.Client
	mgr    *firecracker.Manager
	limits firecracker.HostLimits

	spec  firecracker.Spec
	vmID  string
	keys  *keygen.KeyPair
	vm    *firecracker.VM
	guest *ssh.Client
	steps []step
}

// New builds the initial model.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) *Model {
	ctx, cancel := context.WithCancel(ctx)
	sp := spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(styleAccent))
	return &Model{
		ctx: ctx, cancel: cancel, cfg: cfg, log: log, spinner: sp,
		login: newForm([]field{
			{label: "Username", placeholder: "ubuntu"},
			{label: "Server IP address", placeholder: "192.168.122.10   (or ip:port)"},
			{label: "Password", password: true},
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
		m.client, m.mgr, m.limits = msg.client, msg.mgr, msg.limits
		m.errMsg = ""
		m.state = stateResources
		m.resources = newForm([]field{
			{label: fmt.Sprintf("RAM in MiB   (max %d)", m.limits.MemMiB), value: strconv.Itoa(min(512, m.limits.MemMiB))},
			{label: fmt.Sprintf("Disk in MiB  (max %d)", m.limits.DiskMiB), value: strconv.Itoa(min(2048, m.limits.DiskMiB))},
			{label: fmt.Sprintf("CPU cores    (max %d)", min(m.limits.CPUs, firecracker.MaxVCPUs)), value: strconv.Itoa(min(1, m.limits.CPUs))},
		})
		return m, textinput.Blink

	case connectFailedMsg:
		m.log.Warn("connect failed", "err", msg.err)
		m.state = stateLogin
		m.errMsg = msg.err.Error()
		m.login.inputs[2].SetValue("")
		return m, m.login.setFocus(2)

	case keysReadyMsg:
		m.keys = msg.keys
		m.setStep(idxKeygen, statusDone)
		m.setStep(idxProvision, statusRunning)
		return m, m.provisionCmd()

	case provisionedMsg:
		m.vm = msg.vm
		m.setStep(idxProvision, statusDone)
		m.setStep(idxConnect, statusRunning)
		return m, m.waitGuestCmd()

	case guestReadyMsg:
		m.guest = msg.guest
		m.setStep(idxConnect, statusDone)
		m.state = stateSession
		return m, m.openShell()

	case stepFailedMsg:
		m.log.Error("step failed", "step", msg.step, "err", msg.err)
		m.setStep(msg.step, statusFailed)
		m.errMsg = msg.err.Error()
		m.state = stateFailed
		if m.vm == nil && m.keys != nil { // nothing was created remotely; drop the unused key
			_ = os.RemoveAll(m.keyDir())
			m.keys = nil
		}
		return m, nil

	case sessionEndedMsg:
		m.state = stateEnded
		m.errMsg = ""
		if msg.err != nil {
			m.errMsg = "Session ended with error: " + msg.err.Error()
		}
		return m, nil

	case destroyedMsg:
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			m.state = stateFailed
			return m, nil
		}
		m.vm = nil
		return m, m.shutdown()
	}

	switch m.state {
	case stateLogin:
		return m.updateLogin(msg)
	case stateResources:
		return m.updateResources(msg)
	case stateEnded:
		return m.updateEnded(msg)
	case stateFailed:
		return m.updateFailed(msg)
	}
	return m, nil
}

func (m *Model) busy() bool {
	return m.state == stateConnecting || m.state == stateProvisioning || m.state == stateDestroying
}

func (m *Model) setStep(i int, s stepStatus) { m.steps[i].status = s }

// shutdown cancels in-flight work, closes connections and quits. A running
// microVM is intentionally left running unless the user destroyed it.
func (m *Model) shutdown() tea.Cmd {
	m.cancel()
	if m.guest != nil {
		_ = m.guest.Close()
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
	return m, m.login.update(msg)
}

func (m *Model) submitLogin() (tea.Model, tea.Cmd) {
	user := strings.TrimSpace(m.login.value(0))
	addr := m.login.value(1)
	pass := m.login.value(2)
	if user == "" || strings.TrimSpace(addr) == "" || pass == "" {
		m.errMsg = "Username, server address and password are all required."
		return m, nil
	}
	host, port, err := sshx.ParseTarget(addr, m.cfg.DefaultSSHPort)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.creds = sshx.Credentials{Host: host, Port: port, User: user, Password: pass}
	m.errMsg = ""
	m.state = stateConnecting
	return m, tea.Batch(m.spinner.Tick, m.connectCmd(m.creds))
}

// ---- resources --------------------------------------------------------------

func (m *Model) updateResources(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyMsg); ok {
		switch k.String() {
		case "tab", "down":
			return m, m.resources.next()
		case "shift+tab", "up":
			return m, m.resources.prev()
		case "esc": // disconnect and go back to the login screen
			if m.client != nil {
				_ = m.client.Close()
				m.client = nil
			}
			m.errMsg = ""
			m.state = stateLogin
			return m, m.login.setFocus(2)
		case "enter":
			if !m.resources.onLast() {
				return m, m.resources.next()
			}
			return m.submitResources()
		}
	}
	return m, m.resources.update(msg)
}

func (m *Model) submitResources() (tea.Model, tea.Cmd) {
	ram, e1 := strconv.Atoi(strings.TrimSpace(m.resources.value(0)))
	disk, e2 := strconv.Atoi(strings.TrimSpace(m.resources.value(1)))
	cpu, e3 := strconv.Atoi(strings.TrimSpace(m.resources.value(2)))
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
	m.spec, m.vmID, m.errMsg = spec, id, ""
	m.vm, m.keys, m.guest = nil, nil, nil
	m.steps = []step{
		{label: "Generate SSH key pair locally"},
		{label: "Create microVM on the host (disk, key, network, boot)"},
		{label: "Connect to the microVM through the host (SSH jump)"},
	}
	m.setStep(idxKeygen, statusRunning)
	m.state = stateProvisioning
	return m, tea.Batch(m.spinner.Tick, m.keygenCmd())
}

// ---- ended / failed ---------------------------------------------------------

func (m *Model) updateEnded(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "r":
		m.errMsg = ""
		m.state = stateSession
		return m, m.openShell()
	case "d":
		m.state = stateDestroying
		return m, tea.Batch(m.spinner.Tick, m.destroyCmd())
	case "q":
		return m, m.shutdown()
	}
	return m, nil
}

func (m *Model) updateFailed(msg tea.Msg) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	switch k.String() {
	case "b":
		if m.vm == nil {
			m.errMsg = ""
			m.state = stateResources
			return m, textinput.Blink
		}
	case "d":
		if m.vm != nil {
			m.errMsg = ""
			m.state = stateDestroying
			return m, tea.Batch(m.spinner.Tick, m.destroyCmd())
		}
	case "q":
		return m, m.shutdown()
	}
	return m, nil
}
