.PHONY: build test vet
build:
	go build -o bin/dev-flow ./cmd/dev-flow
vet:
	gofmt -l . && go vet ./...
test: vet
	go test ./...
