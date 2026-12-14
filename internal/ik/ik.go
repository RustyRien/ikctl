// Package ik implements the ik command: the interactive terminal UI for
// InfraKitchen. It shares the configuration and credentials of ikctl.
package ik

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/rustyrien/ikctl/internal/tui"
	"github.com/rustyrien/ikctl/internal/version"
	"github.com/rustyrien/ikctl/sdk"
	"github.com/rustyrien/ikctl/sdk/config"
	"github.com/rustyrien/ikctl/sdk/registry"
)

// Exit codes (the same as ikctl).
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
	ExitAuth  = 3
)

// IOStreams are the terminal streams of ik.
type IOStreams struct {
	In     io.Reader
	Out    io.Writer
	ErrOut io.Writer
}

type options struct {
	overrides config.Overrides
	timeout   time.Duration
	readOnly  bool
	dryRun    bool
	refresh   time.Duration
	limit     int
	editor    string
}

type usageError struct{ error }

func usageErrorf(format string, args ...any) error { return usageError{fmt.Errorf(format, args...)} }

// NewCmd builds the ik command.
func NewCmd(streams IOStreams) *cobra.Command {
	o := &options{}
	cmd := &cobra.Command{
		Use:   "ik [KIND]",
		Short: "ik is the interactive terminal UI for InfraKitchen",
		Long: `ik is the interactive terminal UI for InfraKitchen: browse objects, read and
follow logs, run actions, and edit, create or delete objects.

It uses the same login and contexts as ikctl (` + "`ikctl login`" + `,
~/.config/ikctl/config.yaml, IKCTL_* variables). Start with a kind
(e.g. "ik resources") or pick one from the list. Press ? for all keys:

  enter     open the selected object      esc   back
  :         switch kind (e.g. :rs)        /     filter by name
  n / p     next / previous page          s/S   sort column / order
  r         refresh                       w     show wide columns
  tab       switch tabs (YAML, Actions, Tree, Logs)
  f         in the Logs tab: follow new log lines live
  a         run an action (approve, execute, destroy, ...)
  e         edit in $EDITOR               c/C   create / clone in $EDITOR
  ctrl+d    delete                        q     quit

Every change asks for confirmation; destroy, execute and delete require typing
the object name. --read-only disables all changes and --dry-run shows the
GraphQL request instead of sending it.

For scripts and LLM agents use ikctl, which prints JSON.`,
		Example: `  ik
  ik rs --refresh 10s
  ik templates --read-only
  ik --context prod resources
  EDITOR="code --wait" ik resources`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
				return usageError{err}
			}
			return nil
		},
		ValidArgsFunction: completeKinds,
		Version:           version.Get().Version,
		SilenceUsage:      true,
		SilenceErrors:     true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(cmd.Context(), streams, o, args)
		},
	}
	cmd.SetIn(streams.In)
	cmd.SetOut(streams.Out)
	cmd.SetErr(streams.ErrOut)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	cmd.SetVersionTemplate("ik {{.Version}}\n")

	fl := cmd.Flags()
	fl.StringVar(&o.overrides.ConfigPath, "config", "", "path to the config file (env IKCTL_CONFIG, default ~/.config/ikctl/config.yaml)")
	fl.StringVar(&o.overrides.Context, "context", "", "name of the config context to use (env IKCTL_CONTEXT)")
	fl.StringVarP(&o.overrides.Server, "server", "s", "", "InfraKitchen server URL (env IKCTL_SERVER)")
	fl.StringVar(&o.overrides.Token, "token", "", "API token; prefer 'ikctl login' or IKCTL_TOKEN to keep it out of shell history")
	fl.BoolVar(&o.overrides.InsecureSkipTLSVerify, "insecure-skip-tls-verify", false, "skip TLS certificate verification (insecure)")
	fl.DurationVar(&o.timeout, "timeout", 30*time.Second, "request timeout")
	fl.BoolVar(&o.readOnly, "read-only", false, "disable all changes (actions, edit, create, delete)")
	fl.BoolVar(&o.dryRun, "dry-run", false, "show the GraphQL request of a change instead of sending it")
	fl.DurationVar(&o.refresh, "refresh", 0, "auto-refresh lists at this interval (e.g. 10s; 0 disables)")
	fl.IntVar(&o.limit, "limit", 50, "objects per page (at most 1000)")
	fl.StringVar(&o.editor, "editor", "", "editor command for edit/create (default $VISUAL, $EDITOR or vi)")
	return cmd
}

func completeKinds(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, k := range registry.All() {
		if k.Supports(registry.VerbList) {
			out = append(out, k.Plural)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func run(ctx context.Context, streams IOStreams, o *options, args []string) error {
	if !isTerminal(streams.In) || !isTerminal(streams.Out) {
		return usageErrorf("ik needs an interactive terminal; use ikctl in scripts")
	}
	kind := ""
	if len(args) == 1 {
		k, ok := registry.Lookup(args[0])
		if !ok || !k.Supports(registry.VerbList) {
			return usageErrorf("unknown kind %q (see 'ikctl api-resources')", args[0])
		}
		kind = k.Name
	}
	if o.limit < 0 {
		return usageErrorf("--limit must not be negative")
	}
	if o.overrides.ConfigPath == "" {
		if path, err := config.DefaultPath(); err == nil {
			o.overrides.ConfigPath = path
		}
	}
	if err := config.CheckPermissions(o.overrides.ConfigPath); err != nil {
		_, _ = fmt.Fprintf(streams.ErrOut, "Warning: %v\n", err)
	}
	resolved, err := config.Resolve(o.overrides)
	if err != nil {
		return err
	}
	c, err := sdk.NewFromConfig(o.overrides, sdk.WithTimeout(o.timeout), sdk.WithUserAgent(version.UserAgentFor("ik")))
	if err != nil {
		return err
	}
	u, err := c.Auth.Me(ctx)
	if err != nil {
		return err
	}
	return tui.Run(ctx, tui.Options{
		Client:   c,
		Context:  resolved.ContextName,
		User:     userLabel(u),
		Kind:     kind,
		ReadOnly: o.readOnly,
		DryRun:   o.dryRun,
		Refresh:  o.refresh,
		Limit:    o.limit,
		Timeout:  o.timeout,
		Editor:   o.editor,
		NoColor:  os.Getenv("NO_COLOR") != "",
		In:       streams.In,
		Out:      streams.Out,
	})
}

func userLabel(u *sdk.User) string {
	for _, s := range []string{u.Identifier, u.Email, u.DisplayName, u.ID} {
		if s != "" {
			return s
		}
	}
	return ""
}

func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) //nolint:gosec // fd fits in int
}

// Execute runs ik with args and returns the process exit code.
func Execute(ctx context.Context, streams IOStreams, args []string) int {
	cmd := NewCmd(streams)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	_, _ = fmt.Fprintf(streams.ErrOut, "Error: %v\n", err)
	var ue usageError
	switch {
	case errors.As(err, &ue):
		_, _ = fmt.Fprintln(streams.ErrOut, "Run 'ik --help' for usage.")
		return ExitUsage
	case sdk.IsUnauthorized(err):
		return ExitAuth
	}
	return ExitError
}
