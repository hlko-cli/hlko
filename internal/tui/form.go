package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type field struct {
	label       string
	placeholder string
	value       string
	password    bool
	choices     []string // non-empty: pick with ←/→ instead of typing
}

// form is a vertical list of labelled inputs with one focused at a time.
type form struct {
	labels  []string
	inputs  []textinput.Model
	choices [][]string
	focus   int
}

func newForm(fields []field) form {
	f := form{}
	for _, fd := range fields {
		ti := textinput.New()
		ti.Prompt = "› "
		ti.Placeholder = fd.placeholder
		ti.CharLimit = 4096
		ti.Width = 44
		ti.SetValue(fd.value)
		if len(fd.choices) > 0 && fd.value == "" {
			ti.SetValue(fd.choices[0])
		}
		if fd.password {
			ti.EchoMode = textinput.EchoPassword
			ti.EchoCharacter = '•'
		}
		f.labels = append(f.labels, fd.label)
		f.inputs = append(f.inputs, ti)
		f.choices = append(f.choices, fd.choices)
	}
	f.setFocus(0)
	return f
}

func (f *form) setFocus(i int) tea.Cmd {
	for j := range f.inputs {
		f.inputs[j].Blur()
	}
	f.focus = i
	return f.inputs[i].Focus()
}

func (f *form) next() tea.Cmd { return f.setFocus((f.focus + 1) % len(f.inputs)) }

func (f *form) prev() tea.Cmd { return f.setFocus((f.focus - 1 + len(f.inputs)) % len(f.inputs)) }

func (f *form) onLast() bool { return f.focus == len(f.inputs)-1 }

// update forwards a message to the focused input; choice fields only react to ←/→/space.
func (f *form) update(msg tea.Msg) tea.Cmd {
	if len(f.choices[f.focus]) > 0 {
		if k, ok := msg.(tea.KeyMsg); ok {
			switch k.String() {
			case "left", "h":
				f.cycle(-1)
			case "right", "l", " ":
				f.cycle(1)
			}
		}
		return nil
	}
	var cmd tea.Cmd
	f.inputs[f.focus], cmd = f.inputs[f.focus].Update(msg)
	return cmd
}

func (f *form) cycle(d int) {
	ch := f.choices[f.focus]
	cur := 0
	for i, c := range ch {
		if c == f.inputs[f.focus].Value() {
			cur = i
		}
	}
	f.inputs[f.focus].SetValue(ch[(cur+d+len(ch))%len(ch)])
}

// value returns the raw (untrimmed) contents of field i.
func (f *form) value(i int) string { return f.inputs[i].Value() }

// text returns the trimmed contents of field i.
func (f *form) text(i int) string { return strings.TrimSpace(f.inputs[i].Value()) }

func (f *form) view() string {
	var b strings.Builder
	for i, in := range f.inputs {
		label := styleLabel
		if i == f.focus {
			label = styleLabelFocus
		}
		b.WriteString(label.Render(f.labels[i]) + "\n")
		if len(f.choices[i]) > 0 {
			b.WriteString(styleAccent.Render("◂ "+in.Value()+" ▸") + "\n\n")
		} else {
			b.WriteString(in.View() + "\n\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
