# ikctl

`ikctl` is the command-line client and Go SDK for [InfraKitchen](https://github.com/electrolux-oss/infrakitchen);
`ik` is its interactive terminal UI.

- **CLI** - `ikctl VERB KIND [NAME|ID]` commands to list, inspect, create, update,
  approve, provision, destroy and delete InfraKitchen objects.
- **Machine-friendly** - every data command supports `-o json` / `-o yaml`,
  errors are structured, and exit codes are stable, so it works well in scripts
  and as a tool for LLM agents.
- **Terminal UI** - `ik` browses objects, follows logs and runs actions
  interactively (see [Terminal UI](#terminal-ui)).
- **Go SDK** - the CLI and the UI are a thin wrapper around the public
  [`sdk`](./sdk) package, which you can import in your own programs.
- **Agent skill** - ships with a [`SKILL.md`](./skills/ikctl/SKILL.md) that
  teaches LLM agents how to use it (`ikctl skill install`).

## Install

Prebuilt `ikctl` and `ik` binaries for Linux and macOS (amd64, arm64) are
attached to each [GitHub release](https://github.com/RustyRien/ikctl/releases).
Or build from source:

```bash
go install github.com/rustyrien/ikctl/cmd/ikctl@latest   # CLI
go install github.com/rustyrien/ikctl/cmd/ik@latest      # terminal UI
# or from a checkout: builds bin/ikctl and bin/ik
make build && ./bin/ikctl version --client
```

## Quick start

Create a personal access token in the InfraKitchen UI, then:

```bash
ikctl login --server https://infrakitchen.example.com    # prompts for the token (hidden)
# non-interactive:
printf '%s' "$IK_TOKEN" | ikctl login --server http://localhost:7777 --token-stdin

ikctl whoami
ikctl get resources
ikctl describe resource my-resource
```

The token is validated against the server and saved as a *context* in
`~/.config/ikctl/config.yaml` (`$XDG_CONFIG_HOME` is honored), created with
`0600` permissions. Run `ikctl logout` to remove it.

## Commands

| Command | Description |
|---------|-------------|
| `get KIND [NAME\|ID...]` | List objects (filters, sorting, paging) or get specific ones |
| `describe KIND NAME\|ID` | All details plus currently allowed actions |
| `logs KIND NAME\|ID` | Execution logs: latest run, `--tail`, `--runs`, `--run N`, `--all`; live with `-f` / `--stream` |
| `create -f FILE` | Create objects from YAML/JSON manifests |
| `apply -f FILE` | Create or update objects from manifests |
| `delete KIND NAME\|ID...` | Delete objects (asks for confirmation; `--yes` in scripts) |
| `action KIND NAME\|ID [ACTION]` | List allowed actions or run one (approve, execute, destroy, retry, ...) |
| `graphql [QUERY]` | Run a raw GraphQL query or mutation |
| `api-resources` | Kinds, short names and supported verbs |
| `explain KIND[.FIELD] [--input]` | Fields and input types from the live GraphQL schema (needs a token) |
| `login` / `logout` / `whoami` | Authentication |
| `config view\|get-contexts\|use-context\|current-context\|delete-context` | Manage contexts |
| `version` | Client and server versions |
| `skill print\|install` | The LLM agent skill |
| `completion bash\|zsh\|fish\|powershell` | Shell completion |

Kinds: `resource (rs)`, `template (tpl)`, `integration (int)`, `source-code (sc)`,
`source-code-version (scv)`, `workspace (ws)`, `storage`, `secret`,
`executor (exec)`, `project (proj)`, `service (svc)`, `blueprint (bp)`,
`workflow (wf)`, `tool`, `task`, `audit-log`, `worker`, `user`, `permission`.

### Examples

```bash
# Filtering, sorting and paging
ikctl get rs --name-like redis
ikctl get rs --field-selector status=ERROR --field-selector template__name__like=eks
ikctl get rs --filter '{"or":[{"status":"ERROR"},{"state":"DESTROY"}]}'
ikctl get templates -l aws,eks --sort-by createdAt:desc --limit 20   # --limit is at most 1000 (server page cap)
ikctl get rs --all -o json

# Output formats
ikctl get rs -o wide    # adds ID, DRIFT and LABELS
ikctl get rs -o yaml
ikctl get rs -o name
ikctl get rs -o custom-columns=NAME:name,TEMPLATE:template.name,STATUS:status
ikctl get rs --select "id name outputs" -o json

# Lifecycle
ikctl action resource my-resource                # allowed actions
ikctl action resource my-resource approve
ikctl action resource my-resource execute --yes

# Logs
ikctl logs rs my-resource                        # latest run
ikctl logs rs my-resource --tail 50 --timestamps
ikctl logs rs my-resource --runs                 # list runs; then --run N
ikctl logs rs my-resource -f                     # latest run, then live over WebSocket
ikctl logs rs my-resource --stream -o json       # live only, one JSON object per line

# Manifests
ikctl explain resource --input
ikctl create -f resource.yaml --dry-run
ikctl apply -f resource.yaml

# Anything else
ikctl graphql '{ serverInfo { version } }'
```

A manifest looks like this (top-level keys may be snake_case or camelCase):

```yaml
kind: resource
spec:
  name: my-redis
  description: Redis for team A
  template_id: 011740dc-004c-4fb8-8026-72b1d706943a
  integration_ids: []
  secret_ids: []
  parents: []
  children: []
  labels: [team-a]
  variables: []
```

See [`skills/ikctl/references/filters.md`](skills/ikctl/references/filters.md)
for the full filter syntax.

## Terminal UI

`ik` is a separate binary that opens an interactive browser for all kinds. It
uses the same login, contexts and `IKCTL_*` variables as `ikctl` (log in once
with `ikctl login`; `ik --context NAME` picks a context) and, like the CLI, does
everything through the Go SDK.

```bash
ik                         # pick a kind
ik rs --refresh 10s        # resources, auto-refresh every 10 seconds
ik templates --read-only   # no changes possible
ik rs --dry-run            # show the GraphQL request instead of sending changes
EDITOR="code --wait" ik    # editor for edit/create (default $VISUAL, $EDITOR, vi)
```

| Key | Action |
|-----|--------|
| `enter` / `esc` | Open the selected object / go back |
| `:` | Switch kind (`:rs`, `:templates`, ...) |
| `/` | Filter by name (server-side) |
| `n` / `p` | Next / previous page (`--limit` objects per page) |
| `s` / `S` | Sort by the next column / reverse the order |
| `w` | Show wide columns |
| `r` | Refresh |
| `tab` | Switch detail tabs: YAML, Actions, Tree (resources), Logs |
| `f` | In the Logs tab: follow new lines live (WebSocket); any other key but scrolling stops it |
| `a` | Run an allowed action (approve, execute, destroy, ...) |
| `e` | Edit in your editor; only the changed top-level fields are sent |
| `c` / `C` | Create a new object / clone the selected one in your editor |
| `ctrl+d` | Delete |
| `?` / `q` | Full help / quit |

Every change asks for confirmation. `execute`, any destroy action and delete
also require typing the object name. If the server rejects an edit, the editor
can be reopened on the same file. Temporary manifests are written with mode
`0600` and removed afterwards. Built with
[Bubble Tea](https://github.com/charmbracelet/bubbletea),
[Bubbles](https://github.com/charmbracelet/bubbles) and
[Lip Gloss](https://github.com/charmbracelet/lipgloss) (MIT).

### Live logs and the server

Live logs use the GraphQL subscription `logStream` over a WebSocket on
`/api/graphql` (`graphql-transport-ws`; the token goes in `connection_init`).
Current InfraKitchen versions keep the database transaction of a subscription
that authenticated with a personal access token open until the WebSocket
closes, so other requests made with the same token wait meanwhile. ikctl
therefore reads stored logs before subscribing, and the TUI stops following
before it sends any other request.

## Output and exit codes

`-o json|yaml` lists are printed as
`{"kind": "ResourceList", "items": [...], "total": N, "offset": 0, "limit": 100}`;
single objects are printed as-is. Data goes to stdout and messages to stderr.
With `-o json|yaml`, errors are printed to stderr as
`{"error": {"code": "NOT_FOUND", "message": "...", "exitCode": 4}}`.

| Exit code | Meaning |
|-----------|---------|
| 0 | success |
| 1 | error (network, server, ...) |
| 2 | usage error (bad flags or kind, missing `--yes`) |
| 3 | authentication or authorization error |
| 4 | not found |
| 5 | conflict: wrong state, validation, ambiguous name, action not allowed |

## Configuration

Settings are resolved in this order: flags, environment variables, then the config file.

| Flag | Environment | Description |
|------|-------------|-------------|
| `--server` | `IKCTL_SERVER` | Server URL |
| `--token` | `IKCTL_TOKEN` | API token (prefer `login`/env over the flag) |
| `--context` | `IKCTL_CONTEXT` | Context name in the config file |
| `--config` | `IKCTL_CONFIG` | Config file path |
| `--timeout` | | Request timeout (default 30s) |
| `-v` | | Log requests to stderr (tokens are never logged) |

```yaml
# ~/.config/ikctl/config.yaml
current-context: prod
contexts:
- name: prod
  server: https://infrakitchen.example.com
  token: ik_...
  user: alice@example.com
```

## Go SDK

```go
import (
    "github.com/rustyrien/ikctl/sdk"
    "github.com/rustyrien/ikctl/sdk/config"
)

// Explicit configuration ...
c, err := sdk.New(sdk.WithServer("http://localhost:7777"), sdk.WithToken(token))
// ... or reuse 'ikctl login' credentials and IKCTL_* variables.
c, err = sdk.NewFromConfig(config.Overrides{})

me, err := c.Auth.Me(ctx)

list, err := c.Resources.List(ctx, sdk.ListOptions{
    Filter: sdk.Like("name", "redis").And(sdk.Eq("status", "DONE")),
    Sort:   &sdk.Sort{Field: "createdAt", Desc: true},
    Limit:  20,
})
for obj, err := range c.Templates.ListAll(ctx, sdk.ListOptions{}) { ... }

res, err := c.Resources.Resolve(ctx, "my-resource")       // by name or id
actions, err := c.Resources.Actions(ctx, res.ID())
_, err = c.Resources.Action(ctx, res.ID(), "approve")      // validated against allowed actions

ec, err := c.Entities("scv")                                // any kind by name/alias
obj, err := ec.Create(ctx, map[string]any{"name": "x", ...})

full, err := c.Resources.Get(ctx, res.ID())
orig, err := c.Resources.EditTemplate(ctx, full)            // update input from an object
edited := maps.Clone(orig)
edited["description"] = "new"
_, err = c.Resources.Update(ctx, res.ID(), sdk.ChangedFields(orig, edited))
ms, err := sdk.ParseManifests(data)                         // the create/apply file format

lines, err := c.Resources.Logs(ctx, res.ID(), sdk.LogOptions{Tail: 50}) // latest run
runs, err := c.Resources.LogRuns(ctx, res.ID(), 0)
stream, err := c.Resources.LogStream(ctx, res.ID())        // live, over a WebSocket
defer stream.Close()
for {
    line, err := stream.Next(ctx)                           // io.EOF when the server ends it
    ...
}
sub, err := c.Subscribe(ctx, sdk.Request{Query: "subscription { ... }"}) // any subscription

var out map[string]any
err = c.GraphQL(ctx, `{ serverInfo { version } }`, nil, &out)

if sdk.IsNotFound(err) || sdk.IsUnauthorized(err) || sdk.IsConflict(err) { ... }
```

Every operation also has a `...Request` builder (e.g. `CreateRequest`) that
returns the GraphQL request without sending it. See
[`examples/list-resources`](examples/list-resources/main.go).

## LLM agents

`ikctl` is designed to be driven by agents: discoverable (`api-resources`,
`explain`), structured output and errors, `--dry-run` previews, and
confirmation required for destructive operations (`--yes`).

```bash
ikctl skill install                       # ~/.claude/skills/ikctl
ikctl skill install --dir .claude/skills  # project-local
ikctl skill print                         # print SKILL.md
```

## Development

```bash
make test    # unit tests with -race
make lint    # go vet + golangci-lint
make build   # bin/ikctl and bin/ik with version information
```

CI (`.github/workflows/ci.yml`) runs lint, tests on Linux and macOS, and
builds both binaries for linux/darwin × amd64/arm64 on every push to `main`
and every pull request; the builds are kept as workflow artifacts. Pushing a
`v*` tag (`git tag v0.1.0 && git push origin v0.1.0`) runs
`.github/workflows/release.yml`, which publishes a GitHub release with
GoReleaser (`.goreleaser.yaml`).

Project layout:

```
cmd/ikctl/         CLI entry point
cmd/ik/            terminal UI entry point
internal/cli/      cobra commands (thin wrappers around the SDK)
internal/ik/       the ik command (flags, client setup)
internal/tui/      terminal UI (Bubble Tea)
internal/printers/ table/json/yaml/name output
sdk/               public Go SDK: client, auth, entities, filters, errors, schema
sdk/registry/      entity kinds and their GraphQL operations
sdk/config/        config file and context resolution
skills/ikctl/      LLM agent skill (embedded in the binary)
examples/          SDK examples
```

Adding a new kind means adding one entry to `sdk/registry/registry.go`.

## License

Apache License 2.0 - see [LICENSE](LICENSE).
