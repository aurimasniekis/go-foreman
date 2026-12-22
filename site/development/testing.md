# Building and testing

What to install, which command checks what, and what the tests stand on.

## Requirements

- Go 1.27
- Node 24 and pnpm 11, for the web app and this site
- Docker, for the demo, the container images and the tests that run real containers
- Chromium for Playwright, once per machine: `cd web && pnpm exec playwright install chromium`
- `E2E_CHROMIUM_ARGS` (optional): extra Chromium flags for the Playwright tests, separated by spaces. Set it where the browser's sandbox is restricted, such as some containers; setting it turns Chromium's sandbox off. Unset, as in CI, nothing changes.

## Build

| Command | What it does |
|---|---|
| `make web` | Builds the web app into `internal/webui/dist` |
| `make build` | Builds `bin/foreman`, `bin/foreman-agent` and `bin/foreman-runner` (static, `CGO_ENABLED=0`), embedding whatever the last `make web` built |
| `make images` | The `foreman:dev`, `foreman-agent:dev` and `foreman-claude:dev` images |
| `make image-claude` | Only the run image, with Claude Code downloaded while it builds; the published image has none |
| `make demo`, `make demo-dev` | The demo server, alone or behind Vite ([try it locally](/guide/try-locally)) |
| `make web-dev` | Vite on port 5173 against a server at `FOREMAN_API` (default `http://127.0.0.1:8080`) |

## Checks

| Command | What it runs |
|---|---|
| `make check` | `make lint` and `make race` |
| `make lint` | `go vet`, golangci-lint and the gofmt check, with the `docker` build tag |
| `make test`, `make race` | The Go tests, the second with the race detector and uncached |
| `make test-docker` | The tests that start real containers with the real Claude Code (`-tags docker`); builds `foreman-claude:dev` first |
| `make web-check` | The web app's TypeScript check, lint and unit tests |
| `make e2e` | Builds everything and runs the Playwright tests against the real server, at desktop (1440 × 900), laptop (1024 × 768) and phone (390 px) sizes |
| `make site` | Builds this site; fails on a dead link or a missing screenshot ([publishing](/development/publishing)) |

Always pass `-timeout` when running `go test` by hand.

## The model is a script

No test talks to Anthropic. `internal/fakeclaude` is a scripted stand-in for the Messages API: the test puts a script in
the prompt, and the fake answers with its steps: text, tool calls (Foreman's result tools among them) and provider errors. The
Docker tests drive the **real** Claude Code in a **real** container with it, through the real runner, agent, broker
and gateway, so everything except the model is what production runs. `foreman demo` uses the same fake with a script
that reads the input and submits a placeholder result.

Other outside services are fakes too: an embedded NATS server for Pulse, a stub OpenID Connect provider for single
sign-on, and small MCP servers in the tests.

[Acceptance](/development/acceptance) maps each scenario of the specification to the tests that prove it.

## Continuous integration

`.github/workflows/ci.yaml` runs on every push and pull request: lint and race tests, a check that the generated files
are current, the web app's checks and build, the Playwright tests at three sizes, and the container images with a
smoke test. The tests in real containers run on `main` and by hand. `release.yaml` builds a release for a version tag,
and `pages.yaml` publishes this site.

## Generated files

Committed, regenerated with `make gen`, and checked by CI:

| File | From |
|---|---|
| `api/openapi.yaml` | `foreman openapi` |
| `docs/reference/foreman.example.yaml` | `foreman config` |
| `docs/reference/environment.md` | `foreman config -env` |
| `web/src/lib/api/schema.gen.ts` | `api/openapi.yaml` (`make web-types`) |

The site's [HTTP API](/reference/api) and [admin MCP tools](/reference/mcp-tools) pages are generated from
`api/openapi.yaml` at build time and not committed.
