.PHONY: all build test lint fmt
all: lint test build

build:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...

test:
	go test -race ./...

lint:
	golangci-lint run

fmt:
	golangci-lint fmt
