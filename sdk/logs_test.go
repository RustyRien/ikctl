package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/rustyrien/ikctl/sdk"
)

func TestLogsLatestRun(t *testing.T) {
	c, fs := newFakeServer(t, func(q string, vars map[string]any) (int, string) {
		filter, _ := vars["filter"].(map[string]any)
		if _, ok := filter["execution_start"]; !ok {
			return 200, `{"data":{"logs":[{"executionStart":42,"level":"footer","data":"done"}]}}`
		}
		return 200, `{"data":{"logs":[{"level":"header","data":"User: a Action: execute","executionStart":42},{"level":"info","data":"hello","executionStart":42}]}}`
	})
	lines, err := c.Resources.Logs(context.Background(), "r1", sdk.LogOptions{Level: "info"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[1].Data != "hello" {
		t.Errorf("lines = %+v", lines)
	}
	if len(fs.requests) != 2 {
		t.Fatalf("requests = %d", len(fs.requests))
	}
	first, second := fs.requests[0].Variables, fs.requests[1].Variables
	if got, _ := json.Marshal(first["sort"]); string(got) != `["created_at","DESC"]` {
		t.Errorf("latest run lookup sort = %s", got)
	}
	if got, _ := json.Marshal(second["filter"]); string(got) != `{"entity_id":"r1","execution_start":42,"level":"info"}` {
		t.Errorf("run filter = %s", got)
	}
	if got, _ := json.Marshal(second["sort"]); string(got) != `["created_at","ASC"]` {
		t.Errorf("run sort = %s", got)
	}
}

func TestLogsTailIsChronological(t *testing.T) {
	c, fs := newFakeServer(t, func(string, map[string]any) (int, string) {
		return 200, `{"data":{"logs":[{"data":"c"},{"data":"b"}]}}`
	})
	lines, err := c.Resources.Logs(context.Background(), "r1", sdk.LogOptions{AllRuns: true, Tail: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0].Data != "b" || lines[1].Data != "c" {
		t.Errorf("lines = %+v", lines)
	}
	if got, _ := json.Marshal(fs.requests[0].Variables["range"]); string(got) != "[0,2]" {
		t.Errorf("range = %s", got)
	}
}

func TestLogsTailPastServerCap(t *testing.T) {
	const total = 2500 // lines "0".."2499", oldest first
	c, fs := newFakeServer(t, func(_ string, vars map[string]any) (int, string) {
		r := vars["range"].([]any)
		start, end := int(r[0].(float64)), int(r[1].(float64))
		end = min(end, start+sdk.MaxLimit, total)
		lines := []sdk.LogEntry{}
		for i := start; i < end; i++ { // newest first, as requested
			n := fmt.Sprint(total - 1 - i)
			lines = append(lines, sdk.LogEntry{ID: n, Data: n})
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"logs": lines}})
		return 200, string(body)
	})
	lines, err := c.Resources.Logs(context.Background(), "r1", sdk.LogOptions{AllRuns: true, Tail: 1500})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1500 || lines[0].Data != "1000" || lines[1499].Data != "2499" {
		t.Fatalf("got %d lines, first %+v", len(lines), lines[0])
	}
	var ranges []string
	for _, r := range fs.requests {
		got, _ := json.Marshal(r.Variables["range"])
		ranges = append(ranges, string(got))
	}
	if strings.Join(ranges, " ") != "[0,1000] [1000,1500]" {
		t.Errorf("ranges = %v", ranges)
	}
}

func TestLogsNoRun(t *testing.T) {
	c, fs := newFakeServer(t, func(string, map[string]any) (int, string) { return 200, `{"data":{"logs":[]}}` })
	lines, err := c.Resources.Logs(context.Background(), "r1", sdk.LogOptions{})
	if err != nil || len(lines) != 0 || len(fs.requests) != 1 {
		t.Errorf("lines %v err %v requests %d", lines, err, len(fs.requests))
	}
}

func TestLogRuns(t *testing.T) {
	c, fs := newFakeServer(t, func(string, map[string]any) (int, string) {
		return 200, `{"data":{"logs":[{"executionStart":7,"createdAt":"2026-01-02T00:00:00Z","data":"User: a Action: destroy","revision":2}]}}`
	})
	runs, err := c.Resources.LogRuns(context.Background(), "r1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ExecutionStart != 7 || runs[0].Header != "User: a Action: destroy" || runs[0].Revision != 2 {
		t.Errorf("runs = %+v", runs)
	}
	if got, _ := json.Marshal(fs.requests[0].Variables["filter"]); string(got) != `{"entity_id":"r1","level":"header"}` {
		t.Errorf("filter = %s", got)
	}
}

// wsServer is a minimal graphql-transport-ws server. script runs after the
// subscribe message was received.
func wsServer(t *testing.T, script func(ctx context.Context, conn *websocket.Conn, sub map[string]any)) *sdk.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sdk.GraphQLPath {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{sdk.SubscriptionProtocol}})
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		defer func() { _ = conn.CloseNow() }()
		if conn.Subprotocol() != sdk.SubscriptionProtocol {
			t.Errorf("subprotocol = %q", conn.Subprotocol())
		}
		ctx := r.Context()
		var init map[string]any
		if err := wsjson.Read(ctx, conn, &init); err != nil {
			t.Errorf("read init: %v", err)
			return
		}
		payload, _ := init["payload"].(map[string]any)
		if init["type"] != "connection_init" || payload["token"] != testToken {
			_ = conn.Close(4403, "Forbidden")
			return
		}
		_ = wsjson.Write(ctx, conn, map[string]any{"type": "connection_ack"})
		var sub map[string]any
		if err := wsjson.Read(ctx, conn, &sub); err != nil {
			t.Errorf("read subscribe: %v", err)
			return
		}
		script(ctx, conn, sub)
	}))
	t.Cleanup(srv.Close)
	c, err := sdk.New(sdk.WithServer(srv.URL), sdk.WithToken(testToken), sdk.WithTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLogStream(t *testing.T) {
	c := wsServer(t, func(ctx context.Context, conn *websocket.Conn, sub map[string]any) {
		payload, _ := sub["payload"].(map[string]any)
		vars, _ := payload["variables"].(map[string]any)
		if sub["type"] != "subscribe" || !strings.Contains(fmt.Sprint(payload["query"]), "logStream(") ||
			vars["entityName"] != "source_code_version" || vars["entityId"] != "v1" {
			t.Errorf("subscribe = %v", sub)
		}
		_ = wsjson.Write(ctx, conn, map[string]any{"type": "ping"})
		var pong map[string]any
		if err := wsjson.Read(ctx, conn, &pong); err != nil || pong["type"] != "pong" {
			t.Errorf("pong = %v %v", pong, err)
		}
		for _, line := range []string{"one", "two"} {
			_ = wsjson.Write(ctx, conn, map[string]any{"id": sub["id"], "type": "next", "payload": map[string]any{
				"data": map[string]any{"logStream": map[string]any{"level": "info", "data": line, "executionStart": 9}}}})
		}
		_ = wsjson.Write(ctx, conn, map[string]any{"id": sub["id"], "type": "complete"})
		_, _, _ = conn.Read(ctx) // wait for the client to close
	})
	ctx := context.Background()
	stream, err := c.SourceCodeVersions.LogStream(ctx, "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	var got []string
	for {
		l, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, l.Data)
	}
	if strings.Join(got, ",") != "one,two" {
		t.Errorf("got %v", got)
	}
	if err := stream.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestLogStreamErrors(t *testing.T) {
	t.Run("graphql error", func(t *testing.T) {
		c := wsServer(t, func(ctx context.Context, conn *websocket.Conn, sub map[string]any) {
			_ = wsjson.Write(ctx, conn, map[string]any{"id": sub["id"], "type": "error", "payload": []map[string]any{
				{"message": "WebSocket subscriptions are disabled"}}})
			_, _, _ = conn.Read(ctx)
		})
		stream, err := c.Resources.LogStream(context.Background(), "r1")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }()
		if _, err := stream.Next(context.Background()); err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("rejected token", func(t *testing.T) {
		c := wsServer(t, nil)
		c2, _ := sdk.New(sdk.WithServer(c.ServerURL()), sdk.WithToken("ik_ffffffffffffffffffffffffffffffff_x"))
		_, err := c2.Resources.LogStream(context.Background(), "r1")
		if !sdk.IsUnauthorized(err) {
			t.Errorf("err = %v, want unauthorized", err)
		}
	})
	t.Run("kind without logs", func(t *testing.T) {
		c, _ := newFakeServer(t, nil)
		if _, err := c.Templates.LogStream(context.Background(), "t1"); err == nil {
			t.Error("templates have no log stream")
		}
	})
	t.Run("canceled", func(t *testing.T) {
		c := wsServer(t, func(ctx context.Context, conn *websocket.Conn, _ map[string]any) {
			_, _, _ = conn.Read(ctx)
		})
		stream, err := c.Resources.LogStream(context.Background(), "r1")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if _, err := stream.Next(ctx); err == nil {
			t.Error("Next should fail when ctx ends")
		}
	})
}
