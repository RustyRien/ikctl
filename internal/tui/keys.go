package tui

import "charm.land/bubbles/v2/key"

// keyMap holds every key binding. Mutating bindings are disabled in
// read-only mode, which also hides them from the help.
type keyMap struct {
	Quit, Back, Help, Command, Refresh key.Binding

	Open, Filter, NextPage, PrevPage, Sort, SortDir, Wide key.Binding
	NextTab, PrevTab, Follow                              key.Binding

	Action, Edit, Create, Clone, Delete key.Binding
}

func newKeyMap(readOnly bool) keyMap {
	k := keyMap{
		Quit:     key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
		Back:     key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
		Help:     key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		Command:  key.NewBinding(key.WithKeys(":"), key.WithHelp(":", "kind")),
		Refresh:  key.NewBinding(key.WithKeys("r", "ctrl+r"), key.WithHelp("r", "refresh")),
		Open:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		Filter:   key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
		NextPage: key.NewBinding(key.WithKeys("n", "pgdown"), key.WithHelp("n", "next page")),
		PrevPage: key.NewBinding(key.WithKeys("p", "pgup"), key.WithHelp("p", "prev page")),
		Sort:     key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "sort column")),
		SortDir:  key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "sort order")),
		Wide:     key.NewBinding(key.WithKeys("w"), key.WithHelp("w", "wide")),
		NextTab:  key.NewBinding(key.WithKeys("tab", "right", "l"), key.WithHelp("tab", "next tab")),
		PrevTab:  key.NewBinding(key.WithKeys("shift+tab", "left", "h"), key.WithHelp("shift+tab", "prev tab")),
		Follow:   key.NewBinding(key.WithKeys("f"), key.WithHelp("f", "follow logs")),
		Action:   key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "action")),
		Edit:     key.NewBinding(key.WithKeys("e"), key.WithHelp("e", "edit")),
		Create:   key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "create")),
		Clone:    key.NewBinding(key.WithKeys("C"), key.WithHelp("C", "clone")),
		Delete:   key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "delete")),
	}
	if readOnly {
		for _, b := range []*key.Binding{&k.Action, &k.Edit, &k.Create, &k.Clone, &k.Delete} {
			b.SetEnabled(false)
		}
	}
	return k
}

// helpKeys implements help.KeyMap for one screen's bindings.
type helpKeys struct{ short, full [][]key.Binding }

func (h helpKeys) ShortHelp() []key.Binding {
	var out []key.Binding
	for _, g := range h.short {
		out = append(out, g...)
	}
	return out
}

func (h helpKeys) FullHelp() [][]key.Binding { return h.full }
