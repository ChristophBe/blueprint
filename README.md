# dev-flow

Minimal Go TUI (Bubble Tea): a greeting with a counter.

```
make build && ./bin/dev-flow -name Ada
```
Keys: `↑/k` increment, `↓/j` decrement (not below 0), `q` quit.

Exit codes: 0 ok, 1 runtime error, 2 usage error.

```
make test    # gofmt, vet, unit + e2e tests
```

Layout: `cmd/dev-flow` (entry), `internal/ui` (model), `test` (e2e), `docs` ([coding guide](docs/CODING_GUIDE.md)).
