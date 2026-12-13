package tui

import (
	"strings"

	"charm.land/bubbles/v2/table"
	"charm.land/lipgloss/v2"
)

// styles holds every style used by the TUI. With colors disabled all styles
// keep only their layout (padding, bold).
type styles struct {
	header, title, muted, errText, okText, warnText, key lipgloss.Style
	tabActive, tab, dialog, selected                     lipgloss.Style
	color                                                bool
}

func newStyles(color bool) styles {
	s := styles{
		header:    lipgloss.NewStyle().Bold(true),
		title:     lipgloss.NewStyle().Bold(true),
		muted:     lipgloss.NewStyle(),
		errText:   lipgloss.NewStyle().Bold(true),
		okText:    lipgloss.NewStyle(),
		warnText:  lipgloss.NewStyle(),
		key:       lipgloss.NewStyle().Bold(true),
		tabActive: lipgloss.NewStyle().Bold(true).Underline(true).Padding(0, 1),
		tab:       lipgloss.NewStyle().Padding(0, 1),
		dialog:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1),
		selected:  lipgloss.NewStyle().Bold(true).Reverse(true),
		color:     color,
	}
	if !color {
		return s
	}
	s.header = s.header.Foreground(lipgloss.Color("39"))
	s.title = s.title.Foreground(lipgloss.Color("212"))
	s.muted = s.muted.Foreground(lipgloss.Color("244"))
	s.errText = s.errText.Foreground(lipgloss.Color("196"))
	s.okText = s.okText.Foreground(lipgloss.Color("42"))
	s.warnText = s.warnText.Foreground(lipgloss.Color("214"))
	s.key = s.key.Foreground(lipgloss.Color("39"))
	s.tabActive = s.tabActive.Foreground(lipgloss.Color("212"))
	s.dialog = s.dialog.BorderForeground(lipgloss.Color("212"))
	s.selected = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("62"))
	return s
}

func (s styles) table() table.Styles {
	t := table.DefaultStyles()
	t.Header = t.Header.Bold(true)
	t.Selected = s.selected
	if s.color {
		t.Header = t.Header.Foreground(lipgloss.Color("39"))
	}
	return t
}

// status colors a state or status value (DONE, APPROVAL_PENDING, ERROR, ...).
func (s styles) status(v string) string {
	switch u := strings.ToUpper(v); {
	case u == "":
		return v
	case strings.Contains(u, "ERROR") || strings.Contains(u, "FAIL") || u == "REJECTED":
		return s.errText.Render(v)
	case strings.Contains(u, "PENDING") || strings.Contains(u, "PROGRESS") || u == "QUEUED" || u == "RUNNING" ||
		u == "PROVISIONING" || u == "DESTROYING":
		return s.warnText.Render(v)
	case u == "DONE" || u == "PROVISIONED" || u == "ENABLED" || u == "READY" || u == "APPROVED" || u == "SUCCESS":
		return s.okText.Render(v)
	}
	return v
}
