# Integrations

What discovery found in the neighbouring projects on 2026-12-17, what Foreman takes from each, and what is missing.

## Findings that changed the plan

| Expected | Found |
| --- | --- |
| Orbit and Playhead build on go-x | Neither imports any go-x module; they copy code from each other |
| go-x has Docker, Terralink and Pulse packages | It has none of the three |
| Services already integrate with Terralink | None does. The server SDK is in the provider repository, unreleased; Foreman is the first service |
| Spaceman has a structured agent view with tool cards | It streams the terminal to the browser. The structured view is new work |
| The concept screenshots are attached | Only their placeholders arrived, so layouts follow the written description and Orbit |

## go-x

| Need | Module |
| --- | --- |
| Claude Code | `claude/interactive`, `claude/settings`, `claude/hooks`, `claude/transcript`, `claude/dialog` |
| Terminals | `herdr/core`, `term/recording` |
| Commands, config, logs | `cli`, `config`, `logger`, `redact`, `buildinfo`, `clock`, `fsguard` |
| HTTP | `httpserver`, `httpmw`, `humakit`, `apperr`, `spa`, `sse`, `health`, `metrics` |
| Data | `sqlitedb`, `sqlmigrate`, `changefeed`, `jobs`, `outbox`, `objstore`, `ulid` |
| Secrets | `keyring`, `sqlkeystore` |
| Sign-in | `auth/webapi`, `auth/sqlstore`, `auth/session`, `auth/token`, `auth/password`, `auth/otp`, `auth/oidc`, `auth/rbac` |
| MCP | `mcpclient` (upstream pool), `mcpserver` (endpoint), `mcpbridge` (in-process) |
| Schedules | `cron` (time calculation) with `deadline` (timer loop) |
| Other | `audit`, `auditchain`, `netpolicy`, `ratelimit`, `backoff`, `pubsub` |

### Gaps

| Gap | Handling |
| --- | --- |
| `claude/transcript` reads `unknownModelCost`; Claude Code 2.1.351 writes `hasUnknownModelCost`, so unpriced models go unnoticed | Request to go-x; until then Foreman reads the raw record |
| `claude/transcript` does not expose the `cost-state` record's per-model usage, which includes side requests missing from assistant records. In the spike: 7,000 input tokens against 5,000 from the messages | Same request |
| `humakit` has only an in-memory idempotency store | Foreman stores its keys in SQLite; a candidate for go-x later |
| No user management on top of `auth/webapi` | Foreman's own tables and endpoints, checked with `webapitest` |
| No Docker engine client | Docker's client in the agent only |

## Claude Code and herdr-core

- herdr-core is Apache-2.0, with static Linux builds and SHA-256 sums in its release manifest. The reference image can
  include it with its licence and notices. The manifest itself is not signed, so the image pins version and checksum.
- Claude Code is Anthropic's proprietary software. The reference image's Dockerfile installs it at build time; whether a
  built image may be published must be settled before Foreman publishes one. Until then operators build it themselves.
- With an unreachable API the session stays in `starting` without an error, so the runner has its own start timeout.
- Claude Code writes `cost-state` when it exits, so the runner ends the session before it reads the final usage.

## Orbit and Playhead

Taken from Orbit: `web/src/components/ui`, `styles`, the application shell, the API client, the watch and
query-invalidation code, the settings layout, and the CI, Makefile, Dockerfile and release setup. Both projects are dark
charcoal with an indigo accent, which wins over the specification's "dark navy".

API conventions also follow Orbit: huma operations with a mandatory permission, OpenAPI 3.1, cursor pages, ETag with
`If-Match`, prefixed ULIDs. Errors use go-x's problem+json instead of Orbit's envelope, because `auth/webapi` and `apperr`
already produce it.

## Spaceman and Wisp

| Taken | From |
| --- | --- |
| Interactive launch, isolated core, hook relay, per-session MCP toolkit | Wisp `internal/worker` |
| Terminal live view and replay, resume by sequence, tail first | Both, `features/terminal` |
| Account kinds, limit detection, cooldown until the reported reset | Spaceman `internal/accounts`, `internal/fleet` |
| "Steps" and "full" views of one session, gap markers, per-tool totals | Wisp `brain.sessions.$thread.tsx` |

Foreman adds what they lack: token and cost tracking for interactive sessions, Markdown, diffs, virtualized lists.

## Pulse

`github.com/aurimasniekis/go-pulse/pkg/pulse`, v0.1.9.

- Signs in with a NATS `.creds` file. Subscribing with a durable needs a `durable` grant; **a missing grant appears as a
  timeout**, so the connection test says so.
- `Subscribe(ctx, filter, handler, Durable(name), OnlyNew(), ...)`. `OnlyNew` applies only when the consumer is created.
- Returning nil acknowledges, `Terminal(err)` gives up, other errors retry with backoff.
- Delivery is at least once and consumers must deduplicate. Foreman records `(trigger, event ID)` in the transaction that
  creates the run, which also covers overlapping patterns of one trigger.
- Cancelling the subscribe context does not stop delivery; `Stop` does.

## Terralink

`github.com/aurimasniekis/terraform-provider-terralink/sdk`: `link`, `schema`, `gateway`, `linktest`.

- One Link, `foreman`, mounted behind Foreman's API tokens. Resources are `tl_foreman_task`, `tl_foreman_mcp_server` and
  so on.
- Any schema change, including its documentation, changes the contract digest that users pin. Link versions are
  therefore released deliberately.
- Handlers call the same services as the API. Secrets are write-only attributes (Terraform 1.11 or later).
- The SDK has no release yet. Foreman pins a commit until one exists.
