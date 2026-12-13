package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/rustyrien/ikctl/sdk"
)

const (
	testToken = "ik_0123456789abcdef0123456789abcdef_s3cr_et-value"
	idA       = "11111111-1111-1111-1111-111111111111"
	idB       = "22222222-2222-2222-2222-222222222222"
)

// fakeAPI is a minimal InfraKitchen GraphQL server.
type fakeAPI struct {
	mu       sync.Mutex
	requests []sdk.Request
	total    int
	actions  []string
	streams  int           // log streams opened
	closed   chan struct{} // receives when a stream is closed by the client
}

// serveStream sends one live log line and waits until the client closes.
func (f *fakeAPI) serveStream(t *testing.T, w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{sdk.SubscriptionProtocol}})
	if err != nil {
		t.Errorf("accept: %v", err)
		return
	}
	defer func() { _ = conn.CloseNow() }()
	f.mu.Lock()
	f.streams++
	f.mu.Unlock()
	ctx := r.Context()
	var msg map[string]any
	_ = wsjson.Read(ctx, conn, &msg) // connection_init
	_ = wsjson.Write(ctx, conn, map[string]any{"type": "connection_ack"})
	_ = wsjson.Read(ctx, conn, &msg) // subscribe
	_ = wsjson.Write(ctx, conn, map[string]any{"id": msg["id"], "type": "next", "payload": map[string]any{
		"data": map[string]any{"logStream": map[string]any{"level": "info", "data": "live line", "createdAt": "2026-01-01T00:00:05Z"}}}})
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			f.closed <- struct{}{}
			return
		}
	}
}

func (f *fakeAPI) handle(q string, vars map[string]any) string {
	obj := func(id, name string) string {
		return fmt.Sprintf(`{"id":%q,"name":%q,"description":"d","state":"PROVISIONED","status":"DONE",`+
			`"createdAt":"2026-01-01T00:00:00Z","labels":["x"],"template":{"id":%q,"name":"Dummy VPC"},`+
			`"parents":[{"id":%q,"name":"env"}]}`, id, name, idB, idB)
	}
	switch {
	case strings.Contains(q, "__type"):
		return `{"errors":[{"message":"GraphQL introspection has been disabled"}]}`
	case strings.Contains(q, "items: resources("), strings.Contains(q, "items: templates("):
		return fmt.Sprintf(`{"data":{"items":[%s,%s],"total":%d}}`, obj(idA, "vpc-a"), obj(idB, "vpc-b"), f.total)
	case strings.Contains(q, "logs(filter"):
		if filter, _ := vars["filter"].(map[string]any); filter["execution_start"] == nil {
			return `{"data":{"logs":[{"executionStart":42}]}}`
		}
		return `{"data":{"logs":[{"level":"info","data":"planning","createdAt":"2026-01-01T00:00:01Z"},` +
			`{"level":"header","data":"User: alice Action: execute","createdAt":"2026-01-01T00:00:00Z"}]}}`
	case strings.Contains(q, "Actions("):
		data, _ := json.Marshal(f.actions)
		return fmt.Sprintf(`{"data":{"actions":%s}}`, data)
	case strings.HasPrefix(q, "query Get"):
		id, _ := vars["id"].(string)
		name := map[string]string{idA: "vpc-a", idB: "vpc-b"}[id]
		return fmt.Sprintf(`{"data":{"item":%s}}`, obj(id, name))
	case strings.Contains(q, "deleteResource"):
		return `{"data":{"deleted":true}}`
	case strings.HasPrefix(q, "mutation"):
		return fmt.Sprintf(`{"data":{"item":%s}}`, obj(idA, "vpc-a"))
	}
	return `{"errors":[{"message":"unexpected query"}]}`
}

func (f *fakeAPI) mutations() []sdk.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sdk.Request
	for _, r := range f.requests {
		if strings.HasPrefix(r.Query, "mutation") {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeAPI) last(prefix string) sdk.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.requests) - 1; i >= 0; i-- {
		if strings.HasPrefix(f.requests[i].Query, prefix) {
			return f.requests[i]
		}
	}
	return sdk.Request{}
}

func newTestModel(t *testing.T, o Options) (*Model, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{total: 2, actions: []string{"approve", "destroy"}, closed: make(chan struct{}, 4)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			api.serveStream(t, w, r)
			return
		}
		if r.URL.Path == sdk.MePath {
			_, _ = w.Write([]byte(`{"id":"u1","identifier":"alice"}`))
			return
		}
		var req sdk.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		api.mu.Lock()
		api.requests = append(api.requests, req)
		api.mu.Unlock()
		_, _ = w.Write([]byte(api.handle(req.Query, req.Variables)))
	}))
	t.Cleanup(srv.Close)
	c, err := sdk.New(sdk.WithServer(srv.URL), sdk.WithToken(testToken))
	if err != nil {
		t.Fatal(err)
	}
	o.Client, o.NoColor = c, true
	m, err := newModel(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	t.Cleanup(m.cleanupEdit)
	run(t, m, m.Init())
	return m, api
}

// run executes cmd and feeds the resulting messages back into the model until
// nothing is left. Timers are skipped; an external editor is never started.
func run(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := runCmd(c)
		switch msg := msg.(type) {
		case nil, spinner.TickMsg, tickMsg:
			continue
		case tea.BatchMsg:
			queue = append(queue, msg...)
			continue
		}
		if strings.Contains(fmt.Sprintf("%T", msg), "execMsg") {
			continue // the editor; tests edit the file themselves
		}
		_, next := m.Update(msg)
		queue = append(queue, next)
	}
}

// runCmd returns the message of cmd, or nil for timers (cursor blink and
// the like) that do not finish quickly. API calls hit a local server.
func runCmd(cmd tea.Cmd) tea.Msg {
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(200 * time.Millisecond):
		return nil
	}
}

func press(t *testing.T, m *Model, keys ...string) {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "down":
			msg = tea.KeyPressMsg{Code: tea.KeyDown}
		case "tab":
			msg = tea.KeyPressMsg{Code: tea.KeyTab}
		case "ctrl+d":
			msg = tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		_, cmd := m.Update(msg)
		run(t, m, cmd)
	}
}

func typeText(t *testing.T, m *Model, s string) {
	t.Helper()
	for _, r := range s {
		press(t, m, string(r))
	}
}

func view(m *Model) string { return m.View().Content }

func TestListAndDetail(t *testing.T) {
	m, _ := newTestModel(t, Options{Kind: "rs"})
	v := view(m)
	for _, want := range []string{"resources", "vpc-a", "vpc-b", "Dummy VPC", "PROVISIONED", "1–2 of 2", "user alice"} {
		if !strings.Contains(v, want) {
			t.Errorf("list view misses %q:\n%s", want, v)
		}
	}
	press(t, m, "down", "enter")
	v = view(m)
	if !strings.Contains(v, "name: vpc-b") || !strings.Contains(v, "resources › vpc-b") {
		t.Errorf("detail view:\n%s", v)
	}
	press(t, m, "tab")
	if v = view(m); !strings.Contains(v, "• approve") || !strings.Contains(v, "• destroy") {
		t.Errorf("actions tab:\n%s", v)
	}
	press(t, m, "esc")
	if _, ok := m.top().(*listScreen); !ok {
		t.Errorf("esc did not go back to the list")
	}
}

func TestListFilterSortAndPaging(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "resources", Limit: 2})
	api.total = 5
	press(t, m, "r", "n")
	if got, _ := json.Marshal(api.last("query List").Variables["range"]); string(got) != "[2,4]" {
		t.Errorf("next page range = %s", got)
	}
	press(t, m, "/")
	typeText(t, m, "vpc")
	press(t, m, "enter")
	vars := api.last("query List").Variables
	if got, _ := json.Marshal(vars["filter"]); string(got) != `{"name__like":"vpc"}` {
		t.Errorf("filter = %s", got)
	}
	if got, _ := json.Marshal(vars["range"]); string(got) != "[0,2]" {
		t.Errorf("filter should reset the page, range = %s", got)
	}
	press(t, m, "s", "S")
	if got, _ := json.Marshal(api.last("query List").Variables["sort"]); string(got) != `["name","DESC"]` {
		t.Errorf("sort = %s", got)
	}
}

func TestSwitchKind(t *testing.T) {
	m, _ := newTestModel(t, Options{})
	press(t, m, ":")
	typeText(t, m, "tpl")
	press(t, m, "enter")
	l, ok := m.top().(*listScreen)
	if !ok || l.kind.Name != "template" || len(m.stack) != 2 {
		t.Fatalf("top = %#v", m.top())
	}
}

func TestActions(t *testing.T) {
	tests := []struct {
		name     string
		keys     []string
		typed    string
		wantSent string // action sent, "" for none
	}{
		{"approve with y", []string{"a", "enter", "y"}, "", "approve"},
		{"approve declined", []string{"a", "enter", "n"}, "", ""},
		{"destroy needs the name", []string{"a", "down", "enter"}, "vpc-a", "destroy"},
		{"destroy with wrong name", []string{"a", "down", "enter"}, "nope", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, api := newTestModel(t, Options{Kind: "rs"})
			press(t, m, tt.keys...)
			if tt.typed != "" {
				if _, ok := m.over.(*confirm); !ok {
					t.Fatalf("no typed confirm, overlay %T", m.over)
				}
				typeText(t, m, tt.typed)
				press(t, m, "enter")
			}
			muts := api.mutations()
			if tt.wantSent == "" {
				if len(muts) != 0 {
					t.Errorf("unexpected mutations: %v", muts)
				}
				return
			}
			if len(muts) != 1 {
				t.Fatalf("mutations = %v", muts)
			}
			input, _ := muts[0].Variables["input"].(map[string]any)
			if input["action"] != tt.wantSent || muts[0].Variables["id"] != idA {
				t.Errorf("sent %v", muts[0].Variables)
			}
			if !strings.Contains(m.status, tt.wantSent+" requested") {
				t.Errorf("status = %q", m.status)
			}
		})
	}
}

func TestDelete(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs"})
	press(t, m, "enter", "ctrl+d")
	typeText(t, m, "vpc-a")
	press(t, m, "enter")
	muts := api.mutations()
	if len(muts) != 1 || !strings.Contains(muts[0].Query, "deleteResource") {
		t.Fatalf("mutations = %v", muts)
	}
	if _, ok := m.top().(*listScreen); !ok {
		t.Errorf("deleting from the detail view should return to the list, top %T", m.top())
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs", DryRun: true})
	press(t, m, "ctrl+d")
	if v := view(m); !strings.Contains(v, "deleteResource") || !strings.Contains(v, "not sent") {
		t.Errorf("dry-run view:\n%s", v)
	}
	press(t, m, "esc", "a", "down", "enter")
	if v := view(m); !strings.Contains(v, "resourceAction") || !strings.Contains(v, "destroy") {
		t.Errorf("dry-run action view:\n%s", v)
	}
	if muts := api.mutations(); len(muts) != 0 {
		t.Errorf("dry run sent %v", muts)
	}
}

func TestReadOnly(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs", ReadOnly: true})
	press(t, m, "a", "ctrl+d", "e", "c", "C")
	if m.over != nil || m.edit != nil {
		t.Errorf("read-only opened overlay %T / edit %v", m.over, m.edit)
	}
	if muts := api.mutations(); len(muts) != 0 {
		t.Errorf("read-only sent %v", muts)
	}
	if strings.Contains(view(m), "delete") {
		t.Errorf("help shows mutating keys:\n%s", view(m))
	}
}

// editFile replaces old with new in the session file, as a user would.
func editFile(t *testing.T, m *Model, old, repl string) {
	t.Helper()
	if m.edit == nil {
		t.Fatal("no edit session")
	}
	data, err := os.ReadFile(m.edit.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%q not in manifest:\n%s", old, data)
	}
	if err := os.WriteFile(m.edit.path, []byte(strings.Replace(string(data), old, repl, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd := m.Update(editorExitMsg{})
	run(t, m, cmd)
}

func TestEditSendsOnlyChangedFields(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs"})
	press(t, m, "e")
	path := m.edit.path
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("temp file %v %v", fi, err)
	}
	editFile(t, m, "description: d", "description: new")
	c, ok := m.over.(*confirm)
	if !ok || !strings.Contains(c.body, "Changed fields: description") {
		t.Fatalf("confirm = %#v", m.over)
	}
	press(t, m, "y")
	muts := api.mutations()
	if len(muts) != 1 || !strings.Contains(muts[0].Query, "updateResource") {
		t.Fatalf("mutations = %v", muts)
	}
	if got, _ := json.Marshal(muts[0].Variables["input"]); string(got) != `{"description":"new"}` {
		t.Errorf("input = %s", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("temp file not removed: %v", err)
	}
	if m.edit != nil || !strings.Contains(m.status, "updated") {
		t.Errorf("edit %v status %q", m.edit, m.status)
	}
}

func TestEditUnchangedCancels(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs"})
	press(t, m, "e")
	_, cmd := m.Update(editorExitMsg{})
	run(t, m, cmd)
	if m.edit != nil || m.over != nil || !strings.Contains(m.status, "no changes") || len(api.mutations()) != 0 {
		t.Errorf("edit %v over %T status %q", m.edit, m.over, m.status)
	}
}

func TestEditInvalidOffersReedit(t *testing.T) {
	m, _ := newTestModel(t, Options{Kind: "rs"})
	press(t, m, "e")
	editFile(t, m, "kind: resource", "kind: template")
	c, ok := m.over.(*confirm)
	if !ok || !strings.Contains(c.body, `kind must stay "resource"`) {
		t.Fatalf("overlay = %#v", m.over)
	}
	press(t, m, "n")
	if m.edit != nil || !m.isErr {
		t.Errorf("edit %v status %q", m.edit, m.status)
	}
}

func TestCloneDryRun(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs", DryRun: true})
	press(t, m, "C")
	editFile(t, m, "name: \"\"", "name: vpc-c")
	v := view(m)
	for _, want := range []string{"createResource", "vpc-c", "templateId", "not sent"} {
		if !strings.Contains(v, want) {
			t.Errorf("dry-run create view misses %q:\n%s", want, v)
		}
	}
	if muts := api.mutations(); len(muts) != 0 {
		t.Errorf("dry run sent %v", muts)
	}
}

func TestLogsTabAndFollow(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs", ReadOnly: true})
	press(t, m, "enter")
	d := m.top().(*detailScreen)
	if got := strings.Join(d.tabs, ","); got != "YAML,Actions,Tree,Logs" {
		t.Fatalf("tabs = %s", got)
	}
	press(t, m, "tab", "tab", "tab")
	v := view(m)
	if !strings.Contains(v, "==> User: alice Action: execute") || !strings.Contains(v, "planning") {
		t.Errorf("logs tab:\n%s", v)
	}

	press(t, m, "f") // following is not a change, so it works in read-only mode
	if v = view(m); !strings.Contains(v, "live line") || !strings.Contains(v, "following live") {
		t.Errorf("following:\n%s", v)
	}
	press(t, m, "down") // scrolling keeps following
	if !d.logs.following {
		t.Error("scrolling stopped following")
	}
	press(t, m, "f")
	waitClosed(t, api)
	if d.logs.following || d.logs.stream != nil {
		t.Error("f did not stop following")
	}

	press(t, m, "f", "esc") // leaving the screen closes the stream
	waitClosed(t, api)
	if d.logs.stream != nil {
		t.Error("stream still open after leaving the screen")
	}
	if api.streams != 2 {
		t.Errorf("streams opened = %d", api.streams)
	}
}

func TestOtherKeysStopFollowing(t *testing.T) {
	m, api := newTestModel(t, Options{Kind: "rs"})
	press(t, m, "enter", "tab", "tab", "tab", "f")
	press(t, m, "r") // a refresh must not wait behind the open stream
	waitClosed(t, api)
	if d := m.top().(*detailScreen); d.logs.following {
		t.Error("refresh did not stop following")
	}
}

func waitClosed(t *testing.T, api *fakeAPI) {
	t.Helper()
	select {
	case <-api.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the log stream was not closed")
	}
}
