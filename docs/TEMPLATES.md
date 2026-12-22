# Workflow templates

One YAML file per workflow in `.dev-flow/workflows/`.

```yaml
name: fix-bug                 # required, unique; used by `dev-flow run <name>`
description: Reproduce and fix a bug
agent: claude -p              # optional; command for prompt steps (default: claude -p)
params:                       # optional run-time inputs
  issue: {required: true}
  mode:  {default: fast}
steps:                        # required, run in order
  - id: reproduce             # letters, digits, _ ; unique
    run: go test ./... -run {{.params.issue}}
  - id: fix
    prompt: |
      Fix this failure ({{.params.mode}}):
      {{.steps.reproduce.output}}
```

## Rules
- Each step has exactly one of `run` (shell command, executed with `sh -c`) or `prompt`
  (text sent on stdin to `agent`).
- `params`: `required: true` fails the run when empty; `default` fills in when not given.
  Passing an undeclared param is an error. All values are strings.
- Everything is checked when the workflow is loaded: template syntax, unknown functions,
  references to undeclared params or to steps that do not come earlier.

## Template variables
Templates are Go `text/template` with the [Sprig](https://masterminds.github.io/sprig/) functions.

| Variable | Value |
|----------|-------|
| `{{.params.<name>}}` | Param value (after defaults). |
| `{{.steps.<id>.output}}` | Combined stdout+stderr of an earlier step. |
| `{{.steps.<id>.status}}` | Status of an earlier step (`success` when it is referenced, since a failure stops the run). |

Functions: all of Sprig (`default`, `quote`, `trim`, `upper`, `toJson`, ...) plus Helm's
`required`:

```
{{ .steps.reproduce.output | trim | quote }}
{{ .params.mode | default "fast" }}
{{ required "issue is needed" .params.issue }}
```
A missing key or a failing function fails the step with that message.

## Environment of every step
| Variable | Value |
|----------|-------|
| `DEV_FLOW_RUN_ID` | Id of the current run. |
| `DEV_FLOW_RUN_DIR` | `.dev-flow/runs/<run-id>` (holds `run.json`). |

An agent can read earlier results from `$DEV_FLOW_RUN_DIR/run.json` or via
`dev-flow result $DEV_FLOW_RUN_ID <step>`.

## Stored run (`run.json`)
```json
{ "id": "20261222-071139-930b39", "workflow": "fix-bug", "params": {"issue": "TestFoo"},
  "status": "success|failed|running", "error": "",
  "steps": [ {"id": "reproduce", "status": "pending|running|success|failed", "output": "...", "error": ""} ] }
```

Params are inserted into shell commands unescaped; they are your own input, not untrusted data.
