package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

// editSession is an object being edited or created in the external editor.
type editSession struct {
	kind    registry.Kind
	id      string         // "" when creating
	name    string         // object name, for messages
	orig    map[string]any // spec before editing (update only)
	path    string         // temp manifest file
	written []byte         // file content as written, to detect "no changes"
}

type (
	editReadyMsg  struct{ session *editSession }
	editorExitMsg struct{ err error }
	editResultMsg struct {
		obj sdk.Object
		err error
	}
)

const editHeader = `# Lines starting with '#' are ignored. Save and quit to continue; quit
# without saving to cancel.
`

const updateHint = `# Only the top-level spec keys you change are sent. Removing a key does not
# unset it.
`

func (m *Model) startEdit(k registry.Kind, obj sdk.Object) tea.Cmd {
	if m.edit != nil {
		m.setError(fmt.Errorf("another edit is in progress"))
		return nil
	}
	ec, id := m.entities(k), obj.ID()
	return m.do(func(ctx context.Context) tea.Msg {
		full, err := ec.Get(ctx, id)
		if err != nil {
			return errorMsg{err: err}
		}
		spec, err := ec.EditTemplate(ctx, full)
		if err != nil {
			return errorMsg{err: err}
		}
		s := &editSession{kind: k, id: id, name: objName(k, full), orig: spec}
		header := editHeader + updateHint + fmt.Sprintf("# Editing %s %s.\n", k.Name, s.name)
		if err := s.write(header, sdk.Manifest{Kind: k.Name, ID: id, Spec: spec}); err != nil {
			return errorMsg{err: err}
		}
		return editReadyMsg{session: s}
	})
}

// startCreate opens a new-object manifest; from (optional) is copied.
func (m *Model) startCreate(k registry.Kind, from sdk.Object) tea.Cmd {
	if m.edit != nil {
		m.setError(fmt.Errorf("another edit is in progress"))
		return nil
	}
	if !k.Supports(registry.VerbCreate) {
		m.setError(fmt.Errorf("%s cannot be created", k.Plural))
		return nil
	}
	ec := m.entities(k)
	return m.do(func(ctx context.Context) tea.Msg {
		var src sdk.Object
		if from != nil {
			var err error
			if src, err = ec.Get(ctx, from.ID()); err != nil {
				return errorMsg{err: err}
			}
		}
		spec, err := ec.CreateTemplate(ctx, src)
		if err != nil {
			return errorMsg{err: err}
		}
		header := editHeader + fmt.Sprintf("# Creating a new %s.", k.Name)
		if src != nil {
			header += fmt.Sprintf(" Copied from %s; set a new name.", objName(k, src))
			if k.NamePath != "" {
				spec[sdk.ToSnake(k.NamePath)] = ""
			}
		}
		s := &editSession{kind: k, name: "new " + k.Name}
		if err := s.write(header+"\n", sdk.Manifest{Kind: k.Name, Spec: spec}); err != nil {
			return errorMsg{err: err}
		}
		return editReadyMsg{session: s}
	})
}

// write creates the temp manifest (mode 0600).
func (s *editSession) write(header string, man sdk.Manifest) error {
	body, err := man.Marshal()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "ikctl-*.yaml")
	if err != nil {
		return err
	}
	s.path = f.Name()
	s.written = append([]byte(header), body...)
	if _, err := f.Write(s.written); err != nil {
		_ = f.Close()
		_ = os.Remove(s.path)
		return err
	}
	return f.Close()
}

// openEditor runs the editor on the session file; the TUI is suspended meanwhile.
func (m *Model) openEditor() tea.Cmd {
	args := append(m.editorCommand(), m.edit.path)
	c := exec.Command(args[0], args[1:]...) //nolint:gosec // the user's own editor
	return tea.ExecProcess(c, func(err error) tea.Msg { return editorExitMsg{err: err} })
}

func (m *Model) cleanupEdit() {
	if m.edit != nil {
		_ = os.Remove(m.edit.path)
		m.edit = nil
	}
}

// handleEditMsg drives the edit flow.
func (m *Model) handleEditMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case editReadyMsg:
		if m.edit != nil { // started twice; keep the first
			_ = os.Remove(msg.session.path)
			return nil, true
		}
		m.edit = msg.session
		return m.openEditor(), true
	case editorExitMsg:
		if m.edit == nil {
			return nil, true
		}
		if msg.err != nil {
			m.setError(fmt.Errorf("editor: %w", msg.err))
			m.cleanupEdit()
			return nil, true
		}
		return m.afterEdit(), true
	case editResultMsg:
		if m.edit == nil {
			return nil, true
		}
		if msg.err != nil {
			return m.offerReedit("Request failed", msg.err), true
		}
		s := m.edit
		m.cleanupEdit()
		verb := "updated"
		if s.id == "" {
			verb = "created"
		}
		return m.handleMutation(mutationMsg{text: fmt.Sprintf("%s %s %s", s.kind.Name, objName(s.kind, msg.obj), verb)}), true
	}
	return nil, false
}

func (m *Model) handleMutation(msg mutationMsg) tea.Cmd {
	cmd, _ := m.handleMutationMsg(msg)
	return cmd
}

// afterEdit validates the edited file and asks before sending it.
func (m *Model) afterEdit() tea.Cmd {
	s := m.edit
	data, err := os.ReadFile(s.path)
	if err != nil {
		m.setError(err)
		m.cleanupEdit()
		return nil
	}
	if bytes.Equal(data, s.written) {
		m.setStatus("no changes; cancelled")
		m.cleanupEdit()
		return nil
	}
	man, err := parseEdited(s, data)
	if err != nil {
		return m.offerReedit("Invalid manifest", err)
	}
	ec := m.entities(s.kind)
	input := man.Spec
	if s.id != "" {
		input = sdk.ChangedFields(s.orig, man.Spec)
		if len(input) == 0 {
			m.setStatus("no changes; cancelled")
			m.cleanupEdit()
			return nil
		}
	} else {
		for k, v := range input {
			if v == nil {
				delete(input, k)
			}
		}
	}

	var title string
	var req sdk.Request
	if s.id != "" {
		title = fmt.Sprintf("Update %s %s?", s.kind.Name, s.name)
		req, err = ec.UpdateRequest(s.id, input)
	} else {
		title = fmt.Sprintf("Create %s?", s.kind.Name)
		req, err = ec.CreateRequest(input)
	}
	if err != nil {
		m.setError(err)
		m.cleanupEdit()
		return nil
	}
	if m.opts.DryRun {
		m.cleanupEdit()
		return showDryRun(title, req, nil)
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	body := "Fields: " + strings.Join(keys, ", ")
	if s.id != "" {
		body = "Changed fields: " + strings.Join(keys, ", ")
	}
	c := newConfirm(title, body, "", func() tea.Cmd {
		id := s.id
		return m.do(func(ctx context.Context) tea.Msg {
			var obj sdk.Object
			var err error
			if id != "" {
				obj, err = ec.Update(ctx, id, input)
			} else {
				obj, err = ec.Create(ctx, input)
			}
			return editResultMsg{obj: obj, err: err}
		})
	})
	c.onCancel = func() tea.Cmd {
		m.cleanupEdit()
		return func() tea.Msg { return statusMsg{text: "cancelled"} }
	}
	m.over = c
	return nil
}

// offerReedit shows err and lets the user fix the file in the editor again.
func (m *Model) offerReedit(what string, err error) tea.Cmd {
	c := newConfirm(what, err.Error()+"\n\nOpen the editor again to fix it?", "", func() tea.Cmd {
		if m.edit == nil {
			return nil
		}
		return m.openEditor()
	})
	c.onCancel = func() tea.Cmd {
		m.cleanupEdit()
		return func() tea.Msg { return errorMsg{err: fmt.Errorf("%s: %w", strings.ToLower(what), err)} }
	}
	m.over = c
	return nil
}

func parseEdited(s *editSession, data []byte) (sdk.Manifest, error) {
	ms, err := sdk.ParseManifests(data)
	if err != nil {
		return sdk.Manifest{}, err
	}
	if len(ms) != 1 {
		return sdk.Manifest{}, fmt.Errorf("expected exactly one document, found %d", len(ms))
	}
	man := ms[0]
	if k, ok := registry.Lookup(man.Kind); !ok || k.Name != s.kind.Name {
		return sdk.Manifest{}, fmt.Errorf("kind must stay %q", s.kind.Name)
	}
	if man.ID != s.id {
		return sdk.Manifest{}, fmt.Errorf("id must stay %q", s.id)
	}
	if man.Spec == nil {
		return sdk.Manifest{}, fmt.Errorf("missing spec")
	}
	return man, nil
}
