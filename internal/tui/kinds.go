package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"

	"github.com/rustyrien/ikctl/sdk/registry"
)

// kindsScreen lists the kinds that can be browsed.
type kindsScreen struct {
	kinds []registry.Kind
	cols  []table.Column
	rows  []table.Row
	w     int
	tbl   table.Model
}

func newKindsScreen(m *Model) *kindsScreen {
	s := &kindsScreen{}
	var rows []table.Row
	for _, k := range registry.All() {
		if !k.Supports(registry.VerbList) {
			continue
		}
		s.kinds = append(s.kinds, k)
		verbs := make([]string, len(k.Verbs))
		for i, v := range k.Verbs {
			verbs[i] = string(v)
		}
		rows = append(rows, table.Row{k.Plural, strings.Join(k.Aliases, ","), strings.Join(verbs, ",")})
	}
	s.cols = []table.Column{{Title: "KIND"}, {Title: "ALIASES"}, {Title: "VERBS"}}
	s.rows = rows
	s.tbl = table.New(table.WithFocused(true), table.WithStyles(m.st.table()))
	return s
}

func (s *kindsScreen) Title() string               { return "kinds" }
func (s *kindsScreen) Load(*Model) tea.Cmd         { return nil }
func (s *kindsScreen) Help(m *Model) []key.Binding { return []key.Binding{m.keys.Open} }

func (s *kindsScreen) Update(m *Model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	if key.Matches(k, m.keys.Open) {
		if i := s.tbl.Cursor(); i >= 0 && i < len(s.kinds) {
			return m.push(newListScreen(m, s.kinds[i]))
		}
		return nil
	}
	var cmd tea.Cmd
	s.tbl, cmd = s.tbl.Update(msg)
	return cmd
}

func (s *kindsScreen) View(_ *Model, w, h int) string {
	if w != s.w {
		s.w = w
		fitColumns(&s.tbl, s.cols, s.rows, w)
	}
	s.tbl.SetWidth(w)
	s.tbl.SetHeight(h)
	return s.tbl.View()
}

// fitColumns sizes columns to their content and shrinks the widest ones until
// the table fits in width.
func fitColumns(t *table.Model, cols []table.Column, rows []table.Row, width int) {
	const maxCol = 60
	for i := range cols {
		w := len([]rune(cols[i].Title))
		for _, r := range rows {
			if i < len(r) {
				w = max(w, len([]rune(r[i])))
			}
		}
		cols[i].Width = min(w, maxCol)
	}
	avail := width - 2*len(cols) // cell padding
	for {
		total, widest := 0, 0
		for i, c := range cols {
			total += c.Width
			if c.Width > cols[widest].Width {
				widest = i
			}
		}
		if total <= avail || cols[widest].Width <= 8 {
			break
		}
		cols[widest].Width--
	}
	t.SetColumns(cols)
	t.SetRows(rows)
}
