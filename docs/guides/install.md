# Installation

Foreman is three programs:

| Program | Where | Needs |
|---|---|---|
| `foreman` | One server | A data directory; outbound HTTPS to the model provider and to MCP servers |
| `foreman-agent` | Every machine that runs tasks | A Docker engine; outbound HTTP(S) to the server |
| `foreman-runner` | Inside every run container, as its main process | Nothing: it is built into the run image |

The agent dials out to the server, so execution hosts need no inbound port. The server needs one: browsers, agents,
webhooks, the admin MCP server and Terraform all reach it at the same address. One machine can be both.

Each [release](https://github.com/aurimasniekis/go-foreman/releases) has archives for Linux and macOS on amd64 and
arm64, and the server and agent images on Docker Hub: `aurimasniekis/foreman` and `aurimasniekis/foreman-agent`
(linux/amd64 and linux/arm64), tagged with the version and `latest`. Or [build from source](#from-source).

## With Docker Compose

`deploy/compose.yaml` builds the server and the agent from this repository and runs them on one Docker host:

```sh
git clone https://github.com/aurimasniekis/go-foreman && cd go-foreman/deploy
mkdir -p secrets
openssl rand -base64 32 > secrets/master_key       # back this up: it decrypts every stored secret
openssl rand -base64 24 > secrets/admin_password   # the first administrator's password
docker compose up -d foreman
```

Sign in at `http://localhost:8080` as `admin` with that password. Under **Settings → Execution Agents**, add an agent
and save the token it shows once, then start the agent:

```sh
printf '%s' '<token>' > secrets/agent_token
DOCKER_GID=$(stat -c %g /var/run/docker.sock) docker compose --profile agent up -d   # on macOS, DOCKER_GID=0
```

Then build the [run image](#the-run-image), add it under **Settings → Docker Images**, add a
[credential](credentials.md), and tasks can run.

Behind a reverse proxy with TLS, set `FOREMAN_URL` to the public `https://` address and keep the published port on
loopback ([behind a proxy](configuration.md#behind-a-reverse-proxy)).

Both images are distroless and run as a non-root user (65532). The server image listens on `0.0.0.0:8080`, keeps its
data in `/var/lib/foreman` and checks itself with `foreman healthcheck`; Compose adds a read-only root filesystem, no
capabilities and `no-new-privileges`. `make images` builds `foreman:dev`, `foreman-agent:dev` and `foreman-claude:dev`.

## From source

Go 1.27, Node 24 and pnpm 11:

```sh
make web build        # the web app, then bin/foreman, bin/foreman-agent and bin/foreman-runner
bin/foreman config > foreman.yaml     # an example configuration with every key explained
bin/foreman serve -config foreman.yaml
```

`make build` alone embeds whatever the last `make web` built, or no web app at all, and needs no Node. Every binary is
static (`CGO_ENABLED=0`).

## From a release

Each archive holds the three binaries, `LICENSE`, `NOTICE`, `compose.yaml` and `foreman.example.yaml`; SBOMs and
`SHA256SUMS` are beside them. `foreman-runner` belongs in the run image, which `make image-claude` builds.

```sh
sha256sum --check --ignore-missing SHA256SUMS
tar -xzf foreman_0.1.0_linux_amd64.tar.gz && cd foreman_0.1.0_linux_amd64
./foreman config > foreman.yaml
./foreman serve -config foreman.yaml
```

The images run the same way as the ones Compose builds: `docker pull aurimasniekis/foreman` and
`aurimasniekis/foreman-agent`.

## First start

On its first start with an empty data directory, the server:

- creates `master.key` in the data directory, unless a master key is configured ([security](security.md#the-master-key));
- creates the first administrator from `bootstrap.username` (default `admin`) and `bootstrap.password`.

Without a bootstrap password and with no user, the server starts and logs how to make one: stop it and run
`foreman create-admin` against the same data directory; it reads the password from standard input.

```sh
printf '%s\n' "$PASSWORD" | foreman create-admin -config foreman.yaml -username admin
```

## The run image

Tasks run in a container built from `deploy/images/foreman-claude/Dockerfile`: Debian 13 with Claude Code (a pinned
version), herdr-core, `foreman-runner`, Git, curl, jq and ripgrep. It downloads Claude Code while it builds. Claude Code is Anthropic's proprietary software,
so the image is **not published**: build it on each execution host, or push it to a private registry.

```sh
make image-claude          # foreman-claude:dev
```

Add it under **Settings → Docker Images**; the first image added becomes the default. **Container Policies** sets which
images a task may name: only the listed ones (the default), any image from listed registries, or any image. A custom
image should start `FROM foreman-claude` so it keeps the runner, Claude Code and the `/memory` and `/storage`
directories.

![Docker Images: foreman-claude:dev, the default, and a team image built from it](../../site/public/screenshots/settings-images.png "Approved run images")

## Next

- [Configuration](configuration.md): addresses, TLS, the data directory, single sign-on.
- [Execution agents](execution-agents.md) on more hosts.
- [Security](security.md) and the [security model](../../SECURITY.md).
- [Backup and restore](backup.md) before anything important runs.
