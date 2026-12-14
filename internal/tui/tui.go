// Package tui implements the interactive terminal UI of ikctl. All API calls
// go through the sdk package; this package only renders and handles keys.
package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

// DefaultTimeout is the per-request timeout used when Options.Timeout is 0.
const DefaultTimeout = 30 * time.Second

// Options configures Run.
type Options struct {
	// Client is the API client. Required.
	Client *sdk.Client
	// Context is the config context name shown in the header.
	Context string
	// User is the user shown in the header; "" looks it up with Auth.Me.
	User string
	// Kind is the kind listed at start; "" opens the kind picker.
	Kind string
	// ReadOnly disables every mutation.
	ReadOnly bool
	// DryRun shows the GraphQL request of a mutation instead of sending it.
	DryRun bool
	// Refresh is the list auto-refresh interval; 0 disables it.
	Refresh time.Duration
	// Limit is the list page size; sdk.DefaultLimit if <= 0, at most sdk.MaxLimit.
	Limit int
	// Timeout is the per-request timeout; DefaultTimeout if <= 0.
	Timeout time.Duration
	// Editor is the editor command; "" uses $VISUAL, $EDITOR or vi.
	Editor string
	// NoColor disables colors.
	NoColor bool
	// In and Out are the terminal streams (stdin/stdout if nil).
	In  io.Reader
	Out io.Writer
}

// Run starts the TUI and blocks until the user quits or ctx is canceled.
func Run(ctx context.Context, o Options) error {
	m, err := newModel(ctx, o)
	if err != nil {
		return err
	}
	opts := []tea.ProgramOption{tea.WithContext(ctx)}
	if o.In != nil {
		opts = append(opts, tea.WithInput(o.In))
	}
	if o.Out != nil {
		opts = append(opts, tea.WithOutput(o.Out))
	}
	final, err := tea.NewProgram(m, opts...).Run()
	if fm, ok := final.(*Model); ok {
		m = fm
	}
	m.cleanupEdit()
	m.truncate(0)
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return nil
	}
	return err
}

// screen is one view on the navigation stack.
type screen interface {
	// Title is shown in the breadcrumb.
	Title() string
	// Load (re)loads the screen's data.
	Load(m *Model) tea.Cmd
	// Update handles a message addressed to the screen or a key press.
	Update(m *Model, msg tea.Msg) tea.Cmd
	// View renders the screen in a w x h area.
	View(m *Model, w, h int) string
	// Help returns the screen-specific key bindings.
	Help(m *Model) []key.Binding
}

// overlay is a modal dialog drawn over the current screen.
type overlay interface {
	// Update handles a key press; done closes the overlay.
	Update(m *Model, msg tea.KeyPressMsg) (cmd tea.Cmd, done bool)
	View(m *Model) string
}

// closer is implemented by screens holding resources (e.g. a log stream)
// that must be released when the screen is removed.
type closer interface{ Close() }

// targeted is implemented by result messages addressed to one screen.
type targeted interface{ target() screen }

// Model is the root Bubble Tea model.
type Model struct {
	ctx    context.Context
	opts   Options
	keys   keyMap
	st     styles
	help   help.Model
	spin   spinner.Model
	stack  []screen
	over   overlay
	edit   *editSession
	status string
	isErr  bool
	busy   int
	user   string
	width  int
	height int
	now    func() time.Time
}

func newModel(ctx context.Context, o Options) (*Model, error) {
	if o.Client == nil {
		return nil, errors.New("tui: no client")
	}
	if o.Limit <= 0 {
		o.Limit = sdk.DefaultLimit
	}
	o.Limit = min(o.Limit, sdk.MaxLimit) // the server returns no more per page
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	m := &Model{
		ctx:    ctx,
		opts:   o,
		keys:   newKeyMap(o.ReadOnly),
		st:     newStyles(!o.NoColor),
		help:   help.New(),
		spin:   spinner.New(spinner.WithSpinner(spinner.Dot)),
		width:  80,
		height: 24,
		now:    time.Now,
		user:   o.User,
	}
	m.stack = []screen{newKindsScreen(m)}
	if o.Kind != "" {
		k, ok := registry.Lookup(o.Kind)
		if !ok {
			return nil, fmt.Errorf("unknown kind %q (see 'ikctl api-resources')", o.Kind)
		}
		if !k.Supports(registry.VerbList) {
			return nil, fmt.Errorf("kind %q cannot be listed", k.Name)
		}
		m.stack = append(m.stack, newListScreen(m, k))
	}
	return m, nil
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.top().Load(m), m.spin.Tick}
	if m.user == "" {
		cmds = append(cmds, m.loadUser())
	}
	if m.opts.Refresh > 0 {
		cmds = append(cmds, m.tick())
	}
	return tea.Batch(cmds...)
}

type (
	userMsg    struct{ label string }
	tickMsg    struct{}
	doneMsg    struct{ msg tea.Msg }
	statusMsg  struct{ text string }
	errorMsg   struct{ err error }
	refreshMsg struct{}
)

func (m *Model) tick() tea.Cmd {
	return tea.Tick(m.opts.Refresh, func(time.Time) tea.Msg { return tickMsg{} })
}

// do runs fn in the background with the request timeout. The busy spinner is
// shown until it returns.
func (m *Model) do(fn func(ctx context.Context) tea.Msg) tea.Cmd {
	m.busy++
	parent, timeout := m.ctx, m.opts.Timeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		return doneMsg{msg: fn(ctx)}
	}
}

func (m *Model) loadUser() tea.Cmd {
	return m.do(func(ctx context.Context) tea.Msg {
		u, err := m.opts.Client.Auth.Me(ctx)
		if err != nil {
			return userMsg{label: "?"}
		}
		for _, s := range []string{u.Identifier, u.Email, u.DisplayName, u.ID} {
			if s != "" {
				return userMsg{label: s}
			}
		}
		return userMsg{}
	})
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if d, ok := msg.(doneMsg); ok {
		m.busy = max(m.busy-1, 0)
		msg = d.msg
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(msg.Width)
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case userMsg:
		m.user = msg.label
		return m, nil
	case statusMsg:
		m.setStatus(msg.text)
		return m, nil
	case errorMsg:
		m.setError(msg.err)
		return m, nil
	case refreshMsg:
		return m, m.top().Load(m)
	case tickMsg:
		var cmd tea.Cmd
		if _, ok := m.top().(*listScreen); ok && m.over == nil && m.edit == nil && m.busy == 0 {
			cmd = m.top().Load(m)
		}
		return m, tea.Batch(cmd, m.tick())
	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	case targeted:
		for _, s := range m.stack {
			if s == msg.target() {
				return m, s.Update(m, msg)
			}
		}
		return m, nil // the screen was closed; drop the stale result
	}
	if cmd, ok := m.handleEditMsg(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.handleMutationMsg(msg); ok {
		return m, cmd
	}
	return m, m.top().Update(m, msg)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if msg.String() == "ctrl+c" {
		return tea.Quit
	}
	if o := m.over; o != nil {
		cmd, done := o.Update(m, msg)
		if done && m.over == o { // the overlay may have opened another one
			m.over = nil
		}
		return cmd
	}
	switch {
	case key.Matches(msg, m.keys.Quit):
		return tea.Quit
	case key.Matches(msg, m.keys.Back):
		if len(m.stack) > 1 {
			m.truncate(len(m.stack) - 1)
			m.clearStatus()
			return m.top().Load(m) // it may be stale after a change
		}
		return nil
	case key.Matches(msg, m.keys.Help):
		m.help.ShowAll = !m.help.ShowAll
		return nil
	case key.Matches(msg, m.keys.Command):
		m.over = newPrompt(m, ":", "kind (e.g. resources, rs, templates)", "", m.switchKind)
		return nil
	}
	return m.top().Update(m, msg)
}

// switchKind opens the list of the named kind.
func (m *Model) switchKind(s string) tea.Cmd {
	s = strings.TrimSpace(s)
	switch s {
	case "":
		return nil
	case "q", "quit":
		return tea.Quit
	}
	k, ok := registry.Lookup(s)
	if !ok || !k.Supports(registry.VerbList) {
		m.setError(fmt.Errorf("unknown kind %q", s))
		return nil
	}
	return m.replace(newListScreen(m, k))
}

// push opens a screen on top of the current one.
func (m *Model) push(s screen) tea.Cmd {
	m.stack = append(m.stack, s)
	m.clearStatus()
	return s.Load(m)
}

// replace opens a screen right above the kind picker.
func (m *Model) replace(s screen) tea.Cmd {
	m.truncate(1)
	return m.push(s)
}

// truncate removes the screens above index n, releasing their resources.
func (m *Model) truncate(n int) {
	for _, s := range m.stack[n:] {
		if c, ok := s.(closer); ok {
			c.Close()
		}
	}
	m.stack = m.stack[:n]
}

func (m *Model) top() screen { return m.stack[len(m.stack)-1] }

func (m *Model) setStatus(s string) { m.status, m.isErr = s, false }
func (m *Model) clearStatus()       { m.status, m.isErr = "", false }

func (m *Model) setError(err error) {
	if err == nil {
		m.clearStatus()
		return
	}
	m.status, m.isErr = err.Error(), true
}

// entities returns the SDK client for kind.
func (m *Model) entities(k registry.Kind) *sdk.EntityClient {
	ec, err := m.opts.Client.Entities(k.Name)
	if err != nil {
		panic(err) // kinds always come from the registry
	}
	return ec
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	header := m.headerView()
	footer := m.footerView()
	bodyH := max(m.height-lipgloss.Height(header)-lipgloss.Height(footer), 1)
	var body string
	if m.over != nil {
		body = lipgloss.Place(m.width, bodyH, lipgloss.Center, lipgloss.Center, m.over.View(m))
	} else {
		body = m.top().View(m, m.width, bodyH)
	}
	body = lipgloss.NewStyle().Height(bodyH).MaxHeight(bodyH).Render(body)
	v := tea.NewView(lipgloss.JoinVertical(lipgloss.Left, header, body, footer))
	v.AltScreen = true
	v.WindowTitle = "ik"
	return v
}

func (m *Model) headerView() string {
	parts := []string{m.st.header.Render("ik")}
	if m.opts.Context != "" {
		parts = append(parts, "ctx "+m.opts.Context)
	}
	parts = append(parts, m.opts.Client.ServerURL())
	if m.user != "" {
		parts = append(parts, "user "+m.user)
	}
	if m.opts.ReadOnly {
		parts = append(parts, m.st.warnText.Render("read-only"))
	}
	if m.opts.DryRun {
		parts = append(parts, m.st.warnText.Render("dry-run"))
	}
	if m.busy > 0 {
		parts = append(parts, m.spin.View())
	}
	sep := m.st.muted.Render(" │ ")
	titles := make([]string, 0, len(m.stack))
	for _, s := range m.stack {
		titles = append(titles, s.Title())
	}
	crumbs := m.st.title.Render(strings.Join(titles, " › "))
	return truncate(strings.Join(parts, sep), m.width) + "\n" + truncate(crumbs, m.width)
}

func (m *Model) footerView() string {
	status := ""
	if m.status != "" {
		if m.isErr {
			status = m.st.errText.Render("Error: " + oneLine(m.status))
		} else {
			status = m.st.okText.Render(oneLine(m.status))
		}
	}
	short := append(m.top().Help(m), m.keys.Back, m.keys.Command, m.keys.Help, m.keys.Quit)
	full := [][]key.Binding{m.top().Help(m), {m.keys.Back, m.keys.Command, m.keys.Refresh, m.keys.Help, m.keys.Quit}}
	return truncate(status, m.width) + "\n" + m.help.View(helpKeys{short: [][]key.Binding{short}, full: full})
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncate(s string, w int) string {
	if w <= 0 {
		return s
	}
	return lipgloss.NewStyle().MaxWidth(w).Render(s)
}

// objName returns the display name of obj, or its id.
func objName(k registry.Kind, obj sdk.Object) string {
	if k.NamePath != "" {
		if n := obj.String(k.NamePath); n != "" {
			return n
		}
	}
	return obj.ID()
}

// editorCommand returns the editor command line.
func (m *Model) editorCommand() []string {
	for _, e := range []string{m.opts.Editor, os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if f := strings.Fields(e); len(f) > 0 {
			return f
		}
	}
	return []string{"vi"}
}
