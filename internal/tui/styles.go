package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorAccent = lipgloss.Color("#7D56F4")
	colorOK     = lipgloss.Color("#04B575")
	colorErr    = lipgloss.Color("#FF5F87")
	colorDim    = lipgloss.Color("#767676")

	styleTitle      = lipgloss.NewStyle().Bold(true).Foreground(colorAccent)
	styleSubtitle   = lipgloss.NewStyle().Foreground(colorDim)
	styleLabel      = lipgloss.NewStyle().Foreground(colorDim)
	styleLabelFocus = lipgloss.NewStyle().Bold(true)
	styleAccent     = lipgloss.NewStyle().Foreground(colorAccent)
	styleOK         = lipgloss.NewStyle().Foreground(colorOK)
	styleErr        = lipgloss.NewStyle().Foreground(colorErr)
	styleHelp       = lipgloss.NewStyle().Foreground(colorDim)
	styleCode       = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	styleBox        = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(1, 3)
	styleFrame = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAccent).
			Padding(0, 1)
	styleSel = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#FFFFFF")).Background(colorAccent)
)
