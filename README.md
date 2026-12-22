# dev-flow

Define fixed workflows per project that mix AI CLI tools (e.g. `claude -p`) with ordinary
commands. Step results are stored and can feed later steps. Use them from a TUI, the CLI,
or let an AI tool drive them over MCP.

## Workflow templates

Put YAML files in `.dev-flow/workflows/`:

```yaml
name: fix-bug
description: Reproduce, fix and verify a bug
params:
  issue: {required: true}      # or {default: "value"}
agent: claude -p               # optional; reads the prompt on stdin
steps:
  - id: reproduce
    run: go test ./... -run {{.params.issue}}   # shell command
  - id: fix
    prompt: |                                    # sent to the agent
      Fix this failure:
      {{.steps.reproduce.output}}
  - id: verify
    run: go test ./...
```

- A step has exactly one of `run` (shell), `prompt` (agent) or `loop` (repeat inner steps).
- `when:` skips a step, `allow_failure: true` lets the run continue after a failure, and
  `loop: {max, until}` repeats steps until a result or counter condition is met
  (see [template reference](docs/TEMPLATES.md#loops)).
- Templates are Go templates with the [Sprig](https://masterminds.github.io/sprig/) function library, as in Helm:
  `{{.params.x}}`, `{{.steps.<id>.output | trim}}`, `{{.params.mode | default "fast" | quote}}`,
  `{{required "issue is needed" .params.issue}}`, `{{- ... -}}` whitespace trimming. Template syntax is checked when the workflow loads.
  Step data: `{{.steps.<id>.output}}`, `{{.steps.<id>.status}}`.
  Step ids use letters, digits, `_`. Params are inserted as-is into shell commands: they are your own input.
- Steps run in order; the first failure (without `allow_failure`) stops the run.
- Steps get `DEV_FLOW_RUN_ID` and `DEV_FLOW_RUN_DIR` in their environment.

Results are stored in `.dev-flow/runs/<run-id>/run.json` (add `.dev-flow/runs/` to your `.gitignore`).

Details: [template reference](docs/TEMPLATES.md) · [architecture](docs/ARCHITECTURE.md).

## Usage

```
make build
./bin/dev-flow                       # interactive TUI session (see below)
./bin/dev-flow list [--json]
./bin/dev-flow run fix-bug -p issue=TestFoo [--json]
./bin/dev-flow runs [--json]
./bin/dev-flow result <run-id> [step]   # raw stored output (default: last step)
./bin/dev-flow mcp                   # MCP server on stdio
```

Exit codes: 0 ok, 1 a step or runtime failed, 2 usage error.

### The TUI

One session to start workflows and follow several runs, like Claude Code:

```
runs                  │heal  running
> ● heal  21:48       │> ● retry  ↻ 2/5
  ✓ flow  20:48       │    ✓ attempt
  ✗ failing  19:48    │    ● check
                      │─ check ─ …output of the selected step…
> /he▌
/ workflow · tab runs · ↑/↓ steps · ctrl+x cancel run · ctrl+c quit
```

- `/` opens the workflow picker (type to filter, `tab` completes, `enter` selects), then you are
  asked for each input (param); empty = the default shown dimmed. `esc` aborts.
- The run starts in the background and is selected. Start more workflows at any time; runs of
  earlier sessions are listed too (read-only).
- `tab` / `shift+tab` (or `ctrl+n` / `ctrl+p`) switch runs, `↑`/`↓` select a step to see its output,
  `ctrl+x` cancels the selected run, `ctrl+c` cancels all live runs and quits.

### Let Claude Code use it

```
claude mcp add dev-flow -- /path/to/dev-flow mcp
```
Tools: `list_workflows`, `run_workflow`, `list_runs`, `get_result`. A failed run is returned
as data (`status: failed`, `error`) so the AI can read what went wrong.

## Bundled workflows

| Workflow | What it does |
|----------|--------------|
| `develop` | Takes a `prompt`, plans it, creates a feature branch in a separate git worktree, implements it, runs `make test` (fixing failures, 3 rounds), reviews the diff (fixing findings, 3 rounds), runs the tests again, pushes and opens a PR against `main` with `gh`, then removes the worktree. |
| `example`, `heal` | Small demos (an agent step; a retry loop). |

`develop` needs `git`, `gh` (logged in) and `claude` on the `PATH`. The agent may edit files and run `git`, `go`
and `make` in the worktree; planning, review and PR text use a read-only agent. Tests must pass before anything is
pushed; an unapproved review does not block the PR but is stated in its description. If a run fails before the PR,
the worktree is kept and the failing step prints how to remove it. Base branch (`main`) and test command
(`make test`) are fixed in `.dev-flow/workflows/develop.yaml`, edit them for other projects.

```
./bin/dev-flow run develop -p "prompt=Add a --version flag"     # or /develop in the TUI
./bin/dev-flow result <run-id>                                  # prints the PR URL
```

## Development

```
make test    # gofmt, vet, unit + e2e tests
```

Layout (see [coding guide](docs/CODING_GUIDE.md)):

| Path | Responsibility |
|------|----------------|
| `cmd/dev-flow` | arg dispatch, exit codes |
| `internal/app` | the one API used by CLI, MCP and TUI |
| `internal/workflow` | template types, YAML loading, validation |
| `internal/engine` | run steps in order, render templates, save results |
| `internal/executor` | run shell commands |
| `internal/store` | JSON run storage |
| `internal/mcp` | MCP server |
| `internal/ui` | Bubble Tea TUI |
| `test` | end-to-end tests |
