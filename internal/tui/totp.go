package tui

import (
	"strings"

	"github.com/skip2/go-qrcode"
)

// qrHeightNeeded is the terminal height at which the setup dialog (title, QR
// code, key, code field, help) fits on screen.
const qrHeightNeeded = 40

// qrText renders uri as a compact terminal QR code (two modules per text row).
func qrText(uri string) string {
	q, err := qrcode.New(uri, qrcode.Low)
	if err != nil {
		return ""
	}
	q.DisableBorder = true // keep it short enough for a terminal
	return strings.TrimRight(q.ToSmallString(false), "\n")
}

// groupKey spaces a base32 secret in groups of four so it is easy to type.
func groupKey(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// totpBody is the authenticator setup dialog: scan the QR code (or type the
// key), save the backup codes, then confirm with a code from the app.
func (m *Model) totpBody() string {
	var b strings.Builder
	b.WriteString(styleTitle.Render("Set up your authenticator app") + "\n\n")
	if m.totpBackup {
		b.WriteString("Backup codes. Each works once if you lose your authenticator.\nSave them somewhere safe: they are shown only now.\n\n")
		if len(m.totp.BackupCodes) == 0 {
			b.WriteString(styleHelp.Render("(the server returned no backup codes)") + "\n")
		}
		for _, c := range m.totp.BackupCodes {
			b.WriteString("  " + styleCode.Render(c) + "\n")
		}
	} else {
		if m.height >= qrHeightNeeded {
			if qr := qrText(m.totp.URI); qr != "" {
				b.WriteString(qr + "\n\n")
			}
		} else {
			b.WriteString(styleSubtitle.Render("This terminal is too short for a QR code (it needs about 40 rows).\nAdd the key below to your authenticator app by hand.") + "\n\n")
		}
		b.WriteString("Key: " + styleCode.Render(groupKey(m.totp.Secret)) + "\n")
	}
	b.WriteString("\n" + m.f.view() + "\n")
	if m.notice != "" {
		b.WriteString(styleOK.Render(m.notice) + "\n")
	}
	b.WriteString(m.errorLine())
	b.WriteString("\n" + styleHelp.Render("enter confirm  •  ctrl+t QR code / backup codes  •  esc cancel"))
	return b.String()
}
