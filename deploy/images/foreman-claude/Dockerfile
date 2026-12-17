# syntax=docker/dockerfile:1.7
#
# Reference image for Foreman runs: herdr-core, the Foreman runner, Git and
# common tools, and Claude Code unless CLAUDE_CODE_VERSION is "none". Build it
# from the repository root:
#
#   make image-claude                                   # with Claude Code
#   docker build --build-arg CLAUDE_CODE_VERSION=none ...  # without
#
# The published image has no Claude Code: Foreman's agents download it from
# Anthropic and lend it to each run. Claude Code is Anthropic's proprietary
# software; check Anthropic's terms before you give an image with it to others.
#
# To add tools, derive your own image and end it with "USER 10001:10001":
#
#   FROM foreman-claude
#   USER root
#   RUN apt-get update && apt-get install -y python3 && rm -rf /var/lib/apt/lists/*
#   USER 10001:10001

ARG GO_IMAGE=docker.io/library/golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c
ARG BASE_IMAGE=docker.io/library/debian:13-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETARCH
ARG VERSION=dev
ARG CLAUDE_CODE_VERSION=2.1.351
ARG HERDR_CORE_VERSION=0.1.23
ARG HERDR_CORE_SHA256_AMD64=c2779a183d8dae5183e08a3492b7fcb24e95d5da26386428365a884a9c02066d
ARG HERDR_CORE_SHA256_ARM64=7ea2d4a3ed1d5b8b93331f72666aabf6e219dc73c1791a84ab4ff4a6ef93483d
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/foreman-runner/ cmd/foreman-runner/
COPY internal/ internal/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    mkdir -p /out/bin && GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION}" -o /out/bin/foreman-runner ./cmd/foreman-runner
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    if [ "$CLAUDE_CODE_VERSION" = none ]; then exit 0; fi \
    && case $TARGETARCH in amd64) p=linux-x64 ;; arm64) p=linux-arm64 ;; *) exit 1 ;; esac \
    && go run ./internal/tools/getclaude -version "$CLAUDE_CODE_VERSION" -platform $p -out /out/bin/claude
RUN case $TARGETARCH in \
      amd64) a=x86_64 s=$HERDR_CORE_SHA256_AMD64 ;; \
      arm64) a=aarch64 s=$HERDR_CORE_SHA256_ARM64 ;; \
      *) exit 1 ;; esac \
    && curl -fsSLo /tmp/h.tgz "https://releases.herdr.dev/core/${HERDR_CORE_VERSION}/herdr-core-linux-${a}.tar.gz" \
    && echo "$s  /tmp/h.tgz" | sha256sum -c - \
    && mkdir -p /out/herdr && tar -xzf /tmp/h.tgz -C /out/herdr --no-same-owner herdr-core LICENSE THIRD-PARTY-NOTICES

FROM ${BASE_IMAGE}
ARG CLAUDE_CODE_VERSION=2.1.351
ARG VERSION=dev
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl git jq less procps ripgrep unzip \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd -g 10001 foreman && useradd -m -u 10001 -g 10001 -s /bin/bash foreman \
    && install -d -o 10001 -g 10001 -m 0755 /workspace /output /foreman /memory /storage \
    && install -d -o 10001 -g 10001 -m 0700 /var/lib/foreman
COPY --from=build /out/bin/ /usr/local/bin/
COPY --from=build /out/herdr/herdr-core /usr/local/bin/herdr-core
COPY --from=build /out/herdr/LICENSE /out/herdr/THIRD-PARTY-NOTICES /usr/share/doc/herdr-core/
COPY LICENSE NOTICE /usr/share/doc/foreman/
RUN ln -s herdr-core /usr/local/bin/hc
ENV DISABLE_AUTOUPDATER=1 LANG=C.UTF-8
LABEL org.opencontainers.image.title="foreman-claude" \
      org.opencontainers.image.description="Foreman run image: the runner, herdr-core, Git, curl, jq and ripgrep" \
      org.opencontainers.image.source="https://github.com/aurimasniekis/go-foreman" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="Apache-2.0" \
      dev.foreman.contract="1" \
      dev.foreman.claude-code="${CLAUDE_CODE_VERSION}"
USER 10001:10001
WORKDIR /workspace
CMD ["/usr/local/bin/foreman-runner", "run"]
