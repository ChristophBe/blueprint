.PHONY: build test vet
build:
	go build -o bin/dev-flow ./cmd/dev-flow
vet:
	gofmt -l . && go vet ./...
# -race covers the packages with our own concurrency (streamed output, locking,
# snapshot delivery). ./test drives a real bubbletea program, whose renderer
# races with tea.SetWindowTitle inside the library, so it runs without -race.
test: vet
	go test ./...
	go test -race ./internal/... ./cmd/...
