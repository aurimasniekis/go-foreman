# Foreman

Foreman runs autonomous AI agents in disposable Docker containers. You describe a task once (a prompt, the inputs it
takes, the tools it may use and the result it must produce) and Foreman runs it on a schedule, from a webhook, from a
Pulse event or by hand. Each run gets a fresh container, runs [Claude Code](https://code.claude.com) interactively
inside it without anyone watching, and ends with a checked result. Nobody approves anything mid-run: what a task may do
is decided before it starts and enforced outside the model.

- **Isolated runs.** One container per run: no network by default, no host mounts, no capabilities, non-root, with
  CPU, memory, process and disk limits. The container reaches the model and MCP servers only through Foreman.
- **Credentials stay on the server.** A run gets a run-scoped token, never an API key, and never the whole pool.
  Stored secrets are encrypted and never shown again.
- **Checked results.** A run must submit its result through Foreman's tools; the result is validated against the task's
  JSON Schema in the container and again on the server. A run that never submits one fails.
- **See everything.** Live and recorded terminal, transcript, tool calls with diffs, cost and token use, artifacts, and
  an audit log of every change.
- **Scales out.** Execution agents on any number of Docker hosts dial out to the server; leases and retries handle hosts
  that disappear.
- **Automate it.** A REST API, an MCP server for administrators and a Terraform provider (TerraLink) cover everything the
  web app does.

## Try it

With Go 1.27, Node 24, pnpm and Docker:

```sh
make image-claude    # the run image, with Claude Code
make demo            # the server with example data on http://127.0.0.1:8484
```

`make demo` prints the administrator's password. Its runs use a scripted model, so they cost nothing.

## Install

`deploy/compose.yaml` runs the server and an agent with Docker Compose; release archives have static binaries for Linux
and macOS. [docs/operators.md](docs/operators.md) covers installing, configuration, agents, credentials, single
sign-on, backups and upgrades.

## Documentation

| Document | For |
| --- | --- |
| [docs/operators.md](docs/operators.md) | Installing and running Foreman |
| [docs/terraform.md](docs/terraform.md) | Managing tasks, triggers and settings with Terraform |
| [docs/architecture.md](docs/architecture.md) | How it is built and why |
| [docs/integrations.md](docs/integrations.md) | What Foreman uses from go-x and neighbouring projects |
| [SECURITY.md](SECURITY.md) | The security model and reporting a vulnerability |
| `/api/v1/openapi.json` on a running server | The API |

## Development

| Command | Does |
| --- | --- |
| `make build` | `bin/foreman`, `bin/foreman-agent`, `bin/foreman-runner` |
| `make web` | Builds the web app into the server |
| `make test`, `make race` | Go tests |
| `make lint` | `go vet` and golangci-lint |
| `make web-check` | TypeScript, ESLint and Vitest |
| `make e2e` | Playwright against the real server, on desktop, laptop and phone sizes |
| `make test-docker` | Runs in real containers with the real Claude Code, against a scripted model |
| `make demo-dev` | The demo behind Vite, reloading web changes at once |
| `make gen` | Regenerates the OpenAPI document and the web app's API types |
| `make images` | The server, agent and run images |

## License

Apache License 2.0; see [LICENSE](LICENSE) and [NOTICE](NOTICE). Claude Code, which the run image downloads, is
Anthropic's software under its own terms.
