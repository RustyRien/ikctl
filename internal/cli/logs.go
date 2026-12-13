package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/rustyrien/ikctl/internal/printers"
	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/registry"
)

type logsOptions struct {
	output     string
	tail       int
	run        int64
	all        bool
	runs       bool
	follow     bool
	stream     bool
	level      string
	timestamps bool
}

func newLogsCmd(f *Factory) *cobra.Command {
	o := &logsOptions{}
	cmd := &cobra.Command{
		Use:   "logs KIND NAME|ID",
		Short: "Print the execution logs of an object, or stream them live",
		Long: `Print the execution logs of an object (resources, source codes, source code
versions, storages, tools, workflows, workspaces, executors).

By default the stored lines of the latest run (execute, destroy, ...) are printed.
Each run starts with a header line ("User: ... Action: ...") and ends with a footer.

  --runs              list the runs of the object
  --run N             print run N (the RUN column of --runs)
  --all               print the lines of every run
  --tail N            print only the last N lines
  -f, --follow        print the latest run, then stream new lines live
  --stream            only stream new lines live (WebSocket), no history

Live streaming uses the GraphQL subscription logStream over a WebSocket on
/api/graphql and runs until interrupted (Ctrl+C) or the server ends it.

With -o json the stored lines are printed as {"kind": "LogList", "items": [...]};
when following or streaming, every line is printed as one JSON object per line.`,
		Example: `  ikctl logs resource my-vpc
  ikctl logs rs my-vpc --tail 50
  ikctl logs rs my-vpc --runs
  ikctl logs rs my-vpc --run 1792104103
  ikctl logs rs my-vpc -f
  ikctl logs rs my-vpc --stream -o json
  ikctl logs scv 3f1c0b9e-1d2a-4c55-9a51-0c7d7d0e2f11 --level error`,
		Args:              usageArgs(cobra.ExactArgs(2)),
		ValidArgsFunction: completeLogKinds,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLogs(cmd.Context(), f, o, args)
		},
	}
	fl := cmd.Flags()
	addOutputFlag(cmd, &o.output, "", printers.FormatJSON, printers.FormatYAML)
	fl.IntVar(&o.tail, "tail", 0, "print only the last N lines (0 for all)")
	fl.Int64Var(&o.run, "run", 0, "run to print (see --runs; default the latest)")
	fl.BoolVar(&o.all, "all", false, "print the lines of all runs")
	fl.BoolVar(&o.runs, "runs", false, "list the runs of the object")
	fl.BoolVarP(&o.follow, "follow", "f", false, "after the stored lines, stream new lines live")
	fl.BoolVar(&o.stream, "stream", false, "only stream new lines live, without history")
	fl.StringVar(&o.level, "level", "", "only lines of this level (header, info, warn, error, footer)")
	fl.BoolVar(&o.timestamps, "timestamps", false, "prefix lines with their timestamp")
	return cmd
}

func completeLogKinds(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, k := range registry.All() {
		if k.Logs {
			out = append(out, k.Name)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func (o *logsOptions) validate() error {
	switch {
	case o.tail < 0:
		return usageErrorf("--tail must not be negative")
	case o.follow && o.stream:
		return usageErrorf("--follow and --stream cannot be combined")
	case o.runs && (o.follow || o.stream || o.all || o.run != 0 || o.tail != 0 || o.level != ""):
		return usageErrorf("--runs cannot be combined with other selection flags")
	case o.all && o.run != 0:
		return usageErrorf("--all and --run cannot be combined")
	case o.stream && (o.all || o.run != 0 || o.tail != 0):
		return usageErrorf("--stream prints no history; --all, --run and --tail do not apply")
	case (o.follow || o.stream) && o.output == printers.FormatYAML:
		return usageErrorf("-o yaml cannot be used with --follow or --stream; use -o json")
	}
	return nil
}

func runLogs(ctx context.Context, f *Factory, o *logsOptions, args []string) error {
	kind, err := lookupKind(args[0], registry.VerbGet)
	if err != nil {
		return err
	}
	if !kind.Logs {
		return usageErrorf("%s objects have no logs", kind.Name)
	}
	if o.output != "" {
		if _, err := parseOutput(o.output, printers.FormatJSON, printers.FormatYAML); err != nil {
			return err
		}
	}
	if err := o.validate(); err != nil {
		return err
	}
	c, err := f.Client()
	if err != nil {
		return err
	}
	ec, err := c.Entities(kind.Name)
	if err != nil {
		return err
	}
	obj, err := ec.Resolve(ctx, args[1], refFields(kind))
	if err != nil {
		return err
	}
	id := obj.ID()

	if o.runs {
		return printRuns(ctx, f, o, ec, id)
	}

	// Read the history before subscribing: while a subscription is open, some
	// server versions delay other requests made with the same token.
	seen := map[string]bool{}
	if !o.stream {
		lines, err := ec.Logs(ctx, id, sdk.LogOptions{Run: o.run, AllRuns: o.all, Tail: o.tail, Level: o.level})
		if err != nil {
			return err
		}
		if !o.follow && o.output != "" {
			return printers.PrintStructured(f.IO.Out, o.output, map[string]any{"kind": "LogList", "items": lines})
		}
		if len(lines) == 0 && !o.follow {
			warnf(f.IO.ErrOut, "no logs found for %s", objectRef(kind, obj))
		}
		for _, l := range lines {
			seen[lineKey(l)] = true
			if err := printLogLine(f.IO.Out, o, l); err != nil {
				return err
			}
		}
	}
	if !o.follow && !o.stream {
		return nil
	}

	stream, err := ec.LogStream(ctx, id)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	if o.output == "" {
		warnf(f.IO.ErrOut, "streaming logs of %s (Ctrl+C to stop)", objectRef(kind, obj))
	}
	for {
		l, err := stream.Next(ctx)
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil && ctx.Err() != nil:
			return nil // interrupted
		case err != nil:
			return err
		}
		if seen[lineKey(l)] || (o.level != "" && l.Level != o.level) {
			continue
		}
		if err := printLogLine(f.IO.Out, o, l); err != nil {
			return err
		}
	}
}

// lineKey identifies a line in both stored logs and the live stream (stream
// messages carry no id).
func lineKey(l sdk.LogEntry) string { return l.CreatedAt + "\x00" + l.Level + "\x00" + l.Data }

func printLogLine(w io.Writer, o *logsOptions, l sdk.LogEntry) error {
	if o.output == printers.FormatJSON {
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", data)
		return err
	}
	prefix := ""
	if o.timestamps && l.CreatedAt != "" {
		prefix = l.CreatedAt + " "
	}
	switch l.Level {
	case sdk.LogLevelHeader:
		prefix += "==> "
	case sdk.LogLevelFooter:
		prefix += "<== "
	case sdk.LogLevelError:
		prefix += "ERROR "
	case sdk.LogLevelWarn:
		prefix += "WARN "
	}
	_, err := fmt.Fprintf(w, "%s%s\n", prefix, l.Data)
	return err
}

func printRuns(ctx context.Context, f *Factory, o *logsOptions, ec *sdk.EntityClient, id string) error {
	runs, err := ec.LogRuns(ctx, id, 0)
	if err != nil {
		return err
	}
	if o.output != "" {
		return printers.PrintStructured(f.IO.Out, o.output, map[string]any{"kind": "LogRunList", "items": runs})
	}
	if len(runs) == 0 {
		warnf(f.IO.ErrOut, "no runs found")
		return nil
	}
	items := make([]sdk.Object, len(runs))
	for i, r := range runs {
		items[i] = sdk.Object{"run": strconv.FormatInt(r.ExecutionStart, 10), "startedAt": r.StartedAt,
			"header": r.Header, "revision": strconv.Itoa(r.Revision)}
	}
	cols := []registry.Column{
		{Header: "RUN", Path: "run"},
		{Header: "STARTED", Path: "startedAt", Type: registry.ColumnAge},
		{Header: "REVISION", Path: "revision"},
		{Header: "HEADER", Path: "header"},
	}
	return printers.PrintTable(f.IO.Out, cols, items, printers.TableOptions{})
}
