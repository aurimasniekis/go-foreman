# Running Foreman

This guide covers installing Foreman, configuring it, adding execution agents, signing in with single sign-on,
backups and upgrades. How Foreman is built is in [architecture.md](architecture.md); managing it with Terraform is in
[terraform.md](terraform.md).

## What runs where

| Program | Where | Needs |
| --- | --- | --- |
| `foreman` | One server | A data directory; outbound HTTPS to the model provider and to MCP servers |
| `foreman-agent` | Every machine that runs tasks | Access to a Docker engine; outbound HTTPS to the server |
| `foreman-runner` | Inside every run container, as PID 1 | Nothing: it is built into the run image |

The agent dials out to the server, so execution hosts need no inbound port. The server needs one: browsers, agents,
webhooks and Terraform all reach it on the same address.

## Install

### Containers

`deploy/compose.yaml` runs the server and one agent on one Docker host. The steps are at the top of the file. In short:

```sh
cd deploy
mkdir -p secrets
openssl rand -base64 32 > secrets/master_key       # back this up: it decrypts every stored secret
openssl rand -base64 24 > secrets/admin_password   # the first administrator's password
docker compose up -d foreman
```

Sign in at <http://localhost:8080> as `admin`. Under **Settings → Execution Agents**, add an agent and save the token
it shows once into `secrets/agent_token`, then start the agent:

```sh
DOCKER_GID=$(stat -c %g /var/run/docker.sock) docker compose --profile agent up -d
```

Both images are distroless, run as a non-root user with a read-only root filesystem and no capabilities. Build them
with `make images`; a release publishes `foreman` and `foreman-agent` to Docker Hub.

### Binaries

A release has an archive for Linux and macOS on amd64 and arm64 with `foreman`, `foreman-agent`, `foreman-runner`, an
example configuration and the Compose file. Verify a download with `sha256sum --check SHA256SUMS`. Every binary is
static.

```sh
foreman config > foreman.yaml       # an example configuration with every key explained
foreman serve -config foreman.yaml
```

To build from source: `make web build` puts the binaries in `bin/`.

## The run image

Tasks run in a container built from `deploy/images/foreman-claude/Dockerfile`, which downloads Claude Code while it
builds. Because Claude Code is Anthropic's proprietary software, the image is **not published**: build it on each
execution host, or push it to a private registry.

```sh
make image-claude          # foreman-claude:dev
```

Then add it under **Settings → Docker Images**; the first image added becomes the default. **Container Policies**
sets which images a task may name: only listed ones (the default), any image from listed registries, or any image.
A custom image should start `FROM foreman-claude` so it keeps the runner and Claude Code.

## Memory and storage

A task can keep two things between its runs, each optional (task → `persistence`):

```json
"persistence": { "memory": true, "storage": true, "storage_mb": 256, "save": "success" }
```

| Kind | In the container | What it is |
| --- | --- | --- |
| `memory` | `/memory` | Claude Code's own auto memory (`MEMORY.md` and topic files). Claude Code reads it when a session starts and keeps it up to date; at most 16 MB and 1,000 files |
| `storage` | `/storage` | Files the task keeps for its later runs; the system prompt tells the model so. At most `storage_mb` (default 256, at most 1024 and the container policy's disk limit) and 100,000 files |

- **Where it lives.** On the server, not on an execution host: `data/tasks/<task-id>/<kind>/<version>.tar.zst`, a tar
  stream compressed with zstd. Every save is a new version; the newest 10 are kept. Any agent can run the task.
- **When it is saved.** `save: success` (the default) keeps what succeeded runs leave; `always` also failed, timed-out
  and over-budget runs. Cancelled runs and attempts that are tried again never save. A run's events say what was kept
  and, if nothing was, why: the outcome, a directory over its limit, or a newer version saved meanwhile.
- **One writer.** Such a task runs one run at a time: `overlap: parallel` and `max_runs` above 1 are refused. A run
  saves only if the version it started from is still the newest, so a run replaced or overtaken by a restore never
  overwrites newer state.
- **The image.** It needs `/memory` and `/storage` owned by user 10001; `foreman-claude` has them, so build custom
  images `FROM foreman-claude`. A run without them fails with `image_incompatible`.
- **What is kept.** Files and directories only; links, devices and pipes are left out. Unpacking goes through
  `os.Root` and refuses absolute paths, `..`, links and anything over the limits.
- **Managing it.** `GET /api/v1/tasks/{task}/state` lists the versions (`runs:read`). Listing a version's files,
  reading one as plain text (text files up to 1 MB) and downloading a version (`<slug>-<kind>-v<n>.tar.zst`) need
  `runs:sensitive`, as the contents were written by runs. `POST .../state/{kind}/versions/{n}/restore` makes an old
  version the newest and `DELETE .../state/{kind}` removes every version (`tasks:write`). Inspect a download with
  `tar --zstd -tvf parse-feed-memory-v3.tar.zst`.

Back up `tasks/` with `runs/`.

## Configuration

Settings come from, in rising order of precedence: defaults, the YAML file (`-config`, or `foreman.yaml` in the working
directory if present), environment variables, and flags. `foreman config` prints the YAML with every key explained;
`foreman config -env` lists the environment variables.

| Key | Environment | Default | Notes |
| --- | --- | --- | --- |
| `http.listen` | `FOREMAN_HTTP_LISTEN` | `127.0.0.1:8080` | The image listens on `0.0.0.0:8080` |
| `http.external_url` | `FOREMAN_HTTP_EXTERNAL_URL` | from `http.listen` | The address browsers and agents use. Sign-in cookies, webhooks and SSO callbacks are built from it |
| `http.trusted_proxies` | `FOREMAN_HTTP_TRUSTED_PROXIES` | none | Proxies whose `X-Forwarded-For` is believed |
| `http.tls_cert`, `http.tls_key` | `FOREMAN_HTTP_TLS_CERT`, `…_KEY` | none | Serve HTTPS directly instead of behind a proxy |
| `data.dir` | `FOREMAN_DATA_DIR` | `data` | Database, generated master key, run storage |
| `secrets.master_key` | `FOREMAN_SECRETS_MASTER_KEY(_FILE)` | `master.key` in the data directory, made on first start | 32 bytes, base64 |
| `bootstrap.password` | `FOREMAN_BOOTSTRAP_PASSWORD(_FILE)` | none | The first administrator's password; used only while there is no user |
| `log.level`, `log.format` | `FOREMAN_LOG_LEVEL`, `…_FORMAT` | `info`, `json` | |

Secrets accept a `_FILE` variant, and in the YAML file the forms `env:NAME` and `file:/path`, so no secret needs to be
written into the configuration. Everything else (container limits, run defaults, retention, Pulse, model prices) is
set in the web app or through the API and Terraform, and every change is in the audit log.

Without a bootstrap password and with no user, the server starts and logs how to make one: run
`foreman create-admin` against the same data directory while the server is stopped.

### Behind a reverse proxy

Terminate TLS at the proxy, set `http.external_url` to the public `https://` address and `http.trusted_proxies` to the
proxy's address. The proxy must not buffer `text/event-stream` responses: live updates and the terminal view
use them. Sign-in cookies are `Secure` whenever the external address is HTTPS.

## Execution agents

An agent takes runs from the server and starts their containers on its Docker engine. Add one under
**Settings → Execution Agents**: the token is shown once, and only its hash is stored.

```sh
FOREMAN_SERVER=https://foreman.example.com \
FOREMAN_AGENT_TOKEN_FILE=/etc/foreman/agent-token \
foreman-agent run
```

| Flag | Environment | Notes |
| --- | --- | --- |
| `-server` | `FOREMAN_SERVER` | The server's external address |
| `-token-file` | `FOREMAN_AGENT_TOKEN_FILE`, or `FOREMAN_AGENT_TOKEN` | |
| `-name` | `FOREMAN_AGENT_NAME` | Marks this agent's containers when several agents share one engine |
| `-tmp` | `FOREMAN_AGENT_TMP` | Logs waiting to be uploaded |

The agent needs the Docker socket, so whoever controls the agent controls the host's Docker. Run containers never
get it: they have no host mounts, no capabilities, no privileges, a non-root user, CPU, memory, process and disk
limits, and by default no network at all. Their only way out is through the agent to the server's provider broker and
MCP gateway, which hold the real credentials. The **Container Policies** page sets which network policies tasks may
ask for (`gateway`, `allowlist` of hosts, or `full`) and the largest limits.

Each agent runs at most its *max runs* at once. Turn an agent off, or drain it, from the same page: a draining agent
finishes its runs and takes no new ones. When an agent stops reporting, its runs are retried on another agent once
their lease ends.

## Credentials

Add a model provider credential under **Settings → Credentials**. Secrets are encrypted with the master key and
never shown again (only the last four characters). Each run gets one credential, never the whole pool.

| Kind | How a run uses it | Can the run read it? |
| --- | --- | --- |
| `api_key` (Anthropic API key) | Claude Code talks to Foreman's provider broker with a token for that run; the broker adds the key | No: the key stays on the server |
| `oauth_token` (from `claude setup-token`) | Passed to Claude Code, whose traffic goes through the egress proxy, limited to `api.anthropic.com` | **Yes**: code in the run can read it |

Prefer API keys. Group credentials into a pool to spread runs over several of them, with priorities and per-credential
run limits.

## Single sign-on

Foreman signs people in with any OpenID Connect provider (Okta, Microsoft Entra ID, Google, Keycloak, Authentik,
Dex and others). Providers are set in the YAML file:

```yaml
sso:
  providers:
    - id: acme                     # in URLs: lowercase letters, digits, - and _
      label: Acme ID               # the sign-in button says "Continue with Acme ID"
      issuer: https://id.acme.example
      client_id: foreman
      client_secret: env:FOREMAN_SSO_ACME_SECRET
      # scopes: [email, profile]           # besides openid; the default
      # groups_claim: groups               # where the groups below are read from
      # ca_file: /etc/foreman/acme-ca.pem   # a private CA
      # allow_private_network: true        # an issuer on a private address; also allows http there
  accounts:
    create: false                  # see below
    role: viewer
    email_domains: [acme.example]
  second_factor: false
```

At the provider, register a confidential client with the redirect URI
`<external_url>/api/v1/auth/sso/<id>/callback`.

**Who may sign in.** With `accounts.create` off (the default), single sign-on only signs in people who already have
a Foreman account and linked the identity to it: they sign in with their password once and press **Link** under
**Settings → Authentication**. With it on, a first sign-in makes an account with `accounts.role`, but only for someone
who meets at least one rule: a verified address in `email_domains`, membership of one of `groups`, a Microsoft Entra
tenant in `tenants`, or a Google Workspace domain in `hosted_domains`. Foreman refuses `create` without a rule.

People can unlink an identity on the same page, except the last way they can sign in. `second_factor: true` asks for
Foreman's own two-factor code after a single sign-on, for providers that do not enforce one.

## Backups

Everything Foreman knows is in the data directory:

| Path | Contents | Back up |
| --- | --- | --- |
| `foreman.db` (and `-wal`, `-shm`) | Tasks, runs, settings, users, audit log, encrypted secrets | With `foreman backup`, not by copying |
| `runs/` | Run events, terminal recordings, transcripts, artifacts, workspaces | Copy (`rsync`, `restic`, snapshots) |
| `tasks/` | Versions of tasks' memory and storage | Copy, with `runs/` |
| `master.key` | The key that decrypts stored secrets, unless set in the configuration | **Separately**, somewhere safe |

`foreman backup` writes a consistent copy of the database while the server keeps running:

```sh
foreman backup -config foreman.yaml -o /backups/foreman-$(date +%F).db
docker compose exec foreman foreman backup        # to backups/ in the data volume
```

Without the master key, a backup restores everything except stored secrets: credentials, MCP server headers, Pulse
credentials and webhook secrets would have to be entered again.

**Restore:** stop the server, put the copy in place as `foreman.db`, remove any `foreman.db-wal` and `foreman.db-shm`
next to it, restore `runs/`, `tasks/` and the master key, and start the server. It brings the schema up to date by itself.

## Upgrades

Take a backup, stop the server, replace the binary or image, and start it. Migrations run at start, and before each
one the server keeps a snapshot of the database in `snapshots/` in the data directory (the last few are kept). Then
upgrade the agents and run images to the same release; nothing checks that versions match yet. Runs in flight during
the upgrade continue once their agent reconnects, or are retried when their lease ends.

## Monitoring

| Endpoint | Use |
| --- | --- |
| `GET /healthz` | Liveness: the process answers |
| `GET /readyz` | Readiness: the database answers and there is disk space |
| `GET /metrics` | Prometheus metrics; needs a token with `settings:read`. Runs by state and outcome, queue wait, agents, model spend, HTTP latency |
| **Settings → System Health** | The same, in the web app |
| Pulse | Run start and end events on NATS, if enabled under **Settings → Pulse** |

`foreman healthcheck` probes `/readyz` and exits non-zero when it is not ready; the container image uses it.

## API and automation

Everything the web app does is in the API, described at `/api/v1/openapi.json`. Make a token under
**Settings → API Tokens** and send it as `Authorization: Bearer …`. The same server offers:

| Surface | Address |
| --- | --- |
| REST API | `/api/v1/…` |
| MCP for administrators | `/mcp` (streamable HTTP, bearer token); one tool per API operation the token may use |
| Terraform (TerraLink) | `/.well-known/terralink`, see [terraform.md](terraform.md) |
| Webhooks | `/hooks/<trigger id>`, with the trigger's secret |
