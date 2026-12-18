package tui

import (
	"fmt"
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
	switch m.screen {
	case scSession:
		return "" // the terminal belongs to the shell right now
	case scFirecracker:
		return m.dashboardView()
	case scSaved:
		return m.savedView()
	case scAccountList:
		return m.accountListView()
	}
	return m.centered(m.dialogBody())
}

func (m *Model) size() (int, int) {
	if m.width <= 0 || m.height <= 0 {
		return 80, 24
	}
	return m.width, m.height
}

func (m *Model) centered(body string) string {
	box := styleBox.Render(body)
	if m.width > 0 && m.height > 0 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

func (m *Model) menu(items []string, sel int) string {
	var b strings.Builder
	for i, label := range items {
		if i == sel {
			b.WriteString(styleSel.Render(fmt.Sprintf("▸ %d  %s", i+1, label)) + "\n")
		} else {
			b.WriteString(fmt.Sprintf("  %d  %s\n", i+1, label))
		}
	}
	return b.String()
}

func (m *Model) accountName() string {
	if m.acct != nil {
		return m.acct.name
	}
	return "Local Mode"
}

// dialogBody renders the centered dialogs: menus, forms, prompts, spinner.
func (m *Model) dialogBody() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Firecracker microVM Launcher") + "\n")
	sub := func(s string) { b.WriteString(styleSubtitle.Render(s) + "\n\n") }
	notice := func() {
		if m.notice != "" {
			b.WriteString(styleOK.Render(m.notice) + "\n")
		}
		b.WriteString(m.errorLine())
	}
	help := func(s string) { b.WriteString("\n" + styleHelp.Render(s)) }
	formHelp := "tab/↑↓ move  •  enter next / submit  •  esc back  •  ctrl+c quit"

	switch m.screen {
	case scStartup:
		sub("Manage SSH servers and Firecracker microVMs")
		b.WriteString(m.menu(startupItems, m.menuSel))
		notice()
		help("↑/↓ or 1-4 choose  •  enter select  •  q quit")
	case scAuthMenu:
		sub(m.acct.name + "  ·  " + m.acct.url)
		b.WriteString(m.menu(authItems, m.menuSel))
		help("↑/↓ or 1-3 choose  •  enter select  •  esc back")
	case scAddAccount:
		sub("Add a self-hosted account server")
		b.WriteString(m.f.view() + "\n")
		notice()
		help(formHelp)
	case scRegister:
		sub("Create an account on " + m.accountName())
		b.WriteString(m.f.view() + "\n")
		notice()
		help(formHelp)
	case scLogin:
		sub("Log in to " + m.accountName())
		b.WriteString(m.f.view() + "\n")
		notice()
		help(formHelp)
	case scLoginOTP:
		sub("Two-step verification: enter the 6-digit code from your authenticator app")
		b.WriteString(m.f.view() + "\n")
		notice()
		help("enter continue  •  esc back to login")
	case scTOTPSetup:
		b.WriteString(m.totpBody())
	case scMaster:
		sub("Local Mode: credentials are encrypted on this machine")
		b.WriteString(m.f.view() + "\n")
		notice()
		if m.masterCreate {
			help("tab/↑↓ move  •  enter create  •  esc back")
		} else {
			help("enter unlock  •  ctrl+r forgot password  •  esc back")
		}
	case scResetConfirm:
		b.WriteString("\n" + styleErr.Render("Reset the master password?") + "\n\n")
		b.WriteString("Your saved Local Mode servers and their passwords/keys are encrypted\nwith the old master password, so they cannot be recovered.\n")
		b.WriteString(styleErr.Render("Resetting permanently deletes all of them.") + "\n")
		b.WriteString("Account servers and online accounts are not affected.\n\n")
		b.WriteString(m.f.view() + "\n")
		notice()
		help("enter delete everything and set a new password  •  esc go back")
	case scServerForm:
		if m.editing != nil {
			sub("Edit server")
		} else {
			sub("Add a server")
		}
		b.WriteString(m.f.view() + "\n")
		notice()
		help("tab/↑↓ move  •  ←/→ change choice  •  enter next / save  •  esc cancel")
	case scChangePw:
		sub("Change the password for " + m.accountName())
		b.WriteString(m.f.view() + "\n")
		notice()
		help(formHelp)
	case scSudo:
		sub("sudo needs a password to manage microVMs on " + m.srv.Name)
		b.WriteString(m.f.view() + "\n")
		notice()
		help("enter continue  •  esc back")
	case scNewVM:
		sub("New microVM on " + m.hostLabel())
		b.WriteString(styleSubtitle.Render(fmt.Sprintf("Host now: %d CPUs · %d MiB RAM available · %d MiB disk free",
			m.limits.CPUs, m.limits.MemMiB, m.limits.DiskMiB)) + "\n\n")
		b.WriteString(m.f.view() + "\n")
		if t, ok := m.templateByName(m.f.value(0)); ok && t.MinDiskMiB > 0 {
			b.WriteString(styleHelp.Render(fmt.Sprintf("This template needs at least %d MiB of disk; any size above that works.", max(t.MinDiskMiB, 1))) + "\n")
		}
		notice()
		help("tab/↑↓ move  •  ←/→ change template  •  enter next / create  •  esc back")
	case scFingerprint:
		b.WriteString(m.fingerprintBody())
	case scRemote:
		sub("Connected to " + m.srv.Name + "  ·  " + m.hostLabel())
		b.WriteString(m.menu(remoteItems, m.remoteSel))
		notice()
		help("↑/↓ or 1-3 choose  •  enter select  •  esc disconnect")
	case scBusy:
		b.WriteString("\n" + m.spinner.View() + " " + m.busyLabel)
	}
	return b.String()
}

func (m *Model) fingerprintBody() string {
	var b strings.Builder
	h := m.hostKey
	if h.Known == "" {
		b.WriteString(styleTitle.Render("Trust this server?") + "\n\n")
		b.WriteString(fmt.Sprintf("%s has not been connected to before.\nIts host key fingerprint is:\n\n", m.hostKeySrv.Name))
		b.WriteString(styleCode.Render(h.Fingerprint) + "\n\n")
		b.WriteString("Compare it with the server's own fingerprint if you can,\nthen trust it to save it with this server.\n\n")
		b.WriteString(styleHelp.Render("y trust and connect  •  n cancel"))
		return b.String()
	}
	b.WriteString(styleErr.Render("WARNING: the host key has changed") + "\n\n")
	b.WriteString(fmt.Sprintf("%s presented a different key than the one you trusted.\nThis can mean someone is intercepting the connection.\n\n", m.hostKeySrv.Name))
	b.WriteString("Trusted:  " + h.Known + "\nNow:      " + h.Fingerprint + "\n\n")
	b.WriteString("If you changed the server on purpose, edit it and clear the fingerprint.\n\n")
	b.WriteString(styleHelp.Render("esc back"))
	return b.String()
}

func (m *Model) errorLine() string {
	if m.errMsg == "" {
		return ""
	}
	return styleErr.Render(m.errMsg) + "\n"
}

// ---- full-screen lists -------------------------------------------------------

// listFrame draws a full-terminal screen: title/right text, column head, rows
// (scrolled around sel), a status line and a footer.
func (m *Model) listFrame(title, right, head string, rows []string, sel int, status, footer string) string {
	w, h := m.size()
	inner := max(w-4, 20)
	gap := inner - lipgloss.Width(title) - len([]rune(right))
	top := styleTitle.Render(title)
	if gap >= 1 {
		top += strings.Repeat(" ", gap) + styleSubtitle.Render(right)
	}
	listH := max(h-8, 1)
	start := 0
	if sel >= listH {
		start = sel - listH + 1
	}
	end := min(start+listH, len(rows))
	lines := []string{top, "", styleLabel.Render(trunc(head, inner))}
	for i := start; i < end; i++ {
		if i == sel {
			lines = append(lines, styleSel.Render(pad(trunc(rows[i], inner), inner)))
		} else {
			lines = append(lines, trunc(rows[i], inner))
		}
	}
	for len(lines) < listH+3 {
		lines = append(lines, "")
	}
	lines = append(lines, styleHelp.Render(strings.Repeat("─", inner)), status, footer)
	return styleFrame.Width(w - 2).Height(h - 2).Render(strings.Join(lines, "\n"))
}

func (m *Model) statusLine(inner int) string {
	switch {
	case m.errMsg != "":
		first, _, _ := strings.Cut(m.errMsg, "\n")
		return styleErr.Render(trunc(first, inner))
	case m.notice != "":
		return styleOK.Render(trunc(m.notice, inner))
	}
	return ""
}

func (m *Model) savedView() string {
	w, _ := m.size()
	inner := max(w-4, 20)
	var rows []string
	for _, r := range m.records {
		fp := "unverified"
		if r.Fingerprint != "" {
			fp = "trusted"
		}
		rows = append(rows, pad(r.Name, 24)+pad(r.Username+"@"+r.Host+":"+strconv.Itoa(r.Port), 38)+pad(string(r.Auth), 10)+fp)
	}
	if len(rows) == 0 {
		rows = append(rows, "No servers yet. Press n to add one.")
	}
	right := "Local Mode"
	if m.acct != nil {
		right = m.acct.name
		if m.acct.username != "" {
			right += " · " + m.acct.username
		}
	}
	footer := "↑/↓ select  •  enter connect  •  n add  •  e edit  •  d delete  •  p change password  •  esc back"
	if m.acct != nil {
		footer = "↑/↓ select  •  enter connect  •  n add  •  e edit  •  d delete  •  p password  •  l log out  •  esc back"
	}
	status := m.statusLine(inner)
	if m.confirm != "" {
		name := m.confirm
		for _, r := range m.records {
			if r.ID == m.confirm {
				name = r.Name
			}
		}
		status = styleErr.Render(trunc("Delete "+name+"? Press y to confirm, any other key to cancel.", inner))
	}
	return m.listFrame("Saved servers", right, pad("NAME", 24)+pad("CONNECTION", 38)+pad("AUTH", 10)+"HOST KEY", rows, m.sel, status, styleHelp.Render(trunc(footer, inner)))
}

func (m *Model) accountListView() string {
	w, _ := m.size()
	inner := max(w-4, 20)
	var rows []string
	for _, a := range m.accountServers {
		rows = append(rows, pad(a.Name, 28)+a.URL)
	}
	if len(rows) == 0 {
		rows = append(rows, "No self-hosted servers yet. Use Add Server on the main menu.")
	}
	status := m.statusLine(inner)
	if m.confirm != "" {
		status = styleErr.Render(trunc("Remove "+m.confirm+" from this list? Press y to confirm.", inner))
	}
	return m.listFrame("Self-hosted servers", "", pad("NAME", 28)+"ADDRESS", rows, m.acctSel, status,
		styleHelp.Render("↑/↓ select  •  enter open  •  d remove  •  esc back"))
}

// ---- firecracker dashboard ---------------------------------------------------

// dashboardView fills the whole terminal: header, VM table, detail pane, footer.
func (m *Model) dashboardView() string {
	w, h := m.size()
	inner := max(w-4, 20) // minus border (2) and padding (2)

	title := styleTitle.Render("Firecracker · " + m.srv.Name)
	summary := fmt.Sprintf("%s · host: %d CPU · %d MiB RAM · %d MiB disk free",
		m.hostLabel(), m.limits.CPUs, m.limits.MemMiB, m.limits.DiskMiB)
	gap := inner - lipgloss.Width(title) - len([]rune(summary))
	head := title
	if gap >= 1 {
		head += strings.Repeat(" ", gap) + styleSubtitle.Render(summary)
	}

	const wID, wState, wCPU, wRAM, wDisk, wTpl = 12, 14, 6, 11, 11, 20
	tableHead := styleLabel.Render(trunc(
		pad("ID", wID)+pad("STATE", wState)+pad("vCPU", wCPU)+pad("RAM", wRAM)+pad("DISK", wDisk)+pad("TEMPLATE", wTpl)+"GUEST IP", inner))

	dh := 5 // detail pane height; grows to show a failed VM's full error
	if e := m.selected(); e != nil && e.err != "" {
		dh = min(12, max(5, h-12))
	}
	listH := max(h-7-dh, 1)
	start := 0
	if m.fsel >= listH {
		start = m.fsel - listH + 1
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
		tpl := e.spec.Template
		if tpl == "" {
			tpl = "-"
		}
		idc := pad(e.id, wID)
		stc := pad(e.stateText(), wState)
		rest := pad(strconv.Itoa(e.spec.VCPUs), wCPU) +
			pad(fmt.Sprintf("%d MiB", e.spec.MemMiB), wRAM) +
			pad(fmt.Sprintf("%d MiB", e.spec.DiskMiB), wDisk) +
			pad(tpl, wTpl) + ip
		if i == m.fsel {
			rows = append(rows, styleSel.Render(pad(trunc(idc+stc+rest, inner), inner)))
			continue
		}
		rows = append(rows, idc+stateStyle(e).Render(stc)+trunc(rest, max(inner-wID-wState, 0)))
	}
	for len(rows) < listH {
		rows = append(rows, "")
	}

	lines := []string{head, m.warnLine(inner), tableHead}
	lines = append(lines, rows...)
	lines = append(lines, styleHelp.Render(strings.Repeat("─", inner)))
	lines = append(lines, m.detailLines(inner, dh)...)
	lines = append(lines, m.footer(inner))
	return styleFrame.Width(w - 2).Height(h - 2).Render(strings.Join(lines, "\n"))
}

// detailLines returns exactly dh lines describing the selected microVM,
// including its error message wrapped over as many lines as fit.
func (m *Model) detailLines(inner, dh int) []string {
	var top, errs, tail []string
	if e := m.selected(); e != nil {
		top = append(top, styleLabelFocus.Render(e.id)+styleHelp.Render(" · "+e.stateText()))
		if e.busy() {
			top = append(top, m.spinner.View()+" "+trunc(e.label, inner-2))
		}
		if e.keys != nil && e.vm != nil {
			top = append(top, styleHelp.Render(trunc(m.sshHint(e), inner)))
		}
		if e.err != "" {
			errs = strings.Split(styleErr.Width(inner).Render(e.err), "\n")
		}
	}
	switch {
	case m.errMsg != "":
		tail = append(tail, styleErr.Render(trunc(m.errMsg, inner)))
	case m.notice != "":
		tail = append(tail, styleOK.Render(trunc(m.notice, inner)))
	}
	// When the error does not fit, keep its first line (what failed) and its
	// last lines (the script's final ERROR output).
	budget := max(dh-len(top)-len(tail), 0)
	if len(errs) > budget {
		if budget >= 2 {
			errs = append([]string{errs[0]}, errs[len(errs)-(budget-1):]...)
		} else {
			errs = errs[:budget]
		}
	}
	out := append(append(top, errs...), tail...)
	for len(out) < dh {
		out = append(out, "")
	}
	return out[:dh]
}

func (m *Model) footer(inner int) string {
	if m.confirm == "install" {
		return styleErr.Render(trunc("Install Firecracker, the guest kernel and an Ubuntu template on this server? Press y to confirm.", inner))
	}
	if m.confirm != "" {
		return styleErr.Render(trunc(fmt.Sprintf("Destroy %s and delete its disk and key? Press y to confirm, any other key to cancel.", m.confirm), inner))
	}
	return styleHelp.Render(trunc("↑/↓ select · enter shell · n new · s start · x stop · r restart · d destroy · i install · esc back", inner))
}

// warnLine tells the user what the server still lacks before microVMs can be created.
func (m *Model) warnLine(inner int) string {
	if !m.statusKnown {
		return ""
	}
	miss := m.status.Missing()
	if len(miss) == 0 {
		return ""
	}
	hint := "press i to install"
	for _, x := range miss {
		if x == "/dev/kvm" {
			hint = "enable KVM / nested virtualization on the server"
		}
	}
	return styleErr.Render(trunc("Not ready: missing "+strings.Join(miss, ", ")+"  -  "+hint, inner))
}

func stateStyle(e *vmEntry) lipgloss.Style {
	switch e.state {
	case vmRunning:
		return styleOK
	case vmFailed, vmNoKey:
		return styleErr
	case vmCreating, vmDestroying, vmStarting, vmStopping:
		return styleAccent
	}
	return styleHelp
}

// sshHint is the plain-OpenSSH command that reaches the microVM through the
// host with the generated key (it relies on your usual key or agent for the host).
func (m *Model) sshHint(e *vmEntry) string {
	return fmt.Sprintf("ssh -i %s -J %s@%s:%d root@%s", e.keys.PrivatePath, m.srv.Username, m.srv.Host, m.srv.Port, e.vm.GuestIP)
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

