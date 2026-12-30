.PHONY: all build test test-web skill docs docs-preview lint fmt env up smoke down
all: lint test build

build:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...

test:
	go test -race ./...

# The console, the website and the documentation, in a browser. This needs
# Node 22, and once:
#   cd test/web && npm ci && npx playwright install chromium
test-web: build docs
	node --test internal/console/*_test.mjs test/web/*_test.mjs

# The skill for coding agents, as the website offers it. Run this after a change.
skill:
	go test ./test/e2e -run TestSkillDownload -update

# The documentation, into docs/public. docs-preview shows it at
# http://localhost:1313/Loom/ while you write.
HUGO = CGO_ENABLED=0 go run github.com/gohugoio/hugo@v0.173.2
docs:
	$(HUGO) --source docs --cleanDestinationDir --panicOnWarning

docs-preview:
	$(HUGO) server --source docs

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
