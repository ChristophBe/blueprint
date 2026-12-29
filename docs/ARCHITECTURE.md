# Architecture

blueprint runs project-defined workflows (shell and AI-agent steps) and stores each step's
result so later steps, the user and AI tools can use it. Three front ends share one core.

```
  TUI (internal/ui)   CLI (cmd/blueprint)   MCP server (internal/mcp)
          \                  |                  /
                   internal/app   <- single API: Workflows, Run, Runs, Result
                         |
                   internal/engine  -- renders templates, runs steps in order
                   /      |       \
     internal/workflow  internal/executor  internal/store
     (YAML, validation) (sh -c, stdin/env) (.blueprint/runs/<id>/run.json)
```

| Package | Responsibility |
|---------|----------------|
| `cmd/blueprint` | Subcommand dispatch and exit codes (0 ok, 1 failure, 2 usage). No logic. |
| `internal/app` | Wires the pieces for one project dir; the only thing front ends call. |
| `internal/workflow` | Template types, YAML loading, validation, template functions. |
| `internal/engine` | Runs steps sequentially, renders templates, saves after every change, stops at the first failure. |
| `internal/executor` | Runs one command with `sh -c` (stdin, extra env, cancellation). |
| `internal/store` | Reads/writes runs as JSON. |
| `internal/mcp` | Exposes `list_workflows`, `run_workflow` (returns at the end or the first wait), `resume_run` (same return behaviour), `get_run`, `list_runs`, `get_result`, `list_pending`, `answer_step`. |
| `internal/ui` | One Bubble Tea session: three focusable panes (runs, steps, output) and modal overlays. `model.go` is the session, focus and background runs, `keys.go` the key bindings (one set for the handlers, the help bar and the help overlay), `palette.go`/`form.go`/`gate.go`/`overlay.go` the overlays, `view*.go` the rendering. |

## Flow of a run
1. `app.Run` loads and validates the workflow, resolves params (defaults, required, unknown keys).
2. `engine.Run` creates a run id, saves the run with all steps `pending`.
3. For each step: evaluate `when` (false → `skipped`) → mark `running` → render the template with
   params and earlier results → execute (`run` as the command, `prompt` as stdin of the `agent`
   command) → save the output and status.
4. A `wait` step renders and validates its duration (`workflow.ParseWait`, shared with load-time
   validation), shows `waiting <duration>` as its output while it sleeps (a live status line; the
   output is a plain string, and `StepResult.Kind` is only set for input/approve steps, so the TUI
   and `app` need no per-kind case) and sleeps until the time is up or the
   context ends (`defaultSleep`; `Engine.Sleep` replaces it in tests). On success the output becomes
   `waited <duration>`; a cancelled or timed-out sleep fails the step with the context error and
   the output `interrupted`.
5. A `loop` step runs its inner steps (same code path, recursively) once per pass, records each
   pass in `iterations`, and checks `until` after every pass until `max` is reached.
   A `defer` step only registers itself in the current scope (the run, or one loop iteration).
   When the scope ends, the engine runs the registered defers in reverse order:
   - on a context detached from cancellation;
   - each with its own timeout: `timeout:` on the defer, else `Engine.DeferTimeout`, else 10 minutes;
   - until `engine.WithAbort` fires (the second ctrl+c), which cuts the running defer short and
     drops all remaining ones.

   A failing defer fails the run without hiding the original error (errors are joined, also when
   a store error follows). After a store error no defers run; registered-but-unrun defers are
   marked `skipped`. The scope is passed explicitly (`scope`: registered defers, loop info and,
   inside a defer body, the shared `outcome`), so there is no hidden runner state to restore.
   Inside defers the outcome is `.run.status` / `.run.error` and the env vars
   `BLUEPRINT_RUN_STATUS` / `BLUEPRINT_RUN_ERROR` (the error is capped at 32 KiB).
   A step's `set_name` renames the run (`runner.setName`) unless the run was started with a name override.
6. `runner.execute` runs the step body through `runner.attempts`: up to `1 + retry.max` attempts, each
   under `context.WithTimeout` when the step has a `timeout` (a deadline error becomes
   `timeout after <d>`, only while the outer ctx is still live). An outer cancellation, a
   `parseError` and a `fatalError` are never retried. Between attempts it waits
   `workflow.Retry.DelayFor(n)` through `Sleep`/`defaultSleep`, clears the output and records the
   attempt in `StepResult.Attempt`, so front ends need no per-kind case. `when`, `set` and
   `set_name` are outside the loop and run once.
7. A failing step stops the run (`failed`, later steps stay `pending`) unless it has
   `allow_failure`. The run is always returned and stored.
8. When the context is cancelled (ctrl+c, TUI cancel) the run ends as `stopped`, not `failed`, and
   its defers do not run, see "Stop and resume".

## Stop and resume
The save point is the snapshot every step already writes to `run.json` (steps, `vars`, `var_data`,
name), so there is no extra storage. A run is *resumable* (`store.Run.Resumable`) when it is
`stopped`, `failed` or stale (its process died); a finished run and a run that is alive elsewhere
are not.

- **Stop.** If the cancellation ends the run (every error is a kill or `context.Canceled` and the
  context is done; a real failure next to a kill is a failure), `engine.Run` stores it as `stopped`
  and skips the defers, leaving them `pending`. A top-level step with `allow_failure` that was cut
  off is stored as `pending` again, so a resume runs it instead of keeping it as an allowed failure: in `develop` the cleanup defer would remove the worktree the resume needs. A second
  ctrl+c is still handled by `engine.WithAbort`, but only matters for defers that run after a
  failure. Defers inside a loop iteration or parallel branch still unwind with their own scope.
- **Resume.** `Engine.Resume` (via `App.Resume`, `blueprint resume`, the TUI `R` key and the MCP tool
  `resume_run`) continues the stored run under the same id, keeping vars, `var_data` and the name.
  It claims the run with `Store.Lock`, re-reads it under the claim and saves it as `running`, then
  releases the claim: the claim is a short critical section (a lock file, taken over by renaming
  it away once it is 30s old), and the `running` state keeps a second resume out for the rest of
  the run. A resume is refused, and changes nothing, for:
  - a run that is finished or alive elsewhere (not resumable);
  - a run whose defers already ran (a `defer` step that failed on its own has unwound the run and
    undone what the finished steps made; only a `stopped` run keeps its defers pending);
  - a workflow that changed since the run started (`Run.Def` is a hash of the steps, nested ones
    included, and of the params, vars, `run_name` and agent);
  - a run without `Def`, stored by an older version: it cannot be checked against the workflow, so
    the message says to start a new run (there is no migration and no force flag; mention it in the
    release notes);
  - a child run (`Run.Parent`): resume its parent, which runs the call step again.

  A resume stores a new `Run.Owner`; `runner.save` compares it with the stored one, so an engine that
  was only paused (stale means no heartbeat for 60s, not dead) stops instead of overwriting the
  resumed run. Every run gets an owner when it starts. The save takes the same lock file as the claim
  and compares the owner under it, so a save lands either before the claim or sees the new owner; it
  costs a lock file and a read of run.json per save, the price of a guard that cannot be overtaken. The
  saves of one run are serialized in the engine, so the lock is only contended by a claim; a save that
  finds it taken waits (through the `Sleep` hook, backing off, for longer than the 30s a claim left by a
  crashed process lives, and not once the run is stopped). A first save has no run directory to claim
  and is written without it; `Lock` creates nothing and refuses an id that is not a plain name. A
  `run.json` that cannot be parsed fails the save: its owner is unknown and the file is replaced
  atomically (temp file and rename), so it is not overwritten.

  The taken-over engine stops: the heartbeat (`Store.Beat`, which fails with `store.ErrTakenOver` for a
  run it does not own) cancels the running step as soon as it notices, within one heartbeat, and a save
  that is refused does the same. No defers run (they would tear down what the resumed run uses), no
  status write, no `OnUpdate`. This holds when the takeover is found in a step, while the defers
  unwind or in the final save. `Run` and `Resume` return the stored run of the resume (not their stale
  copy) and an error that wraps `store.ErrTakenOver` and names the run; callers show it like any run
  error. Until the heartbeat or a save notices, a paused engine that woke up keeps its step running and
  its beat refreshes nothing of the resumed run (`Beat` touches only for the owner).
  Nothing cleans up a stopped run that is never resumed: its resources stay until removed by
  hand. Granularity is
  the top-level step: steps that are `success` or `skipped` (or failed with `allow_failure`) are
  kept; the first unfinished step and everything after it run again from their start, including a
  cut-off `loop`, `parallel` or `call` step (the call starts a new child run; the old, stopped
  child stays in the store as an orphan: it cannot be resumed on its own, and it is not cleaned up). Defer steps are registered again, so the cleanup still runs at the end. A
  `waiting` gate asks its question again; an old answer is cleared.
- Re-run steps run twice, so they should be idempotent (see `docs/TEMPLATES.md`).

## Human gates (`input` / `approve`)
A gate renders its question, saves the step as `waiting` (with `kind`, `question`, `default`) and
polls for an answer. Answers are files, `.blueprint/runs/<run>/answers/<step>.json`, written
atomically by `app.Answer` (via `store.PutAnswer`) and consumed by the engine (`store.TakeAnswer`), so
the TUI, `blueprint answer` in another terminal and the MCP server all use the same path. A stale
answer is cleared when the question is asked; cancelling the run ends the wait and stops the run.
A run whose process died is stale; it can be resumed, which asks the question again.

## Calling workflows (`call`)
A `call` step runs the target through a fresh `Engine.Run` (the `Resolver` looks it up among the
loaded workflows), so the child is a separate stored run. The child's id is published on the
parent's `StepResult.Call` as soon as the child saves its first snapshot; the parent's `OnUpdate`
is not passed down, so a consumer only sees snapshots of the run it started. The child's gates are
listed by `App.Pending` like any running run, and copied to the call step as `CallGate` (nested
calls pass it up level by level, see `store.Run.Gate`), so the TUI answers it on the child run.
Static checks (`workflow.ValidateCalls`, run by `Load`) reject unknown targets and cycles;
`maxCallDepth` and the call budget shared by the whole call tree (`MaxCallsPerTree`, overridable
per engine with `Engine.CallLimit` in tests) are the runtime backstops; how an orchestrator is sized
against the cap is in [TEMPLATES.md](TEMPLATES.md). With `retry`, each attempt starts a fresh child run (earlier children stay
stored, `StepResult.Call` points to the latest) and counts against the budget; a `timeout`
cancels the child through the derived context. A child records its caller in `Run.Parent`; if the parent's process dies the
child is left as stored (nothing stops it). Resuming the parent runs the call step again as a new
child; the old child is not continued.

## The TUI session
Each started workflow runs in its own goroutine and streams run snapshots over a channel; every
snapshot is a message tagged with the run's key, so several runs can be live at once while one is
shown. Stored runs of earlier sessions are loaded read-only. Quitting cancels all live runs, after a
confirmation. Snapshots are sent through `dropOldestSender`, so the engine never blocks on a slow UI.

Keys go to the top overlay if there is one, else to the focused pane (see `docs/TUI.md`). Whether a
question is answered is derived from its identity (`runView.gateID` vs `answered`), so it survives
dropped snapshots; the gate dock opens and closes by itself from the selected run's state
(`Model.syncGate`). `View()` is always exactly `height` lines of at most `width` cells.

## Design rules
- `engine` depends only on small interfaces (`Executor`, `Saver`); `ui` only on `Backend`. Tests use fakes.
- AI tools talk to blueprint via MCP or the CLI, and blueprint talks to AI tools by running their CLI.
  Agents need no special integration: an AI step is just a command.
- No branching or plugins. Loops, `parallel` blocks and `call` steps exist because real workflows
  need them; add anything further only when a real workflow needs it.
