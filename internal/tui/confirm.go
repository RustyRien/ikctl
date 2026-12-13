package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// prompt is a one-line text input (":" kind switch, "/" filter).
type prompt struct {
	label    string
	input    textinput.Model
	onSubmit func(string) tea.Cmd
}

func newPrompt(m *Model, label, placeholder, value string, onSubmit func(string) tea.Cmd) *prompt {
	in := textinput.New()
	in.Prompt = label + " "
	in.Placeholder = placeholder
	in.SetValue(value)
	in.SetWidth(max(m.width/2, 30))
	in.Focus()
	return &prompt{label: label, input: in, onSubmit: onSubmit}
}

func (p *prompt) Update(_ *Model, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case "esc":
		return nil, true
	case "enter":
		return p.onSubmit(p.input.Value()), true
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	return cmd, false
}

func (p *prompt) View(m *Model) string { return m.st.dialog.Render(p.input.View()) }

// confirm asks before a state-changing operation. With typed set the user
// must type that text (the object name) and press enter; otherwise y/n.
type confirm struct {
	title    string
	body     string
	typed    string
	input    textinput.Model
	onYes    func() tea.Cmd
	onCancel func() tea.Cmd
}

func newConfirm(title, body, typed string, onYes func() tea.Cmd) *confirm {
	c := &confirm{title: title, body: body, typed: typed, onYes: onYes}
	if typed != "" {
		c.input = textinput.New()
		c.input.Prompt = "> "
		c.input.SetWidth(max(len(typed)+2, 30))
		c.input.Focus()
	}
	return c
}

func (c *confirm) cancel() tea.Cmd {
	if c.onCancel != nil {
		return c.onCancel()
	}
	return func() tea.Msg { return statusMsg{text: "cancelled"} }
}

func (c *confirm) Update(_ *Model, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	k := msg.String()
	if k == "esc" {
		return c.cancel(), true
	}
	if c.typed == "" {
		switch strings.ToLower(k) {
		case "y":
			return c.onYes(), true
		case "n", "enter", "q":
			return c.cancel(), true
		}
		return nil, false
	}
	if k == "enter" {
		if c.input.Value() != c.typed {
			return c.cancel(), true
		}
		return c.onYes(), true
	}
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	return cmd, false
}

func (c *confirm) View(m *Model) string {
	var b strings.Builder
	b.WriteString(m.st.title.Render(c.title))
	if c.body != "" {
		b.WriteString("\n\n" + c.body)
	}
	if c.typed != "" {
		fmt.Fprintf(&b, "\n\nType %s to confirm, esc to cancel:\n%s", m.st.key.Render(c.typed), c.input.View())
	} else {
		fmt.Fprintf(&b, "\n\n%s yes   %s no", m.st.key.Render("y"), m.st.key.Render("n"))
	}
	return m.st.dialog.Width(min(max(m.width-4, 40), 100)).Render(b.String())
}

// picker selects one item from a short list (e.g. an action).
type picker struct {
	title    string
	items    []string
	cursor   int
	onSelect func(string) tea.Cmd
}

func (p *picker) Update(_ *Model, msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch msg.String() {
	case "esc", "q":
		return nil, true
	case "up", "k":
		p.cursor = max(p.cursor-1, 0)
	case "down", "j":
		p.cursor = min(p.cursor+1, len(p.items)-1)
	case "enter":
		return p.onSelect(p.items[p.cursor]), true
	}
	return nil, false
}

func (p *picker) View(m *Model) string {
	var b strings.Builder
	b.WriteString(m.st.title.Render(p.title) + "\n")
	for i, it := range p.items {
		line := "  " + it
		if i == p.cursor {
			line = m.st.selected.Render("> " + it)
		}
		b.WriteString("\n" + line)
	}
	b.WriteString("\n\n" + m.st.muted.Render("↑/↓ select · enter run · esc cancel"))
	return m.st.dialog.Render(b.String())
}
