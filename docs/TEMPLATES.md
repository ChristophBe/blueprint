# Workflow templates

One YAML file per workflow in `.blueprint/workflows/`. Small demos (an agent step; a retry loop) are in [`docs/examples/`](examples/): copy one into `.blueprint/workflows/` to run it.

```yaml
name: fix-bug                 # required, unique; used by `blueprint run <name>`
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
  (text sent on stdin to `agent`), `loop`, `defer` (see below), `input` or `approve` (see [Human gates](#human-gates)), `wait` (see [Wait](#wait)), `parallel` (see [Parallel](#parallel)), or `call` (see [Calling workflows](#calling-workflows)).
- Any step may have `when` (condition) and `allow_failure: true`.
- `timeout: 5m` and `retry: {max, delay, backoff}` limit and repeat a `run`, `prompt` or `call` step
  (`timeout` also a `parallel` block); see [Retry and timeout](#retry-and-timeout).
- `dir: '{{.run.dir}}/worktree'` runs a `run`/`prompt` step inside that directory (templated; a relative
  path is relative to the project).
- `wait: 30s` sleeps for a duration (see [Wait](#wait); `dir`, `agent` and `default` are rejected).
- `agent: claude -p --permission-mode plan` on a `prompt` step overrides the workflow's `agent` for that step.
- `params`: `required: true` fails the run when empty; `default` fills in when not given.
  Passing an undeclared param is an error. All values are strings.
- Step ids are unique across the whole workflow, including loop steps.
- Everything is checked when the workflow is loaded: template syntax, unknown functions,
  references to undeclared params or to steps that do not come earlier, loop settings, `wait` durations (unless templated; those are checked when the step runs).

## Names and descriptions
- `run_name: "fix {{.params.issue}}"` (workflow level, templated with `.params.*` and `.run.id`) names every
  run so you can tell runs of the same workflow apart in the TUI sidebar and header, in the window title of
  runs started in the current TUI session (not of stored runs opened from disk), and in `blueprint runs` and
  `blueprint pending`. It is stored as `name` in `run.json`. Only `.params.*` and `.run.id` are available
  (no `.steps`, no `.loop`).
- `set_name: "fix: {{.steps.pick.output | trim}}"` on a step renames the run from a template once the step has
  finished, so a name can summarize something that is only known later (a plan, a structured answer). The
  template may read params, vars and earlier steps (also the step itself); like `set` it does not apply to
  loops, defers or steps inside a `parallel` block. An empty or failing template keeps the current name and adds
  a warning; a `--name` override always wins. The name is stored and shown unmasked, so do not put secrets into it.
- `blueprint run <workflow> --name "my run"` (and the `name` input of the MCP `run_workflow` tool) replaces
  `run_name` for that run. The TUI cannot set a name; it always uses `run_name`. An override that is empty
  after normalization (only whitespace or control characters) is ignored with a warning.
- Names are normalized when stored: ANSI escape sequences and control characters are removed, whitespace is
  collapsed to single spaces, and the name is cut to 120 characters. Step descriptions get the same
  treatment, cut to 200.
- Names and descriptions are written to `run.json`, the window title and the terminal as they are: they are
  never secret-masked. For that reason a description may not use step outputs: only `.steps.<id>.status` and
  `.steps.<id>.iterations` are allowed, anything else under `.steps` is rejected when the workflow is
  loaded. Params are stored in `run.json` anyway, but do not put params that hold secrets in names.
- `blueprint runs` and `blueprint pending` keep their columns (id, workflow, status; and run, step, kind,
  workflow, question). `--names` appends the name as one more, trailing tab-separated column (empty
  without a name), so existing parsers keep working. `--json` always has `name`.
- A step may have a `description` (templated like `prompt`, and checked when the workflow is loaded). It is
  rendered when the step starts, so it can use params, `.loop` and the status of earlier steps, and is shown
  next to the step id and in the title of its output pane in the TUI, and after the step id in the progress
  of `blueprint run` (`▶ id — description`). `blueprint run` also prints `name: ...` in its text result.
  It is rendered before `when` is evaluated, so a
  skipped step has one too. Syntax, undeclared params and unknown functions are checked when the workflow
  is loaded and fail the load. A failure that only happens when rendering (e.g. `required`) is deliberately
  not fatal: a name or description is a label, so it stays empty and never fails the run. The problem is
  stored in the run's `warnings` (duplicates are dropped, at most 10 are kept), shown in the TUI under the
  run's header, printed by `blueprint run` on stderr (also with `--quiet` and `--json`; only the progress is
  silenced) and included in the JSON run, so a script can see that the run is unnamed.
  A description of a loop step itself cannot use `.loop` (it is rejected when the workflow is loaded);
  only the steps inside the loop can.
  Pending steps have no description until they start.

## Conditions and failures

How one step is handled:

```mermaid
flowchart TD
  A[Step reached] --> B{when?}
  B -- false --> S[skipped]
  B -- true, or no when --> C[Run the step]
  C --> D{Succeeded?}
  D -- yes --> E[Store the output, apply set and set_json]
  D -- no --> F{allow_failure?}
  F -- yes --> G[Record failed and go on]
  F -- no --> H[The run stops as failed]
  E --> N[Next step]
  G --> N
  S --> N
```

- `when: '{{ eq .steps.reproduce.status "failed" }}'` – rendered, must give `true` or `false`.
  `false` marks the step `skipped` (not an error); any other text fails the step.
- By default a failing step stops the run. With `allow_failure: true` the failure is recorded
  (`status: failed`) and the run continues, so later `when`/`until` can react to it.
  A run with only tolerated failures ends `success`.
- Cancelling a run (ctrl+c, TUI cancel) **stops** it: status `stopped`, not `failed`, and the
  defers do not run (see [Defer](#defer)). `blueprint resume <run-id>` continues a `stopped`
  or dead run, or a `failed` one whose defers have not run (a failed run that already ran its
  defers is refused: they undid what its steps made), and refuses a run whose workflow
  changed since it started: finished steps (`success`, `skipped`, or `failed` with `allow_failure`)
  are kept with their results and variables, the first unfinished step and all later ones run
  again from their start, including a `loop`, `parallel` or `call` step that was cut off.
  **Write steps so that running them twice is safe (idempotent):** a step that was interrupted
  may have done part of its work, e.g. use `git worktree add` only if the directory is missing.

The states of a run:

```mermaid
stateDiagram-v2
  [*] --> running
  running --> success
  running --> failed: a step fails
  running --> stopped: ctrl+c or cancel
  stopped --> running: resume
  failed --> running: resume (defers have not run)
```

## Retry and timeout

```mermaid
flowchart TD
  A[Attempt n] --> B{Succeeded within the timeout?}
  B -- yes --> Z[Step succeeded]
  B -- no --> C{Retries left?}
  C -- yes --> D[Wait the delay, with backoff]
  D --> A
  C -- no --> E[Step failed, allow_failure applies]
```
```yaml
- id: deploy
  run: ./deploy.sh
  timeout: 5m            # per attempt, a Go duration (at most 24h)
  retry:
    max: 3               # extra attempts after the first (1 to 20)
    delay: 2s            # base delay, default 1s
    backoff: exponential # fixed (default) | linear | exponential
    max_delay: 1m        # optional cap on the delay
```
- Both apply to `run`, `prompt` and `call` steps; `parallel` accepts `timeout` only. Input, approve,
  wait, loop and defer reject them. Durations are static (not templated) and checked at load time.
- The delay before retry *n* (1 is the first retry): `fixed` = `delay`, `linear` = `n × delay`,
  `exponential` = `delay × 2^(n-1)`, never more than `max_delay`.
- A retry runs the step body again; `when`, `set`, `set_json` and `set_name` run once, after the last
  attempt, and `allow_failure` applies to the final outcome. The step's output is that of the last attempt.
- A timeout limits one attempt. When it fires the attempt is cancelled and fails with
  `timeout after <duration>`; that failure is retried like any other.
- Cancelling the run (ctrl+c) is never retried, and neither is a failed `output_format` parse.
- The attempt number is stored in `run.json` and shown as `attempt N` in the TUI.
- A retried `call` step starts a fresh child run per attempt; earlier children stay as stored
  runs, and the step points to the latest. Every attempt counts against the call budget. A timeout
  cancels the running child.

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

## Parallel
`parallel` runs the steps of a block at the same time. Because a branch can be a `call` step, this
also runs several workflows in parallel.

```yaml
- id: checks
  parallel:
    max: 3              # optional: at most 3 branches at once (default: all)
    steps:
      - {id: lint, run: make lint}
      - {id: unit, run: make test}
      - {id: other, call: some-workflow, with: {x: "{{ .params.x }}"}}
```

- Every step of the block is one branch. For a sequence per branch use a `loop` with `max: 1`
  (or a nested `parallel`). The block needs at least two steps (for one, use the step directly); `max` of 0 means no limit,
  and a `max` above the number of steps is the same.
- The block succeeds only if every branch succeeds; a branch with `allow_failure` does not count.
  When a branch fails, the others are cancelled and the block's error lists every branch that failed for its own reason. A branch whose error is only the cancellation itself (a context error or a process killed by a signal) is fallout and is left out. If the run is cancelled from outside (ctrl+c), the block fails with the single cancellation error.
  Branches that never started are `skipped`.
- Branches see the steps that finished before the block, not each other's outputs. After the
  block, every branch's output is available as `.steps.<id>.output`. The block's own
  `.steps.<parallel id>.output` is empty; read the branches' outputs instead.
- A branch that panics (a bug in an executor or template) fails like any other branch: it is marked
  `failed`, its defers run, and the block's error is one line. The stack trace is in the run's warnings.
- `set` is not allowed on branches (or anything nested in them), since concurrent writes would race.
  Put `set` on the `parallel` step itself: it is applied after all branches have finished.
  `dir` is rejected on the block; set it on the branches. A `defer` cannot be a branch itself;
  put it inside a `loop` branch to have it run when that branch ends.
- `input`/`approve` steps work in branches; several can wait at once and can be answered in any
  order (`blueprint answer <run> <step>` names the step; `blueprint pending` and the CLI list every waiting step; the TUI asks them one after the other and shows how many more wait).
- `run.json` holds the results in `branches` of the parallel step, in declaration order.
  Their output streams interleave, but each step keeps its own.
- `max` applies to each block on its own: a `parallel` nested in a branch has its own limit, so
  nested blocks multiply the concurrency (`max: 3` around `max: 3` can run 9 steps at once).
  There is no global cap and the default is unlimited, so set `max` on blocks with many `prompt`
  steps: each one starts an agent process.
- Branches share the machine. Parallel `run`/`prompt` steps that use the same worktree or `dir`
  can conflict (git operations, writes to the same files); give them separate directories or
  keep such steps out of the same block.

## Wait
`wait` sleeps for a Go duration (`30s`, `2m`; templated, surrounding space ignored) so a loop can
poll instead of spinning. The duration must be positive and at most 24h; static values are checked
when the workflow is loaded, templated ones when the step runs. While sleeping the output is `waiting 30s`; afterwards `waited 30s` (Go duration formatting, so `2m` shows as `2m0s`), or `interrupted` if the sleep was cancelled.

The sleep ends early when the context ends: ctrl+c, or the `timeout` of a `defer` block
(default 10 minutes, so a long wait in a defer body is cut short). The wait step then
has status `failed` with `context canceled` / `context deadline exceeded` as its error. After
ctrl+c the run is `stopped` (defers do not run, it can be resumed); a timed-out defer fails like any other step.
```yaml
- id: poll
  loop:
    max: 20
    until: '{{ eq .steps.checks.status "success" }}'
    steps:
      - id: checks
        run: gh pr checks
        allow_failure: true
      - id: pause
        wait: '{{ .params.interval | default "30s" }}'
        when: '{{ and (ne .steps.checks.status "success") (lt .loop.index .loop.max) }}'
```
Put `when` on the `wait`, or the loop sleeps once more after the last (successful) check.
The `lt .loop.index .loop.max` part also skips the sleep after the final pass, so a loop that runs
out of `max` fails right away instead of sleeping one more time first.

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

```mermaid
flowchart TD
  P[plan step] --> Q{approve step}
  Q -- approved --> N[Continue]
  Q -- rejected with feedback --> R[Replan using the feedback]
  R --> Q
```
- While waiting the step has status `waiting` (the run stays `running`) and `run.json` holds its
  `kind` (`input`/`approve`), `question` and `default`.
- Answer in the TUI, with `blueprint answer <run> <step> [text] [--reject]` (list with `blueprint pending`)
  or the MCP tool `answer_step`. No timeouts; cancelling the run ends the wait. `dir` and `agent` do not apply.

## Calling workflows
```yaml
- id: build
  call: build-image                    # name of another workflow in .blueprint/workflows
  with: {tag: "{{.params.version}}"}   # its params; values are templated
```
- The called workflow runs as a **separate run** with its own id (see `call` and `call_workflow` on
  the step in `run.json`). Its gates show up in `blueprint pending` and are answered on the child run id.
- The step's output is the output of the child's last executed step. A failed child fails the
  step; `when` and `allow_failure` work as usual. Cancelling the parent cancels the child.
- `with` keys must be params of the target, and its required params (without default) must be
  passed. An empty value counts as not passed: a required param without default fails the call
  if its `with` value is empty or renders empty.
- Targets, `with` keys and cycles (A→B→A) are checked when the workflows load.
- Workflow names must be unique; a duplicate fails loading.
- A broken `call` fails loading, like any other invalid workflow file: `blueprint list` and
  every other command report it and load no workflows.
- The workflow name in `call` is literal (no templates). `dir` and `agent` do not apply.
- Nesting is capped at 10 levels.
- Every call creates a stored run. A run and everything it calls (at any depth) may execute at
  most 2500 calls together; a `call` in a `loop` counts per iteration. Beyond that the call step fails.
- While the child waits at a gate, the call step stays `running` but shows the gate, also when
  the gate is in a workflow the child calls (`call_waiting` and `call_gate` in `run.json`, "⏸ waiting
  in <run>" in the TUI). In the TUI you answer it on the parent run like any other gate. Elsewhere
  answer it on the run that holds the gate: `blueprint answer <child-run> <step>` (see `call_gate.run`).
- If the child's last executed step failed under `allow_failure`, the call step's output is that
  step's output.
- The child's steps see `BLUEPRINT_PARENT_RUN_ID`, and its `run.json` has `"parent": "<run id>"`.
- If the parent's process dies, the child is not stopped or cleaned up: its run stays as stored
  (`running`, possibly at a gate) and never finishes. It is recognizable by a `parent` whose run is
  no longer running; answering its gate does nothing, as no process polls for the answer.
  Cancelling (ctrl+c) a live parent cancels the child, which ends `stopped`, and the call step fails.
  Resuming the parent runs the call step again as a new child; the stopped child is not continued.
- **Security:** `with` values are templated like params and inserted into the child's shell
  commands as-is. A value that comes from step output (`{{.steps.X.output}}`), especially of a
  `prompt` step or a command that handles untrusted data, can inject shell code into the child
  (a value like `x"; rm -rf ~ #` arrives unchanged). Pass only values you trust, or write the
  data to a file and pass its path.

## Long-running and orchestrator workflows
An orchestrator is a workflow that loops over work items and `call`s another workflow for each
(see `develop-issues`, which runs `develop` for every open issue of a milestone or label).

"Long-running" here means a process that stays alive for hours. It does not mean surviving a crash:

- Neither a step nor a run has a timeout of its own; a run may take
  hours. Only `wait` and `defer` have their own time limits.
- While the process runs, it keeps signalling that it is alive, so a quiet run (a long agent step, a gate
  nobody answered yet) is not reported as stale. A run with no sign of life for a while is shown as stale.
- A run whose process died is shown as stale and can be resumed from its last saved step with
  `blueprint resume`. Nothing resumes it automatically after a crash, and an orchestrator's children stay
  as stored (see [Calling workflows](#calling-workflows-call)). A resume is refused for a run that failed
  after its `defer` steps ran (they undid what the finished steps made), for a workflow edited since the run
  started, for a run stored without a fingerprint by an older version and for a child run (resume the
  parent); a cut-off `call` step starts a new child and leaves the stopped one behind. A process that was
  only paused (not dead) stops at its next save once a resume took the run over. See
  [Stop and resume](ARCHITECTURE.md#stop-and-resume).
- A run and everything it calls may execute 2500 calls together. This is the
  one place with the worked example: one `develop` run is at most about 25 calls (itself, its 5
  `develop-*` child calls, a retry of `develop-publish` and 13 `develop-commit` calls, with every loop at
  its max), so the 50 issues of `develop-issues` need at most about 1300. Retries count too. The
  numbers are only an illustration and may lag a change of a loop or of the workflows.
- Every call writes a run directory under `.blueprint/runs/` (worktrees included) and nothing
  deletes them, so a big batch grows the disk use. Clean up old runs yourself.
- A `loop` needs a literal `max` (no template), so the batch size of an orchestrator is capped by it
  (`develop-issues`: 50 issues; the literal appears as `--limit 50`, `max: 50` and in the `report`
  warning of the workflow, and here and in the README). `develop-issues` skips issues that already
  have a linked PR, so running it again continues with the rest; it warns that there may be more
  when the list holds 50 issues. A failed issue is labelled `blueprint-failed` (best effort) and is
  not listed again, so it neither uses up the limit nor leaves a new branch and worktree on every
  run. Remove the label to retry it: the retry gets a new branch (`-2`, `-3`) because the failed
  attempt's branch and worktree stay. The run itself ends `failed` when an issue failed (after the
  report), so a caller or CI check sees it. Narrow or order the list with the `search` param
  (`-p 'search=sort:created-asc -label:wontfix'`).
- The `base` param is checked in `develop`'s preflight (letters, digits and `. _ / -`) because it
  is used in many shell commands. `test_cmd` is trusted: it is run as a shell command on purpose.
- The `Closes #N` of the PR only closes the issue when the PR targets the repository's default
  branch. The search `-linked:pr` is the only dedup: with another `base`, or after a PR was closed
  without merging, the issue is listed and implemented again.
- Issue text is untrusted input to an agent that can run commands: run `develop-issues` only
  where everyone who can file an issue is trusted. The issue text only reaches agent prompts
  (stdin) and `with` params, never a shell command. Params that do reach a shell, and agent output
  that may quote the issue (PR text, commit message), are single-quoted in the workflow with
  ``replace "'" `'\''` ``, since values are not escaped by the engine; a heredoc would end at a
  `BLUEPRINT_EOF` inside the text.
- Finish a loop over a list cleanly with `until: '{{ ge .loop.index (len .steps.list.json) }}'`.
  With `until` set, a loop that reaches `max` fails; this way it ends after the last item instead.
  Guard the body with `when: '{{ gt (len .steps.list.json) 0 }}'` so an empty list does nothing.
- Use `allow_failure: true` on the `call` so one failed item does not stop the others, and collect
  the results in a `vars` entry (`set`) that a final step reports.

## Defer
Like Go's `defer`: cleanup or notification steps that run when a scope ends, whether it
succeeded or failed.

```yaml
- id: cleanup
  defer:
    steps:
      - id: notify
        run: 'notify "run $BLUEPRINT_RUN_STATUS: $BLUEPRINT_RUN_ERROR"'
```

- A defer registers when execution **reaches** it. If an earlier step fails first, the defer
  never registered: it does not run and shows as `skipped`.
- The scope is the workflow, or one loop iteration when the defer sits inside a loop body.
  Deferred blocks of a scope run in reverse order when it ends.
- They also run after a failure; then they use a context detached from the cancellation.
  Each deferred block has its own timeout, 10 minutes by
  default, set with `timeout:` on the defer (a Go duration, e.g. `defer: {timeout: 30m, steps: [...]}`).
  One hung block does not stop the others; a timeout fails that block like any other error.
- **A stopped run (ctrl+c, TUI cancel) does not run its defers.** They stay `pending`, because
  cleanup such as removing a worktree would destroy what `blueprint resume` needs. When the
  run is resumed, the defers of the kept steps are registered again and run when it ends.
  A defer inside a loop iteration or `parallel` branch still runs when its scope is cut short.
  If the cancellation happens while a step fails for another reason, the run is `failed`
  and the defers run. On the command line, a second ctrl+c aborts **all remaining deferred
  blocks** of such a run: the running one is cut short and the ones that have not started yet do
  not run. They show as `failed` with `context canceled`.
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
  a defer step. `.run.id`, `.run.dir` and `.run.status` are fine. Use the environment variables `$BLUEPRINT_RUN_STATUS` and `$BLUEPRINT_RUN_ERROR`
  (always quote them: `"$BLUEPRINT_RUN_ERROR"`); they are set only inside defers and also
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

## Variables
Run-scoped variables hold values that change during a run (a branch name, a counter, a last good
commit). Declare them with literal string defaults in a top-level `vars:` map and update them
with a templated `set:` map on a step; read them as `{{.vars.<name>}}`.

```yaml
vars: {attempt: "0", branch: ""}
steps:
  - id: pick
    run: git rev-parse --abbrev-ref HEAD
    set: {branch: "{{.steps.pick.output | trim}}"}
  - id: loop
    loop:
      max: 3
      steps:
        - id: try
          run: make test
          set: {attempt: "{{ add1 (atoi .vars.attempt) }}"}
```

- Defaults are literal text, not templated. Values are always strings.
- `set` values are rendered after the step finishes; they see the step's own `.steps.<id>.output`
  and `.status` (for a step that failed under `allow_failure` this is `failed`) and the current
  `.vars`. All values are rendered against the old variables and
  assigned together (`set: {a: "{{.vars.b}}", b: "{{.vars.a}}"}` swaps them).
- `set` applies when the step succeeds, or fails with `allow_failure`. A skipped step, or a failed
  step without `allow_failure`, skips its `set` and leaves the variables unchanged. If a `set`
  template fails to render, the step fails and the workflow aborts, even with `allow_failure`
  (the step then reports both errors).
- Scalars such as `0` or `true` in `vars` and `set` are read as strings.
- A step can only set declared variables (checked when the workflow loads). `set` is not allowed
  on `loop` or `defer` steps, but is on their inner steps.
- Variables persist across loop iterations and into defers.
- Variables are not exported as environment variables. Like params they are inserted into shell
  commands unescaped.
- Variables are written in plaintext to `run.json`, so do not put secrets in them (params have the
  same property).
- Only `.vars.<name>` references are checked at load time. Dynamic access such as
  `{{index .vars "x"}}` or `{{.vars | toJson}}` is not checked; a misspelled name through `index`
  renders as an empty string. The check also matches inside string literals in an action
  (`{{ "x.vars.y" }}` is reported as an undeclared var); this false positive is accepted. It does
  not look into `define` or `template` blocks.

## Structured output
`output_format: json` on a `run`, `prompt` or `call` step parses its output as JSON. The result is
stored as `data` of the step in `run.json` (the raw `output` stays) and is readable as
`.steps.<id>.json`; `blueprint result <run> <step> --json` and the MCP `get_result` tool return it too.

```yaml
vars: {items: ""}
steps:
  - id: scan
    run: ./scan.sh            # prints {"count": 2, "items": ["a", "b"]}
    output_format: json
    set_json: {items: "{{.steps.scan.json.items | toJson}}"}
  - id: use
    run: echo {{.steps.scan.json.count}} {{index .vars.items 0}}
```

- Parsing tries, in order: (1) the whole trimmed output is one JSON value, optionally inside a
  Markdown code fence; (2) the last Markdown code fence in the text whose body is one JSON value
  (an object or an array), so an agent's prose around a fenced answer is fine; (3) the last JSON
  *object* in the text. When the output itself starts with `{` or `[`, an object inside an
  unclosed bracket is not used, so a typo such as a missing closing brace is an error instead of
  silently returning an inner object; in output that starts with prose this check is not made
  (stray quotes and braces in prose would defeat it). The search reads at most about 1 MiB of
  decoding work. Unfenced embedded arrays are not picked up, since brackets in log lines or
  footnotes (`see [1]`) would be taken for data: an array must be the whole output or fenced
  (`Result: [1, 2]` is an error). A top-level `null` is an error.
  Numbers keep their precision in `result --json` and in the stored run (big integers stay exact,
  also after a run is reloaded). In templates an integer that fits 64 bits is an `int64` and any
  other number a `float64`, so `{{gt .steps.x.json.count 0}}`, `{{eq .steps.x.json.count 2}}` and
  `{{add .steps.x.json.count 1}}` work in `when` and `until`. Comparing a fractional number needs
  a fractional literal (`{{gt .steps.x.json.ratio 0.5}}`). An integer beyond 64 bits stays a
  `json.Number` (a string type) to keep its digits.
- Unparsable output fails the step (`output_format: invalid JSON: ...`); with `allow_failure` the
  run continues and the step has no data. The error does not quote the output, so secrets in it do
  not reach logs or stderr.
- `.steps.<id>.json` must refer to an earlier step that declares `output_format: json`; the
  workflow is rejected otherwise.
- `output_schema` validates the parsed output (it requires `output_format: json`; the workflow is
  rejected otherwise, and on loop, defer, parallel, wait, input and approve steps). It is a small
  JSON-schema subset: `type` (`object`, `array`, `string`, `number`, `integer`, `boolean`),
  `required`, `properties`, `items` and `enum`. Every `required` key must be in `properties`.
  A failure fails the step like a parse error (`output_schema: items[2].id: expected string, got
  number`), with the same `allow_failure` rules; the step has no data. Errors name the path, never
  the value.
- Condition helpers never fail on bad input, so `when`, `loop.until` and `if` can test output
  without failing the step: `isJSON "text"` (alias `jsonValid`) is true when the text parses as
  structured output; `hasKey map "k"` is true when a map (`map[string]any` or `map[string]string`, such as `.vars`) has the key (false for other values);
  `jsonType v` returns `object`, `array`, `string`, `number`, `boolean` or `null`.
  Example: `when: '{{hasKey .steps.x.json "items"}}'`.
- `.steps.<id>.valid` is true only when the step succeeded and declares `output_format`, so its
  output parsed and passed `output_schema`. It is false for a step without `output_format`, and
  for a failed, skipped or not yet run step (the key is always present for every step, so
  conditions never fail on it). A loop can retry until it is valid (the step needs
  `allow_failure: true` so a failure does not end the run):

  ```yaml
  - id: ask
    loop:
      max: 3
      until: "{{.steps.x.valid}}"
      steps:
        - id: x
          prompt: Reply with {"n": <integer>}
          output_format: json
          output_schema: {type: object, required: [n], properties: {n: {type: integer}}}
          allow_failure: true
  ```
- `set_json` is like `set`, but the rendered value must be JSON and the var holds the structured
  value, so `{{index .vars.items 0}}` or `{{.vars.cfg.name}}` work without `fromJson`. The var
  must still be declared in `vars`. A name may not be in both `set` and `set_json`. The var's
  JSON text is also kept in the stored run's `vars`, as compact JSON with object keys sorted and
  without HTML escaping (`<` stays `<`); it can differ from the text the step printed. A later
  `set` replaces the structured value. Used as a plain value, a structured var prints in Go's
  notation (`{{.vars.cfg}}` gives `map[name:x]`); use `{{.vars.cfg | toJson}}` for JSON text.
- A step whose output failed to parse (allowed by `allow_failure`) has no data, so its `set` and
  `set_json` are not applied and the run continues. Other failed steps with `allow_failure` still
  apply `set`. Reading a field of a step that has no data (skipped, or parsing failed) in a later
  template is an error; guard it with `when` on the status.
- Templates only get copies of the data they can reach (found by analysing the template,
  including `define` blocks), so large parsed outputs cost nothing in templates that do not read
  them.
- Until a `set_json` has run, `.vars` holds plain strings and `{{index .vars "missing"}}` renders
  an empty string, as in workflows that do not use `set_json`. After a `set_json` ran, a missing
  key renders `<no value>`.
- Templates get copies of structured values: functions that modify a map or list in place
  (Sprig's `set`, `unset`, `append`, `merge`) change only the copy, never the stored data.
- Parsed data and structured vars are written in plaintext to `run.json`, like vars, and are not
  redacted. Do not use `output_format` on steps that print secrets.

## Template variables
Templates are Go `text/template` with the [Sprig](https://masterminds.github.io/sprig/) functions.

| Variable | Value |
|----------|-------|
| `{{.params.<name>}}` | Param value (after defaults). |
| `{{.vars.<name>}}` | Current value of a workflow variable (see [Variables](#variables)). |
| `{{.steps.<id>.output}}` | Combined stdout+stderr of an earlier step. |
| `{{.steps.<id>.json}}` | The parsed output of a step with `output_format: json` (see [Structured output](#structured-output)). Reading a field of a step without parsed data is an error. Like the output, it is not allowed in descriptions or `run_name`. |
| `{{.steps.<id>.status}}` | `success`, `failed` (only with `allow_failure`), `skipped`, or `pending` (not run yet, or a defer that registered and has not run yet). `waiting` only shows in the stored run. A `defer` step is `skipped` if it never registered or never got to run (store error). |
| `{{.steps.<loop-id>.iterations}}` | Number of passes the loop has made. |
| `{{.run.id}}`, `{{.run.dir}}` | Id and absolute directory (`.blueprint/runs/<id>`) of the current run. |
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
| `BLUEPRINT_RUN_ID` | Id of the current run. |
| `BLUEPRINT_RUN_DIR` | `.blueprint/runs/<run-id>` (holds `run.json`). |

An agent can read earlier results from `$BLUEPRINT_RUN_DIR/run.json` or via
`blueprint result $BLUEPRINT_RUN_ID <step>` (for inner loop steps: the latest executed result).

## Stored run (`run.json`)
```json
{ "id": "20261222-071139-930b39", "workflow": "fix-bug", "name": "fix TestFoo", "params": {"issue": "TestFoo"},
  "vars": {"attempt": "2"},
  "status": "success|failed|running", "error": "",
  "steps": [ {"id": "reproduce", "description": "...", "status": "pending|running|success|failed|skipped", "output": "...", "error": "",
              "max": 3, "iterations": [ {"index": 1, "steps": [ /* inner step results */ ]} ] } ] }
```

`vars` is omitted when the workflow declares no variables.

Params are inserted into shell commands unescaped; they are your own input, not untrusted data.
