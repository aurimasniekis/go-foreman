SHELL := /bin/bash
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO ?= go
GOLANGCI := $(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
COMMANDS := $(notdir $(wildcard cmd/*))

.PHONY: all build test race test-docker image-claude lint gen check

all: check build

build:
	@for c in $(COMMANDS); do echo "build $$c"; CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/$$c ./cmd/$$c || exit 1; done

test:
	$(GO) test ./...

race:
	$(GO) test -race -count=1 ./...

COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
IMAGE_ARGS := --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE)

.PHONY: image image-agent images

# The server with the web app inside, and the execution agent.
image:
	docker build -f deploy/images/foreman/Dockerfile $(IMAGE_ARGS) -t foreman:dev .

image-agent:
	docker build -f deploy/images/foreman-agent/Dockerfile $(IMAGE_ARGS) -t foreman-agent:dev .

images: image image-agent image-claude

# The run image, with Claude Code downloaded during the build.
image-claude:
	docker build -f deploy/images/foreman-claude/Dockerfile --build-arg VERSION=$(VERSION) -t foreman-claude:dev .

# Real containers with the real Claude Code against the scripted API.
test-docker: image-claude
	$(GO) test -tags docker -count=1 -timeout 15m ./...

lint:
	$(GO) vet -tags docker ./...
	$(GOLANGCI) run --build-tags docker ./...
	@test -z "$$(gofmt -l cmd internal migrations)" || (echo "gofmt needed:"; gofmt -l cmd internal migrations; exit 1)

# Regenerate committed files derived from code.
gen:
	$(GO) run ./cmd/foreman openapi > api/openapi.yaml
	$(MAKE) web-types

check: lint race

# ---- Web interface (needs Node and pnpm) ----
# `make web build` embeds it into the binary. `make build` alone embeds what the
# last `make web` left in internal/webui/dist, or nothing, and needs no Node.
WEB := cd web && pnpm

.PHONY: web web-types web-check web-dev e2e

web/node_modules: web/package.json web/pnpm-lock.yaml
	$(WEB) install --frozen-lockfile
	@touch $@

web: web/node_modules
	$(WEB) run build

# TypeScript types of the API, from api/openapi.yaml.
web-types: web/node_modules
	$(WEB) run gen:api

web-check: web/node_modules
	$(WEB) run typecheck
	$(WEB) run lint
	$(WEB) run test

# Vite with hot reload on :5173, against the server at FOREMAN_API (default http://127.0.0.1:8080).
web-dev: web/node_modules
	$(WEB) run dev

# The real server binary in a real browser. Once per machine: cd web && pnpm exec playwright install chromium
e2e: web build
	$(WEB) run e2e

# ---- Demo ----
# The server with example data on http://127.0.0.1:8484, kept in .data/demo.
# make demo RESET=1 starts over; DEMO_ARGS passes more flags to foreman demo.
.PHONY: demo
demo: web build
	./bin/foreman demo $(if $(RESET),-reset) $(DEMO_ARGS)

# The demo server behind Vite's dev server, which reloads web changes at once.
# Sign-in works only at the address opened, so name it for other machines:
# make demo-dev DEV_HOST=10.68.128.101
DEV_HOST ?= 127.0.0.1
DEV_PORT ?= 5180
.PHONY: demo-dev
demo-dev: build web/node_modules
	@trap 'kill 0' EXIT; \
	./bin/foreman demo -http.listen=127.0.0.1:8484 -http.external_url=http://$(DEV_HOST):$(DEV_PORT) $(if $(RESET),-reset) $(DEMO_ARGS) & \
	cd web && FOREMAN_API=http://127.0.0.1:8484 pnpm exec vite --host $(if $(filter 127.0.0.1 localhost,$(DEV_HOST)),127.0.0.1,0.0.0.0) --port $(DEV_PORT) --strictPort
