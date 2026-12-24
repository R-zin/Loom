.PHONY: all build test lint fmt env up smoke down
all: lint test build

build:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...

test:
	go test -race ./...

lint:
	golangci-lint run

fmt:
	golangci-lint fmt

# Secrets for docker compose. An existing .env is never overwritten: it holds
# the key that decrypts the vault.
env: .env
.env:
	umask 077; { \
	  echo "LOOM_MASTER_KEYS=k1:$$(openssl rand -base64 32)"; \
	  echo "LOOM_ADMIN_TOKEN=$$(openssl rand -hex 24)"; \
	  echo "POSTGRES_PASSWORD=$$(openssl rand -hex 16)"; } > .env

up: env
	docker compose up --build --wait

smoke:
	./deploy/smoke.sh

down:
	docker compose down
