<p align="center">
  <img src="site/public/logo.svg" alt="" width="84" height="72">
</p>

<h1 align="center">Foreman</h1>

<p align="center">
  <strong>AI agents that run unattended, in containers.</strong><br>
  Describe a task once, and Foreman runs Claude Code on it in a fresh Docker container, by hand, on a schedule, from a
  webhook or a Pulse event, and checks the result it must hand back.
</p>

<p align="center">
  <a href="https://aurimasniekis.github.io/go-foreman/">Documentation</a> ·
  <a href="docs/guides/try-locally.md">Try it locally</a> ·
  <a href="docs/guides/install.md">Install</a> ·
  <a href="docs/terraform.md">Terraform</a> ·
  <a href="#known-limits">Known limits</a>
</p>

<img src="site/public/screenshots/home.png" alt="Home: two runs at work, a run that used up its token budget under Needs attention, the execution agents, the next scheduled start and the runs and cost of the last 14 days">

## What it does

A task is a prompt with typed inputs, the tools it may use, the result it must produce and what it may spend. Foreman
runs it in a disposable container, with [Claude Code](https://code.claude.com) inside, and nobody watching.

- **Interactive Claude Code, not headless.** Each run starts the real, interactive Claude Code in a terminal that
  Foreman records, in a fresh Docker container with no network, no host mounts and no capabilities
  ([what Foreman is](docs/guides/what-is-foreman.md)). The agents download each new Claude Code release from Anthropic
  and lend it to the runs, so Claude Code stays current without a new image
  ([Claude Code](docs/guides/execution-agents.md#claude-code)).
- **Tasks with input schemas and typed results.** Prompts with `{{ input.x }}` placeholders, a JSON Schema that becomes
  the Run form, and a result submitted through Foreman's tools (text, Markdown, JSON with a schema, a report or files),
  checked in the container and again on the server. Every change is a revision ([tasks](docs/guides/tasks.md)).
- **Triggers.** By hand, on a cron schedule in any time zone, from a webhook with a secret or an HMAC signature, or from
  a Pulse event; with an input mapping, an optional condition, and repeats recognised ([triggers](docs/guides/triggers.md)).
- **Agents on several hosts.** `foreman-agent` runs next to Docker on any number of machines, dials out to the server,
  and takes runs by labels and capacity, with leases and retries for hosts that disappear
  ([execution agents](docs/guides/execution-agents.md)).
- **API keys stay out of runs.** Credential pools spread runs over several keys; a run gets one credential and a token
  valid only for itself, and Foreman's provider broker adds the real key on the server
  ([credentials](docs/guides/credentials.md)).
- **Budgets.** Token, cost, turn, MCP call and time limits per task, enforced outside the model
  ([budgets](docs/guides/tasks.md#budgets-and-limits)).
- **An MCP gateway with per-task grants.** Tasks are granted tools of outside MCP servers one by one; the gateway checks
  every call and adds credentials the run never sees ([MCP servers](docs/guides/mcp-servers.md)).
- **No approval prompts.** What a task may do is decided before it starts. Everything else is refused at once, and a
  session that waits for a person is ended.
- **Live terminal and recorded sessions.** Watch a run's transcript, tool calls with diffs and terminal as they happen,
  and replay or download the recording afterwards ([runs](docs/guides/runs.md)).
- **Memory and storage.** A task can keep Claude Code's auto memory and a `/storage` directory between runs, as
  zstd-compressed versions on the server ([memory and storage](docs/guides/memory.md)).
- **Usage and cost.** Tokens and estimated cost by task, credential, model, agent and trigger
  ([usage](docs/guides/usage.md)).
- **An admin MCP server.** Every API operation is a tool at `/mcp`, with the caller's API token and permissions
  ([admin MCP](docs/guides/admin-mcp.md)).
- **Terraform.** Tasks, triggers, MCP servers, credentials, pools, images and settings through the TerraLink provider
  ([Terraform](docs/terraform.md)).
- **Sign-in, roles and audit.** Passwords with two-factor authentication or OpenID Connect, four roles, scoped API
  tokens and a tamper-evident audit log ([security](docs/guides/security.md)).
- **Operable.** `foreman backup` while running, health checks, Prometheus metrics, run events to Pulse
  ([backup](docs/guides/backup.md), [monitoring](docs/guides/monitoring.md)).

The screenshots are the real web app running `foreman demo`: real containers with the real Claude Code, driven by a
scripted model that is not an AI. The phone pictures are a 390 px wide browser window, not a phone.

| | |
|---|---|
| <img src="site/public/screenshots/run.png" alt="A run of Parse feed: duration, tokens, cost, turns, model and agent, the report it submitted and its transcript"><br>**A run, its result and transcript** | <img src="site/public/screenshots/run-terminal.png" alt="The Container tab: the recording of Claude Code's terminal, with replay controls"><br>**Claude Code's terminal, recorded** |
| <img src="site/public/screenshots/task-tools.png" alt="The Tools & MCP tab: allowed Claude Code tools and three granted tools of an MCP server"><br>**Allowed tools and MCP grants** | <img src="site/public/screenshots/task-triggers.png" alt="The Triggers tab: a webhook and a schedule on weekday mornings"><br>**Triggers** |
| <img src="site/public/screenshots/usage.png" alt="Usage: tokens and estimated cost per day and by task"><br>**Usage and cost** | <img src="site/public/screenshots/settings-credentials.png" alt="Credentials: an API key showing only the end of its secret, and a pool"><br>**Credentials and pools** |

<p align="center">
  <img src="site/public/screenshots/phone-home.png" alt="Home in a phone-sized window" width="220">
  <img src="site/public/screenshots/phone-runs.png" alt="The Runs list in a phone-sized window" width="220">
  <img src="site/public/screenshots/phone-run.png" alt="A run in a phone-sized window" width="220">
</p>

## Try it

`foreman demo` is the server with example tasks, users and an agent on a throwaway data directory. Its runs are real
containers with the real Claude Code, with a scripted model that costs nothing. Needs Go 1.27, Node 24 with pnpm 11,
and Docker.

```sh
make image-claude    # the run image, once: downloads Claude Code while it builds
make demo            # builds the web app and the binaries, then serves http://127.0.0.1:8484
```

Sign in as `admin` (or `olivia`, `eddie`, `vera`, one per role) with `foreman-demo-password`
([try it locally](docs/guides/try-locally.md)).

## Run it

[Releases](https://github.com/aurimasniekis/go-foreman/releases) have archives for Linux and macOS (amd64, arm64) with
`foreman`, `foreman-agent` and `foreman-runner`. Docker Hub has the server, the agent and the run image:
`aurimasniekis/foreman`, `aurimasniekis/foreman-agent` and `aurimasniekis/foreman-claude`. The run image has no
Claude Code, which is Anthropic's proprietary software: the agents download it from Anthropic for the runs.

With Docker Compose, the server and an agent on one host, built from this repository:

```sh
cd deploy && mkdir -p secrets
openssl rand -base64 32 > secrets/master_key       # back this up: it decrypts every stored secret
openssl rand -base64 24 > secrets/admin_password
docker compose up -d foreman                       # http://localhost:8080, sign in as admin
```

Then add an agent in the web app and start it with its token, add the run image `aurimasniekis/foreman-claude` under
**Docker Images**, and add a credential. Or from
source: `make web build`, then `bin/foreman serve` and `bin/foreman-agent run` ([installation](docs/guides/install.md),
[configuration](docs/guides/configuration.md)).

## Documentation

The guides live in [`docs/guides/`](docs/guides/) and are published with the generated references (HTTP API, admin
MCP tools, configuration keys) at <https://aurimasniekis.github.io/go-foreman/>. The site is built from
[`site/`](site/) with VitePress: `make site`. How Foreman is built and why is in
[docs/architecture.md](docs/architecture.md).

<!-- #region known-limits -->
## Known limits

Not verified:

- **Live runs are tried by hand, not tested automatically.** Runs with a Claude subscription token have been used
  against Anthropic's API. The automated tests and the demo run the real Claude Code against `internal/fakeclaude`, a
  scripted stand-in for the Messages API, and API keys through the broker have only run against it.
- **Single sign-on** is tested against a stub OpenID Connect provider, not against Okta, Entra ID or Google.
  **Pulse** is tested against an embedded NATS server, not a Pulse deployment.
- Phone layouts are tested in a 390 px browser window; the installed app has not been tried on a phone.
- The three concept screenshots for the web app never arrived; its layouts follow the written description and Orbit's
  design.

By design, or not done yet:

- Claude Code is the only runtime, and it always runs interactively.
- A run is at least once, not exactly once: a retried attempt may repeat outside effects of the first.
- A Claude subscription token (`oauth_token`) can be read by code in the run. Its token and turn budgets are checked
  after each message rather than before each request, and its cost budget is not enforced: its cost is only recorded,
  at API prices. Prefer API keys. With an API key, requests already in
  flight can take a run slightly past its budget.
- Webhook and Pulse deliveries are at least once with repeats recognised by an ID; a sender that retries without a
  delivery ID header starts a second run.
- Nothing checks that the server, the agents and the run image are of the same release.
- An agent on macOS cannot download Claude Code yet: go-x `claude/dist` v0.1.0 fails to install there. Agents on Linux
  are not affected; on macOS, use an image with Claude Code (`make image-claude`) and the **image's** setting.
- One installation is one team: roles, but no tenants. The server is a single process on SQLite.
- A task that keeps memory or storage runs one run at a time.
- Costs are estimates at the prices Foreman ships with or that an administrator set, not a bill.
- **The demo:** run one demo per Docker engine. Its agent is always named `demo` and removes containers with that name
  that its own server does not know, so two demos on one engine remove each other's containers.
<!-- #endregion known-limits -->

## Development

```sh
make check         # go vet, golangci-lint, gofmt, race tests
make web-check     # the web app's types, lint and unit tests
make test-docker   # runs in real containers with the real Claude Code and the scripted model
make e2e           # Playwright against the real server, at desktop, laptop and phone sizes
make gen           # the OpenAPI document, the configuration reference and the web app's API types
make site          # the documentation site
```

See [building and testing](https://aurimasniekis.github.io/go-foreman/development/testing),
[CHANGELOG.md](CHANGELOG.md) for what changed and [SECURITY.md](SECURITY.md) for the security model and reporting a
vulnerability.

## License

Apache License 2.0; see [LICENSE](LICENSE) and [NOTICE](NOTICE). Claude Code, which the run image downloads, is
Anthropic's software under its own terms.
