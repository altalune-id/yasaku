.PHONY: help build test test-race test-cover vet fmt check generate templ-normalize templ-normalize-check buf migrate docker clean install-tools lint dev test-integration test-all comment-check comment-list ui-vendor ui-verify ui-vendor-check mcp-ui-vendor mcp-ui-dev mcp-ui-preview

GO      ?= go
BIN     := bin/yasaku
INTEGRATION_TIMEOUT  ?= 30m
VERSION := $(shell cat version/VERSION 2>/dev/null || echo dev)
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD   := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X altalune.id/yasaku/version.Version=$(VERSION) \
	-X altalune.id/yasaku/version.Commit=$(COMMIT) \
	-X altalune.id/yasaku/version.BuildTime=$(BUILD)

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-16s %s\n", $$1, $$2}'

build: generate ## Build the yasaku binary into bin/
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/yasaku

test: ## Run unit tests (fast; no external services)
	$(GO) test ./...

test-race: ## Run unit tests with -race
	$(GO) test -race -timeout 20m ./...

test-cover: ## Run tests with coverage report
	$(GO) test -cover ./...

test-integration: ## Run integration tests. Uses TEST_PG_DSN if set, else spins ephemeral Postgres via testcontainers (docker or podman socket required).
	@if [ -n "$$TEST_PG_DSN" ]; then \
		echo "→ using TEST_PG_DSN=$$TEST_PG_DSN (-p 1: packages share one cluster)"; \
	else \
		echo "→ TEST_PG_DSN unset — testcontainers will spin ephemeral Postgres (needs docker/podman socket)"; \
	fi
	@# NOTE: -p 1 under a shared TEST_PG_DSN — parallel packages racing CREATE/DROP ROLE on one
	@# cluster fail cleanup with "tuple concurrently updated". Own-container runs have no such contention.
	$(GO) test -race -tags integration -timeout $(INTEGRATION_TIMEOUT) \
		$$([ -n "$$TEST_PG_DSN" ] && echo -p 1) ./...

test-all: test test-integration ## Unit + integration

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## gofmt -w
	gofmt -w .

check: fmt vet templ-normalize test-race ## fmt + vet + race tests — pre-commit gate

generate: ## Regenerate templ + buf outputs (pnpm-managed buf, go-tool templ)
	$(GO) tool templ generate -path .
	@bash scripts/templ-normalize.sh
	@if command -v pnpm >/dev/null 2>&1; then \
		pnpm exec buf generate; \
	else \
		echo "WARN: pnpm not on PATH — falling back to \`go tool buf generate\`. Install pnpm for reproducible plugin versions."; \
		$(GO) tool buf generate; \
	fi

templ-normalize: ## Pin generated templ FileName paths to repo-root-relative form
	@bash scripts/templ-normalize.sh

templ-normalize-check: ## Fail if any generated templ FileName is not root-relative (CI check)
	@bash scripts/templ-normalize.sh --check

UI_TEMPL_SRC := $(shell find internal/web -name '*.templ')

internal/web/static/.vendor-stamp: scripts/ui-vendor.sh
	bash scripts/ui-vendor.sh
	@touch $@

UI_CSS_SRC := $(wildcard internal/web/ui/*.css) $(filter-out %_test.go,$(wildcard internal/web/*.go)) $(shell find internal/web/templates -name '*.go' -not -name '*_test.go') $(filter-out %.min.js,$(wildcard internal/web/static/*.js))

internal/web/static/app.css: internal/web/static/.vendor-stamp $(UI_CSS_SRC) $(UI_TEMPL_SRC)
	bash scripts/ui-vendor.sh --css-only

ui-vendor: internal/web/static/app.css ## Download the SHA-256 pinned static assets and compile app.css

ui-verify: ## Check the committed static assets against their pinned digests (no network)
	bash scripts/ui-vendor.sh --verify

ui-vendor-check: ## Fail if the committed static assets drift from the pinned sources (CI check)
	bash scripts/ui-vendor.sh --force
	@git diff --exit-code -- internal/web/static/ internal/web/ui/ || { echo "internal/web/static/ or internal/web/ui/ is stale — run \`make ui-vendor\` and commit the result."; exit 1; }

mcp-ui-vendor: ## Re-download the SHA-256 pinned MCP Apps assets into internal/mcp/ui/assets and mcp/testdata
	bash scripts/mcp-ui-vendor.sh

mcp-ui-dev: ## Assemble the MCP Apps bundle to bin/bundle.html for local layout checks
	@mkdir -p bin
	@YASAKU_UI_DUMP=$(CURDIR)/bin/bundle.html $(GO) test ./internal/mcp/ui/ -run TestDumpBundle -count=1 >/dev/null
	@echo "wrote bin/bundle.html — open it to check layout (the bridge will not connect outside a host)"

mcp-ui-preview: ## Render every MCP view against its fixture to bin/preview.html
	@mkdir -p bin
	@YASAKU_UI_PREVIEW=$(CURDIR)/bin/preview.html $(GO) test ./internal/mcp/ui/ -run TestDumpPreview -count=1 >/dev/null
	@echo "wrote bin/preview.html — open it to see every view rendered"

config-examples: ## Regenerate .env.example and config.example.yaml from config struct tags
	$(GO) tool gen-config-example
	$(GO) tool gen-config-example --format=yaml

config-examples-check: ## Fail if .env.example or config.example.yaml is stale (CI check)
	$(GO) tool gen-config-example --check
	$(GO) tool gen-config-example --format=yaml --check

tenant-tables: ## Regenerate schema/tenant_tables_gen.go from RLS migrations
	$(GO) tool gen-tenant-tables

comment-check: ## Fail on any comment that breaks the repo comment discipline (CI check)
	$(GO) tool comment-lint .

comment-list: ## List comment-discipline violations without failing
	@$(GO) tool comment-lint -list .

i18n-check: ## Verify every d.Tr key in .templ files has a translation in every locale (CI check)
	$(GO) tool i18n-lint -check

i18n-diff: ## List all d.Tr/d.TrN keys used in templates
	@grep -hoE 'd\.Tr[N]?\("[^"]+"' internal/web/templates/*.templ | sed -E 's/^d\.Tr[N]?\("([^"]*)"$$/\1/' | sort -u

icons-sync: ## Refresh vendored Lucide SVGs in internal/web/icons/svg from upstream main.
	@dir=internal/web/icons/svg; \
	for f in $$dir/*.svg; do \
		name=$$(basename $$f .svg); \
		curl -fsSL -o $$f "https://raw.githubusercontent.com/lucide-icons/lucide/main/icons/$$name.svg" && echo "  ok $$name" || echo "  FAIL $$name"; \
	done

icons-add: ## Add a Lucide icon: make icons-add NAME=trash-2
	@test -n "$(NAME)" || (echo "usage: make icons-add NAME=<lucide-name>" && exit 1)
	@curl -fsSL -o internal/web/icons/svg/$(NAME).svg "https://raw.githubusercontent.com/lucide-icons/lucide/main/icons/$(NAME).svg" && echo "  added $(NAME)"

migrate: ## Run pending migrations against the configured DB
	$(GO) run ./cmd/yasaku migrate up

docker: ## Build the docker image
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD) -t yasaku:dev .

compose-up: ## Start the local dev stack from compose.dev.yaml
	@mkdir -p docker/data/pg
	@if command -v docker >/dev/null 2>&1; then docker compose -f compose.dev.yaml up -d --build; \
	elif command -v podman-compose >/dev/null 2>&1; then podman-compose -f compose.dev.yaml up -d --build; \
	else echo "neither docker nor podman-compose found"; exit 1; fi

compose-down: ## Stop and remove the local dev stack (keeps volumes)
	@if command -v docker >/dev/null 2>&1; then docker compose -f compose.dev.yaml down; \
	elif command -v podman-compose >/dev/null 2>&1; then podman-compose -f compose.dev.yaml down; fi

compose-logs: ## Tail logs from the local dev stack
	@if command -v docker >/dev/null 2>&1; then docker compose -f compose.dev.yaml logs -f --tail=100; \
	elif command -v podman-compose >/dev/null 2>&1; then podman-compose -f compose.dev.yaml logs -f --tail=100; fi

compose-nuke: ## Stop the stack AND wipe the bind-mounted postgres and nats data
	@if command -v docker >/dev/null 2>&1; then docker compose -f compose.dev.yaml down -v; \
	elif command -v podman-compose >/dev/null 2>&1; then podman-compose -f compose.dev.yaml down -v; fi
	rm -rf docker/data/pg docker/data/nats

install-tools: ## Install pinned developer tools (pnpm devDeps + go tool templ)
	@if command -v pnpm >/dev/null 2>&1; then pnpm install --frozen-lockfile; \
	else echo "pnpm not installed — install Node 24 + pnpm 11, then rerun."; exit 1; fi

lint: ## Run golangci-lint if present; else fall back to go vet
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; \
	else echo "golangci-lint not installed; running go vet instead"; $(GO) vet ./...; fi

dev: ui-vendor build ## Rebuild + run the server (defaults to serve)
	$(BIN) serve

clean: ## Remove build artifacts + generated code
	rm -rf bin/ dist/ gen/
	find . -name '*_templ.go' -delete
