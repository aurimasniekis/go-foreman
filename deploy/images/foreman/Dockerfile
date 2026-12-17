# syntax=docker/dockerfile:1.7
#
# The Foreman server: one static binary with the web app inside. Build it from
# the repository root:
#
#   make image
#
#   web   : the web app, from the locked pnpm dependencies
#   build : the static server, cross-compiled on the build platform
#   final : distroless static, non-root (65532), no shell
#
# Runtime layout:
#   /usr/local/bin/foreman    the server
#   /etc/foreman/foreman.yaml configuration, mounted read-only (optional;
#                             FOREMAN_* variables work too)
#   /var/lib/foreman          data volume: the database and run files
#
# Keep the master key out of the data volume: mount it as a secret and set
# FOREMAN_SECRETS_MASTER_KEY_FILE. Without one, Foreman makes master.key in
# the data volume on first start, next to the data it protects.
#
# Base images are pinned by digest. To update one:
#   docker buildx imagetools inspect <image>:<tag>

ARG NODE_IMAGE=docker.io/library/node:24.22.2-trixie-slim@sha256:0820eaa85e07d0490446dd01d14707e17e6108a36988cf374899cd057eb3812d
ARG GO_IMAGE=docker.io/library/golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c
ARG RUNTIME_IMAGE=gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ENV CI=true COREPACK_ENABLE_DOWNLOAD_PROMPT=0 PNPM_HOME=/pnpm PATH=/pnpm:$PATH
WORKDIR /src/web
# pnpm's version comes from packageManager in package.json; corepack checks it.
COPY web/package.json web/pnpm-lock.yaml ./
RUN corepack enable && corepack install
RUN --mount=type=cache,id=foreman-pnpm,target=/pnpm/store \
    pnpm config set store-dir /pnpm/store && pnpm install --frozen-lockfile
COPY web/ ./
COPY api/ /src/api/
# The build writes into ../internal/webui/dist.
RUN mkdir -p /src/internal/webui && pnpm build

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
COPY --from=web /src/internal/webui/dist/ internal/webui/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
      -ldflags "-s -w -buildid= -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
      -o /out/foreman ./cmd/foreman && \
    install -d -m 0700 /out/data

FROM ${RUNTIME_IMAGE}
ARG VERSION=dev
ARG COMMIT=
LABEL org.opencontainers.image.title="foreman" \
      org.opencontainers.image.description="Foreman server: runs autonomous AI agents in disposable containers" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --chown=0:0 --chmod=0444 LICENSE NOTICE /usr/share/doc/foreman/
COPY --from=build --chown=0:0 --chmod=0555 /out/foreman /usr/local/bin/foreman
COPY --from=build --chown=65532:65532 /out/data /var/lib/foreman
ENV FOREMAN_HTTP_LISTEN=0.0.0.0:8080 \
    FOREMAN_DATA_DIR=/var/lib/foreman \
    FOREMAN_LOG_FORMAT=json
USER 65532:65532
WORKDIR /var/lib/foreman
VOLUME ["/var/lib/foreman"]
EXPOSE 8080/tcp
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/foreman", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/foreman"]
CMD ["serve"]
