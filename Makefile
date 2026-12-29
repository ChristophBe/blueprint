.PHONY: build install test vet lint site site-serve
build:
	go build -o bin/blueprint ./cmd/blueprint
install:
	go install ./cmd/blueprint
vet:
	test -z "$$(gofmt -l cmd internal test)" && go vet ./...
lint:
	golangci-lint run ./...
# -race covers everything except the TUI end-to-end tests. Those drive a real
# bubbletea program, and bubbletea v1.3.11 itself races when a program issues
# tea.SetWindowTitle: Program.eventLoop -> standardRenderer.setWindowTitle
# writes to the renderer's output on the event-loop goroutine while
# standardRenderer.flush writes to it from the renderer goroutine, without a
# common lock. A minimal program whose Update returns tea.SetWindowTitle on
# every key message (no blueprint code) reproduces it under `go test -race
# -count=10`. The TUI tests still run in the plain `go test ./...`.
test: vet
	go test ./...
	go test -race ./internal/... ./cmd/...
	go test -race -skip 'TestTUI' ./test

site:
	hugo --source site --minify
site-serve:
	hugo server --source site
