# MCP server

Blueprint is built to be used by AI tools as well as by people. `blueprint mcp` starts a
[Model Context Protocol](https://modelcontextprotocol.io) server on stdio, so an assistant such as
Claude Code can list your workflows, start them, follow their runs and hand questions to you. The
assistant triggers your fixed process instead of improvising the steps.

## Set up

Add the server to your AI tool. For Claude Code:

```sh
claude mcp add blueprint -- /path/to/blueprint mcp
```

Any other MCP client needs the same command: run `/path/to/blueprint mcp` over stdio.

```json
{ "mcpServers": { "blueprint": { "command": "/path/to/blueprint", "args": ["mcp"] } } }
```

The server uses the directory it is started in as the project, so it finds the workflows in
`.blueprint/workflows/` and stores runs in `.blueprint/runs/`, exactly like the CLI and the TUI.
Start it from your project directory.

## Tools

| Tool | Input | What it does |
|------|-------|--------------|
| `list_workflows` | none | Lists the project's workflows with their params. |
| `run_workflow` | `workflow`, `params`, `name` (optional) | Starts a workflow and returns its run. |
| `resume_run` | `run_id` | Continues a stopped or stale run, or a failed one whose defers have not run, from its saved steps. Refused for a changed workflow, a run without a fingerprint (start a new run) and a child run. |
| `get_run` | `run_id` | Returns one run with the result of every step. |
| `list_runs` | none | Lists stored runs, newest first. |
| `get_result` | `run_id`, `step` (optional) | Returns the stored output of a step (default: the last one), plus its parsed `data` when the step has `output_format: json`. |
| `list_pending` | none | Lists steps that wait for a human answer. |
| `answer_step` | `run_id`, `step`, `text`, `reject` | Answers a waiting `input` or `approve` step. |

`name` gives a run a label so runs of the same workflow can be told apart, like `--name` on the CLI
(see [names and descriptions](TEMPLATES.md#names-and-descriptions)).

## How a run goes

`run_workflow` and `resume_run` return as soon as the run has **finished** or a step is **waiting
for a human answer**. The run keeps going in the background while the server is running, so the
assistant follows it with `get_run`.

```mermaid
sequenceDiagram
  participant AI as AI tool
  participant B as blueprint mcp
  participant You
  AI->>B: run_workflow
  B-->>AI: running, a step is waiting
  AI->>B: list_pending
  B-->>AI: the question
  AI->>You: relays the question
  You-->>AI: your answer
  AI->>B: answer_step
  AI->>B: get_run
  B-->>AI: success, with every step result
```

- A **failed** run is returned as data (`status: failed` with the `error`), not as a protocol
  error, so the assistant can read what went wrong and decide to fix the input or call `resume_run`.
- Runs only continue while the server process is alive. If the AI tool shuts the server down, its
  running runs stop with it; continue them with `resume_run`, `blueprint resume` or `R` in the
  [TUI](TUI.md).
- Everything the assistant starts is a normal stored run. Open the TUI in another terminal to
  watch it, answer its gates or stop it.

## Human gates and safety

`approve` and `input` steps are how a person stays in control of a workflow (see
[human gates](TEMPLATES.md#human-gates)). Over MCP they appear in `list_pending`, and `answer_step`
answers them. Because `answer_step` can approve a gate, tell the assistant to relay the question
to you and answer only with your reply. For example, add this to your project instructions:

```text
When a blueprint run waits for an answer, show me the question and wait for my reply.
Call answer_step only with what I said. Never approve or reject a gate on your own.
```

The tool description says the same, but an explicit instruction makes it reliable.

## Tips

- Write workflows the assistant can use blindly: give params a `default`, a clear `description`, and
  end the workflow with a step whose output is the answer to hand back (`get_result` returns the
  last step by default).
- Use `output_format: json` for results the assistant should act on. It then gets `data` next to the
  raw `output` (see [structured output](TEMPLATES.md#structured-output)).
- Keep irreversible steps behind an `approve` gate. The assistant may run the workflow, but a
  person signs off.
