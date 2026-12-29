---
name: blueprint-standards
description: The blueprint architecture and coding standards. Use when planning, writing or reviewing code in this repository.
user-invocable: false
---

# blueprint standards

Read `docs/ARCHITECTURE.md` and `docs/CODING_GUIDE.md` first; they are the source of truth. Checklist:

- Dependencies point inward: `cmd` → `app`/`ui`/`mcp` → `engine` → `workflow`/`store`. `engine` knows nothing of UI or MCP.
- `cmd/blueprint` has no logic; front ends call only `internal/app`.
- Small interfaces are defined where they are used (`engine.Executor`, `ui.Backend`); tests use fakes.
- Logic is free of I/O; `io.Writer`/args are passed in.
- Errors are returned (never `panic`) and wrapped with `%w`.
- Stdlib first; a new dependency, package or abstraction needs a real, current need (KISS, no speculative code).
- Tests are table-driven and cover the happy path and each error path; e2e tests live in `test/`.
- `gofmt` and `go vet` are clean (`make vet`).
- Before adding code: is the change needed, can existing code do it after a small refactor, only then the simplest new code.
- Documentation (`README.md`, `docs/`) is updated when behaviour or architecture changes.
