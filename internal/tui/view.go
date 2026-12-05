package tui

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	styleFrame = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(0, 1)
	styleSel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(colorAccent)
)

// View implements tea.Model.
func (m *Model) View() string {
	switch m.state {
	case stateDashboard:
		return m.dashboardView()
	case stateSession:
		return "" // the terminal belongs to the shell right now
	}
	return m.centered(m.dialogBody())
}

func (m *Model) centered(body string) string {
	box := styleBox.Render(body)
	if m.width > 0 && m.height > 0 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

func (m *Model) dialogBody() string {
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
	case stateNewVM:
		b.WriteString(styleSubtitle.Render("New microVM on "+m.creds.User+"@"+m.hostPort()) + "\n")
		b.WriteString(styleSubtitle.Render(fmt.Sprintf("Host now: %d CPUs · %d MiB RAM available · %d MiB disk free",
			m.limits.CPUs, m.limits.MemMiB, m.limits.DiskMiB)) + "\n\n")
		b.WriteString(m.newVM.view() + "\n")
		b.WriteString(m.errorLine())
		b.WriteString("\n" + styleHelp.Render("tab/↑↓ move  •  enter next / create  •  esc back  •  ctrl+c quit"))
	}
	return b.String()
}

// dashboardView fills the whole terminal: header, VM table, detail pane, footer.
func (m *Model) dashboardView() string {
	w, h := m.width, m.height
	if w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	inner := max(w-4, 20) // minus border (2) and padding (2)

	// Header: title on the left, host summary on the right.
	title := styleTitle.Render("Firecracker microVM Launcher")
	summary := fmt.Sprintf("%s@%s · host: %d CPU · %d MiB RAM · %d MiB disk free",
		m.creds.User, m.hostPort(), m.limits.CPUs, m.limits.MemMiB, m.limits.DiskMiB)
	gap := inner - lipgloss.Width(title) - len([]rune(summary))
	head := title
	if gap >= 1 {
		head += strings.Repeat(" ", gap) + styleSubtitle.Render(summary)
	}

	const (
		wID, wState, wCPU, wRAM, wDisk = 12, 14, 6, 11, 11
	)
	tableHead := styleLabel.Render(trunc(
		pad("ID", wID)+pad("STATE", wState)+pad("vCPU", wCPU)+pad("RAM", wRAM)+pad("DISK", wDisk)+"GUEST IP", inner))

	// Rows, scrolled so the selection stays visible.
	listH := max(h-12, 1)
	start := 0
	if m.sel >= listH {
		start = m.sel - listH + 1
	}
	end := min(start+listH, len(m.vms))
	var rows []string
	if len(m.vms) == 0 {
		rows = append(rows, styleHelp.Render("No microVMs yet. Press n to create one."))
	}
	for i := start; i < end; i++ {
		e := m.vms[i]
		ip := "-"
		if e.vm != nil {
			ip = e.vm.GuestIP
		}
		idc := pad(e.id, wID)
		stc := pad(e.stateText(), wState)
		rest := pad(strconv.Itoa(e.spec.VCPUs), wCPU) +
			pad(fmt.Sprintf("%d MiB", e.spec.MemMiB), wRAM) +
			pad(fmt.Sprintf("%d MiB", e.spec.DiskMiB), wDisk) + ip
		if i == m.sel {
			rows = append(rows, styleSel.Render(pad(trunc(idc+stc+rest, inner), inner)))
			continue
		}
		rows = append(rows, idc+stateStyle(e).Render(stc)+trunc(rest, max(inner-wID-wState, 0)))
	}
	for len(rows) < listH {
		rows = append(rows, "")
	}

	lines := []string{head, "", tableHead}
	lines = append(lines, rows...)
	lines = append(lines, styleHelp.Render(strings.Repeat("─", inner)))
	lines = append(lines, m.detailLines(inner)...)
	lines = append(lines, m.footer(inner))

	return styleFrame.Width(w - 2).Height(h - 2).Render(strings.Join(lines, "\n"))
}

// detailLines returns exactly five lines describing the selected microVM.
func (m *Model) detailLines(inner int) []string {
	var out []string
	if e := m.selected(); e != nil {
		out = append(out, styleLabelFocus.Render(e.id)+styleHelp.Render(" · "+e.stateText()))
		if e.busy() {
			out = append(out, m.spinner.View()+" "+trunc(e.label, inner-2))
		}
		if e.keys != nil && e.vm != nil {
			out = append(out, styleHelp.Render(trunc("ssh -i "+e.keys.PrivatePath+" -J "+m.creds.User+"@"+m.hostPort()+" root@"+e.vm.GuestIP, inner)))
		}
		if e.err != "" {
			first, _, _ := strings.Cut(e.err, "\n")
			out = append(out, styleErr.Render(trunc(first, inner)))
		}
	}
	if m.errMsg != "" {
		out = append(out, styleErr.Render(trunc(m.errMsg, inner)))
	}
	for len(out) < 5 {
		out = append(out, "")
	}
	return out[:5]
}

func (m *Model) footer(inner int) string {
	if m.confirmID != "" {
		return styleErr.Render(trunc(fmt.Sprintf("Destroy %s and delete its disk and key? Press y to confirm, any other key to cancel.", m.confirmID), inner))
	}
	return styleHelp.Render(trunc("↑/↓ select  •  enter open shell  •  n new microVM  •  d destroy  •  q quit (VMs keep running)", inner))
}

func stateStyle(e *vmEntry) lipgloss.Style {
	switch e.state {
	case vmRunning:
		return styleOK
	case vmFailed, vmNoKey:
		return styleErr
	case vmCreating, vmDestroying:
		return styleAccent
	}
	return styleHelp
}

func (m *Model) errorLine() string {
	if m.errMsg == "" {
		return ""
	}
	return styleErr.Render(m.errMsg) + "\n"
}

func (m *Model) hostPort() string {
	return net.JoinHostPort(m.creds.Host, strconv.Itoa(m.creds.Port))
}

// pad right-pads (or truncates) s to exactly w runes.
func pad(s string, w int) string {
	r := []rune(s)
	if len(r) > w {
		r = r[:w]
	}
	return string(r) + strings.Repeat(" ", w-len(r))
}

// trunc cuts s to at most w runes.
func trunc(s string, w int) string {
	r := []rune(s)
	if w < 0 {
		w = 0
	}
	if len(r) > w {
		return string(r[:w])
	}
	return s
}
