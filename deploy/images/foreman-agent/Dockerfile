# syntax=docker/dockerfile:1.7
#
# The Foreman execution agent. It connects out to the server and starts run
# containers on the Docker engine it is given; it needs no inbound port.
# Build it from the repository root:
#
#   make image-agent
#
# It needs the host's Docker engine: mount /var/run/docker.sock and add the
# socket's group (compose: group_add). Whoever controls the agent controls
# that engine, so run it only on hosts meant for runs. Run containers never get
# the socket: they start with no network and talk to the agent through Docker.
#
# Base images are pinned by digest. To update one:
#   docker buildx imagetools inspect <image>:<tag>

ARG GO_IMAGE=docker.io/library/golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=
ARG BUILD_DATE=
ENV CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS=-mod=readonly
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY migrations/ migrations/
COPY api/ api/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
      -o /out/foreman-agent ./cmd/foreman-agent
RUN mkdir -p /out/cache/foreman-agent

FROM ${RUNTIME_IMAGE}
ARG VERSION=dev
ARG COMMIT=
LABEL org.opencontainers.image.title="foreman-agent" \
      org.opencontainers.image.description="Foreman execution agent: starts run containers on its host's Docker engine" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --chown=0:0 --chmod=0444 LICENSE NOTICE /usr/share/doc/foreman/
COPY --from=build --chown=0:0 --chmod=0555 /out/foreman-agent /usr/local/bin/foreman-agent
# Where Compose keeps the agent's Claude Code: a new volume takes this owner.
COPY --from=build --chown=65532:65532 --chmod=0755 /out/cache/foreman-agent /var/cache/foreman-agent
ENV FOREMAN_AGENT_CLAUDE_CODE_DIR=/var/cache/foreman-agent
ENV FOREMAN_LOG_FORMAT=json
USER 65532:65532
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/foreman-agent"]
CMD ["run"]
