# Coding Guide

Follows [golang-standards/project-layout](https://github.com/golang-standards/project-layout). KISS first.

## Layout
- `cmd/<app>/` – thin `main`: parse flags, wire, run. No logic.
- `internal/` – all application code (private by default). No `pkg/` unless external code needs it.
- `test/` – end-to-end tests. Unit tests sit next to the code (`*_test.go`).
- Dependencies point inward: `cmd` → `app`/`ui`/`mcp` → `engine` → `workflow`/`store`. `engine` knows nothing of UI or MCP.
- Define small interfaces where they are used (e.g. `engine.Executor`, `ui.Backend`) so tests use fakes.
- `docs/` – documentation. Add a new top-level folder only when a file needs it.

## Rules
- `gofmt` and `go vet` must be clean (`make vet`).
- Keep models/logic free of I/O; pass `io.Writer`/args in so they are testable.
- Return errors, don't panic. Wrap with `%w`; expose sentinel errors only if callers check them.
- Prefer the stdlib; add a dependency only when it clearly pays off.
- Small functions, small interfaces, no speculative abstractions.

## Enforced by `internal/arch`
`go test ./internal/arch` analyses the source and fails on: imports outside the layer table, exported
functions that accept `*os.File`/`*exec.Cmd`/`*http.Client`/`*sql.DB` (accept interfaces), exported
functions that return one of our own interfaces (return structs), interfaces with more than 5 methods,
unused unexported interfaces, interfaces declared in provider packages (`executor`, `store`,
`workflow`, `app`), and `panic`. A new package must be added to `allowedImports` there.

## Tests
- Table-driven; cover the happy path and each error path.
- Unit tests for logic, e2e for the full flow and the built binary.

## Before changing code
1. Is the change needed at all?
2. Can the existing code do it after a small refactor?
3. Only then add new code, and the simplest that works.
