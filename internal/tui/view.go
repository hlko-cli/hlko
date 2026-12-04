package tui

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// View implements tea.Model.
func (m *Model) View() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Firecracker microVM Launcher") + "\n")

	switch m.state {
	case stateLogin:
		b.WriteString(styleSubtitle.Render("Log in to the server that runs Firecracker") + "\n\n")
		b.WriteString(m.login.view() + "\n")
		b.WriteString(m.errorLine())
		b.WriteString("\n" + styleHelp.Render("tab/↑↓ move  •  enter next / connect  •  ctrl+c quit"))

	case stateConnecting:
		b.WriteString("\n" + m.spinner.View() + fmt.Sprintf(" Connecting to %s@%s and checking resources…", m.creds.User, m.hostPort()))

	case stateResources:
		b.WriteString(styleSubtitle.Render(fmt.Sprintf("Connected to %s@%s", m.creds.User, m.hostPort())) + "\n")
		b.WriteString(styleSubtitle.Render(fmt.Sprintf("Host: %d CPUs · %d MiB RAM available · %d MiB disk free",
			m.limits.CPUs, m.limits.MemMiB, m.limits.DiskMiB)) + "\n\n")
		b.WriteString(m.resources.view() + "\n")
		b.WriteString(m.errorLine())
		b.WriteString("\n" + styleHelp.Render("tab/↑↓ move  •  enter next / create microVM  •  esc disconnect  •  ctrl+c quit"))

	case stateProvisioning:
		b.WriteString(styleSubtitle.Render(fmt.Sprintf("Creating %s: %d vCPU · %d MiB RAM · %d MiB disk",
			m.vmID, m.spec.VCPUs, m.spec.MemMiB, m.spec.DiskMiB)) + "\n\n")
		b.WriteString(m.renderSteps())

	case stateSession:
		b.WriteString("\n" + m.spinner.View() + " Opening shell…")

	case stateEnded:
		b.WriteString(styleSubtitle.Render("Shell closed. The microVM is still running.") + "\n\n")
		b.WriteString(m.errorLine())
		b.WriteString("Reconnect later from any terminal with:\n")
		b.WriteString(styleCode.Render(m.sshHint()) + "\n\n")
		b.WriteString(styleHelp.Render("r reopen shell  •  d destroy microVM & quit  •  q quit (leave running)"))

	case stateFailed:
		b.WriteString("\n")
		if len(m.steps) > 0 {
			b.WriteString(m.renderSteps() + "\n")
		}
		b.WriteString(m.errorLine())
		keys := []string{"q quit"}
		if m.vm != nil {
			keys = append([]string{"d destroy microVM & quit"}, keys...)
		} else {
			keys = append([]string{"b back"}, keys...)
		}
		b.WriteString(styleHelp.Render(strings.Join(keys, "  •  ")))

	case stateDestroying:
		b.WriteString("\n" + m.spinner.View() + " Destroying microVM and cleaning up…")
	}

	box := styleBox.Render(b.String())
	if m.width > 0 && m.height > 0 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

func (m *Model) errorLine() string {
	if m.errMsg == "" {
		return ""
	}
	return styleErr.Render(m.errMsg) + "\n"
}

func (m *Model) renderSteps() string {
	var b strings.Builder
	for _, s := range m.steps {
		switch s.status {
		case statusPending:
			b.WriteString(styleHelp.Render("· " + s.label))
		case statusRunning:
			b.WriteString(m.spinner.View() + " " + s.label)
		case statusDone:
			b.WriteString(styleOK.Render("✓") + " " + s.label)
		case statusFailed:
			b.WriteString(styleErr.Render("✗") + " " + s.label)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (m *Model) hostPort() string {
	return net.JoinHostPort(m.creds.Host, strconv.Itoa(m.creds.Port))
}

// sshHint is the equivalent plain-OpenSSH command for reaching the microVM
// through the host with the generated key.
func (m *Model) sshHint() string {
	if m.keys == nil || m.vm == nil {
		return ""
	}
	return fmt.Sprintf("ssh -i %s -J %s@%s root@%s", m.keys.PrivatePath, m.creds.User, m.hostPort(), m.vm.GuestIP)
}
