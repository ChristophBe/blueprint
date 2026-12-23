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
  (text sent on stdin to `agent`), `loop`, `defer` (see below), `input` or `approve` (see [Human gates](#human-gates)).
- Any step may have `when` (condition) and `allow_failure: true`.
- `dir: '{{.run.dir}}/worktree'` runs a `run`/`prompt` step inside that directory (templated; a relative
  path is relative to the project).
- `agent: claude -p --permission-mode plan` on a `prompt` step overrides the workflow's `agent` for that step.
- `params`: `required: true` fails the run when empty; `default` fills in when not given.
  Passing an undeclared param is an error. All values are strings.
- Step ids are unique across the whole workflow, including loop steps.
- Everything is checked when the workflow is loaded: template syntax, unknown functions,
  references to undeclared params or to steps that do not come earlier, loop settings.

## Names and descriptions
- `run_name: "fix {{.params.issue}}"` (workflow level, templated with `.params.*` and `.run.id`) names every
  run so you can tell runs of the same workflow apart in the TUI sidebar and header, in the window title of
  runs started in the current TUI session (not of stored runs opened from disk), and in `dev-flow runs` and
  `dev-flow pending`. It is stored as `name` in `run.json`. Only `.params.*` and `.run.id` are available
  (no `.steps`, no `.loop`).
- `dev-flow run <workflow> --name "my run"` (and the `name` input of the MCP `run_workflow` tool) replaces
  `run_name` for that run. The TUI cannot set a name; it always uses `run_name`. An override that is empty
  after normalization (only whitespace or control characters) is ignored with a warning.
- Names are normalized when stored: ANSI escape sequences and control characters are removed, whitespace is
  collapsed to single spaces, and the name is cut to 120 characters. Step descriptions get the same
  treatment, cut to 200.
- Names and descriptions are written to `run.json`, the window title and the terminal as they are: they are
  never secret-masked. For that reason a description may not use step outputs: only `.steps.<id>.status` and
  `.steps.<id>.iterations` are allowed, anything else under `.steps` is rejected when the workflow is
  loaded. Params are stored in `run.json` anyway, but do not put params that hold secrets in names.
- `dev-flow runs` and `dev-flow pending` keep their columns (id, workflow, status; and run, step, kind,
  workflow, question). `--names` appends the name as one more, trailing tab-separated column (empty
  without a name), so existing parsers keep working. `--json` always has `name`.
- A step may have a `description` (templated like `prompt`, and checked when the workflow is loaded). It is
  rendered when the step starts, so it can use params, `.loop` and the status of earlier steps, and is shown
  next to the step id and in the title of its output pane in the TUI, and after the step id in the progress
  of `dev-flow run` (`▶ id — description`). `dev-flow run` also prints `name: ...` in its text result.
  It is rendered before `when` is evaluated, so a
  skipped step has one too. Syntax, undeclared params and unknown functions are checked when the workflow
  is loaded and fail the load. A failure that only happens when rendering (e.g. `required`) is deliberately
  not fatal: a name or description is a label, so it stays empty and never fails the run. The problem is
  stored in the run's `warnings` (duplicates are dropped, at most 10 are kept), shown in the TUI under the
  run's header, printed by `dev-flow run` on stderr (also with `--quiet` and `--json`; only the progress is
  silenced) and included in the JSON run, so a script can see that the run is unnamed.
  A description of a loop step itself cannot use `.loop` (it is rejected when the workflow is loaded);
  only the steps inside the loop can.
  Pending steps have no description until they start.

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

## Human gates
```yaml
- id: approve_plan
  allow_failure: true        # a rejection is data: the run goes on and can react to it
  approve: |                 # the question (templated)
    Approve this plan? {{ .steps.plan.output }}
- id: hint
  when: '{{ ne .steps.test.status "success" }}'
  input: "Hint for the agent (empty = give up):"
  default: ""                # optional: used when the answer is empty
```
- `input` pauses until a human answers; the text is the step output (or `default` when empty).
- `approve` pauses until a human approves (`success`) or rejects (`failed`, error `rejected`).
  The comment is the output: feedback on rejection, empty/optional comment on approval. With
  `allow_failure` plus a loop `until: '{{ eq .steps.approve_plan.status "success" }}'` this gives
  "replan until approved" and the feedback is `{{.steps.approve_plan.output}}` in the next pass.
- While waiting the step has status `waiting` (the run stays `running`) and `run.json` holds its
  `kind` (`input`/`approve`), `question` and `default`.
- Answer in the TUI, with `dev-flow answer <run> <step> [text] [--reject]` (list with `dev-flow pending`)
  or the MCP tool `answer_step`. No timeouts; cancelling the run ends the wait. `dir` and `agent` do not apply.

## Defer
Like Go's `defer`: cleanup or notification steps that run when a scope ends, whether it
succeeded or failed.

```yaml
- id: cleanup
  defer:
    steps:
      - id: notify
        run: 'notify "run $DEV_FLOW_RUN_STATUS: $DEV_FLOW_RUN_ERROR"'
```

- A defer registers when execution **reaches** it. If an earlier step fails first, the defer
  never registered: it does not run and shows as `skipped`.
- The scope is the workflow, or one loop iteration when the defer sits inside a loop body.
  Deferred blocks of a scope run in reverse order when it ends.
- They also run after a failure and after cancellation (ctrl+c); then they use a context
  detached from the cancellation. Each deferred block has its own timeout, 10 minutes by
  default, set with `timeout:` on the defer (a Go duration, e.g. `defer: {timeout: 30m, steps: [...]}`).
  One hung block does not stop the others; a timeout fails that block like any other error.
  On the command line, ctrl+c once cancels the run and starts the defers (a note is
  printed). ctrl+c a second time aborts **all remaining deferred blocks**: the running one
  is cut short and the ones that have not started yet do not run. They show as `failed`
  with `context canceled`.
- **Exception:** after a store error (the run state cannot be saved) no defers run. They show
  as `skipped` and the run returns the store error. A defer that was running at that moment
  shows as `failed`.
- Inside a defer, `{{.run.status}}` is `success` or `failed` and `{{.run.error}}` holds the
  error message of the scope that is ending (empty on success). Use `when` on inner steps to
  branch. Outside defers, `.run.status` is `running`.
  **The scope matters:** in a defer inside a loop body, the status is that of the loop
  *iteration* only. If the iteration succeeds and a later step fails the workflow, the defer
  has already run and saw `success`. To notify about the failure of the whole run, put the
  defer at the top level of the workflow.
- `run.error` contains double quotes and can be multi-line, so **do not paste it into a
  shell command**. Validation rejects `.run.error`, and any use of `.run` as a whole
  (`{{.run | toJson}}`, `{{index .run "error"}}`, `{{with .run}}`), in the `run` and `dir` of
  a defer step. `.run.id`, `.run.dir` and `.run.status` are fine. Use the environment variables `$DEV_FLOW_RUN_STATUS` and `$DEV_FLOW_RUN_ERROR`
  (always quote them: `"$DEV_FLOW_RUN_ERROR"`); they are set only inside defers and also
  reach the agent of `prompt` steps. `{{.run.error}}` is fine in `prompt` and `when`.
  The error text seen by defers is cut to 32 KiB (marked `[truncated]`) so the environment
  stays within OS limits; the stored run keeps the full text.
- A failing deferred step does not stop the remaining defers, but it does stop the rest of its
  own block: later steps of the same `defer` do not run and show as `skipped`. It fails an otherwise successful
  run, unless the defer step has `allow_failure: true`. The original error is kept: when
  several things fail, `run.error` is their messages joined by newlines, the original error
  first, then the failed defers in the order they ran (reverse order of registration). A failing
  defer with `allow_failure` leaves the original error unchanged.
- A defer body may reference any step declared before the defer. Steps that did not run have
  an empty output and status `pending`. The step ids inside the body are **not** visible to
  steps after the defer (validation rejects such references), but they are shown in the run
  and readable with `get_result`. The defer itself takes no `when`, `dir` or `agent`
  (set them on the inner steps; to guard the whole cleanup put the same `when` on each inner
  step), needs at least one step and cannot be nested. A `loop` inside a defer body is allowed
  unless the defer itself sits inside a loop body (loops cannot be nested).

## Template variables
Templates are Go `text/template` with the [Sprig](https://masterminds.github.io/sprig/) functions.

| Variable | Value |
|----------|-------|
| `{{.params.<name>}}` | Param value (after defaults). |
| `{{.steps.<id>.output}}` | Combined stdout+stderr of an earlier step. |
| `{{.steps.<id>.status}}` | `success`, `failed` (only with `allow_failure`), `skipped`, or `pending` (not run yet, or a defer that registered and has not run yet). `waiting` only shows in the stored run. A `defer` step is `skipped` if it never registered or never got to run (store error). |
| `{{.steps.<loop-id>.iterations}}` | Number of passes the loop has made. |
| `{{.run.id}}`, `{{.run.dir}}` | Id and absolute directory (`.dev-flow/runs/<id>`) of the current run. |
| `{{.run.status}}` | Outside a `defer`: always `running`. Inside a `defer`: `success` or `failed`, the outcome of the scope that is ending. |
| `{{.run.error}}` | Inside a `defer`: the error of the scope that is ending (empty on success). Outside: empty. |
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
{ "id": "20261222-071139-930b39", "workflow": "fix-bug", "name": "fix TestFoo", "params": {"issue": "TestFoo"},
  "status": "success|failed|running", "error": "",
  "steps": [ {"id": "reproduce", "description": "...", "status": "pending|running|success|failed|skipped", "output": "...", "error": "",
              "max": 3, "iterations": [ {"index": 1, "steps": [ /* inner step results */ ]} ] } ] }
```

Params are inserted into shell commands unescaped; they are your own input, not untrusted data.
