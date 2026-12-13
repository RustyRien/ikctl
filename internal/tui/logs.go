package tui

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/rustyrien/ikctl/sdk"
)

const (
	tabLogs = "Logs"
	// maxLogLines caps the lines kept in memory while following.
	maxLogLines = 5000
)

// logView holds the Logs tab state of a detail screen.
type logView struct {
	lines     []sdk.LogEntry
	loaded    bool
	err       error
	seq       int
	following bool
	stream    *sdk.LogStream
	ctx       context.Context // ends when following stops
	cancel    context.CancelFunc
	streamSeq int
}

type (
	logsMsg struct {
		to    *detailScreen
		seq   int
		lines []sdk.LogEntry
		err   error
	}
	streamOpenMsg struct {
		to     *detailScreen
		seq    int
		stream *sdk.LogStream
		err    error
	}
	streamLineMsg struct {
		to   *detailScreen
		seq  int
		line sdk.LogEntry
		err  error
	}
)

func (l logsMsg) target() screen       { return l.to }
func (l streamOpenMsg) target() screen { return l.to }
func (l streamLineMsg) target() screen { return l.to }

// loadLogs reads the stored lines of the latest run.
func (s *detailScreen) loadLogs(m *Model) tea.Cmd {
	s.logs.seq++
	seq, ec, id := s.logs.seq, m.entities(s.kind), s.id
	return m.do(func(ctx context.Context) tea.Msg {
		lines, err := ec.Logs(ctx, id, sdk.LogOptions{Tail: maxLogLines})
		return logsMsg{to: s, seq: seq, lines: lines, err: err}
	})
}

// startFollow subscribes to new log lines over the WebSocket.
func (s *detailScreen) startFollow(m *Model) tea.Cmd {
	s.stopFollow()
	s.logs.following = true
	s.logs.streamSeq++
	ctx, cancel := context.WithCancel(m.ctx)
	s.logs.ctx, s.logs.cancel = ctx, cancel
	seq, ec, id := s.logs.streamSeq, m.entities(s.kind), s.id
	m.setStatus("following live logs (f to stop)")
	return m.do(func(hctx context.Context) tea.Msg {
		st, err := ec.LogStream(hctx, id) // hctx bounds the handshake only
		return streamOpenMsg{to: s, seq: seq, stream: st, err: err}
	})
}

// stopFollow closes the stream. The server may hold up other requests made
// with the same token while a stream is open, so streams are closed before
// any other request of this screen and when it is left.
func (s *detailScreen) stopFollow() {
	s.logs.following = false
	s.logs.streamSeq++
	if s.logs.cancel != nil {
		s.logs.cancel()
		s.logs.cancel = nil
	}
	if s.logs.stream != nil {
		_ = s.logs.stream.Close()
		s.logs.stream = nil
	}
}

// Close implements closer.
func (s *detailScreen) Close() { s.stopFollow() }

func nextLine(ctx context.Context, s *detailScreen, seq int, st *sdk.LogStream) tea.Cmd {
	return func() tea.Msg {
		l, err := st.Next(ctx)
		return streamLineMsg{to: s, seq: seq, line: l, err: err}
	}
}

// updateLogs handles log messages; ok is false for other messages.
func (s *detailScreen) updateLogs(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case logsMsg:
		if msg.seq == s.logs.seq {
			s.logs.lines, s.logs.err, s.logs.loaded = msg.lines, msg.err, true
			s.setContent(m)
			s.vp.GotoBottom()
		}
		return nil, true
	case streamOpenMsg:
		if msg.seq != s.logs.streamSeq {
			if msg.stream != nil {
				_ = msg.stream.Close()
			}
			return nil, true
		}
		if msg.err != nil {
			s.stopFollow()
			m.setError(msg.err)
			return nil, true
		}
		s.logs.stream = msg.stream
		return nextLine(s.logs.ctx, s, msg.seq, msg.stream), true
	case streamLineMsg:
		if msg.seq != s.logs.streamSeq {
			return nil, true
		}
		if msg.err != nil {
			s.stopFollow()
			if errors.Is(msg.err, io.EOF) {
				m.setStatus("log stream ended")
			} else if !errors.Is(msg.err, context.Canceled) {
				m.setError(msg.err)
			}
			return nil, true
		}
		s.logs.lines = append(s.logs.lines, msg.line)
		if n := len(s.logs.lines); n > maxLogLines {
			s.logs.lines = s.logs.lines[n-maxLogLines:]
		}
		atBottom := s.vp.AtBottom()
		s.setContent(m)
		if atBottom {
			s.vp.GotoBottom()
		}
		return nextLine(s.logs.ctx, s, msg.seq, s.logs.stream), true
	}
	return nil, false
}

func (s *detailScreen) logText(m *Model) string {
	switch {
	case s.logs.err != nil:
		return "Error: " + s.logs.err.Error()
	case !s.logs.loaded:
		return "Loading logs…"
	case len(s.logs.lines) == 0 && !s.logs.following:
		return "No logs yet. Press f to follow new lines live."
	}
	var b strings.Builder
	for _, l := range s.logs.lines {
		b.WriteString(m.formatLogLine(l))
		b.WriteByte('\n')
	}
	if s.logs.following {
		b.WriteString(m.st.muted.Render("… following live (f to stop)"))
	}
	return b.String()
}

func (m *Model) formatLogLine(l sdk.LogEntry) string {
	ts := ""
	if t, err := time.Parse(time.RFC3339Nano, l.CreatedAt); err == nil {
		ts = m.st.muted.Render(t.Local().Format("15:04:05")) + " "
	}
	data := strings.TrimRight(l.Data, "\n")
	switch l.Level {
	case sdk.LogLevelHeader:
		data = m.st.title.Render("==> " + data)
	case sdk.LogLevelFooter:
		data = m.st.okText.Render("<== " + data)
	case sdk.LogLevelError:
		data = m.st.errText.Render(data)
	case sdk.LogLevelWarn:
		data = m.st.warnText.Render(data)
	}
	return ts + data
}
