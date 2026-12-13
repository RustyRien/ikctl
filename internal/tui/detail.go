package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"sigs.k8s.io/yaml"

	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

const (
	tabYAML    = "YAML"
	tabActions = "Actions"
	tabTree    = "Tree"
)

// detailScreen shows one object.
type detailScreen struct {
	kind    registry.Kind
	id      string
	name    string
	obj     sdk.Object
	actions []string
	actErr  error
	tree    string
	logs    logView
	tabs    []string
	tab     int
	vp      viewport.Model
	seq     int
	treeSeq int
	loaded  bool
}

type objectMsg struct {
	to      *detailScreen
	seq     int
	obj     sdk.Object
	actions []string
	actErr  error
	err     error
}

func (o objectMsg) target() screen { return o.to }

type treeMsg struct {
	to   *detailScreen
	seq  int
	text string
	err  error
}

func (t treeMsg) target() screen { return t.to }

func newDetailScreen(m *Model, k registry.Kind, obj sdk.Object) *detailScreen {
	s := &detailScreen{kind: k, id: obj.ID(), name: objName(k, obj), tabs: []string{tabYAML}}
	if k.HasActionsQuery() {
		s.tabs = append(s.tabs, tabActions)
	}
	if k.Name == "resource" {
		s.tabs = append(s.tabs, tabTree)
	}
	if k.Logs {
		s.tabs = append(s.tabs, tabLogs)
	}
	s.vp = viewport.New(viewport.WithWidth(m.width), viewport.WithHeight(m.height))
	return s
}

func (s *detailScreen) Title() string { return s.name }

func (s *detailScreen) Load(m *Model) tea.Cmd {
	s.stopFollow() // see stopFollow
	s.seq++
	s.tree = ""
	seq, ec, id, k := s.seq, m.entities(s.kind), s.id, s.kind
	cmds := []tea.Cmd{m.do(func(ctx context.Context) tea.Msg {
		obj, err := ec.Get(ctx, id)
		if err != nil {
			return objectMsg{to: s, seq: seq, err: err}
		}
		msg := objectMsg{to: s, seq: seq, obj: obj}
		if k.HasActionsQuery() {
			msg.actions, msg.actErr = ec.Actions(ctx, id)
		}
		return msg
	})}
	switch s.tabs[s.tab] {
	case tabTree:
		cmds = append(cmds, s.loadTree(m))
	case tabLogs:
		cmds = append(cmds, s.loadLogs(m))
	}
	return tea.Batch(cmds...)
}

func (s *detailScreen) loadTree(m *Model) tea.Cmd {
	s.treeSeq++
	seq, rc, id := s.treeSeq, m.opts.Client.Resources, s.id
	return m.do(func(ctx context.Context) tea.Msg {
		var b strings.Builder
		for _, dir := range []string{"parents", "children"} {
			raw, err := rc.Tree(ctx, id, dir)
			if err != nil {
				return treeMsg{to: s, seq: seq, err: err}
			}
			fmt.Fprintf(&b, "%s:\n", strings.ToUpper(dir[:1])+dir[1:])
			var root *treeNode
			if err := json.Unmarshal(raw, &root); err != nil {
				return treeMsg{to: s, seq: seq, err: err}
			}
			if root == nil {
				b.WriteString("  <none>\n\n")
				continue
			}
			root.render(&b, "  ", "", true, true)
			b.WriteString("\n")
		}
		return treeMsg{to: s, seq: seq, text: b.String()}
	})
}

// treeNode is a node returned by ResourceClient.Tree.
type treeNode struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	State        string      `json:"state"`
	Status       string      `json:"status"`
	TemplateName string      `json:"templateName"`
	Children     []*treeNode `json:"children"`
}

func (n *treeNode) render(b *strings.Builder, indent, prefix string, last, root bool) {
	branch := "├─ "
	if last {
		branch = "└─ "
	}
	if root {
		branch = ""
	}
	fmt.Fprintf(b, "%s%s%s%s  [%s] %s/%s\n", indent, prefix, branch, n.Name, n.TemplateName, n.State, n.Status)
	childPrefix := prefix
	if !root {
		if last {
			childPrefix += "   "
		} else {
			childPrefix += "│  "
		}
	}
	for i, c := range n.Children {
		c.render(b, indent, childPrefix, i == len(n.Children)-1, false)
	}
}

func (s *detailScreen) Help(m *Model) []key.Binding {
	b := []key.Binding{m.keys.Refresh}
	if len(s.tabs) > 1 {
		b = append(b, m.keys.NextTab)
	}
	if s.tabs[s.tab] == tabLogs {
		b = append(b, m.keys.Follow)
	}
	if s.kind.Supports(registry.VerbAction) {
		b = append(b, m.keys.Action)
	}
	if s.kind.Supports(registry.VerbUpdate) {
		b = append(b, m.keys.Edit)
	}
	if s.kind.Supports(registry.VerbCreate) {
		b = append(b, m.keys.Clone)
	}
	if s.kind.Supports(registry.VerbDelete) {
		b = append(b, m.keys.Delete)
	}
	return b
}

func (s *detailScreen) Update(m *Model, msg tea.Msg) tea.Cmd {
	if cmd, ok := s.updateLogs(m, msg); ok {
		return cmd
	}
	switch msg := msg.(type) {
	case objectMsg:
		if msg.seq != s.seq {
			return nil
		}
		if msg.err != nil {
			m.setError(msg.err)
			return nil
		}
		s.obj, s.actions, s.actErr, s.loaded = msg.obj, msg.actions, msg.actErr, true
		s.name = objName(s.kind, msg.obj)
		s.setContent(m)
		return nil
	case treeMsg:
		if msg.seq != s.treeSeq {
			return nil
		}
		if msg.err != nil {
			s.tree = "Error: " + msg.err.Error()
		} else {
			s.tree = msg.text
		}
		s.setContent(m)
		return nil
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keys.Refresh):
			return s.Load(m)
		case key.Matches(msg, m.keys.NextTab), key.Matches(msg, m.keys.PrevTab):
			if len(s.tabs) < 2 {
				return nil
			}
			d := 1
			if key.Matches(msg, m.keys.PrevTab) {
				d = len(s.tabs) - 1
			}
			s.stopFollow()
			s.tab = (s.tab + d) % len(s.tabs)
			s.setContent(m)
			s.vp.GotoTop()
			switch {
			case s.tabs[s.tab] == tabTree && s.tree == "":
				return s.loadTree(m)
			case s.tabs[s.tab] == tabLogs:
				s.vp.GotoBottom()
				if !s.logs.loaded {
					return s.loadLogs(m)
				}
			}
			return nil
		case key.Matches(msg, m.keys.Follow) && s.tabs[s.tab] == tabLogs:
			if s.logs.following {
				s.stopFollow()
				m.setStatus("stopped following logs")
				s.setContent(m)
				return nil
			}
			cmd := s.startFollow(m)
			s.setContent(m)
			s.vp.GotoBottom()
			return cmd
		}
		if s.logs.following && !isScrollKey(msg) {
			s.stopFollow() // any other request would wait for the stream; see stopFollow
			s.setContent(m)
		}
		if s.obj != nil {
			if cmd, ok := m.objectKeys(msg, s.kind, s.obj); ok {
				return cmd
			}
		}
		var cmd tea.Cmd
		s.vp, cmd = s.vp.Update(msg)
		return cmd
	}
	return nil
}

func (s *detailScreen) setContent(m *Model) {
	if s.obj == nil {
		return
	}
	switch s.tabs[s.tab] {
	case tabYAML:
		s.vp.SetContent(toYAML(s.obj))
	case tabActions:
		var b strings.Builder
		switch {
		case s.actErr != nil:
			b.WriteString("Error: " + s.actErr.Error())
		case len(s.actions) == 0:
			b.WriteString("No actions are allowed right now.")
		default:
			b.WriteString("Allowed actions:\n\n")
			for _, a := range s.actions {
				b.WriteString("  • " + a + "\n")
			}
			if s.kind.Supports(registry.VerbAction) && !m.opts.ReadOnly {
				b.WriteString("\nPress a to run one.")
			}
		}
		s.vp.SetContent(b.String())
	case tabLogs:
		s.vp.SetContent(s.logText(m))
	case tabTree:
		if s.tree == "" {
			s.vp.SetContent("Loading tree…")
		} else {
			s.vp.SetContent(s.tree)
		}
	}
}

func (s *detailScreen) View(m *Model, w, h int) string {
	if !s.loaded {
		return m.st.muted.Render("Loading " + s.kind.Name + " " + s.name + "…")
	}
	var summary []string
	for _, f := range []string{"state", "status"} {
		if v := s.obj.String(f); v != "" {
			summary = append(summary, f+" "+m.st.status(v))
		}
	}
	tabs := make([]string, len(s.tabs))
	for i, t := range s.tabs {
		if i == s.tab {
			tabs[i] = m.st.tabActive.Render(t)
		} else {
			tabs[i] = m.st.tab.Render(t)
		}
	}
	top := strings.Join(tabs, " ")
	if len(summary) > 0 {
		top += "   " + strings.Join(summary, "  ")
	}
	s.vp.SetWidth(w)
	s.vp.SetHeight(max(h-2, 1))
	return lipgloss.JoinVertical(lipgloss.Left, truncate(top, w), "", s.vp.View())
}

// isScrollKey reports whether a key only scrolls the viewport.
func isScrollKey(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "up", "down", "k", "j", "pgup", "pgdown", "home", "end", "g", "G", "ctrl+u", "ctrl+f", "ctrl+b", "space", "b", "u", "d":
		return true
	}
	return false
}

// textScreen shows read-only text, such as a dry-run request.
type textScreen struct {
	title string
	vp    viewport.Model
}

func newTextScreen(m *Model, title, content string) *textScreen {
	vp := viewport.New(viewport.WithWidth(m.width), viewport.WithHeight(m.height))
	vp.SetContent(content)
	return &textScreen{title: title, vp: vp}
}

func (s *textScreen) Title() string             { return s.title }
func (s *textScreen) Load(*Model) tea.Cmd       { return nil }
func (s *textScreen) Help(*Model) []key.Binding { return nil }

func (s *textScreen) Update(_ *Model, msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	s.vp, cmd = s.vp.Update(msg)
	return cmd
}

func (s *textScreen) View(_ *Model, w, h int) string {
	s.vp.SetWidth(w)
	s.vp.SetHeight(h)
	return s.vp.View()
}

func toYAML(v any) string {
	data, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<cannot render: %v>", err)
	}
	return string(data)
}
