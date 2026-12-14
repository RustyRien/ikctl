package sdk

import (
	"context"
	"fmt"
	"slices"
)

// Log levels written by the server. A run starts with a "header" line
// ("User: ... Action: execute") and ends with a "footer" line.
const (
	LogLevelHeader = "header"
	LogLevelFooter = "footer"
	LogLevelInfo   = "info"
	LogLevelWarn   = "warn"
	LogLevelError  = "error"
)

// logPageSize is the page size used to read a whole run.
const logPageSize = MaxLimit

const logFields = "id entityId entity level data createdAt executionStart revision auditLogId traceId"

// LogEntry is one log line of an object.
type LogEntry struct {
	ID             string `json:"id,omitempty"`
	EntityID       string `json:"entityId"`
	Entity         string `json:"entity"`
	Level          string `json:"level"`
	Data           string `json:"data"`
	CreatedAt      string `json:"createdAt,omitempty"`
	ExecutionStart int64  `json:"executionStart"`
	Revision       int    `json:"revision"`
	AuditLogID     string `json:"auditLogId,omitempty"`
	TraceID        string `json:"traceId,omitempty"`
}

// LogRun is one execution of an object (e.g. an execute or destroy action),
// identified by its ExecutionStart.
type LogRun struct {
	ExecutionStart int64  `json:"executionStart"`
	StartedAt      string `json:"startedAt"`
	// Header is the first line of the run, e.g. "User: alice Action: execute".
	Header     string `json:"header"`
	Revision   int    `json:"revision"`
	AuditLogID string `json:"auditLogId,omitempty"`
}

// LogOptions selects the lines returned by Logs.
type LogOptions struct {
	// Run is the ExecutionStart of the run to read; 0 means the latest run.
	Run int64
	// AllRuns returns lines of every run instead of a single one.
	AllRuns bool
	// Tail returns only the last Tail lines; 0 returns all lines.
	Tail int
	// Level keeps only lines of this level ("" for all).
	Level string
}

func (e *EntityClient) logFilter(id string) Filter { return Filter{"entity_id": id} }

func (e *EntityClient) queryLogs(ctx context.Context, filter Filter, desc bool, offset, limit int) ([]LogEntry, error) {
	dir := "ASC"
	if desc {
		dir = "DESC"
	}
	q := "query Logs($filter: JSON, $sort: [String!], $range: [Int!]) {\n  logs(filter: $filter, sort: $sort, range: $range) { " + logFields + " }\n}"
	var data struct {
		Logs []LogEntry `json:"logs"`
	}
	vars := map[string]any{"filter": filter, "sort": []string{"created_at", dir}, "range": []int{offset, offset + limit}}
	if err := e.c.Do(ctx, Request{Query: q, Variables: vars}, &data); err != nil {
		return nil, err
	}
	return data.Logs, nil
}

// LatestRun returns the ExecutionStart of the newest run of an object, or 0
// if it has no logs.
func (e *EntityClient) LatestRun(ctx context.Context, id string) (int64, error) {
	lines, err := e.queryLogs(ctx, e.logFilter(id), true, 0, 1)
	if err != nil || len(lines) == 0 {
		return 0, err
	}
	return lines[0].ExecutionStart, nil
}

// LogRuns returns the runs of an object, newest first (at most limit; 0 means
// DefaultLimit, values above MaxLimit are lowered to it).
func (e *EntityClient) LogRuns(ctx context.Context, id string, limit int) ([]LogRun, error) {
	lines, err := e.queryLogs(ctx, e.logFilter(id).And(Eq("level", LogLevelHeader)), true, 0, pageLimit(limit))
	if err != nil {
		return nil, err
	}
	runs := make([]LogRun, 0, len(lines))
	for _, l := range lines {
		runs = append(runs, LogRun{ExecutionStart: l.ExecutionStart, StartedAt: l.CreatedAt, Header: l.Data,
			Revision: l.Revision, AuditLogID: l.AuditLogID})
	}
	return runs, nil
}

// Logs returns stored log lines of an object in chronological order. By
// default these are all lines of the latest run; see LogOptions.
func (e *EntityClient) Logs(ctx context.Context, id string, opts LogOptions) ([]LogEntry, error) {
	if opts.Tail < 0 {
		return nil, fmt.Errorf("tail must not be negative")
	}
	filter := e.logFilter(id)
	if !opts.AllRuns {
		run := opts.Run
		if run == 0 {
			var err error
			if run, err = e.LatestRun(ctx, id); err != nil || run == 0 {
				return []LogEntry{}, err
			}
		}
		filter = filter.And(Eq("execution_start", run))
	}
	if opts.Level != "" {
		filter = filter.And(Eq("level", opts.Level))
	}

	if opts.Tail > 0 {
		// Newest first, page by page: the server returns at most MaxLimit lines per request.
		lines := []LogEntry{}
		seen := map[string]bool{}
		for offset := 0; offset < opts.Tail; offset += logPageSize {
			size := min(logPageSize, opts.Tail-offset)
			page, err := e.queryLogs(ctx, filter, true, offset, size)
			if err != nil {
				return nil, err
			}
			for _, l := range page {
				// Lines written meanwhile shift the pages; skip the repeats.
				if l.ID == "" || !seen[l.ID] {
					seen[l.ID] = true
					lines = append(lines, l)
				}
			}
			if len(page) < size {
				break
			}
		}
		slices.Reverse(lines)
		return lines, nil
	}
	out := []LogEntry{}
	for offset := 0; ; offset += logPageSize {
		lines, err := e.queryLogs(ctx, filter, false, offset, logPageSize)
		if err != nil {
			return nil, err
		}
		out = append(out, lines...)
		if len(lines) < logPageSize {
			return out, nil
		}
	}
}

// LogStream is a live stream of new log lines of one object.
type LogStream struct{ sub *Subscription }

const logStreamQuery = `subscription LogStream($entityName: String!, $entityId: String!) {
  logStream(entityName: $entityName, entityId: $entityId) {
    entityId entity level data revision executionStart auditLogId createdAt traceId
  }
}`

// LogStream subscribes to new log lines of an object over a WebSocket. Lines
// written before the call are not included; read them with Logs. Close the
// stream when done.
func (e *EntityClient) LogStream(ctx context.Context, id string) (*LogStream, error) {
	if !e.kind.Logs {
		return nil, &UnsupportedError{Kind: e.kind.Name, Verb: "logs"}
	}
	vars := map[string]any{"entityName": e.kind.LogEntityName(), "entityId": id}
	sub, err := e.c.Subscribe(ctx, Request{Query: logStreamQuery, Variables: vars})
	if err != nil {
		return nil, err
	}
	return &LogStream{sub: sub}, nil
}

// Next blocks until the next log line arrives. It returns io.EOF when the
// server ends the stream; canceling ctx closes the stream.
func (s *LogStream) Next(ctx context.Context) (LogEntry, error) {
	var data struct {
		LogStream LogEntry `json:"logStream"`
	}
	if err := s.sub.Next(ctx, &data); err != nil {
		return LogEntry{}, err
	}
	return data.LogStream, nil
}

// Close ends the stream.
func (s *LogStream) Close() error { return s.sub.Close() }
