package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

// isDangerous reports whether an action needs the object name typed to
// confirm: anything that provisions, destroys or deletes.
func isDangerous(action string) bool {
	a := strings.ToLower(action)
	return a == "execute" || strings.Contains(a, "destroy") || strings.Contains(a, "delete")
}

type (
	// actionsMsg carries the allowed actions of an object for the picker.
	actionsMsg struct {
		kind    registry.Kind
		obj     sdk.Object
		actions []string
		err     error
	}
	// mutationMsg reports the result of a state-changing request.
	mutationMsg struct {
		text    string
		err     error
		deleted string // id of a deleted object
	}
	// dryRunMsg shows a request that was not sent.
	dryRunMsg struct {
		title string
		req   sdk.Request
		err   error
	}
)

// objectKeys handles the keys that act on one object (list row or detail).
func (m *Model) objectKeys(msg tea.KeyPressMsg, k registry.Kind, obj sdk.Object) (tea.Cmd, bool) {
	if obj == nil {
		return nil, false
	}
	switch {
	case key.Matches(msg, m.keys.Action) && k.Supports(registry.VerbAction):
		return m.startAction(k, obj), true
	case key.Matches(msg, m.keys.Delete) && k.Supports(registry.VerbDelete):
		return m.startDelete(k, obj), true
	case key.Matches(msg, m.keys.Edit) && k.Supports(registry.VerbUpdate):
		return m.startEdit(k, obj), true
	case key.Matches(msg, m.keys.Clone) && k.Supports(registry.VerbCreate):
		return m.startCreate(k, obj), true
	}
	return nil, false
}

func (m *Model) startAction(k registry.Kind, obj sdk.Object) tea.Cmd {
	ec := m.entities(k)
	return m.do(func(ctx context.Context) tea.Msg {
		actions, err := ec.Actions(ctx, obj.ID())
		return actionsMsg{kind: k, obj: obj, actions: actions, err: err}
	})
}

func (m *Model) openActionPicker(msg actionsMsg) {
	if msg.err != nil {
		m.setError(msg.err)
		return
	}
	name := objName(msg.kind, msg.obj)
	if len(msg.actions) == 0 {
		m.setStatus(fmt.Sprintf("no actions are allowed on %s %s right now", msg.kind.Name, name))
		return
	}
	m.over = &picker{
		title: fmt.Sprintf("Run action on %s %s", msg.kind.Name, name),
		items: msg.actions,
		onSelect: func(action string) tea.Cmd {
			return m.confirmAction(msg.kind, msg.obj, action)
		},
	}
}

func (m *Model) confirmAction(k registry.Kind, obj sdk.Object, action string) tea.Cmd {
	ec, id, name := m.entities(k), obj.ID(), objName(k, obj)
	title := fmt.Sprintf("Run %q on %s %s?", action, k.Name, name)
	if m.opts.DryRun {
		req, err := ec.ActionRequest(id, action)
		return showDryRun(title, req, err)
	}
	typed := ""
	body := ""
	if isDangerous(action) {
		typed = name
		body = "This may provision or tear down real infrastructure."
	}
	m.over = newConfirm(title, body, typed, func() tea.Cmd {
		return m.do(func(ctx context.Context) tea.Msg {
			_, err := ec.Action(ctx, id, action)
			return mutationMsg{text: fmt.Sprintf("%s %s: %s requested", k.Name, name, action), err: err}
		})
	})
	return nil
}

func (m *Model) startDelete(k registry.Kind, obj sdk.Object) tea.Cmd {
	ec, id, name := m.entities(k), obj.ID(), objName(k, obj)
	title := fmt.Sprintf("Delete %s %s?", k.Name, name)
	if m.opts.DryRun {
		req, err := ec.DeleteRequest(id)
		return showDryRun(title, req, err)
	}
	m.over = newConfirm(title, "The object is deleted permanently.", name, func() tea.Cmd {
		return m.do(func(ctx context.Context) tea.Msg {
			err := ec.Delete(ctx, id)
			return mutationMsg{text: fmt.Sprintf("%s %s deleted", k.Name, name), err: err, deleted: id}
		})
	})
	return nil
}

func showDryRun(title string, req sdk.Request, err error) tea.Cmd {
	return func() tea.Msg { return dryRunMsg{title: title, req: req, err: err} }
}

// handleMutationMsg handles results of actions, deletes, updates and creates.
func (m *Model) handleMutationMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case actionsMsg:
		m.openActionPicker(msg)
		return nil, true
	case dryRunMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return nil, true
		}
		content := "# dry run: this request was not sent\n" + toYAML(msg.req)
		cmd := m.push(newTextScreen(m, "dry run", content))
		m.setStatus("dry run: " + msg.title)
		return cmd, true
	case mutationMsg:
		if msg.err != nil {
			m.setError(msg.err)
			return nil, true
		}
		if msg.deleted != "" {
			if d, ok := m.top().(*detailScreen); ok && d.id == msg.deleted && len(m.stack) > 1 {
				m.truncate(len(m.stack) - 1)
			}
		}
		cmd := m.top().Load(m)
		m.setStatus(msg.text)
		return cmd, true
	}
	return nil, false
}
