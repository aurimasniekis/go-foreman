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

check: lint race
