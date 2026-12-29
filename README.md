<p align="center"><img src="branding/logo-wordmark.svg" alt="Blueprint" height="64"></p>

# Blueprint

Define fixed workflows per project that mix AI CLI tools (e.g. `claude -p`) with ordinary
commands. Step results are stored and can feed later steps. Use them from a TUI, the CLI,
or let an AI tool drive them over MCP.

> **Renamed from dev-flow.** To migrate: `mv .dev-flow .blueprint`, rename `DEV_FLOW_*` environment
> variables to `BLUEPRINT_*`, and rename the `dev-flow-*` skills to `blueprint-*`.

## Workflow templates

Put YAML files in `.blueprint/workflows/`:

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

- A step has exactly one of:
  - `run` (shell), `prompt` (agent) or `loop` (repeat inner steps);
  - `input` (ask a human for text) or `approve` (ask a human to approve or reject, see
    [human gates](docs/TEMPLATES.md#human-gates));
  - `wait` (sleep, to pace polling loops, see [wait](docs/TEMPLATES.md#wait));
  - `parallel` (run steps, or called workflows, concurrently, see [parallel](docs/TEMPLATES.md#parallel)).
- `output_format: json` on a `run`, `prompt` or `call` step parses its output into
  `{{.steps.<id>.json.<field>}}`, and `set_json` stores structured vars (see
  [structured output](docs/TEMPLATES.md#structured-output)).
- `when:` skips a step, `allow_failure: true` lets the run continue after a failure, and
  `timeout: 5m` and `retry: {max, delay, backoff}` limit and repeat a `run`, `prompt` or `call` step
  (see [retry and timeout](docs/TEMPLATES.md#retry-and-timeout)), and
  `loop: {max, until}` repeats steps until a result or counter condition is met
  (see [template reference](docs/TEMPLATES.md#loops)).
- `defer: {steps}` registers cleanup steps that run LIFO when the workflow (or loop iteration)
  ends, even after a failure (see [template reference](docs/TEMPLATES.md#defer)).
- `vars: {name: default}` declares run-scoped variables; a step's `set: {name: "{{...}}"}` updates them
  after it succeeds, and templates read `{{.vars.name}}` (see [template reference](docs/TEMPLATES.md#variables)).
- Templates are Go templates with the [Sprig](https://masterminds.github.io/sprig/) function library, as in Helm:
  `{{.params.x}}`, `{{.steps.<id>.output | trim}}`, `{{.params.mode | default "fast" | quote}}`,
  `{{required "issue is needed" .params.issue}}`, `{{- ... -}}` whitespace trimming. Template syntax is checked when the workflow loads.
  Step data: `{{.steps.<id>.output}}`, `{{.steps.<id>.status}}`.
  Step ids use letters, digits, `_`. Params are inserted as-is into shell commands: they are your own input.
- Steps run in order; the first failure (without `allow_failure`) stops the run.
- Steps get `BLUEPRINT_RUN_ID` and `BLUEPRINT_RUN_DIR` in their environment.
- `call: other-workflow` (with `with: {param: value}`) runs another workflow as a separate run
  and uses its last output; see [calling workflows](docs/TEMPLATES.md#calling-workflows).
  A gate (`input`/`approve`) in a called workflow is answered in the TUI like any other.
  **Security:** `with` values are inserted into the child's shell commands as-is, so step output
  passed through `with` can inject shell code; see the docs.

Results are stored in `.blueprint/runs/<run-id>/run.json` (add `.blueprint/runs/` to your `.gitignore`).

Details: [template reference](docs/TEMPLATES.md) · [architecture](docs/ARCHITECTURE.md).

## Usage

```
make build
./bin/blueprint                       # interactive TUI session (see below)
./bin/blueprint list [--json]
./bin/blueprint run fix-bug -p issue=TestFoo [--json] [--quiet]
./bin/blueprint runs [--json]
./bin/blueprint resume <run-id> [--json] [--quiet]   # continue a stopped, failed or dead run (refusals: see below)
./bin/blueprint result <run-id> [step]   # raw stored output (default: last step)
./bin/blueprint pending [--json]      # steps waiting for a human answer
./bin/blueprint answer <run-id> <step> [text...] [--reject]   # answer an input/approve step
./bin/blueprint mcp                   # MCP server on stdio
```

Exit codes: 0 ok, 1 a step or runtime failed (or the run was stopped), 2 usage error.

ctrl+c (or `x` in the TUI) **stops** a run: its status is `stopped`, its defers do not run (so
the `develop` worktree stays) and every step keeps its saved result. `blueprint resume <run-id>`
continues a `stopped` or dead run, or a `failed` one whose defers have not run, under the same id:
finished steps are kept, the first unfinished step and the ones after it run again. Steps should
therefore be safe to run twice. A resume is refused, and changes nothing, for:

- a finished or live run;
- a run whose defers already ran;
- a workflow edited since the run started;
- a run stored by an older version, without a workflow fingerprint (start a new run);
- a child run (resume its parent).

Nothing cleans up a stopped run: resume it, or remove its resources
by hand (for `develop`: `git worktree remove --force <worktree>`).

`run` reports progress on **stderr** while it works: `▶ step`, the step's output
line by line (`  step │ …`) and `✓ step (1.2s)` when it ends. stdout carries only
the final summary (or the JSON), so piping stdout is unchanged. The progress is
printed whether or not stderr is a terminal, so CI logs show it too (use
`--quiet`/`-q` there); `--json` turns it off as well. Step output is shown as
the command prints it, so do not print secrets; the answers of `input` and
`approve` steps are never echoed. Control characters in step output (escape
sequences, carriage returns, ...) are removed before it is shown, except tab and
newline, so a step cannot drive your terminal; the stored output is unchanged.
`input`/`approve` steps show only their end line (`✓ ask`), without `▶` or a
duration, since their time is the wait for you. Their questions are announced on
stderr when they start waiting (also with `--quiet`). Progress is written by a
background goroutine, so a slow stderr (e.g. a full pipe to a log collector)
does not stall the command; if stderr is stuck, `run` waits for it before it
exits. Runs stored by older versions have no step times and show no durations.

### The TUI

One session to start workflows and follow several runs, like Claude Code. The
terminal window title shows the selected run (and that a run waits for an
answer). On a terminal the previous title is saved on start and restored on exit
(xterm title stack); terminals without one, such as macOS Terminal.app, keep the
last title blueprint set after exit. Nothing is written when the output is not a
terminal.

```
▶ runs          │  steps · ⇣ following   │  output: check · ⇣ following
> ● heal  21:48 │heal  running  r1       │…live output of the selected
  ✓ flow  20:48 │> ● retry  ↻ 2/5        │  step, scrollable…
  ✗ failing     │    ✓ attempt           │
                │    ● check             │
● running · 1/3 steps · 12s              ⚠ 1 run needs answer
↑/k up • ↓/j down • / filter runs • s status • r rerun • R resume • x cancel • ? help
```

Three panes (runs, steps, output) and one focus: `tab` / `shift+tab` (or `h`/`l`, `←`/`→`) move
it, the focused pane is marked `▶` and the help bar shows its keys. `?` lists every key.
Overlays (workflow palette, param form, gate, help, confirmations) are modal; `esc` closes them.
Narrow terminals show runs | detail below 100 columns and one pane at a time below 60.

- `n` (or `/` outside the runs pane) opens the workflow palette: type to filter, `enter` selects. A
  workflow with params opens a form with all of them (`*` = required, defaults shown); `tab`
  moves, `ctrl+s` runs, `esc` goes back to the palette.
- The run starts in the background and is selected. Start more workflows at any time; runs of
  earlier sessions are listed too (read-only). `r` reruns one with its params prefilled, `/` in the
  runs pane filters by name or status, `s` cycles the status filter.
- The output pane scrolls (`j`/`k`, `pgup`/`pgdn`, `g`/`G`, mouse wheel) and follows the live step;
  `f` follows again, `enter` shows it full screen, `space` collapses a loop in the steps pane.
- When a run waits for an `input`/`approve` step it shows `?` and a gate dock opens with the
  question (scrollable) and an answer box: `enter`/`ctrl+s` sends, `alt+enter` adds a line, an empty
  answer takes the default. For `approve` press `a` to approve or `r` to reject with feedback.
  `esc` closes the dock (the run keeps waiting), `a` reopens it, `]`/`[` jump between waiting runs.
- `x` cancels the selected run and `ctrl+c`/`q` quits, both after a confirmation while runs are live.
- `blueprint run` prints the question and the `blueprint answer ...` command to stderr; answer from
  another terminal (or let a script do it). There are no timeouts: cancel with `x` / `ctrl+c`.

See [docs/TUI.md](docs/TUI.md) for the flows and the full key table.

### Let Claude Code use it

See [docs/MCP.md](docs/MCP.md) for the full guide.

```
claude mcp add blueprint -- /path/to/blueprint mcp
```
Tools: `list_workflows`, `run_workflow`, `resume_run`, `get_run`, `list_runs`, `get_result`, `list_pending`, `answer_step`.
`run_workflow` returns when the run has finished **or a step waits for a human answer**; the run
continues in the background (poll with `get_run`). A failed run is returned as data (`status: failed`,
`error`) so the AI can read what went wrong. Note that `answer_step` lets the AI approve gates:
instruct it to relay the question to you instead.

## Bundled workflows

| Workflow | What it does |
|----------|--------------|
| `develop` | Takes a `prompt`, plans it, creates a feature branch in a separate git worktree, implements it, runs `make test` (fixing failures, 3 rounds), reviews the diff with a code, a test and an architecture reviewer in parallel, all answering in JSON (the architecture reviewer enforces `docs/ARCHITECTURE.md` and `docs/CODING_GUIDE.md`; fixing findings, 3 rounds), simplifies the result with `/simplify`, runs the tests again, pushes (while the PR text is written in parallel) and opens a PR against `main` with `gh`, waits for the GitHub Actions checks of the PR (fixing failures, 3 rounds, then asks for a hint), and removes the worktree when it is done (kept after a failure). Every commit has a Conventional Commits message written from its diff (by the `develop-commit` workflow, which `develop` and its phases call), and the run is renamed to a few words that name the change once the plan is approved. `develop` itself only sets up (preflight, naming, branch, worktree, implement) and calls the phases as sub-workflows: `develop-plan`, `develop-review`, `develop-test`, `develop-publish` and `develop-ci`, each of which can also be run on its own. Network and agent steps are retried with a backoff and have timeouts, and each phase ends with a check (a commit exists, the tree is clean, the branch is on origin, the PR exists); `gh pr create` is idempotent, so a retry never opens a second PR. |
| `develop-issues` | Orchestrator: lists the open GitHub issues (optionally of a `milestone` and/or `label`, more terms with `search`, at most 50) and runs `develop` for each, one PR per issue. A failed issue does not stop the others; the last step reports which issues got a PR. Needs `gh` (logged in), `claude` and `git`; the plan approval and other gates are answered on the child runs. |
| `develop-commit` | Helper called for every commit: writes a Conventional Commits message from the staged diff and commits. |

The agent steps of `develop` run Claude skills: the repo-owned `blueprint-plan`, `blueprint-implement`, `blueprint-arch-review`, `blueprint-pr-body` and `blueprint-standards` (in `.claude/skills/`, they must exist on the base branch) and the built-in `/code-review` and `/simplify`.

`develop` needs `git`, `gh` (logged in) and `claude` on the `PATH`. The agent may edit files and run `git`, `go`
and `make` in the worktree; planning, review and PR text use a read-only agent. Tests must pass before anything is
pushed; an unapproved review does not block the PR but is stated in its description. If a run fails before the PR,
the worktree is kept and the failing step prints how to remove it. Base branch and test command are params (`-p base=main`, `-p test_cmd="make test"`, these are the defaults).
A `preflight` step checks the tools, the `gh` login and the base branch first, runs are named after the prompt,
and the branch is created from `origin/<base>`.

```
./bin/blueprint run develop -p "prompt=Add a --version flag"     # or /develop in the TUI
./bin/blueprint result <run-id>                                  # prints the PR URL
```

## Development

```
make test    # gofmt, vet, unit + e2e tests (also run by GitHub Actions)
make lint    # golangci-lint, default linters (also run by GitHub Actions)
```

The e2e tests in `test/` run the real binary, one file per feature: params and names, `call`, gates
(`pending`/`answer`), `resume` and stop, structured output, timeout/retry/backoff, defer in loops, vars
and `when`, the CLI output and exit codes, plus parallel, wait, MCP and the TUI. They use shell steps
only (no `claude`, `gh` or network). A new test starts from `projectWith` + `runJSON` (`test/e2e_test.go`);
a run that must stay alive (gates, ctrl+c) uses `startBg` and `waitFor` (`test/helpers_test.go`).

GitHub Actions (`.github/workflows/`) runs `make test` and `golangci-lint` on every push to `main` and every pull request.

Layout (see [coding guide](docs/CODING_GUIDE.md)):

| Path | Responsibility |
|------|----------------|
| `cmd/blueprint` | arg dispatch, exit codes |
| `internal/app` | the one API used by CLI, MCP and TUI |
| `internal/workflow` | template types, YAML loading, validation |
| `internal/engine` | run steps in order, render templates, save results |
| `internal/executor` | run shell commands |
| `internal/store` | JSON run storage |
| `internal/mcp` | MCP server |
| `internal/ui` | Bubble Tea TUI |
| `test` | end-to-end tests |
