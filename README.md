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

- A step has exactly one of `run` (shell) or `prompt` (agent).
- Templates are Go templates with the [Sprig](https://masterminds.github.io/sprig/) function library, as in Helm:
  `{{.params.x}}`, `{{.steps.<id>.output | trim}}`, `{{.params.mode | default "fast" | quote}}`,
  `{{required "issue is needed" .params.issue}}`, `{{- ... -}}` whitespace trimming. Template syntax is checked when the workflow loads.
  Step data: `{{.steps.<id>.output}}`, `{{.steps.<id>.status}}`.
  Step ids use letters, digits, `_`. Params are inserted as-is into shell commands: they are your own input.
- Steps run in order; the first failure stops the run.
- Steps get `DEV_FLOW_RUN_ID` and `DEV_FLOW_RUN_DIR` in their environment.

Results are stored in `.dev-flow/runs/<run-id>/run.json` (add `.dev-flow/runs/` to your `.gitignore`).

Details: [template reference](docs/TEMPLATES.md) · [architecture](docs/ARCHITECTURE.md).

## Usage

```
make build
./bin/dev-flow                       # TUI: pick workflow, fill params, watch the run
./bin/dev-flow list [--json]
./bin/dev-flow run fix-bug -p issue=TestFoo [--json]
./bin/dev-flow runs [--json]
./bin/dev-flow result <run-id> [step]   # raw stored output (default: last step)
./bin/dev-flow mcp                   # MCP server on stdio
```

Exit codes: 0 ok, 1 a step or runtime failed, 2 usage error.

### Let Claude Code use it

```
claude mcp add dev-flow -- /path/to/dev-flow mcp
```
Tools: `list_workflows`, `run_workflow`, `list_runs`, `get_result`. A failed run is returned
as data (`status: failed`, `error`) so the AI can read what went wrong.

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
