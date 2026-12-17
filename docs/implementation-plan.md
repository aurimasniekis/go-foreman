# Implementation plan

Order of work and its state. A box is ticked only when the item works and its test passes. Decisions are in
[architecture.md](architecture.md).

## Phase 0: discovery

- [x] Read Orbit, Playhead, Spaceman, Wisp, go-x, Pulse and Terralink
- [x] Prove interactive Claude Code under herdr-core in a hardened container without network
- [x] Prove automatic allow and deny without any prompt
- [x] Prove that subscription tokens work through an egress proxy
- [x] Architecture, integrations and this plan
- [x] File the `claude/transcript` request with the go-x space

## Phase 1: foundation

- [x] Repository: module, licence, Makefile, lint, CI (the workflows have not run: there is no remote yet)
- [x] `foreman serve`: config, logging, SQLite, migrations, health, graceful stop
- [x] Sign-in API: password, TOTP, sessions, API tokens, roles, first administrator, audit log
- [x] API: operations with permissions, OpenAPI, live changes
- [x] Generated TypeScript types
- [x] Web shell from Orbit: sign-in, shell, account and system settings, browser tests at three sizes
- [x] Installable PWA: manifest, icons, Workbox service worker, update prompt
- [x] `make demo` / `make demo-dev`: the server with example data, alone or behind Vite

## Phase 2: first complete run (milestone)

- [x] Event model and transcript normalizer, with recorded transcripts as fixtures
- [x] `foreman-runner`: session, hooks, result tools, journal, deadlines
- [x] Reference image `foreman-claude`
- [x] Task document, JSON Schema checks, prompt templates, revisions, run resolution, harness
- [x] `foreman-agent`: enrol, sync, containers, relay, reconcile
- [x] Server: tasks, runs, queue, leases, provider broker for API keys
- [x] UI: create a task, run it, watch it live, reopen it later
- [x] End-to-end test: real Claude Code in Docker against the fake Messages API

## Phase 3: task configuration

- [x] Revisions: history, compare, restore
- [x] Input schema, generated form, raw JSON editor
- [x] Prompt templates and harness, with preview
- [x] Result types and validation
- [x] Budgets, concurrency, overlap, retries, rerun
- [x] Image and container policies

## Phase 4: MCP gateway and credentials

- [x] MCP servers: connect, discover, test
- [x] Gateway: per-run allowlist, forwarding, audit
- [x] Pools: round robin, priority, explicit; cooldown and health
- [x] Subscription tokens through the egress proxy
- [x] Usage, pricing, cost

## Phase 4b: the container's screen

- [x] Capture the interactive Claude Code terminal in the container (herdr-core screen), stream it live to the run page's
      Container tab and keep it as a recording for replay, as Wisp and Spaceman do
- [x] Recording retention follows the logs setting; viewing needs `runs:sensitive`

## Phase 5: automation

- [x] Schedules, webhooks, Pulse
- [x] Input mapping, deduplication, delivery history

## Phase 6: distribution and reliability

- [x] Several hosts: placement, labels, capacity, drain
- [x] Recovery tests: server restart, agent restart, lost container, superseded attempt
- [x] Artifact transfer with resume, workspace archives, retention, metrics

## Phase 7: Terralink

- [x] Link with tasks, triggers, MCP servers, credentials, pools, images, settings
- [x] `linktest` conformance, then a real `terraform apply`, drift and import

- [x] Admin MCP server at `/mcp`: every API operation as a tool through go-x `mcpserver`, with the caller's API token, so permissions, validation and audit are the API's own

## Phase 8: polish

- [x] Dashboard, command palette, OIDC, accessibility, small screens
- [x] Browser tests, security regression tests, operator documentation, release workflow
- [x] Container images, Compose example, CI, release archives with SBOMs, `foreman backup`
- [x] Usage page: tokens and cost by task, credential, model, agent and trigger
- [x] Documentation website: guides in `docs/guides/`, generated API, MCP tool and configuration references, screenshots of the real web app

## Phase 9: memory and storage between runs (D12)

- [x] Task `persistence`; versions on the server as tar+zstd, newest 10; compare-and-swap on save
- [x] Runner restores and archives `/memory` and `/storage` safely; Claude Code's auto memory points at `/memory`
- [x] API to list, read, download, restore and clear; permissions; cleanup of lost attempts' uploads
- [x] Verified with the real Claude Code in Docker (test) and in the demo (Parse feed)
- [x] Web: editor section and the task's Memory page

## How it is tested

Scenarios A–J, each with what proves it: [acceptance.md](acceptance.md).

| Layer | Method |
| --- | --- |
| Logic | Unit tests with a fake clock; no network |
| Runtime | `internal/fakeclaude`: a scripted Messages API that drives the **real** Claude Code, so tests cost nothing and still cover the real program |
| Containers | Real Docker, behind a build tag |
| Browser | Playwright against a real server, agent and container |
| Live provider | One opt-in test with a real credential, run only by the operator |

## Open questions

| Question | Default until answered |
| --- | --- |
| The three concept screenshots did not arrive | Layouts from the written description and Orbit's design |
| May a built image containing Claude Code be published? | Publish the Dockerfile only |
| Which real credential may be used for the live test? | None; the live test stays unverified and is reported as such |
