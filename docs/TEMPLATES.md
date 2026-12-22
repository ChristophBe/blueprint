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
- Each step has exactly one of `run` (shell command, executed with `sh -c`), `prompt`
  (text sent on stdin to `agent`) or `loop` (see below).
- Any step may have `when` (condition) and `allow_failure: true`.
- `dir: '{{.run.dir}}/worktree'` runs a `run`/`prompt` step inside that directory (templated; a relative
  path is relative to the project).
- `agent: claude -p --permission-mode plan` on a `prompt` step overrides the workflow's `agent` for that step.
- `params`: `required: true` fails the run when empty; `default` fills in when not given.
  Passing an undeclared param is an error. All values are strings.
- Step ids are unique across the whole workflow, including loop steps.
- Everything is checked when the workflow is loaded: template syntax, unknown functions,
  references to undeclared params or to steps that do not come earlier, loop settings.

## Conditions and failures
- `when: '{{ eq .steps.reproduce.status "failed" }}'` – rendered, must give `true` or `false`.
  `false` marks the step `skipped` (not an error); any other text fails the step.
- By default a failing step stops the run. With `allow_failure: true` the failure is recorded
  (`status: failed`) and the run continues, so later `when`/`until` can react to it.
  A run with only tolerated failures ends `success`.

## Loops
```yaml
- id: heal
  when: '{{ eq .steps.reproduce.status "failed" }}'   # optional, also works on loops
  allow_failure: false                                 # optional
  loop:
    max: 3                                             # required, >= 1
    until: '{{ eq .steps.verify.status "success" }}'   # optional stop condition
    steps:                                             # at least one, no nested loops
      - id: fix
        prompt: "Attempt {{.loop.index}}/{{.loop.max}}: {{ .steps.verify.output | default "no test run yet" }}"
      - id: verify
        run: go test ./...
        allow_failure: true
```
- Do-while: the inner steps run, then `until` is checked. Stop when it renders `true`.
- Counter stop: `max` is the hard limit; `until: '{{ ge .loop.index 2 }}'` stops after 2 passes.
  Without `until` the loop runs exactly `max` times and succeeds.
- If `max` passes end without `until` being `true`, the loop **fails** (`max iterations reached`).
  `allow_failure: true` on the loop lets the run continue anyway.
- A failing inner step without `allow_failure` fails the loop and the run.
- Inside a loop, inner steps may reference any step of the same block: you then see the result
  of the previous pass (empty/`pending` in the first pass, so use `default`).

## Template variables
Templates are Go `text/template` with the [Sprig](https://masterminds.github.io/sprig/) functions.

| Variable | Value |
|----------|-------|
| `{{.params.<name>}}` | Param value (after defaults). |
| `{{.steps.<id>.output}}` | Combined stdout+stderr of an earlier step. |
| `{{.steps.<id>.status}}` | `success`, `failed` (only with `allow_failure`), `skipped`, or `pending` (not run yet, loops only). |
| `{{.steps.<loop-id>.iterations}}` | Number of passes the loop has made. |
| `{{.run.id}}`, `{{.run.dir}}` | Id and absolute directory (`.dev-flow/runs/<id>`) of the current run. |
| `{{.loop.index}}`, `{{.loop.max}}` | Current pass (1-based) and the limit; only inside a loop block. |

For a step inside a loop, `.steps.<id>` is its most recent executed result (it stays readable
after the loop ends).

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
`dev-flow result $DEV_FLOW_RUN_ID <step>` (for inner loop steps: the latest executed result).

## Stored run (`run.json`)
```json
{ "id": "20261222-071139-930b39", "workflow": "fix-bug", "params": {"issue": "TestFoo"},
  "status": "success|failed|running", "error": "",
  "steps": [ {"id": "reproduce", "status": "pending|running|success|failed|skipped", "output": "...", "error": "",
              "max": 3, "iterations": [ {"index": 1, "steps": [ /* inner step results */ ]} ] } ] }
```

Params are inserted into shell commands unescaped; they are your own input, not untrusted data.
