# AGENTS.md

Guidance for LLM coding agents working on this repository. For *using* the
CLI against an InfraKitchen server, read [`skills/ikctl/SKILL.md`](skills/ikctl/SKILL.md)
instead (also available as `ikctl skill print`).

## Project overview

`ikctl` is a Go command-line client, `ik` an interactive terminal UI, and both
share a public Go SDK for
[InfraKitchen](https://github.com/electrolux-oss/infrakitchen). It talks to the
InfraKitchen GraphQL API (`/api/graphql`) with personal access tokens
(`ik_<id>_<secret>`).

- Module: `github.com/rustyrien/ikctl`, Go 1.26.
- Command shape: `ikctl VERB KIND [NAME|ID] [flags]`; `ik [KIND] [flags]`.
- The CLI is a thin wrapper: all API logic lives in the `sdk` package, and
  `internal/cli` only parses flags, calls the SDK and prints results.

## Repository layout

| Path | Purpose |
|------|---------|
| `cmd/ikctl/main.go` | CLI entry point; calls `cli.Execute` and exits with its code |
| `cmd/ik/main.go` | Terminal UI entry point; calls `ik.Execute` |
| `internal/ik/` | The `ik` command: flags (same connection flags and config as ikctl), terminal check, client setup, then `tui.Run` |
| `internal/cli/` | Cobra commands, one file per command group (`get.go`, `describe.go`, `apply.go`, `action.go`, `delete.go`, `auth.go`, `config.go`, `discovery.go`, `graphql.go`, `logs.go`, `skill.go`, `version.go`); shared code in `root.go` (Factory, global flags), `helpers.go`, `errors.go` (exit codes, structured errors) |
| `internal/tui/` | Interactive UI (the `ik` binary) on Bubble Tea v2 + Bubbles + Lip Gloss: `tui.go` (root model, screen stack, header/footer), `kinds.go`, `list.go`, `detail.go` (YAML/Actions/Tree/Logs tabs, text screen), `logs.go` (Logs tab, live follow), `commands.go` (actions, delete, dry-run), `editor.go` (edit/create in `$EDITOR`), `confirm.go` (prompt, confirm, picker overlays), `keys.go`, `styles.go` |
| `internal/printers/` | table / wide / json / yaml / name / custom-columns output, AGE column formatting |
| `internal/version/` | Version info set via `-ldflags` |
| `sdk/` | Public SDK: `client.go` (`New`, options, HTTP), `graphql.go` (`Do`, `GraphQL`), `entity.go` (`EntityClient`: List/ListAll/Get/GetByName/Resolve/Count/Actions/Action/Create/Update/Delete and `*Request` builders), `auth.go` (token parsing/redaction, `Auth.Me`, `Server.Info`), `edit.go` (`EditTemplate`, `CreateTemplate`, `ChangedFields`), `manifest.go` (`Manifest`, `ParseManifests`), `logs.go` (`Logs`, `LogRuns`, `LatestRun`, `LogStream`), `subscribe.go` (GraphQL subscriptions over WebSocket, `graphql-transport-ws`, via `github.com/coder/websocket`), `filter.go`, `errors.go`, `schema.go` (introspection), `fromconfig.go` |
| `sdk/registry/` | The entity kinds (`registry.go`) and their GraphQL operation names, fields and table columns |
| `sdk/config/` | `~/.config/ikctl/config.yaml` contexts; precedence flags > `IKCTL_*` env > file |
| `skills/ikctl/` | `SKILL.md` + `references/` for LLM agents; embedded into the binary by `skills/embed.go` |
| `examples/` | SDK usage examples (must compile) |
| `.github/workflows/` | `ci.yml`: `make lint`, `make test` on Linux and macOS, `make build` for linux/darwin × amd64/arm64 (uploaded as artifacts); `release.yml`: GoReleaser on `v*` tags using `.goreleaser.yaml` |

## Build, test, lint

```bash
make build   # -> bin/ikctl and bin/ik (CGO disabled, version ldflags)
make test    # go test -race -count=1 ./...
make lint    # go vet + golangci-lint v2.5.0 (config: .golangci.yml)
make fmt     # gofmt -s
```

Before finishing a change, run `make lint test build` and make sure both
report no issues. Imports are grouped by `goimports` with
`github.com/rustyrien/ikctl` as the local prefix.

## Conventions

- **SDK first.** New API behavior goes into `sdk/` with a doc comment on every
  exported identifier; the CLI command only wires flags to it. Keep `sdk/`
  free of cobra, printing and `os.Exit`.
- **Registry-driven kinds.** Every kind follows the same GraphQL naming
  (`x`, `xs`, `xsCount`, `xActions`, `createX`, `updateX`, `xAction`,
  `deleteX`). Adding a kind = one entry in `sdk/registry/registry.go`
  (name, plural, aliases, GraphQL names, fields, columns, verbs, and
  `Logs: true` if the server writes execution logs for it). Update the
  kind list in `README.md` and `skills/ikctl/SKILL.md` too.
- **Output.** Data goes to stdout, messages and warnings to stderr. Every data
  command supports `-o json|yaml`; lists use the envelope
  `{"kind": "<Title>List", "items": [...], "total", "offset", "limit"}`.
  Use `addOutputFlag` / `parseOutput` from `helpers.go`.
- **Errors and exit codes** (`internal/cli/errors.go`): 0 ok, 1 error,
  2 usage (`usageErrorf`, `usageArgs`), 3 auth, 4 not found, 5 conflict.
  SDK errors are classified with `sdk.IsNotFound` / `IsUnauthorized` /
  `IsConflict`; with `-o json|yaml` errors are printed as
  `{"error": {"code", "message", "exitCode"}}`. Keep these stable - scripts
  and agents depend on them.
- **Safety.** Destructive or state-changing commands (`delete`, `action`)
  require confirmation via `confirm(...)` and accept `--yes`; mutating
  commands support `--dry-run`, which prints the GraphQL request without
  sending it.
- **TUI.** `internal/tui` calls only `sdk/` (plus `internal/printers` for cell
  formatting) and never imports `internal/cli`; `ikctl` does not import the TUI
  (keep UI dependencies out of the CLI binary). SDK calls run in `tea.Cmd`s via
  `Model.do`; results are messages addressed to a screen with a sequence number
  so stale responses are dropped. Every mutation goes through a `confirm`
  overlay (typed object name for execute/destroy/delete), honors `--dry-run` via
  the SDK `*Request` builders and is unavailable with `--read-only`. TUI tests
  drive `Update`/`View` directly against an `httptest` server
  (`internal/tui/tui_test.go`); never start a real editor in tests.
- **Subscriptions.** While a WebSocket subscription authenticated with a
  personal access token is open, current servers hold a row lock on that
  token, so other requests with the same token wait. Make other requests
  before subscribing and close streams before any further request (the CLI
  reads history first; the TUI's `stopFollow` runs before every other request
  of the detail screen and screens implement `closer`). Tests use fake
  `graphql-transport-ws` servers built with `websocket.Accept`.
- **Secrets.** Never log or print tokens; use `sdk.RedactToken`. The config
  file is written atomically with `0600` permissions.
- **Naming.** Do not reference other CLI tools by name in code, docs or
  comments; describe behavior on its own terms.
- **Tests.** Table-driven tests next to the code. SDK tests use `httptest`
  servers (`sdk/sdk_test.go`); CLI tests use the `fakeAPI` server in
  `internal/cli/cli_test.go` and assert on output and exit codes. Tests must
  not need a real InfraKitchen server or network access.

## Working against a live server

A local InfraKitchen may run at `http://localhost:7777`. Read-only commands
(`get`, `describe`, `explain`, `api-resources`, `whoami`, `action KIND NAME`
without an action, `ik --read-only`) are safe for manual checks. To check the
TUI by hand, run it in a detached `tmux` session and read the screen with
`tmux capture-pane -p`. **Do not run mutating commands
(`create`, `apply`, `delete`, `action ... <action>`, `graphql` mutations)
against a live server unless the user explicitly asks** - `execute` and
`destroy` actions provision or tear down real infrastructure. Prefer
`--dry-run` to verify request shapes.

Never commit tokens, `~/.config/ikctl/config.yaml` contents or `bin/`.

## Keeping docs in sync

When you change commands, flags, kinds, output formats or exit codes, update:

1. `README.md` (user docs),
2. `skills/ikctl/SKILL.md` and `skills/ikctl/references/` (agent docs, embedded
   in the binary - rebuild after editing),
3. this file, if conventions or layout change.
