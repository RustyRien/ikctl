package tui

import (
	"context"
	"fmt"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/rustyrien/ikctl/internal/printers"
	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

// listScreen shows one page of objects of a kind.
type listScreen struct {
	kind     registry.Kind
	tbl      table.Model
	items    []sdk.Object
	total    int
	offset   int
	filter   string
	sortCol  int // index into sortable(); -1 is the server default
	desc     bool
	wide     bool
	seq      int
	loaded   bool
	w        int
	refit    bool
	cursorID string // selection restored by fit
}

type listMsg struct {
	to   *listScreen
	seq  int
	list *sdk.List
	err  error
}

func (l listMsg) target() screen { return l.to }

func newListScreen(m *Model, k registry.Kind) *listScreen {
	return &listScreen{
		kind:    k,
		sortCol: -1,
		tbl:     table.New(table.WithFocused(true), table.WithStyles(m.st.table())),
	}
}

func (s *listScreen) Title() string {
	t := s.kind.Plural
	if s.filter != "" {
		t += fmt.Sprintf(" (name ~ %q)", s.filter)
	}
	return t
}

func (s *listScreen) columns() []registry.Column {
	var out []registry.Column
	for _, c := range s.kind.Columns {
		if s.wide || !c.Wide {
			out = append(out, c)
		}
	}
	return out
}

// sortable returns the columns the list can be sorted by.
func (s *listScreen) sortable() []registry.Column {
	var out []registry.Column
	for _, c := range s.kind.Columns {
		if c.Path != "labels" {
			out = append(out, c)
		}
	}
	return out
}

func (s *listScreen) listOptions(m *Model) sdk.ListOptions {
	o := sdk.ListOptions{Offset: s.offset, Limit: m.opts.Limit}
	if s.filter != "" && s.kind.NameFilter != "" {
		o.Filter = sdk.Like(s.kind.NameFilter, s.filter)
	}
	if s.sortCol >= 0 {
		o.Sort = &sdk.Sort{Field: s.sortable()[s.sortCol].Path, Desc: s.desc}
	}
	return o
}

func (s *listScreen) Load(m *Model) tea.Cmd {
	s.seq++
	seq, ec, opts := s.seq, m.entities(s.kind), s.listOptions(m)
	return m.do(func(ctx context.Context) tea.Msg {
		list, err := ec.List(ctx, opts)
		return listMsg{to: s, seq: seq, list: list, err: err}
	})
}

// remember records the selected object so fit can restore it.
func (s *listScreen) remember() {
	if obj := s.selected(); obj != nil {
		s.cursorID = obj.ID()
	}
}

func (s *listScreen) selected() sdk.Object {
	i := s.tbl.Cursor()
	if i < 0 || i >= len(s.items) {
		return nil
	}
	return s.items[i]
}

func (s *listScreen) Help(m *Model) []key.Binding {
	b := []key.Binding{m.keys.Open, m.keys.Refresh, m.keys.Filter, m.keys.NextPage, m.keys.PrevPage,
		m.keys.Sort, m.keys.SortDir, m.keys.Wide}
	if s.kind.Supports(registry.VerbAction) {
		b = append(b, m.keys.Action)
	}
	if s.kind.Supports(registry.VerbUpdate) {
		b = append(b, m.keys.Edit)
	}
	if s.kind.Supports(registry.VerbCreate) {
		b = append(b, m.keys.Create, m.keys.Clone)
	}
	if s.kind.Supports(registry.VerbDelete) {
		b = append(b, m.keys.Delete)
	}
	return b
}

func (s *listScreen) Update(m *Model, msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case listMsg:
		if msg.seq != s.seq {
			return nil
		}
		if msg.err != nil {
			m.setError(msg.err)
			return nil
		}
		s.remember()
		s.items, s.total, s.loaded, s.refit = msg.list.Items, msg.list.Total, true, true
		return nil
	case tea.KeyPressMsg:
		return s.handleKey(m, msg)
	}
	return nil
}

func (s *listScreen) handleKey(m *Model, msg tea.KeyPressMsg) tea.Cmd {
	obj := s.selected()
	switch {
	case key.Matches(msg, m.keys.Open):
		if obj != nil {
			return m.push(newDetailScreen(m, s.kind, obj))
		}
		return nil
	case key.Matches(msg, m.keys.Refresh):
		return s.Load(m)
	case key.Matches(msg, m.keys.Filter):
		if s.kind.NameFilter == "" {
			m.setError(fmt.Errorf("%s cannot be filtered by name", s.kind.Plural))
			return nil
		}
		m.over = newPrompt(m, "/", "name contains…", s.filter, func(v string) tea.Cmd {
			s.filter, s.offset = v, 0
			return s.Load(m)
		})
		return nil
	case key.Matches(msg, m.keys.NextPage):
		if s.offset+m.opts.Limit < s.total {
			s.offset += m.opts.Limit
			return s.Load(m)
		}
		return nil
	case key.Matches(msg, m.keys.PrevPage):
		if s.offset > 0 {
			s.offset = max(s.offset-m.opts.Limit, 0)
			return s.Load(m)
		}
		return nil
	case key.Matches(msg, m.keys.Sort):
		s.sortCol++
		if s.sortCol >= len(s.sortable()) {
			s.sortCol = -1
		}
		s.offset = 0
		return s.Load(m)
	case key.Matches(msg, m.keys.SortDir):
		s.desc = !s.desc
		if s.sortCol >= 0 {
			return s.Load(m)
		}
		return nil
	case key.Matches(msg, m.keys.Wide):
		s.remember()
		s.wide, s.refit = !s.wide, true
		return nil
	case key.Matches(msg, m.keys.Create):
		return m.startCreate(s.kind, nil)
	}
	if cmd, ok := m.objectKeys(msg, s.kind, obj); ok {
		return cmd
	}
	var cmd tea.Cmd
	s.tbl, cmd = s.tbl.Update(msg)
	return cmd
}

func (s *listScreen) View(m *Model, w, h int) string {
	if !s.loaded {
		return m.st.muted.Render("Loading " + s.kind.Plural + "…")
	}
	if s.refit || w != s.w {
		if !s.refit {
			s.remember()
		}
		s.w, s.refit = w, false
		s.fit(m, w)
	}
	info := fmt.Sprintf("%d–%d of %d", min(s.offset+1, s.total), s.offset+len(s.items), s.total)
	if s.sortCol >= 0 {
		dir := "asc"
		if s.desc {
			dir = "desc"
		}
		info += fmt.Sprintf(" · sort %s %s", s.sortable()[s.sortCol].Header, dir)
	}
	if len(s.items) == 0 {
		return m.st.muted.Render(info + "\n\nNo " + s.kind.Plural + " found.")
	}
	s.tbl.SetWidth(w)
	s.tbl.SetHeight(max(h-1, 2))
	return lipgloss.JoinVertical(lipgloss.Left, s.tbl.View(), m.st.muted.Render(info))
}

// fit rebuilds rows and column widths and restores the selected object.
func (s *listScreen) fit(m *Model, w int) {
	cols := s.columns()
	now := m.now()
	tcols := make([]table.Column, len(cols))
	for i, c := range cols {
		tcols[i] = table.Column{Title: c.Header}
	}
	rows := make([]table.Row, len(s.items))
	cursor := 0
	for i, obj := range s.items {
		row := make(table.Row, len(cols))
		for j, c := range cols {
			row[j] = oneLine(printers.FormatValue(sdk.Lookup(obj, c.Path), c.Type, now))
		}
		rows[i] = row
		if s.cursorID != "" && obj.ID() == s.cursorID {
			cursor = i
		}
	}
	s.tbl.SetRows(nil) // avoid rendering old rows with new columns
	fitColumns(&s.tbl, tcols, rows, w)
	s.tbl.SetCursor(cursor)
}
